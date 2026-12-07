# Add-on settings and services

An add-on can ask the owner for **settings** and can run **services** (containers Unire starts for it). Both are declared in its `addon.json`; everything is optional, so add-ons without them (`3d-print`, `cad`, `office`) are unchanged.

```json
{
  "name": "Web search",
  "settings": [
    {"key": "mode", "label": "Mode", "type": "select", "options": ["builtin", "external"], "default": "builtin"},
    {"key": "url", "label": "Search address", "type": "url", "show": {"setting": "mode", "equals": "external"}},
    {"key": "api-key", "label": "API key", "type": "secret"}
  ],
  "services": [{
    "name": "search", "image": "searxng/searxng:latest", "port": 8080, "memory": "512m",
    "env": {"SEARXNG_SECRET": "${instance_secret}"},
    "files": {"/etc/searxng/settings.yml": "services/searxng.yml"},
    "health": "/healthz",
    "when": {"setting": "mode", "equals": "builtin"}
  }]
}
```

## Settings

Shown under the add-on in Settings, Sandboxes & Network, with their own **Save settings** button (they are saved separately from the tick boxes and apply at once).

| Field | |
|---|---|
| `key` | lower case letters, digits, dashes (max 30) |
| `label` | what the owner sees |
| `type` | `text`, `url` (http:// or https://), `number`, `bool` (`"true"`/`"false"`), `select` (needs `options`), `secret` |
| `default` | value until the owner saves one; a secret cannot have one |
| `help` | one line under the field |
| `show` | `{"setting", "equals"}`: show the field only while another setting has that value |

- Plain values are kept in the settings table as `addon_<id>_<key>`. A **secret** is kept in the vault as `addon.<id>.<key>`, is never sent back to the browser (Settings shows "saved"), stays when a save leaves the field empty, and is removed with the **remove** box. A very long add-on id can make that name too long; the add-on is then skipped with a reason.
- An empty plain value goes back to the default. A request with one bad value saves nothing.
- At most 30 settings and 2000 characters per value.
- API: `GET /api/addons` lists them (`settings`, with `value`, or `set` for a secret); `PUT /api/addons/<id>/settings` with `{"values": {key: value}, "clear": [secret keys]}`.
- Server code reads a value with `Server.addonValue` (`internal/server/addon_settings.go`).

## Services

A service runs while its add-on is on **and** its `when` holds (no `when`: always). Unire needs Docker for this; without it the service shows **unavailable** and the add-on's other rules (such as an external address) still work.

| Field | |
|---|---|
| `name`, `image`, `port` | required; the container is `unire-addon-<id>-<name>` |
| `env` | environment; values may use `${key}` (a setting) and `${instance_secret}` |
| `files` | container path → file in the add-on's `services/` folder, copied in before it starts, with `${...}` filled in |
| `health` | an HTTP path that answers 2xx when ready; until then it is **starting**, and after 2 minutes **failed** |
| `memory` | Docker memory limit, such as `512m` |
| `when` | `{"setting", "equals"}` |

- **Network.** Services run on a Docker network named `unire-addons` (it has a route out, since a search engine needs one). Unire joins it when it runs in a container and calls the service by name. Sandboxes are not on it, so an agent cannot reach a service: only the Unire server does, for the agent (for example `unire search`). When Unire does not run in a container, the service's port is published on `127.0.0.1` instead and Unire uses that.
- **Lifecycle.** Unire brings services in line at start, when add-ons are saved, and when settings are saved. A container keeps running (`--restart unless-stopped`) when Unire restarts. It is replaced when its image, environment or files change (a hash is kept in the `unire.hash` label), and removed when it is no longer wanted (add-on off, or `when` false). Containers carry the label `unire.addon-service=1`.
- **Files.** Files in `services/` are not part of the image build and not part of the agent's skill, so changing them does not rebuild the sandbox image. Each is limited to 256 KB.
- **Secrets in environment.** A secret used as `${key}` in `env` is visible with `docker inspect` on the host. Do not pass a secret to a container that does not need it.
- Server code asks for a running service with `Server.addonServiceURL(addonID, name)` (`internal/server/addon_services.go`).
- Limits: 5 services per add-on.

## Checking an add-on

`go test ./addons ./internal/server` covers the manifest rules and the service lifecycle with a fake Docker. A bad `addon.json` makes Unire skip the add-on and list the reason under its source.
