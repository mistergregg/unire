"use strict";

// Pull requests of the open conversation: Unire asks whether to open one for a
// branch the agent pushed, then follows it (its state, checks, actions and
// comments) and can hand a failing check or a review comment back to the agent
// as a reply. After a merge it also follows the actions on the branch it landed
// on. Uses the helpers from app.js and chat.js.

let pullsData = { proposals: [], pulls: [] };
let pullsFor = ""; // the conversation pullsData belongs to
const openPulls = new Set(); // pull requests whose details are open, by key
let openPullTab = ""; // the pull request showing under the tab row; "" means the row is tucked away
let pullTabCursor = ""; // which tab stays in the tab order when none is open
const proposalEls = new Map(); // a proposal card is kept between refreshes, so what you typed in it stays
const updateEls = new Map(); // the same for the form that updates a pull request's text

// "Not now" is remembered in this browser, per conversation and branch.
const DISMISSED = "unire.pr.dismissed";
function dismissed() {
  try { return new Set(JSON.parse(localStorage.getItem(DISMISSED) || "[]")); } catch (_) { return new Set(); }
}
function dismiss(key) {
  const s = dismissed();
  s.add(key);
  try { localStorage.setItem(DISMISSED, JSON.stringify([...s].slice(-200))); } catch (_) { /* not remembered */ }
}
const proposalKey = (p) => [selectedRoot, p.serverId, p.repo, p.branch].join("/");
const pullKey = (p) => [p.serverId, p.repo, p.number].join("/");

function resetPulls() {
  pullsData = { proposals: [], pulls: [] };
  pullsFor = "";
  openPullTab = "";
  pullTabCursor = "";
  proposalEls.clear();
  updateEls.clear();
  $("pulls").replaceChildren();
  if (typeof renderSidePRs === "function") renderSidePRs({ proposals: [], pulls: [] });
}

async function refreshPulls() {
  if (currentView !== "session" || typeof thread === "undefined" || !thread.length) return;
  const token = pollToken;
  const root = selectedRoot;
  try {
    const d = await api("GET", "/api/sessions/" + encodeURIComponent(thread[thread.length - 1].s.id) + "/pulls");
    if (pollToken !== token || root !== selectedRoot) return;
    pullsData = d;
    pullsFor = root;
    renderPulls();
  } catch (_) { /* the chat works without it */ }
}

// Looks again every half minute while the chat is open: checks finish and
// reviewers comment without anything happening here.
async function watchPulls(token) {
  while (pollToken === token && currentView === "session") {
    await refreshPulls();
    await refreshLinks();
    await new Promise((res) => setTimeout(res, 30000));
  }
}

const CHECK_TEXT = { success: "checks passed", failure: "checks failing", pending: "checks running", none: "no checks" };

function summaryLine(p) {
  const failed = (p.checks || []).filter((c) => c.state === "failure").length;
  const bits = [CHECK_TEXT[p.summary] || ""];
  if (p.summary === "failure" && failed) bits[0] = failed + " of " + (p.checks || []).length + " checks failing";
  if ((p.comments || []).length) bits.push(p.comments.length + (p.comments.length === 1 ? " comment" : " comments"));
  return bits.filter(Boolean).join(" · ");
}

// A workflow run that is also listed as a check (the fallback when the token
// cannot read check runs) is shown once, under Actions.
function visibleChecks(p) {
  const keys = new Set((p.actions || []).map((a) => a.name + "\n" + (a.url || "")));
  return (p.checks || []).filter((c) => !keys.has(c.name + "\n" + (c.url || "")));
}

function rollup(actions) {
  if (!actions || !actions.length) return "none";
  if (actions.some((a) => a.state === "failure")) return "failure";
  if (actions.some((a) => a.state === "pending")) return "pending";
  return "success";
}

function actionPhrase(actions, summary) {
  const named = (state) => actions.filter((a) => a.state === state).map((a) => a.name);
  if (summary === "failure") {
    const n = named("failure");
    return n.slice(0, 3).join(", ") + (n.length > 3 ? "…" : "") + " failing";
  }
  if (summary === "pending") {
    const n = named("pending");
    return (n.length ? n.slice(0, 2).join(", ") + " " : "") + "running";
  }
  if (summary === "success") return "passed";
  return "";
}

// The line next to the checks: the actions on the branch it merged into, once
// those exist, otherwise the actions on the pull request itself.
function actionStatus(p) {
  const onBranch = p.state === "merged" && p.branchActions && p.branchActions.length;
  const list = onBranch ? p.branchActions : (p.actions || []);
  if (!list.length) return null;
  const summary = onBranch ? (p.branchSummary || rollup(list)) : rollup(list);
  const phrase = actionPhrase(list, summary);
  if (!phrase) return null;
  const text = onBranch ? ("on " + (p.base || "the branch") + ": " + phrase) : ("actions: " + phrase);
  return { summary, text };
}

function actionStatusSpan(p) {
  const s = actionStatus(p);
  if (!s) return null;
  return el("span", { class: "pr-checks " + s.summary }, s.text);
}

function actionItems(actions) {
  return el("ul", { class: "pr-list" }, ...actions.map((a) =>
    el("li", { class: "pr-check " + (a.state || "pending") }, el("span", { class: "dot" }),
      a.url ? el("a", { href: a.url, target: "_blank", rel: "noopener noreferrer" }, a.name) : a.name,
      el("span", { class: "muted" }, " " + (a.state || "")))));
}

function appendActionLists(parent, p) {
  if (p.actions && p.actions.length) {
    parent.append(el("div", { class: "pr-action-label" }, "Actions"), actionItems(p.actions));
  }
  if (p.state === "merged" && p.branchActions && p.branchActions.length) {
    parent.append(el("div", { class: "pr-action-label" }, "Actions on " + (p.base || "the branch it merged into")), actionItems(p.branchActions));
  }
}

function clipTask(s) {
  const chars = [...s];
  return chars.length > 80 ? chars.slice(0, 80).join("") : s;
}

function branchFailurePrompt(p) {
  const where = p.base || "the default branch";
  const failed = (p.branchActions || []).filter((a) => a.state === "failure");
  const lines = (failed.length ? failed : (p.branchActions || [])).map((a) => "- " + a.name + (a.url ? ": " + a.url : "")).join("\n");
  return "Pull request " + p.repo + " #" + p.number + " (" + p.url + ") was merged into " + where + ", and the actions there failed:\n" +
    lines + "\n\nFind out why. Fix it on a new branch from " + where + " and open a pull request. Do not push straight to " + where + ".";
}

function repoForPull(p, repos) {
  const found = (repos || []).find((r) => r.serverId === p.serverId && r.fullName === p.repo);
  if (!found || !found.cloneUrl) return null;
  return { serverId: found.serverId, fullName: found.fullName, cloneUrl: found.cloneUrl, base: p.base || "" };
}

// Opens the New chat form, starting from the branch the pull request landed on.
// Nothing is sent until the owner presses Start, and the agent is told not to
// push straight to that branch.
async function lookAtBranchFailure(p, repos) {
  const repo = repoForPull(p, repos);
  const where = p.base || "the default branch";
  await openNew({
    task: clipTask("Actions failed on " + (p.base || "main") + " after #" + p.number),
    repos: repo ? [repo] : [],
    prompt: branchFailurePrompt(p),
    note: "Starts from " + where + ", where the actions ran after #" + p.number + " merged. Nothing starts until you press Start.",
  });
}

function branchFailureButton(p, repos) {
  const where = p.base || "the default branch";
  const b = el("button", {
    type: "button", class: "small",
    title: "Opens a new chat starting from " + where + ". Nothing starts until you press Start.",
  }, "Look at this in a new chat");
  b.addEventListener("click", () => guarded(b, () => lookAtBranchFailure(p, repos)));
  return b;
}

// What the agent is told when you hand it a problem: the facts, and to push to the
// same branch so the pull request updates.
function commentsMessage(p) {
  const list = p.comments.slice(-10).map((c) => {
    const where = c.path ? " on " + c.path + (c.line ? ":" + c.line : "") : "";
    const body = c.body.length > 800 ? c.body.slice(0, 800) + "…" : c.body;
    return "- " + c.author + where + ": " + body;
  }).join("\n");
  return "People commented on the pull request for " + p.repo + " (#" + p.number + "):\n" + list +
    "\n\nAddress what needs a change on the same branch, push, and say what you did with `unire pr-reply`.";
}

function pullCard(p) {
  const key = pullKey(p);
  const state = el("span", { class: "pr-state " + (p.state || "unknown") }, p.state || "unknown");
  const checks = el("span", { class: "pr-checks " + p.summary }, summaryLine(p) + (p.fixTries ? " · auto-fix tried " + p.fixTries + (p.fixTries === 1 ? " time" : " times") : ""));
  const title = el("a", { class: "pr-title", href: p.url, target: "_blank", rel: "noopener noreferrer" }, "#" + p.number + " " + p.title);
  const head = el("div", { class: "pr-head" }, title, state);
  const details = el("details", { class: "pr-details" });
  details.open = openPulls.has(key);
  details.addEventListener("toggle", () => { if (details.open) openPulls.add(key); else openPulls.delete(key); });
  const summaryBits = [el("span", { class: "muted" }, p.repo + " · " + p.branch + (p.base ? " → " + p.base : "")), checks];
  const actionLine = actionStatusSpan(p);
  if (actionLine) summaryBits.push(actionLine);
  details.append(el("summary", {}, ...summaryBits));
  if (p.error) details.append(el("p", { class: "err" }, "Could not read it from the server: " + p.error));
  const shownChecks = visibleChecks(p);
  if (shownChecks.length) {
    details.append(el("ul", { class: "pr-list" }, ...shownChecks.map((c) =>
      el("li", { class: "pr-check " + c.state }, el("span", { class: "dot" }),
        c.url ? el("a", { href: c.url, target: "_blank", rel: "noopener noreferrer" }, c.name) : c.name,
        el("span", { class: "muted" }, " " + c.state)))));
  }
  appendActionLists(details, p);
  if (p.comments.length) {
    details.append(el("div", { class: "pr-comments" }, ...p.comments.map((c) =>
      el("div", { class: "pr-comment" },
        el("div", { class: "muted" }, c.author + (c.path ? " on " + c.path + (c.line ? ":" + c.line : "") : "")),
        el("div", { class: "said" }, c.body)))));
  }
  // Handing a problem to the agent only makes sense once it is free to take it.
  const tail = thread[thread.length - 1];
  const free = tail && isFinished(tail.s.status);
  const actions = el("div", { class: "pr-actions" });
  if (p.state === "open") {
    if (p.summary === "failure") actions.append(handButton("Ask the agent to fix the checks", async () => (await api("GET", "/api/sessions/" + encodeURIComponent(thread[thread.length - 1].s.id) + "/pulls/failure?serverId=" + encodeURIComponent(p.serverId) + "&repo=" + encodeURIComponent(p.repo) + "&number=" + p.number)).message, free));
    if (p.comments.length) actions.append(handButton("Ask the agent to address the comments", commentsMessage(p), free));
    // Auto-fix used all its tries: start over, the current commit included.
    if (pullsData.autoFix !== false && p.fixTries >= (pullsData.maxFix || 4)) actions.append(retryButton(free));
  } else if (p.state === "merged" && p.branchSummary === "failure") {
    const repos = (typeof thread !== "undefined" && thread[0] && thread[0].s && thread[0].s.repos) || [];
    actions.append(branchFailureButton(p, repos));
  }
  // Closing or reopening is done on the git server, not by the agent. Nothing is merged.
  actions.append(anotherButton(p, details));
  if (p.state === "open") actions.append(stateButton(p, false, "Close pull request"));
  else if (p.state === "closed") actions.append(stateButton(p, true, "Reopen pull request"));
  if (actions.children.length) details.append(actions);
  const up = (pullsData.updates || []).find((u) => u.serverId === p.serverId && u.repo === p.repo && u.number === p.number);
  return el("div", { class: "pr-card" }, head, details, up ? updateForm(p, up) : "");
}

function retryButton(free) {
  const b = el("button", { type: "button", class: "small", title: free ? "Give auto-fix its tries back and start a fix now if checks are failing" : "Available when the agent is not working" }, "Reset auto-fix and try again");
  b.disabled = !free;
  b.addEventListener("click", () => guarded(b, async () => {
    const tail = thread[thread.length - 1];
    await api("POST", "/api/sessions/" + encodeURIComponent(tail.s.id) + "/autofix/retry", {});
    await refreshPulls();
  }));
  return b;
}

function handButton(label, message, free) {
  const b = el("button", { type: "button", class: "small", title: free ? "" : "Available when the agent is not working" }, label);
  b.disabled = !free;
  b.addEventListener("click", () => guarded(b, async () => { await sendReply(typeof message === "function" ? await message() : message); }));
  return b;
}

function proposalCard(p) {
  const title = el("input", { type: "text", value: p.title, maxlength: "250", "aria-label": "Pull request title" });
  const body = el("textarea", { rows: "6", maxlength: "20000", "aria-label": "Pull request description" });
  body.value = p.body;
  const base = el("input", { type: "text", value: p.base || "", maxlength: "250", placeholder: "the repo's default branch", spellcheck: "false", "aria-label": "Branch the pull request goes into" });
  const more = el("details", { class: "pr-more" }, el("summary", {}, "Edit the description"), body);
  const open = el("button", { type: "button", class: "primary" }, "Open pull request");
  const later = el("button", { type: "button", class: "ghost" }, "Not now");
  const drop = el("button", { type: "button", class: "ghost", title: "Hide this offer everywhere unless a later turn pushes new changes" }, "Dismiss");
  open.addEventListener("click", () => guarded(open, async () => {
    const tail = thread[thread.length - 1];
    try {
      await api("POST", "/api/sessions/" + encodeURIComponent(tail.s.id) + "/pulls",
        { serverId: p.serverId, repo: p.repo, branch: p.branch, base: base.value.trim(), title: title.value, body: body.value });
    } catch (e) {
      // A refused token is the usual reason: say where to check it.
      if (/token|permission|rejected|not found/i.test(e.message)) {
        throw new Error(e.message + ". Check what the token may do on the Git servers page (Check pull requests).");
      }
      throw e;
    }
    await refreshPulls();
    await refreshLinks();
  }));
  later.addEventListener("click", () => { dismiss(proposalKey(p)); renderPulls(); });
  drop.addEventListener("click", () => guarded(drop, () => dismissProposal(p)));
  const card = el("div", { class: "pr-card propose" },
    el("div", { class: "pr-ask" }, "Open a pull request for ", el("strong", {}, p.repo), "? ",
      el("span", { class: "muted" }, "Branch "), el("code", {}, p.branch), el("span", { class: "muted" }, " into " + (p.base || "its default branch") + ".")),
    title, el("label", { class: "pr-base muted" }, "Into branch", base), more, el("div", { class: "pr-actions" }, open, later, drop));
  // The card is kept between refreshes so what you typed is not lost, but a later turn
  // can write a better title and description. Fields you have not touched follow the
  // newest text; one you edited stays as you left it.
  let offered = { title: p.title, body: p.body, base: p.base || "" };
  card.sync = (q) => {
    const next = { title: q.title, body: q.body, base: q.base || "" };
    if (title.value === offered.title) title.value = next.title;
    if (body.value === offered.body) body.value = next.body;
    if (base.value === offered.base) base.value = next.base;
    offered = next;
  };
  return card;
}

// A branch you said "not now" to stays one click away.
function laterButton(p) {
  const b = el("button", { type: "button", class: "ghost small" }, "Open a pull request for " + p.repo + "…");
  b.addEventListener("click", () => {
    const s = dismissed();
    s.delete(proposalKey(p));
    try { localStorage.setItem(DISMISSED, JSON.stringify([...s])); } catch (_) { /* not remembered */ }
    renderPulls();
  });
  return b;
}

async function dismissProposal(p) {
  const tail = thread && thread[thread.length - 1];
  if (!tail) return;
  await api("POST", "/api/sessions/" + encodeURIComponent(tail.s.id) + "/pulls/dismiss",
    { serverId: p.serverId, repo: p.repo, branch: p.branch, base: p.base || "" });
  const key = proposalKey(p);
  proposalEls.delete(key);
  const s = dismissed();
  if (s.delete(key)) {
    try { localStorage.setItem(DISMISSED, JSON.stringify([...s])); } catch (_) { /* not remembered */ }
  }
  await refreshPulls();
}

// Open first, then merged, then closed, newest number first inside each group,
// so the one still in play is at the start of the row.
function orderedPulls(pulls) {
  const rank = { open: 0, merged: 1, closed: 2 };
  return [...pulls].sort((a, b) => {
    const byState = (rank[a.state] ?? 3) - (rank[b.state] ?? 3);
    if (byState) return byState;
    return (b.number || 0) - (a.number || 0);
  });
}

// Keep a chip in the row without scrolling the whole chat.
function revealPullTab(tab) {
  const track = tab && tab.parentElement;
  if (!track) return;
  const left = tab.offsetLeft;
  const right = left + tab.offsetWidth;
  if (left < track.scrollLeft) track.scrollLeft = left;
  else if (right > track.scrollLeft + track.clientWidth) track.scrollLeft = right - track.clientWidth;
}

function focusPullTab(key) {
  const box = $("pulls");
  if (!box) return;
  for (const tab of box.querySelectorAll(".pr-tab")) {
    if (tab.dataset.key === key) {
      tab.focus({ preventScroll: true });
      revealPullTab(tab);
      return;
    }
  }
}

// Two or more pull requests become a thin row. The card stays hidden until a tab
// is clicked, and the same tab again tucks it away. One pull request stays a card.
function pullTabs(pulls) {
  const ordered = orderedPulls(pulls);
  if (openPullTab && !ordered.some((p) => pullKey(p) === openPullTab)) openPullTab = "";
  if (pullTabCursor && !ordered.some((p) => pullKey(p) === pullTabCursor)) pullTabCursor = "";
  const cursor = openPullTab || pullTabCursor || pullKey(ordered[0]);
  const track = el("div", { class: "pr-tab-track", role: "tablist", "aria-label": "Pull requests" });
  track.addEventListener("keydown", (e) => {
    const tabs = [...track.querySelectorAll(".pr-tab")];
    const i = tabs.indexOf(document.activeElement);
    if (i < 0) return;
    let next = -1;
    if (e.key === "ArrowRight") next = (i + 1) % tabs.length;
    else if (e.key === "ArrowLeft") next = (i - 1 + tabs.length) % tabs.length;
    else if (e.key === "Home") next = 0;
    else if (e.key === "End") next = tabs.length - 1;
    else return;
    e.preventDefault();
    tabs.forEach((t, n) => { t.tabIndex = n === next ? 0 : -1; });
    tabs[next].focus({ preventScroll: true });
    revealPullTab(tabs[next]);
  });
  for (const p of ordered) {
    const key = pullKey(p);
    const on = key === openPullTab;
    const state = p.state || "unknown";
    const label = "#" + p.number + (p.title ? " " + p.title : "") + ", " + state;
    const tab = el("button", {
      type: "button",
      class: "pr-tab " + state + (on ? " active" : ""),
      role: "tab",
      "data-key": key,
      "aria-selected": on ? "true" : "false",
      "aria-label": label,
      title: label,
      tabindex: key === cursor ? "0" : "-1",
    },
      el("span", { class: "pr-tab-dot", "aria-hidden": "true" }),
      el("span", { class: "pr-tab-num" }, "#" + p.number));
    if (p.title) tab.append(el("span", { class: "pr-tab-title" }, p.title));
    if (on) tab.setAttribute("aria-controls", "pr-tab-panel");
    tab.addEventListener("click", () => {
      openPullTab = openPullTab === key ? "" : key;
      pullTabCursor = key;
      renderPulls();
      focusPullTab(key);
    });
    track.append(tab);
  }
  const wrap = el("div", { class: "pr-tabs" }, track);
  const selected = ordered.find((p) => pullKey(p) === openPullTab);
  if (selected) {
    const card = pullCard(selected);
    card.id = "pr-tab-panel";
    card.setAttribute("role", "tabpanel");
    wrap.append(card);
  }
  return wrap;
}

// A refresh while the row is being dragged would throw the row away mid-gesture.
let pullsHoldRender = false;

function renderPulls() {
  const box = $("pulls");
  if (!box || pullsFor !== selectedRoot) return;
  if (box.querySelector(".pr-tab-track.dragging")) {
    pullsHoldRender = true;
    return;
  }
  pullsHoldRender = false;
  const stick = typeof nearBottom === "function" ? nearBottom() : false;
  const hide = dismissed();
  const tail = thread && thread[thread.length - 1];
  const idle = tail && isFinished(tail.s.status);
  const prevTrack = box.querySelector(".pr-tab-track");
  const keepScroll = prevTrack ? prevTrack.scrollLeft : 0;
  const cards = [];
  if (pullsData.pulls.length) cards.push(autoFixRow());
  if (pullsData.pulls.length >= 2) cards.push(pullTabs(pullsData.pulls));
  else cards.push(...pullsData.pulls.map(pullCard));
  const later = [];
  for (const p of pullsData.proposals) {
    if (!idle) continue; // ask once the agent has stopped, not while it works
    if (hide.has(proposalKey(p))) later.push(laterButton(p));
    else {
      const key = proposalKey(p);
      if (!proposalEls.has(key)) proposalEls.set(key, proposalCard(p));
      else proposalEls.get(key).sync(p);
      cards.push(proposalEls.get(key));
    }
  }
  if (later.length) cards.push(el("div", { class: "pr-later" }, ...later));
  box.replaceChildren(...cards);
  const track = box.querySelector(".pr-tab-track");
  if (track) {
    track.scrollLeft = keepScroll;
    const active = track.querySelector(".pr-tab.active");
    if (active) revealPullTab(active);
  }
  if (typeof markDragStrips === "function") markDragStrips();
  if (typeof renderSidePRs === "function") renderSidePRs(pullsData);
  if (stick && cards.length && typeof scrollToBottom === "function") scrollToBottom();
}

document.addEventListener("dragscrollend", (e) => {
  if (!pullsHoldRender || !e.target.classList || !e.target.classList.contains("pr-tab-track")) return;
  renderPulls();
});

function stateButton(p, open, label) {
  const b = el("button", { type: "button", class: "small" + (open ? "" : " danger"), title: open ? "Open it again" : "Close it without merging" }, label);
  b.addEventListener("click", () => {
    if (!open && !confirm("Close #" + p.number + " on " + p.repo + "? Nothing is merged or deleted, and you can reopen it.")) return;
    guarded(b, async () => {
      const tail = thread[thread.length - 1];
      await api("POST", "/api/sessions/" + encodeURIComponent(tail.s.id) + "/pulls/state",
        { serverId: p.serverId, repo: p.repo, number: p.number, open });
      await refreshPulls();
    });
  });
  return b;
}

// The same branch can go into more than one branch (a release branch, say): this
// opens another pull request for it with a different target.
function anotherButton(p, details) {
  const b = el("button", { type: "button", class: "small", title: "Open a pull request from this branch into another branch" }, "Open another into…");
  b.addEventListener("click", () => {
    const base = el("input", { type: "text", maxlength: "250", placeholder: "branch, for example release/1.2", spellcheck: "false", "aria-label": "Branch to go into" });
    const go = el("button", { type: "submit", class: "primary small" }, "Open");
    const form = el("form", { class: "pr-another", autocomplete: "off" }, base, go);
    form.addEventListener("submit", (ev) => {
      ev.preventDefault();
      const target = base.value.trim();
      if (!target) return;
      guarded(go, async () => {
        const tail = thread[thread.length - 1];
        await api("POST", "/api/sessions/" + encodeURIComponent(tail.s.id) + "/pulls",
          { serverId: p.serverId, repo: p.repo, branch: p.branch, base: target, title: p.title + " (into " + target + ")" });
        await refreshPulls();
      });
    });
    b.replaceWith(form);
    base.focus();
  });
  return b;
}

// ---- links to other chats ----
// A chat can have been started from another (shown as a link), can follow a parent chat
// (and say how many updates it has not been told), and can be the parent of others.
let linksData = null;

async function refreshLinks() {
  if (currentView !== "session" || typeof thread === "undefined" || !thread.length) return;
  const token = pollToken;
  const root = selectedRoot;
  try {
    const d = await api("GET", "/api/sessions/" + encodeURIComponent(thread[thread.length - 1].s.id) + "/links");
    if (pollToken !== token || root !== selectedRoot) return;
    linksData = d;
    renderLinks();
  } catch (_) { /* the chat works without it */ }
}

const chatLink = (v) => {
  const a = el("a", { href: "#" + v.id, class: "chat-link", title: v.status ? v.status : "" }, v.title);
  a.addEventListener("click", (e) => { e.preventDefault(); guarded(null, () => openSession(v.id)); });
  return a;
};

function renderLinks() {
  const box = $("s-links");
  if (!box || !linksData) return;
  const parts = [];
  if (linksData.forkedFrom) parts.push(el("span", { class: "pill" }, "started from ", chatLink(linksData.forkedFrom)));
  if (linksData.parent) {
    const p = linksData.parent;
    const unlink = el("button", { type: "button", class: "ghost tiny", title: "Stop following this chat" }, "Unlink");
    unlink.addEventListener("click", () => guarded(unlink, async () => { await setParentChat(""); }));
    parts.push(el("span", { class: "pill" + (p.updates ? " alert" : "") }, "parent ", chatLink(p),
      p.updates ? el("strong", {}, " · " + p.updates + " new") : ""), unlink);
  } else {
    const set = el("button", { type: "button", class: "ghost tiny", title: "Follow another chat: this one hears what it does" }, "Set parent…");
    set.addEventListener("click", () => {
      const others = sideList.filter((s) => s.id !== selectedRoot && !(linksData.children || []).some((c) => c.id === s.id));
      const sel = el("select", { "aria-label": "Parent chat" }, el("option", { value: "" }, "Choose a chat…"),
        ...others.map((s) => el("option", { value: s.id }, s.task)));
      sel.addEventListener("change", () => { if (sel.value) guarded(sel, () => setParentChat(sel.value)); });
      set.replaceWith(sel);
      sel.focus();
    });
    parts.push(set);
  }
  if ((linksData.children || []).length) {
    parts.push(el("span", { class: "pill" }, "followed by ", ...linksData.children.flatMap((c, i) => (i ? [", ", chatLink(c)] : [chatLink(c)]))));
  }
  box.replaceChildren(...parts);
}

async function setParentChat(parent) {
  const tail = thread[thread.length - 1];
  linksData = await api("POST", "/api/sessions/" + encodeURIComponent(tail.s.id) + "/parent", { parent });
  renderLinks();
}

// "New chat from this": the New chat form with this conversation's repos on the branches it
// pushed, and a note; the new chat is told what happened here.
$("s-fork").addEventListener("click", () => guarded($("s-fork"), async () => {
  const tail = thread[thread.length - 1];
  if (!tail) return;
  const f = await api("GET", "/api/sessions/" + encodeURIComponent(tail.s.id) + "/fork");
  await openNew({
    task: "", repos: f.repos.map((r) => ({ ...r })), forkFrom: f.id,
    note: "Starting from “" + f.title + "”: the new chat is told what happened there and starts from the branches it pushed.",
  });
}));

// Whether Unire starts a fix by itself when this conversation's pull request fails its
// checks: it reads why from the CI log, tells the agent, and the agent pushes a fix.
function autoFixRow() {
  const box = el("input", { type: "checkbox", id: "autofix-box" });
  box.checked = pullsData.autoFix !== false;
  box.addEventListener("change", () => guarded(box, async () => {
    const tail = thread[thread.length - 1];
    const r = await api("POST", "/api/sessions/" + encodeURIComponent(tail.s.id) + "/autofix", { on: box.checked });
    pullsData.autoFix = r.autoFix;
  }));
  return el("label", { class: "pr-auto" }, box,
    el("span", { class: "pr-auto-text" },
      el("span", { class: "pr-auto-title" }, "Fix failing checks and keep the branch up to date"),
      el("span", { class: "muted pr-auto-sub" }, "Unire reads why they failed and asks the agent to fix it, up to " + (pullsData.maxFix || 4) + " tries per pull request, starting over each time you reply.")));
}

// A later turn pushed to this pull request's branch, so the pull request already has the
// new commits; its title and description are what went stale. This offers the new text,
// written from the turn that pushed, for you to look at and apply.
function updateForm(p, up) {
  const key = pullKey(p) + "/" + up.title + "/" + up.body.length;
  if (updateEls.has(key)) return updateEls.get(key);
  const title = el("input", { type: "text", value: up.title, maxlength: "250", "aria-label": "New pull request title" });
  const body = el("textarea", { rows: "6", maxlength: "20000", "aria-label": "New pull request description" });
  body.value = up.body;
  const apply = el("button", { type: "button", class: "primary small" }, "Update the pull request's text");
  apply.addEventListener("click", () => guarded(apply, async () => {
    const tail = thread[thread.length - 1];
    await api("POST", "/api/sessions/" + encodeURIComponent(tail.s.id) + "/pulls/update",
      { serverId: p.serverId, repo: p.repo, number: p.number, title: title.value, body: body.value });
    updateEls.delete(key);
    await refreshPulls();
  }));
  const box = el("details", { class: "pr-update" },
    el("summary", {}, "Later work was added to this branch. Update the title and description to match?"),
    title, body, el("div", { class: "pr-actions" }, apply));
  updateEls.set(key, box);
  return box;
}

// ---- cross-repo pull requests overview ----
let prOverviewState = "all"; // "all", "open", "merged", "closed"
let prOverviewWatch = 0;
const prLive = new Map(); // pullKey -> the live view, including actions

function initPullsOverview() {
  const toolbar = document.querySelector("#view-prs .prs-toolbar");
  if (!toolbar) return;
  toolbar.addEventListener("click", (e) => {
    const btn = e.target.closest("[data-pr-state]");
    if (!btn) return;
    prOverviewState = btn.dataset.prState;
    toolbar.querySelectorAll("[data-pr-state]").forEach((b) => {
      const active = b === btn;
      b.classList.toggle("active", active);
      b.setAttribute("aria-selected", String(active));
    });
    renderPullsOverview();
  });
  const search = $("prs-search");
  if (search) search.addEventListener("input", renderPullsOverview);
  const refresh = $("prs-refresh");
  if (refresh) refresh.addEventListener("click", () => guarded(refresh, openPullsOverview));
}
initPullsOverview();

async function refreshPullOverview() {
  try {
    const d = await api("GET", "/api/pulls");
    prLive.clear();
    for (const p of (d && d.pulls) || []) prLive.set(pullKey(p), p);
  } catch (_) { /* the list still shows, without the action lines */ }
}

async function openPullsOverview() {
  stopPolling();
  show("prs");
  const token = ++prOverviewWatch;
  await refreshSidebar();
  await refreshPullOverview();
  if (prOverviewWatch !== token || currentView !== "prs") return;
  renderPullsOverview();
  watchPullOverview(token);
}

// Looks again while this page is open: a merge starts new actions, and they finish later.
async function watchPullOverview(token) {
  while (prOverviewWatch === token && currentView === "prs") {
    await new Promise((res) => setTimeout(res, 30000));
    if (prOverviewWatch !== token || currentView !== "prs") return;
    await refreshPullOverview();
    if (prOverviewWatch !== token || currentView !== "prs") return;
    renderPullsOverview();
  }
}

function renderPullsOverview() {
  const listEl = $("prs-list");
  if (!listEl) return;
  const q = ($("prs-search") ? $("prs-search").value : "").trim().toLowerCase();
  const rows = [];
  for (const s of sideList || []) {
    for (const p of s.pulls || []) {
      const live = prLive.get(pullKey(p));
      const shown = live ? Object.assign({}, p, live) : p;
      const state = shown.state || "open";
      if (prOverviewState !== "all" && state !== prOverviewState) continue;
      if (q && !(shown.repo + " " + shown.title + " " + shown.branch + " " + (shown.base || "") + " " + s.task + " #" + shown.number).toLowerCase().includes(q)) continue;
      rows.push({ s, p: shown, state });
    }
  }
  const rank = { open: 0, merged: 1, closed: 2 };
  rows.sort((a, b) => (rank[a.state] ?? 3) - (rank[b.state] ?? 3) || lastTouched(b.s) - lastTouched(a.s));

  if (!rows.length) {
    listEl.replaceChildren(el("p", { class: "muted" },
      q || prOverviewState !== "all" ? "No pull requests match this filter." : "No pull requests opened from your chats yet."));
    return;
  }

  listEl.replaceChildren(...rows.map(({ s, p, state }) => {
    const chatBtn = el("button", { type: "button", class: "ghost compact" }, "Open chat →");
    chatBtn.addEventListener("click", () => guarded(chatBtn, async () => {
      await openSession(s.id);
      if (typeof setSidePanelOpen === "function") setSidePanelOpen(true);
      if (typeof selectSideTab === "function") selectSideTab("prs");
    }));
    const extIcon = el("span", { class: "btn-icon", "aria-hidden": "true" });
    extIcon.innerHTML = iconSvg("external");
    const extLink = el("a", { class: "button ghost compact", href: p.url, target: "_blank", rel: "noopener noreferrer" }, "Git server", extIcon);
    const rowActions = el("div", { class: "pr-actions" }, chatBtn, extLink);
    if (p.state === "merged" && p.branchSummary === "failure") rowActions.append(branchFailureButton(p, s.repos));
    const status = actionStatusSpan(p);

    return el("div", { class: "pr-overview-card " + (p.state || state) },
      el("div", { class: "pr-head" },
        el("a", { class: "pr-title", href: p.url, target: "_blank", rel: "noopener noreferrer" }, "#" + p.number + " " + p.title),
        el("span", { class: "pr-state " + (p.state || state) }, p.state || state)),
      el("div", { class: "pr-overview-meta" },
        el("span", {}, p.repo + " · ", el("code", {}, p.branch), p.base ? " → " + p.base : ""),
        el("span", {}, s.task + " · " + ago(lastTouched(s)))),
      status ? el("div", { class: "pr-overview-meta" }, status) : "",
      rowActions);
  }));
}
