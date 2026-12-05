# Adding an agent

An agent adapter teaches Unire how to run one coding-agent CLI: how to start it unattended, how to sign it in, and how to tell whether it is signed in. Adding one is a Go file plus a line in the sandbox image. The Agents page, the New session list and the memory step all pick it up from the adapter.

## 1. Put the CLI in the sandbox image

Add it to the `npm install -g ...` line (or an equivalent install step) in `docker/sandbox/Dockerfile`. Check `<cli> --version` works as the `node` user.

## 2. Read the CLI's own help

Run the real CLI's `--help` in the image and write down:

- the flag that runs **one prompt and exits** (headless / non-interactive),
- the flag that **approves everything** (Unire's sandbox is the safety boundary),
- how a **prompt that starts with a dash** is passed safely (`--` before it, or `--prompt=<text>`),
- the **sign-in command** that works in a terminal (prefer the one that prints a link and a code, so it works without a browser on the server),
- a **sign-in status** command, or the file a sign-in leaves behind,
- whether it can **resume a conversation by an id you choose**. If it can only resume "the latest", do not use that: sessions share one home folder, so "latest" could be another session's conversation. Return `ok=false` from `FollowUp` and Unire starts a fresh conversation that is told what happened.

## 3. Write `internal/agent/<name>.go`

```go
type myagent struct {
	Model string // the model the owner chose; empty means the CLI's own default
}

func init() { Register(myagent{}) }

func (myagent) Name() string            { return "myagent" }
func (myagent) MemoryFile() string      { return "MYAGENT.md" }
func (myagent) MemoryMode() MemoryMode  { return MemoryPrompt } // use MemoryFile only after verifying the CLI loads that file

func (myagent) Info() Info {
	return Info{
		ID: "myagent", Label: "My Agent", Description: "Who makes it. Which subscription it uses.",
		LoginHelp:  "What the owner will see in the terminal and what to do.",
		LoginArgv:  []string{"myagent", "login"},
		StatusArgv: []string{"myagent", "whoami"},
		LoggedIn:   func(out string, ok bool) bool { return ok && !strings.Contains(out, "not logged in") },
		Models:     []string{"model-a", "model-b"}, // names the CLI accepts, offered in the model picker
		Verified:   Verified{}, // fill in only what you have actually checked with a real account
	}
}

func (myagent) Hosts() []string { return []string{"api.example.com"} }

func (a myagent) WithModel(model string) Adapter { a.Model = model; return a }

func (a myagent) Command(prompt, mode, ref string) ([]string, error) { /* argv for hands-off and ask-first; add --model a.Model only when it is set */ }
func (myagent) FollowUp(prompt, mode, ref string) ([]string, bool)  { return nil, false }
```

**Models.** The owner can pick a model per message (a new chat or a reply). Unire hands it to the adapter through `WithModel` before it builds any command, so `Command`, `FollowUp`, `StreamCommand` and `StartLive` all read it from the adapter. Leave the argv exactly as it was when `Model` is empty: that is everyone who never picks one. List in `Models` a fallback set of names the CLI accepts; when the CLI can report its current models without running a turn (`ModelsArgv` and `ParseModels`, set `ModelsRequireLogin: true` if it needs sign-in first), Unire refreshes and caches that list in the background so new models appear automatically. The owner can still type another name, which Unire checks (`ValidateModel`: letters, digits, `.` `-` `:` `/`, 64 characters at most) before it reaches a command line.

`Verified` is shown to the owner. Leave a field `false` until you have run the real thing: `Unattended` after a real unattended session worked, `Status` after you saw the status command report both states, `Hosts` after you measured the hosts a real session contacts (the session log lists them as "connected to ..."). An agent whose sign-in check is not verified never blocks a launch.

## 4. Test

Add argv tests next to the others in `internal/agent/agents_test.go`: every mode, a dash-leading prompt, `FollowUp`, and each of them with and without a model. `TestAgentsAreCompleteAndSorted` checks the metadata and `TestUnverifiedAgentsSaySo` keeps you honest about `Verified`.

## What you get

The agent appears on the **Agents** page with its sign-in state and a **Sign in** button that runs `LoginArgv` in a terminal in the browser, shows in the **New session** list (with "not signed in" when known), gets project memory, and is covered by the network modes through `Hosts`.

## Not agents

- **Ollama** runs models; it is not an agent. It would be a model backend for an agent that can use one (Claude Code and Codex can), configured per agent. Not built yet.
- **Antigravity** is an agent now (`internal/agent/antigravity.go`). Its sign-in works in the terminal (Google link, then paste the code), and the login survives into unattended sessions: signed-in runs have read files and images, used every unire tool, been steered (Send and Send now), carried on their conversation in a reply, and committed and pushed. Still unconfirmed: which saved file the sign-in check should look for (Agents, Inspect lists them, without the run logs), and the hosts it needs in agent-only mode.

## Showing what the agent is doing (optional)

In plain mode an agent prints only its final answer, at the end. If its CLI can
print a stream of events instead (one JSON object per line), implement
`agent.Streamer` (`internal/agent/stream.go`): `StreamCommand` returns the
command that asks for the stream, and `ParseEvent` turns one line into a short
progress line (shown live in the conversation's Activity) and, on the last
event, the final answer. A line that is not part of the stream is passed
through unchanged, and if the stream has no final answer the last thing the
agent wrote is used, so a parser that misses something never hides the answer.
Claude Code, Antigravity and Grok do this today. Grok's reasoning is a
separate event, shown in the conversation's Thinking box rather than in the
reply.

## Usage limits (optional)

If the CLI reports how much of its usage limits is used, parse it into an
`agent.AgentUsage` and set `Event.Usage`; the chat pages then show what is left.
See [usage-limits.md](usage-limits.md).

## Updating an agent's version

Claude Code and Codex are pinned in `docker/sandbox/Dockerfile` (`CLAUDE_CODE_VERSION`, `CODEX_VERSION`), so a new upstream release never changes what a running install does. To update one: change the number, push, and look at the `sandbox-smoke` job in CI. It builds the image, checks the `unire` tool script, and runs the real CLIs signed out through `TestRealCLIs`, which fails if an agent no longer accepts the first message, reports its error and leaves by itself. Antigravity's installer has no version option, so it is whatever was latest when the image was built; the same job is what catches a change there.
