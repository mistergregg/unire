package server

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"
	"sync"

	"github.com/mistergregg/unire/addons"
	"github.com/mistergregg/unire/internal/vault"
)

// Settings of an add-on (addons/settings.go). A plain value is kept in the
// settings table as addon_<id>_<key>; a secret is kept in the vault as
// addon.<id>.<key> and is never sent back to the browser. A setting that was
// never set, or was cleared, has its default.

func addonStoreKey(id, key string) string   { return "addon_" + id + "_" + key }
func addonSecretName(id, key string) string { return "addon." + id + "." + key }
func addonInstanceName(id string) string    { return "addon." + id + ".instance" }

// addonSecretsMu keeps two first uses of an instance secret from creating two.
var addonSecretsMu sync.Mutex

// addonValue is the value of a setting now: what the owner saved, else its
// default. For a secret it is the secret itself, so only server-side code may
// pass it on.
func (s *Server) addonValue(a addons.Addon, st addons.Setting) string {
	if st.Type == addons.TypeSecret {
		v, _ := s.vault.Get(addonSecretName(a.ID, st.Key))
		return v
	}
	if v, ok, _ := s.store.Setting(addonStoreKey(a.ID, st.Key)); ok && v != "" {
		return v
	}
	return st.Default
}

// addonValueOf is addonValue by key, "" for a key the add-on does not have.
func (s *Server) addonValueOf(a addons.Addon, key string) string {
	if st, ok := a.Setting(key); ok {
		return s.addonValue(a, st)
	}
	return ""
}

// addonInstanceSecret is a random value kept for the add-on, made on first use.
func (s *Server) addonInstanceSecret(id string) (string, error) {
	addonSecretsMu.Lock()
	defer addonSecretsMu.Unlock()
	name := addonInstanceName(id)
	if !vault.ValidName(name) {
		return "", fmt.Errorf("the add-on id %q is too long", id)
	}
	if v, err := s.vault.Get(name); err == nil {
		return v, nil
	}
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	v := hex.EncodeToString(b)
	return v, s.vault.Set(name, v)
}

// settingView is a setting as Settings shows it.
type settingView struct {
	addons.Setting
	Value string `json:"value"` // never a secret
	Set   bool   `json:"set"`   // for a secret: whether one is saved
}

func (s *Server) settingViews(a addons.Addon) []settingView {
	out := make([]settingView, 0, len(a.Settings))
	for _, st := range a.Settings {
		v := settingView{Setting: st}
		if st.Type == addons.TypeSecret {
			v.Set = s.vault.Has(addonSecretName(a.ID, st.Key))
		} else {
			v.Value = s.addonValue(a, st)
		}
		out = append(out, v)
	}
	return out
}

// putAddonSettings saves some settings of one add-on. values has the plain
// settings to change (an empty value goes back to the default) and secrets to
// set (an empty secret is left as it is); clear lists secrets to remove.
func (s *Server) putAddonSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Values map[string]string `json:"values"`
		Clear  []string          `json:"clear"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	all, _ := s.addonCatalog()
	var a addons.Addon
	for _, x := range all {
		if x.ID == r.PathValue("id") {
			a = x
		}
	}
	if a.ID == "" {
		writeErr(w, http.StatusNotFound, "no such add-on")
		return
	}
	// Check everything before saving anything.
	plain, secrets := map[string]string{}, map[string]string{}
	for key, raw := range req.Values {
		st, ok := a.Setting(key)
		if !ok {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("%s has no setting %q", a.Name, key))
			return
		}
		v, err := st.Validate(raw)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if st.Type == addons.TypeSecret {
			if v != "" {
				secrets[key] = v
			}
		} else {
			plain[key] = v
		}
	}
	merged := func(key string) string {
		if v, ok := plain[key]; ok {
			if v == "" {
				if st, ok := a.Setting(key); ok {
					return st.Default
				}
			}
			return v
		}
		return s.addonValueOf(a, key)
	}
	if err := a.CheckWithin(merged); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	for _, key := range req.Clear {
		if st, ok := a.Setting(key); !ok || st.Type != addons.TypeSecret {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("%q is not a secret setting of %s", key, a.Name))
			return
		}
	}
	for key, v := range plain {
		if err := s.store.SetSetting(addonStoreKey(a.ID, key), v); err != nil {
			serverError(w)
			return
		}
	}
	for key, v := range secrets {
		if err := s.vault.Set(addonSecretName(a.ID, key), v); err != nil {
			serverError(w)
			return
		}
	}
	for _, key := range req.Clear {
		if _, setNow := secrets[key]; !setNow {
			_ = s.vault.Delete(addonSecretName(a.ID, key))
		}
	}
	s.startAddonBuild() // a build setting (which JDKs) changes the image
	s.startAddonServices()
	s.getAddons(w, r)
}

// expandForService fills in ${...} in text for one of the add-on's services.
func (s *Server) expandForService(a addons.Addon, text string) (string, error) {
	var secretErr error
	out, err := addons.Expand(text, func(name string) (string, bool) {
		if name == addons.InstanceSecret {
			v, err := s.addonInstanceSecret(a.ID)
			if err != nil {
				secretErr = err
			}
			return v, true
		}
		if n, ok := strings.CutPrefix(name, addons.ServiceRefPrefix); ok {
			// Where another service of the add-on can be reached from a service of it.
			for _, sv := range a.Services {
				if sv.Name == n {
					return fmt.Sprintf("http://%s:%d", serviceName(a.ID, sv.Name), sv.Port), true
				}
			}
			return "", false
		}
		st, ok := a.Setting(strings.TrimSpace(name))
		if !ok {
			return "", false
		}
		return s.addonValue(a, st), true
	})
	if secretErr != nil {
		return "", secretErr
	}
	return out, err
}
