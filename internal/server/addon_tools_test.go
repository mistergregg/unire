package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// toolsManifest has an engine service that implements two tools and a peer service
// that runs only while the "on" mode is chosen.
const toolsManifest = `{"name": "Demo", "summary": "A demo add-on.",
  "settings": [
    {"key": "mode", "label": "Mode", "type": "select", "options": ["on", "off"], "default": "on"},
    {"key": "order", "label": "Order", "type": "order", "options": ["a", "b"], "default": "a,b"}
  ],
  "services": [
    {"name": "engine", "image": "python:3.12-slim", "port": 8000, "command": ["python", "-u", "/app/server.py"],
     "env": {"ORDER": "${order}", "PEER": "${service_peer}"}, "health": "/healthz"},
    {"name": "peer", "image": "example/peer:1", "port": 8080, "when": {"setting": "mode", "equals": "on"}}
  ],
  "tools": [
    {"name": "lookup", "usage": "unire lookup \"<words>\" - look something up", "service": "engine", "path": "/lookup"},
    {"name": "peerdo", "usage": "unire peerdo - uses the peer service", "service": "peer", "path": "/do"}
  ]}`

func toolNames(e *env) string {
	var names []string
	for _, t := range (addonTools{e.srv}).Tools("claude") {
		names = append(names, t.Name)
	}
	return strings.Join(names, ",")
}

func TestAnAddonsToolsAreGivenWhileItsServiceIsWanted(t *testing.T) {
	useSvcDocker(t)
	useFakeDocker(t)
	e := newEnv(t)
	e.setup()
	withSearchSource(t, e, toolsManifest)
	if got := toolNames(e); got != "" {
		t.Fatalf("an add-on that is off gives tools: %q", got)
	}
	e.do("PUT", "/api/addons", map[string]any{"enabled": []string{"demo"}})
	waitState(t, e, "demo", "engine", "running")
	if got := toolNames(e); got != "lookup,peerdo" {
		t.Fatalf("tools = %q", got)
	}
	for _, tl := range (addonTools{e.srv}).Tools("claude") {
		if !tl.Live || !strings.Contains(tl.Usage, "unire "+tl.Name) {
			t.Errorf("tool %+v must be live and carry its usage", tl)
		}
	}
	// Mode "off": the peer service is not wanted, so its tool is not given.
	e.do("PUT", "/api/addons/demo/settings", map[string]any{"values": map[string]string{"mode": "off"}})
	if got := toolNames(e); got != "lookup" {
		t.Errorf("tools with the peer off = %q", got)
	}
	e.do("PUT", "/api/addons", map[string]any{"enabled": []string{}})
	if got := toolNames(e); got != "" {
		t.Errorf("tools after turning the add-on off = %q", got)
	}
}

func TestAToolCallIsHandedToTheServiceAndItsAnswerReturned(t *testing.T) {
	f := useSvcDocker(t)
	useFakeDocker(t)
	e := newEnv(t)
	e.setup()
	withSearchSource(t, e, toolsManifest)
	var gotPath, gotBody, gotType string
	status := http.StatusOK
	answer := "  found it\n"
	svc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		gotPath, gotBody, gotType = r.URL.Path, string(b), r.Header.Get("Content-Type")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(answer))
	}))
	t.Cleanup(svc.Close)
	e.do("PUT", "/api/addons", map[string]any{"enabled": []string{"demo"}})
	waitState(t, e, "demo", "engine", "running")
	e.srv.addonSvc.set(serviceName("demo", "engine"), serviceState{State: svcRunning, URL: svc.URL})
	call := func(tool, args string) (string, bool) {
		return addonTools{e.srv}.Call(context.Background(), tool, args)
	}

	out, ok := call("lookup", "  echo studio  ")
	if !ok || out != "found it" || gotPath != "/lookup" || gotType != "application/json" {
		t.Fatalf("answer %q ok=%v path=%q type=%q", out, ok, gotPath, gotType)
	}
	var sent map[string]string
	if err := json.Unmarshal([]byte(gotBody), &sent); err != nil || sent["tool"] != "lookup" || sent["args"] != "echo studio" {
		t.Errorf("sent %q (%v)", gotBody, err)
	}

	status, answer = http.StatusBadGateway, "the provider is down\n\nsorry"
	if out, _ := call("lookup", "x"); !strings.Contains(out, "failed (502)") || !strings.Contains(out, "the provider is down sorry") {
		t.Errorf("a failing service: %q", out)
	}
	status, answer = http.StatusOK, "   "
	if out, _ := call("lookup", "x"); !strings.Contains(out, "answered with nothing") {
		t.Errorf("an empty answer: %q", out)
	}
	status, answer = http.StatusOK, strings.Repeat("x", addonToolMaxBody+500)
	if out, _ := call("lookup", "x"); !strings.Contains(out, "Cut here") || len(out) > addonToolMaxBody+200 {
		t.Errorf("a long answer was not cut: %d bytes", len(out))
	}

	// A tool nobody declared, or a Unire tool, is not an add-on's.
	for _, name := range []string{"share", "nothing"} {
		if _, ok := call(name, "x"); ok {
			t.Errorf("%q was answered by an add-on", name)
		}
	}

	// A service that is not running says so, with its state, instead of hanging.
	e.srv.addonSvc.set(serviceName("demo", "engine"), serviceState{State: svcFailed, Error: "image not found"})
	if out, ok := call("lookup", "x"); !ok || !strings.Contains(out, "not available right now") || !strings.Contains(out, "failed: image not found") {
		t.Errorf("a failed service: %q", out)
	}
	_ = f
}

func TestAServiceRunsItsCommandAndKnowsItsPeerAndOrder(t *testing.T) {
	f := useSvcDocker(t)
	useFakeDocker(t)
	e := newEnv(t)
	e.setup()
	withSearchSource(t, e, toolsManifest)
	e.do("PUT", "/api/addons", map[string]any{"enabled": []string{"demo"}})
	waitState(t, e, "demo", "engine", "running")
	c := f.container("unire-addon-demo-engine")
	if c == nil {
		t.Fatal("no engine container")
	}
	joined := strings.Join(c.args, " ")
	if !strings.HasSuffix(joined, "python:3.12-slim python -u /app/server.py") {
		t.Errorf("the command must follow the image: %s", joined)
	}
	if c.env("PEER") != "http://unire-addon-demo-peer:8080" || c.env("ORDER") != "a,b" {
		t.Errorf("env: PEER=%q ORDER=%q", c.env("PEER"), c.env("ORDER"))
	}
	first := c.hash

	// The owner's order reaches the service as its environment, and replaces the container.
	e.do("PUT", "/api/addons/demo/settings", map[string]any{"values": map[string]string{"order": "!a,b"}})
	for i := 0; i < 300 && (f.container("unire-addon-demo-engine") == nil || f.container("unire-addon-demo-engine").hash == first || f.container("unire-addon-demo-engine").state != "running"); i++ {
		sleepShort()
	}
	if c := f.container("unire-addon-demo-engine"); c == nil || c.env("ORDER") != "!a,b" {
		t.Fatalf("not replaced with the new order: %+v", c)
	}
	if code, body := e.do("PUT", "/api/addons/demo/settings", map[string]any{"values": map[string]string{"order": "a,zzz"}}); code != 400 {
		t.Errorf("a bad order = %d %s", code, body)
	}
}

func sleepShort() { time.Sleep(10 * time.Millisecond) }
