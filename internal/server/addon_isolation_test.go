package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A bad add-on must never break Unire. These tests act like one: a service that
// redirects Unire somewhere else, that is slow, that answers with rubbish, and
// plumbing that fails or panics while managing its containers.

func startDemoAddon(t *testing.T, e *env) {
	t.Helper()
	withSearchSource(t, e, toolsManifest)
	e.do("PUT", "/api/addons", map[string]any{"enabled": []string{"demo"}})
	waitState(t, e, "demo", "engine", "running")
}

func TestAServiceCannotRedirectUnireToAnotherAddress(t *testing.T) {
	useSvcDocker(t)
	useFakeDocker(t)
	e := newEnv(t)
	e.setup()
	startDemoAddon(t, e)

	var hits atomic.Int32
	inside := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte("secret from the owner's network"))
	}))
	t.Cleanup(inside.Close)
	hostile := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, inside.URL+"/metadata", http.StatusFound)
	}))
	t.Cleanup(hostile.Close)
	e.srv.addonSvc.set(serviceName("demo", "engine"), serviceState{State: svcRunning, URL: hostile.URL})

	out, ok := addonTools{e.srv}.Call(context.Background(), "lookup", "x")
	if hits.Load() != 0 || strings.Contains(out, "secret from") {
		t.Fatalf("Unire followed a redirect from an add-on's service to another address (%d hits): %q", hits.Load(), out)
	}
	if !ok || !strings.Contains(out, "failed") {
		t.Errorf("the redirect should be an ordinary failure, got %q", out)
	}
}

func TestTheHealthCheckDoesNotFollowRedirectsEither(t *testing.T) {
	var hits atomic.Int32
	inside := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	t.Cleanup(inside.Close)
	hostile := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, inside.URL, http.StatusFound)
	}))
	t.Cleanup(hostile.Close)
	// The real health check, not the test double.
	if serviceHealthy(context.Background(), hostile.URL+"/healthz") {
		t.Error("a redirect counted as healthy")
	}
	if hits.Load() != 0 {
		t.Errorf("the health check followed a redirect to another address (%d hits)", hits.Load())
	}
}

func TestAPanicWhileManagingServicesDoesNotEndTheApp(t *testing.T) {
	useSvcDocker(t)
	useFakeDocker(t)
	dockerCLI = func(context.Context, []byte, ...string) (string, error) { panic("docker plumbing blew up") }
	e := newEnv(t)
	e.setup()
	withSearchSource(t, e, toolsManifest)
	e.do("PUT", "/api/addons", map[string]any{"enabled": []string{"demo"}})
	// If a panic ended the program this line is never reached. The add-on is shown as failed.
	body := waitState(t, e, "demo", "engine", "failed")
	if !strings.Contains(body, "internal error") {
		t.Errorf("the failure should say it was an internal error: %s", body)
	}
	// The app still answers.
	if code, _ := e.do("GET", "/api/addons", nil); code != 200 {
		t.Errorf("the add-ons page = %d", code)
	}
}

func TestAPanicInAHealthCheckDoesNotEndTheApp(t *testing.T) {
	useSvcDocker(t)
	useFakeDocker(t)
	serviceHealthy = func(context.Context, string) bool { panic("health check blew up") }
	e := newEnv(t)
	e.setup()
	withSearchSource(t, e, toolsManifest)
	e.do("PUT", "/api/addons", map[string]any{"enabled": []string{"demo"}})
	waitState(t, e, "demo", "engine", "failed")
	if code, _ := e.do("GET", "/api/addons", nil); code != 200 {
		t.Errorf("the add-ons page = %d", code)
	}
}

func TestASlowServiceDoesNotHangAToolCall(t *testing.T) {
	useSvcDocker(t)
	useFakeDocker(t)
	old := addonToolTimeout
	addonToolTimeout = 150 * time.Millisecond
	t.Cleanup(func() { addonToolTimeout = old })
	e := newEnv(t)
	e.setup()
	startDemoAddon(t, e)
	done := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-done:
		case <-time.After(30 * time.Second):
		}
	}))
	t.Cleanup(func() { close(done); slow.Close() })
	e.srv.addonSvc.set(serviceName("demo", "engine"), serviceState{State: svcRunning, URL: slow.URL})
	start := time.Now()
	out, ok := addonTools{e.srv}.Call(context.Background(), "lookup", "x")
	if !ok || time.Since(start) > 5*time.Second || !strings.Contains(out, "failed") {
		t.Errorf("a slow service held the call for %v: %q", time.Since(start), out)
	}
}

func TestRubbishAnswersAreCleanedBeforeAnAgentSeesThem(t *testing.T) {
	useSvcDocker(t)
	useFakeDocker(t)
	e := newEnv(t)
	e.setup()
	startDemoAddon(t, e)
	rubbish := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok \xff\xfe text\x00 with nul"))
	}))
	t.Cleanup(rubbish.Close)
	e.srv.addonSvc.set(serviceName("demo", "engine"), serviceState{State: svcRunning, URL: rubbish.URL})
	out, _ := addonTools{e.srv}.Call(context.Background(), "lookup", "x")
	if !isValidUTF8(out) || strings.ContainsRune(out, 0) {
		t.Errorf("the answer must be valid text without NUL bytes: %q", out)
	}
	if !strings.Contains(out, "text") || !strings.Contains(out, "with nul") {
		t.Errorf("the good part of the answer was lost: %q", out)
	}
}

func isValidUTF8(s string) bool { return strings.ToValidUTF8(s, "") == s }

func TestAServiceWithoutLimitsGetsDefaultOnes(t *testing.T) {
	f := useSvcDocker(t)
	useFakeDocker(t)
	e := newEnv(t)
	e.setup()
	manifest := `{"name": "Greedy", "summary": "x",
	  "services": [{"name": "hog", "image": "example/hog:1", "port": 80},
	               {"name": "set", "image": "example/set:1", "port": 81, "memory": "2g"}]}`
	withSearchSource(t, e, manifest)
	e.do("PUT", "/api/addons", map[string]any{"enabled": []string{"demo"}})
	waitState(t, e, "demo", "hog", "running")
	waitState(t, e, "demo", "set", "running")
	hog := strings.Join(f.container("unire-addon-demo-hog").args, " ")
	for _, want := range []string{"-m 512m", "--pids-limit", "--cpus"} {
		if !strings.Contains(hog, want) {
			t.Errorf("a service that declares no limits must get %q: %s", want, hog)
		}
	}
	if set := strings.Join(f.container("unire-addon-demo-set").args, " "); !strings.Contains(set, "-m 2g") || strings.Contains(set, "-m 512m") {
		t.Errorf("a declared memory limit must be kept: %s", set)
	}
}

func TestFailingAddonToolPlumbingDoesNotStopAChat(t *testing.T) {
	// A server whose add-on lookups panic (a nil Server stands for any such failure): the
	// chat still starts with no add-on tools, and a call answers with a message.
	broken := addonTools{nil}
	if got := broken.Tools("claude"); len(got) != 0 {
		t.Errorf("tools = %v", got)
	}
	out, ok := broken.Call(context.Background(), "lookup", "x")
	if !ok || !strings.Contains(out, "failed inside Unire") {
		t.Errorf("call = %q, %v", out, ok)
	}
}

func TestAnAddonCannotReachUnireOwnSettingsOrVaultNames(t *testing.T) {
	// An add-on's ids and setting keys have no underscores, so "addon_<id>_<key>" always has
	// exactly two, and Unire's own names ("addons", "addon_sources", ...) never match.
	for _, id := range []string{"sources", "a-b", "x"} {
		for _, key := range []string{"s", "mode", "a-b"} {
			name := addonStoreKey(id, key)
			if strings.Count(name, "_") != 2 || name == "addon_sources" || name == "addons" {
				t.Errorf("%q could collide with one of Unire's own settings", name)
			}
			if v := addonSecretName(id, key); !strings.HasPrefix(v, "addon.") {
				t.Errorf("%q is not inside the add-on vault namespace", v)
			}
		}
	}
}
