"use strict";

// Live files: documents the agent saves while it works show in the side panel
// and refresh on each save (docs/addon-viewers.md). A "livefile" event is
// "<path in the workspace>\n<stored file>\n<size>"; the file is one of the turn's
// attachments. Images and CSV are drawn here. Other kinds go to a viewer of an
// add-on that is on: a frame with sandbox="allow-scripts" (no allow-same-origin),
// so it cannot reach the login, this page or other chats, and its files are
// served with a policy that blocks all network use (viewers_api.go). It gets the
// file by postMessage and can only send back the messages handled below.

const VIEWER_PROTOCOL = 1;
let viewerList = null;       // add-on viewers: [{addon, id, name, extensions, url}]
let viewerListLoading = null;
let liveShown = null;         // what the side viewer shows: { name, frame, version }

function loadViewerList(force) {
  if (viewerList && !force) return Promise.resolve(viewerList);
  if (viewerListLoading) return viewerListLoading;
  viewerListLoading = api("GET", "/api/viewers")
    .then((r) => { viewerList = (r && r.viewers) || []; return viewerList; })
    .catch(() => { viewerList = viewerList || []; return viewerList; })
    .finally(() => { viewerListLoading = null; });
  return viewerListLoading;
}

const extOf = (name) => {
  const i = name.lastIndexOf(".");
  return i < 0 ? "" : name.slice(i).toLowerCase();
};

// A viewer claims an extension (".docx") or a file name pattern ("unire-report*.json").
function viewerClaims(entry, name) {
  const base = name.slice(name.lastIndexOf("/") + 1).toLowerCase();
  if (!/[*?]/.test(entry)) return extOf(base) === entry;
  const re = new RegExp("^" + entry.replace(/[.+^${}()|[\]\\]/g, "\\$&").replace(/\*/g, ".*").replace(/\?/g, ".") + "$");
  return re.test(base);
}

function viewerFor(name) {
  return (viewerList || []).find((v) => v.extensions.some((e) => viewerClaims(e, name))) || null;
}

const LIVE_IMAGES = [".png", ".jpg", ".jpeg", ".gif", ".webp"];

// liveFileEvent records a saved version and, while the agent works, brings the
// panel to it: once per turn, never on a phone, and not if the owner closed the
// panel since.
function liveFileEvent(t, e) {
  const [path, rest] = splitEvent(e.text);
  const [file, size] = splitEvent(rest);
  if (!path || !file) return;
  const url = "/api/sessions/" + encodeURIComponent(t.s.id) + "/attachments/" + encodeURIComponent(file);
  const prev = sessionFiles.get(path);
  const versions = prev && prev.kind === "live" ? prev.versions.slice(-2) : [];
  versions.push({ url, size: Number(size) || 0, ts: e.ts });
  const entry = { name: path, kind: "live", versions, ext: extOf(path), running: !isFinished(t.s.status) };
  registerSideFile(entry);
  liveCard(t, entry);

  const fresh = t.seen && !isFinished(t.s.status);
  if (liveShown && liveShown.name === path && !$("side-file-viewer").hidden) {
    showLiveVersion(entry); // already on screen: refresh in place
  } else if (fresh && !t.liveOpened && window.innerWidth > 800 && !liveClosedByOwner) {
    t.liveOpened = true;
    viewSideFile(path);
  }
}

// A line in the turn for each live file, replaced by the newest version.
function liveCard(t, entry) {
  const view = el("button", { type: "button", class: "tiny" }, "View");
  view.addEventListener("click", () => viewSideFile(entry.name));
  const v = entry.versions[entry.versions.length - 1];
  const card = el("div", { class: "share-card live-card" },
    el("div", { class: "live-card-row" },
      el("span", { class: "share-name" }, entry.name),
      el("span", { class: "muted" }, " · " + liveSize(v.size) + " · version " + entry.versions.length),
      el("span", { class: "actions" }, view)));
  card.dataset.livepath = entry.name;
  const older = [...t.shareBox.children].find((c) => c.dataset.livepath === entry.name);
  if (older) older.replaceWith(card);
  else t.shareBox.append(card);
}

function liveSize(n) {
  return n >= 1 << 20 ? (n / (1 << 20)).toFixed(1) + " MB" : Math.max(1, Math.round(n / 1024)) + " KB";
}

function liveSubtitle(file) {
  const v = file.versions[file.versions.length - 1];
  const when = v.ts ? new Date(v.ts * 1000).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" }) : "";
  return "Saved" + (when ? " " + when : "") + " · " + liveSize(v.size);
}

// The owner closed the panel: do not open it again by itself in this chat.
let liveClosedByOwner = false;
function resetLiveFiles() {
  liveShown = null;
  liveClosedByOwner = false;
}

async function fetchBytes(url) {
  const r = await fetch(url, { credentials: "same-origin" });
  if (!r.ok) throw new Error("could not load the file (" + r.status + ")");
  return r.arrayBuffer();
}

// showLiveFile fills the side viewer for a live file (called by viewSideFile).
function showLiveFile(file, actions, bodyBox) {
  const save = el("button", { type: "button", class: "tiny" }, "Download");
  save.addEventListener("click", async () => {
    const v = file.versions[file.versions.length - 1];
    try { download(file.name.split("/").pop(), new Blob([await fetchBytes(v.url)])); } catch (_) {}
  });
  const sub = el("span", { class: "muted small live-sub" }, liveSubtitle(file));
  actions.append(sub, save);
  liveShown = { name: file.name, frame: null, version: -1, sub };
  bodyBox.replaceChildren(el("div", { class: "muted" }, "Loading…"));
  loadViewerList().then(() => {
    if (!liveShown || liveShown.name !== file.name) return;
    const viewer = viewerFor(file.name);
    if (viewer) {
      const frame = el("iframe", {
        class: "addon-viewer-frame", src: viewer.url, title: viewer.name,
        sandbox: "allow-scripts", referrerpolicy: "no-referrer",
      });
      liveShown.frame = frame;
      liveShown.viewer = viewer;
      bodyBox.replaceChildren(frame);
    } else {
      showLiveVersion(file);
    }
  });
}

// showLiveVersion draws the newest version: sends it to the viewer frame, or
// draws it here.
async function showLiveVersion(file) {
  if (!liveShown || liveShown.name !== file.name) return;
  const n = file.versions.length - 1;
  if (liveShown.sub) liveShown.sub.textContent = liveSubtitle(file);
  if (liveShown.frame) {
    if (liveShown.ready) sendLiveFile(file);
    return;
  }
  const v = file.versions[n];
  const box = $("side-viewer-body");
  if (LIVE_IMAGES.includes(file.ext)) {
    const img = el("img", { class: "share-img", src: v.url, alt: file.name });
    box.replaceChildren(img);
    return;
  }
  if (file.ext === ".csv") {
    try {
      const text = new TextDecoder().decode(await fetchBytes(v.url));
      if (!liveShown || liveShown.name !== file.name) return;
      box.replaceChildren(csvTable(text));
    } catch (err) {
      box.replaceChildren(el("div", { class: "muted" }, String(err.message || err)));
    }
    return;
  }
  box.replaceChildren(el("div", { class: "muted" }, "No viewer for this kind of file is turned on. Use Download to open it."));
}

async function sendLiveFile(file) {
  const shown = liveShown;
  if (!shown || !shown.frame || !shown.frame.contentWindow) return;
  const n = file.versions.length - 1;
  const v = file.versions[n];
  try {
    const bytes = await fetchBytes(v.url);
    let previous = null;
    if (n > 0) {
      try { previous = await fetchBytes(file.versions[n - 1].url); } catch (_) {}
    }
    if (liveShown !== shown || !shown.frame.contentWindow) return;
    const msg = {
      unire: VIEWER_PROTOCOL, type: "file", name: file.name.split("/").pop(), path: file.name,
      version: v.url, bytes, previous, final: !file.running,
    };
    // The frame's origin is opaque ("null"), so "*" is the only target there is;
    // the frame is ours and nothing else can be in it (sandbox, no navigation).
    shown.frame.contentWindow.postMessage(msg, "*", previous ? [bytes, previous] : [bytes]);
  } catch (err) {
    showViewerProblem(String(err.message || err));
  }
}

function viewerTheme() {
  const root = document.documentElement;
  const mode = root.dataset.theme || (window.matchMedia && matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light");
  const cs = getComputedStyle(document.body);
  return { unire: VIEWER_PROTOCOL, type: "theme", mode, colors: { text: cs.color, background: cs.backgroundColor } };
}

function showViewerProblem(text) {
  const box = $("side-viewer-body");
  if (!box) return;
  let note = box.querySelector(".viewer-problem");
  if (!note) {
    note = el("div", { class: "viewer-problem muted small" });
    box.prepend(note);
  }
  note.textContent = "Couldn't show this file: " + text.slice(0, 300) + " Use Download to open it.";
}

// addReference puts what the owner pointed at in the viewer into the message box,
// as plain text they can edit or remove. Nothing is sent by itself.
function addReference(label, quote) {
  const box = $("reply-text");
  if (!box || box.disabled) return;
  const what = [label, quote ? '"' + quote + '"' : ""].filter(Boolean).join(", ");
  let line = "In " + (liveShown ? liveShown.name : "the file") + (what ? " (" + what + ")" : "") + ": ";
  const sep = box.value && !box.value.endsWith("\n") ? "\n" : "";
  const room = (Number(box.maxLength) > 0 ? box.maxLength : 20000) - box.value.length - sep.length;
  if (room <= 0) return;
  line = line.slice(0, room);
  box.value += sep + line;
  box.dispatchEvent(new Event("input", { bubbles: true }));
  box.focus();
  box.setSelectionRange(box.value.length, box.value.length);
}

window.addEventListener("message", (e) => {
  const shown = liveShown;
  if (!shown || !shown.frame || e.source !== shown.frame.contentWindow) return;
  const m = e.data;
  if (!m || typeof m !== "object" || m.unire !== VIEWER_PROTOCOL || typeof m.type !== "string") return;
  const str = (v, max) => (typeof v === "string" ? v.replace(/[\u0000-\u001f\u007f]+/g, " ").trim().slice(0, max) : "");
  if (m.type === "ready") {
    shown.ready = true;
    shown.frame.contentWindow.postMessage(viewerTheme(), "*");
    const file = sessionFiles.get(shown.name);
    if (file) sendLiveFile(file);
  } else if (m.type === "reference") {
    addReference(str(m.label, 80), str(m.quote, 500));
  } else if (m.type === "problem") {
    showViewerProblem(str(m.message, 300));
  }
});

// Tell an open viewer when the theme changes.
new MutationObserver(() => {
  if (liveShown && liveShown.ready && liveShown.frame && liveShown.frame.contentWindow) {
    liveShown.frame.contentWindow.postMessage(viewerTheme(), "*");
  }
}).observe(document.documentElement, { attributes: true, attributeFilter: ["data-theme", "data-scheme"] });

// csvTable draws the first rows of a CSV file as a table.
function csvTable(text) {
  const rows = [];
  let row = [], cell = "", q = false;
  for (let i = 0; i < text.length && rows.length < 500; i++) {
    const c = text[i];
    if (q) {
      if (c === '"' && text[i + 1] === '"') { cell += '"'; i++; }
      else if (c === '"') q = false;
      else cell += c;
    } else if (c === '"') q = true;
    else if (c === ",") { row.push(cell); cell = ""; }
    else if (c === "\n" || c === "\r") {
      if (c === "\r" && text[i + 1] === "\n") i++;
      row.push(cell); rows.push(row); row = []; cell = "";
    } else cell += c;
  }
  if (cell || row.length) { row.push(cell); rows.push(row); }
  const table = el("table", { class: "live-csv" });
  rows.forEach((r, i) => {
    table.append(el("tr", {}, ...r.slice(0, 50).map((c) => el(i === 0 ? "th" : "td", {}, c))));
  });
  return el("div", { class: "live-csv-wrap" }, table);
}
