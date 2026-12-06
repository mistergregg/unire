package server

import (
	"cmp"
	"errors"
	"net/http"
	"strings"

	"github.com/mistergregg/unire/internal/store"
)

// maxTasks is how many tasks the list returns, most recently worked on first.
const maxTasks = 500

// taskView is a task as the page shows it. Status is worked out from its turns
// and pull requests each time, so it cannot drift from them.
type taskView struct {
	ID        string   `json:"id"`
	Title     string   `json:"title"`
	Label     string   `json:"label"`
	Guess     string   `json:"guess,omitempty"` // a label worked out when none is set: "question" when nothing was pushed
	Outcome   string   `json:"outcome"`
	Status    string   `json:"status"` // closed, merged, review (a pull request is open), running, open
	Chats     []string `json:"chats"`  // the conversations it appears in (their first sessions' ids)
	Agents    []string `json:"agents"` // agent/model pairs that worked on it, in the order they first did (the model the agent reported, else the one asked for)
	Turns     int      `json:"turns"`
	Pulls     int      `json:"pulls"`
	CreatedAt int64    `json:"createdAt"`
	ClosedAt  int64    `json:"closedAt,omitempty"`
	LastAt    int64    `json:"lastAt"` // when its latest turn started
}

type taskTurn struct {
	ID         string `json:"id"`
	Chat       string `json:"chat"` // the conversation the turn is in
	Agent      string `json:"agent"`
	Model      string `json:"model"`    // the model asked for (empty: the agent's default)
	RanModel   string `json:"ranModel"` // the model the agent said it ran (empty: it did not say)
	Status     string `json:"status"`
	AgentRan   bool   `json:"agentRan"`  // the agent wrote something (false: it failed before it started)
	StartedBy  string `json:"startedBy"` // owner, auto-fix or automation
	CreatedAt  int64  `json:"createdAt"`
	StartedAt  int64  `json:"startedAt,omitempty"`
	FinishedAt int64  `json:"finishedAt,omitempty"`
}

type taskPull struct {
	Chat     string `json:"chat"`
	ServerID string `json:"serverId"`
	Repo     string `json:"repo"`
	Number   int    `json:"number"`
	Title    string `json:"title"`
	URL      string `json:"url"`
	State    string `json:"state"`
	MergedAt int64  `json:"mergedAt,omitempty"`
}

type taskEventView struct {
	At      int64  `json:"at"`
	Kind    string `json:"kind"`
	Detail  string `json:"detail"`
	Session string `json:"session,omitempty"`
}

type chatRef struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// listTasks lists tasks, or with ?chat=<session id> the tasks of that conversation.
func (s *Server) listTasks(w http.ResponseWriter, r *http.Request) {
	var tasks []store.Task
	var err error
	if chat := r.URL.Query().Get("chat"); chat != "" {
		thread, terr := s.threadOf(chat)
		if terr != nil || len(thread) == 0 {
			writeErr(w, http.StatusNotFound, "no such conversation")
			return
		}
		tasks, err = s.store.ChatTasks(thread[0].ID)
	} else {
		tasks, err = s.store.Tasks(maxTasks)
	}
	if err != nil {
		serverError(w)
		return
	}
	out := make([]taskView, 0, len(tasks))
	for _, t := range tasks {
		v, _, _, err := s.taskDetail(t)
		if err != nil {
			serverError(w)
			return
		}
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, map[string]any{"tasks": out, "labels": store.TaskLabels})
}

func (s *Server) getTask(w http.ResponseWriter, r *http.Request) {
	t, ok, err := s.store.Task(r.PathValue("id"))
	if err != nil {
		serverError(w)
		return
	}
	if !ok {
		writeErr(w, http.StatusNotFound, "no such task")
		return
	}
	v, turns, pulls, err := s.taskDetail(t)
	if err != nil {
		serverError(w)
		return
	}
	chats := make([]chatRef, 0, len(v.Chats))
	for _, id := range v.Chats {
		c := chatRef{ID: id}
		if x, ok, _ := s.store.Session(id); ok {
			c.Title = x.Task
		}
		chats = append(chats, c)
	}
	evs, err := s.store.TaskEvents(t.ID)
	if err != nil {
		serverError(w)
		return
	}
	events := make([]taskEventView, 0, len(evs))
	for _, e := range evs {
		events = append(events, taskEventView{At: e.At.Unix(), Kind: e.Kind, Detail: e.Detail, Session: e.SessionID})
	}
	writeJSON(w, http.StatusOK, map[string]any{"task": v, "chats": chats, "turns": turns, "pulls": pulls, "events": events, "labels": store.TaskLabels})
}

// createTask starts a new task, "new task from here" in a conversation: the
// owner's next message there (sent with its taskId) works on it.
func (s *Server) createTask(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Title string `json:"title"`
		Chat  string `json:"chat"` // a session of the conversation to show it in
		Label string `json:"label"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	req.Title = strings.TrimSpace(req.Title)
	if req.Title == "" || len(req.Title) > 200 {
		writeErr(w, http.StatusBadRequest, "give the task a title (200 characters max)")
		return
	}
	if !store.ValidLabel(req.Label) {
		writeErr(w, http.StatusBadRequest, "unknown label")
		return
	}
	root := ""
	if req.Chat != "" {
		thread, err := s.threadOf(req.Chat)
		if err != nil || len(thread) == 0 {
			writeErr(w, http.StatusNotFound, "no such conversation")
			return
		}
		root = thread[0].ID
	}
	t, err := s.store.NewTask(req.Title, root)
	if err != nil {
		serverError(w)
		return
	}
	if req.Label != "" {
		if _, err := s.store.UpdateTask(t.ID, store.TaskChange{Label: &req.Label}); err != nil {
			serverError(w)
			return
		}
		t.Label = req.Label
	}
	v, _, _, err := s.taskDetail(t)
	if err != nil {
		serverError(w)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"task": v})
}

// updateTask renames a task, sets its label, marks how it went (worked, rework,
// or "" to clear) or closes and reopens it.
func (s *Server) updateTask(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Title   *string `json:"title"`
		Label   *string `json:"label"`
		Outcome *string `json:"outcome"`
		Closed  *bool   `json:"closed"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if req.Title != nil {
		t := strings.TrimSpace(*req.Title)
		if t == "" || len(t) > 200 {
			writeErr(w, http.StatusBadRequest, "give the task a title (200 characters max)")
			return
		}
		req.Title = &t
	}
	id := r.PathValue("id")
	ok, err := s.store.UpdateTask(id, store.TaskChange{Title: req.Title, Label: req.Label, Outcome: req.Outcome, Closed: req.Closed})
	switch {
	case !ok && err == nil:
		writeErr(w, http.StatusNotFound, "no such task")
		return
	case errors.Is(err, store.ErrBadTaskChange):
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	case err != nil:
		serverError(w)
		return
	}
	s.getTask(w, r)
}

// taskDetail gathers a task's turns and pull requests and sums them up.
func (s *Server) taskDetail(t store.Task) (taskView, []taskTurn, []taskPull, error) {
	v := taskView{ID: t.ID, Title: t.Title, Label: t.Label, Outcome: t.Outcome, CreatedAt: t.CreatedAt.Unix(), Chats: []string{}, Agents: []string{}}
	if !t.ClosedAt.IsZero() {
		v.ClosedAt = t.ClosedAt.Unix()
	}
	chats, err := s.store.TaskChats(t.ID)
	if err != nil {
		return v, nil, nil, err
	}
	if chats != nil {
		v.Chats = chats
	}
	sessions, err := s.store.TaskSessions(t.ID)
	if err != nil {
		return v, nil, nil, err
	}
	prs, err := s.store.TaskPullRequests(t.ID)
	if err != nil {
		return v, nil, nil, err
	}
	evs, err := s.store.TaskEvents(t.ID)
	if err != nil {
		return v, nil, nil, err
	}
	startedBy := map[string]string{}
	for _, e := range evs {
		switch e.Kind {
		case "auto_fix":
			startedBy[e.SessionID] = "auto-fix"
		case "automation_run":
			startedBy[e.SessionID] = "automation"
		}
	}
	turns := make([]taskTurn, 0, len(sessions))
	seen := map[string]bool{}
	running := false
	for _, x := range sessions {
		turn := taskTurn{ID: x.ID, Chat: s.chatOf(x, chats), Agent: x.Agent, Model: x.Model, RanModel: x.RunModel, Status: x.Status, CreatedAt: x.CreatedAt.Unix(), StartedBy: "owner"}
		if by := startedBy[x.ID]; by != "" {
			turn.StartedBy = by
		}
		turn.AgentRan, err = s.store.AgentWrote(x.ID)
		if err != nil {
			return v, nil, nil, err
		}
		if !x.StartedAt.IsZero() {
			turn.StartedAt = x.StartedAt.Unix()
		}
		if !x.FinishedAt.IsZero() {
			turn.FinishedAt = x.FinishedAt.Unix()
		}
		turns = append(turns, turn)
		who := x.Agent
		if m := cmp.Or(x.RunModel, x.Model); m != "" {
			who += "/" + m
		}
		if !seen[who] {
			seen[who] = true
			v.Agents = append(v.Agents, who)
		}
		running = running || !store.Finished(x.Status)
		v.LastAt = max(v.LastAt, x.CreatedAt.Unix())
	}
	v.Turns = len(turns)
	pulls := make([]taskPull, 0, len(prs))
	merged, open := false, false
	for _, p := range prs {
		pv := taskPull{Chat: p.RootID, ServerID: p.ServerID, Repo: p.Repo, Number: p.Number, Title: p.Title, URL: p.URL, State: p.State}
		if !p.MergedAt.IsZero() {
			pv.MergedAt = p.MergedAt.Unix()
		}
		pulls = append(pulls, pv)
		merged = merged || p.State == "merged"
		open = open || p.State == "open"
	}
	v.Pulls = len(pulls)
	if t.Label == "" && len(sessions) > 0 && len(pulls) == 0 && !running && !s.anyPushed(sessions) {
		v.Guess = "question" // nothing was pushed: a question or a discussion, not a change
	}
	switch {
	case !t.ClosedAt.IsZero():
		v.Status = "closed"
	case running:
		v.Status = "running"
	case open:
		v.Status = "review"
	case merged:
		v.Status = "merged"
	default:
		v.Status = "open"
	}
	return v, turns, pulls, nil
}

// anyPushed reports whether any of the turns pushed a branch.
func (s *Server) anyPushed(turns []store.Session) bool {
	for _, x := range turns {
		if evs, err := s.store.PushEvents(x.ID); err == nil && len(evs) > 0 {
			return true
		}
	}
	return false
}

// chatOf is the conversation a turn is in: its own id when it starts one the task
// is linked to, else the conversation its thread starts with.
func (s *Server) chatOf(x store.Session, chats []string) string {
	for _, c := range chats {
		if c == x.ID {
			return c
		}
	}
	if len(chats) == 1 {
		return chats[0]
	}
	if th, err := s.store.Thread(x.ID); err == nil && len(th) > 0 {
		return th[0].ID
	}
	return ""
}
