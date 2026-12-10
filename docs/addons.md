# Add-ons

Settings, **Add-ons** turns on extra tool sets for the sandbox. Add-ons are independent: tick any mix and chats get all of them together.

An add-on can give two things: **tools** in the sandbox (its `install.sh`, run when the image is built), and a **skill** for the agent (its `SKILL.md`), which the agent opens by itself when the work needs it. A folder with only a `SKILL.md` is a skill-only add-on: it needs no image build.

Add-ons come from **sources**, repos of add-ons (below). Every install has the default source, [mistergregg/unire-addons](https://github.com/mistergregg/unire-addons), whose README lists its add-ons; you can add more sources next to it.

Upgrading from a version that had some add-ons built in: the default source is downloaded when Unire starts, the add-ons that were on come back on, and the image already built for them is used again (the files are the same, so nothing is rebuilt).

## Which agents an add-on is for

An add-on that is on is for every agent: each one finds its skill and is given its tools. Under a ticked add-on, **Used by** lists the agents (Claude Code, Codex, Antigravity, Grok, Ollama, ...); untick some to give the add-on only to the rest, for example web search only to the agents that have none of their own. Save keeps the choice with the tick boxes. At least one agent must stay ticked (untick the add-on instead). A chat uses the agent it runs with, so changing the agent of a reply changes what it is given. The sandbox image is shared, so the tools an add-on installs are in every sandbox; this only decides who is told about it. The choice is the setting `addons_agents` (`PUT /api/addons` with `"agents": {"<add-on id>": ["<agent id>", ...]}`; leaving `agents` out keeps it as it is).

## How it works

- **One image, built on your server.** Unire writes a Dockerfile `FROM` the sandbox image with an install step for each add-on that is on (`addons.Dockerfile`), and runs `docker build` through the Docker socket it already uses. Nothing is downloaded from a registry for add-ons, so any combination works. The agents, git and checking tools of the sandbox image are all still there.
- **When.** Saving the Add-ons tab starts the build in the background. A chat that starts before the first build finishes waits for it (its activity log says so). The card shows the build state and, while building or after a failure, the end of the build output.
- **Updates.** Images are tagged `unire-sandbox-addons:<set>-<build>`, where `<set>` is the add-ons' files plus the sandbox image name and `<build>` adds the sandbox image's id. When the sandbox image is updated, chats keep using the previous build (`unire-sandbox-addons:<set>`) while the new one is built, so only the very first build makes anyone wait. Older builds of the same set are untagged after a new one succeeds.
- **Skills, not prompt text.** Nothing about add-ons is added to the agent's prompt. Before each turn Unire puts the skill of every add-on that is on in the chat's own workspace, in the project skills folders the agents read: `/workspace/.claude/skills/<id>/` (Claude Code, and Grok, which is started with `--trust` so it reads them) and `/workspace/.agents/skills/<id>/` (Codex and Antigravity). Each agent sees the skills' one-line descriptions and opens one when the task calls for it, as it does outside Unire. Each chat has its own workspace, so changing add-ons never touches a chat that is running; the next turn of a chat gets the change. Skills of add-ons turned off are removed (`/workspace/.unire-skills` lists what Unire put there), even when none are on; an unchanged skill is left as it is, and other skills in those folders are left alone. For an add-on with tools only its markdown files are copied (the rest is in the image under `/opt/unire-addons/<id>`); a skill-only add-on is copied whole (up to 2 MB).
- **Sign-in** and the login command keep using the plain sandbox image; the login volume is the same.

The first build needs internet access from the Docker host (Debian packages and Python wheels) and takes several minutes; the `cad` add-on is the slowest.

## Sources

**Sources** in the same card are repos of add-ons. The default source, `mistergregg/unire-addons`, is always there: it is read from github.com without a token (it is public), downloaded when Unire starts if it is not here yet, and cannot be removed. Others are repos on one of your git servers. Unire downloads a source through the git server's API (GitHub, Gitea or GitLab), keeps it under `<data>/addon-sources/` pinned to the commit it fetched, and lists its add-ons. **Update** fetches the newest commit; **Remove** drops the source and turns its add-ons off.

- An add-on is any folder in the repo with a `SKILL.md`, or with an `install.sh` and an `addon.json`. Its folder name is its id, so plain skill repos (`.github/skills/<id>/SKILL.md`) work as they are.
- If two sources have an add-on with the same id, the first one added wins and the other is listed as skipped.
- If the git server answers "not found" or refuses, the message says to check the token: a GitHub fine-grained token only sees the repos picked for it (Repository access), and needs Contents set to read.
- **Clean up** deletes old downloads and old add-on images: for each source, the download in use and the two before it are kept (downloads of removed sources go); of the add-on images, the one for the add-ons that are on and the two newest others are kept. An image a running chat uses is kept and reported. It says how much space it freed (for images, measured with `docker system df`, since they share most of their layers).
- `install.sh` runs as root in the image build, so only add sources you trust. Each add-on's install script is shown in the card before you turn it on.

The folder format:

```
<id>/SKILL.md     front matter (name, description), then the instructions
<id>/install.sh   optional: what to install; the folder is at /opt/unire-addons/<id>
<id>/addon.json   optional: {"name", "summary", "size", "env", "settings", "services", "viewers", "previews"}
<id>/bin/...      commands (made executable)
<id>/viewer/...   optional: pages that show files in the chat's side panel
<id>/sandbox/...  optional: files written into every sandbox from the settings (addon-settings.md)
```

An add-on can also bring **viewers**: pages that show kinds of file (like `.docx`) in the side panel while the agent saves them. See [addon-viewers.md](addon-viewers.md).

## Making an add-on

1. In an add-on repo (for example `unire-addons`), make a folder `<id>/` with a `SKILL.md`. Its description says when to use it (that is all an agent sees until it opens the skill); the rest is the guide: the commands and what they cannot do. Keep it short and honest.
2. For tools, add an `install.sh`. It runs as root during the build, with the folder copied to `/opt/unire-addons/<id>`. Put commands in `<id>/bin/`; `install.sh` links them into `/usr/local/bin`. Add an `addon.json` with the name, summary, size and `env` if the tools need environment variables. `SKILL.md` and `addon.json` are not part of the image, so editing them does not rebuild it. An add-on can also ask for settings and run containers: see [addon-settings.md](addon-settings.md).
3. Test it in the add-on repo, not here: add its checks to that repo's own CI (in `unire-addons`, `ci/<id>/test.sh`, which `.github/workflows/image.yml` runs in an image built with the add-on). Unire's own CI tests only the generic mechanism, with fixture add-ons, and never depends on a particular add-on.

To try a set by hand, from this repo: `go run ./addons/cmd/addon-context ../unire-addons <id> <id> | docker build --build-arg BASE=unire-sandbox:latest -t test -`.
