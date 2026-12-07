package server

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"mime"
	"net/http"
	"path"
	"strings"

	"github.com/mistergregg/unire/addons"
)

// Viewers show files in the chat's side panel while the agent works on them
// (docs/addon-viewers.md). Unire draws images and CSV itself; add-ons that are
// on bring viewers for other kinds (addons/viewers.go). An add-on's viewer runs
// in a frame without allow-same-origin, so it cannot read the login cookie, the
// page or other chats, and its files are served with a policy that lets it load
// only its own files and talk to nothing: everything it gets comes from the page
// through postMessage (web/viewers.js).

// builtInLiveExts are the files the page shows without an add-on.
var builtInLiveExts = []string{".png", ".jpg", ".jpeg", ".gif", ".webp", ".csv"}

// liveExts are the kinds of file shown live: the built-in ones and those of the
// viewers of the add-ons that are on.
func (s *Server) liveExts() []string {
	seen := map[string]bool{}
	var out []string
	add := func(e string) {
		if !seen[e] {
			seen[e] = true
			out = append(out, e)
		}
	}
	for _, e := range builtInLiveExts {
		add(e)
	}
	for _, a := range s.enabledAddons() {
		for _, v := range a.Viewers {
			for _, e := range v.Extensions {
				add(e)
			}
		}
	}
	return out
}

func newViewerKey() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

type viewerView struct {
	Addon      string   `json:"addon"`
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Extensions []string `json:"extensions"`
	URL        string   `json:"url"`
}

// listViewers tells the page which add-on viewer shows which kind of file. When
// two add-ons claim one, the first that is on wins, as for the live files.
func (s *Server) listViewers(w http.ResponseWriter, _ *http.Request) {
	out := []viewerView{}
	claimed := map[string]bool{}
	for _, a := range s.enabledAddons() {
		for _, v := range a.Viewers {
			var exts []string
			for _, e := range v.Extensions {
				if !claimed[e] {
					claimed[e] = true
					exts = append(exts, e)
				}
			}
			if len(exts) == 0 {
				continue
			}
			out = append(out, viewerView{Addon: a.ID, ID: v.ID, Name: v.Name, Extensions: exts,
				URL: "/addon-viewers/" + s.viewerKey + "/" + a.ID + "/" + v.Entry})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"viewers": out, "builtIn": builtInLiveExts})
}

// viewerFile serves a file of an add-on viewer. It needs no login: the frame's
// requests carry no cookie (its origin is opaque). The key in the address, made
// when Unire starts, keeps the files of add-ons from a private source from being
// read by anyone who has not been given the address by a signed-in page.
func (s *Server) viewerFile(w http.ResponseWriter, r *http.Request) {
	key, id, file := r.PathValue("key"), r.PathValue("addon"), r.PathValue("file")
	if subtle.ConstantTimeCompare([]byte(key), []byte(s.viewerKey)) != 1 {
		http.NotFound(w, r)
		return
	}
	var found *addons.Addon
	for _, a := range s.enabledAddons() {
		if a.ID == id && len(a.Viewers) > 0 {
			a := a
			found = &a
			break
		}
	}
	if found == nil {
		http.NotFound(w, r)
		return
	}
	data, err := addons.ViewerFile(*found, file)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	ctype := mime.TypeByExtension(path.Ext(file))
	if ctype == "" {
		ctype = "application/octet-stream"
	}
	h := w.Header()
	h.Set("Content-Type", ctype)
	h.Set("Content-Security-Policy", viewerCSP(r, "/addon-viewers/"+s.viewerKey+"/"+id+"/"))
	_, _ = w.Write(data)
}

// viewerCSP is the policy of a viewer's files: a sandbox with scripts only (so an
// opaque origin), loading only from its own folder, and no network, forms, or
// navigation.
func viewerCSP(r *http.Request, dir string) string {
	own := "'self'"
	if host := r.Host; host != "" && !strings.ContainsAny(host, " ;'\"") {
		// 'self' of a sandboxed page does not match the server in every browser.
		own += " http://" + host + dir + " https://" + host + dir
	}
	return strings.Join([]string{
		"sandbox allow-scripts",
		"default-src 'none'",
		"script-src " + own,
		"style-src " + own + " 'unsafe-inline'",
		"img-src " + own + " data: blob:",
		"font-src " + own + " data: blob:",
		"connect-src 'none'",
		"form-action 'none'",
		"base-uri 'none'",
		"frame-ancestors 'self'",
	}, "; ")
}
