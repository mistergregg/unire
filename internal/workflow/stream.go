package workflow

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/mistergregg/unire/internal/agent"
)

// thinkPrefix marks one piece of reasoning in the activity log. The chat
// lifts these lines into the thinking box instead of showing them as steps
// or as the reply. Newlines in a piece are U+2028, and the line ends with
// U+001F so a trailing space survives the log's trim.
const thinkPrefix = "thinking-block:"

// A subagent (a second agent the main agent starts) gets its own window in the
// chat. Its log lines are "<prefix><tool call id>\t<text>"; the chat lifts them
// out of the steps, like the thinking lines.
const (
	subStartPrefix = "subagent-start:"
	subLinePrefix  = "subagent-line:"
	subDonePrefix  = "subagent-done:"
)

// eventParser turns one line of an agent's output into an event. A Streamer
// (an agent run once) and a LiveDriver (an agent that is steered) both are one.
type eventParser interface {
	ParseEvent(line string) agent.Event
}

// liveParser adapts a LiveDriver, whose method is called Line.
type liveParser struct{ d agent.LiveDriver }

func (p liveParser) ParseEvent(line string) agent.Event { return p.d.Line(line) }

// streamWriter reads an agent's event stream. Progress goes to the log as the
// agent works, and the final answer is written to out when the stream ends.
// A line that is not part of the stream is passed through as it is, so nothing
// the agent prints (an error, a sign-in prompt) is ever lost, and an agent whose
// stream is not understood at all behaves like one run in plain mode.
//
// For an agent that is steered (immediate), a turn's answer is written as soon
// as it arrives, because there can be several turns, and afterLine is called
// after every line (the live loop uses it to close the agent's input when the
// agent has finished).
type streamWriter struct {
	s        eventParser
	out, log io.Writer

	immediate bool
	onMessage func(id, state string)
	onUsage   func(*agent.AgentUsage)
	onConv    func(string)
	onModel   func(string)
	afterLine func()
	onLoop    func(string)
	// exitMarker starts a line that says the process has ended; onExit is called
	// when it is seen and the line is not shown.
	exitMarker string
	onExit     func()

	mu        sync.Mutex
	buf       []byte
	answer    string // the final answer, when the stream gave one
	answered  bool   // an answer was already written (immediate mode)
	last      string // the last thing the agent wrote, used if there was no final answer
	frag      string // a reply that arrived in pieces, used if there is nothing better
	fragStep  int
	progress  string          // the last progress line, so a repeat is not shown twice
	thinkGap  bool            // the next piece of reasoning starts a new paragraph
	subs      map[string]bool // subagents started and not yet finished
	loop      loopDetector
	looped    bool
	loopFired bool
}

// ResetLoop clears the loop detector (for example when the owner steers the
// agent).
func (w *streamWriter) ResetLoop() {
	w.mu.Lock()
	w.loop.reset()
	w.looped = false
	w.loopFired = false
	w.mu.Unlock()
}

func (w *streamWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	w.buf = append(w.buf, p...)
	var lines []string
	for {
		i := bytes.IndexByte(w.buf, '\n')
		if i < 0 {
			break
		}
		lines = append(lines, string(w.buf[:i]))
		w.buf = w.buf[i+1:]
	}
	w.mu.Unlock()
	for _, l := range lines {
		w.line(l)
		if w.afterLine != nil {
			w.afterLine()
		}
	}
	return len(p), nil
}

func (w *streamWriter) line(l string) {
	l = strings.TrimRight(l, "\r")
	if strings.TrimSpace(l) == "" {
		return
	}
	if w.exitMarker != "" && strings.HasPrefix(l, w.exitMarker) {
		if w.onExit != nil {
			w.onExit()
		}
		return
	}
	ev := w.s.ParseEvent(l)
	if ev.Conversation != "" && w.onConv != nil {
		w.onConv(ev.Conversation)
	}
	var loopReason string
	w.mu.Lock()
	if !ev.Known {
		fmt.Fprintln(w.out, l)
		w.mu.Unlock()
		return
	}
	for _, st := range ev.SubStarts {
		if w.subs == nil {
			w.subs = map[string]bool{}
		}
		w.subs[st.ID] = true
		fmt.Fprintln(w.log, subStartPrefix+st.ID+"\t"+st.Label)
	}
	for _, id := range ev.SubDone {
		if w.subs[id] {
			delete(w.subs, id)
			fmt.Fprintln(w.log, subDonePrefix+id+"\t")
		}
	}
	if ev.Sub != "" {
		// Inside a subagent: its steps go to its window, and what it says is not
		// the main agent's reply.
		if ev.Progress != "" {
			fmt.Fprintln(w.log, subLinePrefix+ev.Sub+"\t"+ev.Progress)
		}
		w.mu.Unlock()
		return
	}
	if ev.Progress != "" && ev.Progress != w.progress {
		fmt.Fprintln(w.log, ev.Progress)
		w.progress = ev.Progress
	}
	if !w.looped {
		for _, te := range ev.Tools {
			if reason := w.loop.record(te); reason != "" {
				w.looped = true
				if !w.loopFired {
					w.loopFired = true
					loopReason = reason
				}
				break
			}
		}
	}
	if ev.Think != "" {
		chunk := ev.Think
		if w.thinkGap && !strings.HasPrefix(chunk, "\n") {
			chunk = "\n\n" + chunk
		}
		w.thinkGap = false
		writeThink(w.log, chunk)
	}
	if ev.ThinkDone {
		w.thinkGap = true
	}
	if w.onMessage != nil {
		for _, m := range ev.Msgs {
			w.onMessage(m.ID, m.State)
		}
	}
	if ev.Model != "" && w.onModel != nil {
		w.onModel(ev.Model)
	}
	if ev.Usage != nil && w.onUsage != nil {
		w.onUsage(ev.Usage)
	}
	if ev.Text != "" {
		w.last = ev.Text
	}
	if ev.Fragment != "" {
		if ev.Step != w.fragStep {
			w.frag, w.fragStep = "", ev.Step
		}
		w.frag += ev.Fragment
	}
	if ev.Answer != "" {
		if w.immediate {
			if w.answered {
				fmt.Fprintln(w.out) // a blank line between one turn's answer and the next
			}
			fmt.Fprintln(w.out, ev.Answer)
			w.answered = true
			w.last, w.frag = "", ""
		} else {
			w.answer = ev.Answer
		}
	}
	w.mu.Unlock()
	if loopReason != "" && w.onLoop != nil {
		w.onLoop(loopReason)
	}
}

// writeThink records one piece of reasoning for the thinking box.
func writeThink(w io.Writer, chunk string) {
	if chunk == "" || w == nil {
		return
	}
	chunk = strings.ReplaceAll(chunk, "\r\n", "\n")
	chunk = strings.ReplaceAll(chunk, "\r", "\n")
	flat := strings.ReplaceAll(chunk, "\n", "\u2028")
	const max = 3500
	for len(flat) > 0 {
		n := len(flat)
		if n > max {
			n = max
			for n > 0 && !utf8.RuneStart(flat[n]) {
				n--
			}
			if n == 0 {
				n = 1
			}
		}
		fmt.Fprintln(w, thinkPrefix+flat[:n]+"\x1f")
		flat = flat[n:]
	}
}

// Close writes what is left: the final answer.
func (w *streamWriter) Close() {
	w.mu.Lock()
	rest := string(w.buf)
	w.buf = nil
	w.mu.Unlock()
	if rest != "" {
		w.line(rest)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	final := w.answer
	if final == "" {
		final = w.last
	}
	if final == "" {
		final = w.frag
	}
	if final != "" && !(w.immediate && w.answered && w.answer == "") {
		fmt.Fprintln(w.out, final)
	}
}
