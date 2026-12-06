package server

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/mistergregg/unire/internal/store"
)

func TestUnviewedChats(t *testing.T) {
	e := newEnv(t)
	e.setup()
	st := e.srv.store
	mk := func(id, parent string, finish bool) {
		if err := st.CreateSession(store.Session{ID: id, ParentID: parent, Task: "chat " + id, Agent: "claude", Mode: "hands-off", Prompt: "p"}); err != nil {
			t.Fatal(err)
		}
		if finish {
			st.MarkFinished(id, store.StatusDone, "")
		}
	}
	unviewed := func() map[string]bool {
		t.Helper()
		code, body := e.do("GET", "/api/sessions", nil)
		if code != http.StatusOK {
			t.Fatalf("list = %d %s", code, body)
		}
		var list []struct {
			ID       string `json:"id"`
			Unviewed bool   `json:"unviewed"`
		}
		json.Unmarshal([]byte(body), &list)
		out := map[string]bool{}
		for _, s := range list {
			out[s.ID] = s.Unviewed
		}
		return out
	}
	mk("a", "", true)
	mk("a2", "a", true)
	mk("busy", "", false)
	if got := unviewed(); !got["a"] || got["busy"] {
		t.Fatalf("a finished chat nobody looked at is unviewed, a running one is not: %v", got)
	}
	// Any turn of the chat marks the whole chat.
	if code, body := e.do("POST", "/api/sessions/viewed", map[string]any{"ids": []string{"a2", "gone"}}); code != http.StatusOK {
		t.Fatalf("viewed = %d %s", code, body)
	}
	if got := unviewed(); got["a"] {
		t.Fatalf("looked at: %v", got)
	}
	// A later turn that finishes makes it unviewed again.
	time.Sleep(1100 * time.Millisecond)
	mk("a3", "a2", true)
	if got := unviewed(); !got["a"] {
		t.Fatalf("a new finished turn: %v", got)
	}
}
