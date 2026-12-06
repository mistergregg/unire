// ---- tasks ----
// A task is a piece of work: it starts with a chat, can be carried on in later
// chats, and a chat can hold several. The Tasks page lists them with the agents
// and models that worked on them; a task's page shows its chats, pull requests
// and what happened, and lets the owner say how it went.

let taskList = [];
let taskLabels = [];

const TASK_STATUS_TEXT = { open: "open", running: "running", review: "in review", merged: "merged", closed: "closed" };
const LABEL_TEXT = { "small-fix": "small fix", feature: "feature", ui: "UI", deps: "dependencies", refactor: "refactor", docs: "docs", question: "question", other: "other" };
const labelText = (l) => LABEL_TEXT[l] || l;

function taskStatusBadge(status) {
  const cls = { running: "st-running", review: "task-review", merged: "st-done", closed: "st-stopped" }[status] || "";
  return el("span", { class: "badge " + cls }, TASK_STATUS_TEXT[status] || status);
}

function outcomeBadge(t) {
  if (t.outcome === "worked") return el("span", { class: "badge task-worked" }, "worked");
  if (t.outcome === "rework") return el("span", { class: "badge task-rework" }, "needed another go");
  return null;
}

function labelBadge(t) {
  if (t.label) return el("span", { class: "badge task-label" }, labelText(t.label));
  if (t.guess) return el("span", { class: "badge task-label guess", title: "Worked out from the task: nothing was pushed. Set a kind of work to change it." }, labelText(t.guess) + "?");
  return null;
}

async function openTasks() {
  stopPolling();
  show("tasks");
  const data = await api("GET", "/api/tasks");
  taskList = data.tasks || [];
  taskLabels = data.labels || [];
  const keep = $("tasks-label").value;
  $("tasks-label").replaceChildren(el("option", { value: "" }, "Any kind of work"),
    ...taskLabels.map((l) => el("option", { value: l }, labelText(l))));
  $("tasks-label").value = keep;
  renderTasks();
}

function taskMatches(t) {
  const status = $("tasks-status").value;
  const label = $("tasks-label").value;
  const q = $("tasks-search").value.trim().toLowerCase();
  const kind = t.label || t.guess || "";
  if (label && kind !== label) return false;
  if (q && !t.title.toLowerCase().includes(q)) return false;
  switch (status) {
    case "active": return t.status === "open" || t.status === "review" || t.status === "running";
    case "merged": return t.status === "merged";
    case "unmarked": return !t.outcome && (t.status === "merged" || t.status === "closed");
    case "question": return kind === "question";
    case "closed": return t.status === "closed";
  }
  return true;
}

function renderTasks() {
  const shown = taskList.filter(taskMatches);
  $("tasks-count").textContent = shown.length === taskList.length
    ? taskList.length + " task" + (taskList.length === 1 ? "" : "s")
    : shown.length + " of " + taskList.length + " tasks";
  if (!shown.length) {
    $("tasks-list").replaceChildren(el("p", { class: "muted" },
      taskList.length ? "No task matches." : "No tasks yet. Every chat starts one."));
    return;
  }
  $("tasks-list").replaceChildren(...shown.map(taskRow));
}

function taskRow(t) {
  const facts = [];
  facts.push(t.agents.length ? t.agents.join(", ") : "no turns yet");
  facts.push(t.turns + " turn" + (t.turns === 1 ? "" : "s"));
  if (t.pulls) facts.push(t.pulls + " pull request" + (t.pulls === 1 ? "" : "s"));
  if (t.chats.length > 1) facts.push(t.chats.length + " chats");
  if (t.lastAt) facts.push(ago(t.lastAt));
  const row = el("div", { class: "item task-item link" },
    el("div", { class: "tile-head" },
      el("div", { class: "tile-title" },
        el("span", { class: "name" }, t.title || "(untitled)"),
        el("div", { class: "tile-sub" }, facts.join(" · "))),
      ...[labelBadge(t), outcomeBadge(t), taskStatusBadge(t.status)].filter(Boolean)));
  row.tabIndex = 0;
  const go = () => guarded(null, () => openTask(t.id));
  row.addEventListener("click", go);
  row.addEventListener("keydown", (e) => { if (e.key === "Enter") go(); });
  return row;
}

$("tasks-status").addEventListener("change", renderTasks);
$("tasks-label").addEventListener("change", renderTasks);
$("tasks-search").addEventListener("input", renderTasks);
$("tasks-refresh").addEventListener("click", () => guarded($("tasks-refresh"), openTasks));

// ---- one task ----

let openTaskId = "";
let openTaskData = null;

async function openTask(id) {
  stopPolling();
  const d = await api("GET", "/api/tasks/" + encodeURIComponent(id));
  openTaskId = id;
  openTaskData = d;
  taskLabels = d.labels || taskLabels;
  show("task");
  setViewHash("task=" + encodeURIComponent(id));
  renderTask();
}

function renderTask() {
  const d = openTaskData;
  const t = d.task;
  $("task-title").textContent = t.title || "(untitled)";
  const sub = [t.agents.length ? t.agents.join(", ") : "no turns yet", t.turns + " turn" + (t.turns === 1 ? "" : "s")];
  if (t.createdAt) sub.push("started " + ago(t.createdAt));
  $("task-sub").textContent = sub.join(" · ");
  const badge = taskStatusBadge(t.status);
  $("task-status").className = badge.className;
  $("task-status").textContent = badge.textContent;

  const opts = [el("option", { value: "" }, t.guess ? "Not set (looks like a " + labelText(t.guess) + ")" : "Not set")];
  for (const l of taskLabels) opts.push(el("option", { value: l }, labelText(l)));
  $("task-label").replaceChildren(...opts);
  $("task-label").value = t.label || "";
  $("task-worked").setAttribute("aria-pressed", String(t.outcome === "worked"));
  $("task-rework").setAttribute("aria-pressed", String(t.outcome === "rework"));
  $("task-worked").classList.toggle("on", t.outcome === "worked");
  $("task-rework").classList.toggle("on", t.outcome === "rework");
  $("task-close").textContent = t.closedAt ? "Reopen" : "Close";
  $("task-close").title = t.closedAt ? "Open the task again" : "Mark the task as finished, or given up on";

  $("task-chats").replaceChildren(...(d.chats.length ? d.chats.map((c) => {
    const b = el("div", { class: "item link" }, el("span", { class: "name" }, c.title || c.id));
    b.addEventListener("click", () => guarded(null, () => openSession(c.id)));
    return b;
  }) : [el("p", { class: "muted" }, "No chat yet.")]));

  $("task-pulls").replaceChildren(...(d.pulls.length ? d.pulls.map((p) => {
    const a = el("a", { href: p.url, target: "_blank", rel: "noopener", class: "inline-link" }, p.repo + "#" + p.number);
    return el("div", { class: "item" },
      el("div", { class: "tile-head" },
        el("div", { class: "tile-title" }, a, el("div", { class: "tile-sub" }, p.title)),
        el("span", { class: "badge " + ({ merged: "st-done", closed: "st-stopped" }[p.state] || "task-review") }, p.state)));
  }) : [el("p", { class: "muted" }, "None.")]));

  $("task-timeline").replaceChildren(...taskTimeline(d));
}

// The turns and events of a task, oldest first.
function taskTimeline(d) {
  const items = [];
  for (const turn of d.turns) items.push({ at: turn.createdAt, order: 0, node: turnItem(turn) });
  d.events.forEach((e, i) => items.push({ at: e.at, order: 1 + i, node: eventItem(e) }));
  items.sort((a, b) => a.at - b.at || a.order - b.order);
  if (!items.length) return [el("li", { class: "muted" }, "Nothing yet.")];
  return items.map((x) => x.node);
}

function turnItem(turn) {
  const model = turn.ranModel || turn.model || "default model";
  const who = { "auto-fix": "fix started by Unire", automation: "automation run", owner: "your message" }[turn.startedBy] || turn.startedBy;
  const bits = [turn.agent + " · " + model, who];
  if (turn.startedAt && turn.finishedAt) bits.push(durationText(turn.finishedAt - turn.startedAt));
  if (!turn.agentRan && isFinished(turn.status)) bits.push("the agent never started");
  const li = el("li", { class: "task-turn link" },
    el("span", { class: "muted small" }, whenText(turn.createdAt)), " ",
    statusBadge(turn.status), " ", bits.join(" · "));
  li.title = "Open the chat";
  li.addEventListener("click", () => guarded(null, () => openSession(turn.chat || turn.id)));
  return li;
}

const EVENT_TEXT = {
  pr_opened: "pull request opened", pr_merged: "pull request merged", pr_closed: "pull request closed",
  pr_reopened: "pull request reopened", checks_passed: "checks passed", checks_failed: "checks failed",
  auto_fix: "Unire started a fix", automation_run: "automation ran", labeled: "kind of work set",
  marked: "marked", closed: "task closed", reopened: "task reopened",
};

function eventItem(e) {
  let detail = e.detail;
  if (e.kind === "marked") detail = e.detail === "worked" ? "worked" : e.detail === "rework" ? "needed another go" : "not marked";
  if (e.kind === "labeled") detail = e.detail ? labelText(e.detail) : "not set";
  if (e.kind === "checks_passed" || e.kind === "checks_failed") detail = e.detail.replace(/ ([0-9a-f]{7})[0-9a-f]*$/, " at $1");
  const cls = e.kind === "checks_failed" || e.kind === "pr_closed" ? " bad" : e.kind === "checks_passed" || e.kind === "pr_merged" ? " good" : "";
  return el("li", { class: "task-event" + cls },
    el("span", { class: "muted small" }, whenText(e.at)), " ",
    el("strong", {}, EVENT_TEXT[e.kind] || e.kind), detail ? " " + detail : "");
}

function durationText(s) {
  if (s < 60) return s + " s";
  if (s < 3600) return Math.round(s / 60) + " min";
  return (s / 3600).toFixed(1) + " h";
}

async function changeTask(change) {
  const d = await api("PATCH", "/api/tasks/" + encodeURIComponent(openTaskId), change);
  openTaskData = d;
  renderTask();
}

$("task-back").addEventListener("click", () => guarded(null, openTasks));
$("task-label").addEventListener("change", () => guarded(null, () => changeTask({ label: $("task-label").value })));
$("task-worked").addEventListener("click", () => guarded($("task-worked"), () =>
  changeTask({ outcome: openTaskData.task.outcome === "worked" ? "" : "worked" })));
$("task-rework").addEventListener("click", () => guarded($("task-rework"), () =>
  changeTask({ outcome: openTaskData.task.outcome === "rework" ? "" : "rework" })));
$("task-close").addEventListener("click", () => guarded($("task-close"), () =>
  changeTask({ closed: !openTaskData.task.closedAt })));
$("task-rename").addEventListener("click", () => {
  const title = prompt("Rename the task", openTaskData.task.title);
  if (title === null || !title.trim()) return;
  guarded($("task-rename"), () => changeTask({ title: title.trim() }));
});
$("task-continue").addEventListener("click", () => guarded($("task-continue"), () => {
  const t = openTaskData.task;
  return openNew({
    task: t.title, repos: [], taskId: t.id,
    note: "This chat carries on the task “" + t.title + "”: what it does counts toward that task.",
  });
}));

// ---- the task strip above a chat's message box ----
// It names the task the next message works on, opens it, and starts a new one
// ("new task from here"): the next message then works on that.

let chatTaskNext = ""; // a task the owner started here, for the next message
let chatTaskShown = "";

function chatTaskId() {
  if (chatTaskNext) return chatTaskNext;
  const tail = thread.length ? thread[thread.length - 1] : null;
  return tail && tail.s ? tail.s.taskId || "" : "";
}

async function updateChatTask(force) {
  const strip = $("chat-task");
  const id = chatTaskId();
  if (!id) { strip.hidden = true; chatTaskShown = ""; return; }
  if (!force && id === chatTaskShown) return;
  chatTaskShown = id;
  let t;
  try { t = (await api("GET", "/api/tasks/" + encodeURIComponent(id))).task; } catch (_) { strip.hidden = true; return; }
  if (chatTaskId() !== id) return; // moved on while loading
  const name = el("button", { type: "button", class: "chat-task-name", title: "Open the task" }, t.title || "(untitled)");
  name.addEventListener("click", () => guarded(null, () => openTask(id)));
  const fresh = el("button", { type: "button", class: "ghost compact", title: "The next message starts a new task in this chat, for example when you move on to something else" }, "New task from here");
  fresh.addEventListener("click", () => newTaskHere(fresh));
  const kids = [el("span", { class: "muted small" }, chatTaskNext ? "Next message starts" : "Task"), name];
  const lb = labelBadge(t);
  if (lb) kids.push(lb);
  if (chatTaskNext) {
    const undo = el("button", { type: "button", class: "ghost compact" }, "Keep the current task");
    undo.addEventListener("click", () => { chatTaskNext = ""; updateChatTask(true); });
    kids.push(undo);
  } else {
    kids.push(fresh);
  }
  strip.replaceChildren(...kids);
  strip.hidden = false;
}

function newTaskHere(btn) {
  const title = prompt("What is the new task? (a short title)");
  if (title === null || !title.trim()) return;
  const tail = thread[thread.length - 1];
  guarded(btn, async () => {
    const r = await api("POST", "/api/tasks", { title: title.trim(), chat: tail.s.id });
    chatTaskNext = r.task.id;
    await updateChatTask(true);
    $("reply-text").focus();
  });
}

// The task for the reply about to be sent: the new one, if the owner started one.
function takeChatTaskForReply() {
  const id = chatTaskNext;
  chatTaskNext = "";
  return id;
}

function resetChatTask() {
  chatTaskNext = "";
  chatTaskShown = "";
  $("chat-task").hidden = true;
}
