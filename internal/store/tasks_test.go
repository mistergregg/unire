package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func newTurn(t *testing.T, s *Store, id, parent, task string) Session {
	t.Helper()
	if err := s.CreateSession(Session{ID: id, Task: "chat " + id, Agent: "claude", Model: "m1", Mode: "m", Prompt: "p", Branch: "b-" + id, ParentID: parent, TaskID: task}); err != nil {
		t.Fatal(err)
	}
	x, ok, err := s.Session(id)
	if err != nil || !ok {
		t.Fatalf("session %s: %v %v", id, ok, err)
	}
	return x
}

func TestANewConversationGetsATaskAndRepliesKeepIt(t *testing.T) {
	s, _ := open(t)
	first := newTurn(t, s, "a1", "", "")
	if first.TaskID != AutoTaskID("a1") {
		t.Fatalf("task = %q", first.TaskID)
	}
	reply := newTurn(t, s, "a2", "a1", "")
	if reply.TaskID != first.TaskID {
		t.Errorf("the reply works on %q, want %q", reply.TaskID, first.TaskID)
	}
	task, ok, err := s.Task(first.TaskID)
	if err != nil || !ok || task.Title != "chat a1" {
		t.Fatalf("task = %+v %v %v", task, ok, err)
	}
	chats, _ := s.TaskChats(first.TaskID)
	if len(chats) != 1 || chats[0] != "a1" {
		t.Errorf("chats = %v", chats)
	}
	turns, _ := s.TaskSessions(first.TaskID)
	if len(turns) != 2 {
		t.Errorf("turns = %d", len(turns))
	}
	// Naming the conversation names its task.
	if err := s.SetTask("a1", "Fix login"); err != nil {
		t.Fatal(err)
	}
	task, _, _ = s.Task(first.TaskID)
	if task.Title != "Fix login" {
		t.Errorf("title = %q", task.Title)
	}
}

func TestATaskCanSpanConversationsAndAConversationHoldSeveral(t *testing.T) {
	s, _ := open(t)
	newTurn(t, s, "a1", "", "")
	newTurn(t, s, "b1", "", "")
	// A later conversation carries on a's task.
	later := newTurn(t, s, "c1", "", AutoTaskID("a1"))
	if later.TaskID != AutoTaskID("a1") {
		t.Fatalf("task = %q", later.TaskID)
	}
	if _, ok, _ := s.Task(AutoTaskID("c1")); ok {
		t.Error("a conversation that carries on a task gets no task of its own")
	}
	chats, _ := s.TaskChats(AutoTaskID("a1"))
	if len(chats) != 2 || chats[0] != "a1" || chats[1] != "c1" {
		t.Errorf("chats = %v", chats)
	}
	// A reply in b moves on to a's task too: b now holds two tasks.
	newTurn(t, s, "b2", "b1", AutoTaskID("a1"))
	tasks, _ := s.ChatTasks("b1")
	if len(tasks) != 2 || tasks[0].ID != AutoTaskID("b1") || tasks[1].ID != AutoTaskID("a1") {
		t.Errorf("b's tasks = %+v", tasks)
	}
	// The turn after that stays on the task it moved to.
	if x := newTurn(t, s, "b3", "b2", ""); x.TaskID != AutoTaskID("a1") {
		t.Errorf("b3 works on %q", x.TaskID)
	}
	err := s.CreateSession(Session{ID: "d1", Task: "t", Agent: "claude", Mode: "m", Prompt: "p", Branch: "b", TaskID: "t-none"})
	if !errors.Is(err, ErrNoTask) {
		t.Errorf("an unknown task: err = %v", err)
	}
	if _, ok, _ := s.Session("d1"); ok {
		t.Error("the session is not saved when its task is unknown")
	}
}

func TestPullRequestsBelongToATask(t *testing.T) {
	s, _ := open(t)
	newTurn(t, s, "a1", "", "")
	newTurn(t, s, "c1", "", "")
	// Without a task given, the conversation's.
	if err := s.AddPullRequest(PullRequest{RootID: "a1", ServerID: "g", Repo: "o/r", Number: 1, Branch: "b", Title: "T", URL: "u"}); err != nil {
		t.Fatal(err)
	}
	// Given: the task of the turn that pushed it.
	if err := s.AddPullRequest(PullRequest{RootID: "c1", ServerID: "g", Repo: "o/r", Number: 2, Branch: "c", Title: "U", URL: "u", TaskID: AutoTaskID("a1")}); err != nil {
		t.Fatal(err)
	}
	prs, err := s.TaskPullRequests(AutoTaskID("a1"))
	if err != nil || len(prs) != 2 {
		t.Fatalf("prs = %+v %v", prs, err)
	}
	if prs[0].TaskID != AutoTaskID("a1") || prs[1].RootID != "c1" {
		t.Errorf("prs = %+v", prs)
	}
	if prs, _ := s.TaskPullRequests(AutoTaskID("c1")); len(prs) != 0 {
		t.Errorf("c's own task has %d", len(prs))
	}
}

func TestTasksListsOnlyTasksWithTurnsNewestFirst(t *testing.T) {
	s, _ := open(t)
	now := int64(1000)
	s.now = func() time.Time { return time.Unix(now, 0) }
	newTurn(t, s, "a1", "", "")
	now = 2000
	newTurn(t, s, "b1", "", "")
	now = 3000
	newTurn(t, s, "c1", "", "")
	now = 4000
	newTurn(t, s, "a2", "a1", "")
	if err := s.MarkFinished("b1", StatusDone, ""); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.DeleteSession("b1"); err != nil || !ok {
		t.Fatal(ok, err)
	}
	list, err := s.Tasks(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].ID != AutoTaskID("a1") || list[1].ID != AutoTaskID("c1") {
		t.Errorf("tasks = %+v", list)
	}
}

// Every conversation in a database from before tasks becomes one task, with its
// turns and pull requests; a conversation whose first turn was deleted starts at
// its next one.
func TestExistingConversationsBecomeTasks(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, DBFileName))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at INTEGER NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	for i, m := range migrations[:18] {
		if _, err := db.Exec(m); err != nil {
			t.Fatalf("migration %d: %v", i+1, err)
		}
		db.Exec(`INSERT INTO schema_migrations VALUES (?, 0)`, i+1)
	}
	add := func(id, parent, task string, at int) {
		if _, err := db.Exec(`INSERT INTO sessions (id, task, agent, mode, prompt, branch, status, repos, created_at, parent_id) VALUES (?, ?, 'claude', 'm', 'p', 'b', 'done', '[]', ?, ?)`, id, task, at, parent); err != nil {
			t.Fatal(err)
		}
	}
	add("a1", "", "Fix login", 1)
	add("a2", "a1", "", 2)
	add("a3", "a2", "", 3)
	add("b1", "", "Bump deps", 4)
	add("c2", "c1", "", 5) // c1 was deleted
	add("c3", "c2", "", 6)
	for _, pr := range []struct {
		root string
		n    int
	}{{"a1", 1}, {"b1", 2}, {"c1", 3}, {"gone", 4}} {
		if _, err := db.Exec(`INSERT INTO pull_requests (root_id, server_id, repo, number, branch, title, url, created_at) VALUES (?, 'g', 'o/r', ?, 'b', 't', 'u', 1)`, pr.root, pr.n); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	for id, want := range map[string]string{"a1": "t-a1", "a2": "t-a1", "a3": "t-a1", "b1": "t-b1", "c2": "t-c2", "c3": "t-c2"} {
		x, _, _ := s.Session(id)
		if x.TaskID != want {
			t.Errorf("%s works on %q, want %q", id, x.TaskID, want)
		}
	}
	if task, _, _ := s.Task("t-a1"); task.Title != "Fix login" {
		t.Errorf("a's title = %q", task.Title)
	}
	if chats, _ := s.TaskChats("t-c2"); len(chats) != 1 || chats[0] != "c2" {
		t.Errorf("c's chats = %v", chats)
	}
	prs, _ := s.AllPullRequests()
	want := map[int]string{1: "t-a1", 2: "t-b1", 3: "t-c2", 4: ""}
	for _, p := range prs {
		if p.TaskID != want[p.Number] {
			t.Errorf("pr %d is on %q, want %q", p.Number, p.TaskID, want[p.Number])
		}
	}
	list, _ := s.Tasks(10)
	if len(list) != 3 {
		t.Errorf("tasks = %d, want 3", len(list))
	}
	// A reply after the upgrade stays on its conversation's task.
	if x := newTurn(t, s, "a4", "a3", ""); x.TaskID != "t-a1" {
		t.Errorf("a4 works on %q", x.TaskID)
	}
}
