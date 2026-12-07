// Settings, Web search (see docs/web-search.md): the two priority lists, search
// providers and page readers, that Unire tries from the top for `unire search` and
// `unire fetch`. Rows are ordered by dragging the handle or with the arrows (which
// also work from the keyboard); the eye turns a row on or off and greys it out.
// Nothing is saved until Save; "Try it" uses what is saved.
// Needs app.js: $, el, api, guarded, banner, iconSvg.

let ws = null; // {search: [row], fetch: [row], kinds}
let wsDrag = null; // the row being dragged: {list, from}

// The fields each kind of provider asks for. A "key" is a secret: it is never
// sent back, so the box stays empty and says whether one is saved.
const WS_FIELDS = {
  searxng: [["url", "Server address", "http://192.168.1.5:8080"]],
  google: [["key", "API key"], ["cx", "Search engine id"]],
  ollama: [["key", "ollama.com API key"]],
  jina: [["url", "Reader address", "http://192.168.1.5:3000"], ["key", "API key (optional)"]],
};
const WS_NEEDS_URL = { searxng: "the address of the SearXNG server", jina: "the address of the Jina reader" };

async function loadWebSearch() {
  fillWebSearch(await api("GET", "/api/websearch"));
}

function wsRowFrom(p) {
  return { id: p.id, kind: p.kind, name: p.name || "", enabled: !!p.enabled, url: p.url || "", cx: p.cx || "",
    hasKey: !!p.hasKey, ready: !!p.ready, why: p.why || "", label: p.label, key: "", removeKey: false, isNew: false };
}

function fillWebSearch(r) {
  ws = { search: (r.search || []).map(wsRowFrom), fetch: (r.fetch || []).map(wsRowFrom), kinds: r.kinds || { search: {}, fetch: {} } };
  $("ws-count").value = r.count;
  $("ws-safe").checked = !!r.safeSearch;
  $("ws-lang").value = r.language || "";
  $("ws-timeout").value = r.timeoutSeconds;
  $("ws-chars").value = r.maxChars;
  for (const list of ["search", "fetch"]) {
    $("ws-" + list + "-kind").replaceChildren(...Object.entries(ws.kinds[list]).map(([k, label]) => el("option", { value: k }, label)));
  }
  $("ws-status").textContent = r.offered
    ? "Agents get the search and fetch tools in every chat."
    : "Agents do not get the tools yet: turn on the Web search add-on above, or set up a search provider here (one that shows ready).";
  wsDirty(false);
  renderWSList("search");
  renderWSList("fetch");
}

function wsDirty(on) {
  $("ws-note").textContent = on
    ? "Unsaved changes. Save first: Try it below uses what is saved."
    : "Drag a row by its handle, or use the arrows, to change the order. The eye turns a provider on or off without losing its settings.";
}

// Updates only the status words (the built-in search takes a while to start),
// leaving what is being typed alone.
async function refreshWSStatus() {
  if (!ws) return;
  let r;
  try { r = await api("GET", "/api/websearch"); } catch { return; }
  for (const list of ["search", "fetch"]) {
    for (const p of r[list] || []) {
      const mine = ws[list].find((x) => x.id === p.id && !x.isNew);
      if (!mine) continue;
      mine.ready = !!p.ready;
      mine.why = p.why || "";
      mine.hasKey = !!p.hasKey;
      const span = document.querySelector('[data-ws-status="' + list + "/" + p.id + '"]');
      if (span) wsStatusFill(span, mine);
    }
  }
  $("ws-status").textContent = r.offered
    ? "Agents get the search and fetch tools in every chat."
    : "Agents do not get the tools yet: turn on the Web search add-on above, or set up a search provider here (one that shows ready).";
}

function wsStatusFill(span, p) {
  let text = p.ready ? "ready" : p.why || "not ready";
  let cls = p.ready ? "ready" : "bad";
  if (p.isNew) { text = "not saved yet"; cls = "off"; }
  else if (!p.enabled) { text = "off"; cls = "off"; }
  span.textContent = text;
  span.className = "ws-status " + cls;
}

function wsChanged() { wsDirty(true); }

function renderWSList(list) {
  const box = $("ws-" + list);
  const rows = ws[list];
  if (!rows.length) {
    box.replaceChildren(el("p", { class: "muted small ws-empty" }, list === "search" ? "No search provider: agents cannot search the web." : "No page reader: agents cannot read pages."));
    return;
  }
  box.replaceChildren(...rows.map((p, i) => wsRow(list, p, i)));
}

function wsMove(list, from, to) {
  const rows = ws[list];
  if (to < 0 || to >= rows.length || from === to) return;
  const [item] = rows.splice(from, 1);
  rows.splice(to, 0, item);
  wsChanged();
  renderWSList(list);
}

function wsRow(list, p, i) {
  const rows = ws[list];
  const row = el("div", { class: "ws-row" + (p.enabled ? "" : " off"), role: "listitem", "data-ws-row": list + "/" + p.id });

  const grip = el("span", { class: "ws-grip", title: "Drag to change the order" });
  grip.innerHTML = iconSvg("grip");
  // Only the handle starts a drag, so text in the fields can still be selected.
  grip.addEventListener("pointerdown", () => { row.draggable = true; });
  row.addEventListener("dragstart", (e) => {
    wsDrag = { list, from: i };
    e.dataTransfer.effectAllowed = "move";
    e.dataTransfer.setData("text/plain", p.id);
    row.classList.add("dragging");
  });
  row.addEventListener("dragend", () => {
    wsDrag = null;
    row.draggable = false;
    row.classList.remove("dragging");
    document.querySelectorAll(".ws-row.over").forEach((n) => n.classList.remove("over"));
  });
  row.addEventListener("dragover", (e) => {
    if (!wsDrag || wsDrag.list !== list) return;
    e.preventDefault();
    e.dataTransfer.dropEffect = "move";
    row.classList.add("over");
  });
  row.addEventListener("dragleave", () => row.classList.remove("over"));
  row.addEventListener("drop", (e) => {
    if (!wsDrag || wsDrag.list !== list) return;
    e.preventDefault();
    const from = wsDrag.from;
    wsDrag = null;
    wsMove(list, from, i);
  });

  const num = el("span", { class: "ws-num", title: "Tried " + (i === 0 ? "first" : "after " + i + " other" + (i === 1 ? "" : "s")) }, String(i + 1));

  const eye = el("button", { type: "button", class: "icon-btn ws-eye", "aria-pressed": String(p.enabled),
    "aria-label": (p.enabled ? "Turn off " : "Turn on ") + p.label, title: p.enabled ? "On: click to turn off" : "Off: click to turn on" });
  eye.innerHTML = iconSvg(p.enabled ? "eye" : "eyeOff");
  eye.addEventListener("click", () => { p.enabled = !p.enabled; wsChanged(); renderWSList(list); });

  const status = el("span", { "data-ws-status": list + "/" + p.id });
  wsStatusFill(status, p);
  const body = el("div", { class: "ws-body" }, el("div", { class: "ws-title" }, el("strong", {}, p.label), status));
  const fields = WS_FIELDS[p.kind] || [];
  if (fields.length) {
    const grid = el("div", { class: "ws-fields" });
    for (const [key, label, hint] of fields) {
      const id = "ws-f-" + list + "-" + p.id + "-" + key;
      const isKey = key === "key";
      const input = el("input", { id, type: isKey ? "password" : "text", autocomplete: "off", spellcheck: "false", autocapitalize: "off" });
      if (isKey) input.placeholder = p.hasKey ? "saved: leave empty to keep it" : "";
      else { input.placeholder = hint || ""; input.value = p[key] || ""; }
      input.addEventListener("input", () => { p[key] = input.value; wsChanged(); });
      const wrap = el("div", {}, el("label", { class: "label", for: id }, label), input);
      if (isKey && p.hasKey) {
        const rm = el("input", { type: "checkbox", id: id + "-remove" });
        rm.checked = p.removeKey;
        rm.addEventListener("change", () => { p.removeKey = rm.checked; wsChanged(); });
        wrap.append(el("label", { class: "muted small ws-remove-key" }, rm, " remove the saved key"));
      }
      grid.append(wrap);
    }
    body.append(grid);
  }

  const mk = (cls, icon, label, onclick, disabled) => {
    const b = el("button", { type: "button", class: "icon-btn " + cls, "aria-label": label + " " + p.label, title: label });
    b.innerHTML = iconSvg(icon);
    b.disabled = !!disabled;
    b.addEventListener("click", onclick);
    return b;
  };
  const focusAfter = (cls) => {
    const again = document.querySelector('[data-ws-row="' + list + "/" + p.id + '"] .' + cls);
    if (again) again.focus();
  };
  const actions = el("div", { class: "ws-actions" },
    mk("ws-up", "up", "Move up", () => { wsMove(list, i, i - 1); focusAfter("ws-up"); }, i === 0),
    mk("ws-down", "down", "Move down", () => { wsMove(list, i, i + 1); focusAfter("ws-down"); }, i === rows.length - 1),
    mk("ws-del", "close", "Remove", () => { rows.splice(i, 1); wsChanged(); renderWSList(list); }));

  row.append(grip, num, eye, body, actions);
  return row;
}

// A new row gets an id that no row in either list has: both lists share the vault
// name websearch.<id> for a key.
function wsNewId(kind) {
  const used = new Set([...ws.search, ...ws.fetch].map((p) => p.id));
  let id = kind, n = 2;
  while (used.has(id)) id = kind + "-" + n++;
  return id;
}

function wsAdd(list) {
  const kind = $("ws-" + list + "-kind").value;
  if (!kind) return;
  ws[list].push({ id: wsNewId(kind), kind, name: "", enabled: true, url: "", cx: "", hasKey: false, ready: false, why: "",
    label: ws.kinds[list][kind], key: "", removeKey: false, isNew: true });
  wsChanged();
  renderWSList(list);
}
$("ws-search-add").addEventListener("click", () => wsAdd("search"));
$("ws-fetch-add").addEventListener("click", () => wsAdd("fetch"));

$("ws-form").addEventListener("submit", (e) => {
  e.preventDefault();
  guarded($("ws-submit"), async () => {
    const keys = {}, clearKeys = [];
    const strip = (p) => {
      if (p.enabled && WS_NEEDS_URL[p.kind] && !p.url.trim()) {
        throw new Error(p.label + " needs " + WS_NEEDS_URL[p.kind] + ". Fill it in, or turn it off with the eye.");
      }
      const o = { id: p.id, kind: p.kind, enabled: p.enabled };
      if (p.name) o.name = p.name;
      if (p.url.trim()) o.url = p.url.trim();
      if (p.cx.trim()) o.cx = p.cx.trim();
      if (p.removeKey) clearKeys.push(p.id);
      else if (p.key.trim()) keys[p.id] = p.key.trim();
      return o;
    };
    const body = {
      search: ws.search.map(strip), fetch: ws.fetch.map(strip), keys, clearKeys,
      count: Number($("ws-count").value), safeSearch: $("ws-safe").checked, language: $("ws-lang").value.trim(),
      timeoutSeconds: Number($("ws-timeout").value), maxChars: Number($("ws-chars").value),
    };
    fillWebSearch(await api("PUT", "/api/websearch", body));
    banner("Web search settings saved.");
  });
});

function wsTry(tool, input, button) {
  const out = $("ws-test-out");
  guarded(button, async () => {
    const args = input.value.trim();
    if (!args) throw new Error(tool === "search" ? "Type something to search for first." : "Type a page address first.");
    out.hidden = false;
    out.textContent = "Working...";
    try {
      out.textContent = (await api("POST", "/api/websearch/test", { tool, args })).answer;
    } catch (e) {
      out.hidden = true;
      throw e;
    }
  });
}
$("ws-test-q-btn").addEventListener("click", () => wsTry("search", $("ws-test-q"), $("ws-test-q-btn")));
$("ws-test-u-btn").addEventListener("click", () => wsTry("fetch", $("ws-test-u"), $("ws-test-u-btn")));
for (const [input, btn] of [["ws-test-q", "ws-test-q-btn"], ["ws-test-u", "ws-test-u-btn"]]) {
  $(input).addEventListener("keydown", (e) => { if (e.key === "Enter") { e.preventDefault(); $(btn).click(); } });
}
