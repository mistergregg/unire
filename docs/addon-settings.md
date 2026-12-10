# Add-on settings and services

An add-on can ask the owner for **settings** and can run **services** (containers Unire starts for it). Both are declared in its `addon.json`; everything is optional, so add-ons without them are unchanged.

```json
{
  "name": "Lookup",
  "settings": [
    {"key": "mode", "label": "Mode", "type": "select", "options": ["builtin", "external"], "default": "builtin"},
    {"key": "url", "label": "Server address", "type": "url", "show": {"setting": "mode", "equals": "external"}},
    {"key": "api-key", "label": "API key", "type": "secret"},
    {"key": "order", "label": "Sources", "type": "order", "options": ["local", "web"], "labels": {"local": "Local index", "web": "The web"}, "default": "local,web"}
  ],
  "services": [
    {"name": "index", "image": "example/index:latest", "port": 8080, "memory": "512m",
     "files": {"/etc/index/settings.yml": "services/index.yml"},
     "health": "/healthz", "when": {"setting": "mode", "equals": "builtin"}},
    {"name": "engine", "image": "python:3.12-slim", "port": 8000, "command": ["python", "-u", "/srv/server.py"],
     "env": {"ORDER": "${order}", "INDEX_URL": "${service_index}", "SECRET": "${instance_secret}"},
     "files": {"/srv/server.py": "services/server.py"}, "health": "/healthz"}
  ],
  "tools": [
    {"name": "lookup", "usage": "unire lookup \"<words>\" - look something up in the sources the owner chose.", "service": "engine", "path": "/lookup"}
  ]
}
```

## Settings

Shown under the add-on in Settings, Add-ons, with their own **Save settings** button (they are saved separately from the tick boxes and apply at once).

| Field | |
|---|---|
| `key` | lower case letters, digits, dashes (max 30) |
| `label` | what the owner sees |
| `type` | `text`, `url` (http:// or https://), `number`, `bool` (`"true"`/`"false"`), `select` (needs `options`), `order` (needs `options`), `secret` |
| `default` | value until the owner saves one; a secret cannot have one |
| `options`, `labels` | for a `select` or an `order`: the choices, and optionally the text shown for each (`{"id": "Text"}`) |
| `help` | one line under the field |
| `show` | `{"setting", "equals"}`: show the field only while another setting has that value |
| `build` | `true`: the value is part of the image (see Build settings) |
| `within` | for a `select`: the name of an `order` setting; the value must be one switched on there |

- **`order`** is a list of the options in the order they are tried, each on or off: the owner drags a row by its handle (or uses the arrows) and closes the eye on one to skip it. Its value is the option ids in order, comma separated, an id that is off with a leading `!`: `local,!web`. An option left out is off, at the end. The add-on reads it however it likes (a service gets it as an environment variable).
- Plain values are kept in the settings table as `addon_<id>_<key>`. A **secret** is kept in the vault as `addon.<id>.<key>`, is never sent back to the browser (Settings shows "saved"), stays when a save leaves the field empty, and is removed with the **remove** box. A very long add-on id can make that name too long; the add-on is then skipped with a reason.
- An empty plain value goes back to the default. A request with one bad value saves nothing.
- At most 30 settings and 2000 characters per value.
- API: `GET /api/addons` lists them (`settings`, with `value`, or `set` for a secret); `PUT /api/addons/<id>/settings` with `{"values": {key: value}, "clear": [secret keys]}`.
- Server code reads a value with `Server.addonValue` (`internal/server/addon_settings.go`).

## Build settings

A setting with `"build": true` is read when the image is built: `install.sh` gets it as the environment variable `UNIRE_<KEY>` (upper case, dashes become underscores), for example `UNIRE_VERSIONS='v2,!v3'`. The value is part of the image's hash, so changing it builds the image again (and an unchanged value does not). Only a `select`, `order`, `bool` or `number` can be a build setting, so nothing typed freely reaches the build. A build setting with no value and no default is not passed. Saving settings starts the build when one changed.

`within` ties a select to an order: a toolchain add-on can let the owner pick which versions to install (an `order`, each on or off) and a default version (a `select` with `"within": "versions"`). Settings only offers the switched-on options, and a save that picks an off one is refused.

## Sandbox

`"sandbox"` sets up every chat's sandbox from the settings, without building the image again; it applies from the next turn of any chat.

```json
"sandbox": {
  "env": {"JAVA_HOME": "/opt/jdk/${default-jdk}"},
  "files": [{"to": "~/.m2/settings.xml", "from": "sandbox/settings.xml", "if": "mirror-url"}]
}
```

- **`env`** is set for the agent's commands. Values may use `${key}`.
- **`files`** are written into the home folder (`to` is `~/` and a clean path) from the add-on's `sandbox/` folder, with `${key}` filled in. A file is written while the setting named by `if` has a value, and removed when it does not (no `if`: always written).
- A file must contain the text `unire-managed`. Unire only replaces or removes a file that has it, so a file the owner made at the same path is never touched.
- A secret cannot be used (the sandbox is where the agent runs; keep keys in a service). A value with characters that could break a file (`< > & " ' ` + "`" + ` $ \` or a line break) is not written into one: the file is left out and the reason logged.
- `sandbox/` is not part of the image or the agent's skill.

## Gateway (a repository that needs a login)

`"gateway"` lets the sandbox use a web repository (an artifact repository, a package index) that needs a login, without the login being in the sandbox. It names three settings: the repository's address (a `url`), a user (a `text`) and a password (a `secret`); the user or the password may be left out.

```json
"gateway": {"url": "mirror-url", "user": "mirror-user", "password": "mirror-password"}
```

- While the owner has saved a user or a password, `${mirror-url}` in the add-on's `sandbox` env and files is the gateway's address, `http://unire-artifacts/<add-on id>/`, instead of the real one. Without a login nothing changes: the sandbox gets the real address and reaches it through the network proxy as before.
- The sandbox calls that name through the network proxy (the only way out of a sandbox). The proxy answers it itself, only for a registered sandbox (`Proxy.SetGateway`, `internal/egress/proxy.go`), and Unire fetches the same path below the real address with the login added (`internal/server/addon_gateway.go`). The login is read when each request comes, so a change applies at once, and it never reaches the sandbox, its environment, its files or the logs.
- Only `GET` and `HEAD` are served, a path with `..` is refused, redirects are followed (Go drops the login when one goes to another host), and a `401` or `403` from the repository is reported as "refused the login" instead of passing its answer on.
- A login is never sent over plain `http://` except to the owner's own network (a private or loopback address, or a name with no dot or ending `.local`, `.lan`, `.internal`).
- It needs network protection (Internet only or Agent only). In Full access a sandbox has no proxy and cannot reach the gateway.
- The repository must use links relative to itself in what it serves (package repositories that are served by Artifactory, Nexus or similar usually do): an absolute link to the real host would be fetched directly, without the login.
- Add-ons for package ecosystems in `unire-addons` use it.

## Previews

`"previews"` lists preview recipes the add-on provides: how to recognise a kind of project and how to run it (see [previews.md](previews.md); Unire has no recipes of its own). Each has:

| Field | |
|---|---|
| `id` | lower case letters, digits and dashes; what a repo's `unire.preview.json` names |
| `name`, `hint` | for people: the recipe's name (max 60) and a line shown under the running app (max 200) |
| `detect` | `files` (1 to 10 plain file names that must all exist in the folder), optional `contains` (`{"file", "matches"}`: a Go regular expression the file's text must match) and `skip_dirs` (folder names not searched one level below the repo root) |
| `command` | the argv to run, with no shell (`["sh", "-c", "..."]` for a script); 1 to 20 parts |
| `port`, `ready` | the port it listens on and `{"http_path": "/"}` or `{"log_contains": "..."}` |
| `host_header` | optional: the Host the proxy sends the app instead of the browser's |
| `priority` | optional, 0 to 100: the highest wins when several recipes fit one folder |

A recipe runs in the sandbox image with the add-ons that are on, never in an image a manifest names. At most 8 recipes per add-on; a mistake skips the add-on with the reason.

## Proxy

`"proxy"` adds environment to the sandbox's (and a preview's) proxy settings while network protection is on, for a runtime that ignores `HTTP_PROXY` and reads something else:

```json
"proxy": {"env": {"SOME_RUNTIME_PROXY": "${proxy_url}", "SOME_OPTIONS": "-Dhost=${proxy_host} -Dport=${proxy_port}"}}
```

`${proxy_url}` is the proxy's address (`http://host:port`), `${proxy_host}` and `${proxy_port}` its parts; nothing else may be referenced. Nothing is added when protection is off, and an add-on can never replace `HTTP_PROXY` and its kin. The first add-on to name a variable wins.

## Language servers

An add-on can give the sandbox's `unire-lsp` a language server by writing a config file into the sandbox with `sandbox.files` (to `~/.config/unire/lsp.d/<name>.json`; it must contain the text `unire-managed`, for example as a `"unire-managed"` key):

```json
{"unire-managed": "written by Unire", "servers": [{
  "extensions": [".ext"], "language_id": "name", "command": ["the-server", "--stdio"],
  "root_markers": ["project.file"], "outermost_root": true,
  "ready": {"method": "language/status", "type": "ServiceReady"}, "timeout_seconds": 600}]}
```

`root_markers` mark a project's root (the nearest folder with one); `outermost_root` takes the topmost such folder instead (a project made of modules); `language_ids` maps an extension to another language id; `ready` names a notification to wait for before asking, for a server that needs time to load the project. A server whose command is not installed is ignored, so a file left behind by an add-on that was turned off does no harm.

## Services

A service runs while its add-on is on **and** its `when` holds (no `when`: always). Unire needs Docker for this; without it the service shows **unavailable** and the add-on's other rules (such as an external address) still work.

| Field | |
|---|---|
| `name`, `image`, `port` | required; the container is `unire-addon-<id>-<name>` |
| `env` | environment; values may use `${key}` (a setting), `${instance_secret}` and `${service_<name>}` (where another service of the add-on can be reached from this one) |
| `command` | replaces the image's own command, to run a script of the add-on (copied in with `files`) in a stock image such as `python:3.12-slim` |
| `files` | container path → file in the add-on's `services/` folder, copied in before it starts, with `${...}` filled in |
| `health` | an HTTP path that answers 2xx when ready; until then it is **starting**, and after 2 minutes **failed** |
| `memory` | Docker memory limit, such as `512m` |
| `when` | `{"setting", "equals"}` |

- **Network.** Services run on a Docker network named `unire-addons` (it has a route out, since a service often needs one). Unire joins it when it runs in a container and calls the service by name. Sandboxes are not on it, so an agent cannot reach a service: only the Unire server does, for the agent (see Tools). When Unire does not run in a container, the service's port is published on `127.0.0.1` instead and Unire uses that.
- **Lifecycle.** Unire brings services in line at start, when add-ons are saved, and when settings are saved. A container keeps running (`--restart unless-stopped`) when Unire restarts. It is replaced when its image, environment or files change (a hash is kept in the `unire.hash` label), and removed when it is no longer wanted (add-on off, or `when` false). Containers carry the label `unire.addon-service=1`.
- **Files.** Files in `services/` are not part of the image build and not part of the agent's skill, so changing them does not rebuild the sandbox image. Each is limited to 256 KB.
- **Secrets in environment.** A secret used as `${key}` in `env` is visible with `docker inspect` on the host. Do not pass a secret to a container that does not need it.
- Server code asks for a running service with `Server.addonServiceURL(addonID, name)` (`internal/server/addon_services.go`).
- Limits: 5 services per add-on.

## Tools

`"tools"` gives agents commands of the add-on. Each has a `name` (lower case letters and dashes, not one Unire uses itself), a `usage` text (what the agent is told: it must show the command, `unire <name> ...`), the `service` that implements it and the `path` on that service.

- While the add-on is on and the service's `when` holds, every agent is given the command. Unire answers a call by POSTing `{"tool": "<name>", "args": "<the text after the command>"}` as JSON to the service's `path` and returning the plain-text answer (at most 256 KB, within 2 minutes). A service that is not running yet answers with its state instead of hanging.
- The service does the work, so keys and access to the owner's network stay out of the sandbox, which cannot reach it. A service sits on a network with a route out, including to the owner's LAN: it should refuse what it must not reach.
- Limits: 5 tools per add-on. Names must be unique across add-ons (the first add-on wins).

## A bad add-on cannot break Unire

An add-on is data and a container, never code inside Unire, so a broken or hostile one stays contained. What Unire guarantees, each checked by a test (`addons/isolation_test.go`, `internal/server/addon_isolation_test.go`):

- **A bad manifest is skipped with a reason**, and every other add-on in the source still loads. The loader never panics, whatever `addon.json` holds (fuzzed). Sizes are bounded: 30 settings, 50 options, short labels and help, 5 services and tools, 50 environment values, a memory limit of at most 8 GB. Text shown to the owner is cut to length and drawn as text, never as markup.
- **A service cannot send Unire elsewhere.** Unire calls a service without following redirects, so it cannot be pointed at the owner's network, a metadata address or Unire itself. An answer is cut at 256 KB, cleaned to valid text, and a slow service is given up on after two minutes.
- **A service cannot take the host.** One that declares no limits gets 512 MB of memory, 512 processes and 2 CPUs. It runs with no volumes, no privileges and no access to the Docker socket, and `command` words go after the image so they cannot be Docker flags.
- **Nothing an add-on does ends Unire or a chat.** Managing its containers and its health checks are guarded: a panic shows that add-on's services as failed, with the reason. A tool that fails inside Unire answers with a short message instead of stopping the chat, and a chat starts even if reading an add-on's tools fails.
- **One add-on that cannot be drawn does not blank the page.** Settings shows a short reason on that add-on only, and its tick box is still there.
- **An add-on cannot take a name Unire uses**: its tools cannot be called `pr`, `share`, `memory` and so on, nor can it reach Unire's own settings or vault names (`addon_<id>_<key>` and `addon.<id>.<key>`).

What an add-on's service can still do, because that is what a service is: use the network it sits on (the internet and the owner's LAN, and Unire's own address on that network, which needs the owner's login), and tell an agent what to believe. Only add sources you trust, and have a service refuse what it must not reach.

## Checking an add-on

`go test ./addons ./internal/server` covers the manifest rules and the service lifecycle with a fake Docker. A bad `addon.json` makes Unire skip the add-on and list the reason under its source.
