package store

import (
	"database/sql"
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
		if _, err := tx.Exec(`INSERT INTO tasks (id, title, created_at) VALUES (?, ?, ?) ON CONFLICT(id) DO NOTHING`, x.TaskID, x.Task, now); err != nil {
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
