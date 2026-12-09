package server

import (
	"strings"
	"testing"
)

const jdkManifest = `{"name": "Demo", "summary": "Java.",
  "settings": [
    {"key": "jdks", "label": "JDKs", "type": "order", "options": ["jdk17", "jdk21"], "default": "jdk21", "build": true},
    {"key": "default-jdk", "label": "Default JDK", "type": "select", "options": ["jdk17", "jdk21"], "default": "jdk21", "within": "jdks"}
  ],
  "sandbox": {"env": {"JAVA_HOME": "/opt/jdk/${default-jdk}"}}}`

func TestBuildSettingsAndSandboxEnvFollowTheSettings(t *testing.T) {
	useFakeDocker(t)
	e := newEnv(t)
	e.setup()
	withSearchSource(t, e, jdkManifest)
	e.do("PUT", "/api/addons", map[string]any{"enabled": []string{"demo"}})

	on := e.srv.enabledAddons()
	if len(on) != 1 || on[0].BuildValues["jdks"] != "jdk21" {
		t.Fatalf("build values = %+v", on)
	}
	env, _ := e.srv.sandboxSetup(on)
	if env["JAVA_HOME"] != "/opt/jdk/jdk21" {
		t.Fatalf("env = %v", env)
	}

	// A default JDK that is not installed is refused, and nothing is saved.
	code, body := e.do("PUT", "/api/addons/demo/settings", map[string]any{"values": map[string]string{"default-jdk": "jdk17"}})
	if code != 400 || !strings.Contains(body, "not switched on") {
		t.Fatalf("an off default was accepted: %d %s", code, body)
	}
	// Installing both and picking 17 works, and shows in the build values and the env.
	code, body = e.do("PUT", "/api/addons/demo/settings", map[string]any{"values": map[string]string{"jdks": "jdk17,jdk21", "default-jdk": "jdk17"}})
	if code != 200 {
		t.Fatalf("save = %d %s", code, body)
	}
	on = e.srv.enabledAddons()
	if on[0].BuildValues["jdks"] != "jdk17,jdk21" {
		t.Errorf("build values = %v", on[0].BuildValues)
	}
	if env, _ := e.srv.sandboxSetup(on); env["JAVA_HOME"] != "/opt/jdk/jdk17" {
		t.Errorf("env = %v", env)
	}
	// Switching 21 off while it is the default is refused too.
	code, _ = e.do("PUT", "/api/addons/demo/settings", map[string]any{"values": map[string]string{"jdks": "jdk21,!jdk17"}})
	if code != 400 {
		t.Errorf("switching off the default JDK = %d", code)
	}
}
