package server

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/mistergregg/unire/internal/store"
)

func TestTasksAPI(t *testing.T) {
	e := newEnv(t)
	if code, _ := e.do("GET", "/api/tasks", nil); code != 401 {
		t.Fatalf("without a login = %d", code)
	}
	e.setup()
	st := e.srv.store
	add := func(x store.Session) {
		x.Agent, x.Mode, x.Prompt, x.Branch = "claude", "hands-off", "p", "agent/"+x.ID
		if err := st.CreateSession(x); err != nil {
			t.Fatal(err)
		}
	}
	add(store.Session{ID: "a1", Task: "Fix login", Model: "big"})
	add(store.Session{ID: "a2", Task: "Fix login", ParentID: "a1", Model: "small"})
	add(store.Session{ID: "b1", Task: "Follow-up", TaskID: store.AutoTaskID("a1")})
	st.MarkFinished("a1", store.StatusDone, "")
	st.MarkFinished("a2", store.StatusDone, "")
	st.MarkFinished("b1", store.StatusDone, "")
	st.AddPullRequest(store.PullRequest{RootID: "a1", ServerID: "g", Repo: "o/r", Number: 7, Branch: "agent/a1", Title: "Fix", URL: "u", State: "merged"})

	code, body := e.do("GET", "/api/tasks", nil)
	if code != 200 {
		t.Fatalf("list = %d %s", code, body)
	}
	var list struct {
		Tasks []taskView `json:"tasks"`
	}
	json.Unmarshal([]byte(body), &list)
	if len(list.Tasks) != 1 {
		t.Fatalf("tasks = %s", body)
	}
	v := list.Tasks[0]
	if v.ID != "t-a1" || v.Title != "Fix login" || v.Status != "merged" || v.Turns != 3 || v.Pulls != 1 || len(v.Chats) != 2 {
		t.Errorf("task = %+v", v)
	}
	// b1 ran on the agent's default model.
	if len(v.Agents) != 3 || v.Agents[0] != "claude/big" || v.Agents[1] != "claude/small" || v.Agents[2] != "claude" {
		t.Errorf("agents = %v", v.Agents)
	}

	code, body = e.do("GET", "/api/tasks/t-a1", nil)
	if code != 200 {
		t.Fatalf("detail = %d %s", code, body)
	}
	var d struct {
		Chats []chatRef  `json:"chats"`
		Turns []taskTurn `json:"turns"`
		Pulls []taskPull `json:"pulls"`
		Task  taskView   `json:"task"`
	}
	json.Unmarshal([]byte(body), &d)
	if len(d.Chats) != 2 || d.Chats[1].ID != "b1" || d.Chats[1].Title != "Follow-up" {
		t.Errorf("chats = %+v", d.Chats)
	}
	if len(d.Turns) != 3 || d.Turns[1].Chat != "a1" || d.Turns[2].Chat != "b1" {
		t.Errorf("turns = %+v", d.Turns)
	}
	if len(d.Pulls) != 1 || d.Pulls[0].Number != 7 || d.Pulls[0].State != "merged" {
		t.Errorf("pulls = %+v", d.Pulls)
	}

	if code, _ := e.do("GET", "/api/tasks/t-nope", nil); code != 404 {
		t.Errorf("unknown task = %d", code)
	}
	// A session says which task it worked on.
	if _, body := e.do("GET", "/api/sessions/b1", nil); !strings.Contains(body, `"taskId":"t-a1"`) {
		t.Errorf("session = %s", body)
	}
}

func taskDetailOf(t *testing.T, e *env, id string) (taskView, []taskTurn, []taskEventView) {
	t.Helper()
	code, body := e.do("GET", "/api/tasks/"+id, nil)
	if code != 200 {
		t.Fatalf("task %s = %d %s", id, code, body)
	}
	var d struct {
		Task   taskView        `json:"task"`
		Turns  []taskTurn      `json:"turns"`
		Events []taskEventView `json:"events"`
	}
	json.Unmarshal([]byte(body), &d)
	return d.Task, d.Turns, d.Events
}

// "New task from here", the owner's mark, and carrying a task on in a new chat.
func TestTaskActions(t *testing.T) {
	e := newEnv(t)
	base := withServer(t, e, "tok")
	e.box.mu.Lock()
	e.box.out = "done\n"
	e.box.mu.Unlock()
	_, first := e.launch(base, nil)
	id1 := first["id"].(string)
	e.waitStatus(id1, "done")
	firstTask := first["taskId"].(string)

	// A new task in the same chat; the next message works on it.
	code, body := e.do("POST", "/api/tasks", map[string]any{"title": "Also fix the footer", "chat": id1, "label": "ui"})
	if code != 201 {
		t.Fatalf("create = %d %s", code, body)
	}
	var created struct {
		Task taskView `json:"task"`
	}
	json.Unmarshal([]byte(body), &created)
	if created.Task.Label != "ui" || created.Task.Title != "Also fix the footer" || len(created.Task.Chats) != 1 {
		t.Fatalf("created = %+v", created.Task)
	}
	code, body = e.do("GET", "/api/tasks?chat="+id1, nil)
	if code != 200 || !strings.Contains(body, firstTask) || !strings.Contains(body, created.Task.ID) {
		t.Errorf("the chat lists both tasks: %s", body)
	}
	_, second := replyTo(e, id1, map[string]any{"prompt": "now the footer", "taskId": created.Task.ID})
	id2 := second["id"].(string)
	e.waitStatus(id2, "done")
	if second["taskId"] != created.Task.ID {
		t.Errorf("the reply works on the new task: %v", second["taskId"])
	}
	_, third := replyTo(e, id2, map[string]any{"prompt": "and make it blue"})
	e.waitStatus(third["id"].(string), "done")
	if third["taskId"] != created.Task.ID {
		t.Errorf("the next reply stays on it: %v", third["taskId"])
	}
	if code, _ := replyTo(e, third["id"].(string), map[string]any{"prompt": "x", "taskId": "t-nope"}); code != 400 {
		t.Errorf("an unknown task = %d", code)
	}
	v, turns, _ := taskDetailOf(t, e, created.Task.ID)
	if v.Turns != 2 || len(turns) != 2 || turns[0].StartedBy != "owner" || !turns[0].AgentRan {
		t.Errorf("task = %+v turns = %+v", v, turns)
	}

	// The owner's mark.
	if code, body := e.do("PATCH", "/api/tasks/"+firstTask, map[string]any{"outcome": "rework", "label": "feature"}); code != 200 || !strings.Contains(body, `"outcome":"rework"`) {
		t.Errorf("mark = %d %s", code, body)
	}
	if code, _ := e.do("PATCH", "/api/tasks/"+firstTask, map[string]any{"label": "nonsense"}); code != 400 {
		t.Errorf("a bad label = %d", code)
	}
	if code, _ := e.do("PATCH", "/api/tasks/t-nope", map[string]any{"label": "ui"}); code != 404 {
		t.Errorf("an unknown task = %d", code)
	}
	if code, _ := e.do("PATCH", "/api/tasks/"+firstTask, map[string]any{"title": "  "}); code != 400 {
		t.Errorf("an empty title = %d", code)
	}

	// A follow-up in a new chat carries the first task on.
	_, other := e.launch(base, map[string]any{"prompt": "the login still fails", "taskId": firstTask})
	e.waitStatus(other["id"].(string), "done")
	v, turns, events := taskDetailOf(t, e, firstTask)
	if len(v.Chats) != 2 || v.Chats[1] != other["id"] || len(turns) != 2 {
		t.Errorf("the follow-up chat joins the task: %+v", v)
	}
	var kinds []string
	for _, ev := range events {
		kinds = append(kinds, ev.Kind)
	}
	if strings.Join(kinds, " ") != "labeled marked" {
		t.Errorf("events = %v", kinds)
	}
}

// A task with nothing pushed and no pull request is guessed to be a question.
func TestATaskWithNothingPushedIsGuessedAQuestion(t *testing.T) {
	e := newEnv(t)
	e.setup()
	st := e.srv.store
	st.CreateSession(store.Session{ID: "q1", Task: "Why is it slow?", Agent: "claude", Mode: "hands-off", Prompt: "p", Branch: "agent/q1"})
	st.MarkFinished("q1", store.StatusDone, "")
	st.CreateSession(store.Session{ID: "w1", Task: "Fix it", Agent: "claude", Mode: "hands-off", Prompt: "p", Branch: "agent/w1"})
	st.AddEvent("w1", "log", "api: pushed agent/w1")
	st.MarkFinished("w1", store.StatusDone, "")
	v, _, _ := taskDetailOf(t, e, "t-q1")
	if v.Guess != "question" {
		t.Errorf("q1 guess = %q", v.Guess)
	}
	if v, _, _ := taskDetailOf(t, e, "t-w1"); v.Guess != "" {
		t.Errorf("w1 pushed, guess = %q", v.Guess)
	}
	label := "docs"
	st.UpdateTask("t-q1", store.TaskChange{Label: &label})
	if v, _, _ := taskDetailOf(t, e, "t-q1"); v.Guess != "" || v.Label != "docs" {
		t.Errorf("a label set by the owner wins: %+v", v)
	}
}

func TestBranchingAcrossMultipleTasksAndMergedPRs(t *testing.T) {
	e := newEnv(t)
	base := withServer(t, e, "tok")
	e.box.mu.Lock()
	e.box.out = "done\n"
	e.box.mu.Unlock()

	code, first := e.launch(base, map[string]any{"task": "", "prompt": "Fix login redirect"})
	if code != 201 {
		t.Fatalf("launch = %d %v", code, first)
	}
	id1 := first["id"].(string)
	e.waitStatus(id1, "done")
	if first["branch"] != "fix/fix-login-redirect" {
		t.Fatalf("first branch = %v, want fix/fix-login-redirect", first["branch"])
	}
	firstTask := first["taskId"].(string)

	// Open and merge a PR on the first task's branch.
	if err := e.srv.store.AddPullRequest(store.PullRequest{
		RootID: id1, ServerID: "srv", Repo: "greg/api", Number: 10,
		Branch: "fix/fix-login-redirect", Base: "main", Title: "Fix login redirect", URL: "http://g/10", State: "merged", TaskID: firstTask,
	}); err != nil {
		t.Fatal(err)
	}

	// A new task in the same chat gets its own clean branch from the base branch.
	code, body := e.do("POST", "/api/tasks", map[string]any{"title": "Setup guide", "chat": id1, "label": "docs"})
	if code != 201 {
		t.Fatalf("create task = %d %s", code, body)
	}
	var created struct {
		Task taskView `json:"task"`
	}
	json.Unmarshal([]byte(body), &created)
	code, second := replyTo(e, id1, map[string]any{"prompt": "write docs", "taskId": created.Task.ID})
	if code != 201 {
		t.Fatalf("reply new task = %d %v", code, second)
	}
	id2 := second["id"].(string)
	e.waitStatus(id2, "done")
	if second["branch"] != "docs/setup-guide" {
		t.Errorf("second task branch = %v, want docs/setup-guide", second["branch"])
	}

	// Continuing the first task after its PR merged increments the branch instead of reusing the merged one.
	code, third := replyTo(e, id2, map[string]any{"prompt": "also handle oauth state", "taskId": firstTask})
	if code != 201 {
		t.Fatalf("reply after merge = %d %v", code, third)
	}
	id3 := third["id"].(string)
	e.waitStatus(id3, "done")
	if third["branch"] != "fix/fix-login-redirect-2" {
		t.Errorf("post-merge branch = %v, want fix/fix-login-redirect-2", third["branch"])
	}

	// An open PR on the incremented branch keeps subsequent replies on that branch.
	if err := e.srv.store.AddPullRequest(store.PullRequest{
		RootID: id1, ServerID: "srv", Repo: "greg/api", Number: 11,
		Branch: "fix/fix-login-redirect-2", Base: "main", Title: "Fix login redirect 2", URL: "http://g/11", State: "open", TaskID: firstTask,
	}); err != nil {
		t.Fatal(err)
	}
	// Reply to the new task while PR #11 is open on task 1 -> task 2 stays on docs/setup-guide.
	code, fourth := replyTo(e, id3, map[string]any{"prompt": "tweak docs", "taskId": created.Task.ID})
	if code != 201 {
		t.Fatalf("reply to second task = %d %v", code, fourth)
	}
	e.waitStatus(fourth["id"].(string), "done")
	if fourth["branch"] != "docs/setup-guide" {
		t.Errorf("back to second task branch = %v, want docs/setup-guide", fourth["branch"])
	}

	// Continuing task 1 in a new chat increments again (-3).
	code, fifth := e.launch(base, map[string]any{"prompt": "one more check", "taskId": firstTask})
	if code != 201 {
		t.Fatalf("continue in new chat = %d %v", code, fifth)
	}
	e.waitStatus(fifth["id"].(string), "done")
	if fifth["branch"] != "fix/fix-login-redirect-3" {
		t.Errorf("continue in new chat branch = %v, want fix/fix-login-redirect-3", fifth["branch"])
	}
}
