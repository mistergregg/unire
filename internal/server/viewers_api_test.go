package server

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// withViewerSource adds a source with one add-on that is only a viewer.
func withViewerSource(t *testing.T, e *env) {
	t.Helper()
	src := addonSource{ServerID: "s1", Repo: "greg/viewers", SHA: "6666666666666666666666666666666666666666"}
	dir := e.srv.sourceDir(src)
	for name, body := range map[string]string{
		"office/addon.json":        `{"name": "Office", "viewers": [{"id": "office", "name": "Office documents", "extensions": [".docx", ".png"]}]}`,
		"office/viewer/index.html": "<!doctype html><script src=app.js></script>",
		"office/viewer/app.js":     "parent.postMessage({unire: 1, type: 'ready'}, '*')",
		"office/install.sh.txt":    "not served",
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
}

func TestAddonViewersAreListedAndServedBoxedIn(t *testing.T) {
	e := newEnv(t)
	e.setup()
	withViewerSource(t, e)

	// Off: nothing listed, only the built-in kinds are watched.
	_, body := e.do("GET", "/api/viewers", nil)
	if !strings.Contains(body, `"viewers":[]`) {
		t.Fatalf("off: %s", body)
	}
	if got := strings.Join(e.srv.sessionConfig().LiveExts, ","); strings.Contains(got, ".docx") {
		t.Fatalf("off, watched %s", got)
	}

	if code, body := e.do("PUT", "/api/addons", map[string]any{"enabled": []string{"office"}}); code != 200 {
		t.Fatalf("enable = %d %s", code, body)
	}
	if got := strings.Join(e.srv.sessionConfig().LiveExts, ","); !strings.Contains(got, ".docx") || strings.Count(got, ".png") != 1 {
		t.Fatalf("on, watched %s", got)
	}
	_, body = e.do("GET", "/api/viewers", nil)
	var r struct {
		Viewers []viewerView `json:"viewers"`
	}
	if err := json.Unmarshal([]byte(body), &r); err != nil || len(r.Viewers) != 1 {
		t.Fatalf("viewers: %s", body)
	}
	v := r.Viewers[0]
	if v.Addon != "office" || strings.Join(v.Extensions, ",") != ".docx,.png" || !strings.HasPrefix(v.URL, "/addon-viewers/"+e.srv.viewerKey+"/office/viewer/index.html") {
		t.Fatalf("viewer: %+v", v)
	}

	// Served without a login (the frame sends no cookie), boxed in.
	resp, err := http.Get(e.ts.URL + v.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	csp := resp.Header.Get("Content-Security-Policy")
	if resp.StatusCode != 200 || !strings.HasPrefix(csp, "sandbox allow-scripts;") || !strings.Contains(csp, "connect-src 'none'") ||
		!strings.Contains(csp, "frame-ancestors 'self'") || strings.Contains(csp, "allow-same-origin") || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("viewer page: %d %q %q", resp.StatusCode, resp.Header.Get("Content-Type"), csp)
	}
	base := "/addon-viewers/" + e.srv.viewerKey + "/office/"
	for _, p := range []string{
		"/addon-viewers/wrongkey/office/viewer/index.html",
		base + "install.sh.txt",
		base + "addon.json",
		base + "viewer/../addon.json",
		"/addon-viewers/" + e.srv.viewerKey + "/3d-print/viewer/index.html",
	} {
		resp, err := http.Get(e.ts.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 404 {
			t.Errorf("%s = %d", p, resp.StatusCode)
		}
	}

	// The page may frame its own server.
	resp, _ = http.Get(e.ts.URL + "/")
	resp.Body.Close()
	if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "frame-src 'self'") || !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Errorf("page CSP: %s", csp)
	}
	e.do("PUT", "/api/addons", map[string]any{"enabled": []string{}})
	resp, _ = http.Get(e.ts.URL + v.URL)
	resp.Body.Close()
	if resp.StatusCode != 404 {
		t.Errorf("turned off, viewer still served: %d", resp.StatusCode)
	}
}
