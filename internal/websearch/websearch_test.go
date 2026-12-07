package websearch

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type fakeProvider struct {
	name string
	res  []Result
	err  error
	hits int
	slow time.Duration
}

func (f *fakeProvider) Name() string { return f.name }
func (f *fakeProvider) Search(ctx context.Context, q string, o Options) ([]Result, error) {
	f.hits++
	if f.slow > 0 {
		select {
		case <-time.After(f.slow):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return f.res, f.err
}

type fakeReader struct {
	name string
	page Page
	err  error
	hits int
}

func (f *fakeReader) Name() string { return f.name }
func (f *fakeReader) Fetch(ctx context.Context, u string, o Options) (Page, error) {
	f.hits++
	return f.page, f.err
}

var hit = []Result{{Title: "Echo Studio", URL: "https://example.com/echo", Snippet: "165 mm wide"}}

func TestSearchUsesTheFirstProviderThatAnswers(t *testing.T) {
	a := &fakeProvider{name: "mine", res: hit}
	b := &fakeProvider{name: "google", res: hit}
	res, used, attempts, err := Search(context.Background(), []Provider{a, b}, "echo studio", Options{})
	if err != nil || used != "mine" || len(res) != 1 || b.hits != 0 || len(attempts) != 1 {
		t.Fatalf("%v %q %+v %d %v", res, used, attempts, b.hits, err)
	}
}

func TestSearchFallsThroughOnErrorsAndEmptyAnswers(t *testing.T) {
	down := &fakeProvider{name: "down", err: errors.New("connection refused")}
	empty := &fakeProvider{name: "empty"}
	ok := &fakeProvider{name: "last", res: hit}
	res, used, attempts, err := Search(context.Background(), []Provider{down, empty, ok}, "q", Options{})
	if err != nil || used != "last" || len(res) != 1 {
		t.Fatalf("%v %q %v", res, used, err)
	}
	if len(attempts) != 3 || attempts[0].Err == nil || !attempts[1].Empty || attempts[2].Err != nil {
		t.Errorf("attempts = %+v", attempts)
	}
}

func TestSearchWhenNothingAnswersExplainsEachProvider(t *testing.T) {
	_, used, attempts, err := Search(context.Background(), []Provider{
		&fakeProvider{name: "a", err: errors.New("refused (401): check the key")},
		&fakeProvider{name: "b"},
	}, "q", Options{})
	if err != nil || used != "" {
		t.Fatalf("%q %v", used, err)
	}
	msg := Failure("The search", attempts)
	if !strings.Contains(msg, "- a: refused (401)") || !strings.Contains(msg, "- b: no results") {
		t.Errorf("failure text:\n%s", msg)
	}
}

func TestSearchChecksItsInput(t *testing.T) {
	if _, _, _, err := Search(context.Background(), nil, "q", Options{}); !errors.Is(err, ErrNone) {
		t.Errorf("no providers = %v", err)
	}
	one := []Provider{&fakeProvider{}}
	if _, _, _, err := Search(context.Background(), one, "  ", Options{}); err == nil {
		t.Error("an empty search was accepted")
	}
}

func TestSearchSkipsASlowProviderAfterItsTimeout(t *testing.T) {
	slow := &fakeProvider{name: "slow", slow: 5 * time.Second, res: hit}
	fast := &fakeProvider{name: "fast", res: hit}
	start := time.Now()
	_, used, attempts, _ := Search(context.Background(), []Provider{slow, fast}, "q", Options{Timeout: 50 * time.Millisecond})
	if used != "fast" || time.Since(start) > 2*time.Second || attempts[0].Err == nil {
		t.Errorf("%q after %v: %+v", used, time.Since(start), attempts)
	}
}

func TestResultsAreCleanedAndCapped(t *testing.T) {
	var in []Result
	in = append(in, Result{Title: "no address"}, Result{URL: "ftp://x/y", Title: "ftp"}, Result{URL: "javascript:alert(1)"})
	for i := 0; i < 20; i++ {
		in = append(in, Result{Title: "T", URL: "https://example.com/" + string(rune('a'+i)), Snippet: strings.Repeat("word ", 200)})
	}
	in = append(in, Result{Title: "dup", URL: "https://example.com/a"})
	out := clean(in, 3)
	if len(out) != 3 {
		t.Fatalf("len = %d", len(out))
	}
	if len([]rune(out[0].Snippet)) > maxSnippet {
		t.Errorf("snippet is %d runes", len([]rune(out[0].Snippet)))
	}
	capped := Options{Count: 99}.Normalize()
	if capped.Count != MaxCount {
		t.Errorf("count = %d", capped.Count)
	}
}

func TestFetchUsesTheFirstReaderWithText(t *testing.T) {
	bad := &fakeReader{name: "jina", err: errors.New("unreachable")}
	thin := &fakeReader{name: "thin", page: Page{Markdown: "  "}}
	good := &fakeReader{name: "builtin", page: Page{Title: "T", Markdown: "text"}}
	page, attempts, err := Fetch(context.Background(), []Reader{bad, thin, good}, "https://example.com/p", Options{})
	if err != nil || page.Markdown != "text" || page.URL != "https://example.com/p" || len(attempts) != 3 {
		t.Fatalf("%+v %+v %v", page, attempts, err)
	}
}

func TestCheckURL(t *testing.T) {
	for _, ok := range []string{"https://example.com/a?b=1", "http://192.168.1.5:8080/x"} {
		if _, err := CheckURL(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "example.com", "file:///etc/passwd", "ftp://x/y", "https://", "https://user:pw@example.com/", "javascript:1"} {
		if _, err := CheckURL(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

func TestFormatting(t *testing.T) {
	out := FormatResults("echo studio", "SearXNG", append(hit, Result{Title: "Second", URL: "https://example.org"}))
	for _, want := range []string{`"echo studio" (from SearXNG)`, "1. Echo Studio", "https://example.com/echo", "165 mm wide", "2. Second", "unire fetch"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	page := FormatPage(Page{Title: "T", URL: "https://x.test/", Markdown: strings.Repeat("a", 800)}, "Jina", 500)
	if !strings.Contains(page, "# T") || !strings.Contains(page, "via Jina") || !strings.Contains(page, "300 more characters") {
		t.Errorf("page:\n%s", page)
	}
	if strings.Contains(FormatPage(Page{URL: "u", Markdown: "short"}, "x", 500), "Cut here") {
		t.Error("a short page was cut")
	}
}

func serve(t *testing.T, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return s
}

func TestSearXNG(t *testing.T) {
	var got string
	s := serve(t, func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.RawQuery
		if r.URL.Path != "/search" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"results": []map[string]string{{"title": "A", "url": "https://a.test/", "content": "about a"}}})
	})
	res, err := SearXNG{Label: "mine", BaseURL: s.URL + "/"}.Search(context.Background(), "echo studio", Options{SafeSearch: true, Language: "en"}.Normalize())
	if err != nil || len(res) != 1 || res[0].Snippet != "about a" {
		t.Fatalf("%+v %v", res, err)
	}
	for _, want := range []string{"q=echo+studio", "format=json", "safesearch=2", "language=en"} {
		if !strings.Contains(got, want) {
			t.Errorf("query %q lacks %q", got, want)
		}
	}
}

func TestSearXNGSaysWhenJSONIsOff(t *testing.T) {
	s := serve(t, func(w http.ResponseWriter, r *http.Request) { http.Error(w, "forbidden", http.StatusForbidden) })
	_, err := SearXNG{Label: "mine", BaseURL: s.URL}.Search(context.Background(), "q", Options{}.Normalize())
	if err == nil || !strings.Contains(err.Error(), "search.formats") {
		t.Errorf("err = %v", err)
	}
	h := serve(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("<html>not json")) })
	if _, err := (SearXNG{Label: "x", BaseURL: h.URL}).Search(context.Background(), "q", Options{}.Normalize()); err == nil {
		t.Error("an HTML answer was accepted")
	}
}

func TestGoogle(t *testing.T) {
	var got string
	s := serve(t, func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.RawQuery
		if r.URL.Query().Get("key") == "bad" {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"message":"API key not valid"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"items":[{"title":"G","link":"https://g.test/","snippet":"about g"}]}`))
	})
	res, err := Google{Label: "google", Key: "k1", CX: "engine", BaseURL: s.URL}.Search(context.Background(), "q", Options{Count: 25, SafeSearch: true, Language: "de-AT"}.Normalize())
	if err != nil || len(res) != 1 || res[0].URL != "https://g.test/" {
		t.Fatalf("%+v %v", res, err)
	}
	for _, want := range []string{"key=k1", "cx=engine", "num=10", "safe=active", "lr=lang_de"} {
		if !strings.Contains(got, want) {
			t.Errorf("query %q lacks %q", got, want)
		}
	}
	_, err = Google{Label: "google", Key: "bad", CX: "e", BaseURL: s.URL}.Search(context.Background(), "q", Options{}.Normalize())
	if err == nil || !strings.Contains(err.Error(), "API key not valid") {
		t.Errorf("err = %v", err)
	}
}

func TestGoogleErrorsDoNotShowTheKey(t *testing.T) {
	_, err := Google{Label: "g", Key: "sekrit-key", CX: "e", BaseURL: "http://127.0.0.1:1"}.Search(context.Background(), "q", Options{}.Normalize())
	if err == nil || strings.Contains(err.Error(), "sekrit-key") {
		t.Errorf("err = %v", err)
	}
}

func TestOllamaSearch(t *testing.T) {
	var auth, body string
	s := serve(t, func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		b := make([]byte, 200)
		n, _ := r.Body.Read(b)
		body = string(b[:n])
		if auth != "Bearer good" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"Unauthorized"}`))
			return
		}
		_, _ = w.Write([]byte(`{"results":[{"title":"O","url":"https://o.test/","content":"about o"}]}`))
	})
	res, err := OllamaSearch{Label: "ollama", Key: "good", BaseURL: s.URL}.Search(context.Background(), "q", Options{Count: 3}.Normalize())
	if err != nil || len(res) != 1 || res[0].Snippet != "about o" || auth != "Bearer good" {
		t.Fatalf("%+v %v %q", res, err, auth)
	}
	if !strings.Contains(body, `"query":"q"`) || !strings.Contains(body, `"max_results":3`) {
		t.Errorf("body = %s", body)
	}
	_, err = OllamaSearch{Label: "ollama", Key: "wrong", BaseURL: s.URL}.Search(context.Background(), "q", Options{}.Normalize())
	if err == nil || !strings.Contains(err.Error(), "401") {
		t.Errorf("err = %v", err)
	}
}

func TestJina(t *testing.T) {
	var path, accept string
	s := serve(t, func(w http.ResponseWriter, r *http.Request) {
		path, accept = r.URL.RequestURI(), r.Header.Get("X-Return-Format")
		_, _ = w.Write([]byte("Title: Echo Studio specs\n\nURL Source: https://example.com/echo\n\nMarkdown Content:\n# Echo Studio\n\n165 mm wide\n"))
	})
	page, err := Jina{Label: "jina", BaseURL: s.URL}.Fetch(context.Background(), "https://example.com/echo?x=1", Options{}.Normalize())
	if err != nil || page.Title != "Echo Studio specs" || !strings.HasPrefix(page.Markdown, "# Echo Studio") {
		t.Fatalf("%+v %v", page, err)
	}
	if path != "/https://example.com/echo?x=1" || accept != "markdown" {
		t.Errorf("asked for %q (%q)", path, accept)
	}
	if p := parseJina("just text", "u"); p.Markdown != "just text" {
		t.Errorf("plain answer = %+v", p)
	}
}
