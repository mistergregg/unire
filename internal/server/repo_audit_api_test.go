package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mistergregg/unire/internal/gitprovider"
	"github.com/mistergregg/unire/internal/store"
)

func TestAuditReposHTTPAndBrokeredTool(t *testing.T) {
	e := newEnv(t)
	e.setup()

	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v3/user":
			w.Write([]byte(`{"login":"greg"}`))
		case "/api/v3/user/repos":
			w.Write([]byte(`[
				{"full_name":"greg/unire","private":false,"default_branch":"main","clone_url":"https://example/unire.git"},
				{"full_name":"greg/secret","private":true,"default_branch":"main","clone_url":"https://example/secret.git"}
			]`))
		case "/api/v3/repos/greg/unire":
			w.Write([]byte(`{"full_name":"greg/unire","private":false,"default_branch":"main"}`))
		case "/api/v3/repos/greg/unire/branches/main":
			w.Write([]byte(`{"name":"main","protected":true}`))
		case "/api/v3/repos/greg/unire/rules/branches/main":
			w.Write([]byte(`[{"type":"deletion"},{"type":"non_fast_forward"},{"type":"pull_request","parameters":{"required_approving_review_count":0}}]`))
		case "/api/v3/repos/greg/unire/collaborators":
			w.Write([]byte(`[{"login":"greg","permissions":{"admin":true}}]`))
		case "/api/v3/repos/greg/secret":
			w.Write([]byte(`{"full_name":"greg/secret","private":true,"default_branch":"main"}`))
		case "/api/v3/repos/greg/secret/branches/main":
			w.Write([]byte(`{"name":"main","protected":false}`))
		case "/api/v3/repos/greg/secret/rules/branches/main":
			w.Write([]byte(`[]`))
		case "/api/v3/repos/greg/secret/collaborators":
			http.Error(w, `{"message":"Forbidden"}`, http.StatusForbidden)
		default:
			http.Error(w, `{"message":"not found"}`, http.StatusNotFound)
		}
	}))
	defer api.Close()

	if code, body := e.do("POST", "/api/servers", map[string]any{"name": "gh", "type": "github", "baseUrl": api.URL, "token": "t"}); code != http.StatusCreated {
		t.Fatalf("add = %d %s", code, body)
	}

	// HTTP endpoint: list and audit all visible repos on the server.
	code, body := e.do("POST", "/api/servers/gh/audit-repos", nil)
	if code != 200 {
		t.Fatalf("audit = %d %s", code, body)
	}
	var res struct {
		Audits    []gitprovider.RepoAudit `json:"audits"`
		Total     int                     `json:"total"`
		Truncated bool                    `json:"truncated"`
	}
	if err := json.Unmarshal([]byte(body), &res); err != nil {
		t.Fatal(err)
	}
	if res.Total != 2 || res.Truncated || len(res.Audits) != 2 {
		t.Fatalf("unexpected audit response: %+v", res)
	}
	if !res.Audits[0].Protection.Protected || res.Audits[1].Protection.Protected || !res.Audits[1].Private {
		t.Fatalf("unexpected audits: %+v", res.Audits)
	}

	// HTTP endpoint: audit a single named repo.
	code, body = e.do("POST", "/api/servers/gh/audit-repos", map[string]string{"repo": "greg/secret"})
	if code != 200 || !strings.Contains(body, `"greg/secret"`) {
		t.Fatalf("single audit = %d %s", code, body)
	}

	// Brokered tool: no target defaults to session repos, then "all" audits every visible repo.
	ctx := context.Background()
	sessionOut := e.srv.AuditRepos(ctx, "", []store.RepoRef{{ServerID: "gh", FullName: "greg/unire"}})
	if !strings.Contains(sessionOut, "greg/unire") || strings.Contains(sessionOut, "greg/secret") {
		t.Fatalf("session audit = %s", sessionOut)
	}
	allOut := e.srv.AuditRepos(ctx, "all", []store.RepoRef{{ServerID: "gh", FullName: "greg/unire"}})
	if !strings.Contains(allOut, "greg/unire") || !strings.Contains(allOut, "greg/secret") || !strings.Contains(allOut, "NONE (default branch is unprotected)") {
		t.Fatalf("all audit = %s", allOut)
	}
	byShort := e.srv.AuditRepos(ctx, "secret", nil)
	if !strings.Contains(byShort, "greg/secret (private") {
		t.Fatalf("short-name audit = %s", byShort)
	}
}

func TestAuditReposHTTPTruncatesLargeLists(t *testing.T) {
	e := newEnv(t)
	e.setup()

	var repos []map[string]any
	for i := 1; i <= maxAuditRepos+3; i++ {
		repos = append(repos, map[string]any{
			"full_name":      fmt.Sprintf("greg/r%02d", i),
			"private":        true,
			"default_branch": "main",
		})
	}
	listJSON, _ := json.Marshal(repos)

	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v3/user":
			w.Write([]byte(`{"login":"greg"}`))
		case r.URL.Path == "/api/v3/user/repos":
			w.Write(listJSON)
		case strings.HasSuffix(r.URL.Path, "/branches/main"):
			w.Write([]byte(`{"name":"main","protected":false}`))
		case strings.Contains(r.URL.Path, "/rules/branches/"):
			w.Write([]byte(`[]`))
		case strings.HasSuffix(r.URL.Path, "/collaborators"):
			w.Write([]byte(`[]`))
		case strings.HasPrefix(r.URL.Path, "/api/v3/repos/greg/r"):
			name := strings.TrimPrefix(r.URL.Path, "/api/v3/repos/")
			fmt.Fprintf(w, `{"full_name":%q,"private":true,"default_branch":"main"}`, name)
		default:
			http.Error(w, `{}`, http.StatusNotFound)
		}
	}))
	defer api.Close()

	if code, body := e.do("POST", "/api/servers", map[string]any{"name": "gh", "type": "github", "baseUrl": api.URL, "token": "t"}); code != http.StatusCreated {
		t.Fatalf("add = %d %s", code, body)
	}
	code, body := e.do("POST", "/api/servers/gh/audit-repos", nil)
	if code != 200 {
		t.Fatalf("audit = %d %s", code, body)
	}
	var res struct {
		Audits    []gitprovider.RepoAudit `json:"audits"`
		Total     int                     `json:"total"`
		Truncated bool                    `json:"truncated"`
	}
	if err := json.Unmarshal([]byte(body), &res); err != nil {
		t.Fatal(err)
	}
	if !res.Truncated || res.Total != maxAuditRepos+3 || len(res.Audits) != maxAuditRepos {
		t.Fatalf("got total=%d len=%d truncated=%v", res.Total, len(res.Audits), res.Truncated)
	}
}
