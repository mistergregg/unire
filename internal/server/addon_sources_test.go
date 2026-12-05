package server

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/mistergregg/unire/internal/store"
)

// sourceTar is a repo archive the way git servers make it: one top folder.
func sourceTar(t *testing.T, files map[string]string, extra ...*tar.Header) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	_ = tw.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: "greg-addons-abc/", Mode: 0o755})
	for name, body := range files {
		mode := int64(0o644)
		if strings.Contains(name, "/bin/") {
			mode = 0o755
		}
		_ = tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: "greg-addons-abc/" + name, Mode: mode, Size: int64(len(body))})
		_, _ = tw.Write([]byte(body))
	}
	for _, h := range extra {
		_ = tw.WriteHeader(h)
	}
	_ = tw.Close()
	_ = zw.Close()
	return buf.Bytes()
}

// fakeAddonRepo is a GitHub Enterprise API serving greg/addons, whose head
// commit and files can be changed.
type fakeAddonRepo struct {
	mu      sync.Mutex
	sha     string
	tarball []byte
	fetches int
	public  bool // answers without a token
}

func (f *fakeAddonRepo) serve(t *testing.T) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if !f.public && r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/v3/repos/greg/addons":
			w.Write([]byte(`{"default_branch":"main"}`))
		case "/api/v3/repos/greg/addons/commits/main":
			json.NewEncoder(w).Encode(map[string]string{"sha": f.sha})
		case "/api/v3/repos/greg/addons/tarball/" + f.sha:
			f.fetches++
			w.Write(f.tarball)
		default:
			http.Error(w, "no route "+r.URL.Path, http.StatusNotFound)
		}
	}))
}

func TestAddonSourcesAddUpdateRemove(t *testing.T) {
	e := newEnv(t)
	e.setup()
	repo := &fakeAddonRepo{sha: "1111111111111111111111111111111111111111"}
	repo.tarball = sourceTar(t, map[string]string{
		"README.md":                                "# add-ons",
		"3d-print/SKILL.md":                        "---\nname: 3d-print\ndescription: Newer 3D tools.\n---\nuse unire-3d info, newer\n",
		"3d-print/install.sh":                      "echo 3d\n",
		"3d-print/addon.json":                      `{"name": "3D (newer)", "summary": "Newer.", "size": "adds 1 GB"}`,
		"skills/java-springboot/SKILL.md":          "---\nname: java-springboot\ndescription: Spring Boot help.\n---\nUse records.\n",
		"skills/java-springboot/references/jpa.md": "jpa notes",
	},
		&tar.Header{Typeflag: tar.TypeSymlink, Name: "greg-addons-abc/skills/evil", Linkname: "/etc"},
		&tar.Header{Typeflag: tar.TypeReg, Name: "greg-addons-abc/../../escape.txt", Size: 0},
	)
	api := repo.serve(t)
	defer api.Close()
	g, err := e.srv.store.AddGitServer(store.GitServer{Name: "work", Type: "github", BaseURL: api.URL})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.srv.vault.Set(g.TokenSecret, "tok"); err != nil {
		t.Fatal(err)
	}

	type view struct {
		Addons []struct {
			ID, Name, Source, Install string
			SkillOnly, Enabled        bool
		}
		Sources []struct {
			Repo, SHA, Error string
			Count            int
		}
		Servers []struct{ ID, Name string }
	}
	parse := func(body string) view {
		t.Helper()
		var v view
		if err := json.Unmarshal([]byte(body), &v); err != nil {
			t.Fatalf("%v: %s", err, body)
		}
		return v
	}
	byID := func(v view, id string) (a struct {
		ID, Name, Source, Install string
		SkillOnly, Enabled        bool
	}) {
		for _, x := range v.Addons {
			if x.ID == id {
				return x
			}
		}
		return
	}

	code, body := e.do("GET", "/api/addons", nil)
	if v := parse(body); code != 200 || len(v.Sources) != 0 || len(v.Servers) != 1 || v.Servers[0].ID != g.ID || len(v.Addons) != 0 {
		t.Fatalf("before: %d %s", code, body)
	}
	if code, body := e.do("POST", "/api/addons/sources", map[string]string{"serverId": g.ID, "repo": "not a repo"}); code != 400 {
		t.Errorf("bad repo name: %d %s", code, body)
	}

	code, body = e.do("POST", "/api/addons/sources", map[string]string{"serverId": g.ID, "repo": "https://github.example/greg/addons.git"})
	v := parse(body)
	if code != 200 || len(v.Sources) != 1 || v.Sources[0].Repo != "greg/addons" || v.Sources[0].SHA != repo.sha || v.Sources[0].Count != 2 {
		t.Fatalf("add: %d %s", code, body)
	}
	if a := byID(v, "3d-print"); a.Source != "greg/addons" || a.Name != "3D (newer)" || a.Install != "echo 3d\n" {
		t.Errorf("the source's 3d-print: %+v", a)
	}
	if a := byID(v, "java-springboot"); !a.SkillOnly || a.Source != "greg/addons" {
		t.Errorf("skill-only add-on: %+v", a)
	}
	if byID(v, "cad").ID != "" || len(v.Addons) != 2 {
		t.Errorf("addons: %+v", v.Addons)
	}
	if code, body := e.do("POST", "/api/addons/sources", map[string]string{"serverId": g.ID, "repo": "greg/addons"}); code != 400 {
		t.Errorf("adding it twice: %d %s", code, body)
	}
	// Nothing outside the source's folder, and no links.
	if _, err := os.Stat(filepath.Join(e.srv.dataDir, "escape.txt")); !os.IsNotExist(err) {
		t.Errorf("an entry escaped the folder: %v", err)
	}
	dir := e.srv.sourceDir(e.srv.addonSources()[0])
	if _, err := os.Lstat(filepath.Join(dir, "skills/evil")); !os.IsNotExist(err) {
		t.Errorf("a link was unpacked: %v", err)
	}

	// Turned on: the skill-only one needs no image, and both give skills.
	if code, body := e.do("PUT", "/api/addons", map[string]any{"enabled": []string{"java-springboot"}}); code != 200 {
		t.Fatalf("enable: %d %s", code, body)
	}
	cfg := e.srv.sessionConfig()
	if _, ok := cfg.Runner.(addonRunner); ok || len(cfg.Skills) != 1 || string(cfg.Skills[0].Files["references/jpa.md"]) != "jpa notes" {
		t.Errorf("a skill-only add-on: runner %T skills %+v", cfg.Runner, cfg.Skills)
	}

	// Update: a new commit is fetched; the same commit is not fetched again.
	repo.mu.Lock()
	repo.sha = "2222222222222222222222222222222222222222"
	repo.tarball = sourceTar(t, map[string]string{"skills/java-springboot/SKILL.md": "---\nname: java-springboot\n---\nv2\n"})
	repo.mu.Unlock()
	code, body = e.do("POST", "/api/addons/sources/update", map[string]string{"serverId": g.ID, "repo": "greg/addons"})
	if v := parse(body); code != 200 || v.Sources[0].SHA != repo.sha || byID(v, "3d-print").ID != "" || !byID(v, "java-springboot").Enabled {
		t.Errorf("update: %d %s", code, body)
	}
	if cfg := e.srv.sessionConfig(); len(cfg.Skills) != 1 || !strings.Contains(string(cfg.Skills[0].Files["SKILL.md"]), "v2") {
		t.Errorf("after update: %+v", cfg.Skills)
	}
	before := repo.fetches
	e.do("POST", "/api/addons/sources/update", map[string]string{"serverId": g.ID, "repo": "greg/addons"})
	if repo.fetches != before {
		t.Errorf("the same commit was downloaded again")
	}

	// Remove: its add-ons go, and are turned off.
	code, body = e.do("POST", "/api/addons/sources/remove", map[string]string{"serverId": g.ID, "repo": "greg/addons"})
	if v := parse(body); code != 200 || len(v.Sources) != 0 || byID(v, "java-springboot").ID != "" {
		t.Errorf("remove: %d %s", code, body)
	}
	if v, _, _ := e.srv.store.Setting("addons"); v != "" {
		t.Errorf("its add-ons must be turned off: %q", v)
	}
}

func TestAddonSourceWithNothingInItIsRefused(t *testing.T) {
	e := newEnv(t)
	e.setup()
	repo := &fakeAddonRepo{sha: "3333333333333333333333333333333333333333"}
	repo.tarball = sourceTar(t, map[string]string{"README.md": "just a readme"})
	api := repo.serve(t)
	defer api.Close()
	g, _ := e.srv.store.AddGitServer(store.GitServer{Name: "work", Type: "github", BaseURL: api.URL})
	_ = e.srv.vault.Set(g.TokenSecret, "tok")
	code, body := e.do("POST", "/api/addons/sources", map[string]string{"repo": "greg/addons"})
	if code != 400 || !strings.Contains(body, "no add-ons found") {
		t.Errorf("%d %s", code, body)
	}
	if len(e.srv.addonSources()) != 0 {
		t.Errorf("an empty source was saved")
	}
}

func TestAddonSourceTheTokenCannotSeeSaysToCheckTheToken(t *testing.T) {
	e := newEnv(t)
	e.setup()
	repo := &fakeAddonRepo{sha: "4444444444444444444444444444444444444444"}
	api := repo.serve(t)
	defer api.Close()
	g, _ := e.srv.store.AddGitServer(store.GitServer{Name: "work", Type: "github", BaseURL: api.URL})
	_ = e.srv.vault.Set(g.TokenSecret, "tok")
	code, body := e.do("POST", "/api/addons/sources", map[string]string{"repo": "greg/private-addons"})
	if code != 502 || !strings.Contains(body, "token saved for work cannot read this repo") || !strings.Contains(body, "Repository access") {
		t.Errorf("%d %s", code, body)
	}
}

func TestTheDefaultSourceIsAlwaysThere(t *testing.T) {
	e := newEnv(t)
	e.setup()
	repo := &fakeAddonRepo{sha: "6666666666666666666666666666666666666666", public: true}
	repo.tarball = sourceTar(t, map[string]string{
		"3d-print/SKILL.md":   "---\nname: 3d-print\ndescription: 3D.\n---\nuse unire-3d\n",
		"3d-print/install.sh": "echo 3d\n",
	})
	api := repo.serve(t)
	defer api.Close()
	e.srv.addonDefault = addonDefault{Repo: "greg/addons", BaseURL: api.URL}
	// An install upgraded from built-in add-ons: 3d-print was on.
	if err := e.srv.store.SetSetting("addons", "3d-print"); err != nil {
		t.Fatal(err)
	}

	// Listed before it is downloaded, with no git server set up at all.
	_, body := e.do("GET", "/api/addons", nil)
	if !strings.Contains(body, `"repo":"greg/addons"`) || !strings.Contains(body, `"default":true`) || !strings.Contains(body, "not downloaded yet") {
		t.Fatalf("before download: %s", body)
	}
	e.srv.ensureDefaultSource(context.Background())
	_, body = e.do("GET", "/api/addons", nil)
	if !strings.Contains(body, repo.sha) || !strings.Contains(body, `"enabled":true`) || strings.Contains(body, "not downloaded") {
		t.Fatalf("after download, the add-on that was on is on again: %s", body)
	}
	if cfg := e.srv.sessionConfig(); len(cfg.Skills) != 1 || cfg.Skills[0].ID != "3d-print" {
		t.Errorf("skills: %+v", cfg.Skills)
	}
	before := repo.fetches
	e.srv.ensureDefaultSource(context.Background())
	if repo.fetches != before {
		t.Errorf("an already downloaded default source was downloaded again")
	}

	if code, body := e.do("POST", "/api/addons/sources/remove", map[string]string{"serverId": "", "repo": "greg/addons"}); code != 400 || !strings.Contains(body, "always there") {
		t.Errorf("remove the default: %d %s", code, body)
	}
	if code, body := e.do("POST", "/api/addons/sources", map[string]string{"repo": "greg/addons"}); code != 400 || !strings.Contains(body, "default source") {
		t.Errorf("add the default again: %d %s", code, body)
	}
	repo.mu.Lock()
	repo.sha = "7777777777777777777777777777777777777777"
	repo.mu.Unlock()
	if code, body := e.do("POST", "/api/addons/sources/update", map[string]string{"serverId": "", "repo": "greg/addons"}); code != 200 || !strings.Contains(body, repo.sha) {
		t.Errorf("update the default: %d %s", code, body)
	}
	if n := len(e.srv.addonSources()); n != 1 {
		t.Errorf("sources: %+v", e.srv.addonSources())
	}
}

func TestADefaultSourceThatCannotBeReachedSaysSo(t *testing.T) {
	e := newEnv(t)
	e.setup()
	repo := &fakeAddonRepo{sha: "8888888888888888888888888888888888888888"} // not public: 401
	api := repo.serve(t)
	defer api.Close()
	e.srv.addonDefault = addonDefault{Repo: "greg/addons", BaseURL: api.URL}
	e.srv.ensureDefaultSource(context.Background())
	if _, body := e.do("GET", "/api/addons", nil); !strings.Contains(body, "could not read greg/addons") {
		t.Errorf("%s", body)
	}
}
