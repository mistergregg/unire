# Tools an agent can use

A tool is something an agent can ask Unire to do during a session. Inside the
sandbox the agent runs a shell command:

```
unire name "Fix the login redirect"
```

The `unire` command (in the sandbox image, `docker/sandbox/unire`) only writes
the request to a file under `/workspace/.unire-tools/`. When the run ends,
Unire reads the file and decides what to do. The agent never talks to Unire
directly, so a request is a suggestion: Unire checks it, and ignores a tool the
session was not given. It works the same for every agent, because every agent
can run a shell command.

Which tools a session gets depends on the situation (`internal/tools`):

| Situation | Tools |
|---|---|
| First message of a conversation | `name`, `ask`, `pr`, `pr-body`, `share`, `branches`, `repo`, `memory` (with memory on), `parent` (if it follows a parent chat), and any tool an add-on adds (see below) |
| A reply in a conversation | `ask`, `pr`, `pr-body`, `share` (the conversation keeps its name) |
| A reply, in a conversation with a pull request | `ask`, `pr`, `pr-body`, `share`, `pr-status`, `pr-logs`, `pr-comments`, `pr-reply`, `pr-close`, `pr-reopen` |

## `name`

Gives the conversation a short title based on what the task is. It is answered
live while the agent runs, so the chat's title in the sidebar and header updates
immediately. If the agent does not use `name`, Unire automatically derives a title
from the agent's pull request title, commit message, or summary. Only the title
changes; the branch was named when the session started and keeps its name. The last
request wins and is cleaned up (one line, at most 80 characters) before it is shown.

## `share`

`unire share <file>` puts a file in the chat so you can read it where you
already are: a plan, a report, notes or a screenshot. The sandbox is not
somewhere you can open files, so without this the agent can only summarise
them.

When the turn ends, each shared file appears under the reply as a card. Open
it to read it (markdown is rendered, other text is shown as written, images
are shown as images); **Copy** and **Download** are on the card. Limits: text
files up to 200 KB and images (png, jpg, gif, webp) up to 1 MB, at most 10 per
turn. The sandbox command copies the file at once, so changing it afterwards
changes nothing, and Unire checks the copies again before showing them (a
binary file, a wrong type or a bad image is dropped). Agents are told to keep
shared files outside the repo, for example in `/tmp`, so they are not
committed.

## Pull requests

Unire opens pull requests only when you say so, and follows them afterwards. By default it asks each time; with **Settings, Pull requests, Open pull requests without asking** turned on, it opens them as soon as the agent is done (see below).

- When a turn pushes a branch, the chat asks "Open a pull request for this repo?"
  with the title (editable) and a description made from the agent's final answer.
  **Open pull request** creates it on the repo's git server (GitHub, GitLab,
  Gitea and Forgejo are supported) with the token you saved for that server;
  **Not now** hides the question in this browser (a button keeps it one click
  away); **Dismiss** hides it everywhere unless a later turn pushes new changes
  to that branch. Stale branches (deleted, renamed, or with nothing left to
  merge) are dropped automatically. The agent never has the token.
- Each pull request is shown in the chat with its state (open, merged, closed),
  its checks and its comments, refreshed every 30 seconds while you look. A
  failing check or a comment offers a button that sends it to the agent as a
  reply; the agent pushes to the same branch, so the pull request updates.
- **Without asking** (off by default): when a turn pushes a branch and the agent
  asked for a pull request with `unire pr`, Unire opens it when the turn's work is
  pushed, with the agent's title and description, and says so in the activity
  (`opened pull request #N`). A turn whose agent did not run `unire pr` is still
  offered to you, and so is a branch an earlier turn pushed. The agent is told
  that its pull request will be opened for it, so it only asks when the work is
  ready for review. It still never has the token.

### `pr`

`unire pr "<title>"` suggests the title Unire offers when it asks (or opens the
pull request with, when it opens them without asking). The agent cannot open the
pull request itself; the last suggestion wins.

Once a pull request is open, a later turn writes a title and description with
`pr` and `pr-body` for any new branch it pushed (such as a stacked pull request),
or a new title and description for the open pull request if the turn changes
what it does. A small fix (a failing check, a review nit) writes neither, so
the open pull request keeps its text; the chat still offers to update it if you
want.

### `pr-body`

`unire pr-body <<'EOF' ... EOF` gives the pull request description (markdown,
several lines, so it is piped in). It is meant for the reviewer: what changed,
why, how it was checked. Without one, Unire uses the end of the agent's final
answer. You can edit both the title and the description before opening.

### `pr-close`, `pr-reopen`

When you ask the agent to close the pull request, it runs `unire pr-close`
(`unire pr-reopen` opens it again). Unire closes it on the git server; nothing is
merged or deleted, so the agent has no reason to revert its commits to get the same
effect. With several pull requests, it names one: `unire pr-close "owner/repo#12"`.
The agent cannot merge. You can do the same with the **Close pull request** and
**Reopen pull request** buttons on the card.

### Several pull requests, several branches

- **One branch, more than one target.** On a pull request card, **Open another
  into…** opens a pull request from the same branch into a different branch (a
  release branch, say). The first card also has an **Into branch** box.
- **The same change on other branches.** The agent makes a branch named after its own
  with a suffix, starting from the target (`git checkout -b <branch>-release
  origin/release/1.2`), applies the change (`git cherry-pick`), and commits. When it
  finishes, Unire pushes every branch named like that (the agent cannot push) and
  offers a pull request for each, into the branch it started from. Unire remembers
  that branch in the repo's git config (`branch.<name>.unire-base`), because pushing
  replaces the upstream.
- **Several repos** already work: each repo the chat pushed has its own card.

### `pr-logs`

`unire pr-logs` shows why the failing checks of the pull request failed: which checks, the failed step, the error lines and the end of the log. Only Unire holds the token that can read a git server's job logs, so the agent asks Unire (it cannot sign in to the job page itself). Logs come from GitHub (job and workflow run logs; the token needs Actions read-only) and GitLab (job traces); Gitea and Forgejo give none through their API, so the agent is pointed at the check's link.

### Fixing failing checks by itself

When a pull request a chat opened has checks that have finished and failed, Unire starts a turn in that chat on its own: it reads why from the CI log and tells the agent (the same text the pr-logs tool shows), and the agent fixes the cause and pushes to the same branch, which updates the pull request. The turn's message starts "Unire is starting this turn by itself" and says which try it is, so it is never a surprise.

- It waits until every check has finished (the logs would be incomplete otherwise), only starts when the chat is idle and its last turn finished normally, and never tries the same commit twice.
- It stops after **4 tries per pull request**, so a failure the agent cannot fix (a missing secret, a service that is down) does not loop. The agent is told to say so plainly in that case. When you reply in the conversation yourself, the count starts over. Once the tries are used up, the pull request card shows **Reset auto-fix and try again**, which gives the tries back and starts a fix on the current commit right away.
- It is **on by default** for each chat and can be turned off with **Fix failing checks automatically** above the pull request cards. **Ask the agent to fix the checks** on a card does the same once, whenever you press it, with the log included.
- It looks every minute, so a fix starts within a minute or two of the checks finishing.

### `pr-status`, `pr-comments`, `pr-reply`

Once a conversation has an open pull request, its replies also get these tools,
which Unire answers while the agent runs (the sandbox script writes the request
as `@call <tool>` in the same folder questions use, and waits for the answer):

```
unire pr-status                      # the pull request, each check, and the actions (workflow runs); after a merge, the actions on the branch it landed on too
unire pr-comments                    # reviews and comments, with file and line
unire pr-reply "added the test"      # a comment on the pull request
```

`pr-reply` posts publicly, signed "Posted by an agent through Unire". With more
than one open pull request start the comment with `owner/repo#12: `. Unire checks
the conversation owns the pull request, so an agent cannot touch any other.

## Adding a tool

1. Add a `Tool` in `internal/tools/tools.go` (its name, and the line that tells
   the agent how and when to use it) and add it to the set for the situations
   that should have it.
2. Read its request file after the run in `internal/workflow/run.go` and return
   the result.
3. Apply it in `internal/sessions/manager.go`.

Later tools could share a preview link or add a repo.

## `ask`

Lets the agent put a question to you and wait for the answer, for a decision
only you can make.

```
unire ask "Which database should I use?"
```

The question appears in the conversation as a card with an answer box, and the
agent carries on once you answer. Agents stop a command that runs too long, so
`unire ask` waits in rounds of 90 seconds; if you have not answered, it tells
the agent to run `unire wait <number>` to keep waiting, or to go on with its
best judgment. After 30 minutes without an answer Unire tells the agent to go on
without one. The agent sees your answer, so do not paste passwords or tokens
into it.

### `memory`

## Tools an add-on adds

An add-on can give agents commands of its own (`"tools"` in its `addon.json`, see [addon-settings.md](addon-settings.md)). While the add-on is on and the service that implements a tool is wanted, every agent in every chat (a reply too) is told the command with the usage text the add-on wrote. Unire answers a call live by handing it to that service and returning the text it answers with; the sandbox never talks to the service. A tool that no add-on gives is answered with "This tool is not available in this conversation." The names Unire uses itself (`pr`, `share`, `memory`, ...) cannot be taken by an add-on.

`unire memory "<words>"` searches the notes of earlier sessions on this chat's repos; `unire memory <id>` reads one in full. Unire answers it live. See [memory.md](memory.md).

## Which repos a chat uses

- **Leave the repos empty.** If you choose none, Unire picks them from your message
  (`internal/repopick`, plain text matching, no model call): the repos whose names you
  wrote ("echotalk mobile", "EchoTalkMobile" and `echotalk-mobile` all match), and
  those usually used together with them (two or more past chats, at least half of the
  time). Words that fit several repos ("echotalk" for the mobile and the backend) are
  only suggested, and so are generic words ("app"). At most four are picked, the
  activity says why ("picked repo X: you wrote … ", "usually used with Y"), and if it
  cannot tell it says so and offers the closest names. Repos you choose yourself are
  used exactly as chosen.
- **Suggestions while you write.** The New chat form shows what it would use, and
  near misses as buttons.
- **Replies.** A repo you mention in a reply, or that is usually used with the
  chat's repos, joins the conversation.
- **The agent can ask for one: `unire repo "<name or words>"`.** Every word must
  appear in a repo's name or description; several matches come back as a list to
  choose from. The repo is cloned into the running sandbox on the chat's branch,
  committed and pushed with the others, and kept for replies. If your own words in the
  chat already point to it, it is added at once; otherwise you are asked first (a
  card, like any question). A session has at most 10 repos.

### `repo`

`unire repo "<name or words>"` brings another of the owner's repos into the session. See "Which repos a chat uses" above.

### `parent`

In a chat that follows a parent chat, `unire parent` shows where the parent stands now. See [linking-chats.md](linking-chats.md).

## Checking tools in the sandbox

Separate from the `unire` tools above, the sandbox image carries programs an agent can run to check its work. The agent is told about them in its prompt (`checkingTools` in `internal/tools`). Add-ons turned on in Settings bring more tools, and a skill each that the agent opens when it needs it: see [addons.md](addons.md).

| Command | What it does |
|---|---|
| `unire-diff [path]` | Self-review before `unire pr`: diff stat against the base branch, untracked and uncommitted files, then checks added lines for conflict markers and secret-like text (exit 1, values never printed), and changed files for scratch files (`.orig`, `.swp`, `~`) and `gofmt -l` (warnings only). Ends with PASS, WARN or FAIL. |
| `unire-shot <url> [out.png] [WxH]` | Screenshot of a page served inside the sandbox (headless Chromium). Only `localhost`, `127.0.0.1` and `file:///` are accepted, and the browser cannot resolve any other name. |
| `unire-lsp refs\|def\|symbols` | References, definition and symbol list from a language server: those the sandbox image installs, and any an add-on lists in `~/.config/unire/lsp.d/*.json` (see [addon-settings.md](addon-settings.md)); a server that needs time to load a project is waited for. |
| `go`, `golangci-lint`, `gosec`, `semgrep` | Build, lint and scan. `semgrep` needs rules in a local file because the sandbox cannot reach its rule registry. |

All versions are pinned in `docker/sandbox/Dockerfile`, and the `sandbox-smoke` CI job runs each one.

## Keep what works

Every agent is also given one working rule (`keepWhatWorks` in `internal/tools`): fix what it was asked about without taking away anything that works. Removing or changing a feature, setting, option or behaviour is not a fix unless the owner asked for it. If every fix it can find would take something away, it asks first (`unire ask`) and says what would be lost; before it finishes it reads its diff for anything deleted besides the fix; and any change to existing behaviour is stated plainly in its reply and pull request description. It was added after an agent "fixed" messages showing above the pinned chat title by removing the pinning.

### One conversation, one branch, one pull request

A conversation works on one branch. A reply continues it, whichever agent answers (a different agent used to get a branch of its own, which produced a second pull request repeating the first one's changes). Commits pushed by a later turn therefore update the same pull request on their own.

What can go stale is its **title and description**. The text offered for a pull request is always written from the turn that pushed the branch (that turn's `unire pr`/`unire pr-body`, else the end of its answer), never from an earlier turn. When a later turn pushes to a branch that already has a pull request, its card shows **Later work was added to this branch. Update the title and description to match?** with the new text for you to edit and apply. Nothing changes until you press the button.
