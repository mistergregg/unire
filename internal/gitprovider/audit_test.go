package gitprovider

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAuditRepoGitHubRulesetsAndCollaborators(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v3/repos/o/protected":
			w.Write([]byte(`{"full_name":"o/protected","private":true,"visibility":"private","default_branch":"main"}`))
		case "/api/v3/repos/o/protected/branches/main":
			w.Write([]byte(`{"name":"main","protected":true}`))
		case "/api/v3/repos/o/protected/rules/branches/main":
			w.Write([]byte(`[
				{"type":"deletion"},
				{"type":"non_fast_forward"},
				{"type":"pull_request","parameters":{"required_approving_review_count":0}},
				{"type":"required_status_checks","parameters":{"required_status_checks":[{"context":"ci/test"}]}}
			]`))
		case "/api/v3/repos/o/protected/collaborators":
			w.Write([]byte(`[{"login":"owner","permissions":{"admin":true,"push":true}},{"login":"helper","permissions":{"push":true}}]`))
		default:
			http.Error(w, `{"message":"not found"}`, http.StatusNotFound)
		}
	}))
	defer srv.Close()

	p, err := New(Config{Type: "github", BaseURL: srv.URL, Token: "t"})
	if err != nil {
		t.Fatal(err)
	}
	auditor, ok := AsRepoAuditor(p)
	if !ok {
		t.Fatal("github must implement RepoAuditor")
	}
	got, err := auditor.AuditRepo(context.Background(), "o/protected")
	if err != nil {
		t.Fatal(err)
	}
	if !got.Private || got.DefaultBranch != "main" {
		t.Fatalf("unexpected repo meta: %+v", got)
	}
	if !got.Protection.Known || !got.Protection.Protected || !got.Protection.RequiresPR || !got.Protection.BlocksForcePush || !got.Protection.BlocksDeletion {
		t.Fatalf("unexpected protection: %+v", got.Protection)
	}
	if len(got.Protection.RequiredChecks) != 1 || got.Protection.RequiredChecks[0] != "ci/test" {
		t.Fatalf("required checks = %v", got.Protection.RequiredChecks)
	}
	if !got.Collaborators.Known || len(got.Collaborators.Members) != 2 {
		t.Fatalf("collaborators = %+v", got.Collaborators)
	}
	if got.Collaborators.Members[0].Login != "owner" || got.Collaborators.Members[0].Role != "admin" {
		t.Fatalf("first collaborator = %+v", got.Collaborators.Members[0])
	}
	if got.Collaborators.Members[1].Login != "helper" || got.Collaborators.Members[1].Role != "write" {
		t.Fatalf("second collaborator = %+v", got.Collaborators.Members[1])
	}
	text := FormatRepoAudits([]RepoAudit{got})
	for _, want := range []string{"o/protected (private, default branch main)", "PROTECTED", "requires pull request (0 approvals)", "owner (admin)", "helper (write)"} {
		if !strings.Contains(text, want) {
			t.Errorf("formatted text missing %q:\n%s", want, text)
		}
	}
}

func TestAuditRepoGitHubClassicFallbackAndPartialToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v3/repos/o/classic":
			w.Write([]byte(`{"full_name":"o/classic","private":false,"default_branch":"main"}`))
		case "/api/v3/repos/o/classic/branches/main":
			w.Write([]byte(`{"name":"main","protected":true}`))
		case "/api/v3/repos/o/classic/rules/branches/main":
			w.Write([]byte(`[]`))
		case "/api/v3/repos/o/classic/branches/main/protection":
			http.Error(w, `{"message":"Forbidden"}`, http.StatusForbidden)
		case "/api/v3/repos/o/classic/collaborators":
			http.Error(w, `{"message":"Forbidden"}`, http.StatusForbidden)
		default:
			http.Error(w, `{"message":"not found"}`, http.StatusNotFound)
		}
	}))
	defer srv.Close()

	p, _ := New(Config{Type: "github", BaseURL: srv.URL, Token: "t"})
	got, err := p.(RepoAuditor).AuditRepo(context.Background(), "o/classic")
	if err != nil {
		t.Fatal(err)
	}
	if got.Private || !got.Protection.Known || !got.Protection.Protected {
		t.Fatalf("protection = %+v", got.Protection)
	}
	if !strings.Contains(got.Protection.Note, "Administration: read") {
		t.Errorf("protection note = %q", got.Protection.Note)
	}
	if got.Collaborators.Known || !strings.Contains(got.Collaborators.Note, "collaborators") {
		t.Errorf("collaborators = %+v", got.Collaborators)
	}
}

func TestAuditRepoGiteaAndGitLab(t *testing.T) {
	t.Run("gitea", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v1/repos/greg/app":
				w.Write([]byte(`{"full_name":"greg/app","private":true,"default_branch":"main","owner":{"login":"greg"}}`))
			case "/api/v1/repos/greg/app/branches/main":
				w.Write([]byte(`{"name":"main","protected":true}`))
			case "/api/v1/repos/greg/app/branch_protections":
				w.Write([]byte(`[{"branch_name":"main","enable_push":false,"enable_force_push":false,"required_approvals":1}]`))
			case "/api/v1/repos/greg/app/collaborators":
				w.Write([]byte(`[{"login":"greg"},{"login":"bot"}]`))
			default:
				http.Error(w, `{}`, http.StatusNotFound)
			}
		}))
		defer srv.Close()
		p, _ := New(Config{Type: "gitea", BaseURL: srv.URL, Token: "t"})
		got, err := p.(RepoAuditor).AuditRepo(context.Background(), "greg/app")
		if err != nil {
			t.Fatal(err)
		}
		if !got.Private || !got.Protection.Protected || !got.Protection.RequiresPR || !got.Protection.BlocksForcePush {
			t.Fatalf("got = %+v", got)
		}
		if len(got.Collaborators.Members) != 2 || got.Collaborators.Members[0].Role != "owner" {
			t.Fatalf("collaborators = %+v", got.Collaborators)
		}
	})

	t.Run("gitlab", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v4/projects/greg/svc":
				w.Write([]byte(`{"path_with_namespace":"greg/svc","visibility":"private","default_branch":"main"}`))
			case "/api/v4/projects/greg/svc/protected_branches/main":
				http.Error(w, `{"message":"404 Not Found"}`, http.StatusNotFound)
			case "/api/v4/projects/greg/svc/members/all":
				w.Write([]byte(`[{"username":"greg","access_level":50},{"username":"ci","access_level":30}]`))
			default:
				http.Error(w, `{}`, http.StatusNotFound)
			}
		}))
		defer srv.Close()
		p, _ := New(Config{Type: "gitlab", BaseURL: srv.URL, Token: "t"})
		got, err := p.(RepoAuditor).AuditRepo(context.Background(), "greg/svc")
		if err != nil {
			t.Fatal(err)
		}
		if !got.Private || !got.Protection.Known || got.Protection.Protected {
			t.Fatalf("got = %+v", got)
		}
		if len(got.Collaborators.Members) != 2 || got.Collaborators.Members[0].Role != "owner" || got.Collaborators.Members[1].Role != "developer" {
			t.Fatalf("collaborators = %+v", got.Collaborators)
		}
	})
}
