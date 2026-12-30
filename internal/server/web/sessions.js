"use strict";

// Sessions pages: the list, the New session form with its repo picker, and
// a session's live log. Uses the helpers from app.js.

let pollToken = null;
function stopPolling() { pollToken = null; }

function statusBadge(status) { return el("span", { class: "badge st-" + status }, status); }
const isFinished = (status) => status !== "queued" && status !== "running";

// ---- the list of conversations (the sidebar) ----
// The Chats page is one page: every conversation in a list on the left, and the
// open one (or the new-chat form) on the right. The list is refreshed every few
// seconds by attention.js, and right away when something changes.
let sideList = [];       // the last list from the server
let selectedRoot = null; // the conversation open on the right

function clearSelectedSession() {
  if (selectedRoot === null) return;
  selectedRoot = null;
  setHash("");
  if (sideList.length) renderSidebar(sideList);
}

async function openSessions() {
  stopPolling();
  selectedRoot = null;
  setHash("");
  show("sessions");
  await refreshSidebar();
}

async function refreshSidebar() {
  try { renderSidebar(await api("GET", "/api/sessions")); } catch (e) { banner(e.message, true); }
}

// One list, the chat you acted on last first. The server says when that was (lastActive:
// a message you sent or an answer you gave, a reply, or its agent finishing). A chat whose
// agent is working has the pulsing blue dot, and one that waits for you says so, wherever
// it is in the list.
const lastTouched = (s) => s.lastActive || s.startedAt || s.createdAt;


const SIDE_BATCH = 50;
let sideSignature = "";
let sideFilter = "all"; // "all", "active", or "prs"
let sideVisibleCount = SIDE_BATCH;
let sideTotalFiltered = 0;
let sideObserver = null;

function loadNextSidebarBatch() {
  if (sideVisibleCount >= sideTotalFiltered) return;
  sideVisibleCount += SIDE_BATCH;
  renderSidebar(sideList);
}

function initSideFilters() {
  const btns = { all: $("side-filter-all"), active: $("side-filter-active"), prs: $("side-filter-prs") };
  for (const [mode, btn] of Object.entries(btns)) {
    if (!btn) continue;
    btn.addEventListener("click", () => {
      if (sideFilter === mode) return;
      sideFilter = mode;
      sideVisibleCount = SIDE_BATCH;
      for (const [m, b] of Object.entries(btns)) {
        if (!b) continue;
        b.classList.toggle("active", m === mode);
        b.setAttribute("aria-selected", String(m === mode));
      }
      sideSignature = "";
      renderSidebar(sideList);
    });
  }
}
initSideFilters();

const isOpenPR = (p) => (p.state || "open") === "open";
const hasOpenPR = (s) => (s.pulls || []).some(isOpenPR);
const isActiveSession = (s) => {
  const st = s.latestStatus || s.status;
  return Boolean(s.waiting || st === "running" || st === "queued");
};

function renderSidebar(list) {
  sideList = list;
  const q = ($("side-search").value || "").trim().toLowerCase();

  const openPRsTotal = list.reduce((acc, s) => acc + (s.pulls || []).filter(isOpenPR).length, 0);
  const filterBadge = $("side-filter-prs-count");
  if (filterBadge) {
    filterBadge.textContent = openPRsTotal;
    filterBadge.hidden = openPRsTotal === 0;
  }
  const navPrsBadge = $("nav-prs-count");
  if (navPrsBadge) {
    navPrsBadge.textContent = openPRsTotal;
    navPrsBadge.hidden = openPRsTotal === 0;
  }
  const navToggleBadge = $("side-nav-toggle-badge");
  if (navToggleBadge) {
    navToggleBadge.textContent = openPRsTotal;
    navToggleBadge.hidden = openPRsTotal === 0;
  }

  const activeTotal = list.filter(isActiveSession).length;
  const activeBadge = $("side-filter-active-count");
  if (activeBadge) {
    activeBadge.textContent = activeTotal;
    activeBadge.hidden = activeTotal === 0;
  }

  let filtered = list;
  if (sideFilter === "prs") {
    filtered = list.filter((s) => (s.pulls || []).length > 0); // every pull request, merged and closed too
  } else if (sideFilter === "active") {
    filtered = list.filter(isActiveSession);
  }

  const shown = !q ? filtered : filtered.filter((s) =>
    (s.task + " " + s.agent + " " + s.repos.map((r) => r.fullName).join(" ")).toLowerCase().includes(q));
  const sorted = [...shown].sort((a, b) =>
    (sideFilter === "prs" ? Number(hasOpenPR(b)) - Number(hasOpenPR(a)) : 0) ||
    lastTouched(b) - lastTouched(a) || b.createdAt - a.createdAt);
  sideTotalFiltered = sorted.length;
  const visible = sorted.slice(0, sideVisibleCount);
  // Draw again only when something changed, so the little lights keep pulsing
  // instead of starting over every few seconds.
  const sig = q + "|" + sideFilter + "|" + selectedRoot + "|" + visible.length + "|" + sorted.length + "|" + Math.floor(Date.now() / 60000) + "|" +
    visible.map((s) => [s.id, s.task, s.status, s.latestStatus, s.waiting, s.unviewed ? 1 : 0, s.private ? 1 : 0, s.lastActive, (s.pulls || []).map((p) => p.number + ":" + p.state).join("-")].join(":")).join(",");
  if (sig === sideSignature) return;
  sideSignature = sig;
  const emptyText = q ? "No chats match."
    : sideFilter === "prs" ? "No chats with pull requests."
    : sideFilter === "active" ? "No active or waiting chats."
    : "No chats yet. Add a git server, then press New chat.";
  const listEl = $("session-list");
  const prevScroll = listEl.scrollTop;
  if (sideObserver) { sideObserver.disconnect(); sideObserver = null; }
  if (!visible.length) {
    listEl.replaceChildren(el("p", { class: "muted" }, emptyText));
    return;
  }
  const nodes = visible.map(sessionRow);
  const remaining = sorted.length - visible.length;
  if (remaining > 0) {
    const moreBtn = el("button", { type: "button", class: "ghost compact side-more" },
      "Load more (" + remaining + " more)");
    moreBtn.addEventListener("click", loadNextSidebarBatch);
    nodes.push(moreBtn);
    if ("IntersectionObserver" in window) {
      sideObserver = new IntersectionObserver((entries) => {
        if (entries.some((e) => e.isIntersecting)) loadNextSidebarBatch();
      }, { rootMargin: "80px" });
      sideObserver.observe(moreBtn);
    }
  }
  listEl.replaceChildren(...nodes);
  if (prevScroll > 0) listEl.scrollTop = prevScroll;
}
$("session-list").addEventListener("scroll", () => {
  const listEl = $("session-list");
  if (listEl.scrollTop + listEl.clientHeight >= listEl.scrollHeight - 40) loadNextSidebarBatch();
});
$("side-search").addEventListener("input", () => { sideVisibleCount = SIDE_BATCH; sideSignature = ""; renderSidebar(sideList); });

function sessionRow(s) {
  const open = () => guarded(null, () => openSession(s.id));
  const status = s.latestStatus || s.status;
  const light = s.waiting ? "needs" : (status === "running" || status === "queued") ? "live"
    : status === "done" ? "done" : (status === "failed" || status === "interrupted") ? "failed" : "";

  const rawPulls = s.pulls || [];
  const pulls = sideFilter === "prs"
    ? [...rawPulls].sort((a, b) => Number(isOpenPR(b)) - Number(isOpenPR(a)))
    : rawPulls;
  let pullsRow = "";
  if (pulls.length > 0) {
    const pills = pulls.map((p) => {
      const state = p.state || "open";
      const stateText = state === "merged" ? "merged" : state === "closed" ? "closed" : "open";
      const tooltipText = p.repo + " #" + p.number + ": " + p.title + " (" + stateText + ")";
      const prIcon = el("span", { class: "pr-icon", "aria-hidden": "true" });
      prIcon.innerHTML = '<svg viewBox="0 0 16 16" aria-hidden="true"><circle cx="4.5" cy="3.5" r="1.5"/><circle cx="4.5" cy="12.5" r="1.5"/><circle cx="11.5" cy="6" r="1.5"/><path d="M4.5 5v6M11.5 7.5c0 2.5-3.5 2-7 3.5"/></svg>';
      const pill = el("span", {
        class: "pr-pill " + state,
        title: tooltipText,
        tabindex: "0",
        role: "button",
        "aria-label": tooltipText
      },
        prIcon,
        el("span", { class: "pr-num" }, "#" + p.number),
        el("span", { class: "pr-state-label" }, stateText)
      );
      pill.addEventListener("click", (e) => {
        e.preventDefault(); // the row is a link: this opens the pull requests instead
        e.stopPropagation();
        guarded(null, async () => {
          await openSession(s.id);
          if (typeof setSidePanelOpen === "function") setSidePanelOpen(true);
          if (typeof selectSideTab === "function") selectSideTab("prs");
        });
      });
      return pill;
    });
    pullsRow = el("div", { class: "item-pulls" }, ...pills);
  }

  // A link to the chat, so a middle click, Ctrl/Cmd+click or the right-click menu opens it
  // in a new tab or window. A plain click opens it here without reloading the page.
  const row = el("a", { class: "side-item " + light + (s.unviewed ? " unviewed" : "") + (s.id === selectedRoot ? " selected" : ""),
    href: "#c=" + encodeURIComponent(s.id) },
    el("span", { class: "dot" }),
    el("div", { class: "side-item-content" },
      el("div", { class: "item-head" }, s.automation ? automationMark(s.automation) : "", s.private ? el("span", { class: "private-mark", title: "This chat is not kept" }, "Private") : "", el("span", { class: "name", title: s.task }, s.task), el("span", { class: "when" }, ago(lastTouched(s)))),
      el("div", { class: "muted small-line" }, s.agent + " · " + s.repos.map((r) => r.fullName.split("/").pop()).join(", ")),
      pullsRow,
      s.waiting ? el("span", { class: "badge st-attention" }, "needs you") : ""));
  if (s.unviewed) row.setAttribute("aria-label", s.task + " (finished since you last looked)");
  row.addEventListener("click", (e) => {
    if (e.button !== 0 || e.ctrlKey || e.metaKey || e.shiftKey || e.altKey) return; // the browser opens it elsewhere
    e.preventDefault();
    open();
  });
  row.addEventListener("keydown", (e) => { if (e.key === " ") { e.preventDefault(); open(); } });
  return row;
}

// A small clock before the name of an automation's chat.
function automationMark(name) {
  const m = el("span", { class: "auto-mark", title: "Automation: " + name, "aria-label": "Automation" });
  m.innerHTML = iconSvg("clock");
  return m;
}

// The address shows which chat is open, so a refresh or a link comes back to it.
function setHash(id) {
  try { history.replaceState(null, "", id ? "#c=" + encodeURIComponent(id) : location.pathname + location.search); } catch (_) { /* not important */ }
}

$("new-session").addEventListener("click", () => guarded(null, openNew));
$("new-private-session").addEventListener("click", () => guarded(null, () => openNew({ private: true })));
$("side-mark-read").addEventListener("click", () => {
  if (typeof markChatsViewed === "function") markChatsViewed(sideList.filter((s) => s.unviewed).map((s) => s.id));
});
$("empty-new").addEventListener("click", () => guarded(null, openNew));
$("empty-new-private").addEventListener("click", () => guarded(null, () => openNew({ private: true })));
$("new-back").addEventListener("click", () => guarded(null, openSessions));
$("s-back").addEventListener("click", () => guarded(null, openSessions));
document.querySelectorAll(".page-back").forEach((b) => b.addEventListener("click", () => guarded(null, openSessions)));

// ---- new session ----
let selected = []; // { serverId, fullName, cloneUrl, base, defaultBranch }
let serverList = [];
let workspaceList = [];
let lastResults = [];
let forkFrom = ""; // the conversation the New chat form starts from, if any

let newLoadToken = null;

// prefill (optional): { task, repos, note, prompt, private, forkFrom, taskId } for
// continuing an earlier session, pre-checking Private, or starting with a message.
async function openNew(prefill) {
  stopPolling();
  const token = (newLoadToken = {});
  selectedRoot = null;
  setHash("");
  $("n-submit").disabled = false;
  $("new-form").reset();
  // reset restores the checkboxes. It does not clear the disabled flag Private
  // sets, or the memory choice it was holding, so put those back too.
  memoryBeforePrivate = null;
  $("n-memory").disabled = false;
  $("n-memory-help").textContent = memoryHelpDefault;
  const opts = $("n-options");
  if (opts) opts.open = Boolean(prefill && prefill.private);
  newAttach.discard();
  $("n-prompt").style.height = "";
  selected = [];
  lastResults = [];
  $("n-note").hidden = true;
  forkFrom = (prefill && prefill.forkFrom) || "";
  newTaskId = (prefill && prefill.taskId) || "";
  $("n-results").replaceChildren(); $("n-results").hidden = true;
  $("n-parent").replaceChildren(el("option", { value: "" }, "None"), ...sideList.filter((c) => !c.private).map((c) => el("option", { value: c.id }, c.task)));
  $("n-suggest").hidden = true;
  if (prefill) {
    if (prefill.task) $("n-task").value = prefill.task;
    if (prefill.repos) selected = prefill.repos;
    if (prefill.note) { $("n-note").textContent = prefill.note; $("n-note").hidden = false; }
    if (prefill.prompt) $("n-prompt").value = prefill.prompt;
    if (prefill.private) {
      $("n-private").checked = true;
      $("n-private").dispatchEvent(new Event("change"));
    }
  }
  if (!prefill || (!prefill.prompt && !prefill.private && !prefill.forkFrom && !prefill.taskId)) {
    try {
      const draft = localStorage.getItem("unire_draft_new");
      if (draft) $("n-prompt").value = draft;
    } catch (_) {}
  }
  autoGrowPrompt();
  updateNewPromptCount();
  renderSelected();

  // Fill from any cached lists immediately so workspaces and models do not wait on /api/agents.
  const cachedAgents = newAgents.length ? newAgents : (typeof agentChoices !== "undefined" ? agentChoices : []);
  if (cachedAgents.length) {
    $("n-agent").replaceChildren(...cachedAgents.map((a) => el("option", { value: a.id },
      a.label + (a.loggedIn === false ? " (not signed in)" : ""))));
    newModel.fill(cachedAgents.find((a) => a.id === $("n-agent").value), "");
  }
  if (workspaceList.length) fillWorkspaceSelect();
  if (serverList.length) {
    $("n-server").replaceChildren(...serverList.map((s) => el("option", { value: s.id }, s.name)));
    $("n-server").hidden = serverList.length < 2;
    $("n-query").disabled = false;
    $("n-query").placeholder = "Add a repo: search your git servers";
  }
  if (networkInfo) fillNetworkSelect();

  show("new");
  if (sideList.length) renderSidebar(sideList);
  refreshSidebar();

  const active = () => newLoadToken === token && currentView === "new";
  await Promise.all([
    api("GET", "/api/servers").then((servers) => {
      if (!active()) return;
      const prevServer = $("n-server").value;
      serverList = servers;
      $("n-server").replaceChildren(...servers.map((s) => el("option", { value: s.id }, s.name)));
      if (prevServer && servers.some((s) => s.id === prevServer)) $("n-server").value = prevServer;
      $("n-server").hidden = servers.length < 2; // nothing to choose with one server
      $("n-query").disabled = !servers.length;
      $("n-query").placeholder = servers.length ? "Add a repo: search your git servers" : "Add a git server first (Git servers tab)";
    }),
    api("GET", "/api/workspaces").then((workspaces) => {
      if (!active()) return;
      const prevWs = $("n-workspace").value;
      workspaceList = workspaces;
      fillWorkspaceSelect();
      if (prevWs && workspaces.some((w) => w.id === prevWs)) $("n-workspace").value = prevWs;
    }),
    api("GET", "/api/network").then((net) => {
      if (!active()) return;
      networkInfo = net;
      fillNetworkSelect();
    }),
    api("GET", "/api/agents").then((agents) => {
      if (!active()) return;
      const prevAgent = $("n-agent").value;
      const prevModel = newModel.value();
      newAgents = agents;
      $("n-agent").replaceChildren(...agents.map((a) => el("option", { value: a.id }, agentOptionLabel(a))));
      if (prevAgent && agents.some((a) => a.id === prevAgent)) $("n-agent").value = prevAgent;
      newModel.fill(agents.find((a) => a.id === $("n-agent").value), prevModel);
      fillNetworkSelect();
    }),
  ]);
}

// The mode a new chat with the chosen agent gets when "Default" is picked: the
// saved default, or the agent's own (an agent on the owner's server starts in
// agent-only mode).
function defaultNetworkMode() {
  const own = networkInfo.agentModes && networkInfo.agentModes[$("n-agent").value];
  return own || networkInfo.mode;
}

// fillNetworkSelect lists the modes, naming the default the chosen agent gets,
// and keeps the owner's pick.
function fillNetworkSelect() {
  if (!networkInfo) return;
  const prev = $("n-network").value;
  const id = defaultNetworkMode();
  const def = networkInfo.modes.find((m) => m.id === id);
  $("n-network").replaceChildren(
    el("option", { value: "" }, "Default: " + (def ? def.label : id)),
    ...networkInfo.modes.map((m) => el("option", { value: m.id }, m.label)));
  if (prev && networkInfo.modes.some((m) => m.id === prev)) $("n-network").value = prev;
  updateNetworkDesc();
}

function updateNetworkDesc() {
  if (!networkInfo) return;
  const id = $("n-network").value || defaultNetworkMode();
  const warn = id === "full" ? " Use this only for repos you trust." : "";
  const off = !networkInfo.protection.available && id !== "full" ? " Not available right now: " + networkInfo.protection.reason + "." : "";
  $("n-network-desc").textContent = modeText(id) + warn + off;
  $("n-network-desc").className = id === "full" || off ? "err" : "muted";
}
$("n-network").addEventListener("change", updateNetworkDesc);

function fillWorkspaceSelect() {
  $("n-workspace").hidden = !workspaceList.length;
  $("n-workspace").replaceChildren(
    el("option", { value: "" }, "Load a saved workspace…"),
    ...workspaceList.map((w) => el("option", { value: w.id }, w.name + " (" + w.repos.length + " repos)")));
}

$("n-workspace").addEventListener("change", () => {
  const w = workspaceList.find((x) => x.id === $("n-workspace").value);
  if (!w) return;
  selected = w.repos.map((r) => ({ ...r, defaultBranch: "" }));
  renderSelected(); renderResults();
});

const key = (r) => r.serverId + "/" + r.fullName;

// The chosen repos, as small chips inside the prompt box. The branch field is
// optional: empty means the repo's default branch.
function renderSelected() {
  $("n-selected").hidden = !selected.length;
  $("n-selected").replaceChildren(...selected.map((r, i) => {
    const base = el("input", { placeholder: r.defaultBranch || "branch", value: r.base || "", maxlength: "100", title: "Base branch (empty: the default)", "aria-label": "Base branch for " + r.fullName });
    base.addEventListener("input", () => { selected[i].base = base.value.trim(); });
    const remove = el("button", { type: "button", class: "ghost", title: "Remove", "aria-label": "Remove " + r.fullName }, "×");
    remove.addEventListener("click", () => { selected.splice(i, 1); renderSelected(); renderResults(); suggestSoon(); });
    return el("span", { class: "chip" }, el("span", { class: "name" }, r.fullName), base, remove);
  }));
}

// Search results open under the search field and close when it loses focus.
let resultsOpen = false;
function renderResults() {
  const box = $("n-results");
  box.replaceChildren(...lastResults.map((r) => {
    const already = selected.some((s) => key(s) === key(r));
    const row = el("button", { type: "button", class: "result" },
      el("span", { class: "name" }, r.fullName),
      el("span", { class: "muted" }, (already ? "added" : (r.private ? "private" : "public")) + (r.description ? " · " + r.description : "")));
    row.disabled = already;
    row.addEventListener("click", () => {
      selected.push({ serverId: r.serverId, fullName: r.fullName, cloneUrl: r.cloneUrl, base: "", defaultBranch: r.defaultBranch });
      renderSelected(); renderResults();
    });
    return row;
  }));
  box.hidden = !lastResults.length || !resultsOpen;
}
$("n-results").addEventListener("mousedown", (e) => e.preventDefault()); // keep the search field focused while clicking

async function searchRepos() {
  const id = $("n-server").value;
  if (!id) throw new Error("Add a git server first.");
  const repos = await api("GET", "/api/servers/" + encodeURIComponent(id) + "/repos?q=" + encodeURIComponent($("n-query").value));
  lastResults = repos.map((r) => ({ ...r, serverId: id }));
  renderResults();
  if (!repos.length && resultsOpen) {
    $("n-results").replaceChildren(el("p", { class: "muted" }, "No matching repos."));
    $("n-results").hidden = false;
  }
}
// Search as you type (and once on opening the box), so there is no Search button.
let searchTimer = null;
const searchSoon = (ms) => {
  clearTimeout(searchTimer);
  searchTimer = setTimeout(() => searchRepos().catch((e) => banner(e.message, true)), ms);
};
$("n-query").addEventListener("input", () => searchSoon(300));
$("n-query").addEventListener("focus", () => { resultsOpen = true; renderResults(); if (!lastResults.length) searchSoon(0); });
$("n-query").addEventListener("blur", () => { resultsOpen = false; $("n-results").hidden = true; });
$("n-query").addEventListener("keydown", (e) => { if (e.key === "Enter") e.preventDefault(); });
$("n-server").addEventListener("change", () => searchSoon(0));

const refsOf = () => selected.map(({ serverId, fullName, cloneUrl, base }) => ({ serverId, fullName, cloneUrl, base }));

$("n-ws-save").addEventListener("click", () => guarded($("n-ws-save"), async () => {
  const name = $("n-ws-name").value.trim();
  if (!name) throw new Error("Give the workspace a name.");
  if (!selected.length) throw new Error("Choose at least one repo first.");
  await api("POST", "/api/workspaces", { name, repos: refsOf() });
  workspaceList = await api("GET", "/api/workspaces");
  fillWorkspaceSelect();
  $("n-ws-name").value = "";
  banner("Workspace saved.");
}));

// The model for the first message follows the agent picked for it.
let newAgents = [];
const newModel = modelPicker($("n-model"), $("n-model-name"));
$("n-agent").addEventListener("change", () => {
  newModel.fill(newAgents.find((a) => a.id === $("n-agent").value), "");
  fillNetworkSelect();
});

// Private reads memory and does not write it, so the memory switch is not a second choice.
const memoryHelpDefault = $("n-memory-help").textContent;
let memoryBeforePrivate = null;
$("n-private").addEventListener("change", () => {
  const on = $("n-private").checked;
  if (on) {
    memoryBeforePrivate = $("n-memory").checked;
    $("n-memory").checked = true;
  } else if (memoryBeforePrivate !== null) {
    $("n-memory").checked = memoryBeforePrivate;
    memoryBeforePrivate = null;
  }
  $("n-memory").disabled = on;
  $("n-memory-help").textContent = on
    ? "A private chat reads project memory and does not update it."
    : memoryHelpDefault;
  if (typeof syncNewChatSelection === "function") syncNewChatSelection();
  if (currentView === "new" && typeof setViewHash === "function") {
    setViewHash(on ? "new-private" : "new");
  }
});

// Files attached to the first message.
const newAttach = attachPicker($("n-files"), $("n-attach"), $("n-prompt"), $("n-previews"));

let newTaskId = ""; // the task the new chat carries on ("Continue in a new chat"), or a new one

$("new-form").addEventListener("submit", (e) => {
  e.preventDefault();
  if (newAttach.busy()) { banner("Wait for the files to finish uploading.", true); return; }
  guarded($("n-submit"), async () => {
    const s = await api("POST", "/api/sessions", {
      task: $("n-task").value, agent: $("n-agent").value, model: newModel.value(), prompt: $("n-prompt").value,
      network: $("n-network").value, memory: $("n-memory").checked, private: $("n-private").checked, repos: refsOf(),
      forkFrom, parent: $("n-parent").value, images: newAttach.list(), taskId: newTaskId,
    });
    newTaskId = "";
    newAttach.clear();
    $("n-private").checked = false;
    $("n-private").dispatchEvent(new Event("change"));
    try { localStorage.removeItem("unire_draft_new"); } catch (_) {}
    await openSession(s.id);
  });
});

const NEW_PROMPT_MAX = 20000;
function updateNewPromptCount() {
  const elCount = $("n-prompt-count");
  if (!elCount) return;
  const len = $("n-prompt").value.length;
  elCount.hidden = len < 15000;
  if (!elCount.hidden) {
    elCount.textContent = len.toLocaleString() + " / " + NEW_PROMPT_MAX.toLocaleString() + " characters";
    elCount.className = "char-count small " + (len >= NEW_PROMPT_MAX ? "limit" : "warn");
  }
}
$("n-prompt").addEventListener("input", () => {
  updateNewPromptCount();
  if ($("n-private").checked) return;
  try {
    const v = $("n-prompt").value;
    if (v) localStorage.setItem("unire_draft_new", v);
    else localStorage.removeItem("unire_draft_new");
  } catch (_) {}
});

// ---- repo suggestions for what you are writing ----
// Leave the repos empty and Unire picks them from your message (the repos it names,
// and those usually used with them); here it says which, and offers the near misses.
let suggestTimer = null;
let suggestSeq = 0;
function suggestSoon() {
  clearTimeout(suggestTimer);
  suggestTimer = setTimeout(suggestRepos, 600);
}
$("n-prompt").addEventListener("input", suggestSoon);

// Grow the prompt box with its text, up to a limit; it scrolls after that.
function autoGrowPrompt() {
  const box = $("n-prompt");
  box.style.height = "auto";
  box.style.height = Math.min(Math.max(box.scrollHeight, 132), 360) + "px";
}
$("n-prompt").addEventListener("input", autoGrowPrompt);
$("n-prompt").addEventListener("keydown", (e) => {
  if (e.key === "Enter" && (e.ctrlKey || e.metaKey)) {
    e.preventDefault();
    $("new-form").requestSubmit();
  }
});

async function suggestRepos() {
  const box = $("n-suggest");
  const text = $("n-prompt").value.trim();
  if (!serverList.length || text.length < 4) { box.hidden = true; return; }
  const seq = ++suggestSeq;
  let res;
  try { res = await api("POST", "/api/repos/suggest", { prompt: text, have: refsOf() }); } catch (_) { return; }
  if (seq !== suggestSeq) return;
  renderSuggest(res.candidates);
}

function renderSuggest(cands) {
  const box = $("n-suggest");
  const fresh = cands.filter((c) => !selected.some((s) => key(s) === key({ serverId: c.serverId, fullName: c.fullName })));
  const autos = fresh.filter((c) => c.auto);
  const rest = fresh.filter((c) => !c.auto);
  const add = (c) => {
    selected.push({ serverId: c.serverId, fullName: c.fullName, cloneUrl: c.cloneUrl, base: "", defaultBranch: c.defaultBranch });
    renderSelected();
    suggestSoon();
  };
  const chip = (c, label) => {
    const b = el("button", { type: "button", class: "chip ghost", title: c.why.join("; ") }, label + c.fullName);
    b.addEventListener("click", () => add(c));
    return b;
  };
  const parts = [];
  if (!selected.length && autos.length) {
    parts.push(el("div", { class: "muted" }, "Unire will use ", el("strong", {}, autos.map((c) => c.fullName).join(", ")),
      " (from your message" + (autos.some((c) => c.why.some((w) => w.startsWith("usually"))) ? " and what you usually use together" : "") +
      "). Choose repos yourself to change that."));
  } else if (selected.length && autos.length) {
    parts.push(el("div", { class: "muted" }, "Usually needed with these:"), el("div", { class: "chips" }, ...autos.map((c) => chip(c, "+ "))));
  }
  if (rest.length) {
    parts.push(el("div", { class: "muted" }, !selected.length && !autos.length ? "Did you mean:" : "Maybe also:"),
      el("div", { class: "chips" }, ...rest.slice(0, 4).map((c) => chip(c, "+ "))));
  }
  box.replaceChildren(...parts);
  box.hidden = !parts.length;
}
