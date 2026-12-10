package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// recipeManifest is an add-on that provides a preview recipe (the recipe is made up: Unire has none).
const recipeManifest = `{"name": "Demo", "summary": "Demo.", "previews": [{"id": "alpha", "name": "Alpha", "hint": "a hint",
  "command": ["alpha-serve"], "port": 8080, "ready": {"http_path": "/"}, "host_header": "localhost",
  "detect": {"files": ["alpha.manifest"]}}]}`

// addRecipeAddon makes the add-on "demo" (with an install.sh, so it has an image) available.
func addRecipeAddon(t *testing.T, e *env) {
	t.Helper()
	src := addonSource{ServerID: "s1", Repo: "greg/addons", SHA: "5555555555555555555555555555555555555555"}
	dir := e.srv.sourceDir(src)
	for name, body := range map[string]string{
		"demo/SKILL.md":   "---\nname: demo\ndescription: Demo add-on.\n---\nUse it.\n",
		"demo/addon.json": recipeManifest,
		"demo/install.sh": "#!/bin/sh\ntrue\n",
	} {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.srv.saveAddonSources([]addonSource{src}); err != nil {
		t.Fatal(err)
	}
}

func TestAPreviewRunsInTheImageTheAgentUses(t *testing.T) {
	f := useFakeDocker(t)
	e, id, eng := previewEnv(t)
	addRecipeAddon(t, e)
	path := "/api/sessions/" + id + "/previews/echotalk-mobile/app"

	// No add-on has an image: the sandbox image itself, not an image downloaded for a recipe.
	if code, body := e.do("POST", path+"/start", nil); code != 200 {
		t.Fatalf("start = %d %s", code, body)
	}
	previewState(t, e, path, "ready")
	if got, want := eng.ran[0].Image, e.srv.sandbox().Image; got != want {
		t.Fatalf("image without add-ons = %q, want the sandbox image %q", got, want)
	}
	if st, ok := e.srv.previews.mgr.Status(id + ".echotalk-mobile.app"); !ok || st.HostHeader != "localhost" {
		t.Fatalf("the proxy must be told the recipe's Host header, got %+v", st)
	}
	e.do("POST", path+"/stop", nil)

	// With an add-on that has an image on and its image still being built, the preview says to wait.
	release := make(chan struct{})
	f.mu.Lock()
	f.release = release
	f.mu.Unlock()
	if code, _ := e.do("PUT", "/api/addons", map[string]any{"enabled": []string{"demo"}}); code != 200 {
		t.Fatal("enabling the add-on failed")
	}
	if code, body := e.do("POST", path+"/start", nil); code != 409 || !strings.Contains(body, "still being built") {
		t.Fatalf("start while building = %d %s", code, body)
	}

	// Once the image exists, the preview runs in it: the toolchain the agent has.
	close(release)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		f.mu.Lock()
		built := len(f.builds) > 0
		f.mu.Unlock()
		if built {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if code, body := e.do("POST", path+"/start", nil); code != 200 {
		t.Fatalf("start = %d %s", code, body)
	}
	previewState(t, e, path, "ready")
	if got := eng.ran[len(eng.ran)-1].Image; !strings.HasPrefix(got, addonRepo+":") {
		t.Fatalf("the preview must run in the add-on image, got %q", got)
	}
}

func TestOnlyTheAddonsThatAreOnProvidePreviewRecipes(t *testing.T) {
	useFakeDocker(t)
	e, _, _ := previewEnv(t)
	if got := e.srv.previewCatalog().Names(); len(got) != 0 {
		t.Fatalf("Unire must have no recipes of its own: %v", got)
	}
	addRecipeAddon(t, e)
	if got := e.srv.previewCatalog().Names(); len(got) != 0 {
		t.Fatalf("an add-on that is off provides nothing: %v", got)
	}
	e.do("PUT", "/api/addons", map[string]any{"enabled": []string{"demo"}})
	if got := strings.Join(e.srv.previewCatalog().Names(), ","); got != "alpha" {
		t.Fatalf("recipes = %q", got)
	}
}

func TestTheProxyEnvironmentIncludesWhatAddonsAdd(t *testing.T) {
	useFakeDocker(t)
	e, _, _ := previewEnv(t)
	src := addonSource{ServerID: "s1", Repo: "greg/addons", SHA: "5555555555555555555555555555555555555555"}
	dir := e.srv.sourceDir(src)
	for name, body := range map[string]string{
		"demo/SKILL.md":   "---\nname: demo\ndescription: Demo add-on.\n---\nUse it.\n",
		"demo/addon.json": `{"proxy": {"env": {"DEMO_PROXY": "${proxy_url}"}}}`,
	} {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.srv.saveAddonSources([]addonSource{src}); err != nil {
		t.Fatal(err)
	}
	info := e.srv.egressInfoWithAddons()
	info.ProxyURL = "http://unire-egress:3128"
	if _, ok := info.ProxyEnv()["DEMO_PROXY"]; ok {
		t.Fatal("an add-on that is off adds nothing")
	}
	e.do("PUT", "/api/addons", map[string]any{"enabled": []string{"demo"}})
	info = e.srv.egressInfoWithAddons()
	info.ProxyURL = "http://unire-egress:3128"
	if got := info.ProxyEnv()["DEMO_PROXY"]; got != "http://unire-egress:3128" {
		t.Fatalf("DEMO_PROXY = %q", got)
	}
}
