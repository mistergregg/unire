package store

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"time"
)

// Task is a piece of work. It starts with a conversation, can be carried on in
// later ones, and a conversation can hold several. Each turn (session) and each
// pull request belongs to one task.
type Task struct {
	ID        string
	Title     string
	Label     string // the kind of work (empty: not set)
	Outcome   string // worked or rework, as the owner marked it (empty: not marked)
	CreatedAt time.Time
	ClosedAt  time.Time // zero while open
}

// AutoTaskID is the id of the task a conversation starts with, made from its
// first session's id. Existing conversations got theirs the same way.
func AutoTaskID(rootID string) string { return "t-" + rootID }

// ErrNoTask is returned when a session names a task that does not exist.
var ErrNoTask = errors.New("no such task")

// ErrBadTaskChange is returned for a label or outcome that is not one of the known ones.
var ErrBadTaskChange = errors.New("not a valid change")

// assignTask fills in x.TaskID before x is saved: the task given (which must
// exist), else the task of the turn before, else a new task for a new
// conversation. The conversation is recorded as one the task appears in.
func assignTask(tx *sql.Tx, x *Session, now int64) error {
	if x.TaskID == "" && x.ParentID != "" {
		err := tx.QueryRow(`SELECT task_id FROM sessions WHERE id = ?`, x.ParentID).Scan(&x.TaskID)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		if x.TaskID != "" {
			return nil // same task, same conversation: already linked
		}
	}
	root, err := rootIn(tx, x)
	if err != nil {
		return err
	}
	if x.TaskID == "" {
		x.TaskID = AutoTaskID(root)
		// A private chat's task is not named after what was asked. The title
		// would outlive the chat on the tasks page, and the chat is not kept.
		title := x.Task
		if x.Private {
			title = "Private"
		}
		if _, err := tx.Exec(`INSERT INTO tasks (id, title, created_at) VALUES (?, ?, ?) ON CONFLICT(id) DO NOTHING`, x.TaskID, title, now); err != nil {
			return err
		}
	} else {
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM tasks WHERE id = ?`, x.TaskID).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return fmt.Errorf("%w: %s", ErrNoTask, x.TaskID)
		}
	}
	_, err = tx.Exec(`INSERT INTO task_chats (task_id, root_id, added_at) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`, x.TaskID, root, now)
	return err
}

// rootIn is the first session of the conversation x is joining (x itself when it
// starts one), the same way Thread finds it: earlier turns that were deleted are
// skipped.
func rootIn(tx *sql.Tx, x *Session) (string, error) {
	root, parent := x.ID, x.ParentID
	for i := 0; i < maxThread && parent != ""; i++ {
		var next string
		err := tx.QueryRow(`SELECT parent_id FROM sessions WHERE id = ?`, parent).Scan(&next)
		if err == sql.ErrNoRows {
			break
		}
		if err != nil {
			return "", err
		}
		root, parent = parent, next
	}
	return root, nil
}

const taskCols = `id, title, label, outcome, created_at, closed_at`

func scanTask(sc interface{ Scan(...any) error }) (Task, error) {
	var t Task
	var created, closed int64
	if err := sc.Scan(&t.ID, &t.Title, &t.Label, &t.Outcome, &created, &closed); err != nil {
		return t, err
	}
	t.CreatedAt = time.Unix(created, 0)
	if closed > 0 {
		t.ClosedAt = time.Unix(closed, 0)
	}
	return t, nil
}

// Task returns one task.
func (s *Store) Task(id string) (Task, bool, error) {
	t, err := scanTask(s.db.QueryRow(`SELECT `+taskCols+` FROM tasks WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return Task{}, false, nil
	}
	return t, err == nil, err
}

// Tasks lists the tasks that still have a turn, most recently worked on first.
func (s *Store) Tasks(limit int) ([]Task, error) {
	rows, err := s.db.Query(`SELECT t.id, t.title, t.label, t.outcome, t.created_at, t.closed_at FROM tasks t
		JOIN (SELECT task_id, MAX(created_at) AS last FROM sessions WHERE task_id != '' GROUP BY task_id) w ON w.task_id = t.id
		ORDER BY w.last DESC, t.id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// TaskSessions lists the turns that worked on a task, oldest first.
func (s *Store) TaskSessions(taskID string) ([]Session, error) {
	rows, err := s.db.Query(`SELECT `+sessionCols+` FROM sessions WHERE task_id = ? ORDER BY created_at, id`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Session
	for rows.Next() {
		x, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// TaskChats lists the conversations (their first sessions' ids) a task appears
// in, in the order it was added to them.
func (s *Store) TaskChats(taskID string) ([]string, error) {
	return s.strings(`SELECT root_id FROM task_chats WHERE task_id = ? ORDER BY added_at, rowid`, taskID)
}

// ChatTasks lists the tasks a conversation holds, in the order they were added.
func (s *Store) ChatTasks(rootID string) ([]Task, error) {
	rows, err := s.db.Query(`SELECT t.id, t.title, t.label, t.outcome, t.created_at, t.closed_at FROM tasks t
		JOIN task_chats c ON c.task_id = t.id WHERE c.root_id = ? ORDER BY c.added_at, c.rowid`, rootID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) strings(q string, args ...any) ([]string, error) {
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// Labels are the kinds of work a task can be marked as. A fixed list, so tasks
// can be compared across agents and models.
var TaskLabels = []string{"small-fix", "feature", "ui", "deps", "refactor", "docs", "question", "other"}

// Outcomes are how the owner marked a task: it worked, or it needed another go.
const (
	OutcomeWorked = "worked"
	OutcomeRework = "rework"
)

// ValidLabel reports whether l is empty (not set) or one of TaskLabels.
func ValidLabel(l string) bool {
	if l == "" {
		return true
	}
	for _, x := range TaskLabels {
		if x == l {
			return true
		}
	}
	return false
}

// NewTask creates a task, shown in the conversation rootID (when not empty)
// before any turn works on it.
func (s *Store) NewTask(title, rootID string) (Task, error) {
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		return Task{}, err
	}
	t := Task{ID: "t-n" + hex.EncodeToString(b), Title: title, CreatedAt: time.Unix(s.now().Unix(), 0)}
	tx, err := s.db.Begin()
	if err != nil {
		return Task{}, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO tasks (id, title, created_at) VALUES (?, ?, ?)`, t.ID, t.Title, t.CreatedAt.Unix()); err != nil {
		return Task{}, err
	}
	if rootID != "" {
		if _, err := tx.Exec(`INSERT INTO task_chats (task_id, root_id, added_at) VALUES (?, ?, ?)`, t.ID, rootID, t.CreatedAt.Unix()); err != nil {
			return Task{}, err
		}
	}
	return t, tx.Commit()
}

// TaskChange is what the owner changed on a task; nil fields stay as they are.
type TaskChange struct {
	Title   *string
	Label   *string
	Outcome *string
	Closed  *bool
}

// UpdateTask applies a change and notes the label, mark and closing in the task's
// events. It reports false when there is no such task.
func (s *Store) UpdateTask(id string, c TaskChange) (bool, error) {
	t, ok, err := s.Task(id)
	if err != nil || !ok {
		return false, err
	}
	if c.Label != nil && !ValidLabel(*c.Label) {
		return true, fmt.Errorf("%w: unknown label %q", ErrBadTaskChange, *c.Label)
	}
	if c.Outcome != nil && *c.Outcome != "" && *c.Outcome != OutcomeWorked && *c.Outcome != OutcomeRework {
		return true, fmt.Errorf("%w: unknown outcome %q (worked, rework, or empty)", ErrBadTaskChange, *c.Outcome)
	}
	now := s.now().Unix()
	tx, err := s.db.Begin()
	if err != nil {
		return true, err
	}
	defer tx.Rollback()
	note := func(kind, detail string) error {
		_, err := tx.Exec(`INSERT INTO task_events (task_id, at, kind, detail) VALUES (?, ?, ?, ?)`, id, now, kind, detail)
		return err
	}
	if c.Title != nil && *c.Title != t.Title {
		if _, err := tx.Exec(`UPDATE tasks SET title = ? WHERE id = ?`, *c.Title, id); err != nil {
			return true, err
		}
	}
	if c.Label != nil && *c.Label != t.Label {
		if _, err := tx.Exec(`UPDATE tasks SET label = ? WHERE id = ?`, *c.Label, id); err != nil {
			return true, err
		}
		if err := note("labeled", *c.Label); err != nil {
			return true, err
		}
	}
	if c.Outcome != nil && *c.Outcome != t.Outcome {
		if _, err := tx.Exec(`UPDATE tasks SET outcome = ? WHERE id = ?`, *c.Outcome, id); err != nil {
			return true, err
		}
		if err := note("marked", *c.Outcome); err != nil {
			return true, err
		}
	}
	if c.Closed != nil && *c.Closed != !t.ClosedAt.IsZero() {
		at, kind := int64(0), "reopened"
		if *c.Closed {
			at, kind = now, "closed"
		}
		if _, err := tx.Exec(`UPDATE tasks SET closed_at = ? WHERE id = ?`, at, id); err != nil {
			return true, err
		}
		if err := note(kind, ""); err != nil {
			return true, err
		}
	}
	return true, tx.Commit()
}

// TaskEvent is one thing that happened to a task.
type TaskEvent struct {
	ID        int64
	SessionID string // the turn it is about, if any
	At        time.Time
	Kind      string // pr_opened, pr_merged, pr_closed, checks_passed, checks_failed, auto_fix, automation_run, labeled, marked, closed, reopened
	Detail    string
}

// AddTaskEvent notes something that happened to a task. A task id that is empty
// (a pull request from before tasks whose conversation is gone) notes nothing.
func (s *Store) AddTaskEvent(taskID, sessionID, kind, detail string) error {
	if taskID == "" {
		return nil
	}
	_, err := s.db.Exec(`INSERT INTO task_events (task_id, session_id, at, kind, detail) VALUES (?, ?, ?, ?, ?)`, taskID, sessionID, s.now().Unix(), kind, detail)
	return err
}

// TaskEvents lists what happened to a task, oldest first.
func (s *Store) TaskEvents(taskID string) ([]TaskEvent, error) {
	rows, err := s.db.Query(`SELECT id, session_id, at, kind, detail FROM task_events WHERE task_id = ? ORDER BY id`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TaskEvent
	for rows.Next() {
		var e TaskEvent
		var at int64
		if err := rows.Scan(&e.ID, &e.SessionID, &at, &e.Kind, &e.Detail); err != nil {
			return nil, err
		}
		e.At = time.Unix(at, 0)
		out = append(out, e)
	}
	return out, rows.Err()
}

// SetRunModel records the model a turn's agent said it ran.
func (s *Store) SetRunModel(id, model string) error {
	_, err := s.db.Exec(`UPDATE sessions SET run_model = ? WHERE id = ? AND run_model != ?`, model, id, model)
	return err
}

// AgentWrote reports whether the agent wrote anything in a turn. A turn that
// failed before its agent said a word (a bad model name, the sandbox would not
// start) says nothing about how well the agent works.
func (s *Store) AgentWrote(sessionID string) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM session_events WHERE session_id = ? AND kind = 'out')`, sessionID).Scan(&n)
	return n == 1, err
}
