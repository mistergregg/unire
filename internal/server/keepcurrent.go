package server

import (
	"context"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/mistergregg/unire/internal/pulls"
	"github.com/mistergregg/unire/internal/safe"
	"github.com/mistergregg/unire/internal/store"
)

// An open pull request whose branch has fallen behind the branch it goes into (main
// moved on after another pull request was merged) is brought up to date by itself, the
// way the Update branch button does it, so the owner never has to press it. When the
// two conflict, the agent is asked to merge and resolve them in a turn of its own, a
// couple of times at most. It follows the same switch as fixing failing checks.

const maxKeepTries = 2

type keepResult int

const (
	keepNothing keepResult = iota // current, or nothing could be done
	keepUpdated                   // the server updated the branch
	keepStarted                   // a turn to resolve conflicts was started
)

// keepTries counts, per pull request, the turns started to resolve conflicts with the
// base, and remembers the last problem it logged so a persistent one is logged once.
type keepTries struct {
	mu      sync.Mutex
	tries   map[string]int
	lastErr map[string]string
	pending map[string]bool
	convMu  map[string]*sync.Mutex
}

func (k *keepTries) get(key string) int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.tries[key]
}

func (k *keepTries) bump(key string) int {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.tries == nil {
		k.tries = map[string]int{}
	}
	k.tries[key]++
	return k.tries[key]
}

// ok is called when the pull request is current: the count and the logged problem start over.
func (k *keepTries) ok(key string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	delete(k.tries, key)
	delete(k.lastErr, key)
}

// problem reports whether msg is new for this pull request (so worth logging).
func (k *keepTries) problem(key, msg string) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.lastErr == nil {
		k.lastErr = map[string]string{}
	}
	if k.lastErr[key] == msg {
		return false
	}
	k.lastErr[key] = msg
	return true
}

func (k *keepTries) markPending(rootID string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.pending == nil {
		k.pending = map[string]bool{}
	}
	k.pending[rootID] = true
}

func (k *keepTries) takePending(rootID string) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	if !k.pending[rootID] {
		return false
	}
	delete(k.pending, rootID)
	return true
}

// lockConv serializes pull-request auto-update and auto-fix work for one conversation
// so openPull, afterFinish, runAutoFix, and retryAutoFix cannot race on it.
func (k *keepTries) lockConv(rootID string) func() {
	k.mu.Lock()
	if k.convMu == nil {
		k.convMu = map[string]*sync.Mutex{}
	}
	m := k.convMu[rootID]
	if m == nil {
		m = &sync.Mutex{}
		k.convMu[rootID] = m
	}
	k.mu.Unlock()
	m.Lock()
	return m.Unlock
}

// keepClean updates an open pull request's branch from its base on the git server
// when possible, without starting an agent turn on conflict.
func (s *Server) keepClean(ctx context.Context, v pulls.View) pulls.Freshness {
	key := fmt.Sprintf("%s/%s#%d", v.ServerID, v.Repo, v.Number)
	fr, err := s.pulls.KeepCurrent(ctx, v)
	if err != nil {
		if s.keep.problem(key, err.Error()) {
			log.Printf("keeping %s#%d up to date: %v", v.Repo, v.Number, err)
		}
		return pulls.Current
	}
	switch fr {
	case pulls.Updated:
		log.Printf("%s#%d was behind %s: updated its branch", v.Repo, v.Number, v.Base)
		s.keep.ok(key)
	case pulls.Current:
		s.keep.ok(key)
	}
	return fr
}

// refreshPullView re-reads one pull request after its branch was updated.
func (s *Server) refreshPullView(ctx context.Context, rootID string, v pulls.View) (pulls.View, bool) {
	list, err := s.pulls.List(ctx, rootID)
	if err != nil {
		return v, false
	}
	for _, item := range list {
		if item.ServerID == v.ServerID && item.Repo == v.Repo && item.Number == v.Number {
			return item, true
		}
	}
	return v, false
}

// afterFinish runs once a turn has been marked finished; when auto-open hit a
// conflicting base right before the turn ended, it starts the conflict-resolution
// turn now that the conversation is idle.
func (s *Server) afterFinish(sessionID string) {
	thread, err := s.threadOf(sessionID)
	if err != nil || len(thread) == 0 {
		return
	}
	rootID := thread[0].ID
	if !s.keep.takePending(rootID) {
		return
	}
	s.bgWG.Add(1)
	safe.Go("keep pull request current", func() {
		defer s.bgWG.Done()
		ctx, cancel := context.WithTimeout(s.bgCtx, time.Minute)
		defer cancel()
		s.autoFixConversation(ctx, rootID)
	})
}

// keepPullCurrent brings one open pull request up to date, or starts the turn that
// resolves its conflicts with the base. last is the conversation's newest turn, which
// must be idle.
func (s *Server) keepPullCurrent(ctx context.Context, last store.Session, v pulls.View) keepResult {
	switch s.keepClean(ctx, v) {
	case pulls.Updated:
		return keepUpdated
	case pulls.Conflicting:
		key := fmt.Sprintf("%s/%s#%d", v.ServerID, v.Repo, v.Number)
		if s.keep.get(key) >= maxKeepTries {
			return keepNothing // the owner sees it on the pull request
		}
		try := s.keep.bump(key)
		prompt := fmt.Sprintf("Unire is starting this turn by itself because pull request #%d (%s into %s) has fallen behind %s and cannot be updated automatically: they conflict (try %d of %d).\n\n"+
			"Run `git fetch origin` and `git merge origin/%s` on this branch, resolve every conflict so that both sides' intent is kept and nothing that works breaks (read both versions, do not just pick one side), run the tests if there are any, commit the merge and push so the pull request is up to date. "+
			"If the conflict is not something you can resolve safely, say so plainly instead of guessing.",
			v.Number, v.Branch, v.Base, v.Base, try, maxKeepTries, v.Base)
		if _, err := s.startReply(ctx, last, prompt, "", nil, nil); err != nil {
			log.Printf("resolving the conflicts of %s#%d could not start: %v", v.Repo, v.Number, err)
			return keepNothing
		}
		return keepStarted
	}
	return keepNothing
}
