package gitprovider

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fakeAPI answers the calls a provider makes for pull requests with canned JSON
// and records the bodies it was sent.
type fakeAPI struct {
	mu     sync.Mutex
	routes map[string]string // "METHOD path" -> JSON reply
	sent   map[string]string // "METHOD path" -> request body
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	key := r.Method + " " + r.URL.EscapedPath()
	b, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.sent[key] = string(b)
	reply, ok := f.routes[key]
	f.mu.Unlock()
	if !ok {
		http.Error(w, `{"message":"no route `+key+`"}`, 404)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	io.WriteString(w, reply)
}

func TestPullRequestsOnEveryProvider(t *testing.T) {
	pr7 := `{"number":7,"title":"T","html_url":"http://x/pr/7","state":"open","merged":false,"head":{"ref":"agent/b","sha":"abc"},"base":{"ref":"main"}}`
	merged := strings.Replace(pr7, `"merged":false`, `"merged":true`, 1)
	cases := []struct {
		typ         string
		routes      map[string]string
		create      string // the request a PR is created with
		comment     string // the request a comment is written with
		wantMerged  bool
		failedCheck string
	}{
		{"github", map[string]string{
			"GET /api/v3/repos/o/r":                        `{"default_branch":"main"}`,
			"POST /api/v3/repos/o/r/pulls":                 pr7,
			"GET /api/v3/repos/o/r/pulls/7":                merged,
			"GET /api/v3/repos/o/r/commits/abc/check-runs": `{"check_runs":[{"name":"build","status":"completed","conclusion":"failure","html_url":"http://x/b"},{"name":"lint","status":"in_progress","conclusion":null,"html_url":""}]}`,
			"GET /api/v3/repos/o/r/commits/abc/status":     `{"statuses":[{"context":"ci/old","state":"success","target_url":""}]}`,
			"GET /api/v3/repos/o/r/issues/7/comments":      `[{"id":1,"body":"looks good","user":{"login":"amy"},"created_at":"2026-01-02T00:00:00Z"}]`,
			"GET /api/v3/repos/o/r/pulls/7/reviews":        `[{"id":5,"body":"please fix","user":{"login":"bob"},"submitted_at":"2026-01-03T00:00:00Z"}]`,
			"GET /api/v3/repos/o/r/pulls/7/comments":       `[{"id":9,"body":"rename this","path":"a.go","line":12,"user":{"login":"bob"},"created_at":"2026-01-01T00:00:00Z"}]`,
			"POST /api/v3/repos/o/r/issues/7/comments":     `{}`,
		}, "POST /api/v3/repos/o/r/pulls", "POST /api/v3/repos/o/r/issues/7/comments", true, "build"},
		{"gitea", map[string]string{
			"GET /api/v1/repos/o/r":                            `{"default_branch":"main"}`,
			"POST /api/v1/repos/o/r/pulls":                     pr7,
			"GET /api/v1/repos/o/r/pulls/7":                    merged,
			"GET /api/v1/repos/o/r/commits/abc/status":         `{"statuses":[{"context":"build","status":"failure","target_url":"http://x/b"},{"context":"lint","status":"pending","target_url":""},{"context":"ok","status":"success","target_url":""}]}`,
			"GET /api/v1/repos/o/r/issues/7/comments":          `[{"id":1,"body":"looks good","user":{"login":"amy"},"created_at":"2026-01-02T00:00:00Z"}]`,
			"GET /api/v1/repos/o/r/pulls/7/reviews":            `[{"id":5,"body":"please fix","user":{"login":"bob"},"submitted_at":"2026-01-03T00:00:00Z"}]`,
			"GET /api/v1/repos/o/r/pulls/7/reviews/5/comments": `[{"id":9,"body":"rename this","path":"a.go","position":12,"user":{"login":"bob"},"created_at":"2026-01-01T00:00:00Z"}]`,
			"POST /api/v1/repos/o/r/issues/7/comments":         `{}`,
		}, "POST /api/v1/repos/o/r/pulls", "POST /api/v1/repos/o/r/issues/7/comments", true, "build"},
		{"gitlab", map[string]string{
			"GET /api/v4/projects/o%2Fr":                         `{"default_branch":"main"}`,
			"POST /api/v4/projects/o%2Fr/merge_requests":         `{"iid":7,"title":"T","web_url":"http://x/mr/7","state":"opened","sha":"abc","source_branch":"agent/b","target_branch":"main","head_pipeline":{"id":33}}`,
			"GET /api/v4/projects/o%2Fr/merge_requests/7":        `{"iid":7,"title":"T","web_url":"http://x/mr/7","state":"merged","sha":"abc","source_branch":"agent/b","target_branch":"main","head_pipeline":{"id":33}}`,
			"GET /api/v4/projects/o%2Fr/pipelines/33/jobs":       `[{"name":"build","status":"failed","web_url":"http://x/b"},{"name":"lint","status":"running","web_url":""},{"name":"ok","status":"success","web_url":""}]`,
			"GET /api/v4/projects/o%2Fr/merge_requests/7/notes":  `[{"id":1,"body":"looks good","system":false,"created_at":"2026-01-02T00:00:00Z","author":{"username":"amy"}},{"id":2,"body":"merged","system":true,"created_at":"2026-01-02T00:00:00Z","author":{"username":"x"}},{"id":3,"body":"rename this","system":false,"created_at":"2026-01-01T00:00:00Z","author":{"username":"bob"},"position":{"new_path":"a.go","new_line":12}}]`,
			"POST /api/v4/projects/o%2Fr/merge_requests/7/notes": `{}`,
		}, "POST /api/v4/projects/o%2Fr/merge_requests", "POST /api/v4/projects/o%2Fr/merge_requests/7/notes", true, "build"},
	}
	for _, c := range cases {
		t.Run(c.typ, func(t *testing.T) {
			api := &fakeAPI{routes: c.routes, sent: map[string]string{}}
			srv := httptest.NewServer(api)
			defer srv.Close()
			p, err := New(Config{Type: c.typ, BaseURL: srv.URL, Token: "t"})
			if err != nil {
				t.Fatal(err)
			}
			prs, err := AsPullRequests(p)
			if err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()

			pr, err := prs.CreatePR(ctx, "o/r", "agent/b", "", "T", "body")
			if err != nil || pr.Number != 7 || pr.State != PROpen || pr.Branch != "agent/b" || pr.Base != "main" || pr.HeadSHA != "abc" {
				t.Fatalf("CreatePR = %+v, %v", pr, err)
			}
			var sent map[string]any
			_ = json.Unmarshal([]byte(api.sent[c.create]), &sent)
			if sent["title"] != "T" {
				t.Errorf("the title was not sent: %v", sent)
			}
			if sent["base"] != "main" && sent["target_branch"] != "main" {
				t.Errorf("an empty base should become the default branch: %v", sent)
			}

			got, err := prs.GetPR(ctx, "o/r", 7)
			if err != nil || (got.State == PRMerged) != c.wantMerged {
				t.Errorf("GetPR = %+v, %v; merged want %v", got, err, c.wantMerged)
			}

			checks, err := prs.Checks(ctx, "o/r", pr)
			if err != nil || len(checks) < 3 {
				t.Fatalf("Checks = %+v, %v", checks, err)
			}
			states := map[string]string{}
			for _, ch := range checks {
				states[ch.Name] = ch.State
			}
			if states[c.failedCheck] != CheckFailure || states["lint"] != CheckPending {
				t.Errorf("check states = %v", states)
			}

			comments, err := prs.Comments(ctx, "o/r", 7)
			if err != nil || len(comments) < 2 {
				t.Fatalf("Comments = %+v, %v", comments, err)
			}
			if comments[0].Body != "rename this" || comments[0].Path != "a.go" || comments[0].Line != 12 || comments[0].Author != "bob" {
				t.Errorf("oldest comment should be the code comment, got %+v", comments[0])
			}
			for _, cm := range comments {
				if cm.Body == "merged" {
					t.Errorf("system notes are not comments: %+v", cm)
				}
			}

			if err := prs.AddComment(ctx, "o/r", 7, "done, pushed a fix"); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(api.sent[c.comment], "done, pushed a fix") {
				t.Errorf("the comment was not sent: %v", api.sent)
			}
		})
	}
}

func TestAServerRefusingAPullRequestSaysWhy(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(422)
		io.WriteString(w, `{"message":"A pull request already exists"}`)
	}))
	defer srv.Close()
	p, _ := New(Config{Type: "github", BaseURL: srv.URL, Token: "t"})
	prs, _ := AsPullRequests(p)
	_, err := prs.CreatePR(context.Background(), "o/r", "b", "main", "T", "")
	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("err = %v, want the server's reason", err)
	}
}

func TestClosingAndReopeningAPullRequestOnEveryProvider(t *testing.T) {
	cases := []struct {
		typ, route, closeBody, openBody string
	}{
		{"github", "PATCH /api/v3/repos/o/r/pulls/7", `"state":"closed"`, `"state":"open"`},
		{"gitea", "PATCH /api/v1/repos/o/r/pulls/7", `"state":"closed"`, `"state":"open"`},
		{"gitlab", "PUT /api/v4/projects/o%2Fr/merge_requests/7", `"state_event":"close"`, `"state_event":"reopen"`},
	}
	for _, c := range cases {
		t.Run(c.typ, func(t *testing.T) {
			api := &fakeAPI{routes: map[string]string{c.route: `{}`}, sent: map[string]string{}}
			srv := httptest.NewServer(api)
			defer srv.Close()
			p, _ := New(Config{Type: c.typ, BaseURL: srv.URL, Token: "t"})
			prs, _ := AsPullRequests(p)
			if err := prs.SetPROpen(context.Background(), "o/r", 7, false); err != nil || !strings.Contains(api.sent[c.route], c.closeBody) {
				t.Errorf("close: err=%v sent=%q", err, api.sent[c.route])
			}
			if err := prs.SetPROpen(context.Background(), "o/r", 7, true); err != nil || !strings.Contains(api.sent[c.route], c.openBody) {
				t.Errorf("reopen: err=%v sent=%q", err, api.sent[c.route])
			}
		})
	}
}

// A fine-grained GitHub token has no Checks permission, so the check runs are refused;
// the GitHub Actions workflow runs (Actions, read-only) stand in for them.
func TestGitHubChecksFallBackToWorkflowRunsWithoutTheChecksPermission(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v3/repos/o/r/commits/abc/check-runs":
			http.Error(w, `{"message":"Resource not accessible by personal access token"}`, http.StatusForbidden)
		case "/api/v3/repos/o/r/actions/runs":
			w.Write([]byte(`{"workflow_runs":[{"name":"Build images","status":"completed","conclusion":"failure","html_url":"http://x/1"},{"name":"Lint","status":"in_progress","conclusion":null,"html_url":"http://x/2"},{"name":"Docs","status":"completed","conclusion":"success","html_url":"http://x/3"}]}`))
		case "/api/v3/repos/o/r/commits/abc/status":
			w.Write([]byte(`{"statuses":[]}`))
		case "/api/v3/repos/o/r/commits":
			w.Write([]byte(`[{"sha":"abc"}]`))
		case "/api/v3/repos/o/r/pulls", "/api/v3/repos/o/r/issues/comments":
			w.Write([]byte(`[]`))
		case "/api/v3/repos/o/r":
			w.Write([]byte(`{"permissions":{"push":true}}`))
		default:
			http.Error(w, "{}", 404)
		}
	}))
	defer srv.Close()
	p, _ := New(Config{Type: "github", BaseURL: srv.URL, Token: "t"})
	prs, _ := AsPullRequests(p)
	checks, err := prs.Checks(context.Background(), "o/r", PullRequest{HeadSHA: "abc"})
	if err != nil || len(checks) != 3 {
		t.Fatalf("checks = %+v, %v", checks, err)
	}
	states := map[string]string{}
	for _, c := range checks {
		states[c.Name] = c.State
	}
	if states["Build images"] != CheckFailure || states["Lint"] != CheckPending || states["Docs"] != CheckSuccess {
		t.Errorf("states = %v", states)
	}
	caps, err := p.(PermissionChecker).CheckPullRequestAccess(context.Background(), "o/r")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range caps {
		if c.Name == CapChecks && !c.OK {
			t.Errorf("checks are readable through the workflow runs, so the check should pass: %+v", c)
		}
	}
}

func TestAFailedChecksLogIsReadAndShortened(t *testing.T) {
	var logAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v3/repos/o/r/actions/runs/77/jobs":
			w.Write([]byte(`{"jobs":[{"id":1,"name":"lint","conclusion":"success"},{"id":2,"name":"test","conclusion":"failure"}]}`))
		case "/api/v3/repos/o/r/actions/jobs/2":
			w.Write([]byte(`{"name":"test","steps":[{"name":"Run go vet","conclusion":"success"},{"name":"Run go test -race ./...","conclusion":"failure"}]}`))
		case "/api/v3/repos/o/r/actions/jobs/2/logs":
			logAuth = r.Header.Get("Authorization")
			var b strings.Builder
			b.WriteString("2026-11-17T01:00:00.0000000Z ##[error]early problem in setup\n")
			for i := 0; i < 300; i++ {
				b.WriteString("2026-11-17T01:00:01.0000000Z \x1b[32mok\x1b[0m   package " + strings.Repeat("x", 10) + "\n")
			}
			b.WriteString("2026-11-17T01:00:09.0000000Z --- FAIL: TestSteering (0.20s)\n2026-11-17T01:00:09.0000000Z     steer_test.go:12: the agent was told 1 messages\n")
			w.Write([]byte(b.String()))
		default:
			http.Error(w, "{}", 404)
		}
	}))
	defer srv.Close()
	p, _ := New(Config{Type: "github", BaseURL: srv.URL, Token: "secret-token"})
	lp, ok := p.(LogProvider)
	if !ok {
		t.Fatal("GitHub gives failure logs")
	}
	got, err := lp.FailureLog(context.Background(), "o/r", Check{Name: "Build images", State: CheckFailure, RunID: 77})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Failed: job test, step Run go test -race ./...", "--- FAIL: TestSteering", "the agent was told 1 messages", "##[error]early problem in setup"} {
		if !strings.Contains(got, want) {
			t.Errorf("the failure log should contain %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "\x1b[") || strings.Contains(got, "2026-11-17T") {
		t.Errorf("colour codes and timestamps are removed:\n%.300s", got)
	}
	if len(got) > logMaxChars+500 {
		t.Errorf("the excerpt is capped, got %d characters", len(got))
	}
	if logAuth != "Bearer secret-token" {
		t.Errorf("the log is asked for with the token, got %q", logAuth)
	}
}

func TestAnOpenPullRequestDoesNotTreatTheTemporaryMergeAsLanded(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v3/repos/o/r/pulls/7" {
			http.Error(w, "{}", 404)
			return
		}
		w.Write([]byte(`{"number":7,"title":"T","html_url":"http://x/pr/7","state":"open","merged":false,"merge_commit_sha":"temporary","head":{"ref":"agent/b","sha":"abc"},"base":{"ref":"main"}}`))
	}))
	defer srv.Close()
	p, _ := New(Config{Type: "github", BaseURL: srv.URL, Token: "t"})
	prs, _ := AsPullRequests(p)
	got, err := prs.GetPR(context.Background(), "o/r", 7)
	if err != nil || got.State != PROpen || got.MergeSHA != "" || got.HeadSHA != "abc" {
		t.Fatalf("GetPR = %+v, %v", got, err)
	}
}

func TestActionsAreTheWorkflowRunsForACommit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v3/repos/o/r/pulls/7":
			w.Write([]byte(`{"number":7,"merged":true,"state":"closed","merge_commit_sha":"def","head":{"ref":"agent/b","sha":"abc"},"base":{"ref":"main"}}`))
		case "/api/v3/repos/o/r/actions/runs":
			sha := r.URL.Query().Get("head_sha")
			switch sha {
			case "abc":
				w.Write([]byte(`{"workflow_runs":[{"name":"CI","status":"completed","conclusion":"success","html_url":"http://x/ci","event":"pull_request","id":1},{"name":"CI","status":"completed","conclusion":"failure","html_url":"http://x/old","event":"pull_request","id":0}]}`))
			case "def":
				w.Write([]byte(`{"workflow_runs":[{"name":"image","status":"completed","conclusion":"failure","html_url":"http://x/image","event":"push","id":2},{"name":"lint","status":"in_progress","html_url":"http://x/lint","event":"push","id":3}]}`))
			default:
				http.Error(w, "{}", 404)
			}
		default:
			http.Error(w, "{}", 404)
		}
	}))
	defer srv.Close()
	p, _ := New(Config{Type: "github", BaseURL: srv.URL, Token: "t"})
	prs, _ := AsPullRequests(p)
	ctx := context.Background()
	pr, err := prs.GetPR(ctx, "o/r", 7)
	if err != nil || pr.MergeSHA != "def" || pr.State != PRMerged {
		t.Fatalf("GetPR = %+v, %v", pr, err)
	}
	onPR, err := prs.Actions(ctx, "o/r", pr.HeadSHA)
	if err != nil || len(onPR) != 1 || onPR[0].Name != "CI" || onPR[0].State != CheckSuccess {
		t.Fatalf("actions on the pull request = %+v, %v", onPR, err)
	}
	onMain, err := prs.Actions(ctx, "o/r", pr.MergeSHA)
	if err != nil || len(onMain) != 2 || onMain[0].Name != "image" || onMain[0].State != CheckFailure || onMain[1].State != CheckPending {
		t.Fatalf("actions on the merge commit = %+v, %v", onMain, err)
	}
}

func TestARebaseMergeIsFoundFromTheCommitMessage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v3/repos/o/r/commits" {
			http.Error(w, "{}", 404)
			return
		}
		if r.URL.Query().Get("sha") != "main" {
			t.Errorf("commits asked for %q", r.URL.RawQuery)
		}
		w.Write([]byte(`[{"sha":"nope","commit":{"message":"Bump (#17)"}},{"sha":"landed","commit":{"message":"Do the thing (#7)\n\nbody"}},{"sha":"older","commit":{"message":"earlier (#7)"}}]`))
	}))
	defer srv.Close()
	p, _ := New(Config{Type: "github", BaseURL: srv.URL, Token: "t"})
	sha, err := p.(MergeCommitFinder).MergeCommit(context.Background(), "o/r", PullRequest{State: PRMerged, Number: 7, Base: "main"})
	if err != nil || sha != "landed" {
		t.Fatalf("MergeCommit = %q, %v", sha, err)
	}
	if got := mentionsPR("see #70 and #7", 7); !got {
		t.Error("#7 at the end should count")
	}
	if mentionsPR("see #70", 7) || mentionsPR("pull request #17", 7) || mentionsPR("no number", 7) {
		t.Error("a longer number, or none, is not this pull request")
	}
}

func TestGitLabPipelinesAreActionsOnTheMergeCommit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.EscapedPath() {
		case "/api/v4/projects/o%2Fr/merge_requests/7":
			w.Write([]byte(`{"iid":7,"state":"merged","sha":"abc","source_branch":"agent/b","target_branch":"main","squash_commit_sha":"squashed"}`))
		case "/api/v4/projects/o%2Fr/pipelines":
			if r.URL.Query().Get("sha") != "squashed" {
				http.Error(w, "{}", 404)
				return
			}
			w.Write([]byte(`[{"id":4,"status":"failed","web_url":"http://x/p","name":"image","source":"push"}]`))
		default:
			http.Error(w, "{}", 404)
		}
	}))
	defer srv.Close()
	p, _ := New(Config{Type: "gitlab", BaseURL: srv.URL, Token: "t"})
	prs, _ := AsPullRequests(p)
	pr, err := prs.GetPR(context.Background(), "o/r", 7)
	if err != nil || pr.MergeSHA != "squashed" || pr.State != PRMerged {
		t.Fatalf("GetPR = %+v, %v", pr, err)
	}
	acts, err := prs.Actions(context.Background(), "o/r", pr.MergeSHA)
	if err != nil || len(acts) != 1 || acts[0].Name != "image" || acts[0].State != CheckFailure || acts[0].Event != "push" {
		t.Fatalf("actions = %+v, %v", acts, err)
	}
}

func TestGiteaActionsFollowTheCommitAndAMissingAPIIsAnError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/repos/o/r/actions/runs" {
			http.Error(w, "{}", 404)
			return
		}
		w.Write([]byte(`{"workflow_runs":[{"title":"image","status":"failure","html_url":"http://x/i","event":"push","head_sha":"def","id":2},{"title":"old","status":"success","head_sha":"abc","id":1}]}`))
	}))
	defer srv.Close()
	p, _ := New(Config{Type: "gitea", BaseURL: srv.URL, Token: "t"})
	prs, _ := AsPullRequests(p)
	acts, err := prs.Actions(context.Background(), "o/r", "def")
	if err != nil || len(acts) != 1 || acts[0].Name != "image" || acts[0].State != CheckFailure {
		t.Fatalf("actions = %+v, %v", acts, err)
	}
	missing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "{}", 404)
	}))
	defer missing.Close()
	p, _ = New(Config{Type: "gitea", BaseURL: missing.URL, Token: "t"})
	prs, _ = AsPullRequests(p)
	if _, err := prs.Actions(context.Background(), "o/r", "def"); err == nil {
		t.Fatal("a server without Actions should say so, so the caller can leave the list empty")
	}
}

func TestGiteaAdmitsItHasNoLogs(t *testing.T) {
	p, _ := New(Config{Type: "gitea", BaseURL: "http://x", Token: "t"})
	if _, err := p.(LogProvider).FailureLog(context.Background(), "o/r", Check{}); err != ErrNoLogs {
		t.Errorf("err = %v", err)
	}
}

func TestAPullRequestsTitleAndDescriptionCanBeUpdatedOnEveryProvider(t *testing.T) {
	cases := []struct{ typ, route, titleKey, bodyKey string }{
		{"github", "PATCH /api/v3/repos/o/r/pulls/7", `"title":"New title"`, `"body":"New body"`},
		{"gitea", "PATCH /api/v1/repos/o/r/pulls/7", `"title":"New title"`, `"body":"New body"`},
		{"gitlab", "PUT /api/v4/projects/o%2Fr/merge_requests/7", `"title":"New title"`, `"description":"New body"`},
	}
	for _, c := range cases {
		t.Run(c.typ, func(t *testing.T) {
			api := &fakeAPI{routes: map[string]string{c.route: `{}`}, sent: map[string]string{}}
			srv := httptest.NewServer(api)
			defer srv.Close()
			p, _ := New(Config{Type: c.typ, BaseURL: srv.URL, Token: "t"})
			prs, _ := AsPullRequests(p)
			if err := prs.UpdatePR(context.Background(), "o/r", 7, "New title", "New body"); err != nil {
				t.Fatal(err)
			}
			sent := api.sent[c.route]
			if !strings.Contains(sent, c.titleKey) || !strings.Contains(sent, c.bodyKey) {
				t.Errorf("sent %q, want %s and %s", sent, c.titleKey, c.bodyKey)
			}
		})
	}
}
