package store

import (
	"strings"
	"time"
)

// MarkViewed records that the owner looked at these chats (each by its first turn) now.
// Ids that are not a turn are ignored.
func (s *Store) MarkViewed(rootIDs ...string) error {
	now := s.now().Unix()
	for _, id := range rootIDs {
		_, err := s.db.Exec(`INSERT INTO chat_views (root_id, viewed_at)
			SELECT id, ? FROM sessions WHERE id = ?
			ON CONFLICT (root_id) DO UPDATE SET viewed_at = MAX(viewed_at, excluded.viewed_at)`, now, id)
		if err != nil {
			return err
		}
	}
	return nil
}

// ViewedAt returns when the owner last looked at each of these chats. Chats never
// looked at are left out of the map.
func (s *Store) ViewedAt(rootIDs []string) (map[string]time.Time, error) {
	out := map[string]time.Time{}
	const chunk = 400 // well under SQLite's bound-parameter limit
	for len(rootIDs) > 0 {
		n := min(chunk, len(rootIDs))
		batch := rootIDs[:n]
		rootIDs = rootIDs[n:]
		placeholders := make([]string, len(batch))
		args := make([]any, len(batch))
		for i, id := range batch {
			placeholders[i], args[i] = "?", id
		}
		if err := func() error {
			rows, err := s.db.Query(`SELECT root_id, viewed_at FROM chat_views WHERE root_id IN (`+strings.Join(placeholders, ",")+`)`, args...)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var id string
				var ts int64
				if err := rows.Scan(&id, &ts); err != nil {
					return err
				}
				out[id] = time.Unix(ts, 0)
			}
			return rows.Err()
		}(); err != nil {
			return nil, err
		}
	}
	return out, nil
}
