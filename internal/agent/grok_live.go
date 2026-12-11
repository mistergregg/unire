package agent

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"
)

// Steering Grok. `grok agent stdio` speaks the Agent Client Protocol: JSON-RPC
// 2.0, one object per line, on stdin and stdout. A client says initialize,
// then session/new (or session/load to carry on), then session/prompt.
// session/prompt blocks until that prompt's turn ends, so a message sent while
// a turn is running waits in Grok's queue. A prompt with _meta.sendNow, or the
// notification _x.ai/queue/interject for one already queued, stops the running
// turn and continues from that message. That happens inside the process, so
// Send now does not return ErrInterrupt (a signal would kill the session).
//
// The messages were checked against grok 1.0.100. Extension notifications often
// arrive with a leading underscore (_x.ai/...) even though the method Grok
// accepts from the client has none.

// StartLive implements Live. The model, when the owner set one, is a flag.
// The protocol is not also told a model name.
func (g grok) StartLive(o LiveOptions) ([]string, LiveDriver, error) {
	if o.Mode != HandsOff {
		return nil, nil, errNotUnattended
	}
	// --no-leader keeps this run off a shared leader, including one already
	// serving another grok in the same home. --no-auto-update is global, so it
	// has to come before the subcommand, like --trust (see Command); the agent
	// flags come before stdio.
	argv := []string{"grok", "--no-auto-update", "--trust", "agent", "--always-approve", "--no-leader"}
	if g.Model != "" {
		argv = append(argv, "--model", g.Model)
	}
	argv = append(argv, "stdio")
	d := &grokLive{
		dir:        grokWorkDir(o.Dir),
		resume:     o.Resume,
		fallback:   o.Fallback,
		kinds:      map[int]string{},
		owners:     map[string]string{},
		inFlight:   map[string]bool{},
		delivered:  map[string]bool{},
		seenQueued: map[string]bool{},
		wantNow:    map[string]bool{},
	}
	return argv, d, nil
}

// grokWorkDir is the cwd handed to session/new and session/load. Grok wants an
// absolute path; an empty one means the sandbox workspace.
func grokWorkDir(dir string) string {
	if dir == "" {
		return "/workspace"
	}
	if filepath.IsAbs(dir) {
		return dir
	}
	if abs, err := filepath.Abs(dir); err == nil {
		return abs
	}
	return "/workspace"
}

type grokLive struct {
	dir      string
	resume   string // a Grok session to carry on (session/load)
	fallback string // the prompt to use if that session cannot be carried on

	writeMu sync.Mutex
	in      io.Writer

	mu         sync.Mutex
	nextID     int
	promptN    int
	kinds      map[int]string    // request id -> "init", "load", "session", or "prompt:<promptID>"
	owners     map[string]string // promptID -> steer id; absent for the opening task
	inFlight   map[string]bool   // promptIDs whose session/prompt has not returned
	delivered  map[string]bool   // steer promptIDs already reported as taken
	seenQueued map[string]bool   // promptIDs Grok has listed as waiting
	wantNow    map[string]bool   // waiting promptIDs to move up once Grok lists them
	order      []string          // promptIDs in the order they were sent
	local      []Steer           // owner's messages held until a session exists
	prompt     string
	sessionID  string
	running    string // promptID Grok says is running, from the queue notification
	textFor    string // promptID the current assistant text belongs to
	buf        string // assistant text accumulated for the current turn
	announced  int    // bytes of buf already covered by a "says:" line
	said       bool   // the text since announced already has its one activity line
	step       int
	failed     bool
	sawTurn    bool // a prompt has finished (or the run failed)
	retried    bool // a failed session/load already fell back to session/new
	gap        bool // a tool call ran since the last text: the next text starts a new paragraph
	loading    bool // session/load is outstanding: Grok replays the old conversation meanwhile
}

func (d *grokLive) flush(o out) error {
	if len(o) == 0 {
		return nil
	}
	d.writeMu.Lock()
	defer d.writeMu.Unlock()
	if d.in == nil {
		return errors.New("grok session is not started")
	}
	for _, b := range o {
		if _, err := d.in.Write(b); err != nil {
			return err
		}
	}
	return nil
}

// request adds a JSON-RPC request to o and remembers what it was. The caller holds mu.
func (d *grokLive) request(o *out, method, kind string, params any) {
	d.nextID++
	d.kinds[d.nextID] = kind
	o.add(map[string]any{"jsonrpc": "2.0", "id": d.nextID, "method": method, "params": params})
}

func (d *grokLive) allocPromptID() string {
	d.promptN++
	return fmt.Sprintf("unire-%d", d.promptN)
}

// sessionParams is the body of session/new, or session/load when id is set.
// The caller holds mu.
func (d *grokLive) sessionParams(id string) map[string]any {
	p := map[string]any{
		"cwd":        d.dir,
		"mcpServers": []any{},
		// yoloMode is Grok's own "just do it": the sandbox is the approval.
		"_meta": map[string]any{"yoloMode": true},
	}
	if id != "" {
		p["sessionId"] = id
	}
	return p
}

// enqueue sends one session/prompt. steerID is empty for the opening task.
// The caller holds mu.
func (d *grokLive) enqueue(o *out, text, promptID, steerID string, now bool) {
	meta := map[string]any{"promptId": promptID, "clientIdentifier": "unire"}
	if now {
		meta["sendNow"] = true
	}
	d.inFlight[promptID] = true
	d.order = append(d.order, promptID)
	if steerID != "" {
		d.owners[promptID] = steerID
	}
	d.request(o, "session/prompt", "prompt:"+promptID, map[string]any{
		"sessionId": d.sessionID,
		"prompt":    []any{map[string]any{"type": "text", "text": text}},
		"_meta":     meta,
	})
}

// producer is the prompt the arriving text belongs to. The caller holds mu.
func (d *grokLive) producer() string {
	if d.running != "" && d.inFlight[d.running] {
		return d.running
	}
	for _, id := range d.order {
		if d.inFlight[id] {
			return id
		}
	}
	return ""
}

func (d *grokLive) Begin(in io.Writer, prompt string) error {
	d.writeMu.Lock()
	d.in = in
	d.writeMu.Unlock()
	d.mu.Lock()
	d.prompt = prompt
	var o out
	// No file or terminal capabilities: Grok runs in the sandbox and uses its
	// own tools. An "initialized" notice is not part of this handshake.
	d.request(&o, "initialize", "init", map[string]any{
		"protocolVersion":    1,
		"clientCapabilities": map[string]any{},
		"clientInfo":         map[string]any{"name": "unire", "version": "1"},
	})
	d.mu.Unlock()
	return d.flush(o)
}

func (d *grokLive) Send(s Steer) error {
	d.mu.Lock()
	if d.failed {
		d.mu.Unlock()
		return errors.New("grok session has failed")
	}
	if d.sessionID == "" {
		d.local = append(d.local, s)
		d.mu.Unlock()
		return nil
	}
	var o out
	id := s.ID
	if id == "" {
		id = d.allocPromptID()
	}
	d.enqueue(&o, s.Text, id, s.ID, s.Now)
	d.mu.Unlock()
	return d.flush(o)
}

func (d *grokLive) Promote(id string) error {
	d.mu.Lock()
	if d.failed {
		d.mu.Unlock()
		return errors.New("grok session has failed")
	}
	if id == "" || d.delivered[id] {
		d.mu.Unlock()
		return nil
	}
	var o out
	for i, s := range d.local {
		if s.ID != id {
			continue
		}
		s.Now = true
		if d.sessionID == "" {
			d.local[i].Now = true
		} else {
			d.local = append(d.local[:i], d.local[i+1:]...)
			d.enqueue(&o, s.Text, s.ID, s.ID, true)
		}
		d.mu.Unlock()
		return d.flush(o)
	}
	// Already handed to Grok and still waiting. Ask it to run that prompt now
	// only once Grok has listed it: a notice sent before that is a no-op and
	// the message would sit until the turn ended.
	if d.inFlight[id] {
		d.wantNow[id] = true
		if d.seenQueued[id] {
			d.interject(&o, id)
			delete(d.wantNow, id)
		}
	}
	d.mu.Unlock()
	return d.flush(o)
}

// interject asks Grok to run a queued prompt now. The caller holds mu.
func (d *grokLive) interject(o *out, id string) {
	o.add(map[string]any{
		"jsonrpc": "2.0",
		// The leading underscore is the Agent Client Protocol's mark for an
		// extension method. Grok's own handler sees it without one.
		"method": "_x.ai/queue/interject",
		"params": map[string]any{
			"sessionId":       d.sessionID,
			"id":              id,
			"expectedVersion": 0,
			"owner":           "unire",
		},
	})
}

func (d *grokLive) Done() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.failed || (d.sawTurn && len(d.inFlight) == 0 && len(d.local) == 0)
}

func (d *grokLive) Resume() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.sessionID
}

func (d *grokLive) Pending() []Steer {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.local) == 0 {
		return nil
	}
	out := make([]Steer, len(d.local))
	copy(out, d.local)
	return out
}

// grokMethod strips the underscore Grok puts on extension notifications.
func grokMethod(method string) string {
	if strings.HasPrefix(method, "_x.ai/") {
		return strings.TrimPrefix(method, "_")
	}
	return method
}

func grokErrorText(m map[string]any) string {
	e, ok := m["error"].(map[string]any)
	if !ok {
		return ""
	}
	msg, _ := e["message"].(string)
	if data, ok := e["data"].(string); ok && data != "" && data != msg {
		if msg != "" {
			return msg + ": " + data
		}
		return data
	}
	return msg
}

func (d *grokLive) Line(line string) Event {
	m, ok := parseObject(line)
	if !ok {
		return Event{}
	}
	method, _ := m["method"].(string)
	_, hasID := m["id"]
	var o out
	ev := Event{Known: true}

	d.mu.Lock()
	switch {
	case hasID && method == "":
		d.onResponse(&ev, &o, m)
	case hasID && method != "":
		d.onRequest(&ev, &o, m, grokMethod(method))
	default:
		d.onNotice(&ev, &o, grokMethod(method), m)
	}
	d.mu.Unlock()
	_ = d.flush(o)
	return ev
}

// onResponse handles a reply to one of our requests. The caller holds mu.
func (d *grokLive) onResponse(ev *Event, o *out, m map[string]any) {
	n, ok := m["id"].(float64)
	if !ok {
		return
	}
	kind := d.kinds[int(n)]
	delete(d.kinds, int(n))
	if kind == "load" {
		d.loading = false
	}
	failure := ""
	if _, bad := m["error"]; bad {
		failure = grokErrorText(m)
		if strings.TrimSpace(failure) == "" {
			failure = "request failed"
		}
	}
	result, _ := m["result"].(map[string]any)
	switch {
	case kind == "init" && failure == "":
		d.startSession(o)
	case kind == "init":
		d.fail(ev, failure)
	case kind == "load" && failure != "":
		// The saved session is gone: start a new one, told what happened so far.
		d.retried = true
		d.resume = ""
		ev.Progress = "could not carry on the earlier conversation (" + clip(failure, 200) + "): starting a new one with a summary of it"
		if d.fallback != "" {
			d.prompt = d.fallback
		}
		d.request(o, "session/new", "session", d.sessionParams(""))
	case kind == "load" || kind == "session":
		if failure != "" {
			d.fail(ev, failure)
			return
		}
		sid, _ := result["sessionId"].(string)
		if sid == "" && kind == "load" {
			sid = d.resume
		}
		if sid == "" {
			d.fail(ev, "grok did not start a session")
			return
		}
		d.gotSession(o, sid)
	case strings.HasPrefix(kind, "prompt:"):
		d.finishPrompt(ev, strings.TrimPrefix(kind, "prompt:"), failure, result)
	}
}

// startSession sends session/load or session/new. The caller holds mu.
func (d *grokLive) startSession(o *out) {
	if d.resume != "" && !d.retried {
		d.loading = true
		d.request(o, "session/load", "load", d.sessionParams(d.resume))
		return
	}
	d.request(o, "session/new", "session", d.sessionParams(""))
}

// gotSession records the session and sends everything waiting. The caller holds mu.
func (d *grokLive) gotSession(o *out, sid string) {
	d.sessionID = sid
	pending := d.local
	d.local = nil
	if strings.TrimSpace(d.prompt) != "" {
		d.enqueue(o, d.prompt, d.allocPromptID(), "", false)
	}
	for _, s := range pending {
		id := s.ID
		if id == "" {
			id = d.allocPromptID()
		}
		d.enqueue(o, s.Text, id, s.ID, s.Now)
	}
	if strings.TrimSpace(d.prompt) == "" && len(pending) == 0 {
		d.sawTurn = true
	}
}

// fail ends the run. The chat shows the error so a signed-out start is not a
// blank turn, and any message still held is marked not delivered.
// The caller holds mu.
func (d *grokLive) fail(ev *Event, failure string) {
	if failure == "" {
		failure = "grok failed"
	}
	d.failed = true
	d.sawTurn = true
	ev.Progress = "grok error: " + clip(failure, 300)
	ev.Answer = failure
	ev.Text = failure
	for _, s := range d.local {
		if s.ID != "" {
			ev.Msgs = append(ev.Msgs, MsgState{ID: s.ID, State: MsgFailed})
		}
	}
	d.local = nil
	for pid, sid := range d.owners {
		if sid != "" && !d.delivered[pid] {
			ev.Msgs = append(ev.Msgs, MsgState{ID: sid, State: MsgFailed})
			d.delivered[pid] = true
		}
	}
	d.inFlight = map[string]bool{}
}

// finishPrompt records the end of one session/prompt. The caller holds mu.
func (d *grokLive) finishPrompt(ev *Event, promptID, failure string, result map[string]any) {
	owns := promptID == d.textFor || (d.textFor == "" && promptID == d.producer())
	delete(d.inFlight, promptID)
	d.sawTurn = true

	meta, _ := result["_meta"].(map[string]any)
	completion := firstString(meta, "completionKind")
	removed := completion == "removedFromQueue" || completion == "removed_from_queue"
	stop, _ := result["stopReason"].(string)

	if sid := d.owners[promptID]; sid != "" && !d.delivered[promptID] {
		switch {
		case failure != "":
			ev.Msgs = append(ev.Msgs, MsgState{ID: sid, State: MsgFailed})
			ev.Progress = "grok could not take the message: " + clip(failure, 300)
		case removed:
			ev.Msgs = append(ev.Msgs, MsgState{ID: sid, State: MsgCancelled})
		default:
			d.delivered[promptID] = true
			ev.Msgs = append(ev.Msgs, MsgState{ID: sid, State: MsgDelivered})
		}
	}
	if failure != "" && ev.Progress == "" {
		ev.Progress = "grok error: " + clip(failure, 300)
	}
	// A prompt dropped from the queue never produced this text, and neither did
	// a prompt that was only waiting behind the one still running.
	if removed || !owns {
		return
	}
	text := d.buf
	if strings.TrimSpace(text) == "" && failure != "" {
		text = failure
	}
	// A short stretch never filled the preview, so it is logged once here.
	// A long one was already logged when it was clipped, and logging it
	// again would repeat the start of the reply.
	tail := text
	if text == d.buf && d.announced > 0 && d.announced <= len(d.buf) {
		tail = d.buf[d.announced:]
	}
	if strings.TrimSpace(text) != "" {
		ev.Answer = text
		ev.Text = text
	}
	d.buf = ""
	d.gap = false
	d.textFor = ""
	if d.running == promptID {
		d.running = ""
	}
	d.step++
	if stop == "refusal" && ev.Progress == "" {
		ev.Progress = "grok refused the turn"
	} else if ev.Progress == "" && !d.said {
		if line, _ := replyPreview(tail); line != "" {
			ev.Progress = line
		}
	}
	d.said = false
	d.announced = 0
}

// onRequest answers something Grok asked, so the turn does not wait forever.
// The caller holds mu.
func (d *grokLive) onRequest(ev *Event, o *out, m map[string]any, method string) {
	params, _ := m["params"].(map[string]any)
	switch method {
	case "session/request_permission":
		if id := grokAllowOption(params); id != "" {
			o.add(map[string]any{"jsonrpc": "2.0", "id": m["id"], "result": map[string]any{
				"outcome": map[string]any{"outcome": "selected", "optionId": id},
			}})
			return
		}
		o.add(map[string]any{"jsonrpc": "2.0", "id": m["id"], "result": map[string]any{
			"outcome": map[string]any{"outcome": "cancelled"},
		}})
	case "x.ai/ask_user_question":
		o.add(map[string]any{"jsonrpc": "2.0", "id": m["id"], "result": map[string]any{"outcome": "cancelled"}})
	case "x.ai/exit_plan_mode":
		o.add(map[string]any{"jsonrpc": "2.0", "id": m["id"], "result": map[string]any{"outcome": "approved"}})
	case "x.ai/mcp/elicit":
		o.add(map[string]any{"jsonrpc": "2.0", "id": m["id"], "result": map[string]any{"outcome": "cancel"}})
	default:
		o.add(map[string]any{
			"jsonrpc": "2.0",
			"id":      m["id"],
			"error":   map[string]any{"code": -32601, "message": "Unire does not handle " + method},
		})
		ev.Progress = "grok asked for something Unire cannot answer: " + method
	}
}

// grokAllowOption is the first permission option that allows the tool call.
func grokAllowOption(params map[string]any) string {
	opts, _ := params["options"].([]any)
	for _, o := range opts {
		m, _ := o.(map[string]any)
		kind, _ := m["kind"].(string)
		if !strings.Contains(strings.ToLower(kind), "allow") {
			continue
		}
		if id := firstString(m, "optionId", "option_id"); id != "" {
			return id
		}
	}
	return ""
}

// onNotice handles a notification. The caller holds mu.
func (d *grokLive) onNotice(ev *Event, o *out, method string, m map[string]any) {
	params, _ := m["params"].(map[string]any)
	switch method {
	case "x.ai/queue/changed":
		d.onQueue(ev, o, params)
	case "session/update":
		d.onUpdate(ev, params)
	}
}

func (d *grokLive) onQueue(ev *Event, o *out, params map[string]any) {
	if sid := firstString(params, "sessionId"); sid != "" && d.sessionID != "" && sid != d.sessionID {
		return
	}
	for _, id := range grokEntryIDs(params) {
		d.seenQueued[id] = true
	}
	running := firstString(params, "runningPromptId")
	if running != "" {
		d.running = running
		// Delivered means Grok started this prompt, not merely that we wrote it.
		if sid := d.owners[running]; sid != "" && !d.delivered[running] {
			d.delivered[running] = true
			ev.Msgs = append(ev.Msgs, MsgState{ID: sid, State: MsgDelivered})
		}
		delete(d.wantNow, running)
	}
	for id := range d.wantNow {
		if d.delivered[id] || !d.seenQueued[id] {
			if d.delivered[id] {
				delete(d.wantNow, id)
			}
			continue
		}
		d.interject(o, id)
		delete(d.wantNow, id)
	}
}

func grokEntryIDs(params map[string]any) []string {
	raw, _ := params["entries"].([]any)
	var ids []string
	for _, e := range raw {
		m, _ := e.(map[string]any)
		if id := firstString(m, "id"); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

func (d *grokLive) onUpdate(ev *Event, params map[string]any) {
	upd, _ := params["update"].(map[string]any)
	if upd == nil || d.loading {
		// While session/load runs, Grok replays the earlier turns as updates.
		// They are already in the chat, so they are not shown again.
		return
	}
	kind, _ := upd["sessionUpdate"].(string)
	switch kind {
	case "agent_message_chunk":
		delta := grokContentText(upd["content"])
		if delta == "" {
			return
		}
		if d.textFor == "" {
			d.textFor = d.producer()
		}
		if d.gap {
			// Text before and after a tool call arrives as separate messages that
			// are joined into one reply, so keep them apart. The next stretch
			// gets its own activity line.
			d.gap = false
			d.said = false
			if d.buf != "" && !strings.HasSuffix(d.buf, "\n\n") {
				sep := "\n\n"
				if strings.HasSuffix(d.buf, "\n") {
					sep = "\n"
				}
				delta = sep + delta
			}
		}
		d.buf += delta
		ev.Fragment = delta
		ev.Text = d.buf
		ev.Step = d.step
		// One line per stretch. The log only hides an identical line, so a
		// preview that grows by a token was a new line every time: the first
		// 200 characters of one sentence showed up about a hundred times.
		// Log it once, when the preview is clipped. Shorter text is logged
		// when the stretch ends (the next tool, or the end of the turn).
		if !d.said {
			if line, settled := replyPreview(d.tail()); settled {
				ev.Progress = line
				d.said = true
			}
		}
	case "tool_call":
		var lines []string
		if !d.said {
			if line, _ := replyPreview(d.tail()); line != "" {
				lines = append(lines, line)
			}
		}
		if d.buf != "" {
			d.gap = true
			d.announced = len(d.buf)
			d.said = true
		}
		if p := grokToolLine(upd); p != "" {
			lines = append(lines, p)
			kind, _ := upd["kind"].(string)
			mutates := kind == "edit" || kind == "write"
			if key := grokToolKey(upd); key != "" {
				ev.Tools = append(ev.Tools, ToolEvent{Key: key, Label: clip(p, 120), Mutates: mutates})
			}
		}
		if len(lines) > 0 {
			ev.Progress = strings.Join(lines, "\n")
		}
	case "tool_call_update":
		status, _ := upd["status"].(string)
		if status == "failed" {
			if p := grokToolLine(upd); p != "" {
				ev.Progress = "tool failed: " + p
			} else {
				ev.Progress = "tool failed"
			}
		}
		if status == "failed" || status == "completed" {
			ev.Tools = append(ev.Tools, ToolEvent{Done: true, Failed: status == "failed"})
		}
	}
}

// tail is the part of the reply that does not already have an activity line.
func (d *grokLive) tail() string {
	if d.announced < 0 || d.announced > len(d.buf) {
		return d.buf
	}
	return d.buf[d.announced:]
}

// replyPreview is one activity line for text the agent has said. settled is
// true once the line is clipped to 200 characters, so the rest of that
// stretch is not logged again.
func replyPreview(text string) (line string, settled bool) {
	flat := strings.Join(strings.Fields(text), " ")
	if flat == "" {
		return "", false
	}
	const n = 200
	return "says: " + clip(flat, n), len([]rune(flat)) > n
}

func grokContentText(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case map[string]any:
		s, _ := t["text"].(string)
		return s
	default:
		return ""
	}
}

func grokToolKey(upd map[string]any) string {
	what := firstString(upd, "title")
	if what == "" {
		what = firstString(upd, "kind")
	}
	if raw := marshalKey(upd["rawInput"]); raw != "" {
		return what + "\x00" + raw
	}
	return what
}

func grokToolLine(upd map[string]any) string {
	what := firstString(upd, "title")
	if what == "" {
		what = firstString(upd, "kind")
	}
	detail := ""
	if raw, ok := upd["rawInput"].(map[string]any); ok {
		detail = firstString(raw, "command", "file_path", "path", "pattern", "query", "url")
	}
	if detail != "" {
		if what != "" {
			what += ": " + detail
		} else {
			what = detail
		}
	}
	return clip(what, 200)
}
