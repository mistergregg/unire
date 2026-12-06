package store

import (
	"testing"
	"time"
)

func TestMarkViewed(t *testing.T) {
	s, _ := open(t)
	x := Session{ID: "abc", Task: "t", Agent: "claude", Mode: "hands-off", Prompt: "p", Branch: "b"}
	if err := s.CreateSession(x); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.ViewedAt([]string{"abc"}); len(got) != 0 {
		t.Fatalf("a new chat has not been looked at: %v", got)
	}
	at := time.Unix(1_800_000_000, 0)
	s.now = func() time.Time { return at }
	if err := s.MarkViewed("abc", "missing"); err != nil {
		t.Fatal(err)
	}
	got, _ := s.ViewedAt([]string{"abc", "missing"})
	if len(got) != 1 || !got["abc"].Equal(at) {
		t.Fatalf("viewed = %v", got)
	}
	// A clock that steps back never moves the mark back.
	s.now = func() time.Time { return at.Add(-time.Hour) }
	_ = s.MarkViewed("abc")
	if got, _ := s.ViewedAt([]string{"abc"}); !got["abc"].Equal(at) {
		t.Errorf("viewed moved back: %v", got)
	}
	_ = s.MarkFinished("abc", StatusDone, "")
	if ok, _ := s.DeleteSession("abc"); !ok {
		t.Fatal("delete")
	}
	if got, _ := s.ViewedAt([]string{"abc"}); len(got) != 0 {
		t.Errorf("the mark goes with the chat: %v", got)
	}
}
