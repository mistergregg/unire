# Kennel

Self-hosted control panel for AI coding agents: isolated sandboxes, shared memory, live preview. (Formerly Unire: see [moving from Unire](docs/deploy.md#moving-from-unire).)

> **Status:** an early working version. Claude Code is tested with real sessions; Codex and Antigravity CLI are in but not yet tested with a real signed-in session. See [SPEC.md](SPEC.md) for the plan and what is still to build.

## What it does

- Start a coding task from a browser and run it in its own disposable sandbox.
- Use the agent CLI you choose (Claude Code, Codex, Antigravity CLI, and others via adapters), with your own subscriptions.
- Work on multiple repos at once, from any git server (Gitea, GitHub, GitLab, plain git, and more via plugins).
- Remember what was done and carry it across agents and sessions.
- Show a live preview of the app or site being built, with pluggable preview types.
- Hand results back as git branches and pull requests.
- Later: remote workers on your other servers.

## Dashboard

```bash
go build -o bin/kennel ./cmd/kennel
docker build -t kennel-sandbox docker/sandbox
./bin/kennel serve            # http://127.0.0.1:8080, data in ./data
```

1. Open the page and set the owner password (first run only).
2. **Git servers:** add Gitea, Forgejo, GitHub or GitLab with an access token. Tokens are encrypted and can never be viewed again.
3. **Agents:** press Sign in on Claude Code, Codex or Antigravity CLI. A terminal opens in the browser running that agent's own login, so sessions use your subscription. Each agent can be given a default model there, used by any chat that does not pick one, and **Refresh models** asks the signed-in CLIs what they offer now. Another agent is one file: see [docs/adding-an-agent.md](docs/adding-an-agent.md).
4. **Sessions, New session:** search your repos, pick one or several, write what the agent should do, and launch. Watch the log live; each repo gets an `agent/<agent>/<task>` branch pushed when the agent finishes.
5. **Models:** next to the agent, pick the model for the message: **Default model**, one the agent offers, or **Other…** to type a name. **Default model** is the one saved for that agent on the Agents page, and the agent's own choice when none is saved; the picker names it when there is one. A reply keeps the last turn's model while the agent stays the same, and starts from the new agent's default when you switch; replies Kennel starts itself (fixing failed checks) keep it too. The chat shows the model next to the agent's name on each turn where one was chosen.
6. **Usage left:** a strip above the message box shows how much of each agent's usage limits is left (5-hour, 7-day, 30-day windows, as each CLI reports them; Antigravity per model group), with the details and reset times on hover or tap. See [docs/usage-limits.md](docs/usage-limits.md).

Needs Docker on the machine running `kennel serve`. Only unattended sessions exist so far.

To run it as a container (for example on Unraid) see [docs/deploy.md](docs/deploy.md). Sandboxes can reach the internet but, by default, not your private network; see [docs/network.md](docs/network.md). Kennel remembers what earlier sessions learned about your repos and gives it to every new session, whichever agent runs it; see [docs/memory.md](docs/memory.md).

## Command line launcher

Needs Go, Docker, and an agent login stored in a Docker volume (see `experiments/m0-credentials/`).

```bash
docker build -t kennel-sandbox docker/sandbox
go build -o bin/kennel ./cmd/kennel
./bin/kennel run --repo <git-url-or-local-path>#main --repo <another> \
  --task "add login page" --creds <login-volume> --prompt "Add a login page"
```

Each repo is cloned into its own disposable container on a branch `agent/<agent>/<task>`; the result is pushed to that branch. Set `KENNEL_GIT_TOKEN` for HTTPS remotes that need a token. The token is only used for clone and push and is never given to the agent.

## License

Kennel is licensed under the [GNU AGPL v3.0](LICENSE). Commercial licensing is available from the project owner.

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md). Contributions require agreeing to a contributor license agreement.
