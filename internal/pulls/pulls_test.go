package pulls

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mistergregg/unire/internal/gitprovider"
	"github.com/mistergregg/unire/internal/store"
)

type fakeGitea struct {
	mu      sync.Mutex
	sent    map[string]string
	made    int // pull requests created so far: each gets the next number, from 4
	missing map[string]bool
}

func (f *fakeGitea) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	key := r.Method + " " + r.URL.Path
	f.mu.Lock()
	f.sent[key] = string(b)
	f.mu.Unlock()
	prJSON := func(n int) string {
		return fmt.Sprintf(`{"number":%d,"title":"Fix it","html_url":"http://git/pr/%d","state":"open","head":{"ref":"agent/x","sha":"abc"},"base":{"ref":"main"}}`, n, n)
	}
	pr := prJSON(4)
	if key == "POST /api/v1/repos/o/r/pulls" {
		f.mu.Lock()
		pr = prJSON(4 + f.made)
		f.made++
		f.mu.Unlock()
	}
	// Every pull request answers like number 4.
	lookup := regexp.MustCompile(`/(pulls|issues)/d+`).ReplaceAllString(key, "/$1/4")
	routes := map[string]string{
		"GET /api/v1/repos/o/r":                             `{"default_branch":"main"}`,
		"GET /api/v1/repos/o/r/branches/main":               `{"commit":{"id":"mainsha"}}`,
		"GET /api/v1/repos/o/r/branches/release/1.2":        `{"commit":{"id":"relbasesha"}}`,
		"GET /api/v1/repos/o/r/branches/agent/x":            `{"commit":{"id":"headsha"}}`,
		"GET /api/v1/repos/o/r/branches/agent/x-release":    `{"commit":{"id":"relsha"}}`,
		"GET /api/v1/repos/o/r/branches/agent/x-run":        `{"commit":{"id":"runsha"}}`,
		"GET /api/v1/repos/o/r/branches/feat/add-dark-mode": `{"commit":{"id":"darksha"}}`,
		"GET /api/v1/repos/o/r/pulls":                       `[]`,
		"POST /api/v1/repos/o/r/pulls":                      pr,
		"GET /api/v1/repos/o/r/pulls/4":                     pr,
		"GET /api/v1/repos/o/r/commits/abc/status":          `{"statuses":[{"context":"build","status":"failure","target_url":"http://git/b"}]}`,
		"GET /api/v1/repos/o/r/issues/4/comments":           `[{"id":1,"body":"please add a test","user":{"login":"amy"},"created_at":"2026-01-02T00:00:00Z"}]`,
		"GET /api/v1/repos/o/r/pulls/4/reviews":             `[]`,
		"POST /api/v1/repos/o/r/issues/4/comments":          `{}`,
		"PATCH /api/v1/repos/o/r/pulls/4":                   `{}`,
	}
	f.mu.Lock()
	gone := f.missing[lookup]
	f.mu.Unlock()
	reply, ok := routes[lookup]
	if !ok || gone {
		http.Error(w, `{"message":"no route"}`, 404)
		return
	}
	io.WriteString(w, reply)
}

func setup(t *testing.T) (*Service, []store.Session, *fakeGitea) {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	api := &fakeGitea{sent: map[string]string{}}
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	g, err := st.AddGitServer(store.GitServer{Name: "home", Type: "gitea", BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	ref := store.RepoRef{ServerID: g.ID, FullName: "o/r", CloneURL: srv.URL + "/o/r.git"}
	first := store.Session{ID: "s1", Task: "Fix the login", Agent: "claude", Mode: "hands-off", Prompt: "p", Branch: "agent/x", Repos: []store.RepoRef{ref}}
	if err := st.CreateSession(first); err != nil {
		t.Fatal(err)
	}
	st.AddEvent("s1", "out", "I fixed the redirect.")
	st.AddEvent("s1", "log", "r: pushed agent/x")
	st.AddEvent("s1", "prtitle", "Fix the login redirect")
	svc := &Service{Store: st, Provider: func(g store.GitServer) (gitprovider.Provider, error) {
		return gitprovider.New(gitprovider.Config{Type: g.Type, BaseURL: g.BaseURL, Token: "t"})
	}}
	return svc, []store.Session{first}, api
}

func TestAPushedBranchIsOfferedThenOpenedOnce(t *testing.T) {
	svc, thread, api := setup(t)
	props, err := svc.Proposals(context.Background(), thread)
	if err != nil || len(props) != 1 {
		t.Fatalf("proposals = %+v, %v", props, err)
	}
	p := props[0]
	if p.Repo != "o/r" || p.Branch != "agent/x" || p.Title != "Fix the login redirect" || !strings.Contains(p.Body, "I fixed the redirect.") {
		t.Errorf("proposal = %+v: the title is the agent's suggestion and the body says what it did", p)
	}

	v, err := svc.Open(context.Background(), thread, Proposal{ServerID: p.ServerID, Repo: p.Repo, Branch: p.Branch})
	if err != nil || v.Number != 4 || v.State != gitprovider.PROpen {
		t.Fatalf("Open = %+v, %v", v, err)
	}
	if !strings.Contains(api.sent["POST /api/v1/repos/o/r/pulls"], "Fix the login redirect") {
		t.Errorf("the suggested title was not used: %v", api.sent)
	}
	if v.Summary != "failure" || len(v.Checks) != 1 || len(v.Comments) != 1 {
		t.Errorf("view = %+v: it should carry the failing check and the comment", v)
	}
	if again, _ := svc.Proposals(context.Background(), thread); len(again) != 0 {
		t.Errorf("a branch with a pull request is not offered again: %+v", again)
	}
	if _, err := svc.Open(context.Background(), thread, Proposal{ServerID: p.ServerID, Repo: p.Repo, Branch: p.Branch}); err == nil {
		t.Error("opening the same branch twice must be refused")
	}
	if list, _ := svc.List(context.Background(), "s1"); len(list) != 1 || list[0].Number != 4 {
		t.Errorf("list = %+v", list)
	}
}

func TestAMergedPullRequestShowsTheActionsOnTheBranchItLandedOn(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v3/repos/o/r/pulls/4":
			w.Write([]byte(`{"number":4,"title":"Fix it","html_url":"http://git/pr/4","state":"closed","merged":true,"merge_commit_sha":"def","head":{"ref":"agent/x","sha":"abc"},"base":{"ref":"main"}}`))
		case "/api/v3/repos/o/r/pulls/5":
			// Rebase: no merge commit. The message on main names the pull request.
			w.Write([]byte(`{"number":5,"title":"Also","html_url":"http://git/pr/5","state":"closed","merged":true,"head":{"ref":"agent/x","sha":"eee"},"base":{"ref":"main"}}`))
		case "/api/v3/repos/o/r/pulls/6":
			// Fast-forward: the pull request head is the commit that landed.
			w.Write([]byte(`{"number":6,"title":"Forward","html_url":"http://git/pr/6","state":"closed","merged":true,"merge_commit_sha":"fff","head":{"ref":"agent/x","sha":"fff"},"base":{"ref":"main"}}`))
		case "/api/v3/repos/o/r/actions/runs":
			switch r.URL.Query().Get("head_sha") {
			case "abc":
				w.Write([]byte(`{"workflow_runs":[{"name":"CI","status":"completed","conclusion":"success","html_url":"http://git/ci","event":"pull_request"}]}`))
			case "def":
				w.Write([]byte(`{"workflow_runs":[{"name":"image","status":"completed","conclusion":"failure","html_url":"http://git/image","event":"push"}]}`))
			case "landed":
				w.Write([]byte(`{"workflow_runs":[{"name":"image","status":"in_progress","html_url":"http://git/image","event":"push"}]}`))
			case "fff":
				w.Write([]byte(`{"workflow_runs":[{"name":"CI","status":"completed","conclusion":"success","html_url":"http://git/ci","event":"pull_request"},{"name":"image","status":"completed","conclusion":"failure","html_url":"http://git/image","event":"push"}]}`))
			default:
				w.Write([]byte(`{"workflow_runs":[]}`))
			}
		case "/api/v3/repos/o/r/commits":
			w.Write([]byte(`[{"sha":"landed","commit":{"message":"Also (#5)"}}]`))
		default:
			if strings.HasSuffix(r.URL.Path, "/check-runs") {
				w.Write([]byte(`{"check_runs":[{"name":"build","status":"completed","conclusion":"success","html_url":"http://git/build"}]}`))
				return
			}
			if strings.HasSuffix(r.URL.Path, "/status") {
				w.Write([]byte(`{"statuses":[]}`))
				return
			}
			http.Error(w, `{"message":"no route"}`, 404)
		}
	}))
	t.Cleanup(api.Close)
	g, err := st.AddGitServer(store.GitServer{Name: "hub", Type: "github", BaseURL: api.URL})
	if err != nil {
		t.Fatal(err)
	}
	ref := store.RepoRef{ServerID: g.ID, FullName: "o/r", CloneURL: api.URL + "/o/r.git"}
	if err := st.CreateSession(store.Session{ID: "s1", Task: "Fix the login", Agent: "claude", Mode: "hands-off", Prompt: "p", Branch: "agent/x", Repos: []store.RepoRef{ref}}); err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{4, 5, 6} {
		if err := st.AddPullRequest(store.PullRequest{RootID: "s1", ServerID: g.ID, Repo: "o/r", Number: n, Branch: "agent/x", Base: "main", Title: "t", URL: "http://git/pr/" + fmt.Sprint(n)}); err != nil {
			t.Fatal(err)
		}
	}
	svc := &Service{Store: st, Provider: func(g store.GitServer) (gitprovider.Provider, error) {
		return gitprovider.New(gitprovider.Config{Type: g.Type, BaseURL: g.BaseURL, Token: "t"})
	}}
	list, err := svc.List(context.Background(), "s1")
	if err != nil || len(list) != 3 {
		t.Fatalf("list = %+v, %v", list, err)
	}
	by := map[int]View{}
	for _, v := range list {
		by[v.Number] = v
	}
	merged := by[4]
	if merged.Summary != "success" || merged.BranchSummary != "failure" || len(merged.BranchActions) != 1 || merged.BranchActions[0].Name != "image" {
		t.Fatalf("merge commit actions = %+v", merged)
	}
	if len(merged.Actions) != 1 || merged.Actions[0].Name != "CI" || merged.Actions[0].State != gitprovider.CheckSuccess {
		t.Fatalf("pull request actions = %+v", merged.Actions)
	}
	rebase := by[5]
	if rebase.BranchSummary != "pending" || len(rebase.BranchActions) != 1 || rebase.BranchActions[0].URL != "http://git/image" {
		t.Fatalf("rebase actions = %+v", rebase)
	}
	forward := by[6]
	if forward.BranchSummary != "failure" || len(forward.BranchActions) != 1 || forward.BranchActions[0].Event != "push" || len(forward.Actions) != 1 || forward.Actions[0].Event != "pull_request" {
		t.Fatalf("fast-forward split = actions %+v branch %+v", forward.Actions, forward.BranchActions)
	}
	status := svc.Call(context.Background(), "s1", ToolStatus, "")
	if !strings.Contains(status, "actions on main after merge (failure)") || !strings.Contains(status, "image: failure") {
		t.Errorf("status should name the failed action on main:\n%s", status)
	}
	// The checks on the pull request still passed, so this is not a failing pull request.
	if strings.Contains(status, "checks failure") {
		t.Errorf("the pull request's own checks passed:\n%s", status)
	}
}

func TestABranchTheConversationDidNotPushCannotBeOpened(t *testing.T) {
	svc, thread, _ := setup(t)
	props, _ := svc.Proposals(context.Background(), thread)
	_, err := svc.Open(context.Background(), thread, Proposal{ServerID: props[0].ServerID, Repo: "o/other", Branch: "main"})
	if err == nil {
		t.Error("a request naming a repo or branch the conversation never pushed must be refused")
	}
}

func TestTheAgentToolsReadTheStatusAndComment(t *testing.T) {
	svc, thread, api := setup(t)
	ctx := context.Background()
	if got := svc.Call(ctx, "s1", ToolStatus, ""); !strings.Contains(got, "no pull request") {
		t.Errorf("before a pull request: %q", got)
	}
	if svc.HasAny(ctx, "s1") { // none opened yet
		t.Error("no pull request is open yet")
	}
	props, _ := svc.Proposals(context.Background(), thread)
	if _, err := svc.Open(ctx, thread, Proposal{ServerID: props[0].ServerID, Repo: "o/r", Branch: "agent/x"}); err != nil {
		t.Fatal(err)
	}
	if !svc.HasAny(ctx, "s1") {
		t.Error("a pull request was opened")
	}
	if got := svc.Call(ctx, "s1", ToolStatus, ""); !strings.Contains(got, "o/r#4") || !strings.Contains(got, "build: failure") {
		t.Errorf("status = %q", got)
	}
	if got := svc.Call(ctx, "s1", ToolComments, ""); !strings.Contains(got, "amy: please add a test") {
		t.Errorf("comments = %q", got)
	}
	if got := svc.Call(ctx, "s1", ToolReply, "added the test"); !strings.Contains(got, "Commented on o/r#4") {
		t.Errorf("reply = %q", got)
	}
	if body := api.sent["POST /api/v1/repos/o/r/issues/4/comments"]; !strings.Contains(body, "added the test") || !strings.Contains(body, "through Unire") {
		t.Errorf("the comment sent = %q: it should say an agent wrote it", body)
	}
	if got := svc.Call(ctx, "s1", ToolReply, ""); !strings.Contains(got, "usage") {
		t.Errorf("an empty comment: %q", got)
	}
}

func TestTheAgentsOwnDescriptionIsUsedAndTheAnswerLinesKeepTheirBreaks(t *testing.T) {
	svc, thread, _ := setup(t)
	svc.Store.AddEvent("s1", "out", "second line")
	props, _ := svc.Proposals(context.Background(), thread)
	if !strings.Contains(props[0].Body, "I fixed the redirect.\nsecond line") {
		t.Errorf("without a description of its own the answer is used, with its line breaks: %q", props[0].Body)
	}
	svc.Store.AddEvent("s1", "prbody", "Fixes the redirect.\n\n- checked with the tests")
	props, _ = svc.Proposals(context.Background(), thread)
	if !strings.HasPrefix(props[0].Body, "Fixes the redirect.\n\n- checked with the tests") || strings.Contains(props[0].Body, "I fixed") {
		t.Errorf("the agent's own description wins: %q", props[0].Body)
	}
	if !strings.Contains(props[0].Body, "Opened from a Unire conversation") {
		t.Errorf("the description says where it came from: %q", props[0].Body)
	}
}

func TestAPullRequestCanBeClosedOnlyByTheConversationThatOpenedIt(t *testing.T) {
	svc, thread, api := setup(t)
	ctx := context.Background()
	props, _ := svc.Proposals(context.Background(), thread)
	v, err := svc.Open(ctx, thread, Proposal{ServerID: props[0].ServerID, Repo: "o/r", Branch: "agent/x"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetOpen(ctx, "s1", v.ServerID, "o/r", 4, false); err != nil {
		t.Fatalf("close: %v", err)
	}
	if !strings.Contains(api.sent["PATCH /api/v1/repos/o/r/pulls/4"], `"state":"closed"`) {
		t.Errorf("close was not sent: %v", api.sent)
	}
	if _, err := svc.SetOpen(ctx, "s1", v.ServerID, "o/r", 99, false); err == nil {
		t.Error("a pull request this conversation did not open must not be changed")
	}
	if _, err := svc.SetOpen(ctx, "other-conversation", v.ServerID, "o/r", 4, false); err == nil {
		t.Error("another conversation must not be able to close it")
	}
}

func TestTheSameChangeCanGoIntoSeveralBranches(t *testing.T) {
	svc, thread, api := setup(t)
	ctx := context.Background()
	// The agent also made a branch for a release branch.
	svc.Store.AddEvent("s1", "log", "r: also pushed agent/x-release (into release/1.2)")

	props, _ := svc.Proposals(context.Background(), thread)
	if len(props) != 2 {
		t.Fatalf("the session branch and the extra branch are both offered: %+v", props)
	}
	byBranch := map[string]Proposal{}
	for _, p := range props {
		byBranch[p.Branch] = p
	}
	extra := byBranch["agent/x-release"]
	if extra.Base != "release/1.2" || !strings.HasSuffix(extra.Title, "(into release/1.2)") {
		t.Errorf("the extra branch goes into the branch it was made for, and says so: %+v", extra)
	}

	first, err := svc.Open(ctx, thread, Proposal{ServerID: extra.ServerID, Repo: "o/r", Branch: "agent/x"})
	if err != nil || first.Number != 4 {
		t.Fatalf("open the session branch: %+v %v", first, err)
	}
	second, err := svc.Open(ctx, thread, Proposal{ServerID: extra.ServerID, Repo: "o/r", Branch: "agent/x-release"})
	if err != nil || second.Number != 5 {
		t.Fatalf("open the extra branch: %+v %v", second, err)
	}
	if !strings.Contains(api.sent["POST /api/v1/repos/o/r/pulls"], "release/1.2") {
		t.Errorf("the extra pull request goes into release/1.2: %q", api.sent["POST /api/v1/repos/o/r/pulls"])
	}
	// The same branch into one more branch.
	third, err := svc.Open(ctx, thread, Proposal{ServerID: extra.ServerID, Repo: "o/r", Branch: "agent/x", Base: "develop", Title: "Fix it (into develop)"})
	if err != nil || third.Number != 6 {
		t.Fatalf("open the same branch into another: %+v %v", third, err)
	}
	if _, err := svc.Open(ctx, thread, Proposal{ServerID: extra.ServerID, Repo: "o/r", Branch: "agent/x", Base: "develop"}); err == nil {
		t.Error("the same branch into the same branch twice must be refused")
	}
	if left, _ := svc.Proposals(context.Background(), thread); len(left) != 0 {
		t.Errorf("nothing is left to offer: %+v", left)
	}
	if list, _ := svc.List(ctx, "s1"); len(list) != 3 {
		t.Errorf("three pull requests: %+v", list)
	}
}

func TestTheAgentCanCloseAndReopenItsPullRequest(t *testing.T) {
	svc, thread, api := setup(t)
	ctx := context.Background()
	props, _ := svc.Proposals(context.Background(), thread)
	if _, err := svc.Open(ctx, thread, Proposal{ServerID: props[0].ServerID, Repo: "o/r", Branch: "agent/x"}); err != nil {
		t.Fatal(err)
	}
	if got := svc.Call(ctx, "s1", ToolReopen, ""); !strings.Contains(got, "no pull request to reopen") {
		t.Errorf("nothing is closed yet: %q", got)
	}
	if got := svc.Call(ctx, "s1", ToolClose, ""); !strings.Contains(got, "now closed") || !strings.Contains(got, "Nothing was merged") {
		t.Errorf("close = %q", got)
	}
	if !strings.Contains(api.sent["PATCH /api/v1/repos/o/r/pulls/4"], `"state":"closed"`) {
		t.Errorf("the server was told to close it: %v", api.sent)
	}
	if !svc.HasAny(ctx, "s1") {
		t.Error("a closed pull request keeps the tools, so it can be reopened")
	}
}

// A later turn that pushes the same branch updates the same pull request, and its text is
// written from that turn, not copied from the first turn's description.
func TestTheDescriptionComesFromTheTurnThatPushedNotAnEarlierOne(t *testing.T) {
	svc, thread, _ := setup(t)
	st := svc.Store
	st.AddEvent("s1", "prbody", "Description of the FIRST piece of work.")
	second := store.Session{ID: "s2", Task: "Fix the login", Agent: "antigravity", Mode: "hands-off", Prompt: "now also add tests", Branch: "agent/x", ParentID: "s1", Repos: thread[0].Repos}
	if err := st.CreateSession(second); err != nil {
		t.Fatal(err)
	}
	st.AddEvent("s2", "out", "I added the tests for the redirect.")
	st.AddEvent("s2", "log", "r: pushed agent/x")
	st.MarkFinished("s2", store.StatusDone, "")
	thread = append(thread, second)

	props, err := svc.Proposals(context.Background(), thread)
	if err != nil || len(props) != 1 {
		t.Fatalf("one branch, one proposal: %+v %v", props, err)
	}
	if strings.Contains(props[0].Body, "FIRST piece") || !strings.Contains(props[0].Body, "I added the tests for the redirect.") {
		t.Errorf("the offered description describes the turn that pushed: %q", props[0].Body)
	}
	if props[0].Title == "" || strings.Contains(props[0].Title, "FIRST") {
		t.Errorf("title = %q", props[0].Title)
	}
}

func TestALaterTurnOffersToUpdateThePullRequestsText(t *testing.T) {
	svc, thread, api := setup(t)
	ctx := context.Background()
	st := svc.Store
	props, _ := svc.Proposals(context.Background(), thread)
	if _, err := svc.Open(ctx, thread, Proposal{ServerID: props[0].ServerID, Repo: "o/r", Branch: "agent/x"}); err != nil {
		t.Fatal(err)
	}
	if ups, _ := svc.Updates(thread); len(ups) != 0 {
		t.Fatalf("nothing has changed since it was opened: %+v", ups)
	}

	time.Sleep(1200 * time.Millisecond) // the next turn finishes after the pull request's text was set
	second := store.Session{ID: "s2", Task: "Fix the login", Agent: "antigravity", Mode: "hands-off", Prompt: "also tests", Branch: "agent/x", ParentID: "s1", Repos: thread[0].Repos}
	if err := st.CreateSession(second); err != nil {
		t.Fatal(err)
	}
	st.AddEvent("s2", "prtitle", "Fix the login redirect and add tests")
	st.AddEvent("s2", "prbody", "Adds tests for the redirect.")
	st.AddEvent("s2", "log", "r: pushed agent/x")
	st.MarkFinished("s2", store.StatusDone, "")
	second, _, _ = st.Session("s2") // as the server loads it: with the time it finished
	thread = append(thread, second)

	ups, err := svc.Updates(thread)
	if err != nil || len(ups) != 1 {
		t.Fatalf("the branch was pushed again, so its text can be updated: %+v %v", ups, err)
	}
	u := ups[0]
	if u.Number != 4 || u.Title != "Fix the login redirect and add tests" || !strings.Contains(u.Body, "Adds tests for the redirect.") {
		t.Errorf("update = %+v", u)
	}
	if _, err := svc.SetText(ctx, "s1", u.ServerID, u.Repo, u.Number, u.Title, u.Body); err != nil {
		t.Fatal(err)
	}
	sent := api.sent["PATCH /api/v1/repos/o/r/pulls/4"]
	if !strings.Contains(sent, "Fix the login redirect and add tests") || !strings.Contains(sent, "Adds tests for the redirect.") {
		t.Errorf("the server was sent %q", sent)
	}
	if ups, _ := svc.Updates(thread); len(ups) != 0 {
		t.Errorf("once updated, nothing more is offered: %+v", ups)
	}
	if _, err := svc.SetText(ctx, "s1", u.ServerID, u.Repo, 99, "x", "y"); err == nil {
		t.Error("a pull request this conversation did not open must not be changed")
	}
	if _, err := svc.SetText(ctx, "s1", u.ServerID, u.Repo, 4, " ", "y"); err == nil {
		t.Error("a title is required")
	}
}

func TestALaterTurnUpdatesThePullRequestOnlyWhenItWroteANewDescription(t *testing.T) {
	svc, thread, api := setup(t)
	ctx := context.Background()
	st := svc.Store
	props, _ := svc.Proposals(context.Background(), thread)
	if _, err := svc.Open(ctx, thread, Proposal{ServerID: props[0].ServerID, Repo: "o/r", Branch: "agent/x"}); err != nil {
		t.Fatal(err)
	}
	turn := func(id, parent string, events ...string) {
		time.Sleep(1200 * time.Millisecond) // the turn finishes after the pull request's text was set
		x := store.Session{ID: id, Task: "Fix the login", Agent: "claude", Mode: "hands-off", Prompt: "p", Branch: "agent/x", ParentID: parent, Repos: thread[0].Repos}
		if err := st.CreateSession(x); err != nil {
			t.Fatal(err)
		}
		for i := 0; i+1 < len(events); i += 2 {
			st.AddEvent(id, events[i], events[i+1])
		}
		st.AddEvent(id, "log", "r: pushed agent/x")
		st.MarkFinished(id, store.StatusDone, "")
	}

	// A fix for a failing check writes no description: the pull request keeps its text.
	turn("s2", "s1", "out", "Fixed the lint error.")
	if log := svc.SyncText(ctx, "s1"); len(log) != 0 {
		t.Errorf("nothing to update: %v", log)
	}
	if _, sent := api.sent["PATCH /api/v1/repos/o/r/pulls/4"]; sent {
		t.Error("a small fix must not rewrite the pull request")
	}

	// A turn that changes what it does writes a new description (and title).
	turn("s3", "s2", "prtitle", "Fix the login redirect and add SSO", "prbody", "Fixes the redirect and adds SSO.")
	log := svc.SyncText(ctx, "s1")
	if len(log) != 1 || !strings.Contains(log[0], "updated") {
		t.Fatalf("log = %v", log)
	}
	sent := api.sent["PATCH /api/v1/repos/o/r/pulls/4"]
	if !strings.Contains(sent, "add SSO") || !strings.Contains(sent, "Fixes the redirect and adds SSO.") {
		t.Errorf("the server was sent %q", sent)
	}
	if log := svc.SyncText(ctx, "s1"); len(log) != 0 {
		t.Errorf("once updated, nothing more happens: %v", log)
	}
}

// As Unire runs it: when the turn's work is pushed, before the turn is marked finished.
func TestATurnStillEndingUpdatesItsPullRequest(t *testing.T) {
	svc, thread, api := setup(t)
	ctx := context.Background()
	st := svc.Store
	props, _ := svc.Proposals(context.Background(), thread)
	if _, err := svc.Open(ctx, thread, Proposal{ServerID: props[0].ServerID, Repo: "o/r", Branch: "agent/x"}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1200 * time.Millisecond)
	if err := st.CreateSession(store.Session{ID: "s2", Task: "Fix the login", Agent: "antigravity", Mode: "hands-off", Prompt: "p", Branch: "agent/x", ParentID: "s1", Repos: thread[0].Repos}); err != nil {
		t.Fatal(err)
	}
	st.AddEvent("s2", "prbody", "Waits for the right thing now.")
	st.AddEvent("s2", "log", "r: pushed agent/x")
	// Not marked finished yet.
	log := svc.SyncText(ctx, "s1")
	if len(log) != 1 || !strings.Contains(log[0], "updated") {
		t.Fatalf("log = %v", log)
	}
	if sent := api.sent["PATCH /api/v1/repos/o/r/pulls/4"]; !strings.Contains(sent, "Waits for the right thing now.") {
		t.Errorf("the server was sent %q", sent)
	}
}

// A last turn that reviews the work and pushes nothing may write the pull request's
// title and description: those are offered, not the pushing turn's. A turn before the
// push still never counts.
func TestALaterReviewTurnWritesThePullRequestText(t *testing.T) {
	svc, thread, _ := setup(t)
	st := svc.Store
	review := store.Session{ID: "s2", ParentID: "s1", Task: "Fix the login", Agent: "codex", Mode: "hands-off", Prompt: "review it", Branch: "agent/x", Repos: thread[0].Repos}
	if err := st.CreateSession(review); err != nil {
		t.Fatal(err)
	}
	st.AddEvent("s2", "out", "No defects found.")
	st.AddEvent("s2", "prtitle", "Fix the login redirect, reviewed")
	st.AddEvent("s2", "prbody", "Fixes the redirect. Reviewed and checked with real runs.")
	thread, _ = st.Thread("s1")
	props, err := svc.Proposals(context.Background(), thread)
	if err != nil || len(props) != 1 {
		t.Fatalf("proposals = %+v, %v", props, err)
	}
	if props[0].Title != "Fix the login redirect, reviewed" || !strings.HasPrefix(props[0].Body, "Fixes the redirect. Reviewed") {
		t.Errorf("the review turn's text is offered: %+v", props[0])
	}

	// Text written before the turn that pushed describes earlier work.
	svc2, thread2, _ := setup(t)
	st2 := svc2.Store
	st2.AddEvent("s1", "prbody", "Old description.")
	push := store.Session{ID: "s2", ParentID: "s1", Task: "Fix the login", Agent: "claude", Mode: "hands-off", Prompt: "more", Branch: "agent/x", Repos: thread2[0].Repos}
	if err := st2.CreateSession(push); err != nil {
		t.Fatal(err)
	}
	st2.AddEvent("s2", "out", "Added SSO too.")
	st2.AddEvent("s2", "log", "r: pushed agent/x")
	thread2, _ = st2.Thread("s1")
	props, _ = svc2.Proposals(context.Background(), thread2)
	if len(props) != 1 || strings.Contains(props[0].Body, "Old description.") || !strings.Contains(props[0].Body, "Added SSO too.") {
		t.Errorf("an earlier turn's text must not describe later work: %+v", props)
	}
}

func TestFallbackDescriptionStripsConversationalPreamble(t *testing.T) {
	svc, thread, _ := setup(t)
	st := svc.Store
	push := store.Session{ID: "s2", ParentID: "s1", Task: "Add preview", Agent: "claude", Mode: "hands-off", Prompt: "more", Branch: "agent/x-run", Repos: thread[0].Repos}
	if err := st.CreateSession(push); err != nil {
		t.Fatal(err)
	}
	chat := "PR 2 is committed on its own branch, `agent/x-run`. I can't open the pull request myself, so Unire will offer it to you when this turn ends. It starts from the PR #45 branch, so it should show up as a PR into that branch with only the new commit. #45 itself is untouched.\n\n" +
		"What PR 2 adds (still no UI, no proxy, no API):\n\n- A manager that starts a preview container in the background."
	st.AddEvent("s2", "out", chat)
	st.AddEvent("s2", "log", "r: also pushed agent/x-run (into agent/x)")
	thread2, _ := st.Thread("s1")
	props, err := svc.Proposals(context.Background(), thread2)
	if err != nil || len(props) != 2 {
		t.Fatalf("proposals = %+v, %v", props, err)
	}
	p := props[1]
	if strings.Contains(p.Body, "I can't open the pull request myself") || strings.Contains(p.Body, "Unire will offer it to you") {
		t.Errorf("preamble was not stripped from body: %q", p.Body)
	}
	if !strings.Contains(p.Body, "What PR 2 adds") || !strings.Contains(p.Body, "A manager that starts") {
		t.Errorf("actual content missing from body: %q", p.Body)
	}
}

func TestStaleRemoteBranchIsDroppedFromProposals(t *testing.T) {
	svc, thread, api := setup(t)
	ctx := context.Background()
	props, err := svc.Proposals(ctx, thread)
	if err != nil || len(props) != 1 {
		t.Fatalf("before branch removal = %+v, %v", props, err)
	}

	// Branch deleted or renamed on the git server: no longer proposed.
	svc.ClearCache()
	api.mu.Lock()
	api.missing = map[string]bool{"GET /api/v1/repos/o/r/branches/agent/x": true}
	api.mu.Unlock()
	if props, err := svc.Proposals(ctx, thread); err != nil || len(props) != 0 {
		t.Fatalf("deleted branch should not be offered: %+v, %v", props, err)
	}
}

func TestDismissedProposalStaysHiddenUntilANewTurnPushes(t *testing.T) {
	svc, thread, _ := setup(t)
	ctx := context.Background()
	props, err := svc.Proposals(ctx, thread)
	if err != nil || len(props) != 1 {
		t.Fatalf("initial proposals = %+v, %v", props, err)
	}
	if err := svc.Dismiss(thread, props[0]); err != nil {
		t.Fatal(err)
	}
	if props, err := svc.Proposals(ctx, thread); err != nil || len(props) != 0 {
		t.Fatalf("after dismiss = %+v, %v", props, err)
	}

	// A review turn that does not push keeps it dismissed.
	st := svc.Store
	if err := st.CreateSession(store.Session{ID: "s2", ParentID: "s1", Task: "Fix the login", Agent: "claude", Mode: "hands-off", Prompt: "review", Branch: "agent/x", Repos: thread[0].Repos}); err != nil {
		t.Fatal(err)
	}
	thread, _ = st.Thread("s1")
	if props, err := svc.Proposals(ctx, thread); err != nil || len(props) != 0 {
		t.Fatalf("after non-pushing reply = %+v, %v", props, err)
	}

	// A later turn that pushes to the same branch offers it again.
	if err := st.CreateSession(store.Session{ID: "s3", ParentID: "s2", Task: "Fix the login", Agent: "claude", Mode: "hands-off", Prompt: "more", Branch: "agent/x", Repos: thread[0].Repos}); err != nil {
		t.Fatal(err)
	}
	st.AddEvent("s3", "log", "r: pushed agent/x")
	thread, _ = st.Thread("s1")
	if props, err := svc.Proposals(ctx, thread); err != nil || len(props) != 1 {
		t.Fatalf("after new push = %+v, %v", props, err)
	}
}

func TestMultiTaskProposalsKeepTheirOwnTitles(t *testing.T) {
	svc, thread, api := setup(t)
	st := svc.Store
	api.mu.Lock()
	api.missing = map[string]bool{}
	api.mu.Unlock()

	nt, err := st.NewTask("Add dark mode", "s1")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreateSession(store.Session{ID: "s2", ParentID: "s1", Task: "Fix the login", TaskID: nt.ID, Agent: "claude", Mode: "hands-off", Prompt: "dark mode", Branch: "feat/add-dark-mode", Repos: thread[0].Repos}); err != nil {
		t.Fatal(err)
	}
	st.AddEvent("s2", "log", "r: pushed feat/add-dark-mode")
	st.AddEvent("s2", "prtitle", "Add dark mode toggle")
	thread, _ = st.Thread("s1")

	props, err := svc.Proposals(context.Background(), thread)
	if err != nil || len(props) != 2 {
		t.Fatalf("proposals = %+v, %v", props, err)
	}
	if props[0].Branch != "agent/x" || props[0].Title != "Fix the login redirect" {
		t.Errorf("first proposal should keep its own title: %+v", props[0])
	}
	if props[1].Branch != "feat/add-dark-mode" || props[1].Title != "Add dark mode toggle" {
		t.Errorf("second proposal = %+v", props[1])
	}
}
