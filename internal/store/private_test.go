package store

import "testing"

func TestPrivateChatRoundTripAndDiscard(t *testing.T) {
	s, _ := open(t)
	if err := s.CreateSession(Session{ID: "p1", Task: "secret plan", Agent: "claude", Mode: "hands-off", Prompt: "do the secret thing", Memory: true, Private: true}); err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.Session("p1")
	if err != nil || !ok || !got.Private || !got.Memory || got.Task != "secret plan" {
		t.Fatalf("session = %+v ok=%v err=%v", got, ok, err)
	}
	task, ok, err := s.Task(got.TaskID)
	if err != nil || !ok || task.Title != "Private" || task.ID != AutoTaskID("p1") {
		t.Fatalf("task = %+v ok=%v err=%v", task, ok, err)
	}
	if err := s.SetTask("p1", "renamed secret"); err != nil {
		t.Fatal(err)
	}
	got, _, _ = s.Session("p1")
	task, _, _ = s.Task(got.TaskID)
	if got.Task != "renamed secret" || task.Title != "Private" {
		t.Fatalf("rename leaked onto the task: session %q task %q", got.Task, task.Title)
	}
	if err := s.AddEvent("p1", "out", "the secret answer"); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveSummary(Summary{SessionID: "p1", Task: "renamed secret", Agent: "claude", Branch: "b", Status: "done", Summary: "must not be kept", Source: "agent", Repos: []string{"g/me/api"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.DismissProposal(DismissedProposal{RootID: "p1", ServerID: "g", Repo: "me/api", Branch: "b", TurnID: "p1"}); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateSession(Session{ID: "p2", ParentID: "p1", Task: "renamed secret", Agent: "claude", Mode: "hands-off", Prompt: "and more", Private: true}); err != nil {
		t.Fatal(err)
	}
	if err := s.AddEvent("p2", "out", "more secret"); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateSession(Session{ID: "n1", Task: "ordinary", Agent: "claude", Mode: "hands-off", Prompt: "keep me", UpstreamID: "p1"}); err != nil {
		t.Fatal(err)
	}

	ids, discarded, err := s.DiscardConversation("p2")
	if err != nil || !discarded || len(ids) != 2 || ids[0] != "p1" || ids[1] != "p2" {
		t.Fatalf("discard = %v %v %v", ids, discarded, err)
	}
	for _, id := range []string{"p1", "p2"} {
		if _, ok, _ := s.Session(id); ok {
			t.Errorf("session %s still stored", id)
		}
		if ev, _ := s.Events(id, 0, 10); len(ev) != 0 {
			t.Errorf("log of %s still stored: %+v", id, ev)
		}
	}
	if _, ok, _ := s.Summary("p1"); ok {
		t.Error("the summary was kept")
	}
	if d, _ := s.DismissedProposals("p1"); len(d) != 0 {
		t.Errorf("dismissed proposal kept: %+v", d)
	}
	if _, ok, _ := s.Task(AutoTaskID("p1")); ok {
		t.Error("the task should go when nothing else uses it and it has no pull request")
	}
	kept, ok, _ := s.Session("n1")
	if !ok || kept.UpstreamID != "" || kept.Private {
		t.Fatalf("follower = %+v ok=%v", kept, ok)
	}
	if _, discarded, err := s.DiscardConversation("n1"); err != nil || discarded {
		t.Fatalf("discarding an ordinary chat = %v %v", discarded, err)
	}
	if _, ok, _ := s.Session("n1"); !ok {
		t.Error("the ordinary chat was removed")
	}

	if err := s.CreateSession(Session{ID: "p3", Task: "another secret", Agent: "claude", Mode: "hands-off", Prompt: "also private", Private: true}); err != nil {
		t.Fatal(err)
	}
	if err := s.DiscardAllPrivate(); err != nil {
		t.Fatal(err)
	}
	if roots, _ := s.PrivateRoots(); len(roots) != 0 {
		t.Errorf("private roots left: %v", roots)
	}
	if _, ok, _ := s.Session("p3"); ok {
		t.Error("DiscardAllPrivate left a private chat")
	}
	if _, ok, _ := s.Session("n1"); !ok {
		t.Error("DiscardAllPrivate removed an ordinary chat")
	}
}

func TestDiscardPrivateKeepsThePullRequest(t *testing.T) {
	s, _ := open(t)
	if err := s.CreateSession(Session{ID: "p1", Task: "secret plan", Agent: "claude", Mode: "hands-off", Prompt: "open a pull request", Private: true}); err != nil {
		t.Fatal(err)
	}
	if err := s.AddPullRequest(PullRequest{RootID: "p1", ServerID: "g", Repo: "me/api", Number: 4, Branch: "feat/secret", Title: "The work", URL: "http://g/4"}); err != nil {
		t.Fatal(err)
	}
	ids, discarded, err := s.DiscardConversation("p1")
	if err != nil || !discarded || len(ids) != 1 {
		t.Fatalf("discard = %v %v %v", ids, discarded, err)
	}
	if _, ok, _ := s.Session("p1"); ok {
		t.Error("the chat is still stored")
	}
	task, ok, err := s.Task(AutoTaskID("p1"))
	if err != nil || !ok || task.Title != "Private" {
		t.Fatalf("task = %+v ok=%v err=%v", task, ok, err)
	}
	prs, err := s.PullRequests("p1")
	if err != nil || len(prs) != 1 || prs[0].Title != "The work" || prs[0].Number != 4 {
		t.Fatalf("pull request = %+v %v", prs, err)
	}
}

func TestDiscardPrivateLeavesASharedTask(t *testing.T) {
	s, _ := open(t)
	if err := s.CreateSession(Session{ID: "n1", Task: "shared work", Agent: "claude", Mode: "hands-off", Prompt: "the ordinary chat"}); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateSession(Session{ID: "p1", Task: "secret plan", Agent: "claude", Mode: "hands-off", Prompt: "the private chat", Private: true, TaskID: AutoTaskID("n1")}); err != nil {
		t.Fatal(err)
	}
	if _, discarded, err := s.DiscardConversation("p1"); err != nil || !discarded {
		t.Fatalf("discard = %v %v", discarded, err)
	}
	task, ok, err := s.Task(AutoTaskID("n1"))
	if err != nil || !ok || task.Title != "shared work" {
		t.Fatalf("shared task = %+v ok=%v err=%v", task, ok, err)
	}
	if _, ok, _ := s.Session("n1"); !ok {
		t.Error("the ordinary chat was removed")
	}
	if _, ok, _ := s.Session("p1"); ok {
		t.Error("the private chat is still stored")
	}
}
