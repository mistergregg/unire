package server

import (
	"net/http"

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
	Outcome   string   `json:"outcome"`
	Status    string   `json:"status"` // closed, merged, review (a pull request is open), running, open
	Chats     []string `json:"chats"`  // the conversations it appears in (their first sessions' ids)
	Agents    []string `json:"agents"` // agent/model pairs that worked on it, in the order they first did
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
	Model      string `json:"model"`
	Status     string `json:"status"`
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

type chatRef struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

func (s *Server) listTasks(w http.ResponseWriter, _ *http.Request) {
	tasks, err := s.store.Tasks(maxTasks)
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
	writeJSON(w, http.StatusOK, map[string]any{"tasks": out})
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
	writeJSON(w, http.StatusOK, map[string]any{"task": v, "chats": chats, "turns": turns, "pulls": pulls})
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
	turns := make([]taskTurn, 0, len(sessions))
	seen := map[string]bool{}
	running := false
	for _, x := range sessions {
		turn := taskTurn{ID: x.ID, Chat: s.chatOf(x, chats), Agent: x.Agent, Model: x.Model, Status: x.Status, CreatedAt: x.CreatedAt.Unix()}
		if !x.StartedAt.IsZero() {
			turn.StartedAt = x.StartedAt.Unix()
		}
		if !x.FinishedAt.IsZero() {
			turn.FinishedAt = x.FinishedAt.Unix()
		}
		turns = append(turns, turn)
		who := x.Agent
		if x.Model != "" {
			who += "/" + x.Model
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
