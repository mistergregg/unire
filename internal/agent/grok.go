package agent

import (
	"encoding/json"
	"fmt"
	"strings"
)

// grok is a Streamer: its event stream keeps reasoning out of the reply.
var _ Streamer = grok{}

// Grok is xAI's coding agent (Grok Build, the `grok` CLI). Its command line was
// read from the CLI's own --help (grok 1.0.100): -p/--single runs one prompt and
// exits, --always-approve skips every approval because Unire's container is the
// sandbox, and `login --device-code` signs in without a browser on the server.
// Unattended steering does not use --single. StartLive runs `grok agent stdio`
// and speaks the Agent Client Protocol (see grok_live.go). Ask-first and
// FollowUp stay one-shot.
type grok struct {
	Model string
}

func init() { Register(grok{}) }

func (grok) Name() string           { return "grok" }
func (grok) MemoryFile() string     { return "AGENTS.md" }
func (grok) MemoryMode() MemoryMode { return MemoryPrompt } // discovery outside a git repo is unverified

func (g grok) WithModel(model string) Adapter {
	g.Model = model
	return g
}

// grokStatusScript succeeds when the saved login holds a refresh token. It
// prints nothing, so no account detail leaves the sandbox.
const grokStatusScript = `grep -q '"refresh_token"' "$HOME/.grok/auth.json" 2>/dev/null`

// grokInspectScript lists the saved login file by name and size only (its
// contents name the account and hold tokens).
const grokInspectScript = `echo "Grok files (name, bytes):"; ls -l "$HOME/.grok/auth.json" 2>/dev/null | awk '{print "  auth.json  " $5}'; echo "API key variable set in this sandbox: $(env | grep -c '^XAI_API_KEY=')"`

// grokResetScript signs out with the CLI (which may need the network to revoke
// the session) and then removes the saved login file itself, so the sign-in
// check turns to "not signed in" even when the CLI could not reach the network.
const grokResetScript = `timeout 20 grok logout >/dev/null 2>&1; rm -f "$HOME/.grok/auth.json"; echo "Grok's saved sign-in was removed."`

func (grok) Info() Info {
	return Info{
		ID: "grok", Label: "Grok",
		Description: "xAI (Grok Build). Uses your SuperGrok or X Premium+ subscription.",
		LoginHelp:   "Open the link, sign in to your X or xAI account, and enter the one-time code it shows.",
		LoginArgv:   []string{"grok", "login", "--device-code"},
		// `grok whoami` signed in talks to the network and hangs in the status
		// sandbox (it has none), so the check looks for the saved login instead.
		// A sign-in was seen to leave ~/.grok/auth.json with a refresh token in it.
		StatusArgv:  []string{"sh", "-c", grokStatusScript},
		LoggedIn:    func(_ string, ok bool) bool { return ok },
		InspectArgv: []string{"sh", "-c", grokInspectScript},
		ResetArgv:   []string{"sh", "-c", grokResetScript},
		ResetHelp:   "Signs Grok out of the saved login.",
		// No names are kept here: the list always comes from the CLI itself, so a
		// new model shows up without a release. `grok models` needs no sign-in
		// and spends no tokens. Until the first answer the picker is empty and
		// the CLI's own default is used.
		Models:      []string{},
		ModelsArgv:  []string{"grok", "models"},
		ParseModels: ParseGrokModelsOutput,
		// The weekly limit /usage shows. `grok usage` does not print it.
		UsageArgv:  grokUsageArgv,
		ParseUsage: ParseGrokUsageOutput,
		Verified:   Verified{},
	}
}

// Hosts are the services a sign-in, `grok models` and the usage reading were
// seen to use: accounts.x.ai and auth.x.ai (sign-in) and cli-chat-proxy.grok.com
// (models, chat and the credits billing read). api.x.ai is the API-key route. A
// real session may need more, so
// agent-only mode may need an address allowed from the log.
func (grok) Hosts() []string {
	return []string{"cli-chat-proxy.grok.com", "accounts.x.ai", "auth.x.ai", "api.x.ai", "grok.com"}
}

func (g grok) Command(prompt, mode, ref string) ([]string, error) {
	// --no-auto-update: a sandbox has no business updating its own CLI.
	// --trust: the folder it starts in is the chat's own workspace; trusting it
	// lets grok read the add-on skills Unire puts in .claude/skills there
	// (workflow/skills.go), which it ignores in an untrusted folder.
	argv := []string{"grok", "--no-auto-update", "--trust"}
	if ref != "" {
		// --session-id stores the conversation under ref so FollowUp can resume
		// it by id, never "the latest" (sessions share one home folder).
		argv = append(argv, "--session-id", ref)
	}
	if g.Model != "" {
		argv = append(argv, "--model", g.Model)
	}
	switch mode {
	case HandsOff:
		argv = append(argv, "--always-approve")
		if prompt == "" {
			return argv, nil
		}
		// --single=<prompt> keeps a dash-leading prompt from being read as a flag.
		return append(argv, "--single="+prompt), nil
	case AskFirst:
		if prompt == "" {
			return argv, nil
		}
		return append(argv, "--", prompt), nil
	}
	return nil, fmt.Errorf("unknown mode %q", mode)
}

func (g grok) FollowUp(prompt, mode, ref string) ([]string, bool) {
	if ref == "" || prompt == "" || mode != HandsOff {
		return nil, false
	}
	argv := []string{"grok", "--no-auto-update", "--trust", "--always-approve"}
	if g.Model != "" {
		argv = append(argv, "--model", g.Model)
	}
	return append(argv, "--resume", ref, "--single="+prompt), true
}

// StreamCommand asks Grok for its event stream (one JSON object per line).
// Plain mode treats everything Grok prints as the reply, so its reasoning
// showed up as the message. The stream reports reasoning on its own, and
// that stays out of the answer.
func (g grok) StreamCommand(prompt, mode, ref string) ([]string, error) {
	argv, err := g.Command(prompt, mode, ref)
	if err != nil || mode != HandsOff || prompt == "" {
		return argv, err
	}
	// The last argument is --single=<prompt>.
	end := argv[len(argv)-1]
	out := append([]string{}, argv[:len(argv)-1]...)
	return append(out, "--output-format", "stream-json", end), nil
}

// ParseEvent reads Grok's stream-json (grok 1.0.100): system, user, assistant,
// thinking, tool_call, retry and result. Thinking is reasoning, not the reply.
// The result line is the whole reply. Any other event type is still part of
// the stream, so it is never printed as the reply.
func (grok) ParseEvent(line string) Event {
	m, ok := parseObject(line)
	if !ok {
		return Event{}
	}
	kind, _ := m["type"].(string)
	if kind == "" {
		return Event{}
	}
	sess, _ := m["session_id"].(string)
	ev := Event{Known: true, Conversation: sess}
	switch kind {
	case "system", "user":
		return ev
	case "thinking":
		switch m["subtype"] {
		case "delta":
			if t, _ := m["text"].(string); t != "" {
				ev.Think = t
				ev.Progress = "thinking"
			}
		case "completed":
			ev.ThinkDone = true
		}
		return ev
	case "assistant":
		msg, _ := m["message"].(map[string]any)
		blocks, _ := msg["content"].([]any)
		var said []string
		for _, b := range blocks {
			blk, _ := b.(map[string]any)
			if blk["type"] != "text" {
				continue
			}
			if t, _ := blk["text"].(string); t != "" {
				said = append(said, t)
			}
		}
		if len(said) > 0 {
			ev.Fragment = strings.Join(said, "")
			ev.Progress = "says: " + clip(ev.Fragment, 200)
		}
		return ev
	case "tool_call":
		ev.Progress, ev.Tools = grokToolEvent(m)
		return ev
	case "retry":
		ev.Progress = "retrying"
		return ev
	case "result":
		ev.Answer, _ = m["result"].(string)
		sub, _ := m["subtype"].(string)
		isErr, _ := m["is_error"].(bool)
		if isErr || (sub != "" && sub != "success") {
			detail := firstString(m, "error")
			if detail == "" {
				if errs, ok := m["errors"].([]any); ok && len(errs) > 0 {
					detail, _ = errs[0].(string)
				}
			}
			if detail == "" {
				detail = sub
			}
			ev.Progress = "agent error"
			if detail != "" {
				ev.Progress += ": " + clip(detail, 300)
			}
		}
		return ev
	default:
		return ev
	}
}

// grokToolEvent turns a tool_call event into a short progress line and a
// structured ToolEvent for loop detection. A finished call that succeeded
// emits no progress line (it was already shown when it started).
func grokToolEvent(m map[string]any) (string, []ToolEvent) {
	sub, _ := m["subtype"].(string)
	if sub != "started" && sub != "completed" {
		return "", nil
	}
	tc, _ := m["tool_call"].(map[string]any)
	name, detail, key, failed, errText := grokToolCall(tc)
	if name == "" && detail == "" {
		return "", nil
	}
	label := name
	if detail != "" {
		if label != "" {
			label += " "
		}
		label += clip(detail, 160)
	}
	mutates := name == "edit" || name == "write" || name == "patch" || name == "editToolCall" || name == "writeToolCall"
	te := ToolEvent{
		Key:     key,
		Label:   clip(label, 120),
		Done:    sub == "completed",
		Failed:  failed,
		Changed: sub == "completed" && mutates && !failed,
		Mutates: mutates,
	}
	if sub == "completed" && !failed {
		return "", []ToolEvent{te}
	}
	p := label
	if failed {
		p += " (failed"
		if errText != "" {
			p += ": " + clip(errText, 120)
		}
		p += ")"
	}
	return p, []ToolEvent{te}
}

// grokToolCall reads the one tool body inside a tool_call object.
func grokToolCall(tc map[string]any) (name, detail, key string, failed bool, errText string) {
	for k, v := range tc {
		if k == "startedAtMs" || k == "completedAtMs" {
			continue
		}
		body, _ := v.(map[string]any)
		if body == nil {
			continue
		}
		args, _ := body["args"].(map[string]any)
		switch k {
		case "shellToolCall":
			name = "shell"
			detail = firstString(args, "command", "description")
		case "readToolCall":
			name = "read"
			detail = firstString(args, "path")
		case "function":
			name = firstString(body, "name")
			if raw, _ := body["arguments"].(string); raw != "" {
				var parsed map[string]any
				if json.Unmarshal([]byte(raw), &parsed) == nil {
					detail = toolDetail(parsed)
				}
				key = name + "\x00" + raw
			}
		default:
			name = k
			detail = firstString(args, "command", "path", "query", "pattern")
		}
		if key == "" {
			key = name + "\x00" + marshalKey(args)
		}
		failed, errText = grokCallFailed(body)
		return
	}
	return "", "", "", false, ""
}

func grokCallFailed(body map[string]any) (bool, string) {
	res, _ := body["result"].(map[string]any)
	if res == nil {
		return false, ""
	}
	if e, ok := res["error"]; ok {
		switch v := e.(type) {
		case string:
			return true, v
		case map[string]any:
			return true, firstString(v, "errorMessage", "message", "error")
		default:
			return true, ""
		}
	}
	if f, ok := res["failure"].(map[string]any); ok {
		return true, firstString(f, "error", "errorMessage", "stderr")
	}
	if s, ok := res["spawnError"].(map[string]any); ok {
		return true, firstString(s, "error", "message")
	}
	return false, ""
}
