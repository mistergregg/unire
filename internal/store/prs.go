package store

import (
	"database/sql"
	"fmt"
	"time"
)

// PullRequest is a pull request a conversation opened, found again by the
// server it is on, its repo and its number.
type PullRequest struct {
	RootID      string // the first session of the conversation
	ServerID    string
	Repo        string // full name on that server
	Number      int
	Branch      string
	Base        string // the branch it was asked to go into; empty means the repo's default
	Title       string
	URL         string
	State       string // "open", "merged", "closed" (empty means open)
	CreatedAt   time.Time
	FixAttempts int       // times a fix was started by itself for failing checks
	FixSHA      string    // the commit that was last tried (a new commit may be tried again)
	MergedAt    time.Time // when it was first seen merged (zero if unknown, such as for older records)
	DescribedAt time.Time // when its title and description were last set (the time it was opened, until updated)
	TaskID      string    // the task it was opened for; AddPullRequest takes the conversation's when empty
}

const prCols = `root_id, server_id, repo, number, branch, base, title, url, created_at, state, fix_attempts, fix_sha, described_at, merged_at, task_id`

// AddPullRequest records a pull request a conversation opened.
func (s *Store) AddPullRequest(p PullRequest) error {
	state := p.State
	if state == "" {
		state = "open"
	}
	_, err := s.db.Exec(`INSERT OR REPLACE INTO pull_requests (root_id, server_id, repo, number, branch, base, title, url, created_at, state, task_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, COALESCE(NULLIF(?, ''), (SELECT task_id FROM sessions WHERE id = ?), ''))`,
		p.RootID, p.ServerID, p.Repo, p.Number, p.Branch, p.Base, p.Title, p.URL, s.now().Unix(), state, p.TaskID, p.RootID)
	if err != nil {
		return err
	}
	return s.AddTaskEvent(s.pullTask(p.ServerID, p.Repo, p.Number), "", "pr_opened", prName(p.Repo, p.Number))
}

// PullRequests lists a conversation's pull requests, oldest first.
func (s *Store) PullRequests(rootID string) ([]PullRequest, error) {
	return s.queryPullRequests(`SELECT `+prCols+` FROM pull_requests WHERE root_id = ? ORDER BY created_at, number`, rootID)
}

// AllPullRequests lists all pull requests across all conversations, oldest first.
func (s *Store) AllPullRequests() ([]PullRequest, error) {
	return s.queryPullRequests(`SELECT ` + prCols + ` FROM pull_requests ORDER BY created_at, number`)
}

// TaskPullRequests lists the pull requests opened for a task, oldest first.
func (s *Store) TaskPullRequests(taskID string) ([]PullRequest, error) {
	return s.queryPullRequests(`SELECT `+prCols+` FROM pull_requests WHERE task_id = ? ORDER BY created_at, number`, taskID)
}

func (s *Store) queryPullRequests(q string, args ...any) ([]PullRequest, error) {
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PullRequest
	for rows.Next() {
		var p PullRequest
		var at, described, merged int64
		if err := rows.Scan(&p.RootID, &p.ServerID, &p.Repo, &p.Number, &p.Branch, &p.Base, &p.Title, &p.URL, &at, &p.State, &p.FixAttempts, &p.FixSHA, &described, &merged, &p.TaskID); err != nil {
			return nil, err
		}
		if p.State == "" {
			p.State = "open"
		}
		p.CreatedAt = time.Unix(at, 0)
		if merged > 0 {
			p.MergedAt = time.Unix(merged, 0)
		}
		p.DescribedAt = p.CreatedAt
		if described > 0 {
			p.DescribedAt = time.Unix(described, 0)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// SetPullRequestState remembers the last state seen of a pull request (open,
// merged or closed), so how conversations turned out can be counted without asking
// the git servers.
// A change of state is noted in the pull request's task.
func (s *Store) SetPullRequestState(serverID, repo string, number int, state string) error {
	var was, task string
	err := s.db.QueryRow(`SELECT state, task_id FROM pull_requests WHERE server_id = ? AND repo = ? AND number = ?`, serverID, repo, number).Scan(&was, &task)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	if was == "" {
		was = "open"
	}
	_, err = s.db.Exec(`UPDATE pull_requests SET state = ? WHERE server_id = ? AND repo = ? AND number = ?`, state, serverID, repo, number)
	if err == nil && state == "merged" {
		_, err = s.db.Exec(`UPDATE pull_requests SET merged_at = ? WHERE server_id = ? AND repo = ? AND number = ? AND merged_at = 0`, s.now().Unix(), serverID, repo, number)
	}
	if err != nil || state == was {
		return err
	}
	kind := map[string]string{"merged": "pr_merged", "closed": "pr_closed", "open": "pr_reopened"}[state]
	if kind == "" {
		return nil
	}
	return s.AddTaskEvent(task, "", kind, prName(repo, number))
}

// NoteChecks notes in a pull request's task that its checks finished on a commit,
// passed or failed, once per commit and result.
func (s *Store) NoteChecks(serverID, repo string, number int, sha string, passed bool) error {
	task := s.pullTask(serverID, repo, number)
	if task == "" || sha == "" {
		return nil
	}
	kind := "checks_failed"
	if passed {
		kind = "checks_passed"
	}
	detail := prName(repo, number) + " " + sha
	_, err := s.db.Exec(`INSERT INTO task_events (task_id, at, kind, detail) SELECT ?, ?, ?, ?
		WHERE NOT EXISTS (SELECT 1 FROM task_events WHERE task_id = ? AND kind = ? AND detail = ?)`,
		task, s.now().Unix(), kind, detail, task, kind, detail)
	return err
}

// pullTask is the task a pull request belongs to ("" when unknown).
func (s *Store) pullTask(serverID, repo string, number int) string {
	var task string
	_ = s.db.QueryRow(`SELECT task_id FROM pull_requests WHERE server_id = ? AND repo = ? AND number = ?`, serverID, repo, number).Scan(&task)
	return task
}

func prName(repo string, number int) string { return fmt.Sprintf("%s#%d", repo, number) }

// RecordFixAttempt notes that a fix was started by itself for a pull request's commit.
func (s *Store) RecordFixAttempt(serverID, repo string, number int, sha string) error {
	_, err := s.db.Exec(`UPDATE pull_requests SET fix_attempts = fix_attempts + 1, fix_sha = ? WHERE server_id = ? AND repo = ? AND number = ?`, sha, serverID, repo, number)
	return err
}

// ResetFixAttempts gives every pull request of a conversation its automatic fix tries
// back, for when the owner takes the work on again themselves. The last commit tried is
// kept, so that same commit is still not tried twice.
func (s *Store) ResetFixAttempts(rootID string) error {
	_, err := s.db.Exec(`UPDATE pull_requests SET fix_attempts = 0 WHERE root_id = ?`, rootID)
	return err
}

// RetryFixes gives every pull request of a conversation its automatic fix tries back
// and forgets the commit last tried, so the current commit may be tried again: the
// owner asked for it with the "reset and try again" button.
func (s *Store) RetryFixes(rootID string) error {
	_, err := s.db.Exec(`UPDATE pull_requests SET fix_attempts = 0, fix_sha = '' WHERE root_id = ?`, rootID)
	return err
}

// ConversationsWithOpenPullRequests lists the first sessions of conversations that have a
// pull request not known to be merged or closed.
func (s *Store) ConversationsWithOpenPullRequests() ([]string, error) {
	rows, err := s.db.Query(`SELECT DISTINCT root_id FROM pull_requests WHERE state IN ('', 'open')`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// SetPullRequestDescribed records a new title for a pull request and that its description was just set.
func (s *Store) SetPullRequestDescribed(serverID, repo string, number int, title string) error {
	_, err := s.db.Exec(`UPDATE pull_requests SET title = ?, described_at = ? WHERE server_id = ? AND repo = ? AND number = ?`, title, s.now().Unix(), serverID, repo, number)
	return err
}

// DismissedProposal is a pushed branch the owner chose not to open a pull request for.
type DismissedProposal struct {
	RootID      string
	ServerID    string
	Repo        string
	Branch      string
	Base        string
	TurnID      string
	DismissedAt time.Time
}

// DismissProposal records that the owner dismissed a pull request proposal at turnID.
func (s *Store) DismissProposal(d DismissedProposal) error {
	_, err := s.db.Exec(
		`INSERT OR REPLACE INTO dismissed_proposals (root_id, server_id, repo, branch, base, turn_id, dismissed_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		d.RootID, d.ServerID, d.Repo, d.Branch, d.Base, d.TurnID, s.now().Unix(),
	)
	return err
}

// DismissedProposals lists a conversation's dismissed pull request proposals.
func (s *Store) DismissedProposals(rootID string) ([]DismissedProposal, error) {
	rows, err := s.db.Query(
		`SELECT root_id, server_id, repo, branch, base, turn_id, dismissed_at FROM dismissed_proposals WHERE root_id = ?`,
		rootID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DismissedProposal
	for rows.Next() {
		var d DismissedProposal
		var at int64
		if err := rows.Scan(&d.RootID, &d.ServerID, &d.Repo, &d.Branch, &d.Base, &d.TurnID, &at); err != nil {
			return nil, err
		}
		d.DismissedAt = time.Unix(at, 0)
		out = append(out, d)
	}
	return out, rows.Err()
}
