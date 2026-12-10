# Live previews

Unire can run the app an agent is building and let you open it in your browser while the agent works. Start and view previews from the **Preview** tab in the chat side panel, or through the API below.

Unire itself knows no language and no framework. **Add-ons provide the recipes**: how to recognise a project, what to run and which port it listens on (see "Recipes" below). A preview needs an add-on that is on and provides a recipe for your kind of project; none ships with Unire.

## What it does

- Looks in the chat's workspace for something a recipe fits (the recipes of the add-ons that are on, or a `unire.preview.json` in the repo).
- Runs it in its own container, next to the agent's, in **the image the agent's sandboxes use** (the sandbox image with the add-ons that are on): the same toolchain and versions the agent worked with, and nothing extra to download. If that image is still being built, starting the preview says so (HTTP 409).
- It runs **the chat's workspace**: the agent's branch with its uncommitted changes, so you can try what the agent built before you merge it.
- Gives it its own port, so the app thinks it lives at the root of a site. You open it from the dashboard with a link that works for two minutes and then keeps you signed in to that one preview.

## Turn it on

Previews are off until you give Unire a range of ports for them:

1. Publish a range on the Unire container, for example `9100-9199`, and set `UNIRE_PREVIEW_PORTS=9100-9199` to the same range. In `deploy/docker-compose.yml` uncomment the two lines marked for previews.
2. On Unraid, add the range under **Extra Parameters** as `-p 9100-9199:9100-9199` and add a variable `UNIRE_PREVIEW_PORTS` with the same range. This has not been tried on Unraid yet.
3. Your phone or computer must be able to reach those ports on the Unire host, the same way it reaches the dashboard.

Previews also need what network protection needs: Unire running in Docker with the Docker socket mounted (see [network.md](network.md)).

## Recipes

An add-on declares recipes in its `addon.json` (a full description of the fields is in [addon-settings.md](addon-settings.md)):

```json
"previews": [
  { "id": "site", "name": "Static site", "hint": "shown under the running app",
    "detect": { "files": ["index.html"], "skip_dirs": ["output"] },
    "command": ["serve", "--port", "8080"], "port": 8080,
    "ready": { "http_path": "/" }, "host_header": "localhost", "priority": 10 }
]
```

- **Detection**: a recipe fits a folder when every file in `detect.files` is there and every `detect.contains` rule (`{"file": "x.json", "matches": "regular expression"}`) matches that file's text. The repo root is checked first, then the folders one level down (a monorepo); `skip_dirs` are never searched at that level. When several recipes fit one folder the highest `priority` wins.
- **Command**: the argv to run, in the preview's folder, with no shell (use `["sh", "-c", "..."]` for a script, or a command the add-on installs). The container is the sandbox image, so it can run whatever the add-on installed.
- **Host header**: a dev server may refuse a host name it does not know. `host_header` is what the proxy sends the app instead of the browser's host (an app that builds absolute links from the Host it is sent will use it).
- A recipe never names an image, and neither does a repo.

## `unire.preview.json`

Optional, in the repo root. It chooses a recipe by id and may change its command, port and readiness check. It can not choose a container image or a host header: a repo, or an agent editing it, must not be able to run any image it likes next to your data.

```json
{
  "previews": [
    { "name": "app", "recipe": "site", "dir": "app", "port": 8080,
      "ready_when": { "http_path": "/" } }
  ]
}
```

`dir` is a folder inside the repo. The recipe ids are those of the add-ons that are on; an unknown one is reported with the list that exists.

## Network rules

A preview follows the network setting of the chat it belongs to. Its package downloads go through the same filtering proxy as the agent's, with the same proxy environment (including what add-ons add to it):

| Chat's setting | The preview can |
| --- | --- |
| Internet only | download packages from the internet; not reach your home network, except addresses you allowed |
| Agent only | not download packages, so most apps will not start (the log says why) |
| Full access | reach everything |

A preview never gets the agent's login, your git tokens, or the Docker socket.

## API

All of these need the dashboard login. `{id}` is any chat of the conversation; `{repo}` is the repo's folder name in the workspace.

- `GET /api/sessions/{id}/previews`: what was found, what the add-ons that are on can preview (`looks`), whether previews are available (and why not), and the state of each.
- `POST /api/sessions/{id}/previews/{repo}/{name}/start`: start it.
- `GET /api/sessions/{id}/previews/{repo}/{name}`: state (`downloading`, `starting`, `ready`, `failed`, `stopped`). When `ready` it includes a `url` to open.
- `GET /api/sessions/{id}/previews/{repo}/{name}/logs`: the app's output.
- `POST /api/sessions/{id}/previews/{repo}/{name}/stop`: stop it and free its port.

## Limits

- If the dashboard is served over HTTPS, the preview URL is still plain `http://` on its own port, and browsers block it inside the page. Open it in its own tab.
- Previews stop when Unire stops. Leftover preview containers are removed at the next start.
- Cookies are shared between ports of one host. The preview proxy hides Unire's own cookies from the app and stops the app setting any, but the app's own cookies are shared with other previews on the same host.
- The Docker side (running the sandbox image as a preview container, the shared workspace volume, the egress proxy for downloads) has not been tried with a real container yet; the proxy (Host override, WebSocket upgrade with the session cookie) was run against a real dev server.
