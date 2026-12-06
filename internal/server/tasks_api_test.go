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
