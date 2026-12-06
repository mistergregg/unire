"use strict";

// The Errors tab under Health: what went wrong, grouped and counted. Uses helpers from app.js.

let errorsFilter = "new";
const ERR_SOURCE = { server: "Server", http: "Request", agent: "Agent", browser: "Browser" };

async function loadErrors() {
  document.querySelectorAll("#health-pane-errors [data-errfilter]").forEach((b) =>
    b.classList.toggle("active", b.dataset.errfilter === errorsFilter));
  $("errors-summary").textContent = "Loading…";
  let res;
  try { res = await api("GET", "/api/errors" + (errorsFilter ? "?status=" + errorsFilter : "")); }
  catch (e) { $("errors-summary").textContent = e.message; return; }
  const n = res.errors.length;
  $("errors-summary").textContent = n
    ? n + (errorsFilter === "new" ? " new" : "") + " kind" + (n === 1 ? "" : "s") + " of error"
    : errorsFilter === "new" ? "No new errors." : "Nothing here.";
  $("errors-list").replaceChildren(...res.errors.map(errorRow));
  updateErrorsBadge(res.new);
}

async function openErrors() {
  return openHealth("errors");
}

async function refreshErrorsBadge() {
  try { updateErrorsBadge((await api("GET", "/api/errors?status=new")).new); } catch (_) { /* the badge is optional */ }
}

function updateErrorsBadge(newCount) {
  if (newCount === undefined) return;
  const nav = $("tab-health");
  if (nav) nav.title = newCount ? "Health (" + newCount + " new error" + (newCount === 1 ? "" : "s") + ")" : "Health";
  for (const id of ["nav-errors-count", "health-tab-errors-count"]) {
    const badge = $(id);
    if (!badge) continue;
    badge.textContent = newCount;
    badge.hidden = !newCount;
  }
}

function errorRow(e) {
  const act = async (fn) => { try { await fn(); } catch (err) { banner(err.message, true); return; } loadErrors(); };
  const btn = (text, fn) => el("button", { class: "ghost", type: "button", onclick: () => act(fn) }, text);
  const setStatus = (status) => () => api("POST", "/api/errors/" + e.id + "/status", { status });
  const when = e.count > 1 ? e.count + " times, first " + ago(e.firstSeen) + ", last " + ago(e.lastSeen) : "once, " + ago(e.lastSeen);
  return el("div", { class: "error-row " + e.status },
    el("div", { class: "error-head" },
      el("span", { class: "badge" }, ERR_SOURCE[e.source] || e.source),
      el("span", { class: "muted small" }, e.where),
      e.reopened ? el("span", { class: "badge warn", title: "Marked fixed, then it happened again" }, "came back " + e.reopened + "×") : ""),
    el("div", { class: "error-msg" }, e.message),
    el("div", { class: "muted small" }, when),
    e.detail ? el("details", {}, el("summary", {}, "Details"), el("pre", { class: "error-detail" }, e.detail)) : "",
    el("div", { class: "error-actions" },
      el("button", { class: "ghost", type: "button", title: "Start a new chat that looks into this error",
        onclick: () => guarded(null, () => lookIntoError(e)) }, "Look into it"),
      e.status === "new" ? btn("Mark seen", setStatus("seen")) : "",
      e.status !== "fixed" ? btn("Mark fixed", setStatus("fixed")) : btn("Reopen", setStatus("new")),
      btn("Delete", () => api("DELETE", "/api/errors/" + e.id))));
}

// "Look into it": the New chat form with a message that describes the error, so an
// agent can find the cause. The owner adds the repo it is about and sends it.
function lookIntoError(e) {
  const at = (unix) => new Date(unix * 1000).toISOString();
  const lines = [
    "Unire reported this error. Find out why it happens and fix the cause.",
    "",
    "Kind: " + (ERR_SOURCE[e.source] || e.source) + (e.where ? " (" + e.where + ")" : ""),
    "Error: " + e.message,
    "Seen: " + (e.count > 1 ? e.count + " times, first " + at(e.firstSeen) + ", last " + at(e.lastSeen) : "once, " + at(e.lastSeen)),
  ];
  if (e.reopened) lines.push("It came back " + e.reopened + " time" + (e.reopened === 1 ? "" : "s") + " after being marked fixed.");
  if (e.detail) lines.push("", "Details:", e.detail);
  return openNew({
    task: "", repos: [], prompt: lines.join("\n"),
    note: "This chat looks into an error from the Errors page. Add the repo it is about, then send.",
  });
}

document.querySelectorAll("#health-pane-errors [data-errfilter]").forEach((b) =>
  b.addEventListener("click", () => { errorsFilter = b.dataset.errfilter; guarded(null, loadErrors); }));
$("errors-refresh").addEventListener("click", () => guarded($("errors-refresh"), loadErrors));
