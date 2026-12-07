# Web search for agents

Agents get two tools, `unire search "<query>"` and `unire fetch <address>` (see [tools.md](tools.md)). **Unire** does the request, not the sandbox: the sandbox has no route to your network and never holds a key. This works for every agent, including ones on a local model such as Ollama, which otherwise have no web search of their own (Codex's built-in search, which Ollama sends to its hosted service, needs an ollama.com sign-in).

Nothing changes until it is set up: the tools are offered once the **Web search add-on** is on, or an external search provider is ready.

## Providers

Two lists, each tried from the top. A provider that is switched off, not set up, fails, times out or finds nothing is skipped and the next one is tried; if none answers, the agent is told why for each.

| Search | Needs |
|---|---|
| `addon-searxng` SearXNG (built-in) | the Web search add-on, which runs a small SearXNG container ([addon-settings.md](addon-settings.md)) |
| `searxng` SearXNG | the address of your server (it may be on your LAN). JSON output must be on: `json` under `search.formats` in its `settings.yml` |
| `google` Google Programmable Search | an API key and the search engine id (`cx`) |
| `ollama` Ollama hosted search | an ollama.com API key (`POST https://ollama.com/api/web_search`, bearer key) |

| Fetch | Needs |
|---|---|
| `jina` Jina reader | the address of a reader server (for example your own); Unire asks `<server>/<page address>` and gets markdown back |
| `builtin` Built-in reader | nothing: Unire downloads the page and takes out the readable text (headings, paragraphs, lists, links, code, tables; menus, scripts and footers are dropped). A page that only shows its content after JavaScript runs comes back thin or empty; put a Jina reader first if you need those. |

The built-in reader refuses private addresses (10.x, 192.168.x, loopback, link-local, carrier-grade NAT) on the first request and on every redirect, like a sandbox in Internet only mode, unless your **Allowed addresses** in Settings cover them ([network.md](network.md)). Loopback and metadata addresses can never be allowed. Servers *you* enter (SearXNG, Jina) may be private: you chose them.

## Settings API

`GET /api/websearch` and `PUT /api/websearch`; Settings, Sandboxes & Network, **Web search** is the screen for them (below). The configuration is one setting, `websearch`; a provider's key is in the vault as `websearch.<provider id>` and is never sent back (`hasKey` says whether one is saved).

```json
{
  "search": [
    {"id": "mine", "kind": "searxng", "enabled": true, "name": "My SearXNG", "url": "http://192.168.1.5:8080"},
    {"id": "builtin", "kind": "addon-searxng", "enabled": true},
    {"id": "g", "kind": "google", "enabled": false, "cx": "0123456789abcdef"}
  ],
  "fetch": [
    {"id": "jina", "kind": "jina", "enabled": true, "url": "http://192.168.1.5:3000"},
    {"id": "builtin", "kind": "builtin", "enabled": true}
  ],
  "count": 5, "safeSearch": true, "language": "", "timeoutSeconds": 15, "maxChars": 20000,
  "keys": {"g": "<api key>"}, "clearKeys": []
}
```

- List order is priority. `enabled: false` skips a provider without losing its settings. A list left out of the request keeps its default; an empty list (`[]`) means none.
- `safeSearch` is on when left out. `count` 1 to 10, `timeoutSeconds` 3 to 60 (for each provider), `maxChars` 500 to 100000 (a longer page is cut and says so). Omitted numbers use the defaults. With no saved configuration the lists are the built-in SearXNG and the built-in reader.
- `keys` sets a provider's secret (an empty one leaves it); `clearKeys` removes some. A provider removed from the lists loses its key.
- `GET` also says, for each provider, whether it is `ready` and, if not, `why`.

## The settings screen

Settings, Sandboxes & Network, **Web search**, under Add-ons:

- **Search** and **Read pages** are the two lists, top to bottom in the order they are tried. Drag a row by its handle, or use the arrows (they work from the keyboard), to reorder. The number on a row is its place.
- The **eye** turns a provider on or off: a closed eye greys the row out and Unire skips it, and nothing in it is lost. **x** removes a row. **Add** puts a new provider of the chosen kind at the bottom.
- Each row says whether it is **ready** or what is missing ("needs an API key and a search engine id", "turn on the Web search add-on", "off", "not saved yet"). The status of the built-in SearXNG updates by itself while it starts.
- A saved key is never shown: the box is empty and says "saved: leave empty to keep it"; type a new one to replace it, or tick **remove the saved key**.
- Nothing is saved until **Save**. A provider that is on but lacks an address is refused with a message that says which.
- **Try it** runs one search or one page fetch with the saved settings (`POST /api/websearch/test`, `{"tool": "search" | "fetch", "args": "..."}`) and shows what an agent would be told, including why a provider was skipped.

## Limits

- At most 10 providers per list and 10 results per search. A page's text is cut at `maxChars`; the built-in reader reads at most 3 MB.
- No domain allow or block list yet, and no limit on how often an agent may call the tools.
