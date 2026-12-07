package server

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// svcDocker stands in for the docker CLI calls of addon_services.go: it keeps
// containers in memory.
type svcDocker struct {
	mu         sync.Mutex
	down       bool // docker cannot be used at all
	netMade    bool
	joined     []string
	containers map[string]*svcContainer
	creates    int
	failCreate bool
	healthy    bool
	log        []string
}

type svcContainer struct {
	state string
	hash  string
	args  []string
	files map[string]string // container path -> content
}

func useSvcDocker(t *testing.T) *svcDocker {
	f := &svcDocker{containers: map[string]*svcContainer{}, healthy: true}
	oldCLI, oldHealth, oldIn, oldPoll := dockerCLI, serviceHealthy, serviceInContainer, servicePollEvery
	t.Cleanup(func() {
		dockerCLI, serviceHealthy, serviceInContainer, servicePollEvery = oldCLI, oldHealth, oldIn, oldPoll
	})
	servicePollEvery = time.Millisecond
	serviceInContainer = func() bool { return false }
	serviceHealthy = func(context.Context, string) bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.healthy
	}
	dockerCLI = f.run
	return f
}

func (f *svcDocker) run(_ context.Context, stdin []byte, args ...string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return "", errors.New("cannot connect to the Docker daemon")
	}
	f.log = append(f.log, strings.Join(args, " "))
	switch args[0] {
	case "ps":
		var lines []string
		for n, c := range f.containers {
			lines = append(lines, n+"|"+c.state+"|"+c.hash)
		}
		return strings.Join(lines, "\n"), nil
	case "network":
		switch args[1] {
		case "inspect":
			if !f.netMade {
				return "", errors.New("no such network")
			}
		case "create":
			f.netMade = true
		case "connect":
			f.joined = append(f.joined, args[len(args)-1])
		}
		return "", nil
	case "create":
		if f.failCreate {
			return "Error response from daemon: pull access denied\nrepository does not exist", errors.New("exit 1")
		}
		f.creates++
		c := &svcContainer{state: "created", args: args, files: map[string]string{}}
		for i, a := range args {
			if a == "--name" {
				f.containers[args[i+1]] = c
			}
			if strings.HasPrefix(a, "unire.hash=") {
				c.hash = strings.TrimPrefix(a, "unire.hash=")
			}
		}
		return "id", nil
	case "cp":
		name, dir, _ := strings.Cut(args[2], ":")
		c := f.containers[name]
		tr := tar.NewReader(bytes.NewReader(stdin))
		for {
			h, err := tr.Next()
			if err != nil {
				break
			}
			b, _ := io.ReadAll(tr)
			c.files[filepath.ToSlash(filepath.Join(dir, h.Name))] = string(b)
		}
		return "", nil
	case "start":
		f.containers[args[1]].state = "running"
		return args[1], nil
	case "port":
		return "127.0.0.1:49153\n[::]:49153", nil
	case "rm":
		delete(f.containers, args[len(args)-1])
		return "", nil
	}
	return "", errors.New("unexpected docker call: " + strings.Join(args, " "))
}

func (f *svcDocker) container(name string) *svcContainer {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.containers[name]
}

func (f *svcDocker) count() (n, creates int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.containers), f.creates
}

func (c *svcContainer) env(key string) string {
	for i, a := range c.args {
		if a == "-e" && strings.HasPrefix(c.args[i+1], key+"=") {
			return strings.TrimPrefix(c.args[i+1], key+"=")
		}
	}
	return ""
}

const searchSvcName = "unire-addon-web-search-search"

// withSearchSource puts an add-on that has settings and a service in place.
func withSearchSource(t *testing.T, e *env, manifest string) {
	t.Helper()
	if manifest == "" {
		manifest = `{"name": "Web search", "summary": "Search.",
		  "settings": [
		    {"key": "mode", "label": "Mode", "type": "select", "options": ["builtin", "external"], "default": "builtin"},
		    {"key": "url", "label": "Address", "type": "url"},
		    {"key": "api-key", "label": "Key", "type": "secret"},
		    {"key": "count", "label": "Results", "type": "number", "default": "5"}
		  ],
		  "services": [{"name": "search", "image": "searxng/searxng:latest", "port": 8080, "memory": "512m",
		    "env": {"SEARXNG_SECRET": "${instance_secret}", "RESULTS": "${count}"},
		    "files": {"/etc/searxng/settings.yml": "services/searxng.yml"},
		    "health": "/healthz", "when": {"setting": "mode", "equals": "builtin"}}]}`
	}
	src := addonSource{ServerID: "s1", Repo: "greg/addons", SHA: "5555555555555555555555555555555555555555"}
	dir := e.srv.sourceDir(src)
	for name, body := range map[string]string{
		"web-search/SKILL.md":             "---\nname: web-search\ndescription: Search the web.\n---\nUse unire search.\n",
		"web-search/addon.json":           manifest,
		"web-search/services/searxng.yml": "results: ${count}\nsecret: ${instance_secret}\n",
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
	if all, _ := e.srv.addonCatalog(); len(all) != 1 {
		t.Fatalf("test source: %+v", all)
	}
}

func waitState(t *testing.T, e *env, addon, svc, want string) string {
	t.Helper()
	var body string
	for i := 0; i < 300; i++ {
		_, body = e.do("GET", "/api/addons", nil)
		if strings.Contains(body, `"name":"`+svc+`","state":"`+want+`"`) {
			return body
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("service %s never reached %s: %s", svc, want, body)
	return ""
}

func TestAServiceIsStartedWithItsSettingsFilledIn(t *testing.T) {
	f := useSvcDocker(t)
	useFakeDocker(t)
	e := newEnv(t)
	e.setup()
	withSearchSource(t, e, "")
	if n, _ := f.count(); n != 0 {
		t.Fatalf("an add-on that is off must not run: %d containers", n)
	}
	e.do("PUT", "/api/addons", map[string]any{"enabled": []string{"web-search"}})
	waitState(t, e, "web-search", "search", "running")

	c := f.container(searchSvcName)
	if c == nil || c.state != "running" {
		t.Fatalf("container = %+v", c)
	}
	if c.env("RESULTS") != "5" || len(c.env("SEARXNG_SECRET")) < 32 {
		t.Errorf("env not filled in: %v", c.args)
	}
	if got := c.files["/etc/searxng/settings.yml"]; !strings.Contains(got, "results: 5\n") || !strings.Contains(got, "secret: "+c.env("SEARXNG_SECRET")) {
		t.Errorf("file = %q", got)
	}
	joined := strings.Join(c.args, " ")
	for _, want := range []string{"--network unire-addons", "--restart unless-stopped", "-m 512m", "unire.addon-service=1", "-p 127.0.0.1::8080", "searxng/searxng:latest"} {
		if !strings.Contains(joined, want) {
			t.Errorf("create args lack %q: %s", want, joined)
		}
	}
	if u, ok := e.srv.addonServiceURL("web-search", "search"); !ok || u != "http://127.0.0.1:49153" {
		t.Errorf("url = %q %v", u, ok)
	}
	if !f.netMade {
		t.Error("the network was not made")
	}
}

func TestInsideAContainerAServiceIsCalledByNameOnTheSharedNetwork(t *testing.T) {
	f := useSvcDocker(t)
	useFakeDocker(t)
	serviceInContainer = func() bool { return true }
	t.Setenv("UNIRE_CONTAINER_NAME", "unire-main")
	e := newEnv(t)
	e.setup()
	withSearchSource(t, e, "")
	e.do("PUT", "/api/addons", map[string]any{"enabled": []string{"web-search"}})
	waitState(t, e, "web-search", "search", "running")
	if u, _ := e.srv.addonServiceURL("web-search", "search"); u != "http://"+searchSvcName+":8080" {
		t.Errorf("url = %q", u)
	}
	if len(f.joined) == 0 || f.joined[len(f.joined)-1] != "unire-main" {
		t.Errorf("Unire did not join the network: %v", f.joined)
	}
	if strings.Contains(strings.Join(f.container(searchSvcName).args, " "), "-p ") {
		t.Error("a port was published although Unire is on the network")
	}
}

func TestAServiceFollowsTheSettings(t *testing.T) {
	f := useSvcDocker(t)
	useFakeDocker(t)
	e := newEnv(t)
	e.setup()
	withSearchSource(t, e, "")
	e.do("PUT", "/api/addons", map[string]any{"enabled": []string{"web-search"}})
	waitState(t, e, "web-search", "search", "running")
	first := f.container(searchSvcName).hash

	// Another number: the container is replaced, with the new value.
	e.do("PUT", "/api/addons/web-search/settings", map[string]any{"values": map[string]string{"count": "8"}})
	for i := 0; i < 300 && (f.container(searchSvcName) == nil || f.container(searchSvcName).hash == first || f.container(searchSvcName).state != "running"); i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if c := f.container(searchSvcName); c == nil || c.env("RESULTS") != "8" || c.hash == first {
		t.Fatalf("not replaced: %+v", c)
	}

	// External mode: the built-in container is not wanted any more.
	e.do("PUT", "/api/addons/web-search/settings", map[string]any{"values": map[string]string{"mode": "external"}})
	waitState(t, e, "web-search", "search", "off")
	for i := 0; i < 300 && f.container(searchSvcName) != nil; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if f.container(searchSvcName) != nil {
		t.Error("the container is still there in external mode")
	}
	if _, ok := e.srv.addonServiceURL("web-search", "search"); ok {
		t.Error("an off service still has an address")
	}

	// Turning the add-on off removes it too.
	e.do("PUT", "/api/addons/web-search/settings", map[string]any{"values": map[string]string{"mode": "builtin"}})
	waitState(t, e, "web-search", "search", "running")
	e.do("PUT", "/api/addons", map[string]any{"enabled": []string{}})
	waitState(t, e, "web-search", "search", "stopped")
	for i := 0; i < 300 && f.container(searchSvcName) != nil; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if f.container(searchSvcName) != nil {
		t.Error("the container is still there after the add-on was turned off")
	}
}

func TestARestartKeepsARunningServiceAndKeepsItsSecret(t *testing.T) {
	f := useSvcDocker(t)
	useFakeDocker(t)
	e := newEnv(t)
	e.setup()
	withSearchSource(t, e, "")
	e.do("PUT", "/api/addons", map[string]any{"enabled": []string{"web-search"}})
	waitState(t, e, "web-search", "search", "running")
	secret := f.container(searchSvcName).env("SEARXNG_SECRET")
	_, creates := f.count()

	e.restart()
	waitState(t, e, "web-search", "search", "running")
	if _, now := f.count(); now != creates {
		t.Errorf("a restart made the container again (%d -> %d creates)", creates, now)
	}
	if got := f.container(searchSvcName).env("SEARXNG_SECRET"); got != secret {
		t.Error("the instance secret changed")
	}
}

func TestAServiceThatCannotStartIsReported(t *testing.T) {
	f := useSvcDocker(t)
	useFakeDocker(t)
	f.failCreate = true
	e := newEnv(t)
	e.setup()
	withSearchSource(t, e, "")
	e.do("PUT", "/api/addons", map[string]any{"enabled": []string{"web-search"}})
	body := waitState(t, e, "web-search", "search", "failed")
	if !strings.Contains(body, "pull access denied") {
		t.Errorf("the reason is missing: %s", body)
	}
	if _, ok := e.srv.addonServiceURL("web-search", "search"); ok {
		t.Error("a failed service has an address")
	}

	// Without Docker at all it says so instead of failing.
	f.mu.Lock()
	f.failCreate, f.down = false, true
	f.mu.Unlock()
	e.do("PUT", "/api/addons/web-search/settings", map[string]any{"values": map[string]string{"count": "6"}})
	body = waitState(t, e, "web-search", "search", "unavailable")
	if !strings.Contains(body, "Docker socket") {
		t.Errorf("no hint about Docker: %s", body)
	}
}

func TestAServiceThatNeverAnswersFails(t *testing.T) {
	f := useSvcDocker(t)
	useFakeDocker(t)
	f.healthy = false
	e := newEnv(t)
	e.setup()
	withSearchSource(t, e, "")
	e.do("PUT", "/api/addons", map[string]any{"enabled": []string{"web-search"}})
	waitState(t, e, "web-search", "search", "starting")
	if _, ok := e.srv.addonServiceURL("web-search", "search"); ok {
		t.Error("a service that has not answered has an address")
	}
	f.mu.Lock()
	f.healthy = true
	f.mu.Unlock()
	waitState(t, e, "web-search", "search", "running")
}

func TestABadTemplateInAServiceFileIsReported(t *testing.T) {
	useSvcDocker(t)
	useFakeDocker(t)
	e := newEnv(t)
	e.setup()
	withSearchSource(t, e, "")
	p := filepath.Join(e.srv.sourceDir(e.srv.addonSources()[0]), "web-search", "services", "searxng.yml")
	if err := os.WriteFile(p, []byte("x: ${typo}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	e.do("PUT", "/api/addons", map[string]any{"enabled": []string{"web-search"}})
	body := waitState(t, e, "web-search", "search", "failed")
	if !strings.Contains(body, "typo") {
		t.Errorf("the typo is not named: %s", body)
	}
}

func TestSettingsAreSavedValidatedAndSecretsStayHidden(t *testing.T) {
	useSvcDocker(t)
	useFakeDocker(t)
	e := newEnv(t)
	e.setup()
	withSearchSource(t, e, "")

	code, body := e.do("GET", "/api/addons", nil)
	if code != 200 || !strings.Contains(body, `"key":"count"`) || !strings.Contains(body, `"value":"5"`) {
		t.Fatalf("defaults missing: %d %s", code, body)
	}

	code, body = e.do("PUT", "/api/addons/web-search/settings", map[string]any{"values": map[string]string{
		"url": "http://192.168.4.30:8080", "api-key": "top-secret-value", "count": "7"}})
	if code != 200 {
		t.Fatalf("save = %d %s", code, body)
	}
	if strings.Contains(body, "top-secret-value") {
		t.Fatal("the secret was sent back")
	}
	if !strings.Contains(body, `"value":"http://192.168.4.30:8080"`) || !strings.Contains(body, `"value":"7"`) || !strings.Contains(body, `"set":true`) {
		t.Errorf("values not shown: %s", body)
	}
	if v, err := e.srv.vault.Get("addon.web-search.api-key"); err != nil || v != "top-secret-value" {
		t.Errorf("the secret is not in the vault: %q %v", v, err)
	}
	if v, _, _ := e.srv.store.Setting("addon_web-search_api-key"); v != "" {
		t.Error("the secret was written to the plain settings")
	}

	// A save without the secret leaves it; clear removes it; an empty value is the default again.
	e.do("PUT", "/api/addons/web-search/settings", map[string]any{"values": map[string]string{"count": ""}})
	if _, body = e.do("GET", "/api/addons", nil); !strings.Contains(body, `"set":true`) || !strings.Contains(body, `"value":"5"`) {
		t.Errorf("after reset: %s", body)
	}
	e.do("PUT", "/api/addons/web-search/settings", map[string]any{"clear": []string{"api-key"}})
	if e.srv.vault.Has("addon.web-search.api-key") {
		t.Error("the secret was not cleared")
	}

	for name, req := range map[string]map[string]any{
		"not a number": {"values": map[string]string{"count": "many"}},
		"bad url":      {"values": map[string]string{"url": "192.168.4.30"}},
		"bad option":   {"values": map[string]string{"mode": "cloud"}},
		"unknown key":  {"values": map[string]string{"nope": "1"}},
		"clear plain":  {"clear": []string{"count"}},
	} {
		if code, body := e.do("PUT", "/api/addons/web-search/settings", req); code != 400 {
			t.Errorf("%s = %d %s", name, code, body)
		}
	}
	if code, _ := e.do("PUT", "/api/addons/nothing/settings", map[string]any{}); code != 404 {
		t.Errorf("unknown add-on = %d", code)
	}
	// A bad value in one setting saves none of the others.
	e.do("PUT", "/api/addons/web-search/settings", map[string]any{"values": map[string]string{"count": "9", "url": "nope"}})
	if _, body = e.do("GET", "/api/addons", nil); strings.Contains(body, `"value":"9"`) {
		t.Error("a request with a bad value was partly saved")
	}
}
