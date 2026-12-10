package server

import (
	"strings"
	"testing"
)

const versionManifest = `{"name": "Demo", "summary": "Versions.",
  "settings": [
    {"key": "versions", "label": "Versions", "type": "order", "options": ["v2", "v3"], "default": "v3", "build": true},
    {"key": "default-version", "label": "Default version", "type": "select", "options": ["v2", "v3"], "default": "v3", "within": "versions"}
  ],
  "sandbox": {"env": {"TOOL_HOME": "/opt/tool/${default-version}"}}}`

func TestBuildSettingsAndSandboxEnvFollowTheSettings(t *testing.T) {
	useFakeDocker(t)
	e := newEnv(t)
	e.setup()
	withSearchSource(t, e, versionManifest)
	e.do("PUT", "/api/addons", map[string]any{"enabled": []string{"demo"}})

	on := e.srv.enabledAddons()
	if len(on) != 1 || on[0].BuildValues["versions"] != "v3" {
		t.Fatalf("build values = %+v", on)
	}
	env, _ := e.srv.sandboxSetup(on)
	if env["TOOL_HOME"] != "/opt/tool/v3" {
		t.Fatalf("env = %v", env)
	}

	// A default version that is not installed is refused, and nothing is saved.
	code, body := e.do("PUT", "/api/addons/demo/settings", map[string]any{"values": map[string]string{"default-version": "v2"}})
	if code != 400 || !strings.Contains(body, "not switched on") {
		t.Fatalf("an off default was accepted: %d %s", code, body)
	}
	// Installing both and picking 17 works, and shows in the build values and the env.
	code, body = e.do("PUT", "/api/addons/demo/settings", map[string]any{"values": map[string]string{"versions": "v2,v3", "default-version": "v2"}})
	if code != 200 {
		t.Fatalf("save = %d %s", code, body)
	}
	on = e.srv.enabledAddons()
	if on[0].BuildValues["versions"] != "v2,v3" {
		t.Errorf("build values = %v", on[0].BuildValues)
	}
	if env, _ := e.srv.sandboxSetup(on); env["TOOL_HOME"] != "/opt/tool/v2" {
		t.Errorf("env = %v", env)
	}
	// Switching 21 off while it is the default is refused too.
	code, _ = e.do("PUT", "/api/addons/demo/settings", map[string]any{"values": map[string]string{"versions": "v3,!v2"}})
	if code != 400 {
		t.Errorf("switching off the default version = %d", code)
	}
}
