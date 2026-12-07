package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// fakeSearXNG answers like SearXNG's JSON API and counts its requests.
func fakeSearXNG(t *testing.T, title string, hits *atomic.Int32) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits != nil {
			hits.Add(1)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"results": []map[string]string{{"title": title, "url": "https://example.com/" + title, "content": "about " + title}}})
	}))
	t.Cleanup(s.Close)
	return s
}

func webCall(e *env, tool, args string) string {
	return webTools{e.srv}.Call(context.Background(), tool, args)
}

func saveWS(t *testing.T, e *env, body map[string]any) (int, string) {
	t.Helper()
	return e.do("PUT", "/api/websearch", body)
}

func TestWebSearchIsNotOfferedUntilItIsSetUp(t *testing.T) {
	e := newEnv(t)
	e.setup()
	if e.srv.webOffered() {
		t.Fatal("a fresh install offers web search")
	}
	code, body := e.do("GET", "/api/websearch", nil)
	if code != 200 || !strings.Contains(body, `"offered":false`) || !strings.Contains(body, "turn on the Web search add-on") {
		t.Fatalf("defaults: %d %s", code, body)
	}
	if out := webCall(e, "search", "anything"); !strings.Contains(out, "not set up") || !strings.Contains(out, "Web search add-on") {
		t.Errorf("answer = %q", out)
	}

	fake := fakeSearXNG(t, "A", nil)
	if code, body := saveWS(t, e, map[string]any{"search": []map[string]any{{"id": "mine", "kind": "searxng", "enabled": true, "url": fake.URL}}}); code != 200 {
		t.Fatalf("save = %d %s", code, body)
	}
	if !e.srv.webOffered() {
		t.Error("a ready external provider does not offer the tools")
	}
}

func TestSearchTriesProvidersInOrderAndFallsThrough(t *testing.T) {
	e := newEnv(t)
	e.setup()
	var downHits, goodHits atomic.Int32
	down := fakeSearXNG(t, "down", &downHits)
	downURL := down.URL
	down.Close() // nothing listens there any more
	good := fakeSearXNG(t, "good", &goodHits)
	var otherHits atomic.Int32
	other := fakeSearXNG(t, "never", &otherHits)

	save := func(order ...string) {
		t.Helper()
		providers := map[string]map[string]any{
			"down":  {"id": "down", "kind": "searxng", "enabled": true, "name": "Down", "url": downURL},
			"good":  {"id": "good", "kind": "searxng", "enabled": true, "name": "Good", "url": good.URL},
			"off":   {"id": "off", "kind": "searxng", "enabled": false, "name": "Off", "url": other.URL},
			"third": {"id": "third", "kind": "searxng", "enabled": true, "name": "Third", "url": other.URL},
		}
		var list []map[string]any
		for _, id := range order {
			list = append(list, providers[id])
		}
		if code, body := saveWS(t, e, map[string]any{"search": list}); code != 200 {
			t.Fatalf("save = %d %s", code, body)
		}
	}
	save("down", "off", "good", "third")
	out := webCall(e, "search", `"echo studio"`)
	if !strings.Contains(out, "from Good") || !strings.Contains(out, "https://example.com/good") || !strings.Contains(out, "about good") {
		t.Fatalf("answer:\n%s", out)
	}
	if goodHits.Load() != 1 {
		t.Errorf("good was asked %d times", goodHits.Load())
	}
	if otherHits.Load() != 0 {
		t.Errorf("a disabled provider, or one after the answer, was asked %d times", otherHits.Load())
	}

	// The order is the owner's: put Good first and Down is not asked at all.
	goodHits.Store(0)
	save("good", "down")
	if out := webCall(e, "search", "q"); !strings.Contains(out, "from Good") || downHits.Load() != 0 {
		t.Errorf("order not followed:\n%s", out)
	}

	// Nothing answers: each provider is explained.
	save("down")
	out = webCall(e, "search", "q")
	if !strings.Contains(out, "found nothing") || !strings.Contains(out, "- Down:") {
		t.Errorf("failure text:\n%s", out)
	}
}

func TestAProviderThatIsNotSetUpIsSkippedWithAReason(t *testing.T) {
	e := newEnv(t)
	e.setup()
	good := fakeSearXNG(t, "good", nil)
	save := map[string]any{"search": []map[string]any{
		{"id": "g", "kind": "google", "enabled": true, "name": "Google"},
		{"id": "o", "kind": "ollama", "enabled": true, "name": "Ollama"},
		{"id": "mine", "kind": "searxng", "enabled": true, "name": "Mine", "url": good.URL},
	}}
	if code, body := saveWS(t, e, save); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	if out := webCall(e, "search", "q"); !strings.Contains(out, "from Mine") {
		t.Errorf("the ready provider was not used:\n%s", out)
	}
	_, body := e.do("GET", "/api/websearch", nil)
	if !strings.Contains(body, "needs an API key and a search engine id") || !strings.Contains(body, "needs an ollama.com API key") {
		t.Errorf("reasons missing: %s", body)
	}
}

func TestKeysAreKeptInTheVaultAndNeverSentBack(t *testing.T) {
	e := newEnv(t)
	e.setup()
	var gotAuth atomic.Value
	ollama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth.Store(r.Header.Get("Authorization"))
		_, _ = w.Write([]byte(`{"results":[{"title":"O","url":"https://o.test/","content":"from ollama"}]}`))
	}))
	t.Cleanup(ollama.Close)
	cfg := func() map[string]any {
		return map[string]any{"search": []map[string]any{{"id": "oll", "kind": "ollama", "enabled": true, "url": ollama.URL}}}
	}
	body := cfg()
	body["keys"] = map[string]string{"oll": "ollama-key-123"}
	code, resp := saveWS(t, e, body)
	if code != 200 || strings.Contains(resp, "ollama-key-123") || !strings.Contains(resp, `"hasKey":true`) {
		t.Fatalf("%d %s", code, resp)
	}
	if v, err := e.srv.vault.Get("websearch.oll"); err != nil || v != "ollama-key-123" {
		t.Fatalf("vault: %q %v", v, err)
	}
	if v, _, _ := e.srv.store.Setting("websearch"); strings.Contains(v, "ollama-key-123") {
		t.Fatal("the key is in the plain setting")
	}
	if out := webCall(e, "search", "q"); !strings.Contains(out, "from ollama") || gotAuth.Load() != "Bearer ollama-key-123" {
		t.Errorf("auth %v:\n%s", gotAuth.Load(), out)
	}

	// Saving again without the key keeps it; clearKeys removes it.
	if code, _ := saveWS(t, e, cfg()); code != 200 || !e.srv.vault.Has("websearch.oll") {
		t.Error("a save without the key lost it")
	}
	clear := cfg()
	clear["clearKeys"] = []string{"oll"}
	saveWS(t, e, clear)
	if e.srv.vault.Has("websearch.oll") {
		t.Error("the key was not cleared")
	}

	// A provider that leaves the list takes its key with it.
	body = cfg()
	body["keys"] = map[string]string{"oll": "again"}
	saveWS(t, e, body)
	saveWS(t, e, map[string]any{"search": []map[string]any{}})
	if e.srv.vault.Has("websearch.oll") {
		t.Error("a removed provider's key stayed in the vault")
	}
}

func TestWebSearchConfigIsValidated(t *testing.T) {
	e := newEnv(t)
	e.setup()
	one := func(p map[string]any) map[string]any { return map[string]any{"search": []map[string]any{p}} }
	for name, body := range map[string]map[string]any{
		"bad id":          one(map[string]any{"id": "Bad Id", "kind": "searxng", "url": "http://x"}),
		"unknown kind":    one(map[string]any{"id": "a", "kind": "bing"}),
		"fetch kind":      one(map[string]any{"id": "a", "kind": "jina"}),
		"searxng no url":  one(map[string]any{"id": "a", "kind": "searxng", "enabled": true}),
		"bad url":         one(map[string]any{"id": "a", "kind": "searxng", "url": "ftp://x", "enabled": true}),
		"duplicate":       {"search": []map[string]any{{"id": "a", "kind": "google"}, {"id": "a", "kind": "google"}}},
		"count":           {"count": 50},
		"timeout":         {"timeoutSeconds": 1},
		"page length":     {"maxChars": 10},
		"key for nothing": {"keys": map[string]string{"ghost": "x"}},
		"jina no url":     {"fetch": []map[string]any{{"id": "j", "kind": "jina", "enabled": true}}},
	} {
		if code, resp := saveWS(t, e, body); code != 400 {
			t.Errorf("%s = %d %s", name, code, resp)
		}
	}
	if code, _ := saveWS(t, e, map[string]any{}); code != 200 {
		t.Errorf("an empty configuration must be accepted (it is the defaults): %d", code)
	}
}

func TestFetchUsesJinaFirstThenTheBuiltInReader(t *testing.T) {
	e := newEnv(t)
	e.setup()
	var jinaUp atomic.Bool
	jinaUp.Store(true)
	jina := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !jinaUp.Load() {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte("Title: From Jina\n\nMarkdown Content:\n# Jina text\n"))
	}))
	t.Cleanup(jina.Close)
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html><head><title>Direct</title></head><body><h1>Direct text</h1><p>read by Unire itself</p></body></html>"))
	}))
	t.Cleanup(page.Close)
	e.srv.httpClient = page.Client() // so the built-in reader can reach the local test page
	if code, body := saveWS(t, e, map[string]any{"fetch": []map[string]any{
		{"id": "jina", "kind": "jina", "enabled": true, "name": "My Jina", "url": jina.URL},
		{"id": "builtin", "kind": "builtin", "enabled": true},
	}}); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	if out := webCall(e, "fetch", page.URL+"/x"); !strings.Contains(out, "Jina text") || !strings.Contains(out, "via My Jina") {
		t.Errorf("first reader not used:\n%s", out)
	}
	jinaUp.Store(false)
	if out := webCall(e, "fetch", page.URL+"/x"); !strings.Contains(out, "Direct text") || !strings.Contains(out, "via Built-in reader") {
		t.Errorf("did not fall through:\n%s", out)
	}
	for _, bad := range []string{"", "not a url", "file:///etc/passwd", "https://user:pw@example.com/"} {
		if out := webCall(e, "fetch", bad); !strings.HasPrefix(out, "unire: ") {
			t.Errorf("fetch %q = %q", bad, out)
		}
	}
}

func TestTheBuiltInReaderRefusesPrivateAddresses(t *testing.T) {
	e := newEnv(t)
	e.setup()
	secret := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("<html><body><p>an internal admin page</p></body></html>"))
	}))
	t.Cleanup(secret.Close)
	// No test client here: the real guarded client is used.
	out := webCall(e, "fetch", secret.URL)
	if strings.Contains(out, "internal admin page") || !strings.Contains(out, "private network address") {
		t.Errorf("a private address was read:\n%s", out)
	}
}

func TestTheBuiltInSearchUsesTheAddonService(t *testing.T) {
	useSvcDocker(t)
	useFakeDocker(t)
	e := newEnv(t)
	e.setup()
	withSearchSource(t, e, "")
	engine := fakeSearXNG(t, "inside", nil)

	if e.srv.webOffered() {
		t.Fatal("offered before the add-on is on")
	}
	e.do("PUT", "/api/addons", map[string]any{"enabled": []string{"web-search"}})
	waitState(t, e, "web-search", "search", "running")
	if !e.srv.webOffered() {
		t.Fatal("not offered with the add-on on")
	}
	// The fake Docker has no real container: point the service at the fake engine.
	e.srv.addonSvc.set(serviceName("web-search", "search"), serviceState{State: svcRunning, URL: engine.URL})
	if out := webCall(e, "search", "q"); !strings.Contains(out, "from SearXNG (built-in)") || !strings.Contains(out, "about inside") {
		t.Errorf("answer:\n%s", out)
	}
}

func TestWebSearchTestRunsWhatAnAgentWouldGet(t *testing.T) {
	e := newEnv(t)
	e.setup()
	fake := fakeSearXNG(t, "tested", nil)
	if code, body := saveWS(t, e, map[string]any{"search": []map[string]any{{"id": "mine", "kind": "searxng", "enabled": true, "name": "Mine", "url": fake.URL}}}); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	code, body := e.do("POST", "/api/websearch/test", map[string]string{"tool": "search", "args": "echo studio"})
	if code != 200 || !strings.Contains(body, "from Mine") || !strings.Contains(body, "about tested") {
		t.Fatalf("test search = %d %s", code, body)
	}
	// A page that cannot be read says why, instead of an error status.
	code, body = e.do("POST", "/api/websearch/test", map[string]string{"tool": "fetch", "args": "not a url"})
	if code != 200 || !strings.Contains(body, "unire: ") {
		t.Errorf("test fetch = %d %s", code, body)
	}
	for name, req := range map[string]map[string]string{
		"other tool": {"tool": "share", "args": "x"},
		"no args":    {"tool": "search", "args": "  "},
	} {
		if code, _ := e.do("POST", "/api/websearch/test", req); code != 400 {
			t.Errorf("%s = %d", name, code)
		}
	}
	if code, _ := e.do("POST", "/api/websearch/test", map[string]string{"tool": "search", "args": "x"}, true); code != 403 && code != 401 {
		t.Errorf("without the CSRF header = %d", code)
	}
}

func TestAListLeftOutOfASaveKeepsItsDefault(t *testing.T) {
	e := newEnv(t)
	e.setup()
	fake := fakeSearXNG(t, "x", nil)
	saveWS(t, e, map[string]any{"search": []map[string]any{{"id": "mine", "kind": "searxng", "enabled": true, "url": fake.URL}}})
	if c := e.srv.wsConfig(); len(c.Fetch) != 1 || c.Fetch[0].Kind != kindBuiltin {
		t.Errorf("fetch list left out = %+v", c.Fetch)
	}
	saveWS(t, e, map[string]any{"fetch": []map[string]any{}})
	if c := e.srv.wsConfig(); len(c.Fetch) != 0 || len(c.Search) != 1 || c.Search[0].Kind != kindAddonSearXNG {
		t.Errorf("an explicit empty list must stay empty, and a left-out one default: %+v", c)
	}
}

func TestSafeSearchStaysOnWhenLeftOutOfASave(t *testing.T) {
	e := newEnv(t)
	e.setup()
	saveWS(t, e, map[string]any{"count": 3})
	if !e.srv.wsConfig().SafeSearch {
		t.Error("leaving safeSearch out turned it off")
	}
	saveWS(t, e, map[string]any{"safeSearch": false})
	if e.srv.wsConfig().SafeSearch {
		t.Error("safeSearch: false was not kept")
	}
	saveWS(t, e, map[string]any{"safeSearch": true})
	if !e.srv.wsConfig().SafeSearch {
		t.Error("safeSearch: true was not kept")
	}
}
