package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/mistergregg/unire/internal/safe"
)

type errList struct {
	Errors []struct {
		ID                             int64
		Source, Message, Detail, Where string
		Count                          int
		Status                         string
	}
	New int
}

func listErrs(t *testing.T, e *env, q string) errList {
	t.Helper()
	code, body := e.do("GET", "/api/errors"+q, nil)
	if code != 200 {
		t.Fatalf("list = %d %s", code, body)
	}
	var l errList
	if err := json.Unmarshal([]byte(body), &l); err != nil {
		t.Fatal(err)
	}
	return l
}

func TestErrorsAreKeptAndCleaned(t *testing.T) {
	e := newEnv(t)
	e.setup()

	// The page reports a script error: the secret in it must not be stored.
	for i := 0; i < 2; i++ {
		if code, body := e.do("POST", "/api/client-errors", map[string]any{
			"message": "boom with token=abcdef123456789 for me@example.com", "source": "http://x/app.js?v=1", "line": 7,
			"stack": "at f (app.js:7)", "page": "#task=t-123456",
		}); code != 200 {
			t.Fatalf("client error = %d %s", code, body)
		}
	}
	// A panic in a background job is kept too.
	func() {
		defer safe.Recover("a test job", nil)
		panic("kaput")
	}()

	l := listErrs(t, e, "")
	if len(l.Errors) != 2 || l.New != 2 {
		t.Fatalf("errors = %+v", l)
	}
	var browser, server int
	for _, r := range l.Errors {
		switch r.Source {
		case "browser":
			browser++
			if r.Count != 2 {
				t.Errorf("count = %d", r.Count)
			}
			all := r.Message + r.Detail + r.Where
			for _, bad := range []string{"abcdef123456789", "me@example.com", "t-123456", "?v=1"} {
				if strings.Contains(all, bad) {
					t.Errorf("kept %q in %q", bad, all)
				}
			}
			if !strings.Contains(r.Where, "#task") || !strings.Contains(r.Detail, "app.js:7") {
				t.Errorf("lost the page or place: %+v", r)
			}
		case "server":
			server++
			if !strings.Contains(r.Message, "kaput") || r.Where != "a test job" {
				t.Errorf("panic = %+v", r)
			}
		}
	}
	if browser != 1 || server != 1 {
		t.Fatalf("sources: %+v", l)
	}

	id := l.Errors[0].ID
	if code, _ := e.do("POST", "/api/errors/"+strconv.FormatInt(id, 10)+"/status", map[string]string{"status": "fixed"}); code != 200 {
		t.Fatalf("status = %d", code)
	}
	if got := listErrs(t, e, "?status=new"); len(got.Errors) != 1 {
		t.Fatalf("new after fixing one: %+v", got)
	}
	if code, _ := e.do("POST", "/api/errors/999/status", map[string]string{"status": "seen"}); code != http.StatusNotFound {
		t.Errorf("missing = %d", code)
	}
	if code, _ := e.do("DELETE", "/api/errors/"+strconv.FormatInt(id, 10), nil); code != 200 {
		t.Fatalf("delete = %d", code)
	}
	if got := listErrs(t, e, ""); len(got.Errors) != 1 {
		t.Fatalf("after delete: %+v", got)
	}
}

func TestErrorsNeedLogin(t *testing.T) {
	e := newEnv(t)
	for _, c := range []struct{ m, p string }{{"GET", "/api/errors"}, {"POST", "/api/client-errors"}, {"DELETE", "/api/errors/1"}} {
		if code, _ := e.do(c.m, c.p, map[string]string{}); code != http.StatusUnauthorized {
			t.Errorf("%s %s = %d", c.m, c.p, code)
		}
	}
}

func TestRecordErrorsMiddleware(t *testing.T) {
	e := newEnv(t)
	e.setup()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /boom/{id}", func(w http.ResponseWriter, r *http.Request) { writeErr(w, 500, "disk on fire") })
	mux.HandleFunc("GET /panic", func(http.ResponseWriter, *http.Request) { panic("handler broke") })
	mux.HandleFunc("GET /fine", func(w http.ResponseWriter, r *http.Request) { writeErr(w, 400, "bad input") })
	h := e.srv.recordErrors(mux)
	for _, p := range []string{"/boom/42", "/boom/43", "/panic", "/fine"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", p, nil))
		want := 500
		if p == "/fine" {
			want = 400
		}
		if rec.Code != want {
			t.Errorf("%s = %d, want %d", p, rec.Code, want)
		}
	}
	l := listErrs(t, e, "")
	if len(l.Errors) != 2 {
		t.Fatalf("errors = %+v", l.Errors)
	}
	for _, r := range l.Errors {
		if strings.Contains(r.Where, "42") || strings.Contains(r.Message, "/boom/42") {
			t.Errorf("an id leaked: %+v", r)
		}
		if r.Where == "GET /boom/{id}" && r.Count != 2 {
			t.Errorf("same route twice should count 2: %+v", r)
		}
	}
}
