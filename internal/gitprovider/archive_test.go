package gitprovider

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const (
	archSHA     = "0123456789abcdef0123456789abcdef01234567"
	archMainSHA = "fedcba9876543210fedcba9876543210fedcba98"
	archBytes   = "\x1f\x8bfake-tarball-bytes"
)

type archiveCase struct {
	typ        string
	authHeader string
	authValue  string
	// routes maps an escaped request URI (path plus query) to a reply.
	routes map[string]string
	// archive is the escaped URI of the tarball for archSHA.
	archive string
}

func archiveCases() []archiveCase {
	return []archiveCase{
		{
			typ: "github", authHeader: "Authorization", authValue: "Bearer tok",
			routes: map[string]string{
				"/api/v3/repos/o/r":                     `{"default_branch":"main"}`,
				"/api/v3/repos/o/r/commits/main":        `{"sha":"` + archMainSHA + `"}`,
				"/api/v3/repos/o/r/commits/feature%2Fx": `{"sha":"` + archSHA + `"}`,
			},
			archive: "/api/v3/repos/o/r/tarball/" + archSHA,
		},
		{
			typ: "gitea", authHeader: "Authorization", authValue: "token tok",
			routes: map[string]string{
				"/api/v1/repos/o/r/commits?files=false&limit=1&stat=false&verification=false":                 `[{"sha":"` + archMainSHA + `"}]`,
				"/api/v1/repos/o/r/commits?files=false&limit=1&sha=feature%2Fx&stat=false&verification=false": `[{"sha":"` + archSHA + `"}]`,
			},
			archive: "/api/v1/repos/o/r/archive/" + archSHA + ".tar.gz",
		},
		{
			typ: "gitlab", authHeader: "PRIVATE-TOKEN", authValue: "tok",
			routes: map[string]string{
				"/api/v4/projects/o%2Fr":                                `{"default_branch":"main"}`,
				"/api/v4/projects/o%2Fr/repository/commits/main":        `{"id":"` + archMainSHA + `"}`,
				"/api/v4/projects/o%2Fr/repository/commits/feature%2Fx": `{"id":"` + archSHA + `"}`,
			},
			archive: "/api/v4/projects/o%2Fr/repository/archive.tar.gz?sha=" + archSHA,
		},
	}
}

func archiveServer(t *testing.T, c archiveCase) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(c.authHeader) != c.authValue {
			http.Error(w, `{"message":"bad token"}`, http.StatusUnauthorized)
			return
		}
		uri := r.URL.EscapedPath()
		if r.URL.RawQuery != "" {
			uri += "?" + r.URL.Query().Encode() // sorted, so tests need not guess the order
		}
		if uri == c.archive {
			w.Header().Set("Content-Type", "application/gzip")
			w.Write([]byte(archBytes))
			return
		}
		body, ok := c.routes[uri]
		if !ok {
			t.Logf("%s: no route for %s", c.typ, uri)
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func newArchiver(t *testing.T, typ, base, token string) Archiver {
	t.Helper()
	p, err := New(Config{Type: typ, BaseURL: base, Token: token})
	if err != nil {
		t.Fatal(err)
	}
	a, err := AsArchiver(p)
	if err != nil {
		t.Fatalf("%s: AsArchiver: %v", typ, err)
	}
	return a
}

func TestArchiver(t *testing.T) {
	ctx := context.Background()
	for _, c := range archiveCases() {
		t.Run(c.typ, func(t *testing.T) {
			srv := archiveServer(t, c)
			a := newArchiver(t, c.typ, srv.URL, "tok")

			if got, err := a.Head(ctx, "o/r", ""); err != nil || got != archMainSHA {
				t.Errorf("Head default = %q, %v; want %q", got, err, archMainSHA)
			}
			if got, err := a.Head(ctx, "o/r", "feature/x"); err != nil || got != archSHA {
				t.Errorf("Head feature/x = %q, %v; want %q", got, err, archSHA)
			}

			rc, err := a.Archive(ctx, "o/r", archSHA)
			if err != nil {
				t.Fatalf("Archive: %v", err)
			}
			b, err := io.ReadAll(rc)
			rc.Close()
			if err != nil || string(b) != archBytes {
				t.Errorf("Archive bytes = %q, %v; want %q", b, err, archBytes)
			}

			// Unknown ref and unknown commit are 404s.
			if _, err := a.Head(ctx, "o/r", "nope"); !hasStatus(err, http.StatusNotFound) {
				t.Errorf("Head nope: want 404 error, got %v", err)
			}
			if _, err := a.Archive(ctx, "o/r", archMainSHA); !hasStatus(err, http.StatusNotFound) {
				t.Errorf("Archive missing: want 404 error, got %v", err)
			}

			// A bad token is refused for both calls.
			bad := newArchiver(t, c.typ, srv.URL, "wrong")
			if _, err := bad.Head(ctx, "o/r", ""); !hasStatus(err, http.StatusUnauthorized) {
				t.Errorf("Head bad token: want 401 error, got %v", err)
			}
			_, err = bad.Archive(ctx, "o/r", archSHA)
			if !hasStatus(err, http.StatusUnauthorized) || !strings.Contains(err.Error(), "bad token") {
				t.Errorf("Archive bad token: want 401 with reason, got %v", err)
			}
		})
	}
}

func TestArchiverRejectsBadInput(t *testing.T) {
	ctx := context.Background()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("request sent for bad input: %s", r.URL)
	}))
	defer srv.Close()
	for _, typ := range []string{"github", "gitea", "gitlab"} {
		a := newArchiver(t, typ, srv.URL, "tok")
		if _, err := a.Head(ctx, "", "main"); err == nil {
			t.Errorf("%s: Head with empty repo: want error", typ)
		}
		for _, ref := range []string{"a b", "a..b", "-x"} {
			if _, err := a.Head(ctx, "o/r", ref); err == nil {
				t.Errorf("%s: Head(%q): want error", typ, ref)
			}
			if _, err := a.Archive(ctx, "o/r", ref); err == nil {
				t.Errorf("%s: Archive(%q): want error", typ, ref)
			}
		}
		if _, err := a.Archive(ctx, "o/r", ""); err == nil {
			t.Errorf("%s: Archive with empty sha: want error", typ)
		}
		if _, err := a.Archive(ctx, "", archSHA); err == nil {
			t.Errorf("%s: Archive with empty repo: want error", typ)
		}
	}
}

type plainProvider struct{}

func (plainProvider) TestConnection(context.Context) (string, error)    { return "", nil }
func (plainProvider) ListRepos(context.Context, string) ([]Repo, error) { return nil, nil }

func TestAsArchiver(t *testing.T) {
	for _, typ := range []string{"github", "gitea", "forgejo", "gitlab"} {
		p, err := New(Config{Type: typ, BaseURL: "http://127.0.0.1:1", Token: "tok"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := AsArchiver(p); err != nil {
			t.Errorf("%s: AsArchiver: %v", typ, err)
		}
	}
	if _, err := AsArchiver(plainProvider{}); err == nil || !strings.Contains(err.Error(), "plainProvider") {
		t.Errorf("AsArchiver(plain) = %v; want an error naming the type", err)
	}
}

func TestGitHubWithoutATokenSendsNoAuthorization(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Header.Get("Authorization"))
		w.Write([]byte(`{"sha":"abc"}`))
	}))
	defer srv.Close()
	p, err := New(Config{Type: "github", BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	ar, _ := AsArchiver(p)
	if _, err := ar.Head(context.Background(), "greg/addons", "main"); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != "" {
		t.Errorf("Authorization sent without a token: %q", got)
	}
}
