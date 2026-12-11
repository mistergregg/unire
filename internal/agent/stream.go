package agent

import (
	"encoding/json"
	"strings"
)

// Streamer is implemented by agents that can report what they are doing while
// they work. In plain mode an agent prints only its final answer, at the end, so
// the owner sees nothing for minutes. A streaming agent prints one JSON event
// per line; ParseEvent turns each into a short progress line for the log, and
// finds the final answer.
type Streamer interface {
	// StreamCommand is Command, asking for the JSON event stream. Only used for
	// unattended runs with a prompt.
	StreamCommand(prompt, mode, ref string) ([]string, error)
	// ParseEvent reads one line of the stream.
	ParseEvent(line string) Event
}

// Event is what one line of an agent's stream means.
type Event struct {
	Known    bool   // a recognised event; false means the line is not part of the stream
	Progress string // a short line about what the agent is doing, or ""
	Text     string // text the agent wrote (the answer so far, or something it said on the way)
	Answer   string // the final answer, on the last event
	// Fragment is a piece of a reply that arrives in parts; Step says which reply
	// (it is the step number), so a new Step starts a new reply.
	Fragment string
	Step     int
	// Think is a piece of the agent's reasoning. It is shown in the thinking
	// box, never as the reply. ThinkDone means that block of reasoning ended,
	// so the next piece starts a new paragraph.
	Think     string
	ThinkDone bool
	// Msgs report what happened to messages the owner sent (live agents only).
	Msgs []MsgState
	// Usage carries the latest usage limits reading if this event reported one.
	Usage *AgentUsage
	// Conversation carries the agent's own conversation id when reported on a stream event.
	Conversation string
	// Model is the model the agent says it is running, when its stream reports it.
	Model string
	// Sub is set when the event comes from inside a subagent (a second agent the
	// main agent started): it is the id of the tool call that started it. Such an
	// event is shown in that agent's own window, never as the main agent's reply.
	Sub string
	// SubStarts are subagents the main agent started in this event, and SubDone
	// the tool calls whose results came back (the writer matches them to starts).
	SubStarts []SubStart
	SubDone   []string
	// Tools describes discrete tool or command steps reported in this event.
	Tools []ToolEvent
}

// ToolEvent describes a discrete tool or command step in an agent's stream,
// used to detect when an agent gets stuck repeating the same action.
type ToolEvent struct {
	Key     string // stable identity of the action (e.g. command or tool + inputs)
	Label   string // short human-readable summary for error messages
	Done    bool   // true when the step finished
	Failed  bool   // true when the finished step failed
	Changed bool   // true when the step modified files (resets loop tracking)
	Mutates bool   // true when a started step modifies files if it succeeds
}

// SubStart names a subagent: ID is its tool call, Label says what it was asked to do.
type SubStart struct{ ID, Label string }

func marshalKey(v any) string {
	if v == nil {
		return ""
	}
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}

// clip makes s a single short line.
func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

// firstString returns the first of the keys that holds a non-empty string.
func firstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

func parseObject(line string) (map[string]any, bool) {
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, "{") {
		return nil, false
	}
	var m map[string]any
	if json.Unmarshal([]byte(line), &m) != nil {
		return nil, false
	}
	return m, true
}
