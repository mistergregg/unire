# Add-on viewers (design, proposed)

Status: proposal, nothing here is built yet. This is the first step of letting add-ons do more than set up the sandbox: an add-on can ship a **viewer** that shows a kind of file in the chat side panel, and Unire shows the file live while the agent works on it.

The first user is the `office` add-on: you ask for a Word or Excel file, the side panel opens on it, and it refreshes each time the agent saves, so you watch the document fill in. You then ask for changes in the chat. Nobody edits the document in the panel; it is a viewer.

## Goals

- **Live.** When the agent saves a file that a viewer can show, the side panel opens on it and refreshes on each later save.
- **Add-ons own the viewers.** Office, 3D models, CAD boards and the like are viewers in their add-ons. Turning an add-on off removes its viewer. Unire itself only has tiny viewers everyone needs (images, text, markdown, CSV).
- **Safe with add-ons from strangers.** Unire will be open source, and add-on sources are any repo. A viewer must not be able to read the owner's login, other chats, tokens, or send anything off the machine.
- **Small first step.** Only what the office viewer needs. More add-on powers come later, each when a real add-on needs it (see *Later steps*).

## Not goals (for now)

- Editing documents in the panel (Collabora/OnlyOffice). Considered and dropped: needs an extra server that most people do not have, and users ask the agent for changes rather than editing.
- Add-on code on Unire's server. Add-on code runs in the sandbox (as today) or in a boxed-in frame in the browser (new). Never in the Unire process.
- Add-ons adding pages, nav items or settings. Later, if needed.

## How it fits together

```
 sandbox (agent)            Unire server                       browser
 ───────────────            ────────────                       ───────
 agent saves report.docx
            ── poll while the turn runs ──▶ new version found
                                           copy into <data>/live-files
                                           ── chat state says "report.docx v3" ──▶
                                                                 Files tab lists it, panel opens
                                                                 fetches v3 (logged in)
                                                                 ── postMessage(bytes) ──▶ [ add-on viewer frame ]
                                                                 ◀── "reference: Section 2, ¶3" ──
                                                                 chip added to the message box
```

### 1. Finding changed files (server)

The workspace is a Docker volume, so the server sees it only through the sandbox, as `unire share` does today (`internal/workflow/share.go` reads files with `sb.Exec`).

- While a turn runs, the worker checks the workspace every 2 seconds for files whose extension has a viewer (built-in, or from an add-on that is on): one `find /workspace -newer <stamp> ...` per check, skipping `.git`, `node_modules`, hidden folders, the skills folders and office lock files (`~$*`, `.~lock*`).
- A file counts as saved when its size and modified time are the same on two checks in a row, so a half-written file is never shown.
- Each new version is copied to `<data>/live-files/<conversation>/` (next to attachments), up to a size cap (20 MB per file, a few versions kept per file, removed with the chat). Copying means the panel still works after the turn ends, when the sandbox may be gone, and keeps the previous version for "what changed".
- The chat's state (what the page already polls) gets a list: path, version, size, time, and which viewer shows it.

### 2. The panel (Unire's page)

- Live files join the **Files** tab list next to shared files, with a "live" marker while the turn runs. The existing file viewer area (`#side-file-viewer`) shows them.
- The first live file of a turn opens the panel on it, unless the owner closed the panel in this chat; then only the Files badge counts up. On phones it never opens by itself.
- On a new version the page fetches it (`GET /api/sessions/{id}/live-files/{n}/{version}`, logged in, served as a download, like attachments) and passes the bytes to the viewer. The viewer is not reloaded, so it keeps its scroll position.
- The header has **Download** and the version ("saved 12s ago, v3").

### 3. The viewer frame (security)

A viewer is a folder of static files in the add-on (`viewer/index.html` plus its scripts and styles). It runs in an iframe that is boxed in three ways:

1. **Its own throwaway origin.** `<iframe sandbox="allow-scripts">` without `allow-same-origin`: the frame's origin is opaque, so it cannot read Unire's cookies, local storage or the page around it. The login cookie is `SameSite=Strict`, so it is not sent for the frame's requests either.
2. **No network.** Viewer files are served with `Content-Security-Policy: sandbox allow-scripts; default-src 'none'; script-src <viewer path>; style-src <viewer path> 'unsafe-inline'; img-src <viewer path> data: blob:; font-src <viewer path>; connect-src 'none'; form-action 'none'`. It cannot fetch, open sockets, submit forms, open pop-ups or navigate the page. Everything it gets comes through messages from Unire, and its libraries must be in the add-on folder (no CDNs).
3. **A small fixed message channel.** Unire only accepts messages whose `event.source` is that frame, and only the types below. Anything else is ignored.

Because the frame sends no cookies, the viewer's own files are served without the login, under a path with the add-on source's commit and a random per-install secret: `/addon-files/<secret>/<addon>/<commit>/viewer/...`. That is fine for public add-ons; for a private source it means anyone who has that exact URL can read its viewer code (not data). The page's own CSP gets `frame-src` for that path.

### 4. Messages

Version 1 has five message types. Each message is `{ "unire": 1, "type": ..., ... }`.

Unire to viewer:

| type | fields | when |
|---|---|---|
| `file` | `name`, `path`, `version`, `bytes` (ArrayBuffer), `previous` (ArrayBuffer or null), `final` (bool) | on open and on each new version; `previous` lets the viewer highlight what changed |
| `theme` | `mode` (`light`/`dark`), `colors` (a few CSS colors) | on open and when the theme changes |

Viewer to Unire:

| type | fields | effect |
|---|---|---|
| `ready` | | the frame loaded; Unire sends `theme` and `file` |
| `reference` | `label` (short, e.g. "Sheet1!B4"), `quote` (up to 500 chars) | adds a chip to the message box; the owner sees it and can remove it; never sends anything by itself |
| `problem` | `message` | shows "couldn't show this file" with the message, and the Download button |

Labels and quotes are shown as text, never as HTML.

### 5. `addon.json`

```json
{
  "name": "Office documents",
  "viewers": [
    {
      "id": "office",
      "name": "Office documents",
      "extensions": [".docx", ".xlsx", ".pptx"],
      "entry": "viewer/index.html"
    }
  ]
}
```

- An add-on with an `addon.json` that has `viewers` is an add-on even without a `SKILL.md` or `install.sh` (`isAddon` in `addons/load.go`).
- `viewer/` is not copied into the image (added to `notInImage` in `addons/addons.go`), so changing a viewer never rebuilds the sandbox image, like `SKILL.md` today.
- If two add-ons that are on claim the same extension, the first in the list wins and the Add-ons card says so. Built-in viewers lose to add-on viewers.
- The Add-ons card shows what each add-on adds: "Shows .docx, .xlsx and .pptx files in the side panel", next to the install script it shows today.

## The office viewer (in `unire-addons`)

- `office/viewer/` draws the file in the browser: Word with `docx-preview`, Excel with SheetJS as a table with sheet tabs. PowerPoint shows the slide text and the Download button until the sandbox render step exists (*Later steps*). Libraries and their licenses to be checked before vendoring.
- What changed: compare with `previous` and briefly highlight new or changed paragraphs and cells.
- Click a paragraph or cell to send a `reference` ("Section 2, paragraph 3" or "Budget!C7").
- `office/SKILL.md` gets one line: save the file after each section or sheet, not only at the end, so the owner can watch it grow.

## Built-in viewers (in Unire)

Images, plain text, markdown and CSV, drawn by Unire's own page as the shared-file viewer does today. Same live-file flow, no frame.

## What does not change

- `unire share` and shared-file cards work as now, with or without viewers.
- The Preview tab (running apps) is separate and unchanged.
- Add-ons without viewers behave as they do today, and their image hashes do not change.

## Later steps (only when an add-on needs them)

1. **Render in the sandbox.** An add-on declares commands in `addon.json` (for example `unire-office preview-pages {file} {out}`), and the viewer may ask Unire to run one on the current file and get the result (pages as PNG). The viewer only picks from declared commands; it never sends a command line. That gives exact Word and PowerPoint pages with LibreOffice, and 3D thumbnails.
2. **Panel tabs.** An add-on adds its own side-panel tab (for example a print queue), same frame and channel.
3. **Settings.** An add-on declares a few settings fields that Unire stores and passes to its viewer.

Each one adds message types under the same version number, or bumps it if the meaning changes.

## Work, in order

1. Server: live-file polling, copies in `<data>/live-files`, the list in the chat state, the download route. Tests: half-written files are skipped, versions, size cap, cleanup when a chat is deleted.
2. Page: live files in the Files tab, auto-open rules, built-in viewers.
3. Add-ons: the `viewers` field, `notInImage`, the viewer file route and CSP, the frame and message channel, the Add-ons card text. Tests: CSP headers, unknown messages ignored, the frame cannot read cookies (checked in headless Chromium).
4. `unire-addons`: the office viewer and the `SKILL.md` line.

Steps 1 and 2 already give live images, text and CSV with no add-on. Step 3 is the add-on system. Step 4 is the office viewer.

## Open questions

- **Poll interval vs. cost.** 2 seconds means one `find` per check in the sandbox while a turn runs. Expected to be cheap, but measure on a big repo.
- **Private add-on sources.** Viewer code served without the login is readable by anyone with the URL. Alternative: the page fetches the viewer files with the login and builds the frame from `blob:` URLs. More work; decide when someone uses a private source with a viewer.
- **`'self'` in a sandboxed frame.** Browsers differ in what `'self'` means inside an opaque origin, which is why the CSP above names the viewer path. Confirm in Chromium, Firefox and Safari in step 3.
