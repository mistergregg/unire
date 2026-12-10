package server

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"time"

	"github.com/mistergregg/unire/internal/safe"
	"github.com/mistergregg/unire/internal/sessions"
	"github.com/mistergregg/unire/internal/store"
)

// privateKeepFor is how long a private chat stays after it finishes, or after
// the page that was showing it last asked, so the owner can still read the
// answer. Leaving the page removes it at once. Closing the tab does not, and
// this is the backstop.
const privateKeepFor = 2 * time.Minute

var (
	errNotPrivate   = errors.New("not a private chat")
	errStillRunning = errors.New("private chat is still running")
)

// shouldDiscardPrivate reports whether a finished private chat has been left
// alone long enough to remove. A running chat stays until it ends.
func shouldDiscardPrivate(running bool, finished, seen, now time.Time) bool {
	if running || finished.IsZero() || now.Before(finished) {
		return false
	}
	if !seen.IsZero() && now.Sub(seen) < privateKeepFor {
		return false
	}
	if now.Sub(finished) < privateKeepFor {
		return false
	}
	return true
}

func (s *Server) notePrivateView(id string) {
	s.privMu.Lock()
	defer s.privMu.Unlock()
	if s.privSeen == nil {
		s.privSeen = map[string]time.Time{}
	}
	s.privSeen[id] = time.Now()
}

func (s *Server) discardSession(w http.ResponseWriter, r *http.Request) {
	s.discardPrivateChat(w, r, r.PathValue("id"))
}

// discardPrivateChat removes a private conversation and answers the request.
// A chat that is already gone is a success, so leaving the page twice is fine.
func (s *Server) discardPrivateChat(w http.ResponseWriter, r *http.Request, id string) {
	err := s.discardPrivate(r.Context(), id)
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	case errors.Is(err, errNotPrivate):
		writeErr(w, http.StatusBadRequest, "only a private chat can be discarded")
	case errors.Is(err, errStillRunning):
		writeErr(w, http.StatusConflict, "this chat is still stopping")
	default:
		serverError(w)
	}
}

// discardPrivate removes a private conversation: its turns, log, task title,
// attachments and workspace. Pull requests it opened stay. A chat that is
// still running is asked to stop first.
func (s *Server) discardPrivate(ctx context.Context, id string) error {
	thread, err := s.store.Thread(id)
	if err != nil {
		return err
	}
	if len(thread) == 0 {
		return nil
	}
	if !thread[0].Private {
		return errNotPrivate
	}
	deadline := time.Now().Add(45 * time.Second)
	for {
		thread, err = s.store.Thread(id)
		if err != nil {
			return err
		}
		if len(thread) == 0 {
			return nil
		}
		running := false
		for _, t := range thread {
			if !store.Finished(t.Status) {
				running = true
				s.sessions.Stop(t.ID)
			}
		}
		if !running {
			break
		}
		if time.Now().After(deadline) {
			return errStillRunning
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	root := thread[0].ID
	ids, ok, err := s.store.DiscardConversation(root)
	if err != nil || !ok {
		return err
	}
	for _, sid := range ids {
		sessions.RemoveAttachments(s.attachmentsDir(), sid)
		s.privMu.Lock()
		delete(s.privSeen, sid)
		s.privMu.Unlock()
	}
	s.sessions.ForgetWorkspace(root)
	return nil
}

// privateLeftovers is every private conversation still in the database, and
// the turn ids whose attachments should be removed with them. Called before
// those rows are deleted at start-up.
func privateLeftovers(st *store.Store) (roots, ids []string, err error) {
	roots, err = st.PrivateRoots()
	if err != nil {
		return nil, nil, err
	}
	for _, root := range roots {
		thread, err := st.Thread(root)
		if err != nil {
			return nil, nil, err
		}
		for _, t := range thread {
			ids = append(ids, t.ID)
		}
	}
	return roots, ids, nil
}

// dropPrivateFiles removes attachments and workspaces for conversations whose
// rows were just deleted. roots may be empty.
func (s *Server) dropPrivateFiles(roots, ids []string) {
	dir := filepath.Join(s.dataDir, "attachments")
	for _, id := range ids {
		sessions.RemoveAttachments(dir, id)
	}
	for _, root := range roots {
		root := root
		safe.Go("remove a private workspace", func() { s.sessions.ForgetWorkspace(root) })
	}
}

// runPrivateSweep removes private chats that finished and that nobody is
// looking at. Leaving the page removes one at once; this catches a tab that
// was closed.
func (s *Server) runPrivateSweep(stop <-chan struct{}) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			s.sweepPrivate()
		}
	}
}

func (s *Server) sweepPrivate() {
	defer safe.Recover("private chats", nil)
	roots, err := s.store.PrivateRoots()
	if err != nil {
		return
	}
	now := time.Now()
	for _, root := range roots {
		thread, err := s.store.Thread(root)
		if err != nil || len(thread) == 0 {
			continue
		}
		running := false
		var finished, seen time.Time
		s.privMu.Lock()
		for _, turn := range thread {
			if !store.Finished(turn.Status) {
				running = true
			}
			if turn.FinishedAt.After(finished) {
				finished = turn.FinishedAt
			}
			if at := s.privSeen[turn.ID]; at.After(seen) {
				seen = at
			}
		}
		s.privMu.Unlock()
		if !shouldDiscardPrivate(running, finished, seen, now) {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		_ = s.discardPrivate(ctx, root)
		cancel()
	}
}
