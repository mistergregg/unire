package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestShouldDiscardPrivate(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	finished := now.Add(-3 * time.Minute)
	seen := now.Add(-3 * time.Minute)
	if !shouldDiscardPrivate(false, finished, seen, now) {
		t.Error("a finished private chat nobody has opened lately should be removed")
	}
	if shouldDiscardPrivate(true, finished, seen, now) {
		t.Error("a running chat stays")
	}
	if shouldDiscardPrivate(false, time.Time{}, seen, now) {
		t.Error("a chat that has not finished stays")
	}
	if shouldDiscardPrivate(false, now.Add(time.Minute), time.Time{}, now) {
		t.Error("a finish time in the future stays")
	}
	if shouldDiscardPrivate(false, finished, now.Add(-privateKeepFor+time.Millisecond), now) {
		t.Error("a chat opened inside the keep window stays")
	}
	if !shouldDiscardPrivate(false, finished, now.Add(-privateKeepFor), now) {
		t.Error("a chat last opened exactly at the end of the keep window can be removed")
	}
	if shouldDiscardPrivate(false, now.Add(-time.Minute), time.Time{}, now) {
		t.Error("a chat that finished a minute ago stays, even if nobody opened it")
	}
	if !shouldDiscardPrivate(false, finished, time.Time{}, now) {
		t.Error("a chat nobody opened, finished long enough ago, can be removed")
	}
}

func TestPrivateChatIsNotKept(t *testing.T) {
	e := newEnv(t)
	base := withServer(t, e, "tok")
	if err := e.srv.store.SetRepoMemory("g/greg/api", "The API serves widgets.", "earlier"); err != nil {
		t.Fatal(err)
	}
	e.box.out = "secret answer alpha"
	e.box.outFiles = map[string]string{"/workspace/.unire-out/api.brief.md": "LEAKED BRIEF"}

	code, sess := e.launch(base, map[string]any{"private": true, "task": "secret plan", "prompt": "do the secret thing"})
	if code != http.StatusCreated {
		t.Fatalf("launch = %d %v", code, sess)
	}
	if sess["private"] != true || sess["memory"] != true || sess["task"] != "secret plan" {
		t.Fatalf("session = %v", sess)
	}
	id := sess["id"].(string)
	e.waitStatus(id, "done")

	got, _, _ := e.srv.store.Session(id)
	if !got.Private || got.AgentConv != "" || got.AutoFix {
		t.Fatalf("stored session = %+v", got)
	}
	task, ok, _ := e.srv.store.Task(got.TaskID)
	if !ok || task.Title != "Private" {
		t.Fatalf("task = %+v", task)
	}
	if _, ok, _ := e.srv.store.Summary(id); ok {
		t.Error("a summary was saved")
	}
	if code, body := e.do("GET", "/api/memory/summaries/"+id, nil); code != http.StatusNotFound {
		t.Fatalf("summary endpoint = %d %s", code, body)
	}
	brief, _, _ := e.srv.store.RepoMemory("g/greg/api")
	if brief.Brief != "The API serves widgets." || brief.SessionID != "earlier" {
		t.Fatalf("brief changed: %+v", brief)
	}

	// Even if an agent thread id was stored, a reply is told the whole story
	// and does not resume that thread: the home was put back at the end of the turn.
	if err := e.srv.store.SetAgentConv(id, "conv-kept"); err != nil {
		t.Fatal(err)
	}
	e.box.out = "second answer"
	code, raw := e.do("POST", "/api/sessions/"+id+"/reply", map[string]any{"prompt": "and another"})
	if code != http.StatusCreated {
		t.Fatalf("reply = %d %s", code, raw)
	}
	var reply map[string]any
	json.Unmarshal([]byte(raw), &reply)
	rid := reply["id"].(string)
	e.waitStatus(rid, "done")
	if !strings.Contains(e.sentToAgent(), "secret answer alpha") {
		t.Fatalf("the reply was not told what the private chat already said:\n%s", e.sentToAgent())
	}
	// A follow-up inside the same turn (the pull request description) may resume
	// the conversation that turn just started. The next message must not resume
	// the id stored from an earlier turn: that home was put back.
	for _, c := range e.box.snapshot() {
		if slices.Contains(c.Argv, "--resume") && slices.Contains(c.Argv, "conv-kept") {
			t.Errorf("a private reply resumed the stored agent thread: %v", c.Argv)
		}
	}
	if child, _, _ := e.srv.store.Session(rid); !child.Private || child.AgentConv != "" {
		t.Fatalf("reply session = %+v", child)
	}

	if code, body := e.do("GET", "/api/sessions/"+id+"/fork", nil); code != http.StatusBadRequest || !strings.Contains(body, "not kept") {
		t.Fatalf("fork = %d %s", code, body)
	}
	if code, body := e.do("POST", "/api/sessions", map[string]any{"agent": "claude", "prompt": "start from it", "forkFrom": id, "network": "full"}); code != http.StatusBadRequest {
		t.Fatalf("start from private = %d %s", code, body)
	}

	code, ordinary := e.launch(base, map[string]any{"private": false, "task": "ordinary", "prompt": "keep this"})
	if code != http.StatusCreated {
		t.Fatalf("ordinary launch = %d %v", code, ordinary)
	}
	oid := ordinary["id"].(string)
	e.waitStatus(oid, "done")
	if code, body := e.do("POST", "/api/sessions/"+id+"/parent", map[string]any{"parent": oid}); code != 200 {
		t.Fatalf("a private chat should be able to follow an ordinary one: %d %s", code, body)
	}
	if code, body := e.do("POST", "/api/sessions/"+oid+"/parent", map[string]any{"parent": id}); code != http.StatusBadRequest || !strings.Contains(body, "cannot be a parent") {
		t.Fatalf("ordinary chat following a private one = %d %s", code, body)
	}
	if code, body := e.do("POST", "/api/sessions", map[string]any{"agent": "claude", "prompt": "follow it", "parent": id, "network": "full"}); code != http.StatusBadRequest {
		t.Fatalf("new chat with a private parent = %d %s", code, body)
	}
	if code, body := e.do("POST", "/api/sessions/"+oid+"/discard", nil); code != http.StatusBadRequest {
		t.Fatalf("discard ordinary = %d %s", code, body)
	}

	if code, body := e.do("POST", "/api/sessions/"+id+"/discard", nil); code != 200 {
		t.Fatalf("discard = %d %s", code, body)
	}
	if code, body := e.do("GET", "/api/sessions/"+id, nil); code != http.StatusNotFound {
		t.Fatalf("private chat after discard = %d %s", code, body)
	}
	if code, body := e.do("GET", "/api/sessions/"+rid, nil); code != http.StatusNotFound {
		t.Fatalf("private reply after discard = %d %s", code, body)
	}
	if _, ok, _ := e.srv.store.Session(oid); !ok {
		t.Fatal("discard removed the ordinary chat")
	}

	e.box.out = "gone on restart"
	code, again := e.launch(base, map[string]any{"private": true, "prompt": "this one is left open"})
	if code != http.StatusCreated {
		t.Fatalf("second private = %d %v", code, again)
	}
	againID := again["id"].(string)
	e.waitStatus(againID, "done")
	e.restart()
	if code, body := e.do("GET", "/api/sessions/"+againID, nil); code != http.StatusNotFound {
		t.Fatalf("private chat after restart = %d %s", code, body)
	}
	if code, body := e.do("GET", "/api/sessions/"+oid, nil); code != 200 {
		t.Fatalf("ordinary chat after restart = %d %s", code, body)
	}
}

func TestPrivateChatWaitsAndARunningOneCanBeDiscarded(t *testing.T) {
	e := newEnv(t)
	base := withServer(t, e, "tok")
	e.box.block = make(chan struct{})

	code, ordinary := e.launch(base, nil)
	if code != http.StatusCreated {
		t.Fatalf("launch = %d %v", code, ordinary)
	}
	oid := ordinary["id"].(string)
	e.waitStatus(oid, "running")
	if code, res := e.launch(base, map[string]any{"private": true}); code != http.StatusBadRequest || !strings.Contains(fmt.Sprint(res["error"]), "other chats") {
		t.Fatalf("private while another chat runs = %d %v", code, res)
	}
	close(e.box.block)
	e.waitStatus(oid, "done")

	e.box.block = make(chan struct{})
	code, priv := e.launch(base, map[string]any{"private": true, "prompt": "still running"})
	if code != http.StatusCreated {
		t.Fatalf("private launch = %d %v", code, priv)
	}
	pid := priv["id"].(string)
	e.waitStatus(pid, "running")
	if code, res := e.launch(base, map[string]any{"private": false, "prompt": "not yet"}); code != http.StatusBadRequest || !strings.Contains(fmt.Sprint(res["error"]), "private chat") {
		t.Fatalf("ordinary while private runs = %d %v", code, res)
	}
	// Deleting a running private chat stops it and removes the conversation.
	if code, body := e.do("DELETE", "/api/sessions/"+pid, nil); code != 200 {
		t.Fatalf("delete running private = %d %s", code, body)
	}
	if code, body := e.do("GET", "/api/sessions/"+pid, nil); code != http.StatusNotFound {
		t.Fatalf("after delete = %d %s", code, body)
	}
	// The agent was asked to stop. Let it finish so the test process can exit.
	select {
	case <-e.box.block:
	default:
		close(e.box.block)
	}
}
