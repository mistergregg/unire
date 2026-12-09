# Live files and add-on viewers

While the agent works, the documents it saves show in the chat's side panel and refresh each time it saves. You ask for a Word file, the panel opens on it, and you watch it fill in; then you ask for changes in the chat. The panel only shows files, it does not edit them.

Unire draws images and CSV itself. Other kinds of file are shown by a **viewer** that an add-on brings: the `office` add-on in [unire-addons](https://github.com/mistergregg/unire-addons) shows `.docx`, `.xlsx` and `.pptx`. Turning an add-on off removes its viewer, and its kinds of file are no longer watched.

## What you see

- The first file saved in a turn opens the side panel on it, unless you closed the panel in this chat, or you are on a phone. Later saves refresh it in place.
- Each file is listed in the **Files** tab and as a line in the turn, with the newest version. **Download** gets the file.
- The office viewer highlights what changed since the version before (paragraphs, cells, slides) and scrolls to it. Click a paragraph, cell or slide to put a reference to it in your message, for example `In out/report.docx (paragraph 3 under "Summary", "Sales grew 12%…"): `. It is plain text you can edit; nothing is sent by itself. PowerPoint files show their slide text only.

## How it works

1. **Finding saved files.** While a turn runs, the worker looks in `/workspace` every 2 seconds for files of the watched kinds (`internal/workflow/livefiles.go`): one `find` per look, skipping hidden folders (`.git`, the skills folders), `node_modules` and office lock files (`~$*`), up to 200 files of at most 20 MB. A file counts as saved when its size and time are the same on two looks in a row, so a half-written file is never shown; a last look when the agent stops catches the final save. Files that were there before the turn are shown only once they change.
2. **Keeping versions.** Each saved version is stored with the turn's attachments (`internal/sessions/livefiles.go`), so it is served, backed up and deleted with the chat like an attachment, and still shows after the sandbox is gone. The newest 3 versions of each file are kept. The chat gets a `livefile` event: `<path in the workspace>\n<stored file>\n<size>`.
3. **The panel** (`web/viewers.js`) fetches the version and draws it, or hands it to the add-on's viewer.

The watched kinds are the built-in ones (`.png .jpg .jpeg .gif .webp .csv`) plus the extensions and file name patterns of the viewers of the add-ons that are on (`liveExts` in `internal/server/viewers_api.go`). Markdown and text are not watched: agents edit them all the time in code repos, and the panel would keep jumping.

## Viewers are boxed in

Add-ons come from any repo, so a viewer is treated as untrusted code:

1. **Its own throwaway origin.** It runs in `<iframe sandbox="allow-scripts">` without `allow-same-origin`. It cannot read Unire's cookies, storage or page, and its requests carry no login.
2. **No network.** Its files are served with `Content-Security-Policy: sandbox allow-scripts; default-src 'none'; script-src/style-src/img-src/font-src` limited to its own folder (plus `data:`/`blob:` for images and fonts); `connect-src 'none'; form-action 'none'; base-uri 'none'; frame-ancestors 'self'`. It cannot fetch, submit forms or navigate; libraries must be in the add-on folder.
3. **A fixed message channel.** The page only accepts messages from that frame (`event.source`) of the types below. Labels and quotes are treated as text.

Viewer files are served at `/addon-viewers/<key>/<add-on>/viewer/...` without the login (the frame sends no cookie). `<key>` is random and made when Unire starts, and only a signed-in page learns it (`GET /api/viewers`), so the code of add-ons from a private source is not open to anyone who guesses the address. Only files in the add-on's `viewer/` folder are served, and only while the add-on is on. The page's own policy allows frames from itself (`frame-src 'self'`).

## Messages (protocol 1)

Every message is `{ "unire": 1, "type": ..., ... }`.

Unire to the viewer:

| type | fields |
|---|---|
| `theme` | `mode` (`light` or `dark`), `colors` (`text`, `background`) |
| `file` | `name`, `path`, `version` (changes with each version), `bytes` (ArrayBuffer), `previous` (ArrayBuffer of the version before, or null), `final` |

The viewer to Unire:

| type | fields | effect |
|---|---|---|
| `ready` | | sent once loaded; Unire answers with `theme` and `file` |
| `reference` | `label` (up to 80 characters), `quote` (up to 500) | adds a reference to the message box |
| `problem` | `message` | shows "Couldn't show this file" above the viewer |

## Making a viewer

In the add-on's `addon.json`:

```json
"viewers": [
  { "id": "office", "name": "Office documents",
    "extensions": [".docx", ".xlsx", ".pptx"], "entry": "viewer/index.html" }
]
```

- `extensions` may also hold **file name patterns**, for a common extension that is only wanted under one name: `"unire-report*.json"` (only `*` and `?` are wildcards; the name is matched without its folders, case-insensitively, and must start with a letter or digit, so a pattern cannot claim every `.json`). The `test-report` add-on uses it for the report its `unire-report` command writes (`MatchesFile` in `addons/viewers.go`, `viewerClaims` in `web/viewers.js`, `liveFind` in `internal/workflow/livefiles.go`).
- Up to 4 viewers per add-on and 20 extensions each; `entry` is an `.html` file in `viewer/` (default `viewer/index.html`). Mistakes are listed as problems of the source in Settings.
- The `viewer/` folder is not part of the sandbox image or the agent's skill, so changing a viewer never rebuilds the image.
- An add-on with an `addon.json` and a `viewer/` folder is an add-on even without `SKILL.md` or `install.sh`.
- If two add-ons that are on claim one extension, the first wins.
- Test it in a browser with a page that frames it with `sandbox="allow-scripts"` and posts it a `file` message; serve the viewer with the policy above to catch anything that needs the network.

## Later steps

Only when an add-on needs them:

1. **Render in the sandbox.** An add-on declares commands in `addon.json` (for example `unire-office preview`) that a viewer may ask Unire to run on the current file, to get exact page pictures from LibreOffice. The viewer only picks from declared commands.
2. **Panel tabs** of an add-on's own, with the same frame and channel.
3. **Settings** an add-on declares, stored by Unire and passed to its viewer.

## Limits

- Live files are only those under `/workspace`; a document saved in `/tmp` is not shown (the office skill tells the agent to save under `/workspace`).
- Reference text is added only when the message box is usable (while a steerable agent works, or after the turn).
- The page learns of new versions by polling the turn's log, like the rest of the chat.
