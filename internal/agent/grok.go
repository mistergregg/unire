package agent

import (
	"fmt"
)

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
		Verified:    Verified{},
	}
}

// Hosts are the services a sign-in and `grok models` were seen to use:
// accounts.x.ai and auth.x.ai (sign-in) and cli-chat-proxy.grok.com (models and
// chat). api.x.ai is the API-key route. A real session may need more, so
// agent-only mode may need an address allowed from the log.
func (grok) Hosts() []string {
	return []string{"cli-chat-proxy.grok.com", "accounts.x.ai", "auth.x.ai", "api.x.ai", "grok.com"}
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
