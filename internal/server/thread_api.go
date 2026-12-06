package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/mistergregg/unire/internal/agent"
	"github.com/mistergregg/unire/internal/egress"
	"github.com/mistergregg/unire/internal/repopick"
	"github.com/mistergregg/unire/internal/sessions"
	"github.com/mistergregg/unire/internal/store"
)

// A conversation is a chain of sessions: the first one, then one per reply.
// Each reply is a new run that starts from the branch the one before pushed.

// threadOf returns every session of the conversation that id belongs to, first to last.
func (s *Server) threadOf(id string) ([]store.Session, error) { return s.store.Thread(id) }

// viewWithPushed is toView plus the repos the session pushed a branch to.
func (s *Server) viewWithPushed(x store.Session) sessionView {
	v := toView(x)
	if events, err := s.store.PushEvents(x.ID); err == nil {
		v.Pushed = pushedFrom(events, x.Repos)
	}
	if prs, err := s.store.PullRequests(x.ID); err == nil && len(prs) > 0 {
		for _, pr := range prs {
			state := pr.State
			if state == "" {
				state = "open"
			}
			v.Pulls = append(v.Pulls, SessionPR{
				ServerID: pr.ServerID,
				Repo:     pr.Repo,
				Number:   pr.Number,
				Title:    pr.Title,
				URL:      pr.URL,
				State:    state,
				Branch:   pr.Branch,
				Base:     pr.Base,
			})
		}
	}
	return v
}

func (s *Server) getThread(w http.ResponseWriter, r *http.Request) {
	x, ok := s.lookupSession(w, r)
	if !ok {
		return
	}
	list, err := s.threadOf(x.ID)
	if err != nil {
		serverError(w)
		return
	}
	out := make([]sessionView, 0, len(list))
	for _, t := range list {
		out = append(out, s.viewWithPushed(t))
	}
	writeJSON(w, http.StatusOK, out)
}

// requireSignedIn refuses when an agent whose sign-in check is verified is
// known to be signed out, or when an endpoint-configured agent has no URL yet.
// A guess never blocks anyone.
func (s *Server) requireSignedIn(ctx context.Context, ad agent.Adapter) string {
	info := ad.Info()
	if info.Endpoint {
		if s.agentEndpoint(info.ID).URL == "" {
			return info.Label + " is not configured. Open the Agents page and add its server URL first."
		}
		return ""
	}
	if info.Verified.Status {
		if st := s.agentStatus(ctx, ad); st.known && !st.loggedIn {
			return info.Label + " is not signed in. Open the Agents page and sign in first."
		}
	}
	return ""
}

// replyError is why a reply could not be started, with the HTTP status to report it with.
type replyError struct {
	code int
	msg  string
}

func (e replyError) Error() string { return e.msg }

func replyFail(code int, msg string) error { return replyError{code, msg} }

// startReply starts the next turn of the conversation that x ends. It is the one path
// for a reply the owner types and for one Unire starts itself (see autofix.go).
// A nil model means none was given: the same agent keeps the model of the turn before,
// and another agent starts from the model saved for it on the Agents page. An empty
// one asks for that saved model, or the CLI's own default when none is saved.
func (s *Server) startReply(ctx context.Context, x store.Session, prompt, agentID string, model *string, images []sessions.Attachment) (store.Session, error) {
	return s.startReplyWith(ctx, x, prompt, agentID, model, images, replyExtra{})
}

// replyExtra is what a turn Unire starts itself can add to a reply: text the agent is
// told before the message (not shown as what the owner wrote), lines for the activity
// log, and the scheduled task it runs for.
type replyExtra struct {
	Preamble   string
	Notes      []string
	Automation string
	TaskID     string // the task the turn works on; empty: the turn before's
}

// startReplyWith is startReply with extra.
func (s *Server) startReplyWith(ctx context.Context, x store.Session, prompt, agentID string, model *string, images []sessions.Attachment, extra replyExtra) (store.Session, error) {
	prompt = strings.TrimSpace(prompt)
	var chosen string
	if model != nil {
		chosen = strings.TrimSpace(*model)
		if err := agent.ValidateModel(chosen); err != nil {
			return store.Session{}, replyFail(http.StatusBadRequest, err.Error())
		}
	}
	switch {
	case prompt == "" || len(prompt) > 20000:
		return store.Session{}, replyFail(http.StatusBadRequest, "write a message (20,000 characters max)")
	case !store.Finished(x.Status):
		return store.Session{}, replyFail(http.StatusConflict, "wait until the agent has finished, or stop it")
	}
	if _, has, _ := s.store.ChildOf(x.ID); has {
		return store.Session{}, replyFail(http.StatusConflict, "this conversation has already moved on")
	}
	thread, err := s.threadOf(x.ID)
	if err != nil {
		return store.Session{}, err
	}
	if agentID == "" {
		agentID = x.Agent
	}
	if model == nil && agentID == x.Agent {
		chosen = x.Model // the same agent carries on with the model it used
	}
	if chosen == "" {
		chosen = s.agentDefaultModel(agentID)
	}
	ad, err := agent.Get(agentID)
	if err != nil {
		return store.Session{}, replyFail(http.StatusBadRequest, err.Error())
	}
	if msg := s.requireSignedIn(ctx, ad); msg != "" {
		return store.Session{}, replyFail(http.StatusBadRequest, msg)
	}
	targetTask := extra.TaskID
	if targetTask == "" {
		targetTask = x.TaskID
	}
	plan := s.replyBranchPlan(ctx, thread, x, targetTask)

	origBase := map[string]string{}
	if len(thread) > 0 {
		for _, r := range thread[0].Repos {
			origBase[r.ServerID+"\x00"+r.FullName] = r.Base
		}
	}
	pushed := map[string]bool{}
	if !plan.Fresh && plan.Prev != nil {
		if events, err := s.store.PushEvents(plan.Prev.ID); err == nil {
			for _, name := range pushedFrom(events, plan.Prev.Repos) {
				pushed[name] = true
			}
		}
	}
	refs := make([]store.RepoRef, len(x.Repos))
	for i, ref := range x.Repos {
		if !plan.Fresh && pushed[ref.FullName] {
			ref.Base = plan.Branch
		} else if b, ok := origBase[ref.ServerID+"\x00"+ref.FullName]; ok {
			ref.Base = b
		} else if ref.Base == x.Branch {
			ref.Base = ""
		}
		refs[i] = ref
	}
	// A repo the owner now names in full joins the conversation; the repos already
	// in it stay. Only a whole name counts here: a reply was seen cloning two
	// unrelated repos because the message said "event" and "user", words in their
	// names. (A new chat, which has no repos yet, also takes weaker matches.)
	var picked []repopick.Candidate
	if len(refs) < 10 {
		picked = repopick.Named(s.rankRepos(ctx, prompt, refs))
		if room := 10 - len(refs); len(picked) > room {
			picked = picked[:room]
		}
		for _, c := range picked {
			refs = append(refs, refOf(c))
		}
	}
	repos, err := s.resolveRepos(refs)
	if err != nil {
		return store.Session{}, replyFail(http.StatusBadRequest, err.Error())
	}
	mode, ok := egress.ParseMode(x.Network)
	if !ok {
		mode = s.networkMode()
	}
	// The same agent carries on its own saved conversation, so it remembers everything
	// said and done in it; it hears only what happened since (another agent's turns).
	// The full digest is the fallback if that conversation is gone, and what another
	// agent is told.
	resume, preamble, fallback := replyContext(thread, agentID, s.turnDigestText)
	// A chat that follows a parent hears what the parent has done since it last looked.
	rootSession := thread[0]
	upSeen := rootSession.UpstreamSeen
	if rootSession.UpstreamID != "" {
		if text, n := s.upstreamUpdate(ctx, rootSession, false); text != "" {
			preamble = text + "\n" + preamble
			if fallback != "" {
				fallback = text + "\n" + fallback
			}
			upSeen = n
		}
	}
	if extra.Preamble != "" {
		// First: the preamble ends with "The owner now writes:", right before the message.
		preamble = extra.Preamble + preamble
		if fallback != "" {
			fallback = extra.Preamble + fallback
		}
	}
	if plan.Fresh && x.Branch != "" {
		note := "Note: this turn starts a new branch from the base branch (earlier work in this chat was on " + x.Branch + ").\n\n"
		preamble = note + preamble
		if fallback != "" {
			fallback = note + fallback
		}
	} else if !plan.Fresh && plan.Branch != "" && plan.Branch != x.Branch {
		note := "Note: this turn switches back to branch " + plan.Branch + ".\n\n"
		preamble = note + preamble
		if fallback != "" {
			fallback = note + fallback
		}
	}
	started, err := s.sessions.Start(sessions.Request{
		Task: x.Task, Agent: agentID, Model: chosen, Prompt: prompt, Preamble: preamble,
		Branch: plan.Branch, BranchTitle: plan.BranchTitle, Label: plan.Label, FreshBranch: plan.Fresh,
		Mode: agent.HandsOff, Network: mode, Memory: x.Memory, Repos: repos, Parent: x.ID, Notes: append(extra.Notes, pickNotes(picked)...),
		Resume: resume, FallbackPreamble: fallback,
		Attachments: images, Automation: extra.Automation, TaskID: extra.TaskID,
	})
	if err != nil {
		return store.Session{}, replyFail(http.StatusBadRequest, err.Error())
	}
	if rootSession.UpstreamID != "" && upSeen != rootSession.UpstreamSeen {
		_ = s.store.SetUpstreamSeen(rootSession.ID, upSeen)
	}
	return started, nil
}

func (s *Server) replyToSession(w http.ResponseWriter, r *http.Request) {
	x, ok := s.lookupSession(w, r)
	if !ok {
		return
	}
	var req struct {
		Prompt string    `json:"prompt"`
		Agent  string    `json:"agent"`  // empty: the same agent
		Model  *string   `json:"model"`  // omitted: the same agent keeps its last model; empty: the agent's saved default
		Images []imageIn `json:"images"` // attached to the message
		TaskID string    `json:"taskId"` // move on to this task (one started with "new task from here", or another to carry on); empty: the same task
	}
	if !readMessage(w, r, &req) {
		return
	}
	images, err := decodeImages(req.Images)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	started, err := s.startReplyWith(r.Context(), x, req.Prompt, req.Agent, req.Model, images, replyExtra{TaskID: req.TaskID})
	if err != nil {
		var re replyError
		if errors.As(err, &re) {
			writeErr(w, re.code, re.msg)
		} else {
			serverError(w)
		}
		return
	}
	// The owner is working on it again: automatic fixes get their full tries back.
	if thread, err := s.threadOf(x.ID); err == nil && len(thread) > 0 {
		if err := s.store.ResetFixAttempts(thread[0].ID); err != nil {
			log.Printf("resetting automatic fix tries for %s: %v", thread[0].ID, err)
		}
	}
	writeJSON(w, http.StatusCreated, toView(started))
}

// Sizes of what a reply tells the agent about the conversation so far, in
// characters. The latest turn is given nearly in full; older ones are boiled down
// to what was asked and how it ended, newest first, until the budget is spent.
const (
	lastRequestChars = 8000
	lastAnswerChars  = 8000
	olderRequest     = 800
	olderAnswer      = 1200
	olderBudget      = 16000
	// Mid-turn guidance and clarifications go after the answer, so they are
	// kept short: enough to carry what was asked for, not enough to crowd out
	// the answer itself.
	digestGuidanceChars = 400
	digestGuidanceLines = 6
)

func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// conversationDigest boils a conversation down for an agent that was not in it: the
// older turns clipped newest first within a budget (a line says when some are left
// out), then the latest turn nearly in full. asked and answered introduce the latest
// turn. thread is every turn so far, oldest first.
func conversationDigest(thread []store.Session, answer func(id string) string, asked, answered string) string {
	if len(thread) == 0 {
		return ""
	}
	last := thread[len(thread)-1]
	var b string
	// Older turns, newest first while the budget lasts, then shown oldest first.
	var older []string
	used, left := 0, 0
	for i := len(thread) - 2; i >= 0; i-- {
		t := thread[i]
		entry := fmt.Sprintf("Turn %d (%s)\nAsked: %s\n", i+1, t.Agent, clip(t.Prompt, olderRequest))
		if a := clip(answer(t.ID), olderAnswer); a != "" {
			entry += "Result: " + a + "\n"
		}
		if used+len(entry) > olderBudget && len(older) > 0 {
			left = i + 1
			break
		}
		used += len(entry)
		older = append([]string{entry}, older...)
	}
	if left > 0 {
		b += fmt.Sprintf("(%d earlier turns are left out.)\n", left)
	}
	if len(older) > 0 {
		b += "What happened before the last turn:\n<earlier-turns>\n" + strings.Join(older, "\n") + "</earlier-turns>\n"
	}
	b += asked + "\n<earlier-request>\n" + clip(last.Prompt, lastRequestChars) + "\n</earlier-request>\n"
	if a := strings.TrimSpace(answer(last.ID)); a != "" {
		b += answered + "\n<earlier-answer>\n" + clip(a, lastAnswerChars) + "\n</earlier-answer>\n"
	}
	return b
}

// replyPreamble tells the agent that this continues earlier work: what was asked,
// what came of it, and where the work is. It goes before what the owner wrote and
// is not shown as part of it. A reply is a new conversation for the agent, and the
// owner may have switched agents, so the whole conversation is boiled down rather
// than only the last turn. thread is every turn so far, oldest first.
func replyPreamble(thread []store.Session, answer func(id string) string) string {
	if len(thread) == 0 {
		return ""
	}
	last := thread[len(thread)-1]
	return "This continues earlier work in the same conversation.\n" +
		conversationDigest(thread, answer, "In the last turn you were asked:", "and the answer was:") +
		"The work so far is on branch " + last.Branch + " in the repos that changed " +
		"(git log and git diff show it). The owner now writes:\n\n"
}

// replyContext decides how a reply by agentID continues the conversation. If that
// agent worked in it before and its saved conversation is known, it carries that on
// (resume) and preamble tells only what happened since; fallback is the full digest,
// for when that conversation cannot be carried on. Otherwise resume and fallback are
// empty and preamble is the full digest.
func replyContext(thread []store.Session, agentID string, answer func(id string) string) (resume, preamble, fallback string) {
	full := replyPreamble(thread, answer)
	for i := len(thread) - 1; i >= 0; i-- {
		t := thread[i]
		if t.Agent != agentID || t.AgentConv == "" {
			continue
		}
		since := thread[i+1:]
		last := thread[len(thread)-1]
		p := "This continues your conversation.\n"
		if len(since) > 0 {
			p += "Since your last turn, another agent took over. What happened:\n" +
				conversationDigest(since, answer, "It was last asked:", "and answered:")
		}
		p += "The work so far is on branch " + last.Branch + ". The owner now writes:\n\n"
		return t.AgentConv, p, full
	}
	return "", full, ""
}

// turnDigestText returns the agent's printed answer for a turn along with any
// mid-turn owner steers or question/answer clarifications so follow-on agents
// preserve that context across agent switches, forks, and parent digests.
func (s *Server) turnDigestText(id string) string {
	events, err := s.store.EventsByKind(id, "out", "steer", "ask", "answer")
	if err != nil {
		return ""
	}
	var outLines, steerLines, qaLines []string
	for _, e := range events {
		switch e.Kind {
		case "out":
			outLines = append(outLines, e.Text)
		case "steer":
			if t := strings.TrimSpace(e.Text); t != "" {
				steerLines = append(steerLines, clip(t, digestGuidanceChars))
			}
		case "ask":
			if t := strings.TrimSpace(e.Text); t != "" {
				qaLines = append(qaLines, "Asked: "+clip(t, digestGuidanceChars))
			}
		case "answer":
			if t := strings.TrimSpace(e.Text); t != "" {
				qaLines = append(qaLines, "Answered: "+clip(t, digestGuidanceChars))
			}
		}
	}
	// The answer comes first: callers clip this text to a budget that keeps the
	// start, so a turn with many steers must not push the answer out of it.
	var parts []string
	if len(outLines) > 0 {
		parts = append(parts, strings.Join(outLines, "\n"))
	}
	if lines := lastFew(steerLines, digestGuidanceLines); len(lines) > 0 {
		parts = append(parts, "Mid-turn owner guidance:\n- "+strings.Join(lines, "\n- "))
	}
	if lines := lastFew(qaLines, digestGuidanceLines); len(lines) > 0 {
		parts = append(parts, "Clarifications:\n"+strings.Join(lines, "\n"))
	}
	return strings.Join(parts, "\n\n")
}

// lastFew keeps the most recent n entries, saying how many were left out.
func lastFew(lines []string, n int) []string {
	if len(lines) <= n {
		return lines
	}
	kept := append([]string{fmt.Sprintf("(%d earlier ones are left out.)", len(lines)-n)}, lines[len(lines)-n:]...)
	return kept
}

// answerQuestion gives the owner's answer to a question the agent is waiting on.
func (s *Server) answerQuestion(w http.ResponseWriter, r *http.Request) {
	x, ok := s.lookupSession(w, r)
	if !ok {
		return
	}
	var req struct {
		ID   string `json:"id"`
		Text string `json:"text"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	req.Text = strings.TrimSpace(req.Text)
	if req.ID == "" || req.Text == "" || len(req.Text) > 10000 {
		writeErr(w, http.StatusBadRequest, "write an answer (10,000 characters max)")
		return
	}
	if err := s.sessions.Answer(x.ID, req.ID, req.Text); err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

type branchPlan struct {
	Branch      string
	BranchTitle string
	Label       string
	Fresh       bool
	Prev        *store.Session
}

// replyBranchPlan decides which branch a reply works on. A reply on an active
// task continues that task's branch so follow-ups update its pull request; a new
// task or a task whose previous pull request merged starts a fresh branch from
// the repo's base branch.
func (s *Server) replyBranchPlan(ctx context.Context, thread []store.Session, x store.Session, targetTask string) branchPlan {
	var taskTitle, label string
	if targetTask != "" {
		if t, ok, _ := s.store.Task(targetTask); ok {
			taskTitle, label = t.Title, t.Label
		}
	}
	var prev *store.Session
	if targetTask == "" {
		p := x
		prev = &p
	} else {
		for i := len(thread) - 1; i >= 0; i-- {
			if thread[i].TaskID == targetTask {
				p := thread[i]
				prev = &p
				break
			}
		}
	}
	if prev == nil {
		return branchPlan{BranchTitle: cmp.Or(taskTitle, x.Task), Label: label, Fresh: true}
	}
	rootID := x.ID
	if len(thread) > 0 {
		rootID = thread[0].ID
	}
	prs, _ := s.store.PullRequests(rootID)
	if hasOpenPRForBranch(prs, prev.Branch) && s.pulls != nil {
		rctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		_, _ = s.pulls.List(rctx, rootID)
		cancel()
		if updated, err := s.store.PullRequests(rootID); err == nil {
			prs = updated
		}
	}
	if branchPRMerged(prs, prev.Branch) {
		return branchPlan{BranchTitle: cmp.Or(taskTitle, prev.Task), Label: label, Fresh: true}
	}
	return branchPlan{Branch: prev.Branch, Label: label, Prev: prev}
}

func hasOpenPRForBranch(prs []store.PullRequest, branch string) bool {
	for _, pr := range prs {
		if pr.Branch == branch && (pr.State == "" || pr.State == "open") {
			return true
		}
	}
	return false
}

func branchPRMerged(prs []store.PullRequest, branch string) bool {
	if branch == "" || hasOpenPRForBranch(prs, branch) {
		return false
	}
	for _, pr := range prs {
		if pr.Branch == branch && pr.State == "merged" {
			return true
		}
	}
	return false
}

// replyBranch is the branch a reply continues on when staying on the same task
// and its branch has not been merged.
func replyBranch(prev store.Session) string { return prev.Branch }

// steerSession gives a running agent a message (see sessions.Manager.Steer).
func (s *Server) steerSession(w http.ResponseWriter, r *http.Request) {
	x, ok := s.lookupSession(w, r)
	if !ok {
		return
	}
	var req struct {
		Text   string    `json:"text"`
		Now    bool      `json:"now"`    // interrupt and carry on from the message
		Images []imageIn `json:"images"` // attached to the message
	}
	if !readMessage(w, r, &req) {
		return
	}
	images, err := decodeImages(req.Images)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	req.Text = strings.TrimSpace(req.Text)
	if req.Text == "" || len(req.Text) > 20000 {
		writeErr(w, http.StatusBadRequest, "write a message (20,000 characters max)")
		return
	}
	id, err := s.sessions.SteerWith(x.ID, req.Text, images, req.Now)
	if err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"id": id})
}

// promoteSteer makes the agent take a message that is still waiting, now.
func (s *Server) promoteSteer(w http.ResponseWriter, r *http.Request) {
	x, ok := s.lookupSession(w, r)
	if !ok {
		return
	}
	if err := s.sessions.Promote(x.ID, r.PathValue("msg")); err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
