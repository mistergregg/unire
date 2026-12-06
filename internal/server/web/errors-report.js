"use strict";

// Sends script errors in this page to the server's error list (Errors page). Loaded
// first so it sees errors from every other script. Only the message, the script's
// name and line, a stack and the name of the page are sent, never page contents.
(function () {
  const seen = new Set();
  let sent = 0;
  function report(message, source, line, stack) {
    message = String(message || "").slice(0, 500);
    if (!message || seen.has(message) || sent >= 20) return;
    seen.add(message);
    sent++;
    try {
      fetch("/api/client-errors", {
        method: "POST",
        headers: { "Content-Type": "application/json", "X-Requested-With": "unire" },
        credentials: "same-origin",
        keepalive: true,
        body: JSON.stringify({
          message, source: String(source || "").slice(0, 200), line: line | 0,
          stack: String(stack || "").slice(0, 4000), page: location.hash.split("=")[0].split("/")[0],
        }),
      }).catch(() => {});
    } catch (_) { /* reporting must never break the page */ }
  }
  window.addEventListener("error", (e) => {
    if (e.target && e.target !== window) return; // a failed image or script load, not a script error
    report(e.message, e.filename, e.lineno, e.error && e.error.stack);
  });
  window.addEventListener("unhandledrejection", (e) => {
    const r = e.reason;
    report("Unhandled promise rejection: " + (r && r.message ? r.message : r), "", 0, r && r.stack);
  });
})();
