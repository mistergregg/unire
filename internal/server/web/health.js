"use strict";

// The Health page: what Unire depends on, whether each is working, and what to do when
// it is not. Uses helpers from app.js.

const HEALTH_LABEL = { ok: "OK", warn: "Look at this", bad: "Broken", unknown: "Unknown" };
const HEALTH_TABS = ["checks", "errors"];
let activeHealthTab = "checks";
let healthChecksLoaded = false;

function selectHealthTab(tab, updateHash) {
  const next = HEALTH_TABS.includes(tab) ? tab : "checks";
  activeHealthTab = next;
  document.querySelectorAll("#view-health [data-health-tab]").forEach((btn) => {
    const active = btn.dataset.healthTab === next;
    btn.classList.toggle("active", active);
    btn.setAttribute("aria-selected", String(active));
  });
  for (const id of HEALTH_TABS) {
    const pane = $("health-pane-" + id);
    if (pane) pane.hidden = id !== next;
  }
  $("health-refresh").hidden = next !== "checks";
  $("errors-refresh").hidden = next !== "errors";
  if (updateHash && currentView === "health") {
    setViewHash(next === "checks" ? "health" : "health/" + next);
  }
}

async function loadHealthChecks() {
  $("health-summary").textContent = "Checking… (the agents and git servers are asked too, which can take a few seconds)";
  $("health-list").replaceChildren();
  let res;
  try { res = await api("GET", "/api/health"); } catch (e) { $("health-summary").textContent = e.message; return; }
  healthChecksLoaded = true;
  const bad = res.checks.filter((c) => c.status === "bad").length;
  const warn = res.checks.filter((c) => c.status === "warn" || c.status === "unknown").length;
  $("health-summary").textContent = bad ? bad + " problem" + (bad === 1 ? "" : "s") + " to fix" + (warn ? ", " + warn + " to look at" : "")
    : warn ? warn + " thing" + (warn === 1 ? "" : "s") + " to look at, nothing broken" : "Everything looks fine.";
  $("health-summary").className = bad ? "err" : "muted";
  // What needs attention comes first.
  const rank = { bad: 0, warn: 1, unknown: 2, ok: 3 };
  const sorted = [...res.checks].sort((a, b) => rank[a.status] - rank[b.status]);
  $("health-list").replaceChildren(...sorted.map((c) =>
    el("div", { class: "health-row " + c.status },
      el("span", { class: "dot", title: HEALTH_LABEL[c.status] }),
      el("div", { class: "health-body" },
        el("div", { class: "health-name" }, c.name, el("span", { class: "muted small" }, "  " + HEALTH_LABEL[c.status])),
        el("div", { class: "health-summary" }, c.summary),
        c.fix ? el("div", { class: "health-fix" }, c.fix) : ""))));
}

async function switchHealthTab(tab) {
  const next = HEALTH_TABS.includes(tab) ? tab : "checks";
  selectHealthTab(next, true);
  if (next === "errors") {
    if (typeof loadErrors === "function") await loadErrors();
    return;
  }
  if (!healthChecksLoaded) await loadHealthChecks();
}

async function openHealth(tab) {
  stopPolling();
  show("health");
  const next = HEALTH_TABS.includes(tab) ? tab : activeHealthTab;
  selectHealthTab(next, true);
  if (next === "errors") {
    if (typeof loadErrors === "function") await loadErrors();
    return;
  }
  await loadHealthChecks();
}

bindTabBar(document.querySelector("#view-health .health-tabs"), ".settings-tab", (btn) => guarded(null, () => switchHealthTab(btn.dataset.healthTab)));
$("health-refresh").addEventListener("click", () => guarded($("health-refresh"), loadHealthChecks));
