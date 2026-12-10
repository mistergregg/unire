"use strict";

// Shared helpers and the git servers and settings pages. The sessions pages
// are in sessions.js, which loads after this file.

const $ = (id) => document.getElementById(id);

// Build DOM with textContent only, so server data is never parsed as HTML.
function el(tag, attrs, ...kids) {
  const n = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (k === "class") n.className = v;
    else if (k.startsWith("on")) n.addEventListener(k.slice(2), v);
    else n.setAttribute(k, v);
  }
  for (const k of kids) n.append(k);
  return n;
}

// A box for a secret (an API key, a token) that the browser must never fill in: a
// saved website password has no business here. The real value lives in the vault and
// is never sent back, so the box starts empty and its placeholder says whether one is
// saved. "autocomplete=off" is ignored for password fields, so: new-password, the
// password managers' ignore flags, and read-only until the box is used (a browser does
// not fill a read-only field).
function secretInput(attrs) {
  const input = el("input", Object.assign({
    type: "password", autocomplete: "new-password", spellcheck: "false", autocapitalize: "off",
    "data-lpignore": "true", "data-1p-ignore": "true", "data-form-type": "other", readonly: "",
  }, attrs || {}));
  const unlock = () => input.removeAttribute("readonly");
  input.addEventListener("focus", unlock);
  input.addEventListener("pointerdown", unlock);
  return input;
}

// ---- icons: small line icons. The markup is fixed text written here, never data. ----
const ICONS = {
  agents: '<rect x="4" y="8" width="16" height="11" rx="3"/><path d="M12 8V5M9 13h.01M15 13h.01M9 16.5h6"/><circle cx="12" cy="4" r="1"/>',
  memory: '<ellipse cx="12" cy="6" rx="7" ry="3"/><path d="M5 6v6c0 1.7 3.1 3 7 3s7-1.3 7-3V6M5 12v6c0 1.7 3.1 3 7 3s7-1.3 7-3v-6"/>',
  git: '<circle cx="6" cy="5" r="2"/><circle cx="6" cy="19" r="2"/><circle cx="18" cy="9" r="2"/><path d="M6 7v10M18 11c0 4-6 3-12 6"/>',
  settings: '<path d="M4 7h10M18 7h2M4 17h2M10 17h10"/><circle cx="16" cy="7" r="2"/><circle cx="8" cy="17" r="2"/>',
  box: '<path d="M12 3l8 4.5v9L12 21l-8-4.5v-9z"/><path d="M12 12l8-4.5M12 12v9M12 12L4 7.5"/>',
  alert: '<path d="M12 3l10 18H2z"/><path d="M12 10v5M12 18h.01"/>',
  shield: '<path d="M12 3l8 3v6c0 4.5-3.2 7.8-8 9-4.8-1.2-8-4.5-8-9V6z"/><path d="M9 12l2 2 4-4"/>',
  layers: '<path d="M12 3l9 5-9 5-9-5z"/><path d="M3 13l9 5 9-5"/>',
  monitor: '<rect x="3" y="4" width="18" height="12" rx="2"/><path d="M8 20h8M12 16v4"/>',
  sun: '<circle cx="12" cy="12" r="4"/><path d="M12 2v2M12 20v2M4.93 4.93l1.41 1.41M17.66 17.66l1.41 1.41M2 12h2M20 12h2M6.34 17.66l-1.41 1.41M19.07 4.93l-1.41 1.41"/>',
  clock: '<circle cx="12" cy="12" r="9"/><path d="M12 7v5l3 2"/>',
  tasks: '<path d="M9 11l3 3L22 4"/><path d="M21 12v7a2 2 0 01-2 2H5a2 2 0 01-2-2V5a2 2 0 012-2h11"/>',
  key: '<circle cx="8" cy="15" r="3.5"/><path d="M10.5 12.5L20 3M16 7l3 3"/>',
  bell: '<path d="M6 16v-5a6 6 0 0112 0v5l2 2H4z"/><path d="M10 21h4"/>',
  download: '<path d="M12 4v11M7 11l5 5 5-5M5 20h14"/>',
  search: '<circle cx="11" cy="11" r="6.5"/><path d="M20 20l-4-4"/>',
  eye: '<path d="M2 12s3.6-7 10-7 10 7 10 7-3.6 7-10 7S2 12 2 12z"/><circle cx="12" cy="12" r="3"/>',
  eyeOff: '<path d="M3 3l18 18"/><path d="M10.6 5.1A10 10 0 0112 5c6.4 0 10 7 10 7a17 17 0 01-3.2 4M6.5 6.6A17 17 0 002 12s3.6 7 10 7c1.6 0 3-.4 4.3-1"/><path d="M9.9 9.9a3 3 0 004.2 4.2"/>',
  grip: '<circle cx="9" cy="6" r="1"/><circle cx="15" cy="6" r="1"/><circle cx="9" cy="12" r="1"/><circle cx="15" cy="12" r="1"/><circle cx="9" cy="18" r="1"/><circle cx="15" cy="18" r="1"/>',
  up: '<path d="M6 15l6-6 6 6"/>',
  down: '<path d="M6 9l6 6 6-6"/>',
  zoomIn: '<path d="M15 3h6v6M9 21H3v-6M21 3l-7 7M3 21l7-7"/>',
  zoomOut: '<path d="M4 14h6v6M20 10h-6V4M14 10l-7 7M10 14l-7 7"/>',
  close: '<path d="M18 6L6 18M6 6l12 12"/>',
  share: '<circle cx="18" cy="5" r="3"/><circle cx="6" cy="12" r="3"/><circle cx="18" cy="19" r="3"/><line x1="8.59" y1="13.51" x2="15.42" y2="17.49"/><line x1="15.41" y1="6.51" x2="8.59" y2="10.49"/>',
  external: '<path d="M18 13v6a2 2 0 01-2 2H5a2 2 0 01-2-2V8a2 2 0 012-2h6"/><polyline points="15 3 21 3 21 9"/><line x1="10" y1="14" x2="21" y2="3"/>',
  palette: '<circle cx="13.5" cy="6.5" r=".5" fill="currentColor"/><circle cx="17.5" cy="10.5" r=".5" fill="currentColor"/><circle cx="8.5" cy="7.5" r=".5" fill="currentColor"/><circle cx="6.5" cy="12.5" r=".5" fill="currentColor"/><path d="M12 2C6.5 2 2 6.5 2 12s4.5 10 10 10c.9 0 1.6-.7 1.6-1.6 0-.4-.2-.8-.4-1.1-.3-.3-.4-.7-.4-1.1 0-.9.7-1.6 1.6-1.6H16c3.3 0 6-2.7 6-6 0-4.9-4.5-8.6-10-8.6z"/>',
};
const iconSvg = (name) => '<svg viewBox="0 0 24 24" aria-hidden="true">' + (ICONS[name] || "") + "</svg>";
function iconTile(name, small) {
  const t = el("span", { class: "icon-tile" + (small ? " sm" : "") });
  t.innerHTML = iconSvg(name);
  return t;
}
document.querySelectorAll("[data-icon]").forEach((n) => { n.innerHTML = iconSvg(n.dataset.icon); });

// ---- model picker: "Default", the agent's known models, or a name typed in ----
// The picker follows an agent: fill(agent, model) offers that agent's models (from
// GET /api/agents) and selects model; an empty model means the model saved for the
// agent on the Agents page, and the CLI's own default when none is saved. Pass
// defaultLabel to name that first option something else.
const OTHER_MODEL = "\u0000other";
function modelPicker(select, input, defaultLabel) {
  // The picker is narrow, so long names are cut off: the full one shows on hover.
  const sync = () => {
    input.hidden = select.value !== OTHER_MODEL;
    select.title = select.selectedOptions[0] ? select.selectedOptions[0].textContent : "";
  };
  select.addEventListener("change", () => { sync(); if (!input.hidden) input.focus(); });
  return {
    fill(agent, model) {
      const known = (agent && agent.models) || [];
      const saved = (agent && agent.defaultModel) || "";
      const first = defaultLabel ? defaultLabel(agent) : saved ? "Default model (" + saved + ")" : "Default model";
      select.replaceChildren(el("option", { value: "" }, first),
        ...known.map((m) => el("option", { value: m }, m)),
        el("option", { value: OTHER_MODEL }, "Other…"));
      model = model || "";
      const typed = model !== "" && !known.includes(model);
      select.value = typed ? OTHER_MODEL : model;
      input.value = typed ? model : "";
      sync();
    },
    // The model to send: "" for the model saved for the agent.
    value() { return select.value === OTHER_MODEL ? input.value.trim() : select.value; },
    set disabled(v) { select.disabled = v; input.disabled = v; },
  };
}

function agentOptionLabel(a) {
  if (a.loggedIn !== false) return a.label;
  return a.label + (a.endpoint ? " (not configured)" : " (not signed in)");
}

async function api(method, path, body) {
  const res = await fetch(path, {
    method,
    headers: { "Content-Type": "application/json", "X-Requested-With": "unire" },
    body: body === undefined ? undefined : JSON.stringify(body),
    credentials: "same-origin",
  });
  let data = {};
  try { data = await res.json(); } catch (_) { /* empty body */ }
  if (res.status === 401 && path !== "/api/login") { showAuth(true); throw new Error("Please log in again."); }
  if (!res.ok) throw new Error(data.error || "Request failed (" + res.status + ")");
  return data;
}

let bannerTimer;
function banner(msg, isError) {
  const b = $("banner");
  b.textContent = msg;
  b.className = "banner" + (isError ? " error" : "");
  b.hidden = !msg;
  clearTimeout(bannerTimer);
  if (msg && !isError) bannerTimer = setTimeout(() => { b.hidden = true; }, 5000);
}

// Runs an action with its button disabled. The banner is cleared first, not
// afterwards, so a success message the action sets stays visible.
async function guarded(button, fn) {
  if (button) button.disabled = true;
  banner("");
  try { await fn(); } catch (e) { banner(e.message, true); } finally { if (button) button.disabled = false; }
}

function ago(unix) {
  if (!unix) return "never";
  const s = Math.max(0, Math.floor(Date.now() / 1000 - unix));
  if (s < 90) return "just now";
  if (s < 5400) return Math.round(s / 60) + " min ago";
  if (s < 129600) return Math.round(s / 3600) + " h ago";
  return Math.round(s / 86400) + " days ago";
}

// ---- views ----
const VIEWS = ["auth", "sessions", "new", "session", "prs", "tasks", "task", "automations", "agents", "memory", "repomem", "servers", "settings", "health"];
const TAB_OF = { sessions: "sessions", new: "sessions", session: "sessions", prs: "prs", tasks: "tasks", task: "tasks", automations: "automations", agents: "agents", memory: "memory", repomem: "memory", servers: "servers", settings: "settings", health: "health" };
let currentView = "";
function setViewHash(hash) {
  const target = hash ? "#" + hash : location.pathname + location.search;
  if ((hash ? "#" + hash : "") === location.hash) return;
  try { history.replaceState(null, "", target); } catch (_) {}
}
function syncNewChatSelection() {
  const isNew = currentView === "new";
  const priv = isNew && Boolean($("n-private") && $("n-private").checked);
  $("new-session").classList.toggle("selected", isNew && !priv); // lit while the new-chat screen is open
  const privBtn = $("new-private-session");
  if (privBtn) privBtn.classList.toggle("selected", isNew && priv);
}
function show(name) {
  if (name !== "session" && typeof leavePrivateChat === "function") leavePrivateChat();
  currentView = name;
  if (name !== "auth" && typeof startAttention === "function") startAttention();
  if (TAB_OF[name] !== "sessions" && typeof clearSelectedSession === "function") clearSelectedSession();
  for (const v of VIEWS) $("view-" + v).hidden = v !== name;
  $("workspace").hidden = name === "auth";
  $("workspace").classList.toggle("chat-open", name !== "sessions"); // on a phone: the active view in pane, not the sidebar
  $("workspace").classList.toggle("in-session", name === "session");
  document.querySelector("main").classList.toggle("wide", true);
  syncNewChatSelection();
  $("nav").hidden = $("logout").hidden = name === "auth";
  // Coming back to the chat list closes Workspace, so the chats have the room.
  if (name === "sessions") setSideNavOpen(false);
  document.querySelectorAll(".tab").forEach((t) => t.setAttribute("aria-current", String(TAB_OF[name] === t.dataset.view)));
  if (name === "sessions") setViewHash("");
  else if (name === "new") setViewHash($("n-private") && $("n-private").checked ? "new-private" : "new");
  else if (name !== "auth" && name !== "session" && name !== "repomem" && name !== "settings" && name !== "health" && name !== "task") setViewHash(name);
  if (name === "sessions" || name === "auth") window.scrollTo(0, 0);
  if (name === "session") measureChatHead();
  if ((name === "new" || name === "session") && typeof refreshUsage === "function") refreshUsage();
}

// The same control on a phone and a wide screen. .is-open shows the pages.
function setSideNavOpen(open) {
  const nav = $("nav");
  const btn = $("side-nav-toggle");
  if (!nav || !btn) return;
  nav.classList.toggle("is-open", open);
  btn.setAttribute("aria-expanded", String(open));
}
$("side-nav-toggle").addEventListener("click", () => setSideNavOpen(!$("nav").classList.contains("is-open")));

// Top header height measurement (if a top bar is present; 0px in sidebar layout).
const topBar = document.querySelector(".top");
function measureTop() {
  const h = topBar ? topBar.offsetHeight : 0;
  document.documentElement.style.setProperty("--top-h", h + "px");
}
measureTop();
if (topBar && window.ResizeObserver) new ResizeObserver(measureTop).observe(topBar);

// Mobile fixed chat-head height so #view-session reserves its exact space.
const chatHead = document.querySelector("#view-session .chat-head");
function measureChatHead() {
  if (!chatHead) return;
  const h = chatHead.offsetHeight;
  if (h > 0) document.documentElement.style.setProperty("--chat-head-h", h + "px");
}
if (chatHead && window.ResizeObserver) new ResizeObserver(measureChatHead).observe(chatHead);

let setupMode = false;
function showAuth(needsLogin) {
  show("auth");
  $("auth-password").value = "";
  $("auth-title").textContent = setupMode ? "Set an admin password" : "Log in";
  $("auth-hint").textContent = setupMode
    ? "First run. Use at least 10 characters. This protects the whole dashboard."
    : needsLogin ? "Enter the admin password." : "";
  $("auth-submit").textContent = setupMode ? "Create password" : "Log in";
  $("auth-password").autocomplete = setupMode ? "new-password" : "current-password";
}

async function init() {
  const st = await api("GET", "/api/status");
  setupMode = !st.setupDone;
  if (!st.loggedIn) return showAuth(true);
  await enter();
}

async function navigateHash() {
  const h = location.hash;
  const cm = /^#c=(.+)$/.exec(h);
  if (cm) {
    try { return await openSession(decodeURIComponent(cm[1])); } catch (_) { /* deleted: fall through */ }
  }
  const rm = /^#repomem=(.+)$/.exec(h);
  if (rm) {
    try { return await openRepoMemory(decodeURIComponent(rm[1])); } catch (_) {}
  }
  const tm = /^#task=(.+)$/.exec(h);
  if (tm) {
    try { return await openTask(decodeURIComponent(tm[1])); } catch (_) {}
  }
  const sm = /^#settings(?:\/(general|sandboxes|addons|account))?$/.exec(h);
  if (sm) return await openSettings(sm[1] || "general");
  const hm = /^#health(?:\/(checks|errors))?$/.exec(h);
  if (hm) return await openHealth(hm[1] || "checks");
  if (h === "#errors") return await openHealth("errors");
  const byHash = {
    "#new": openNew, "#new-private": () => openNew({ private: true }), "#prs": openPullsOverview, "#tasks": openTasks, "#automations": openAutomations, "#agents": openAgents,
    "#memory": openMemory, "#servers": openServers,
  };
  if (byHash[h]) return await byHash[h]();
  await openSessions();
}

let typeInfos = [];
async function loadAppearance() {
  try {
    const a = await api("GET", "/api/appearance");
    if (a && a.customized) {
      if (typeof setUnireTheme === "function") setUnireTheme(a.theme);
      if (typeof setUnireScheme === "function") setUnireScheme(a.scheme);
      syncThemePicker();
      syncSchemePicker();
    }
  } catch (_) {}
}
async function enter() {
  typeInfos = await api("GET", "/api/types");
  $("f-type").replaceChildren(...typeInfos.map((t) => el("option", { value: t.type }, t.label)));
  updateUrlHint();
  loadAppearance();
  if (typeof refreshErrorsBadge === "function") refreshErrorsBadge();
  await navigateHash();
}
window.addEventListener("hashchange", () => {
  if (currentView && currentView !== "auth") guarded(null, navigateHash);
});

// ---- auth ----
$("auth-form").addEventListener("submit", (e) => {
  e.preventDefault();
  guarded($("auth-submit"), async () => {
    await api("POST", setupMode ? "/api/setup" : "/api/login", { password: $("auth-password").value });
    setupMode = false;
    await enter();
  });
});
$("logout").addEventListener("click", () => guarded($("logout"), async () => {
  await api("POST", "/api/logout");
  showAuth(true);
}));
document.querySelectorAll(".tab").forEach((t) => t.addEventListener("click", () => {
  banner("");
  const open = { sessions: openSessions, prs: openPullsOverview, tasks: openTasks, automations: openAutomations, agents: openAgents, memory: openMemory, servers: openServers, settings: openSettings, health: openHealth }[t.dataset.view];
  guarded(null, open);
}));

// Keyboard shortcut: "/" (when not in a field) or Cmd/Ctrl+K focuses chat search.
document.addEventListener("keydown", (e) => {
  if (currentView === "auth") return;
  const search = $("side-search");
  if (!search) return;
  const isK = (e.key === "k" || e.key === "K") && (e.metaKey || e.ctrlKey);
  const tag = document.activeElement && document.activeElement.tagName;
  const inField = tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT" || (document.activeElement && document.activeElement.isContentEditable);
  if (isK || (e.key === "/" && !inField && !e.metaKey && !e.ctrlKey && !e.altKey)) {
    e.preventDefault();
    if (typeof setLeftSidebarCollapsed === "function") setLeftSidebarCollapsed(false);
    search.focus();
    search.select();
  } else if (e.key === "Escape" && document.activeElement === search) {
    if (search.value) { search.value = ""; search.dispatchEvent(new Event("input")); }
    search.blur();
  } else if (e.key === "Escape" && $("nav") && $("nav").classList.contains("is-open")) {
    setSideNavOpen(false);
  }
});

// ---- git servers ----
// The form is built from each provider's own description (label, URL hint,
// token help), so a new provider needs no UI change.
function updateUrlHint() {
  const info = typeInfos.find((t) => t.type === $("f-type").value) || {};
  $("f-url-hint").textContent = info.baseUrlHint ? "(" + info.baseUrlHint + ")" : "";
  $("f-url").required = !!info.baseUrlRequired;
  $("f-token-help").textContent = info.tokenHelp || "";
}
$("f-type").addEventListener("change", updateUrlHint);

async function openServers() {
  show("servers");
  const servers = await api("GET", "/api/servers");
  const list = $("server-list");
  if (!servers.length) {
    list.replaceChildren(el("p", { class: "muted" }, "No git servers yet. Add one below to start working on your repos."));
    return;
  }
  list.replaceChildren(...servers.map(serverCard));
}

function serverCard(s) {
  const tokenInput = secretInput({ placeholder: "New token", name: "unire-server-token" });
  const status = el("span", { class: "muted" });
  const testBtn = el("button", {}, "Test");
  const prBtn = el("button", { title: "Check that the token can open and follow pull requests (changes nothing)" }, "Check pull requests");
  const auditBtn = el("button", { title: "Read-only check of repo visibility, default-branch protection, and collaborators" }, "Audit repos");
  const prResult = el("ul", { class: "pr-perms" });
  const auditResult = el("div", { class: "repo-audits" });
  const prRepo = el("input", { type: "text", placeholder: "One repo: owner/name (optional)", spellcheck: "false", "aria-label": "Repo to check pull requests or audit" });
  const replaceBtn = el("button", {}, "Replace token");
  const removeBtn = el("button", { class: "danger" }, "Remove");

  testBtn.addEventListener("click", () => guarded(testBtn, async () => {
    const r = await api("POST", "/api/servers/" + encodeURIComponent(s.id) + "/test");
    status.className = "ok"; status.textContent = "Connected as " + r.user;
  }));
  prBtn.addEventListener("click", () => guarded(prBtn, async () => {
    prResult.replaceChildren(el("li", { class: "muted" }, "Checking…"));
    try {
      const r = await api("POST", "/api/servers/" + encodeURIComponent(s.id) + "/test-pulls", { repo: prRepo.value.trim() });
      prResult.replaceChildren(el("li", { class: "muted" }, "Checked on " + r.repo),
        ...r.capabilities.map((c) => el("li", { class: c.ok ? "ok" : "bad" }, (c.ok ? "✓ " : "✗ ") + c.name + (c.note ? " (" + c.note + ")" : ""))));
    } catch (e) { prResult.replaceChildren(); throw e; }
  }));
  auditBtn.addEventListener("click", () => guarded(auditBtn, async () => {
    auditResult.replaceChildren(el("div", { class: "muted small" }, "Auditing repos…"));
    try {
      const r = await api("POST", "/api/servers/" + encodeURIComponent(s.id) + "/audit-repos", { repo: prRepo.value.trim() });
      auditResult.replaceChildren(...renderRepoAudits(r));
    } catch (e) { auditResult.replaceChildren(); throw e; }
  }));
  replaceBtn.addEventListener("click", () => guarded(replaceBtn, async () => {
    if (!tokenInput.value) throw new Error("Enter the new token first.");
    const r = await api("PUT", "/api/servers/" + encodeURIComponent(s.id) + "/token", { token: tokenInput.value });
    tokenInput.value = "";
    status.className = "ok"; status.textContent = "Token replaced, connected as " + r.user;
  }));
  removeBtn.addEventListener("click", () => {
    if (!confirm("Remove " + s.name + " and delete its saved token?")) return;
    guarded(removeBtn, async () => { await api("DELETE", "/api/servers/" + encodeURIComponent(s.id)); await openServers(); });
  });

  return el("div", { class: "item tile" },
    el("div", { class: "tile-head" },
      el("span", { class: "avatar-wrap" },
        el("span", { class: "avatar lg" }, (s.type || "?").charAt(0).toUpperCase()),
        el("span", { class: "state " + (s.tokenSet ? "ok" : "bad"), title: s.tokenSet ? "Token saved" : "No token" })),
      el("div", { class: "tile-title" },
        el("span", { class: "name" }, s.name),
        el("div", { class: "tile-sub" }, s.baseUrl || (s.type === "github" ? "github.com" : ""))),
      el("span", { class: "badge" }, s.type)),
    el("div", { class: "tile-body" }, s.tokenSet ? "Token saved and encrypted." : "No token saved yet."),
    el("div", { class: "item-actions" }, tokenInput, replaceBtn),
    el("div", { class: "item-actions" }, testBtn, prBtn, auditBtn, removeBtn, status),
    prRepo, prResult, auditResult);
}

function renderRepoAudits(r) {
  const audits = r.audits || [];
  if (!audits.length) {
    return [el("div", { class: "muted small" }, "No repositories visible to this token.")];
  }
  const nodes = audits.map((a) => {
    const vis = a.visibility || (a.private ? "private" : "public");
    const meta = [vis];
    if (a.archived) meta.push("archived");
    if (a.defaultBranch) meta.push("default: " + a.defaultBranch);

    const p = a.protection || {};
    let protLine;
    if (!p.known) {
      protLine = el("div", { class: "muted" }, "? Protection unknown" + (p.note ? " — " + p.note : ""));
    } else if (!p.protected) {
      protLine = el("div", { class: "bad" }, "✗ Default branch is unprotected");
    } else {
      const detail = (p.rules && p.rules.length) ? " — " + p.rules.join("; ") : (p.note ? " — " + p.note : "");
      protLine = el("div", { class: "ok" }, "✓ Default branch protected" + detail);
    }

    const c = a.collaborators || {};
    let collabText;
    if (!c.known) {
      collabText = "Collaborators: unknown" + (c.note ? " (" + c.note + ")" : "");
    } else if (!c.members || !c.members.length) {
      collabText = "Collaborators: none listed";
    } else {
      collabText = "Collaborators: " + c.members.map((m) => m.role ? m.login + " (" + m.role + ")" : m.login).join(", ");
    }

    return el("div", { class: "repo-audit-item" },
      el("div", { class: "repo-audit-head" },
        el("strong", {}, a.fullName),
        el("span", { class: "muted" }, " · " + meta.join(" · "))),
      protLine,
      el("div", { class: "muted" }, collabText));
  });
  if (r.truncated) {
    nodes.push(el("div", { class: "muted small" }, "Showing first " + audits.length + " of " + r.total + " repos. Enter owner/name above to check a specific repo."));
  }
  if (r.errors && r.errors.length) {
    nodes.push(el("div", { class: "bad small" }, "Could not audit: " + r.errors.join("; ")));
  }
  return nodes;
}

$("add-form").addEventListener("submit", (e) => {
  e.preventDefault();
  guarded($("add-submit"), async () => {
    const r = await api("POST", "/api/servers", {
      name: $("f-name").value, type: $("f-type").value, baseUrl: $("f-url").value,
      token: $("f-token").value, insecureSkipVerify: $("f-insecure").checked,
    });
    $("add-form").reset();
    updateUrlHint();
    await openServers();
    banner("Saved. Connected as " + r.user + ".");
  });
});

// ---- settings: sandbox, workspaces, devices, password ----
function describeAgent(ua) {
  const browser = /Edg\//.test(ua) ? "Edge" : /Firefox\//.test(ua) ? "Firefox" : /Chrome\//.test(ua) ? "Chrome" : /Safari\//.test(ua) ? "Safari" : "Browser";
  const os = /Windows/.test(ua) ? "Windows" : /Android/.test(ua) ? "Android" : /iPhone|iPad/.test(ua) ? "iOS" : /Mac OS/.test(ua) ? "macOS" : /Linux/.test(ua) ? "Linux" : "";
  return ua ? browser + (os ? " on " + os : "") : "Unknown device";
}

function fillSandbox(r) {
  $("sb-image").value = r.sandbox.image;
  $("sb-volume").value = r.sandbox.credsVolume;
  $("sb-memory").value = r.sandbox.memory;
  $("sb-cpus").value = r.sandbox.cpus;
}

// Network settings. The mode list and descriptions come from the server.
let networkInfo = null;
function modeText(id) { const m = networkInfo.modes.find((x) => x.id === id); return m ? m.description : ""; }

function fillNetwork(info) {
  networkInfo = info;
  const p = info.protection;
  $("net-status").textContent = p.available
    ? "Network protection is active: sandboxes have no direct route out and go through Unire's filter."
    : "Network protection is NOT available: " + p.reason + ". Sessions in Internet only or Agent only mode will not start until it is; Full access still works.";
  $("net-status").className = p.available ? "muted" : "err";
  $("net-mode").replaceChildren(...info.modes.map((m) => el("option", { value: m.id }, m.label)));
  $("net-mode").value = info.mode;
  $("net-desc").textContent = modeText(info.mode);
  $("net-allow").value = info.allow.join("\n");
}

$("net-mode").addEventListener("change", () => { $("net-desc").textContent = modeText($("net-mode").value); });
$("net-form").addEventListener("submit", (e) => {
  e.preventDefault();
  guarded($("net-submit"), async () => {
    fillNetwork(await api("PUT", "/api/network", { mode: $("net-mode").value, allow: $("net-allow").value.split("\n") }));
    banner("Network settings saved. They apply to new sessions.");
  });
});

function syncThemePicker() {
  const picker = $("theme-picker");
  if (!picker || typeof getUnireTheme !== "function") return;
  const cur = getUnireTheme();
  picker.querySelectorAll("[data-theme-choice]").forEach((btn) => {
    const active = btn.dataset.themeChoice === cur;
    btn.classList.toggle("active", active);
    btn.setAttribute("aria-checked", String(active));
  });
}
function syncSchemePicker() {
  const picker = $("scheme-picker");
  if (!picker || typeof getUnireScheme !== "function") return;
  const cur = getUnireScheme();
  picker.querySelectorAll("[data-scheme-choice]").forEach((btn) => {
    const active = btn.dataset.schemeChoice === cur;
    btn.classList.toggle("active", active);
    btn.setAttribute("aria-checked", String(active));
  });
}
async function saveAppearance() {
  if (typeof getUnireTheme !== "function" || typeof getUnireScheme !== "function") return;
  try {
    await api("PUT", "/api/appearance", { theme: getUnireTheme(), scheme: getUnireScheme() });
  } catch (err) {
    banner(err && err.message ? err.message : "Could not save appearance setting.", true);
  }
}
if ($("theme-picker")) {
  $("theme-picker").addEventListener("click", (e) => {
    const btn = e.target.closest("[data-theme-choice]");
    if (!btn || typeof setUnireTheme !== "function") return;
    setUnireTheme(btn.dataset.themeChoice);
    syncThemePicker();
    saveAppearance();
  });
}
if ($("scheme-picker")) {
  $("scheme-picker").addEventListener("click", (e) => {
    const btn = e.target.closest("[data-scheme-choice]");
    if (!btn || typeof setUnireScheme !== "function") return;
    setUnireScheme(btn.dataset.schemeChoice);
    syncSchemePicker();
    saveAppearance();
  });
}

const SETTINGS_TABS = ["general", "sandboxes", "addons", "account"];
let activeSettingsTab = "general";

function selectSettingsTab(tab, updateHash) {
  const next = SETTINGS_TABS.includes(tab) ? tab : "general";
  activeSettingsTab = next;
  document.querySelectorAll("#view-settings .settings-tab").forEach((btn) => {
    const active = btn.dataset.settingsTab === next;
    btn.classList.toggle("active", active);
    btn.setAttribute("aria-selected", String(active));
  });
  for (const id of SETTINGS_TABS) {
    const pane = $("settings-pane-" + id);
    if (pane) pane.hidden = id !== next;
  }
  if (updateHash && currentView === "settings") {
    setViewHash(next === "general" ? "settings" : "settings/" + next);
  }
}

function bindTabBar(bar, selector, onSelect) {
  if (!bar) return;
  bar.addEventListener("click", (e) => {
    const btn = e.target.closest(selector);
    if (btn) onSelect(btn);
  });
  bar.addEventListener("keydown", (e) => {
    const tabs = [...bar.querySelectorAll(selector)];
    const idx = tabs.indexOf(document.activeElement);
    if (idx < 0) return;
    let nextIdx = -1;
    if (e.key === "ArrowRight") nextIdx = (idx + 1) % tabs.length;
    else if (e.key === "ArrowLeft") nextIdx = (idx - 1 + tabs.length) % tabs.length;
    else if (e.key === "Home") nextIdx = 0;
    else if (e.key === "End") nextIdx = tabs.length - 1;
    if (nextIdx < 0) return;
    e.preventDefault();
    tabs[nextIdx].focus();
    onSelect(tabs[nextIdx]);
  });
}

bindTabBar(document.querySelector("#view-settings .settings-tabs"), ".settings-tab", (btn) => selectSettingsTab(btn.dataset.settingsTab, true));

async function openSettings(tab) {
  show("settings");
  selectSettingsTab(tab || activeSettingsTab, true);
  syncThemePicker();
  syncSchemePicker();
  await Promise.all([
    loadAppearance(),
    api("GET", "/api/sandbox").then(fillSandbox),
    api("GET", "/api/addons").then(fillAddons),
    api("GET", "/api/limits").then(fillLimits),
    api("GET", "/api/pulls/settings").then((r) => { $("pr-auto").checked = r.autoOpen; }),
    api("GET", "/api/network").then(fillNetwork),
    renderWorkspaces(),
    renderLogins(),
  ]);
}

$("sb-form").addEventListener("submit", (e) => {
  e.preventDefault();
  guarded($("sb-submit"), async () => {
    fillSandbox(await api("PUT", "/api/sandbox", {
      image: $("sb-image").value, credsVolume: $("sb-volume").value,
      memory: $("sb-memory").value, cpus: $("sb-cpus").value,
    }));
    banner("Sandbox settings saved. They apply to new sessions.");
  });
});

// Add-ons: tools for the sandbox and skills for the agent (see docs/addons.md).
// They all come from sources, git repos the owner adds; the list is grouped by
// source. Tick any mix: Unire builds one sandbox image with their tools on this
// host and gives the agent their skills.
let addonPoll = null;
let addonServers = [];
let addonAgentList = []; // the agents an add-on can be chosen for: [{id, label}]
// keep: re-render without losing ticks the owner has not saved yet, or a
// Settings panel they had opened. Settings start closed: an enabled add-on
// can have a long form, and opening every one on load buries the list.
function fillAddons(r, keep) {
  const addons = r.addons || [];
  addonAgentList = r.agentOptions || [];
  const ticked = {};
  const openSettings = new Set();
  if (keep) {
    document.querySelectorAll("[data-addon]").forEach((b) => { ticked[b.dataset.addon] = b.checked; });
    document.querySelectorAll("details.addon-settings[open]").forEach((d) => {
      const row = d.closest(".setting-row");
      const cb = row && row.querySelector("[data-addon]");
      if (cb) openSettings.add(cb.dataset.addon);
    });
  }
  const groups = [];
  for (const s of r.sources || []) if (!groups.includes(s.repo)) groups.push(s.repo);
  for (const a of addons) if (!groups.includes(a.source || "")) groups.push(a.source || "");
  const rows = [];
  for (const g of groups) {
    const list = addons.filter((a) => (a.source || "") === g);
    if (!list.length) continue;
    if (g) rows.push(el("h3", { class: "addon-group-title" }, g));
    rows.push(...list.map((a) => addonRowSafe(a, ticked, openSettings)));
  }
  if (!rows.length) rows.push(el("p", { class: "muted small" }, "No add-ons yet. Add a source below, for example mistergregg/unire-addons for 3D printing and electronics."));
  $("addon-list").replaceChildren(...rows);
  fillAddonSources(r);
  fillAddonBuild(r);
  scheduleAddonPoll(r);
}

// The line (and build log) under the add-ons that says what chats will run in.
function fillAddonBuild(r) {
  const addons = r.addons || [];
  const on = addons.filter((a) => a.enabled).map((a) => a.name);
  const b = r.build;
  let text = "No add-ons: chats run in " + r.base + ".";
  if (on.length && !b) text = "Chats get " + on.join(" + ") + ". The image is built on this server when you save or at the next chat (the first build takes several minutes).";
  else if (b && b.state === "building") text = "Building the image with " + on.join(" + ") + " on this server, started " + new Date(b.started).toLocaleTimeString() + ". Chats started now wait for it.";
  else if (b && b.state === "ready") text = "Ready: chats run with " + on.join(" + ") + ".";
  else if (b && b.state === "failed") text = "The image build failed: " + b.error + ". Save again to retry.";
  $("addon-image").textContent = text;
  const log = $("addon-log");
  log.hidden = !(b && b.log && b.state !== "ready");
  log.textContent = b && b.log ? b.log.split("\n").slice(-12).join("\n") : "";
}

// While an image builds or a service starts, look again every few seconds. The look
// only updates the status lines: it must never rebuild the rows, which would throw
// away what the owner is typing or has reordered and not saved yet.
function scheduleAddonPoll(r) {
  clearTimeout(addonPoll);
  const starting = (r.addons || []).some((x) => (x.services || []).some((v) => v.state === "starting"));
  if (((r.build && r.build.state === "building") || starting) && activeSettingsTab === "addons") {
    addonPoll = setTimeout(() => api("GET", "/api/addons").then(refreshAddonStatus).catch(() => {}), 5000);
  }
}

function refreshAddonStatus(r) {
  const shown = [...document.querySelectorAll("[data-addon]")].map((b) => b.dataset.addon).sort().join(",");
  const now = (r.addons || []).map((a) => a.id).sort().join(",");
  if (shown !== now) return fillAddons(r, true); // an add-on came or went: a full redraw is right
  for (const a of r.addons || []) {
    const box = document.querySelector('[data-addon-svcs="' + a.id + '"]');
    if (box) box.replaceWith(addonServices(a));
  }
  fillAddonBuild(r);
  scheduleAddonPoll(r);
}

// One add-on: tick box, name, summary, size or "skill only", and the install
// script (it runs as root in the image build) so it can be read before ticking.
// "Used by": which agents the add-on is for. Every agent gets an add-on that is on
// unless the owner picks some here (say, only the agents that have no search of their
// own). Shown for an add-on that is ticked; saved with the tick boxes.
function addonUsedBy(a, box) {
  const wrap = el("div", { class: "addon-agents", role: "group", "aria-label": "Agents that use " + a.name });
  if (!addonAgentList.length) { wrap.hidden = true; return wrap; }
  const have = new Set(a.agents || []);
  wrap.append(el("span", { class: "muted small" }, "Used by:"));
  for (const ag of addonAgentList) {
    const cb = el("input", { type: "checkbox", "data-addon-agent": a.id, value: ag.id, "aria-label": ag.label + " uses " + a.name });
    cb.checked = have.has(ag.id);
    wrap.append(el("label", { class: "addon-agent" }, cb, ag.label));
  }
  wrap.hidden = !box.checked;
  box.addEventListener("change", () => { wrap.hidden = !box.checked; });
  return wrap;
}

function addonRow(a, ticked, openSettings) {
  const box = el("input", { type: "checkbox", id: "addon-on-" + a.id, "data-addon": a.id, "aria-label": a.name });
  box.checked = a.id in ticked ? ticked[a.id] : a.enabled;
  const title = el("div", { class: "addon-title" },
    el("label", { class: "setting-row-title setting-row-label", for: "addon-on-" + a.id }, a.name));
  if (a.skillOnly) title.append(el("span", { class: "badge" }, "skill only"));
  const info = el("div", { class: "grow" }, title,
    el("p", { class: "setting-row-desc muted" }, (a.summary || "") + (a.size && !a.skillOnly ? " (" + a.size + ")" : "")));
  info.append(addonUsedBy(a, box));
  if (a.install) info.append(el("details", { class: "addon-install" }, el("summary", {}, "Install script"), el("pre", {}, a.install)));
  // What an add-on declares is shown by code that must never take the page down: if its
  // settings or services cannot be drawn, the row still shows, with the reason.
  try {
    if ((a.services || []).length) info.append(addonServices(a));
    if ((a.settings || []).length) info.append(addonSettings(a, openSettings.has(a.id)));
  } catch (e) {
    info.append(el("p", { class: "small addon-broken" }, "Its settings could not be shown: " + (e && e.message ? e.message : e)));
  }
  return el("div", { class: "setting-row setting-row-inline" },
    el("div", { class: "setting-row-info" }, info),
    el("div", { class: "setting-row-control" }, box));
}

// What an add-on's services are doing (containers Unire runs for it).
const SERVICE_TEXT = { starting: "starting", running: "running", failed: "failed", unavailable: "unavailable", off: "not needed with these settings", stopped: "" };
function addonServices(a) {
  const rows = (a.services || []).filter((v) => SERVICE_TEXT[v.state]).map((v) => {
    const line = el("div", { class: "addon-svc svc-" + v.state }, el("span", { class: "svc-dot" }), el("span", {}, v.name + ": " + SERVICE_TEXT[v.state]));
    if (v.error) line.append(el("span", { class: "muted small" }, " (" + v.error + ")"));
    return line;
  });
  return el("div", { class: "addon-svcs", "data-addon-svcs": a.id }, ...rows);
}

// The settings an add-on asks for, saved on their own (not with the tick boxes).
// A secret is never sent back: it shows as saved, and stays unless a new one is typed or removed.
function addonSettings(a, stayOpen) {
  const fields = {};
  const rows = [];
  const refresh = () => {
    for (const st of a.settings) {
      const row = fields[st.key].row;
      row.hidden = !!(st.show && valueOf(st.show.setting) !== st.show.equals);
      if (st.within && st.type === "select") limitToOn(fields[st.key].input, valueOf(st.within));
    }
  };
  // A select that must be one of an order's switched-on options (a default JDK
  // must be an installed one): the others are disabled, and the choice moves to
  // the first one that is on if the current one was switched off.
  const limitToOn = (select, order) => {
    const on = order.split(",").map((x) => x.trim()).filter((x) => x && !x.startsWith("!"));
    for (const o of select.options) o.disabled = !on.includes(o.value);
    if (select.selectedOptions[0] && select.selectedOptions[0].disabled && on.length) select.value = on[0];
  };
  const valueOf = (key) => {
    const f = fields[key];
    if (!f) return "";
    if (f.widget) return f.widget.value();
    return f.input.type === "checkbox" ? String(f.input.checked) : f.input.value;
  };
  for (const st of a.settings) {
    let input, widget = null;
    if (st.type === "order") {
      // A list to put in order and switch on or off; the widget holds its value.
      widget = orderList(st.options || [], st.labels || {}, st.value, () => refresh());
      input = widget.node;
      input.id = "addon-set-" + a.id + "-" + st.key;
    } else if (st.type === "select") {
      input = el("select", { id: "addon-set-" + a.id + "-" + st.key }, ...(st.options || []).map((o) => el("option", { value: o }, (st.labels && st.labels[o]) || o)));
      input.value = st.value;
    } else if (st.type === "bool") {
      input = el("input", { type: "checkbox", id: "addon-set-" + a.id + "-" + st.key });
      input.checked = st.value === "true";
    } else {
      const id = "addon-set-" + a.id + "-" + st.key;
      if (st.type === "secret") {
        input = secretInput({ id, name: "addon-secret-" + a.id + "-" + st.key, placeholder: st.set ? "saved: leave empty to keep it" : "" });
      } else {
        input = el("input", { type: st.type === "number" ? "number" : "text", id, autocomplete: "off", spellcheck: "false" });
        if (st.type === "number") input.step = "any";
        input.value = st.value || "";
      }
    }
    input.addEventListener("input", refresh);
    input.addEventListener("change", refresh);
    if (!widget) input.addEventListener("keydown", (e) => { if (e.key === "Enter") { e.preventDefault(); save.click(); } });
    const label = el("label", { class: "label", for: input.id }, st.label);
    const row = el("div", { class: "addon-field" + (widget ? " addon-field-order" : "") }, label, input);
    let remove = null;
    if (st.type === "secret" && st.set) {
      remove = el("input", { type: "checkbox", id: input.id + "-remove" });
      row.append(el("label", { class: "muted small addon-remove" }, remove, " remove"));
    }
    if (st.help) row.append(el("p", { class: "muted small addon-field-help" }, st.help));
    fields[st.key] = { input, row, remove, st, widget };
    rows.push(row);
  }
  const save = el("button", { type: "button", class: "small" }, "Save settings");
  save.addEventListener("click", () => guarded(save, async () => {
    const values = {}, clear = [];
    for (const { input, remove, st, widget } of Object.values(fields)) {
      if (widget) values[st.key] = widget.value();
      else if (st.type === "secret") {
        if (remove && remove.checked) clear.push(st.key);
        else if (input.value) values[st.key] = input.value;
      } else values[st.key] = input.type === "checkbox" ? String(input.checked) : input.value;
    }
    fillAddons(await api("PUT", "/api/addons/" + encodeURIComponent(a.id) + "/settings", { values, clear }), true);
    banner(a.name + " settings saved.");
  }));
  refresh();
  const box = el("details", { class: "addon-settings" }, el("summary", {}, "Settings"), ...rows, el("div", { class: "addon-settings-actions" }, save));
  if (stayOpen) box.open = true;
  return box;
}

// One add-on that cannot be drawn at all must not blank the others: it gets a plain
// row that still has its tick box, so it can be turned off.
function addonRowSafe(a, ticked, openSettings) {
  try {
    return addonRow(a, ticked, openSettings);
  } catch (e) {
    const id = String((a && a.id) || "?");
    const box = el("input", { type: "checkbox", id: "addon-on-" + id, "data-addon": id, "aria-label": id });
    box.checked = id in ticked ? ticked[id] : !!(a && a.enabled);
    return el("div", { class: "setting-row setting-row-inline" },
      el("div", { class: "setting-row-info" }, el("div", { class: "grow" },
        el("label", { class: "setting-row-title setting-row-label", for: "addon-on-" + id }, String((a && a.name) || id)),
        el("p", { class: "small addon-broken" }, "This add-on could not be shown: " + (e && e.message ? e.message : e)))),
      el("div", { class: "setting-row-control" }, box));
  }
}

function fillAddonSources(r) {
  const wrap = document.querySelector(".addon-sources");
  wrap.hidden = !Array.isArray(r.sources);
  if (wrap.hidden) return;
  addonServers = r.servers || [];
  const pick = $("addon-src-server");
  const was = pick.value;
  pick.replaceChildren(...addonServers.map((s) => el("option", { value: String(s.id) }, s.name)));
  if (addonServers.some((s) => String(s.id) === was)) pick.value = was;
  pick.hidden = addonServers.length <= 1;
  const serverName = (id) => id === "" ? "github.com" : (addonServers.find((s) => s.id === id) || {}).name || "server " + id;
  $("addon-src-list").replaceChildren(...(r.sources.length ? r.sources.map((s) => {
    const body = { serverId: s.serverId, repo: s.repo };
    const update = el("button", { type: "button", class: "compact" }, "Update");
    update.addEventListener("click", () => addonSourceCall(update, "/api/addons/sources/update", body,
      "Updated " + s.repo + "."));
    // The default source is always there: it can be updated, not removed.
    const remove = s.default ? null : el("button", { type: "button", class: "compact danger" }, "Remove");
    if (remove) remove.addEventListener("click", () => {
      if (!confirm("Remove the add-on source " + s.repo + "? Its add-ons disappear, and any that are on are turned off.")) return;
      addonSourceCall(remove, "/api/addons/sources/remove", body, "Removed " + s.repo + ".");
    });
    const bits = [];
    if (s.default) bits.push("default, from github.com");
    else if (addonServers.length > 1) bits.push(serverName(s.serverId));
    if (s.sha) bits.push(s.sha.slice(0, 7));
    if (s.fetchedAt) bits.push("fetched " + new Date(s.fetchedAt).toLocaleString());
    bits.push((s.count || 0) + (s.count === 1 ? " add-on" : " add-ons"));
    const grow = el("div", { class: "grow" },
      el("span", { class: "name" }, s.repo),
      el("div", { class: "tile-sub" }, bits.join(" · ")));
    if (s.error) grow.append(el("p", { class: "err small addon-src-err" }, s.error));
    return el("div", { class: "row-item" }, grow, update, ...(remove ? [remove] : []));
  }) : [el("p", { class: "muted small" }, "None yet. Add a repository of add-ons below.")]));
}

// Runs a sources request with its button showing "Fetching…" (the server
// fetches the repo, which can take some seconds), then redraws the list.
// Resolves to true when the request worked; errors show in the banner.
async function addonSourceCall(button, path, body, done) {
  const label = button.textContent;
  if (!path.endsWith("/remove")) button.textContent = "Fetching…";
  let ok = false;
  await guarded(button, async () => {
    fillAddons(await api("POST", path, body), true);
    banner(done);
    ok = true;
  });
  button.textContent = label;
  return ok;
}

// Clean up: deletes old add-on downloads and images and says how much space
// that freed. Deleting images can take a while.
$("addon-cleanup").addEventListener("click", () => {
  const button = $("addon-cleanup");
  const out = $("addon-cleanup-result");
  button.textContent = "Cleaning up…";
  guarded(button, async () => {
    const r = await api("POST", "/api/addons/cleanup");
    out.textContent = r.message;
    out.hidden = false;
  }).finally(() => { button.textContent = "Clean up"; });
});

$("addon-form").addEventListener("submit", (e) => {
  e.preventDefault();
  guarded($("addon-submit"), async () => {
    const enabled = [...document.querySelectorAll("[data-addon]")].filter((b) => b.checked).map((b) => b.dataset.addon);
    const agents = {};
    for (const id of enabled) {
      const boxes = [...document.querySelectorAll('[data-addon-agent="' + id + '"]')];
      if (!boxes.length) continue;
      const picked = boxes.filter((b) => b.checked).map((b) => b.value);
      if (!picked.length) throw new Error("Pick at least one agent for " + id + ", or untick the add-on.");
      agents[id] = picked;
    }
    fillAddons(await api("PUT", "/api/addons", { enabled, agents }));
    banner(enabled.length ? "Add-ons saved. The image is being prepared; it applies to the next run." : "Add-ons turned off. The next run uses the plain sandbox image.");
  });
});

$("addon-src-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  const repo = $("addon-src-repo").value.trim();
  if (!repo) return;
  const pick = $("addon-src-server");
  const serverId = String(pick.value || (addonServers[0] && addonServers[0].id) || "");
  if (await addonSourceCall($("addon-src-add"), "/api/addons/sources", { serverId, repo }, "Added " + repo + ".")) $("addon-src-repo").value = "";
});

async function renderWorkspaces() {
  const list = await api("GET", "/api/workspaces");
  $("ws-list").replaceChildren(...(list.length ? list.map((w) => {
    const btn = el("button", { class: "danger" }, "Delete");
    btn.addEventListener("click", () => {
      if (!confirm("Delete the workspace " + w.name + "?")) return;
      guarded(btn, async () => { await api("DELETE", "/api/workspaces/" + encodeURIComponent(w.id)); await renderWorkspaces(); });
    });
    return el("div", { class: "row-item" },
      el("div", { class: "grow" },
        el("span", { class: "name" }, w.name),
        el("div", { class: "tile-sub" }, w.repos.map((r) => r.fullName).join(", "))),
      el("span", { class: "badge" }, w.repos.length + (w.repos.length === 1 ? " repo" : " repos")),
      btn);
  }) : [el("p", { class: "muted small" }, "None yet. Save one from the New chat screen.")]));
}

async function renderLogins() {
  const logins = await api("GET", "/api/logins");
  $("login-list").replaceChildren(...logins.map((l) => {
    const btn = el("button", {}, l.current ? "Log out here" : "Log out");
    btn.addEventListener("click", () => guarded(btn, async () => {
      await api("DELETE", "/api/logins/" + encodeURIComponent(l.id));
      if (l.current) { showAuth(true); return; }
      await renderLogins();
    }));
    return el("div", { class: "row-item" },
      iconTile("monitor", true),
      el("div", { class: "grow" },
        el("span", { class: "name" }, describeAgent(l.userAgent)),
        el("div", { class: "tile-sub" }, (l.ip || "unknown address") + " · active " + ago(l.lastSeen) + " · signed in " + ago(l.createdAt))),
      l.current ? el("span", { class: "badge st-done" }, "this device") : "",
      btn);
  }));
}

$("revoke-all").addEventListener("click", () => {
  if (!confirm("Log out of every device, including this one?")) return;
  guarded($("revoke-all"), async () => { await api("POST", "/api/logins/revoke-all"); showAuth(true); });
});

$("pw-form").addEventListener("submit", (e) => {
  e.preventDefault();
  guarded($("pw-submit"), async () => {
    await api("POST", "/api/password", { current: $("pw-current").value, new: $("pw-new").value });
    $("pw-form").reset();
    await renderLogins();
    banner("Password changed. Other devices were logged out.");
  });
});

// Start after every script has loaded (sessions.js defines openSessions).
window.addEventListener("load", () => init().catch((e) => banner(e.message, true)));

// ---- limits: how long a run may take, how long things are kept ----
function fillLimits(l) {
  $("lim-run").value = l.maxRunMinutes;
  $("lim-logs").value = l.keepLogsDays;
  $("lim-ws").value = l.keepWorkspaceDays;
}

const limForm = $("lim-form");
if (limForm) {
  limForm.addEventListener("submit", (e) => {
    e.preventDefault();
    guarded($("lim-submit"), async () => {
      fillLimits(await api("PUT", "/api/limits", {
        maxRunMinutes: Number($("lim-run").value) || 0,
        keepLogsDays: Number($("lim-logs").value) || 0,
        keepWorkspaceDays: Number($("lim-ws").value) || 0,
      }));
      banner("Limits saved. The run limit applies to runs that start from now on.");
    });
  });
}

// ---- pull requests: ask first, or open them when the agent is done ----
const prAuto = $("pr-auto");
if (prAuto) {
  prAuto.addEventListener("change", () => guarded(null, async () => {
    try {
      prAuto.checked = (await api("PUT", "/api/pulls/settings", { autoOpen: prAuto.checked })).autoOpen;
      banner(prAuto.checked ? "Pull requests are opened when the agent is done." : "Unire asks you before it opens a pull request.");
    } catch (e) { prAuto.checked = !prAuto.checked; throw e; }
  }));
}

// ---- file download helpers ----
function downloadUrl(name, url) {
  const a = el("a", { href: url, download: name || "file" });
  document.body.append(a);
  a.click();
  a.remove();
}

function downloadBlob(name, blob) {
  const url = URL.createObjectURL(blob);
  downloadUrl(name, url);
  setTimeout(() => URL.revokeObjectURL(url), 10000);
}

// ---- image share helper (Web Share API) ----
async function shareImage({ src, name, blob, href, onShare }) {
  if (typeof onShare === "function") {
    try {
      await onShare();
      return;
    } catch (_) {}
  }
  if (!navigator.share) {
    banner("Sharing is not supported on this browser.", true);
    return;
  }
  const displayName = name || "image.png";
  try {
    let fileBlob = blob;
    if (!fileBlob && src) {
      if (src.startsWith("data:")) {
        const parts = src.split(",");
        const mimeMatch = parts[0].match(/:(.*?);/);
        const mime = mimeMatch ? mimeMatch[1] : "image/png";
        const bstr = atob(parts[1]);
        const n = bstr.length;
        const u8arr = new Uint8Array(n);
        for (let i = 0; i < n; i++) u8arr[i] = bstr.charCodeAt(i);
        fileBlob = new Blob([u8arr], { type: mime });
      } else {
        const res = await fetch(src);
        fileBlob = await res.blob();
      }
    }
    const ext = displayName.split(".").pop().toLowerCase();
    const type = (fileBlob && fileBlob.type) ? fileBlob.type : (ext === "jpg" || ext === "jpeg" ? "image/jpeg" : "image/png");
    if (fileBlob) {
      const file = new File([fileBlob], displayName, { type });
      if (navigator.canShare && navigator.canShare({ files: [file] })) {
        await navigator.share({
          title: displayName,
          files: [file],
        });
        return;
      }
    }
    const shareUrl = href || (src && !src.startsWith("data:") ? src : window.location.href);
    await navigator.share({
      title: displayName,
      url: shareUrl,
    });
  } catch (err) {
    if (err && err.name !== "AbortError") {
      banner("Could not share image: " + err.message, true);
    }
  }
}

// ---- full-screen image viewer modal ----
let lastActiveElement = null;
let imageModalZoomed = false;
let activeImageDownload = null;
let activeImageShare = null;

function updateImageModalZoomBtn() {
  const btn = $("image-modal-zoom");
  if (!btn) return;
  btn.title = imageModalZoomed ? "Fit to screen (Z)" : "Actual size (Z)";
  btn.setAttribute("aria-label", imageModalZoomed ? "Fit to screen" : "Actual size");
  btn.innerHTML = iconSvg(imageModalZoomed ? "zoomOut" : "zoomIn");
}

function toggleImageModalZoom() {
  const viewport = $("image-modal-viewport");
  if (!viewport) return;
  imageModalZoomed = !imageModalZoomed;
  viewport.classList.toggle("is-zoomed", imageModalZoomed);
  updateImageModalZoomBtn();
}

function handleImageModalKey(e) {
  if (e.key === "Escape") {
    e.preventDefault();
    closeImageModal();
  } else if ((e.key === "z" || e.key === "Z") && !e.ctrlKey && !e.metaKey && !e.altKey) {
    e.preventDefault();
    toggleImageModalZoom();
  } else if ((e.key === "s" || e.key === "S") && !e.ctrlKey && !e.metaKey && !e.altKey) {
    if (typeof activeImageShare === "function") {
      e.preventDefault();
      activeImageShare();
    }
  }
}

function openImageModal({ src, name, onDownload, href, onShare }) {
  const modal = $("image-modal");
  if (!modal) return;
  const img = $("image-modal-img");
  const title = $("image-modal-title");
  const dlBtn = $("image-modal-download");
  const shareBtn = $("image-modal-share");
  const viewport = $("image-modal-viewport");

  lastActiveElement = document.activeElement;
  modal.hidden = false;
  document.body.classList.add("modal-open");

  const displayName = name || "Image";
  if (title) {
    title.textContent = displayName;
    title.title = displayName;
  }

  imageModalZoomed = false;
  if (viewport) {
    viewport.classList.remove("is-zoomed");
    viewport.scrollTop = 0;
    viewport.scrollLeft = 0;
  }
  updateImageModalZoomBtn();

  if (img) {
    img.src = src;
    img.alt = displayName;
  }

  activeImageDownload = onDownload || (() => downloadUrl(displayName, href || src));
  if (dlBtn) {
    dlBtn.onclick = () => {
      if (typeof activeImageDownload === "function") activeImageDownload();
    };
  }

  activeImageShare = onShare || (() => shareImage({ src, name: displayName, href }));
  if (shareBtn) {
    shareBtn.hidden = !navigator.share;
    shareBtn.onclick = () => {
      if (typeof activeImageShare === "function") activeImageShare();
    };
  }

  const closeBtn = $("image-modal-close");
  if (closeBtn) closeBtn.focus();

  document.removeEventListener("keydown", handleImageModalKey);
  document.addEventListener("keydown", handleImageModalKey);
}

function closeImageModal() {
  const modal = $("image-modal");
  if (!modal || modal.hidden) return;
  modal.hidden = true;
  document.body.classList.remove("modal-open");
  const img = $("image-modal-img");
  if (img) img.src = "";
  activeImageDownload = null;
  activeImageShare = null;
  const shareBtn = $("image-modal-share");
  if (shareBtn) shareBtn.onclick = null;
  document.removeEventListener("keydown", handleImageModalKey);
  if (lastActiveElement && typeof lastActiveElement.focus === "function") {
    try { lastActiveElement.focus(); } catch (_) {}
  }
}

function initImageModal() {
  const modal = $("image-modal");
  if (!modal) return;
  modal.addEventListener("click", (e) => {
    if (!e.target.closest("#image-modal-img") && !e.target.closest(".image-modal-bar")) {
      closeImageModal();
    }
  });
  const closeBtn = $("image-modal-close");
  if (closeBtn) closeBtn.addEventListener("click", closeImageModal);
  const zoomBtn = $("image-modal-zoom");
  if (zoomBtn) zoomBtn.addEventListener("click", toggleImageModalZoom);
  const img = $("image-modal-img");
  if (img) img.addEventListener("click", toggleImageModalZoom);

  // Delegated click handler: clicking any image in chat or files side panel opens full screen
  document.addEventListener("click", (e) => {
    const imgEl = e.target.closest("img");
    if (!imgEl || imgEl.closest("#image-modal")) return;
    if (imgEl.classList.contains("share-img") || imgEl.closest(".side-viewer-body, .share-body, .attach-thumbs, .attach-preview")) {
      e.preventDefault();
      const src = imgEl.src;
      const rawName = imgEl.alt || imgEl.title || "Image";
      const name = rawName.replace(/\s*[·—]\s*Click to view full screen$/, "");
      if (src) {
        openImageModal({ src, name });
      }
    }
  });
}

initImageModal();

// The pull-request chips and the agent usage chips sit in a sideways row with the
// scrollbar hidden. A sideways wheel already moves them. Holding the row and
// dragging does the same for a mouse that only scrolls up and down. A short
// press still clicks the chip. Touch keeps the browser's own scrolling.
const DRAG_STRIPS = ".pr-tab-track, .usage-track";
const DRAG_SLOP = 5;
let dragStripsReady = false;
let dragStripFrame = 0;

function markDragStrips() {
  const apply = () => {
    for (const track of document.querySelectorAll(DRAG_STRIPS)) {
      track.classList.toggle("drag-x", track.scrollWidth > track.clientWidth + 1);
    }
  };
  apply();
  if (dragStripFrame) return;
  dragStripFrame = requestAnimationFrame(() => {
    dragStripFrame = 0;
    apply();
  });
}

function initDragStrips() {
  if (dragStripsReady) return;
  dragStripsReady = true;
  let drag = null;
  let suppressClick = false;

  function endDrag(e) {
    if (!drag) return;
    if (e && e.pointerId !== undefined && e.type !== "blur" && e.pointerId !== drag.pointerId) return;
    const state = drag;
    drag = null;
    state.track.classList.remove("dragging");
    document.documentElement.classList.remove("drag-scrolling");
    if (state.captured) {
      try { state.track.releasePointerCapture(state.pointerId); } catch (_) { /* pointer already gone */ }
    }
    if (!state.dragged) return;
    suppressClick = true;
    setTimeout(() => { suppressClick = false; }, 0);
    const detail = {};
    if (e && e.type !== "blur" && e.clientX !== undefined) {
      detail.x = e.clientX;
      detail.y = e.clientY;
    }
    state.track.dispatchEvent(new CustomEvent("dragscrollend", { bubbles: true, detail }));
  }

  document.addEventListener("pointerdown", (e) => {
    if (drag) return;
    if (e.pointerType === "touch" || e.button !== 0 || e.isPrimary === false) return;
    const track = e.target.closest && e.target.closest(DRAG_STRIPS);
    if (!track) return;
    if (e.target.closest && e.target.closest("input, textarea, select, [contenteditable='true']")) return;
    if (track.scrollWidth <= track.clientWidth + 1) return;
    drag = {
      track,
      pointerId: e.pointerId,
      startX: e.clientX,
      startY: e.clientY,
      startScroll: track.scrollLeft,
      dragged: false,
      captured: false,
    };
  });

  document.addEventListener("pointermove", (e) => {
    if (!drag || e.pointerId !== drag.pointerId) return;
    const dx = e.clientX - drag.startX;
    const dy = e.clientY - drag.startY;
    if (!drag.dragged) {
      if (Math.abs(dx) < DRAG_SLOP) {
        if (Math.abs(dy) >= DRAG_SLOP) drag = null; // went up or down first: not a sideways drag
        return;
      }
      drag.dragged = true;
      drag.track.classList.add("dragging");
      document.documentElement.classList.add("drag-scrolling");
      if (window.getSelection) {
        const sel = window.getSelection();
        if (sel && sel.removeAllRanges) sel.removeAllRanges();
      }
      try {
        drag.track.setPointerCapture(e.pointerId);
        drag.captured = true;
      } catch (_) { /* synthetic events have nothing to capture */ }
      drag.track.dispatchEvent(new Event("dragscroll", { bubbles: true }));
    }
    drag.track.scrollLeft = drag.startScroll - dx;
  });

  document.addEventListener("pointerup", endDrag);
  document.addEventListener("pointercancel", endDrag);
  window.addEventListener("blur", endDrag);

  // The click that follows a drag would open the chip under the pointer.
  document.addEventListener("click", (e) => {
    if (!suppressClick) return;
    suppressClick = false;
    if (e.target.closest && e.target.closest(DRAG_STRIPS)) {
      e.preventDefault();
      e.stopPropagation();
    }
  }, true);

  document.addEventListener("pointerover", (e) => {
    const track = e.target.closest && e.target.closest(DRAG_STRIPS);
    if (!track) return;
    track.classList.toggle("drag-x", track.scrollWidth > track.clientWidth + 1);
  });
  window.addEventListener("resize", markDragStrips);
}

initDragStrips();

// ---- Resizable and Collapsible Sides ----
const DEFAULT_LEFT_WIDTH = 270;
const MIN_LEFT_WIDTH = 180;
const MAX_LEFT_WIDTH = 550;
const SNAP_LEFT_ZONE = 16;
const COLLAPSE_LEFT_THRESHOLD = 110;

let resizeTooltipEl = null;
function getResizeTooltip() {
  if (!resizeTooltipEl) {
    resizeTooltipEl = el("div", { id: "resize-tooltip", class: "resize-tooltip", hidden: "" });
    document.body.appendChild(resizeTooltipEl);
  }
  return resizeTooltipEl;
}

window.showResizeTooltip = function(width, isLocked, defaultWidth, x, y, customText) {
  const tip = getResizeTooltip();
  tip.hidden = false;
  tip.classList.toggle("snapped-lock", !!isLocked);
  if (customText) {
    tip.textContent = customText;
  } else if (isLocked) {
    tip.innerHTML = '<svg class="lock-icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><rect x="3" y="11" width="18" height="11" rx="2"/><path d="M7 11V7a5 5 0 0 1 10 0v4"/></svg> <span>Default (' + defaultWidth + 'px)</span>';
  } else {
    tip.textContent = width + "px";
  }
  tip.style.left = Math.max(10, Math.min(window.innerWidth - 140, x)) + "px";
  tip.style.top = Math.max(10, y - 36) + "px";
};

window.hideResizeTooltip = function() {
  const tip = getResizeTooltip();
  tip.hidden = true;
};

window.setLeftSidebarCollapsed = function(collapsed) {
  const ws = $("workspace");
  if (!ws) return;
  ws.classList.toggle("side-collapsed", collapsed);
  try { localStorage.setItem("unire_side_left_collapsed", String(collapsed)); } catch (_) {}
  const collapseBtn = $("side-collapse-btn");
  if (collapseBtn) collapseBtn.setAttribute("aria-expanded", String(!collapsed));
  const expandBtn = $("s-expand-side");
  if (expandBtn) expandBtn.setAttribute("aria-expanded", String(!collapsed));
  const wsExpandBtn = $("workspace-expand-btn");
  if (wsExpandBtn) wsExpandBtn.setAttribute("aria-expanded", String(!collapsed));
};

function initLeftSidebar() {
  const ws = $("workspace");
  const resizer = $("side-resizer");
  const collapseBtn = $("side-collapse-btn");
  const expandBtn = $("s-expand-side");
  const wsExpandBtn = $("workspace-expand-btn");
  if (!ws) return;

  // Restore saved width
  let savedWidth = DEFAULT_LEFT_WIDTH;
  try {
    const w = parseInt(localStorage.getItem("unire_side_left_w"), 10);
    if (!isNaN(w) && w >= MIN_LEFT_WIDTH && w <= MAX_LEFT_WIDTH) {
      savedWidth = w;
    }
  } catch (_) {}
  ws.style.setProperty("--side-left-w", savedWidth + "px");

  // Restore collapsed state
  try {
    if (localStorage.getItem("unire_side_left_collapsed") === "true") {
      setLeftSidebarCollapsed(true);
    }
  } catch (_) {}

  if (collapseBtn) {
    collapseBtn.addEventListener("click", () => setLeftSidebarCollapsed(true));
  }
  if (expandBtn) {
    expandBtn.addEventListener("click", () => setLeftSidebarCollapsed(false));
  }
  if (wsExpandBtn) {
    wsExpandBtn.addEventListener("click", () => setLeftSidebarCollapsed(false));
  }

  if (resizer) {
    let dragging = false;

    resizer.addEventListener("pointerdown", (e) => {
      if (e.button !== 0) return;
      e.preventDefault();
      dragging = true;
      if (resizer.setPointerCapture && e.pointerId) {
        try { resizer.setPointerCapture(e.pointerId); } catch (_) {}
      }
      ws.classList.add("resizing");
      resizer.classList.add("dragging");

      const onPointerMove = (ev) => {
        if (!dragging) return;
        const rawWidth = ev.clientX;

        if (rawWidth < COLLAPSE_LEFT_THRESHOLD) {
          showResizeTooltip(0, false, DEFAULT_LEFT_WIDTH, ev.clientX + 14, ev.clientY, "Minimize to side");
          resizer.classList.remove("snapped-lock");
          return;
        }

        let width = rawWidth;
        let isLocked = false;
        if (Math.abs(rawWidth - DEFAULT_LEFT_WIDTH) <= SNAP_LEFT_ZONE) {
          width = DEFAULT_LEFT_WIDTH;
          isLocked = true;
        } else {
          const maxW = Math.min(MAX_LEFT_WIDTH, window.innerWidth * 0.45);
          width = Math.max(MIN_LEFT_WIDTH, Math.min(maxW, rawWidth));
        }

        resizer.classList.toggle("snapped-lock", isLocked);
        showResizeTooltip(Math.round(width), isLocked, DEFAULT_LEFT_WIDTH, ev.clientX + 14, ev.clientY);
        ws.style.setProperty("--side-left-w", Math.round(width) + "px");
        if (ws.classList.contains("side-collapsed")) {
          ws.classList.remove("side-collapsed");
        }
      };

      const onPointerUp = (ev) => {
        if (!dragging) return;
        dragging = false;
        if (resizer.releasePointerCapture && ev.pointerId) {
          try { resizer.releasePointerCapture(ev.pointerId); } catch (_) {}
        }
        ws.classList.remove("resizing");
        resizer.classList.remove("dragging", "snapped-lock");
        hideResizeTooltip();
        document.removeEventListener("pointermove", onPointerMove);
        window.removeEventListener("pointermove", onPointerMove);
        document.removeEventListener("pointerup", onPointerUp);
        window.removeEventListener("pointerup", onPointerUp);
        window.removeEventListener("pointercancel", onPointerUp);

        const rawWidth = ev.clientX;
        if (rawWidth < COLLAPSE_LEFT_THRESHOLD) {
          setLeftSidebarCollapsed(true);
        } else {
          let finalWidth = rawWidth;
          if (Math.abs(rawWidth - DEFAULT_LEFT_WIDTH) <= SNAP_LEFT_ZONE) {
            finalWidth = DEFAULT_LEFT_WIDTH;
          } else {
            const maxW = Math.min(MAX_LEFT_WIDTH, window.innerWidth * 0.45);
            finalWidth = Math.max(MIN_LEFT_WIDTH, Math.min(maxW, rawWidth));
          }
          finalWidth = Math.round(finalWidth);
          ws.style.setProperty("--side-left-w", finalWidth + "px");
          setLeftSidebarCollapsed(false);
          try { localStorage.setItem("unire_side_left_w", String(finalWidth)); } catch (_) {}
        }
      };

      window.addEventListener("pointermove", onPointerMove);
      window.addEventListener("pointerup", onPointerUp);
      window.addEventListener("pointercancel", onPointerUp);
    });

    resizer.addEventListener("dblclick", () => {
      ws.style.setProperty("--side-left-w", DEFAULT_LEFT_WIDTH + "px");
      setLeftSidebarCollapsed(false);
      try { localStorage.setItem("unire_side_left_w", String(DEFAULT_LEFT_WIDTH)); } catch (_) {}
      resizer.classList.add("snapped-lock");
      setTimeout(() => resizer.classList.remove("snapped-lock"), 450);
    });

    resizer.addEventListener("keydown", (e) => {
      let currentW = DEFAULT_LEFT_WIDTH;
      try {
        const val = parseInt(ws.style.getPropertyValue("--side-left-w"), 10);
        if (!isNaN(val)) currentW = val;
      } catch (_) {}

      if (e.key === "ArrowLeft") {
        e.preventDefault();
        const next = currentW - 15;
        if (next < COLLAPSE_LEFT_THRESHOLD) {
          setLeftSidebarCollapsed(true);
        } else {
          const w = Math.max(MIN_LEFT_WIDTH, next);
          ws.style.setProperty("--side-left-w", w + "px");
          try { localStorage.setItem("unire_side_left_w", String(w)); } catch (_) {}
        }
      } else if (e.key === "ArrowRight") {
        e.preventDefault();
        setLeftSidebarCollapsed(false);
        const maxW = Math.min(MAX_LEFT_WIDTH, window.innerWidth * 0.45);
        const next = Math.min(maxW, currentW + 15);
        ws.style.setProperty("--side-left-w", next + "px");
        try { localStorage.setItem("unire_side_left_w", String(next)); } catch (_) {}
      } else if (e.key === "Home" || e.key === "Enter") {
        e.preventDefault();
        ws.style.setProperty("--side-left-w", DEFAULT_LEFT_WIDTH + "px");
        setLeftSidebarCollapsed(false);
        try { localStorage.setItem("unire_side_left_w", String(DEFAULT_LEFT_WIDTH)); } catch (_) {}
        resizer.classList.add("snapped-lock");
        setTimeout(() => resizer.classList.remove("snapped-lock"), 450);
      }
    });
  }
}

initLeftSidebar();
