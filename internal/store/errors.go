package store

import (
	"errors"
	"fmt"

	"github.com/mistergregg/unire/internal/errlog"
)

// Error statuses: new until the owner has looked, then seen or fixed. An error marked
// fixed that happens again is new again.
const (
	ErrNew   = "new"
	ErrSeen  = "seen"
	ErrFixed = "fixed"
)

// MaxErrors is how many different errors are kept; the least recently seen go first.
const MaxErrors = 500

// ErrorRow is one kind of error with how often and when it happened.
type ErrorRow struct {
	ID        int64  `json:"id"`
	Source    string `json:"source"`
	Message   string `json:"message"`
	Detail    string `json:"detail"`
	Where     string `json:"where"`
	Count     int    `json:"count"`
	FirstSeen int64  `json:"firstSeen"`
	LastSeen  int64  `json:"lastSeen"`
	Status    string `json:"status"`
	Reopened  int    `json:"reopened"` // how many times it came back after being marked fixed
}

// ErrNoError means there is no error with that id.
var ErrNoError = errors.New("no such error")

// RecordError stores an error, or counts it again when the same one is already there.
func (s *Store) RecordError(e errlog.Entry, fingerprint string) error {
	now := s.now().Unix()
	_, err := s.db.Exec(`
		INSERT INTO app_errors (fingerprint, source, message, detail, place, count, first_seen, last_seen)
		VALUES (?, ?, ?, ?, ?, 1, ?, ?)
		ON CONFLICT(fingerprint) DO UPDATE SET
			count = count + 1,
			last_seen = excluded.last_seen,
			detail = CASE WHEN excluded.detail <> '' THEN excluded.detail ELSE detail END,
			reopened = reopened + (status = 'fixed'),
			status = CASE WHEN status = 'fixed' THEN 'new' ELSE status END`,
		fingerprint, e.Source, e.Message, e.Detail, e.Where, now, now)
	return err
}

// Errors lists errors, most recent first. status "" lists all.
func (s *Store) Errors(status string) ([]ErrorRow, error) {
	q := `SELECT id, source, message, detail, place, count, first_seen, last_seen, status, reopened FROM app_errors`
	var args []any
	if status != "" {
		q += ` WHERE status = ?`
		args = append(args, status)
	}
	q += ` ORDER BY last_seen DESC, id DESC`
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ErrorRow{}
	for rows.Next() {
		var r ErrorRow
		if err := rows.Scan(&r.ID, &r.Source, &r.Message, &r.Detail, &r.Where, &r.Count, &r.FirstSeen, &r.LastSeen, &r.Status, &r.Reopened); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// CountNewErrors is how many errors the owner has not looked at yet.
func (s *Store) CountNewErrors() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM app_errors WHERE status = 'new'`).Scan(&n)
	return n, err
}

// SetErrorStatus marks one error new, seen or fixed.
func (s *Store) SetErrorStatus(id int64, status string) error {
	if status != ErrNew && status != ErrSeen && status != ErrFixed {
		return fmt.Errorf("unknown status %q", status)
	}
	res, err := s.db.Exec(`UPDATE app_errors SET status = ? WHERE id = ?`, status, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNoError
	}
	return nil
}

// DeleteError removes one error from the list.
func (s *Store) DeleteError(id int64) error {
	_, err := s.db.Exec(`DELETE FROM app_errors WHERE id = ?`, id)
	return err
}

// PruneErrors removes errors not seen since before the cutoff (unix seconds), then
// the least recently seen beyond MaxErrors.
func (s *Store) PruneErrors(before int64) error {
	if _, err := s.db.Exec(`DELETE FROM app_errors WHERE last_seen < ?`, before); err != nil {
		return err
	}
	_, err := s.db.Exec(`DELETE FROM app_errors WHERE id NOT IN (SELECT id FROM app_errors ORDER BY last_seen DESC, id DESC LIMIT ?)`, MaxErrors)
	return err
}
