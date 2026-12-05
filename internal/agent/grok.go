package agent

import (
	"fmt"
	"strings"
)

// Grok is xAI's coding agent (Grok Build, the `grok` CLI). Its command line was
// read from the CLI's own --help (grok 1.0.100): -p/--single runs one prompt and
// exits, --always-approve skips every approval because Unire's container is the
// sandbox, and `login --device-code` signs in without a browser on the server.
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

func (grok) Info() Info {
	return Info{
		ID: "grok", Label: "Grok",
		Description: "xAI (Grok Build). Uses your SuperGrok or X Premium+ subscription.",
		LoginHelp:   "Open the link, sign in to your X or xAI account, and enter the one-time code it shows.",
		LoginArgv:   []string{"grok", "login", "--device-code"},
		// whoami exits non-zero and says "Not signed in" when signed out. What
		// it prints when signed in needs an account to see.
		StatusArgv: []string{"grok", "whoami"},
		LoggedIn: func(out string, ok bool) bool {
			o := strings.ToLower(out)
			return ok && strings.TrimSpace(o) != "" && !strings.Contains(o, "not signed in") && !strings.Contains(o, "not authenticated")
		},
		InspectArgv: []string{"grok", "whoami"},
		ResetArgv:   []string{"grok", "logout"},
		ResetHelp:   "Signs Grok out of the saved login.",
		// No names are kept here: the list always comes from the CLI itself, so a
		// new model shows up without a release. `grok models` needs no sign-in
		// and spends no tokens. Until the first answer the picker is empty and
		// the CLI's own default is used.
		Models:      []string{},
		ModelsArgv:  []string{"grok", "models"},
		ParseModels: ParseGrokModelsOutput,
		Verified:    Verified{},
	}
}

// Hosts are Grok's likely services (api.x.ai is the API). They have not been
// measured with a real session, so agent-only mode may need an address allowed
// from the log; sign-in hosts in particular are not known.
func (grok) Hosts() []string {
	return []string{"api.x.ai", "x.ai", "accounts.x.ai", "grok.com"}
}

func (g grok) Command(prompt, mode, ref string) ([]string, error) {
	// --no-auto-update: a sandbox has no business updating its own CLI.
	argv := []string{"grok", "--no-auto-update"}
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
	argv := []string{"grok", "--no-auto-update", "--always-approve"}
	if g.Model != "" {
		argv = append(argv, "--model", g.Model)
	}
	return append(argv, "--resume", ref, "--single="+prompt), true
}
