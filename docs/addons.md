# Add-ons

Settings, Sandboxes & Network, **Add-ons** turns on extra tool sets for the sandbox. Add-ons are independent: tick any mix and chats get all of them together.

An add-on can give two things: **tools** in the sandbox (its `install.sh`, run when the image is built), and a **skill** for the agent (its `SKILL.md`), which the agent opens by itself when the work needs it. A folder with only a `SKILL.md` is a skill-only add-on: it needs no image build.

| Add-on | Adds | Tools |
|---|---|---|
| 3D modelling and printing (`3d-print`) | about 1.5 GB | build123d, trimesh, OpenSCAD, CuraEngine, ADMesh, `unire-3d`, `unire-enclosure`, `unire-slice`, `unire-mesh-check`, `unire-stl-shot` |
| Electronics and CAD/CAM (`cad`) | about 3 GB | `kicad-cli` (DRC, Gerbers, STEP), FreeCAD (`freecadcmd`), `unire-kicad-check` |

## How it works

- **One image, built on your server.** Unire writes a Dockerfile `FROM` the sandbox image with an install step for each add-on that is on (`addons.Dockerfile`), and runs `docker build` through the Docker socket it already uses. Nothing is downloaded from a registry for add-ons, so any combination works. The agents, git and checking tools of the sandbox image are all still there.
- **When.** Saving the Add-ons card starts the build in the background. A chat that starts before the first build finishes waits for it (its activity log says so). The card shows the build state and, while building or after a failure, the end of the build output.
- **Updates.** Images are tagged `unire-sandbox-addons:<set>-<build>`, where `<set>` is the add-ons' files plus the sandbox image name and `<build>` adds the sandbox image's id. When the sandbox image is updated, chats keep using the previous build (`unire-sandbox-addons:<set>`) while the new one is built, so only the very first build makes anyone wait. Older builds of the same set are untagged after a new one succeeds.
- **Skills, not prompt text.** Nothing about add-ons is added to the agent's prompt. Before each turn Unire puts the skill of every add-on that is on in the agents' own skills folders in the sandbox: `~/.claude/skills/<id>/` (Claude Code) and `~/.agents/skills/<id>/` (Codex and Antigravity). Each agent sees the skills' one-line descriptions and opens one when the task calls for it, as it does outside Unire. Skills Unire put there before and that are now off are removed (`~/.unire-skills` lists them); other skills in those folders are left alone. For an add-on with tools only its markdown files are copied (the rest is in the image under `/opt/unire-addons/<id>`); a skill-only add-on is copied whole (up to 2 MB).
- **Sign-in** and the login command keep using the plain sandbox image; the login volume is the same.

The first build needs internet access from the Docker host (Debian packages and Python wheels) and takes several minutes; the `cad` add-on is the slowest.

## Sources

**Sources** in the same card are repos of add-ons, for example `owner/unire-addons`, on one of your git servers. Unire downloads a source through the git server's API (GitHub, Gitea or GitLab), keeps it under `<data>/addon-sources/` pinned to the commit it fetched, and lists its add-ons with the built-in ones. **Update** fetches the newest commit; **Remove** drops the source and turns its add-ons off.

- An add-on is any folder in the repo with a `SKILL.md`, or with an `install.sh` and an `addon.json`. Its folder name is its id, so plain skill repos (`.github/skills/<id>/SKILL.md`) work as they are.
- A source's add-on with the id of a built-in one takes its place (the add-on repo carries newer copies of the built-in ones). If two sources have the same id, the first one added wins and the other is listed as skipped.
- `install.sh` runs as root in the image build, so only add sources you trust. Each add-on's install script is shown in the card before you turn it on.

The folder format:

```
<id>/SKILL.md     front matter (name, description), then the instructions
<id>/install.sh   optional: what to install; the folder is at /opt/unire-addons/<id>
<id>/addon.json   optional: {"name", "summary", "size", "env"}
<id>/bin/...      commands (made executable)
```

## Adding a built-in add-on

1. Make a folder `addons/<id>/` with an `install.sh`. It runs as root during the build, with the folder copied to `/opt/unire-addons/<id>`. Put commands in `addons/<id>/bin/`; `install.sh` links them into `/usr/local/bin`.
2. Add `addons/<id>/addon.json` (name, summary, size, `env` if the tools need environment variables) and `addons/<id>/SKILL.md` (the agent's guide: a description that says when to use it, then the commands and their limits). Add the folder to the `//go:embed` line in `addons/addons.go` (files starting with `.` or `_`, such as `__pycache__`, are left out). `SKILL.md` and `addon.json` are not part of the image, so editing them does not rebuild it.
3. Add `experiments/hardware-pipeline/ci/test-<id>.sh` or a similar check, and the id to the matrix in `.github/workflows/hardware-image.yml`.

Usually it is simpler to add it to an add-on source repo instead. Keep the skill short and honest about what the tools cannot do. To try a set by hand: `go run ./addons/cmd/addon-context 3d-print cad | docker build --build-arg BASE=unire-sandbox:latest -t test -`.
