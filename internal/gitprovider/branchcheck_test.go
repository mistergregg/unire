package gitprovider

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestGitHubBranchReady(t *testing.T) {
	hasBranch := true
	cmpReply := `{"status":"ahead","ahead_by":2}`
	openPRs := `[]`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.EscapedPath() {
		case "GET /api/v3/repos/o/r":
			w.Write([]byte(`{"default_branch":"main"}`))
		case "GET /api/v3/repos/o/r/branches/agent%2Fx":
			if !hasBranch {
				http.Error(w, `{"message":"Branch not found"}`, 404)
				return
			}
			w.Write([]byte(`{"name":"agent/x"}`))
		case "GET /api/v3/repos/o/r/compare/main...agent%2Fx":
			w.Write([]byte(cmpReply))
		case "GET /api/v3/repos/o/r/pulls":
			w.Write([]byte(openPRs))
		default:
			http.Error(w, `{"message":"no route"}`, 404)
		}
	}))
	defer srv.Close()

	p, err := New(Config{Type: "github", BaseURL: srv.URL, Token: "t"})
	if err != nil {
		t.Fatal(err)
	}
	c, ok := AsBranchChecker(p)
	if !ok {
		t.Fatal("GitHub implements BranchChecker")
	}
	ctx := context.Background()

	if ready, err := c.BranchReady(ctx, "o/r", "agent/x", ""); err != nil || !ready {
		t.Fatalf("ahead branch = %v, %v; want true", ready, err)
	}
	if ready, err := c.BranchReady(ctx, "o/r", "main", ""); err != nil || ready {
		t.Fatalf("default branch = %v, %v; want false", ready, err)
	}

	openPRs = `[{"number":5,"state":"open"}]`
	if ready, err := c.BranchReady(ctx, "o/r", "agent/x", ""); err != nil || ready {
		t.Fatalf("branch with external open PR = %v, %v; want false", ready, err)
	}
	openPRs = `[]`

	cmpReply = `{"status":"identical","ahead_by":0}`
	if ready, err := c.BranchReady(ctx, "o/r", "agent/x", ""); err != nil || ready {
		t.Fatalf("merged/identical branch = %v, %v; want false", ready, err)
	}
	cmpReply = `{"status":"ahead","ahead_by":2}`

	hasBranch = false
	if ready, err := c.BranchReady(ctx, "o/r", "agent/x", ""); err != nil || ready {
		t.Fatalf("deleted or renamed branch = %v, %v; want false", ready, err)
	}
}

func TestGiteaAndGitLabBranchReady(t *testing.T) {
	for _, tc := range []struct {
		typ string
		h   http.HandlerFunc
	}{
		{
			typ: "gitea",
			h: func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET /api/v1/repos/o/r":
					w.Write([]byte(`{"default_branch":"main"}`))
				case "GET /api/v1/repos/o/r/branches/agent/x":
					w.Write([]byte(`{"commit":{"id":"headsha"}}`))
				case "GET /api/v1/repos/o/r/branches/main":
					w.Write([]byte(`{"commit":{"id":"mainsha"}}`))
				case "GET /api/v1/repos/o/r/pulls":
					w.Write([]byte(`[]`))
				default:
					http.Error(w, `{"message":"not found"}`, 404)
				}
			},
		},
		{
			typ: "gitlab",
			h: func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.EscapedPath() {
				case "GET /api/v4/projects/o%2Fr":
					w.Write([]byte(`{"default_branch":"main"}`))
				case "GET /api/v4/projects/o%2Fr/repository/branches/agent%2Fx":
					w.Write([]byte(`{"name":"agent/x"}`))
				case "GET /api/v4/projects/o%2Fr/repository/compare":
					w.Write([]byte(`{"commits":[{"id":"abc"}]}`))
				case "GET /api/v4/projects/o%2Fr/merge_requests":
					w.Write([]byte(`[]`))
				default:
					http.Error(w, `{"message":"not found"}`, 404)
				}
			},
		},
	} {
		t.Run(tc.typ, func(t *testing.T) {
			srv := httptest.NewServer(tc.h)
			defer srv.Close()
			p, err := New(Config{Type: tc.typ, BaseURL: srv.URL, Token: "t"})
			if err != nil {
				t.Fatal(err)
			}
			c, ok := AsBranchChecker(p)
			if !ok {
				t.Fatalf("%s implements BranchChecker", tc.typ)
			}
			ctx := context.Background()
			if ready, err := c.BranchReady(ctx, "o/r", "agent/x", ""); err != nil || !ready {
				t.Fatalf("existing branch = %v, %v", ready, err)
			}
			if ready, err := c.BranchReady(ctx, "o/r", "agent/gone", ""); err != nil || ready {
				t.Fatalf("missing branch = %v, %v", ready, err)
			}
			if ready, err := c.BranchReady(ctx, "o/r", "main", ""); err != nil || ready {
				t.Fatalf("default branch = %v, %v", ready, err)
			}
		})
	}
}
