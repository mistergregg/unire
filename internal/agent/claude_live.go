package agent

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"sync"
)

// Steering Claude Code. `claude -p --input-format stream-json` stays open and
// reads one JSON message per line. A message sent while it works is read at its
// next step (priority "next", the default); with priority "now" and a human
// origin it moves background work aside and reads the message in the same turn,
// or interrupts the turn if it cannot. It reports each message's lifecycle
// ("queued", "started", "cancelled"). Documented at
// code.claude.com/docs/en/agent-sdk/streaming-vs-single-mode.

// StartLive implements Live.
func (c claude) StartLive(o LiveOptions) ([]string, LiveDriver, error) {
	if o.Mode != HandsOff {
		return nil, nil, errNotUnattended
	}
	argv := []string{"claude", "-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose", "--dangerously-skip-permissions"}
	if c.Model != "" {
		argv = append(argv, "--model", c.Model)
	}
	conv := o.Ref
	switch {
	case o.Resume != "":
		// Carry on the agent's own saved conversation: it remembers everything that was
		// said and done in it (Claude Code compacts a long one by itself).
		argv = append(argv, "--resume", o.Resume)
		conv = o.Resume
	case o.Ref != "":
		argv = append(argv, "--session-id", o.Ref)
	}
	return argv, &claudeLive{c: c, conv: conv, state: map[string]string{}, owner: map[string]string{}, reported: map[string]bool{}}, nil
}

type claudeLive struct {
	c    claude
	conv string // the conversation (session id) this process works in, to carry it on later

	writeMu sync.Mutex // one message at a time on stdin
	in      io.Writer

	mu         sync.Mutex
	state      map[string]string // message uuid -> sent, queued, started, cancelled, done
	owner      map[string]string // message uuid -> the owner's id for it ("" for the first prompt)
	sawResult  bool              // a turn has ended since the last one began
	background int               // background tasks (agents, shells) still running
	reported   map[string]bool   // tasks Claude reports in a turn of its own when they finish
	wake       int               // such tasks that finished and are not yet reported
	covered    int               // of those, how many had finished when the current turn began
}

func newUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func (d *claudeLive) write(text string, now bool, ownerID string) error {
	id := newUUID()
	m := map[string]any{
		"type":               "user",
		"message":            map[string]any{"role": "user", "content": text},
		"parent_tool_use_id": nil,
		"uuid":               id,
	}
	if now {
		m["priority"] = "now"
		m["origin"] = map[string]any{"kind": "human"}
	}
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	d.mu.Lock()
	d.state[id], d.owner[id] = "sent", ownerID
	d.mu.Unlock()
	d.writeMu.Lock()
	defer d.writeMu.Unlock()
	_, err = d.in.Write(append(b, '\n'))
	return err
}

func (d *claudeLive) Begin(in io.Writer, prompt string) error {
	d.in = in
	return d.write(prompt, false, "")
}

func (d *claudeLive) Send(s Steer) error { return d.write(s.Text, s.Now, s.ID) }

func (d *claudeLive) Line(line string) Event {
	m, ok := parseObject(line)
	if !ok {
		return d.c.ParseEvent(line)
	}
	if sid, _ := m["session_id"].(string); sid != "" {
		d.mu.Lock()
		if d.conv == "" {
			d.conv = sid
		}
		d.mu.Unlock()
	}
	switch m["type"] {
	case "command_lifecycle":
		id, _ := m["command_uuid"].(string)
		st, _ := m["state"].(string)
		d.mu.Lock()
		defer d.mu.Unlock()
		if _, mine := d.state[id]; !mine {
			return Event{Known: true}
		}
		d.state[id] = st
		if st == "started" {
			d.sawResult = false // a turn is beginning
		}
		ev := Event{Known: true}
		if owner := d.owner[id]; owner != "" {
			switch st {
			case "queued":
				ev.Msgs = []MsgState{{ID: owner, State: MsgQueued}}
			case "cancelled":
				ev.Msgs = []MsgState{{ID: owner, State: MsgCancelled}}
			default: // started, or anything that means it was taken
				ev.Msgs = []MsgState{{ID: owner, State: MsgDelivered}}
			}
		}
		return ev
	case "system":
		// A background task (an agent started with run_in_background, say) keeps
		// working after the turn that started it has ended. When it finishes,
		// Claude starts a turn of its own to report what it found. Until then the
		// run is not over: ending it would kill the task and lose its result.
		switch m["subtype"] {
		case "background_tasks_changed":
			tasks, _ := m["tasks"].([]any)
			d.mu.Lock()
			d.background = len(tasks)
			d.mu.Unlock()
		case "task_started":
			// Only a task the agent itself sent to the background is reported in a
			// turn of its own. A foreground subagent, or a command a subagent runs,
			// also sends task_notification when it ends, but no turn follows it:
			// waiting for one would keep the run open for ever.
			id, _ := m["task_id"].(string)
			bg, _ := m["is_backgrounded"].(bool)
			sub, _ := m["owned_by_subagent"].(bool)
			if id != "" && bg && !sub {
				d.mu.Lock()
				d.reported[id] = true
				d.mu.Unlock()
			}
		case "init":
			// A turn begins: it is given every notification that has arrived.
			d.mu.Lock()
			d.covered = d.wake
			d.mu.Unlock()
		case "task_notification":
			id, _ := m["task_id"].(string)
			d.mu.Lock()
			if d.reported[id] {
				delete(d.reported, id)
				d.wake++
			}
			d.mu.Unlock()
		}
	case "result":
		d.mu.Lock()
		d.sawResult = true
		// The turn that ended reported what had finished when it began; a turn
		// Claude started just for a report covers at least that one.
		n := d.covered
		if o, _ := m["origin"].(map[string]any); o != nil && o["kind"] == "task-notification" && n == 0 {
			n = 1
		}
		d.wake = max(d.wake-n, 0)
		d.covered = 0
		d.mu.Unlock()
	}
	return d.c.ParseEvent(line)
}

// Done: a turn has ended, every message has been taken (or dropped), and no
// background task is still working or waiting to be reported.
func (d *claudeLive) Done() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.sawResult || d.background > 0 || d.wake > 0 {
		return false
	}
	for _, st := range d.state {
		if st == "sent" || st == "queued" {
			return false
		}
	}
	return true
}

func (d *claudeLive) Resume() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.conv
}
func (d *claudeLive) Pending() []Steer { return nil }

// Promote interrupts the turn that is running. Claude keeps the messages that
// are waiting and starts them straight after (its interrupt receipt lists them).
func (d *claudeLive) Promote(string) error {
	b, _ := json.Marshal(map[string]any{
		"type": "control_request", "request_id": "unire-" + newUUID(),
		"request": map[string]any{"subtype": "interrupt"},
	})
	d.writeMu.Lock()
	defer d.writeMu.Unlock()
	_, err := d.in.Write(append(b, '\n'))
	return err
}
