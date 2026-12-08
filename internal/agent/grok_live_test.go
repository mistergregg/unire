package agent

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

// grokScript is one side of a scripted Grok stdio conversation.
type grokScript struct {
	t  *testing.T
	d  LiveDriver
	in bytes.Buffer
	n  int
}

func (s *grokScript) next() []map[string]any {
	s.t.Helper()
	all := sent(&s.in)
	out := all[s.n:]
	s.n = len(all)
	return out
}

func (s *grokScript) one() map[string]any {
	s.t.Helper()
	m := s.next()
	if len(m) != 1 {
		s.t.Fatalf("got %d messages, want 1: %v", len(m), m)
	}
	return m[0]
}

func (s *grokScript) feed(line string) Event {
	s.t.Helper()
	return s.d.Line(line)
}

func startGrok(t *testing.T, prompt string, o LiveOptions) (*grokScript, LiveDriver) {
	t.Helper()
	if o.Mode == "" {
		o.Mode = HandsOff
	}
	_, d := liveOf(t, "grok", o)
	s := &grokScript{t: t, d: d}
	if err := d.Begin(&s.in, prompt); err != nil {
		t.Fatal(err)
	}
	return s, d
}

func paramsOf(t *testing.T, m map[string]any) map[string]any {
	t.Helper()
	if m["jsonrpc"] != "2.0" {
		t.Errorf("jsonrpc = %v", m["jsonrpc"])
	}
	p, _ := m["params"].(map[string]any)
	if p == nil {
		t.Fatalf("no params on %v", m)
	}
	return p
}

func TestGrokStartLiveArgv(t *testing.T) {
	argv, d := liveOf(t, "grok", LiveOptions{Mode: HandsOff, Dir: "/workspace", Resume: "sess-kept"})
	want := "grok --no-auto-update --trust agent --always-approve --no-leader stdio"
	if strings.Join(argv, " ") != want {
		t.Errorf("argv = %q, want %q", strings.Join(argv, " "), want)
	}
	if d.Resume() != "" {
		t.Errorf("Resume before a session = %q", d.Resume())
	}
	// Carrying on a session is session/load, not a different command line.
	argvResume, _ := liveOf(t, "grok", LiveOptions{Mode: HandsOff, Dir: "/workspace"})
	if strings.Join(argvResume, " ") != want {
		t.Errorf("argv without resume = %q", strings.Join(argvResume, " "))
	}

	argvModel, _ := liveWithModel(t, "grok", "grok-x", LiveOptions{Mode: HandsOff, Dir: "/workspace"})
	wantModel := "grok --no-auto-update --trust agent --always-approve --no-leader --model grok-x stdio"
	if strings.Join(argvModel, " ") != wantModel {
		t.Errorf("argv with a model = %q, want %q", strings.Join(argvModel, " "), wantModel)
	}

	s, _ := startGrok(t, "do the task", LiveOptions{Dir: ""})
	init := s.one()
	if init["method"] != "initialize" {
		t.Fatalf("first message = %v", init)
	}
	p := paramsOf(t, init)
	if p["protocolVersion"] != float64(1) {
		t.Errorf("protocolVersion = %v", p["protocolVersion"])
	}
	caps, _ := p["clientCapabilities"].(map[string]any)
	if _, ok := caps["fs"]; ok {
		t.Error("client advertises fs")
	}
	if _, ok := caps["terminal"]; ok {
		t.Error("client advertises terminal")
	}
	info, _ := p["clientInfo"].(map[string]any)
	if info["name"] != "unire" {
		t.Errorf("clientInfo = %v", info)
	}

	s.feed(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true}}}`)
	got := s.next()
	if len(got) != 1 || got[0]["method"] != "session/new" {
		t.Fatalf("after initialize = %v", got)
	}
	if got[0]["method"] == "initialized" {
		t.Fatal("sent an initialized notice")
	}
	sp := paramsOf(t, got[0])
	if sp["cwd"] != "/workspace" {
		t.Errorf("cwd = %v, want /workspace", sp["cwd"])
	}
	if _, ok := sp["sessionId"]; ok {
		t.Error("a new session was given an id")
	}
	meta, _ := sp["_meta"].(map[string]any)
	if meta["yoloMode"] != true {
		t.Errorf("yoloMode = %v", meta["yoloMode"])
	}
	if servers, ok := sp["mcpServers"].([]any); !ok || len(servers) != 0 {
		t.Errorf("mcpServers = %v", sp["mcpServers"])
	}
	if _, ok := sp["model"]; ok {
		t.Error("session/new carries a model; the flag is the only place one is set")
	}
}

func TestGrokLiveTurnAndSteering(t *testing.T) {
	s, d := startGrok(t, "do the task", LiveOptions{Dir: "/workspace"})
	s.one() // initialize
	s.feed(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1}}`)
	s.one() // session/new
	s.feed(`{"jsonrpc":"2.0","id":2,"result":{"sessionId":"sess-1","models":{"currentModelId":"from-the-cli"}}}`)
	prompt := s.one()
	if prompt["method"] != "session/prompt" {
		t.Fatalf("prompt = %v", prompt)
	}
	pp := paramsOf(t, prompt)
	if pp["sessionId"] != "sess-1" {
		t.Errorf("sessionId = %v", pp["sessionId"])
	}
	blocks, _ := pp["prompt"].([]any)
	if len(blocks) != 1 || blocks[0].(map[string]any)["text"] != "do the task" {
		t.Fatalf("prompt text = %v", pp["prompt"])
	}
	meta, _ := pp["_meta"].(map[string]any)
	if _, ok := meta["sendNow"]; ok {
		t.Error("the opening task is not sendNow")
	}
	if meta["clientIdentifier"] != "unire" || meta["promptId"] != "unire-1" {
		t.Errorf("meta = %v", meta)
	}
	if d.Resume() != "sess-1" {
		t.Errorf("Resume = %q", d.Resume())
	}
	if d.Done() {
		t.Error("done before the turn ends")
	}

	// A line that is not the protocol is not swallowed.
	if ev := s.feed("not json"); ev.Known {
		t.Error("plain text was treated as the protocol")
	}
	// Announcements are recognised so they are not dumped into the chat.
	ev := s.feed(`{"jsonrpc":"2.0","method":"_x.ai/announcements/update","params":{"items":[{"title":"hi"}]}}`)
	if !ev.Known || ev.Progress != "" || ev.Answer != "" {
		t.Errorf("announcement = %+v", ev)
	}
	ev = s.feed(`{"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"thinking"}}}}`)
	if !ev.Known || ev.Progress != "" || ev.Fragment != "" {
		t.Errorf("thought = %+v", ev)
	}
	ev = s.feed(`{"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"tool_call","title":"Run","kind":"execute","rawInput":{"command":"sleep 12"}}}}`)
	if ev.Progress != "Run: sleep 12" {
		t.Errorf("tool = %q", ev.Progress)
	}
	ev = s.feed(`{"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"tool_call_update","title":"Run","status":"failed"}}}`)
	if ev.Progress != "tool failed: Run" {
		t.Errorf("tool update = %q", ev.Progress)
	}
	ev = s.feed(`{"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"available_commands_update","availableCommands":[{"name":"big"}]}}}`)
	if !ev.Known || ev.Progress != "" {
		t.Errorf("commands = %+v", ev)
	}

	ev = s.feed(`{"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"STE"}}}}`)
	if ev.Fragment != "STE" || ev.Text != "STE" || ev.Step != 0 || ev.Progress != "" {
		t.Errorf("first chunk = %+v", ev)
	}
	ev = s.feed(`{"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"ERED"}}}}`)
	if ev.Text != "STEERED" || ev.Fragment != "ERED" {
		t.Errorf("second chunk = %+v", ev)
	}

	// A message while the turn runs is queued, and is not delivered just because we wrote it.
	if err := d.Send(Steer{ID: "m1", Text: "also add tests"}); err != nil {
		t.Fatal(err)
	}
	queued := s.one()
	if queued["method"] != "session/prompt" {
		t.Fatalf("queued = %v", queued)
	}
	qp := paramsOf(t, queued)
	qmeta, _ := qp["_meta"].(map[string]any)
	if _, ok := qmeta["sendNow"]; ok || qmeta["promptId"] != "m1" || qmeta["clientIdentifier"] != "unire" {
		t.Errorf("queued meta = %v", qmeta)
	}
	if text := qp["prompt"].([]any)[0].(map[string]any)["text"]; text != "also add tests" {
		t.Errorf("queued text = %v", text)
	}
	if len(d.Pending()) != 0 {
		t.Errorf("a message already written is pending: %+v", d.Pending())
	}
	ev = s.feed(`{"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"user_message_chunk","content":{"type":"text","text":"also add tests"}}}}`)
	if len(ev.Msgs) != 0 {
		t.Errorf("echoed user text is not delivery: %+v", ev.Msgs)
	}

	// Grok starting the queued prompt is what marks it delivered.
	ev = s.feed(`{"jsonrpc":"2.0","method":"_x.ai/queue/changed","params":{"sessionId":"sess-1","entries":[{"id":"m1"}],"runningPromptId":"m1"}}`)
	if len(ev.Msgs) != 1 || ev.Msgs[0].ID != "m1" || ev.Msgs[0].State != MsgDelivered {
		t.Errorf("running = %+v", ev.Msgs)
	}
	ev = s.feed(`{"jsonrpc":"2.0","method":"x.ai/queue/changed","params":{"sessionId":"sess-1","runningPromptId":"m1"}}`)
	if len(ev.Msgs) != 0 {
		t.Errorf("delivered twice: %+v", ev.Msgs)
	}
	// Promoting a message already running does nothing.
	if err := d.Promote("m1"); err != nil {
		t.Fatal(err)
	}
	if extra := s.next(); len(extra) != 0 {
		t.Errorf("promote of a running message wrote %v", extra)
	}

	// Send now is a new prompt that interrupts, not a signal. A message that is
	// only waiting is moved up with an interject notice.
	if err := d.Send(Steer{ID: "m2", Text: "stop, do X", Now: true}); err != nil {
		t.Fatal(err)
	}
	now := s.one()
	nmeta, _ := paramsOf(t, now)["_meta"].(map[string]any)
	if nmeta["sendNow"] != true || nmeta["promptId"] != "m2" {
		t.Errorf("send now meta = %v", nmeta)
	}
	if err := d.Send(Steer{ID: "m3", Text: "wait your turn"}); err != nil {
		t.Fatal(err)
	}
	s.one()
	// Before Grok lists the message, there is nothing to move up.
	if err := d.Promote("m3"); err != nil {
		t.Fatal(err)
	}
	if extra := s.next(); len(extra) != 0 {
		t.Fatalf("promote before the message is queued wrote %v", extra)
	}
	s.feed(`{"jsonrpc":"2.0","method":"_x.ai/queue/changed","params":{"sessionId":"sess-1","entries":[{"id":"m3","version":0,"owner":"unire"}],"runningPromptId":"unire-1"}}`)
	inj := s.one()
	if inj["method"] != "_x.ai/queue/interject" || inj["id"] != nil {
		t.Fatalf("interject = %v", inj)
	}
	ip := paramsOf(t, inj)
	if ip["sessionId"] != "sess-1" || ip["id"] != "m3" || ip["owner"] != "unire" || ip["expectedVersion"] != float64(0) {
		t.Errorf("interject params = %v", ip)
	}
	if err := d.Promote("nope"); err != nil {
		t.Fatal(err)
	}
	if extra := s.next(); len(extra) != 0 {
		t.Errorf("unknown promote wrote %v", extra)
	}

	// The interrupted turn ends. Later prompts are still open, so this is not done.
	ev = s.feed(`{"jsonrpc":"2.0","id":3,"result":{"stopReason":"cancelled","_meta":{"promptId":"unire-1"}}}`)
	if ev.Answer != "STEERED" || ev.Progress != "says: STEERED" {
		t.Errorf("cancelled answer = %q progress %q", ev.Answer, ev.Progress)
	}
	if d.Done() {
		t.Error("done while later prompts are still open")
	}
	// m3 was dropped from the queue. That must not take the next turn's text.
	ev = s.feed(`{"jsonrpc":"2.0","id":6,"result":{"stopReason":"cancelled","_meta":{"promptId":"m3","completionKind":"removedFromQueue"}}}`)
	if len(ev.Msgs) != 1 || ev.Msgs[0].ID != "m3" || ev.Msgs[0].State != MsgCancelled {
		t.Errorf("removed = %+v", ev.Msgs)
	}
	if ev.Answer != "" {
		t.Errorf("a removed prompt took the answer: %q", ev.Answer)
	}
	ev = s.feed(`{"jsonrpc":"2.0","method":"_x.ai/queue/changed","params":{"sessionId":"sess-1","runningPromptId":"m2"}}`)
	if len(ev.Msgs) != 1 || ev.Msgs[0].ID != "m2" || ev.Msgs[0].State != MsgDelivered {
		t.Errorf("m2 running = %+v", ev.Msgs)
	}
	ev = s.feed(`{"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"agent_message_chunk","content":"OK"}}}`)
	if ev.Step != 1 || ev.Text != "OK" {
		t.Errorf("next turn chunk = %+v", ev)
	}
	// m1 already counted as delivered. Its result must not say so again, or take m2's text.
	ev = s.feed(`{"jsonrpc":"2.0","id":4,"result":{"stopReason":"end_turn","_meta":{"promptId":"m1"}}}`)
	if len(ev.Msgs) != 0 || ev.Answer != "" {
		t.Errorf("m1 result = answer %q msgs %+v", ev.Answer, ev.Msgs)
	}
	if d.Done() {
		t.Error("done while m2 is still open")
	}
	ev = s.feed(`{"jsonrpc":"2.0","id":5,"result":{"stopReason":"end_turn","_meta":{"promptId":"m2"}}}`)
	if ev.Answer != "OK" {
		t.Errorf("end answer = %q", ev.Answer)
	}
	if len(ev.Msgs) != 0 {
		t.Errorf("m2 was already delivered: %+v", ev.Msgs)
	}
	if !d.Done() {
		t.Error("every prompt finished")
	}
}

func TestGrokLivePromoteWhenTheMessageIsAlreadyListed(t *testing.T) {
	s, d := startGrok(t, "task", LiveOptions{Dir: "/workspace"})
	s.one()
	s.feed(`{"id":1,"result":{}}`)
	s.one()
	s.feed(`{"id":2,"result":{"sessionId":"sess"}}`)
	s.one()
	if err := d.Send(Steer{ID: "m1", Text: "later"}); err != nil {
		t.Fatal(err)
	}
	s.one()
	s.feed(`{"method":"_x.ai/queue/changed","params":{"sessionId":"sess","entries":[{"id":"m1","version":0,"owner":"unire"}],"runningPromptId":"unire-1"}}`)
	if extra := s.next(); len(extra) != 0 {
		t.Fatalf("listing the message wrote %v", extra)
	}
	if err := d.Promote("m1"); err != nil {
		t.Fatal(err)
	}
	inj := s.one()
	if inj["method"] != "_x.ai/queue/interject" {
		t.Fatalf("interject = %v", inj)
	}
	if paramsOf(t, inj)["id"] != "m1" {
		t.Errorf("params = %v", inj["params"])
	}
}

func TestGrokLiveHoldsMessagesUntilTheSessionExists(t *testing.T) {
	s, d := startGrok(t, "task", LiveOptions{Dir: "/workspace"})
	s.one()
	if err := d.Send(Steer{ID: "early", Text: "before it is ready"}); err != nil {
		t.Fatal(err)
	}
	if got := s.next(); len(got) != 0 {
		t.Fatalf("wrote before the session existed: %v", got)
	}
	if p := d.Pending(); len(p) != 1 || p[0].ID != "early" || p[0].Now {
		t.Fatalf("pending = %+v", p)
	}
	if err := d.Promote("early"); err != nil {
		t.Fatal(err)
	}
	if p := d.Pending(); len(p) != 1 || !p[0].Now {
		t.Fatalf("promote before the session = %+v", p)
	}
	s.feed(`{"id":1,"result":{}}`)
	s.one() // session/new
	s.feed(`{"id":2,"result":{"sessionId":"sess-2"}}`)
	got := s.next()
	if len(got) != 2 || got[0]["method"] != "session/prompt" || got[1]["method"] != "session/prompt" {
		t.Fatalf("after session = %v", got)
	}
	taskMeta, _ := paramsOf(t, got[0])["_meta"].(map[string]any)
	if _, ok := taskMeta["sendNow"]; ok {
		t.Error("the task became sendNow")
	}
	early := paramsOf(t, got[1])
	em, _ := early["_meta"].(map[string]any)
	if em["sendNow"] != true || em["promptId"] != "early" {
		t.Errorf("held message = %v", em)
	}
	if early["prompt"].([]any)[0].(map[string]any)["text"] != "before it is ready" {
		t.Errorf("held text = %v", early["prompt"])
	}
	if len(d.Pending()) != 0 {
		t.Errorf("still pending: %+v", d.Pending())
	}
}

func TestGrokLiveAuthErrorEndsTheRun(t *testing.T) {
	s, d := startGrok(t, "say hi", LiveOptions{Dir: "/workspace"})
	s.one()
	if err := d.Send(Steer{ID: "m1", Text: "also this"}); err != nil {
		t.Fatal(err)
	}
	s.feed(`{"id":1,"result":{"protocolVersion":1}}`)
	s.one()
	ev := s.feed(`{"id":2,"error":{"code":-32000,"message":"Authentication required","data":"no auth method id provided"}}`)
	if !d.Done() {
		t.Error("a failed session does not finish")
	}
	if ev.Answer != "Authentication required: no auth method id provided" {
		t.Errorf("answer = %q", ev.Answer)
	}
	if !strings.Contains(ev.Progress, "grok error:") || !strings.Contains(ev.Progress, "Authentication required") {
		t.Errorf("progress = %q", ev.Progress)
	}
	if len(ev.Msgs) != 1 || ev.Msgs[0].ID != "m1" || ev.Msgs[0].State != MsgFailed {
		t.Errorf("held message = %+v", ev.Msgs)
	}
	if len(d.Pending()) != 0 {
		t.Errorf("pending after failure = %+v", d.Pending())
	}
	if err := d.Send(Steer{ID: "late", Text: "nope"}); err == nil {
		t.Error("Send after failure returned nil")
	}
}

func TestGrokLiveResumeFallsBackToANewSession(t *testing.T) {
	s, d := startGrok(t, "the task", LiveOptions{Dir: "/workspace", Resume: "old-sess", Fallback: "what happened so far"})
	s.one()
	s.feed(`{"id":1,"result":{}}`)
	load := s.one()
	if load["method"] != "session/load" {
		t.Fatalf("load = %v", load)
	}
	lp := paramsOf(t, load)
	if lp["sessionId"] != "old-sess" || lp["cwd"] != "/workspace" {
		t.Errorf("load params = %v", lp)
	}
	if meta, _ := lp["_meta"].(map[string]any); meta["yoloMode"] != true {
		t.Errorf("load meta = %v", lp["_meta"])
	}
	ev := s.feed(`{"id":2,"error":{"code":-32602,"message":"unknown session id"}}`)
	if !strings.Contains(ev.Progress, "could not carry on") || !strings.Contains(ev.Progress, "unknown session id") {
		t.Errorf("progress = %q", ev.Progress)
	}
	if d.Done() {
		t.Error("a lost session ends the run instead of starting a new one")
	}
	fresh := s.one()
	if fresh["method"] != "session/new" {
		t.Fatalf("fallback = %v", fresh)
	}
	s.feed(`{"id":3,"result":{"sessionId":"sess-new"}}`)
	prompt := s.one()
	text := paramsOf(t, prompt)["prompt"].([]any)[0].(map[string]any)["text"]
	if text != "what happened so far" {
		t.Errorf("fallback prompt = %v", text)
	}
	if d.Resume() != "sess-new" {
		t.Errorf("Resume = %q", d.Resume())
	}
}

func TestGrokLiveAnswersGrokRequests(t *testing.T) {
	s, _ := startGrok(t, "task", LiveOptions{Dir: "/workspace"})
	s.one()

	s.feed(`{"jsonrpc":"2.0","id":7,"method":"session/request_permission","params":{"options":[{"optionId":"reject-once","kind":"reject_once"},{"optionId":"allow-once","kind":"allow_once"}]}}`)
	allow := s.one()
	out, _ := allow["result"].(map[string]any)["outcome"].(map[string]any)
	if allow["id"] != float64(7) || out["outcome"] != "selected" || out["optionId"] != "allow-once" {
		t.Fatalf("allow = %v", allow)
	}

	s.feed(`{"jsonrpc":"2.0","id":8,"method":"session/request_permission","params":{"options":[{"optionId":"reject-once","kind":"reject_once"}]}}`)
	denied := s.one()
	out, _ = denied["result"].(map[string]any)["outcome"].(map[string]any)
	if out["outcome"] != "cancelled" {
		t.Fatalf("no allow option = %v", denied)
	}

	s.feed(`{"jsonrpc":"2.0","id":9,"method":"_x.ai/ask_user_question","params":{"questions":[]}}`)
	ask := s.one()
	if ask["result"].(map[string]any)["outcome"] != "cancelled" {
		t.Fatalf("ask = %v", ask)
	}

	s.feed(`{"jsonrpc":"2.0","id":10,"method":"x.ai/exit_plan_mode","params":{}}`)
	plan := s.one()
	if plan["result"].(map[string]any)["outcome"] != "approved" {
		t.Fatalf("plan = %v", plan)
	}

	s.feed(`{"jsonrpc":"2.0","id":11,"method":"x.ai/mcp/elicit","params":{}}`)
	elicit := s.one()
	if elicit["result"].(map[string]any)["outcome"] != "cancel" {
		t.Fatalf("elicit = %v", elicit)
	}

	ev := s.feed(`{"jsonrpc":"2.0","id":12,"method":"x.ai/something_else","params":{}}`)
	errObj, _ := s.one()["error"].(map[string]any)
	if errObj["code"] != float64(-32601) {
		t.Fatalf("unknown method error = %v", errObj)
	}
	if !strings.Contains(ev.Progress, "x.ai/something_else") {
		t.Errorf("progress = %q", ev.Progress)
	}
}

func TestGrokLiveRefusalAndRelativeDir(t *testing.T) {
	s, d := startGrok(t, "task", LiveOptions{Dir: "rel-dir"})
	s.one()
	s.feed(`{"id":1,"result":{}}`)
	open := s.one()
	cwd, _ := paramsOf(t, open)["cwd"].(string)
	if !filepath.IsAbs(cwd) || !strings.HasSuffix(cwd, "/rel-dir") {
		t.Errorf("cwd = %q", cwd)
	}
	s.feed(`{"id":2,"result":{"sessionId":"sess"}}`)
	s.one()
	ev := s.feed(`{"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"agent_message_chunk","content":{"text":"no"}}}}`)
	if ev.Text != "no" {
		t.Errorf("chunk = %+v", ev)
	}
	ev = s.feed(`{"id":3,"result":{"stopReason":"refusal"}}`)
	if ev.Answer != "no" || !strings.Contains(ev.Progress, "refused") {
		t.Errorf("refusal = answer %q progress %q", ev.Answer, ev.Progress)
	}
	if !d.Done() {
		t.Error("the refused turn was the only one")
	}
}

func TestGrokLivePromptErrorFailsThatMessage(t *testing.T) {
	s, d := startGrok(t, "task", LiveOptions{Dir: "/workspace"})
	s.one()
	s.feed(`{"id":1,"result":{}}`)
	s.one()
	s.feed(`{"id":2,"result":{"sessionId":"sess"}}`)
	s.one()
	if err := d.Send(Steer{ID: "m1", Text: "later"}); err != nil {
		t.Fatal(err)
	}
	s.one()
	// The opening turn is still running, so this error belongs to the queued message.
	ev := s.feed(`{"id":4,"error":{"code":-32602,"message":"bad prompt"}}`)
	if len(ev.Msgs) != 1 || ev.Msgs[0].ID != "m1" || ev.Msgs[0].State != MsgFailed {
		t.Errorf("msgs = %+v", ev.Msgs)
	}
	if ev.Answer != "" {
		t.Errorf("the running turn's answer was replaced: %q", ev.Answer)
	}
	if d.Done() {
		t.Error("done while the opening turn is open")
	}
	ev = s.feed(`{"id":3,"result":{"stopReason":"end_turn"}}`)
	if d.Done() != true {
		t.Error("both prompts have finished")
	}
	if ev.Answer != "" {
		t.Errorf("empty turn produced %q", ev.Answer)
	}
}

func TestGrokLiveResumeIgnoresReplayedHistory(t *testing.T) {
	s, _ := startGrok(t, "next", LiveOptions{Dir: "/workspace", Resume: "old-sess"})
	s.one()
	s.feed(`{"id":1,"result":{}}`)
	if load := s.one(); load["method"] != "session/load" {
		t.Fatalf("load = %v", load)
	}
	// Grok replays the earlier turns before it answers the load.
	ev := s.feed(`{"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"OLD REPLY"}}}}`)
	if ev.Fragment != "" || ev.Text != "" || ev.Progress != "" {
		t.Errorf("replayed text shown: %+v", ev)
	}
	s.feed(`{"id":2,"result":{}}`)
	s.one() // the prompt
	ev = s.feed(`{"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"NEW"}}}}`)
	if ev.Text != "NEW" {
		t.Errorf("text after load = %q, want NEW", ev.Text)
	}
}

func TestGrokLiveReplyIsOneActivityLine(t *testing.T) {
	s, _ := startGrok(t, "task", LiveOptions{Dir: "/workspace"})
	s.one()
	s.feed(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1}}`)
	s.one()
	s.feed(`{"jsonrpc":"2.0","id":2,"result":{"sessionId":"sess-1"}}`)
	s.one()

	// One token at a time, the way the screenshot grew: each line a little
	// longer than the last. That is one activity line, logged when the
	// preview fills, not one line per token.
	var logged []string
	for i := 0; i < 80; i++ {
		ev := s.feed(`{"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"word "}}}}`)
		if ev.Progress != "" {
			logged = append(logged, ev.Progress)
		}
		if ev.Fragment != "word " {
			t.Fatalf("fragment = %q", ev.Fragment)
		}
	}
	if len(logged) != 1 || !strings.HasPrefix(logged[0], "says: word") || !strings.HasSuffix(logged[0], "…") {
		t.Fatalf("activity lines = %q", logged)
	}
	// The rest of a long stretch adds nothing, and the following tool is its own line.
	ev := s.feed(`{"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"more "}}}}`)
	if ev.Progress != "" {
		t.Fatalf("extra preview = %q", ev.Progress)
	}
	ev = s.feed(`{"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"tool_call","title":"grep","kind":"search","rawInput":{"path":"/workspace/unire","pattern":"reply"}}}}`)
	if ev.Progress != "grep: /workspace/unire" {
		t.Fatalf("tool after a long reply = %q", ev.Progress)
	}

	// A short stretch is logged once, together with the tool that ends it,
	// and the next short stretch is its own line when the turn ends.
	s.feed(`{"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"After."}}}}`)
	ev = s.feed(`{"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"tool_call","title":"read","kind":"read","rawInput":{"path":"main.go"}}}}`)
	if ev.Progress != "says: After.\nread: main.go" {
		t.Fatalf("short stretch = %q", ev.Progress)
	}
	s.feed(`{"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Done."}}}}`)
	ev = s.feed(`{"jsonrpc":"2.0","id":3,"result":{"stopReason":"end_turn"}}`)
	if ev.Progress != "says: Done." {
		t.Fatalf("end of turn = %q (answer %q)", ev.Progress, ev.Answer)
	}
	if !strings.Contains(ev.Answer, "After.") || !strings.Contains(ev.Answer, "Done.") {
		t.Fatalf("answer = %q", ev.Answer)
	}
}

func TestGrokLiveKeepsTextAroundAToolCallApart(t *testing.T) {
	s, _ := startGrok(t, "task", LiveOptions{Dir: "/workspace"})
	s.one()
	s.feed(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1}}`)
	s.one()
	s.feed(`{"jsonrpc":"2.0","id":2,"result":{"sessionId":"sess-1"}}`)
	s.one()
	s.feed(`{"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Before."}}}}`)
	s.feed(`{"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"tool_call","title":"Run","kind":"execute"}}}`)
	ev := s.feed(`{"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"After."}}}}`)
	if ev.Text != "Before.\n\nAfter." || ev.Fragment != "\n\nAfter." {
		t.Errorf("text = %q fragment = %q", ev.Text, ev.Fragment)
	}
	// Chunks of one message are not split.
	ev = s.feed(`{"jsonrpc":"2.0","method":"session/update","params":{"update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":" More"}}}}`)
	if ev.Text != "Before.\n\nAfter. More" {
		t.Errorf("text = %q", ev.Text)
	}
}
