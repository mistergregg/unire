package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const gatewayManifest = `{"name": "Demo", "summary": "Repo.",
  "settings": [
    {"key": "mirror-url", "label": "Repo", "type": "url"},
    {"key": "mirror-user", "label": "User", "type": "text"},
    {"key": "mirror-password", "label": "Password", "type": "secret"}
  ],
  "gateway": {"url": "mirror-url", "user": "mirror-user", "password": "mirror-password"},
  "sandbox": {"env": {"REPO": "${mirror-url}"}}}`

func TestTheGatewayAddsTheLoginAndTheSandboxNeverSeesIt(t *testing.T) {
	useFakeDocker(t)
	var gotAuth, gotPath string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotPath = r.Header.Get("Authorization"), r.URL.RequestURI()
		if u, p, ok := r.BasicAuth(); !ok || u != "ci" || p != "s3cret-pass" {
			w.WriteHeader(401)
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("artifact"))
	}))
	defer upstream.Close()

	e := newEnv(t)
	e.setup()
	withSearchSource(t, e, gatewayManifest)
	e.do("PUT", "/api/addons", map[string]any{"enabled": []string{"demo"}})
	// httptest listens on 127.0.0.1: a private address, so http:// is fine with a login.
	code, body := e.do("PUT", "/api/addons/demo/settings", map[string]any{"values": map[string]string{
		"mirror-url": upstream.URL + "/repo/", "mirror-user": "ci", "mirror-password": "s3cret-pass"}})
	if code != 200 || strings.Contains(body, "s3cret-pass") {
		t.Fatalf("save = %d %s", code, body)
	}

	env, _ := e.srv.sandboxSetup(e.srv.enabledAddons())
	if env["REPO"] != "http://unire-artifacts/demo/" {
		t.Fatalf("the sandbox must be given the gateway, got %q", env["REPO"])
	}
	for k, v := range env {
		if strings.Contains(v, "s3cret-pass") || strings.Contains(v, "ci:") {
			t.Fatalf("the login leaked into %s=%s", k, v)
		}
	}

	h := e.srv.gatewayHandler()
	get := func(method, target string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(method, "http://unire-artifacts"+target, nil))
		return rec
	}
	rec := get("GET", "/demo/org/x/1.0/x-1.0.jar?a=b")
	if rec.Code != 200 || rec.Body.String() != "artifact" || gotPath != "/repo/org/x/1.0/x-1.0.jar?a=b" || gotAuth == "" {
		t.Fatalf("fetch = %d %q path=%q", rec.Code, rec.Body.String(), gotPath)
	}
	if rec := get("PUT", "/demo/x"); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("PUT = %d", rec.Code)
	}
	if rec := get("GET", "/demo/../../etc"); rec.Code == 200 {
		t.Errorf("a path with .. was served")
	}
	if rec := get("GET", "/other/x"); rec.Code != 404 {
		t.Errorf("unknown add-on = %d", rec.Code)
	}

	// A wrong login is reported without passing the repository's answer on.
	e.do("PUT", "/api/addons/demo/settings", map[string]any{"values": map[string]string{"mirror-password": "wrong"}})
	if rec := get("GET", "/demo/x"); rec.Code != 401 || !strings.Contains(rec.Body.String(), "refused the login") {
		t.Errorf("bad login = %d %s", rec.Code, rec.Body.String())
	}

	// Without a login the sandbox is given the real address and no gateway is needed.
	e.do("PUT", "/api/addons/demo/settings", map[string]any{"values": map[string]string{"mirror-user": ""}, "clear": []string{"mirror-password"}})
	env, _ = e.srv.sandboxSetup(e.srv.enabledAddons())
	if env["REPO"] != upstream.URL+"/repo/" {
		t.Errorf("without a login the real address is used, got %q", env["REPO"])
	}
}

func TestAPlainHTTPLoginMustStayOnTheOwnersNetwork(t *testing.T) {
	for host, want := range map[string]bool{"192.168.1.5": true, "127.0.0.1": true, "nexus": true, "nexus.lan": true, "8.8.8.8": false, "repo.example.com": false} {
		if plainOK(host) != want {
			t.Errorf("plainOK(%q) = %v", host, !want)
		}
	}
}
