package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mistergregg/unire/internal/store"
)

func (f *fakeCI) setBehind(n int, conflict bool) {
	f.svc.ClearCache()
	f.mu.Lock()
	f.behind, f.conflict, f.noChecks = n, conflict, true // no checks, so only the update is in play
	f.mu.Unlock()
}

func (f *fakeCI) updateCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.updates
}

func TestPullRequestBehindItsBaseIsUpdatedByItself(t *testing.T) {
	e, ci, _ := autoFixEnv(t)
	ci.setBehind(3, false)
	if n := e.srv.autoFixOnce(context.Background()); n != 0 {
		t.Fatalf("a clean update needs no agent turn, started %d", n)
	}
	if ci.updateCount() != 1 {
		t.Fatalf("the branch should be updated once, got %d", ci.updateCount())
	}
	// Now current: nothing more to do, and no second update.
	e.srv.autoFixOnce(context.Background())
	if ci.updateCount() != 1 {
		t.Fatalf("a branch that is current is left alone, updates=%d", ci.updateCount())
	}
}

func TestPullRequestThatIsCurrentIsNotUpdated(t *testing.T) {
	e, ci, _ := autoFixEnv(t)
	ci.setBehind(0, false)
	e.srv.autoFixOnce(context.Background())
	if ci.updateCount() != 0 {
		t.Fatalf("nothing to bring in, updates=%d", ci.updateCount())
	}
}

func TestConflictWithTheBaseStartsATurnForTheAgentTwiceAtMost(t *testing.T) {
	e, ci, _ := autoFixEnv(t)
	ci.setBehind(2, true)
	ctx := context.Background()
	for try := 1; try <= maxKeepTries; try++ {
		if n := e.srv.autoFixOnce(ctx); n != 1 {
			t.Fatalf("try %d: a conflict starts a turn, started %d", try, n)
		}
		turn := lastTurn(t, e)
		for _, want := range []string{"fallen behind main", "cannot be updated automatically", "git merge origin/main", "do not just pick one side"} {
			if !strings.Contains(turn.Prompt, want) {
				t.Errorf("the prompt should contain %q:\n%s", want, turn.Prompt)
			}
		}
		e.waitStatus(turn.ID, "done")
	}
	if n := e.srv.autoFixOnce(ctx); n != 0 {
		t.Fatalf("after %d tries it stops, started %d", maxKeepTries, n)
	}
	if ci.updateCount() != 0 {
		t.Fatal("a conflicting branch must never be reported as updated")
	}
}

func TestBranchUpdatesAreOffWhenTheSwitchIsOff(t *testing.T) {
	e, ci, _ := autoFixEnv(t)
	ci.setBehind(3, false)
	e.do("POST", "/api/sessions/c1/autofix", map[string]any{"on": false})
	e.srv.autoFixOnce(context.Background())
	if ci.updateCount() != 0 {
		t.Fatalf("with the switch off nothing is updated, updates=%d", ci.updateCount())
	}
}

// openKeepEnv sets up a finished turn that pushed branch agent/b without opening a PR yet.
func openKeepEnv(t *testing.T, behind int, conflict bool) (*env, *fakeCI) {
	t.Helper()
	e := newEnv(t)
	e.setup()
	ci := &fakeCI{svc: e.srv.pulls}
	ci.set("sha1", false)
	ci.setBehind(behind, conflict)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET" && r.URL.Path == "/api/v3/repos/o/r":
			w.Write([]byte(`{"default_branch":"main"}`))
		case r.Method == "POST" && r.URL.Path == "/api/v3/repos/o/r/pulls":
			w.Write([]byte(`{"number":5,"title":"Fix it","html_url":"http://gh/pr/5","state":"open","head":{"ref":"agent/b","sha":"sha1"},"base":{"ref":"main"}}`))
		case r.Method == "GET" && r.URL.Path == "/api/v3/repos/o/r/branches/agent/b":
			w.Write([]byte(`{"name":"agent/b"}`))
		case r.Method == "GET" && r.URL.Path == "/api/v3/repos/o/r/compare/main...agent/b":
			w.Write([]byte(`{"status":"ahead","ahead_by":1}`))
		case r.Method == "GET" && r.URL.Path == "/api/v3/repos/o/r/pulls":
			w.Write([]byte(`[]`))
		default:
			ci.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	if code, body := e.do("POST", "/api/servers", map[string]any{"name": "G", "type": "github", "baseUrl": srv.URL, "token": "t"}); code != http.StatusCreated {
		t.Fatalf("add server = %d %s", code, body)
	}
	ref := store.RepoRef{ServerID: "g", FullName: "o/r", CloneURL: srv.URL + "/o/r.git"}
	st := e.srv.store
	if err := st.CreateSession(store.Session{ID: "c1", Task: "Fix it", Agent: "claude", Mode: "hands-off", Prompt: "p", Branch: "agent/b", Repos: []store.RepoRef{ref}}); err != nil {
		t.Fatal(err)
	}
	st.MarkRunning("c1")
	st.MarkFinished("c1", store.StatusDone, "")
	st.AddEvent("c1", "log", "r: pushed agent/b")
	return e, ci
}

func TestOpeningAPullRequestUpdatesABehindBranchRightAway(t *testing.T) {
	e, ci := openKeepEnv(t, 3, false)
	code, body := e.do("POST", "/api/sessions/c1/pulls", map[string]any{"serverId": "g", "repo": "o/r", "branch": "agent/b", "title": "Fix it"})
	if code != http.StatusOK {
		t.Fatalf("open pull = %d %s", code, body)
	}
	if ci.updateCount() != 1 {
		t.Fatalf("opening a behind PR must update it immediately, updates=%d", ci.updateCount())
	}

	// With auto-fix turned off for the conversation, opening a PR leaves the branch alone.
	e2, ci2 := openKeepEnv(t, 3, false)
	e2.do("POST", "/api/sessions/c1/autofix", map[string]any{"on": false})
	if code, body := e2.do("POST", "/api/sessions/c1/pulls", map[string]any{"serverId": "g", "repo": "o/r", "branch": "agent/b", "title": "Fix it"}); code != http.StatusOK {
		t.Fatalf("open pull = %d %s", code, body)
	}
	if ci2.updateCount() != 0 {
		t.Fatalf("with auto-fix off, opening a PR must not update it, updates=%d", ci2.updateCount())
	}
}

func TestOpeningAPullRequestWithConflictStartsResolutionRightAway(t *testing.T) {
	e, ci := openKeepEnv(t, 2, true)
	code, body := e.do("POST", "/api/sessions/c1/pulls", map[string]any{"serverId": "g", "repo": "o/r", "branch": "agent/b", "title": "Fix it"})
	if code != http.StatusOK {
		t.Fatalf("open pull = %d %s", code, body)
	}
	turn := lastTurn(t, e)
	if turn.ID == "c1" || !strings.Contains(turn.Prompt, "git merge origin/main") {
		t.Fatalf("expected conflict resolution turn immediately, got %+v", turn)
	}
	e.waitStatus(turn.ID, "done")
	if ci.updateCount() != 0 {
		t.Fatal("a conflicting branch must not be reported as updated")
	}
}

func TestAutoOpeningAPullRequestUpdatesABehindBranchRightAway(t *testing.T) {
	e, ci := openKeepEnv(t, 2, false)
	e.do("PUT", "/api/pulls/settings", map[string]any{"autoOpen": true})
	e.srv.store.AddEvent("c1", "prtitle", "Fix it")
	e.srv.store.AddEvent("c1", "prbody", "Fixed.")
	lines := e.srv.afterTurn(context.Background(), "c1")
	if ci.updateCount() != 1 {
		t.Fatalf("auto-opening a behind PR must update it immediately, updates=%d, lines=%q", ci.updateCount(), lines)
	}
	if !strings.Contains(strings.Join(lines, "\n"), "updated its branch") {
		t.Errorf("expected update note in turn log, got %q", lines)
	}

	// On conflict during auto-open (while the turn is still running), afterFinish
	// starts the resolution turn once the session is marked done.
	e2, ci2 := openKeepEnv(t, 2, true)
	e2.do("PUT", "/api/pulls/settings", map[string]any{"autoOpen": true})
	e2.srv.store.AddEvent("c1", "prtitle", "Fix it")
	e2.srv.store.AddEvent("c1", "prbody", "Fixed.")
	if _, err := e2.srv.store.DB().Exec(`UPDATE sessions SET status = 'running' WHERE id = 'c1'`); err != nil {
		t.Fatal(err)
	}
	_ = e2.srv.afterTurn(context.Background(), "c1")
	e2.srv.store.MarkFinished("c1", store.StatusDone, "")
	e2.srv.afterFinish("c1")
	e2.srv.bgWG.Wait()
	turn := lastTurn(t, e2)
	if turn.ID == "c1" || !strings.Contains(turn.Prompt, "git merge origin/main") {
		t.Fatalf("expected conflict resolution turn after auto-open finish, got %+v", turn)
	}
	e2.waitStatus(turn.ID, "done")
	if ci2.updateCount() != 0 {
		t.Fatal("a conflicting branch must not be reported as updated")
	}

	// Auto-open with AutoFix turned off leaves the behind branch alone.
	e3, ci3 := openKeepEnv(t, 2, false)
	e3.do("PUT", "/api/pulls/settings", map[string]any{"autoOpen": true})
	e3.do("POST", "/api/sessions/c1/autofix", map[string]any{"on": false})
	e3.srv.store.AddEvent("c1", "prtitle", "Fix it")
	e3.srv.store.AddEvent("c1", "prbody", "Fixed.")
	_ = e3.srv.afterTurn(context.Background(), "c1")
	if ci3.updateCount() != 0 {
		t.Fatalf("auto-open with auto-fix off must not update branch, updates=%d", ci3.updateCount())
	}
}
