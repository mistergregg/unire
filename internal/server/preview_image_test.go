package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mistergregg/unire/internal/preview"
)

const flutterManifest = `{"name": "Flutter", "summary": "SDK.", "previews": ["flutter"]}`

// addFlutterAddon makes the add-on "demo" (with an install.sh, so it has an image) available.
func addFlutterAddon(t *testing.T, e *env) {
	t.Helper()
	src := addonSource{ServerID: "s1", Repo: "greg/addons", SHA: "5555555555555555555555555555555555555555"}
	dir := e.srv.sourceDir(src)
	for name, body := range map[string]string{
		"demo/SKILL.md":   "---\nname: demo\ndescription: Demo add-on.\n---\nUse it.\n",
		"demo/addon.json": flutterManifest,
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

func TestAPreviewRunsInTheImageOfTheAddonThatSaysItRunsThatRecipe(t *testing.T) {
	f := useFakeDocker(t)
	e, id, eng := previewEnv(t)
	addFlutterAddon(t, e)
	path := "/api/sessions/" + id + "/previews/echotalk-mobile/app"

	// Without the add-on on, the recipe's own image is used.
	if code, body := e.do("POST", path+"/start", nil); code != 200 {
		t.Fatalf("start = %d %s", code, body)
	}
	previewState(t, e, path, "ready")
	if got := eng.ran[0].Image; got != "ghcr.io/cirruslabs/flutter:stable" {
		t.Fatalf("image without the add-on = %q", got)
	}
	e.do("POST", path+"/stop", nil)

	// With it on and its image still being built, the preview says to wait instead of using another Flutter.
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

	// Once the image exists, the preview runs in it.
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
	got := eng.ran[len(eng.ran)-1].Image
	if !strings.HasPrefix(got, addonRepo+":") {
		t.Fatalf("the preview must run in the add-on image, got %q", got)
	}
}

// useViteDetection makes the preview service find a Vite project in the repo.
func useViteDetection(e *env) {
	e.srv.previews.detect = func(context.Context, string, string) ([]preview.Found, error) {
		ps, _ := preview.ParseConfig([]byte(`{"previews":[{"name":"ui","recipe":"vite"}]}`))
		return []preview.Found{{Repo: "echotalk-mobile", Previews: ps}}, nil
	}
}

func TestAViteAppRunsInTheImageTheAgentUses(t *testing.T) {
	f := useFakeDocker(t)
	e, id, eng := previewEnv(t)
	useViteDetection(e)
	path := "/api/sessions/" + id + "/previews/echotalk-mobile/ui"

	// No add-ons: the sandbox image itself (it has Node), not an image downloaded for the recipe.
	if code, body := e.do("POST", path+"/start", nil); code != 200 {
		t.Fatalf("start = %d %s", code, body)
	}
	previewState(t, e, path, "ready")
	spec := eng.ran[0]
	if spec.Image != e.srv.sandbox().Image || spec.Command[0] == "" {
		t.Fatalf("spec %+v: want the sandbox image %q", spec, e.srv.sandbox().Image)
	}
	if st, ok := e.srv.previews.mgr.Status(id + ".echotalk-mobile.ui"); !ok || st.HostHeader != "localhost" {
		t.Fatalf("the proxy must be told to send the dev server Host: localhost, got %+v", st)
	}
	e.do("POST", path+"/stop", nil)

	// With an add-on that has an image on, the app runs in that image (same Node and tools as the agent).
	addFlutterAddon(t, e) // any add-on with an install.sh gives the sandbox a different image
	e.do("PUT", "/api/addons", map[string]any{"enabled": []string{"demo"}})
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
		t.Fatalf("with an add-on on the app must run in its image, got %q", got)
	}
}
