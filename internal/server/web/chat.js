"use strict";

// A conversation: the owner's messages, the agent's answers, and what happened
// in between folded away. Each reply is a new run of the agent that starts from
// the branch the one before pushed; the server chains them. Uses helpers from
// app.js and sessions.js.

// Claude Code reports rate-limit reset times in the sandbox's timezone (UTC),
// e.g. "resets 3:10am (UTC)" or "resets Nov 21, 6:50am (UTC)". Convert them to
// the viewer's local timezone using the event's timestamp as the reference date.
const UTC_RESET_RE = /\bresets\s+(?:([A-Za-z]{3})\s+(\d{1,2}),?\s+)?(\d{1,2})(?::(\d{2}))?(am|pm)\s*\(UTC\)/g;
const RESET_MONTHS = { jan: 0, feb: 1, mar: 2, apr: 3, may: 4, jun: 5, jul: 6, aug: 7, sep: 8, oct: 9, nov: 10, dec: 11 };

function formatLocalResets(text, eventTs) {
  if (!text || !text.includes("(UTC)")) return text;
  const refMs = typeof eventTs === "number" && eventTs > 0 ? eventTs * 1000 : Date.now();
  const ref = new Date(refMs);
  return text.replace(UTC_RESET_RE, (match, monStr, dayStr, hStr, mStr, ampm) => {
    const hour = parseInt(hStr, 10);
    const minute = mStr ? parseInt(mStr, 10) : 0;
    if (hour < 1 || hour > 12 || minute > 59) return match;
    const hour24 = (hour % 12) + (ampm.toLowerCase() === "pm" ? 12 : 0);
    let d;
    if (monStr) {
      const mon = RESET_MONTHS[monStr.toLowerCase()];
      const day = parseInt(dayStr, 10);
      if (mon === undefined || day < 1 || day > 31) return match;
      d = new Date(Date.UTC(ref.getUTCFullYear(), mon, day, hour24, minute, 0, 0));
      if (d.getUTCMonth() !== mon) return match;
      if (d.getTime() < refMs - 48 * 3600 * 1000) {
        d = new Date(Date.UTC(ref.getUTCFullYear() + 1, mon, day, hour24, minute, 0, 0));
      }
    } else {
      d = new Date(Date.UTC(ref.getUTCFullYear(), ref.getUTCMonth(), ref.getUTCDate(), hour24, minute, 0, 0));
      if (d.getTime() < refMs - 5 * 60 * 1000) {
        d = new Date(Date.UTC(ref.getUTCFullYear(), ref.getUTCMonth(), ref.getUTCDate() + 1, hour24, minute, 0, 0));
      }
    }
    const sameLocalDay = d.getFullYear() === ref.getFullYear() && d.getMonth() === ref.getMonth() && d.getDate() === ref.getDate();
    if (!monStr && sameLocalDay) {
      return "resets " + d.toLocaleTimeString([], { hour: "numeric", minute: "2-digit", timeZoneName: "short" });
    }
    return "resets " + d.toLocaleString([], { month: "short", day: "numeric", hour: "numeric", minute: "2-digit", timeZoneName: "short" });
  });
}

// ---- the agent's text, shown as formatted text ----
// Built from DOM nodes and textContent only, so nothing the agent prints is
// ever parsed as HTML. Links open only when they are http(s); anything else
// (such as file:// links into the sandbox) is shown as plain code.
const INLINE = /(`[^`\n]+`)|(\*\*[^*\n]+\*\*)|(\*[^*\s][^*\n]*?\*)|(\[[^\]\n]+\]\([^)\s]+\))|(https?:\/\/[^\s<>()]+)/g;

function inlineNodes(text) {
  const out = [];
  let last = 0;
  for (const m of text.matchAll(INLINE)) {
    if (m.index > last) out.push(text.slice(last, m.index));
    const t = m[0];
    if (m[1]) out.push(el("code", {}, t.slice(1, -1)));
    else if (m[2]) out.push(el("strong", {}, ...inlineNodes(t.slice(2, -2))));
    else if (m[3]) out.push(el("em", {}, ...inlineNodes(t.slice(1, -1))));
    else if (m[5]) {
      let url = t;
      let trail = "";
      const punct = /[.,;:!?]+$/.exec(url);
      if (punct) { url = url.slice(0, -punct[0].length); trail = punct[0]; }
      out.push(el("a", { href: url, target: "_blank", rel: "noopener noreferrer" }, url));
      if (trail) out.push(trail);
    } else {
      const [, label, url] = /^\[([^\]]+)\]\(([^)]+)\)$/.exec(t);
      if (/^https?:\/\//i.test(url)) {
        out.push(el("a", { href: url, target: "_blank", rel: "noopener noreferrer" }, label));
      } else if (/^file:\/\//i.test(url)) {
        const cleanPath = url.replace(/^file:\/\//i, "").split(/[?#]/)[0];
        const base = cleanPath.split("/").pop();
        const a = el("a", { href: "#", class: "file-link", title: url }, label);
        a.addEventListener("click", (evt) => {
          evt.preventDefault();
          const cards = document.querySelectorAll(".share-card");
          for (const c of cards) {
            const nameEl = c.querySelector(".share-name");
            if (nameEl && (nameEl.textContent === base || c.dataset.filename === base)) {
              c.open = true;
              c.scrollIntoView({ behavior: "smooth", block: "nearest" });
              return;
            }
          }
        });
        out.push(a);
      } else {
        out.push(el("code", {}, label.replace(/^`|`$/g, "")));
      }
    }
    last = m.index + t.length;
  }
  if (last < text.length) out.push(text.slice(last));
  return out;
}

const tableCells = (row) => row.trim().replace(/^\|/, "").replace(/\|$/, "").split("|").map((c) => c.trim());

function tableBlock(rows) {
  const head = el("tr", {}, ...tableCells(rows[0]).map((c) => el("th", {}, ...inlineNodes(c))));
  const body = rows.slice(1).map((r) => el("tr", {}, ...tableCells(r).map((c) => el("td", {}, ...inlineNodes(c)))));
  return el("div", { class: "tablewrap" }, el("table", {}, el("thead", {}, head), el("tbody", {}, ...body)));
}

function copyText(text, btn) {
  const done = () => { const old = btn.textContent; btn.textContent = "Copied"; setTimeout(() => { btn.textContent = old; }, 1300); };
  if (navigator.clipboard && window.isSecureContext) { navigator.clipboard.writeText(text).then(done, () => {}); return; }
  const ta = el("textarea", { style: "position:fixed;opacity:0" }, text); // plain http: the older way
  document.body.append(ta); ta.select();
  try { document.execCommand("copy"); done(); } catch (_) { /* not possible here */ }
  ta.remove();
}

function codeBlock(code) {
  const btn = el("button", { type: "button", class: "tiny copy" }, "Copy");
  btn.addEventListener("click", () => copyText(code, btn));
  return el("pre", { class: "code" }, btn, el("code", {}, code));
}

function renderMarkdown(text) {
  const root = document.createDocumentFragment();
  const lines = text.split("\n");
  let para = [];
  let list = null;
  const flush = () => {
    if (para.length) root.append(el("p", {}, ...inlineNodes(para.join("\n"))));
    para = [];
  };
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i];
    if (/^\s*```/.test(line)) {
      flush(); list = null;
      const code = [];
      for (i++; i < lines.length && !/^\s*```/.test(lines[i]); i++) code.push(lines[i]);
      root.append(codeBlock(code.join("\n")));
      continue;
    }
    // a table: a header row, a row of dashes, then the body rows
    if (/^\s*\|.*\|\s*$/.test(line) && i + 1 < lines.length && /^\s*\|?\s*:?-{3,}:?\s*(\|\s*:?-{3,}:?\s*)*\|?\s*$/.test(lines[i + 1])) {
      flush(); list = null;
      const rows = [line];
      for (i += 2; i < lines.length && /^\s*\|.*\|\s*$/.test(lines[i]); i++) rows.push(lines[i]);
      i--; // the line after the table is read again by the loop
      root.append(tableBlock(rows));
      continue;
    }
    const item = /^(\s*)([*-]|\d+\.)\s+(.*)$/.exec(line);
    if (item) {
      flush();
      const ordered = /\d/.test(item[2]);
      if (!list || list.ordered !== ordered) {
        list = { ordered, node: el(ordered ? "ol" : "ul", {}) };
        root.append(list.node);
      }
      list.node.append(el("li", { style: "margin-left:" + Math.floor(item[1].length / 2) * 16 + "px" }, ...inlineNodes(item[3])));
      continue;
    }
    list = null;
    if (/^>\s?/.test(line)) {
      flush();
      const quoteLines = [];
      for (; i < lines.length && /^>\s?/.test(lines[i]); i++) quoteLines.push(lines[i].replace(/^>\s?/, ""));
      i--;
      root.append(el("blockquote", {}, renderMarkdown(quoteLines.join("\n"))));
      continue;
    }
    const heading = /^(#{1,4})\s+(.*)$/.exec(line);
    if (heading) {
      flush();
      const tag = heading[1].length === 1 ? "h2" : heading[1].length === 2 ? "h3" : "h4";
      root.append(el(tag, {}, ...inlineNodes(heading[2])));
      continue;
    }
    if (/^-{3,}\s*$/.test(line)) { flush(); root.append(el("hr", {})); continue; }
    if (!line.trim()) { flush(); continue; }
    para.push(line);
  }
  flush();
  return root;
}

// ---- one log line (progress, blocked connections) ----
// A blocked connection gets an Allow button that adds the address to the
// owner's allowed list for future sessions.
function logLine(e) {
  if (e.kind === "net") return el("div", { class: "l-log" }, "· connected to " + e.text);
  if (e.kind === "blocked") {
    const m = /^blocked (\S+) \(/.exec(e.text);
    const line = el("div", { class: "l-blocked" }, "⛔ " + e.text + " ");
    // Loopback and metadata addresses cannot be allowed (the server refuses): a server the
    // agent runs in its own sandbox is reached directly, not through the proxy.
    const raw = m ? m[1] : "";
    const addr = raw.startsWith("[") ? raw.replace(/^\[|\](:\d+)?$/g, "") // [::1]:80
      : (raw.match(/:/g) || []).length === 1 ? raw.replace(/:\d+$/, "") : raw; // 127.0.0.1:80, or a bare IPv6
    const never = /^(localhost|127\.|0\.0\.0\.0|::1|169\.254\.)/.test(addr) || addr.endsWith(".localhost");
    if (m && never) {
      line.append(el("span", { class: "muted" }, "(a sandbox's own address: it cannot be allowed, and a tool should reach its own localhost directly)"));
    } else if (m) {
      const btn = el("button", { type: "button", class: "small" }, "Allow " + m[1]);
      btn.addEventListener("click", () => guarded(btn, async () => {
        await api("POST", "/api/network/allow", { address: m[1] });
        btn.textContent = "Allowed for future sessions";
        btn.disabled = true;
      }));
      line.append(btn);
    }
    return line;
  }
  const text = formatLocalResets(e.text, e.ts);
  return el("div", { class: "l-" + e.kind }, e.kind === "log" ? "· " + text : text);
}

// ---- the conversation ----

// ---- the agent asks you something ----
// A question is an "ask" event ("<id>\n<question>"); the answer comes back as
// an "answer" event with the same id. The card shows an answer box until then.
function splitEvent(text) {
  const i = text.indexOf("\n");
  return i < 0 ? [text, ""] : [text.slice(0, i), text.slice(i + 1)];
}

function askCard(t, e) {
  const [id, question] = splitEvent(e.text);
  if (t.asks[id]) return;
  const box = el("textarea", { rows: "2", maxlength: "10000", "aria-label": "Your answer", placeholder: "Your answer" });
  const send = el("button", { type: "submit", class: "primary" }, "Send");
  const form = el("form", { class: "ask-form", autocomplete: "off" }, box,
    el("div", { class: "between" },
      el("span", { class: "muted" }, "The agent will see your answer. Do not paste passwords or tokens."), send));
  form.addEventListener("submit", (ev) => {
    ev.preventDefault();
    const text = box.value.trim();
    if (!text) return;
    box.disabled = true;
    guarded(send, async () => {
      try {
        await api("POST", "/api/sessions/" + encodeURIComponent(t.s.id) + "/answer", { id, text });
        answerCard(t, { text: id + "\n" + text });
      } catch (err) {
        box.disabled = false;
        throw err;
      }
    });
  });
  box.addEventListener("keydown", (ev) => {
    if (ev.key === "Enter" && !ev.shiftKey && !ev.isComposing) { ev.preventDefault(); form.requestSubmit(); }
  });
  const card = el("div", { class: "bubble agent ask" },
    el("div", { class: "who muted" }, agentLabel(t.s.agent) + " asks"),
    el("div", { class: "said" }, question), form);
  t.asks[id] = { card, form };
  t.askBox.append(card);
}

function answerCard(t, e) {
  const [id, text] = splitEvent(e.text);
  const a = t.asks[id];
  if (!a || !a.form) return;
  a.form.replaceWith(el("div", { class: "muted said" }, "You answered: " + text));
  a.form = null;
}

// A question still open when the turn ends will never be answered.
function closeOpenAsks(t) {
  for (const a of Object.values(t.asks)) {
    if (a.form) { a.form.replaceWith(el("div", { class: "muted" }, "No answer was given.")); a.form = null; }
  }
}

// ---- what you said to the agent while it worked ----
// A "steer" event is "<id>\n<next|now>\n<text>": shown as your message in the
// conversation. A "steerstate" event ("<id>\n<state>") says what became of it.
const STEER_STATES = {
  queued: "waiting for the agent",
  delivered: "the agent has it",
  failed: "not delivered",
  cancelled: "the agent dropped it",
  promoting: "stopping the agent to take it",
};

function steerCard(t, e) {
  const [id, rest] = splitEvent(e.text);
  const [mode, text] = splitEvent(rest);
  if (t.steers[id]) return;
  const status = el("span", { class: "steer-state" }, STEER_STATES.queued);
  const note = mode === "now" ? "sent now: it stopped the agent" : "sent";
  // A message that is still waiting can be made urgent: the agent is stopped and
  // gets it, with anything else that waits, at once.
  const entry = { mode, text, id, status };
  const now = el("button", { type: "button", class: "tiny steer-now-btn", title: "Stop what the agent is doing and give it this now" }, "Send now");
  now.disabled = id.startsWith("pending-");
  now.addEventListener("click", () => guarded(now, async () => {
    await api("POST", "/api/sessions/" + encodeURIComponent(t.s.id) + "/steer/" + encodeURIComponent(entry.id) + "/now");
    now.hidden = true;
  }));
  const thumbs = el("div", { class: "attach-thumbs" }, ...attachThumbs(e.images || t.attached[id] || []));
  entry.thumbs = thumbs;
  const card = el("div", { class: "steer" },
    el("div", { class: "bubble user" }, el("div", { class: "said" }, text), thumbs),
    el("div", { class: "time" }, note + " · ", status, " ", now));
  now.hidden = mode === "now";
  entry.card = card;
  entry.now = now;
  t.steers[id] = entry;
  splitTurn(t, card); // in the timeline where you sent it, not in a pile after the activity
}

function steerState(t, e) {
  const [id, state] = splitEvent(e.text);
  const s = t.steers[id];
  if (!s) return;
  s.status.textContent = STEER_STATES[state] || state;
  s.status.className = "steer-state " + state;
  s.now.hidden = state !== "queued" || s.mode === "now"; // only a message that is still waiting (and was not sent now) can be sent now
}

// Files sent with a message: an "attach" event, "<message>\n<file> <name>\n…".
// <message> is empty for the turn's prompt, or the id of a message sent while the
// agent worked (its "steer" event follows). The files are served by the server.
function attachedCard(t, e) {
  const [target, rest] = splitEvent(e.text);
  const list = rest.split("\n").filter(Boolean).map((line) => {
    const [file, name] = splitEvent(line.replace(" ", "\n"));
    const src = "/api/sessions/" + encodeURIComponent(t.s.id) + "/attachments/" + encodeURIComponent(file);
    return { name: name || file, src, href: src, image: isImageName(file) };
  });
  if (!target) { t.userThumbs.replaceChildren(...attachThumbs(list)); return; }
  t.attached[target] = list;
  const s = t.steers[target];
  if (s) s.thumbs.replaceChildren(...attachThumbs(list));
}

let thread = [];      // one entry per turn: { s, node pieces, text, after }
let agentChoices = [];

const agentLabel = (id) => (agentChoices.find((a) => a.id === id) || { label: id }).label;
const initialOf = (id) => (agentLabel(id) || "?").trim().charAt(0).toUpperCase();

// A turn is a timeline. The agent works (its activity, then maybe some text), you say
// something while it works, and what it does after that comes below your message, not
// above it. Each stretch between your messages is a "segment": its activity, its
// questions, its text and the files it shared. t.* always points at the newest one.
function newSegment(running) {
  const spin = el("span", { class: "spin" });
  const stepText = el("span", { class: "step-text" });
  const dots = el("span", { class: "working-dots" });
  const summary = el("summary", {}, spin, stepText, dots);
  const steps = el("div", { class: "steps" });
  // Open while the agent works, so what it is doing is in view; folded away when it is done.
  const activity = el("details", { class: "activity" }, summary, steps);
  activity.open = running;
  // Reasoning stays in its own box. It starts hidden and opens once some arrives.
  const thinkBody = el("div", { class: "think-body md" });
  const thinking = el("details", { class: "thinking" }, el("summary", {}, "Thinking"), thinkBody);
  const askBox = el("div", { class: "asks" });
  const shareBox = el("div", { class: "shares" });
  const answer = el("div", { class: "agent-text" });
  const segRoot = el("div", { class: "seg" }, activity, thinking, askBox, answer, shareBox);
  return { segRoot, spin, stepText, dots, summary, steps, activity, thinking, thinkBody, think: "", askBox, shareBox, answer, count: 0, text: "", lastStep: "", shown: "" };
}

// A line of reasoning, written by the server as "thinking-block:" plus the
// text. Newlines are U+2028, and a trailing U+001F keeps a space the log
// would otherwise trim. The pieces join into the thinking box.
const THINK_PREFIX = "thinking-block:";

// A second agent the main agent started (a subagent) gets its own window, with
// what it was asked and what it is doing. The server writes "<prefix><id>\t<text>".
const SUB_START = "subagent-start:", SUB_LINE = "subagent-line:", SUB_DONE = "subagent-done:";

function subEvent(t, text) {
  for (const [prefix, kind] of [[SUB_START, "start"], [SUB_LINE, "line"], [SUB_DONE, "done"]]) {
    if (!text.startsWith(prefix)) continue;
    const rest = text.slice(prefix.length), i = rest.indexOf("\t");
    const id = i < 0 ? rest : rest.slice(0, i), body = i < 0 ? "" : rest.slice(i + 1);
    t.subs = t.subs || {};
    let w = t.subs[id];
    if (!w) {
      const spin = el("span", { class: "spin" });
      const title = el("span", { class: "sub-title" }, kind === "start" ? body : "Second agent");
      const state = el("span", { class: "sub-state muted" }, "working");
      const steps = el("div", { class: "sub-steps" });
      const root = el("details", { class: "subagent running", open: "" }, el("summary", {}, spin, title, state), steps);
      w = t.subs[id] = { root, spin, title, state, steps, n: 0 };
      t.segRoot.insertBefore(root, t.askBox);
    }
    if (kind === "start" && body) w.title.textContent = body;
    if (kind === "line" && body) {
      w.steps.append(el("div", {}, body));
      w.n++;
      w.state.textContent = body;
      w.steps.scrollTop = w.steps.scrollHeight;
    }
    if (kind === "done") {
      w.root.classList.remove("running");
      w.spin.hidden = true;
      w.state.textContent = "done · " + w.n + " step" + (w.n === 1 ? "" : "s");
      w.root.open = false;
    }
    return true;
  }
  return false;
}

function appendThink(t, raw) {
  let piece = raw;
  if (piece.endsWith("\u001f")) piece = piece.slice(0, -1);
  piece = piece.split("\u2028").join("\n");
  t.think += piece;
  const first = !t.thinking.classList.contains("on");
  t.thinking.classList.add("on");
  if (first) t.thinking.open = !isFinished(t.s.status);
  t.thinkBody.replaceChildren(renderMarkdown(t.think));
  if (!isFinished(t.s.status)) t.thinkBody.scrollTop = t.thinkBody.scrollHeight;
}

// One turn: your message, then the agent's reply with what it is doing above it.
function makeTurn(s) {
  const seg = newSegment(!isFinished(s.status));
  const foot = el("div", { class: "turn-foot muted" });
  const avatar = el("div", { class: "avatar", "aria-hidden": "true" }, initialOf(s.agent));
  const head = el("div", { class: "msg-head" }, el("span", { class: "name" }, agentLabel(s.agent)),
    ...(s.model ? [el("span", { class: "model", title: "Model chosen for this turn" }, s.model)] : []),
    el("span", { class: "time" }, ago(s.startedAt || s.createdAt)));
  const userThumbs = el("div", { class: "attach-thumbs" });
  const user = el("div", { class: "msg user" }, el("div", { class: "bubble user" }, el("div", { class: "said" }, s.prompt), userThumbs), el("div", { class: "time" }, ago(s.createdAt)));
  const body = el("div", { class: "msg-body" }, head, seg.segRoot, foot);
  const root = el("div", { class: "turn" }, user, el("div", { class: "msg agent" }, avatar, body));
  const t = { s, root, body, foot, avatar, userThumbs, ...seg, replies: [], asks: {}, steers: {}, attached: {}, after: 0, shownDone: false };
  renderSummary(t);
  renderAnswer(t);
  return t;
}

// Your message goes in the timeline at the point where you sent it: what the agent did
// so far is closed off above it, and what it does next starts a new block below.
function splitTurn(t, card) {
  // Close the stretch before your message: it shows what it did, not that it is working.
  t.activity.classList.remove("running");
  t.spin.hidden = t.dots.hidden = true;
  t.stepText.textContent = "Activity · " + t.count + " step" + (t.count === 1 ? "" : "s");
  if (!t.needsLook) t.activity.open = false;
  if (t.thinking) t.thinking.open = false;
  if (t.text) {
    t.answer.replaceChildren(el("div", { class: "md" }, renderMarkdown(t.text)));
    t.replies.push(t.text);
  } else {
    t.answer.remove(); // nothing was said in this stretch: no skeleton, no "printed no reply"
  }
  if (!t.count && !t.text && !t.think && !t.askBox.children.length && !t.shareBox.children.length) t.segRoot.remove();
  const seg = newSegment(!isFinished(t.s.status));
  t.body.insertBefore(card, t.foot);
  t.body.insertBefore(seg.segRoot, t.foot);
  Object.assign(t, seg);
  t.needsLook = false;
  renderSummary(t);
  renderAnswer(t);
}

// The one line that says what the agent is doing now, or how much it did.
function renderSummary(t) {
  const running = !isFinished(t.s.status);
  t.activity.classList.toggle("running", running);
  if (t.thinking) t.thinking.classList.toggle("running", running);
  t.avatar.classList.toggle("live", running);
  t.spin.hidden = t.dots.hidden = !running;
  t.stepText.textContent = running ? (t.lastStep || "Working") : "Activity · " + t.count + " step" + (t.count === 1 ? "" : "s");
}

function renderAnswer(t) {
  const running = !isFinished(t.s.status);
  if (!t.text) {
    // After your message the agent may have said nothing more: say so only when the
    // whole turn said nothing.
    const state = running ? "skeleton" : t.replies.length ? "quiet" : "none";
    if (t.shown === state) return; // keep the animation running instead of restarting it
    t.shown = state;
    t.answer.replaceChildren(...(running ? [el("div", { class: "skeleton" }, el("i"), el("i"), el("i"))]
      : t.replies.length ? [] : [el("div", { class: "muted" }, "The agent printed no reply.")]));
    return;
  }
  t.shown = "text";
  t.answer.replaceChildren(el("div", { class: "md" }, renderMarkdown(t.text)));
}

// The body of a "says:" activity line, or null when the line is something else.
function saysBody(text) {
  return typeof text === "string" && text.startsWith("says: ") ? text.slice(6) : null;
}

// Grok used to log one "says:" line per token, each a little longer than the
// last. Those are one sentence. "I" is not swallowed by a later "It failed".
function sameSays(a, b) {
  if (a.endsWith("…")) a = a.slice(0, -1);
  if (b.endsWith("…")) b = b.slice(0, -1);
  if (!a || !b) return false;
  const longer = a.length >= b.length ? a : b;
  const shorter = a.length >= b.length ? b : a;
  if (!longer.startsWith(shorter)) return false;
  if (shorter.length >= 8) return true;
  const extra = longer.slice(shorter.length);
  if (extra.length > 16) return false;
  // The rest of the current word, or exactly one more word.
  if (extra[0] === " " || extra[0] === "\n") return !/[\s]/.test(extra.slice(1));
  return !/[\s]/.test(extra);
}

// If this event is the same sentence growing, update the line already on
// screen and report the text to show. Otherwise return "".
function absorbSays(t, frag, e) {
  const next = saysBody(e.text);
  if (e.kind !== "log" || next == null) return "";
  const last = (frag && frag.lastChild) || t.steps.lastElementChild;
  if (!last || last.dataset.says !== "1") return "";
  const prev = saysBody(last.dataset.raw || "");
  if (!prev || !sameSays(prev, next)) return "";
  const raw = next.length >= prev.length ? e.text : last.dataset.raw;
  last.dataset.raw = raw;
  const text = formatLocalResets(raw, e.ts);
  last.textContent = "· " + text;
  return text;
}

function addEvents(t, events, skipRender) {
  let textChanged = false;
  let stepsFrag = null;
  const flushSteps = () => {
    if (stepsFrag) {
      t.steps.append(stepsFrag);
      stepsFrag = null;
    }
  };
  for (const e of events) {
    if (e.kind === "out") { t.text += (t.text ? "\n" : "") + formatLocalResets(e.text, e.ts); textChanged = true; continue; }
    if (e.kind === "log" && typeof e.text === "string" && e.text.startsWith(THINK_PREFIX)) {
      appendThink(t, e.text.slice(THINK_PREFIX.length));
      continue;
    }
    if (e.kind === "log" && typeof e.text === "string" && subEvent(t, e.text)) continue;
    if (e.kind === "ask") { askCard(t, e); continue; }
    if (e.kind === "answer") { answerCard(t, e); continue; }
    if (e.kind === "share") { shareCard(t, e); continue; }
    if (e.kind === "livefile") { if (typeof liveFileEvent === "function") liveFileEvent(t, e); continue; }
    if (e.kind === "automation") { automationProposalCard(t, e); continue; }
    if (e.kind === "attach") { attachedCard(t, e); continue; }
    if (e.kind === "steer") {
      flushSteps();
      if (textChanged) { renderAnswer(t); textChanged = false; }
      steerCard(t, e);
      continue;
    }
    if (e.kind === "steerstate") { steerState(t, e); continue; }
    if (e.kind === "prtitle" || e.kind === "prbody") continue; // what the agent suggests for a pull request, used when you are asked
    const grown = absorbSays(t, stepsFrag, e);
    if (grown) {
      t.lastStep = grown;
      continue;
    }
    if (!stepsFrag) stepsFrag = document.createDocumentFragment();
    const line = logLine(e);
    if (e.kind === "log" && saysBody(e.text) != null) {
      line.dataset.says = "1";
      line.dataset.raw = e.text;
    }
    stepsFrag.append(line);
    t.count++;
    if (e.kind === "log") t.lastStep = formatLocalResets(e.text, e.ts);
    if (e.kind === "blocked") { t.activity.open = true; t.needsLook = true; } // something needs the owner's attention
  }
  flushSteps();
  if (events.length) t.steps.scrollTop = t.steps.scrollHeight;
  renderSummary(t);
  if (textChanged && !skipRender) renderAnswer(t);
}

// After a turn ends: what it pushed, why it failed, and what it saved to memory.
async function finishTurn(t, fromInitial) {
  if (t.shownDone) return;
  t.shownDone = true;
  closeOpenAsks(t);
  for (const w of Object.values(t.subs || {})) {
    w.root.classList.remove("running");
    w.spin.hidden = true;
  }
  if (!t.needsLook) t.activity.open = false;
  if (t.thinking) t.thinking.classList.remove("running");
  if (t.thinking && !t.needsLook) t.thinking.open = false;
  if (!fromInitial) {
    try { t.s = await api("GET", "/api/sessions/" + encodeURIComponent(t.s.id)); } catch (_) { /* keep what we have */ }
  }
  renderSummary(t);
  renderAnswer(t);
  const bits = [];
  if (t.s.status === "failed" || t.s.status === "interrupted" || t.s.status === "stopped") {
    bits.push(el("span", { class: t.s.status === "failed" ? "err" : "" }, t.s.status + (t.s.error ? ": " + formatLocalResets(t.s.error, t.s.updatedAt || t.s.createdAt) : "")));
  }
  if (t.s.pushed && t.s.pushed.length) {
    bits.push(el("span", {}, "Pushed ", el("code", {}, t.s.branch), " to " + t.s.pushed.join(", ")));
  } else if (t.s.status === "done") {
    bits.push(el("span", {}, "No changes were pushed."));
  }
  const whole = [...t.replies, t.text].filter(Boolean).join("\n\n"); // every stretch of the reply
  if (whole) {
    const copy = el("button", { type: "button", class: "tiny" }, "Copy reply");
    copy.addEventListener("click", () => copyText(whole, copy));
    bits.push(el("span", { class: "actions" }, copy));
  }
  t.foot.replaceChildren(...bits);
  t.memoryNote = el("span", { class: "memory-note" });
  t.foot.append(t.memoryNote);
  if (!fromInitial) {
    refreshPulls(); // the turn may have pushed a branch: offer a pull request
    refreshLinks();
    if (typeof refreshPreviews === "function") refreshPreviews();
    if (t === thread[thread.length - 1]) usageChanged(); // the turn may have reported usage
  }
  if (typeof nearBottom === "function" && nearBottom()) scrollToBottom();
}

// Saving to memory goes on after the turn is done. Show that, then the summary.
async function showMemory(t, saving) {
  if (t.memoryShown) return;
  if (t.s.private) {
    t.memoryShown = true;
    t.memoryNote.textContent = "";
    return;
  }
  if (saving) { t.memoryNote.textContent = "Saving to memory…"; return; }
  t.memoryShown = true;
  t.memoryNote.textContent = "";
  if (!t.s.memory) return;
  const stick = typeof nearBottom === "function" && nearBottom();
  try {
    const m = await api("GET", "/api/memory/summaries/" + encodeURIComponent(t.s.id));
    t.memoryNote.append(el("details", {}, el("summary", {}, "Saved to memory"), el("pre", { class: "log" }, m.summary)));
    if (stick && typeof scrollToBottom === "function") scrollToBottom();
  } catch (_) { /* memory was off for this turn, or nothing was saved */ }
}

const pill = (text, title) => el("span", { class: "pill", title: title || "" }, text);

function setComposer() {
  const tail = thread[thread.length - 1];
  const running = !isFinished(tail.s.status);
  const steerable = running && tail.s.canSteer; // it takes messages while it works
  $("reply-text").disabled = running && !steerable;
  $("reply-attach").disabled = running && !steerable;
  $("reply-text").placeholder = steerable ? "Tell the agent something while it works…"
    : running ? "The agent is working…" : "Reply to the agent";
  $("reply-send").hidden = running && !steerable;
  $("reply-send").title = steerable ? "Send: the agent reads it at its next step" : "Send";
  $("steer-now").hidden = !steerable;
  const histHint = replyHistory.length ? " · ↑ last message" : "";
  $("composer-hint").textContent = (steerable
    ? "Enter: for its next step · Ctrl+Enter: send now"
    : "Enter to send · Shift+Enter for a new line") + histHint;
  $("s-stop").hidden = !running;
  $("s-stop").disabled = !tail.s.id || tail.s.id.startsWith("pending-");
  const priv = thread[0] && thread[0].s.private;
  $("s-private").hidden = !priv;
  $("s-delete").hidden = priv ? false : running;
  $("s-delete").textContent = priv ? "Discard" : "Delete";
  $("s-delete").title = priv ? "Discard this private chat" : "Delete this conversation";
  $("s-fork").hidden = !!priv;
  $("reply-agent").disabled = running;
  replyModel.disabled = running;
  $("s-title").textContent = thread[0].s.task;
  const badge = $("s-status");
  badge.className = "badge st-" + tail.s.status;
  badge.textContent = tail.s.status;
  const repos = thread[0].s.repos.map((r) => r.fullName.split("/").pop());
  $("s-meta").replaceChildren(
    pill(agentLabel(tail.s.agent) + (tail.s.model ? " · " + tail.s.model : "")),
    pill("network: " + tail.s.network),
    ...repos.slice(0, 4).map((r) => pill(r)),
    ...(repos.length > 4 ? [pill("+" + (repos.length - 4) + " more", repos.slice(4).join(", "))] : []),
    ...(thread[0].s.private ? [pill("private")] : []),
    pill("started " + ago(thread[0].s.startedAt || thread[0].s.createdAt)));
  $("s-error").hidden = true;
  if (typeof updateChatTask === "function") updateChatTask();
}

// The message box grows with what you type, up to a limit.
const REPLY_MAX = 20000;
function updateReplyCount() {
  const c = $("reply-count");
  if (!c) return;
  const len = $("reply-text").value.length;
  c.hidden = len < 15000;
  if (!c.hidden) {
    c.textContent = len.toLocaleString() + " / " + REPLY_MAX.toLocaleString() + " characters";
    c.className = "char-count small " + (len >= REPLY_MAX ? "limit" : "warn");
  }
}
function saveReplyDraft() {
  if (!selectedRoot) return;
  try {
    const v = $("reply-text").value;
    if (v) localStorage.setItem("unire_draft_reply_" + selectedRoot, v);
    else localStorage.removeItem("unire_draft_reply_" + selectedRoot);
  } catch (_) {}
}
function clearReplyDraft() {
  if (!selectedRoot) return;
  try { localStorage.removeItem("unire_draft_reply_" + selectedRoot); } catch (_) {}
}
function autoGrow() {
  const box = $("reply-text");
  box.style.height = "auto";
  box.style.height = Math.min(Math.max(box.scrollHeight, 44), 320) + "px";
  updateReplyCount();
  if (typeof nearBottom === "function" && nearBottom()) scrollToBottom();
}
$("reply-text").addEventListener("input", () => { historyPos = -1; historyDraft = ""; autoGrow(); saveReplyDraft(); });

if ("scrollRestoration" in history) {
  try { history.scrollRestoration = "manual"; } catch (_) { /* not supported */ }
}

const getScrollHeight = () => Math.max(
  document.body ? document.body.scrollHeight : 0,
  document.documentElement ? document.documentElement.scrollHeight : 0
);
const nearBottom = () => window.innerHeight + window.scrollY >= getScrollHeight() - 150;
function updateJumpBottom() {
  const btn = $("jump-bottom");
  if (!btn) return;
  btn.hidden = currentView !== "session" || nearBottom() || getScrollHeight() <= window.innerHeight + 200;
}
function scrollToBottom() {
  window.scrollTo(0, getScrollHeight());
  updateJumpBottom();
}
window.addEventListener("scroll", updateJumpBottom, { passive: true });
window.addEventListener("resize", updateJumpBottom, { passive: true });
if ($("jump-bottom")) {
  $("jump-bottom").addEventListener("click", () => {
    window.scrollTo({ top: getScrollHeight(), behavior: "smooth" });
  });
}

function fillAgentDropdown(agents, selectedId) {
  $("reply-agent").replaceChildren(...agents.map((a) => el("option", { value: a.id }, agentOptionLabel(a))));
  if (selectedId) $("reply-agent").value = selectedId;
}

async function openSession(id) {
  if (privateRoot && privateRoot !== id) {
    const old = privateRoot;
    privateRoot = "";
    await discardPrivateChat(old);
  }
  stopPolling();
  const token = (pollToken = {});
  selectedRoot = id;
  thread = [];
  if (typeof renderSidebar === "function" && sideList.length) renderSidebar(sideList);
  show("session");
  const known = typeof sideList !== "undefined" ? sideList.find((s) => s.id === id) : null;
  const knownStatus = known ? (known.latestStatus || known.status) : "";
  $("s-title").textContent = known ? known.task : "";
  $("s-status").className = "badge" + (knownStatus ? " st-" + knownStatus : "");
  $("s-status").textContent = knownStatus;
  $("s-meta").replaceChildren();
  $("s-error").hidden = true;
  $("chat").replaceChildren(el("p", { class: "muted" }, "Loading chat…"));
  resetPulls();
  if (typeof resetChatTask === "function") resetChatTask();
  linksData = null;
  $("s-links").replaceChildren();
  resetSidePanel();
  $("reply-text").value = "";
  $("reply-text").disabled = true;
  $("reply-attach").disabled = true;
  $("reply-send").hidden = true;
  $("steer-now").hidden = true;
  $("s-stop").hidden = true;
  $("s-delete").hidden = true;
  $("s-fork").disabled = true;
  replyAttach.discard();
  autoGrow();

  const agentsPromise = api("GET", "/api/agents").then((agents) => {
    if (pollToken !== token || currentView !== "session") return;
    agentChoices = agents;
    const tail = thread[thread.length - 1];
    if (!tail) return;
    const prevAgent = $("reply-agent").value;
    const prevModel = replyModel.value();
    const chosen = (prevAgent && agents.some((a) => a.id === prevAgent)) ? prevAgent : tail.s.agent;
    fillAgentDropdown(agents, chosen);
    replyModel.fill(agents.find((a) => a.id === chosen), prevModel || (tail.s.agent === chosen ? tail.s.model : ""));
    for (const t of thread) {
      t.avatar.textContent = initialOf(t.s.agent);
      const nameEl = t.root.querySelector(".msg.agent .msg-head .name");
      if (nameEl) nameEl.textContent = agentLabel(t.s.agent);
    }
    setComposer();
  }).catch(() => { /* cached or fallback labels remain usable */ });

  let turns;
  try {
    turns = await api("GET", "/api/sessions/" + encodeURIComponent(id) + "/thread");
  } catch (err) {
    if (pollToken === token && currentView === "session") $("chat").replaceChildren();
    throw err;
  }
  if (pollToken !== token) return;
  if (!turns || !turns.length) {
    $("chat").replaceChildren();
    throw new Error("Chat not found.");
  }
  thread = turns.map(makeTurn);
  const rootId = thread[0].s.id;
  if (selectedRoot !== rootId) {
    selectedRoot = rootId;
    if (typeof renderSidebar === "function" && sideList.length) renderSidebar(sideList);
  }
  setHash(selectedRoot);
  privateRoot = thread[0].s.private ? rootId : "";
  if (typeof markChatViewed === "function") markChatViewed(rootId);
  loadReplyHistory();
  try {
    const draft = localStorage.getItem("unire_draft_reply_" + selectedRoot);
    if (draft) { $("reply-text").value = draft; autoGrow(); }
  } catch (_) {}
  refreshSidebar();
  $("chat").replaceChildren(...thread.map((t) => t.root));
  const tail = thread[thread.length - 1];
  $("s-fork").disabled = false;
  if (agentChoices.length) {
    fillAgentDropdown(agentChoices, tail.s.agent);
  } else {
    $("reply-agent").replaceChildren(el("option", { value: tail.s.agent }, agentLabel(tail.s.agent)));
    $("reply-agent").value = tail.s.agent;
  }
  fillReplyModel();
  setComposer();
  scrollToBottom();
  requestAnimationFrame(scrollToBottom);
  // Keep reading the log in the background. Waiting for it here would leave the
  // button that opened this chat disabled until the agent has finished.
  (async () => {
    for (const t of thread) await watch(t, token, isFinished(t.s.status));
    if (nearBottom()) scrollToBottom();
  })().catch((e) => banner(e.message, true));
  watchPulls(token);
  if (typeof watchPreviews === "function") watchPreviews(token);
  syncThread(token);
  void agentsPromise;
}

// A turn can be added to the chat you have open from somewhere else: a reply sent from
// your phone, an automatic fix. Look every few seconds and show new turns as they
// appear, so there is no need to reload the page. (The chat list does the same from
// attention.js.) While a message of yours is on its way, wait: it would show twice.
async function syncThread(token) {
  const waiting = () => thread.some((t) => t.s.id.startsWith("pending-"));
  while (pollToken === token && currentView === "session") {
    await new Promise((res) => setTimeout(res, 4000));
    // A private chat is removed a couple of minutes after the page stops asking
    // for it. Keep asking while its tab is in the background; a closed tab cannot.
    const skipHidden = document.hidden && !privateRoot;
    if (pollToken !== token || currentView !== "session" || skipHidden || waiting()) continue;
    try {
      const turns = await api("GET", "/api/sessions/" + encodeURIComponent(selectedRoot) + "/thread");
      if (pollToken !== token || currentView !== "session" || waiting() || !turns.length) continue;
      const known = new Set(thread.map((t) => t.s.id));
      const stick = nearBottom();
      let changed = false;
      for (const s of turns) {
        if (known.has(s.id)) continue;
        const t = makeTurn(s);
        thread.push(t);
        $("chat").append(t.root);
        watch(t, token);
        changed = true;
      }
      if (turns[0].task !== thread[0].s.task) {
        thread[0].s.task = turns[0].task;
        $("s-title").textContent = turns[0].task;
        changed = true;
      } // the agent named the chat
      if (changed) {
        setComposer();
        renderPulls();
        if (stick) scrollToBottom();
      }
    } catch (_) { /* the next look will do */ }
  }
}

// Reads a turn's log until it ends. Finished turns are read once; the running
// one is polled.
async function watch(t, token, initialFinished) {
  for (;;) {
    if (pollToken !== token || currentView !== "session") return;
    let more = false;
    try {
      const r = await api("GET", "/api/sessions/" + encodeURIComponent(t.s.id) + "/logs?after=" + t.after);
      if (pollToken !== token) return;
      const stick = nearBottom();
      more = r.events.length === 500;
      addEvents(t, r.events, more);
      if (!t.seen) { // the first look at a turn: open a chat at its newest message
        t.seen = true;
        if (stick || t === thread[thread.length - 1]) scrollToBottom();
      } else if (stick && r.events.length) {
        scrollToBottom();
      }
      if (r.events.length) t.after = r.events[r.events.length - 1].id;
      const statusChanged = r.status !== t.s.status;
      t.s.status = r.status; t.s.error = r.error;
      if (t === thread[thread.length - 1]) setComposer();
      if (r.finished && !more) {
        await finishTurn(t, Boolean(initialFinished && !statusChanged));
        if (t === thread[thread.length - 1]) setComposer(); // the owner can reply now
        await showMemory(t, r.saving);
        if (stick) scrollToBottom();
        if (!r.saving) return;
        // else keep reading: the memory step is still writing to the log
      }
    } catch (e) { banner(e.message, true); }
    // Each loop waits on its own timer: a shared one let a second loop (a reply
    // sent while the last turn was still saving its memory) cancel this one's wait,
    // so the page stopped updating until it was reopened.
    await new Promise((res) => setTimeout(res, more ? 0 : 1000));
  }
}

// Files attached to the next reply or message.
const replyAttach = attachPicker($("reply-files"), $("reply-attach"), $("reply-text"), $("reply-previews"));

$("reply-form").addEventListener("submit", (e) => {
  e.preventDefault();
  const text = $("reply-text").value.trim();
  const tail = thread[thread.length - 1];
  if (!text || !tail) return;
  if (replyAttach.busy()) { banner("Wait for the files to finish uploading.", true); return; }
  if (!isFinished(tail.s.status)) { if (tail.s.canSteer) steer(text, false); return; }
  sendReply(text);
});

// The model for the next message: the last turn's while the agent stays the same,
// the agent's default when another agent is picked.
const replyModel = modelPicker($("reply-model"), $("reply-model-name"));
function fillReplyModel() {
  const tail = thread[thread.length - 1];
  const agent = $("reply-agent").value;
  replyModel.fill(agentChoices.find((a) => a.id === agent), tail && tail.s.agent === agent ? tail.s.model : "");
}
$("reply-agent").addEventListener("change", fillReplyModel);

// Sends a message as the next turn of the conversation and starts following it.
async function sendReply(text) {
  const tail = thread[thread.length - 1];
  const agent = $("reply-agent").value;
  const model = replyModel.value();
  const nowUnix = Math.floor(Date.now() / 1000);
  const optSession = {
    id: "pending-" + Date.now(),
    task: tail.s.task,
    agent,
    model,
    prompt: text,
    status: "queued",
    createdAt: nowUnix,
    startedAt: nowUnix,
    network: tail.s.network,
    repos: tail.s.repos || [],
    branch: tail.s.branch,
  };
  const images = replyAttach.list();
  const t = makeTurn(optSession);
  t.userThumbs.replaceChildren(...attachThumbs(images.map((a) => ({ name: a.name, src: a.data, image: a.image }))));
  thread.push(t);
  $("chat").append(t.root);
  $("reply-text").value = "";
  clearReplyDraft();
  rememberReply(text);
  replyAttach.clear();
  autoGrow();
  setComposer();
  scrollToBottom();

  const token = pollToken;
  guarded($("reply-send"), async () => {
    try {
      const taskId = typeof takeChatTaskForReply === "function" ? takeChatTaskForReply() : "";
      let s;
      try {
        s = await api("POST", "/api/sessions/" + encodeURIComponent(tail.s.id) + "/reply", { prompt: text, agent, model, images, taskId });
      } catch (err) {
        if (taskId) chatTaskNext = taskId; // still the next message's task
        throw err;
      }
      t.s = s;
      if (pollToken !== token || currentView !== "session") return;
      setComposer();
      renderPulls();
      watch(t, token);
    } catch (err) {
      if (pollToken === token && currentView === "session") {
        t.root.remove();
        const idx = thread.indexOf(t);
        if (idx >= 0) thread.splice(idx, 1);
        $("reply-text").value = text;
        replyAttach.set(images);
        autoGrow();
        setComposer();
        $("reply-text").focus();
      }
      throw err;
    }
  });
}

// Say something to the agent while it works. now=true stops what it is doing and
// carries on from the message. The message appears in the conversation when the
// server logs it (see steerCard).
function steer(text, now) {
  if (replyAttach.busy()) { banner("Wait for the files to finish uploading.", true); return; }
  const tail = thread[thread.length - 1];
  const btn = now ? $("steer-now") : $("reply-send");
  const tempId = "pending-steer-" + Date.now();
  const images = replyAttach.list();
  steerCard(tail, { text: tempId + "\n" + (now ? "now" : "next") + "\n" + text, images: images.map((a) => ({ name: a.name, src: a.data, image: a.image })) });
  $("reply-text").value = "";
  clearReplyDraft();
  rememberReply(text);
  replyAttach.clear();
  autoGrow();
  scrollToBottom();

  const token = pollToken;
  guarded(btn, async () => {
    try {
      const res = await api("POST", "/api/sessions/" + encodeURIComponent(tail.s.id) + "/steer", { text, now, images });
      if (res && res.id) {
        const pending = tail.steers[tempId];
        if (pending) {
          delete tail.steers[tempId];
          pending.id = res.id;
          pending.now.disabled = false;
          tail.steers[res.id] = pending;
        }
      }
    } catch (err) {
      if (pollToken === token && currentView === "session") {
        const pending = tail.steers[tempId];
        if (pending) {
          pending.card.remove();
          delete tail.steers[tempId];
        }
        $("reply-text").value = text;
        replyAttach.set(images);
        autoGrow();
        $("reply-text").focus();
      }
      throw err;
    }
  });
}

// Enter sends; Shift+Enter makes a new line; Ctrl+Enter (or the Send now button)
// steers a working agent right away.
$("reply-text").addEventListener("keydown", (e) => {
  if (e.key !== "Enter" || e.shiftKey || e.isComposing) return;
  e.preventDefault();
  const tail = thread[thread.length - 1];
  const text = $("reply-text").value.trim();
  if ((e.ctrlKey || e.metaKey) && text && tail && !isFinished(tail.s.status) && tail.s.canSteer) steer(text, true);
  else $("reply-form").requestSubmit();
});
$("steer-now").addEventListener("click", () => {
  const text = $("reply-text").value.trim();
  if (text) steer(text, true);
});

// ---- the ↑ key brings back what you said before ----
// Like a shell: with the message box empty (or the caret at its very start), ↑
// fills it with your last message in this chat; ↑ again goes further back and ↓
// comes forward again, ending with what you had typed before browsing. Sent
// messages are kept per chat in localStorage, newest first. Typing your own text
// ends the browsing: ↑ then starts again from the newest.
const REPLY_HISTORY_MAX = 50;
let replyHistory = [];
let historyPos = -1; // -1: the box holds your own text, not a history entry
let historyDraft = ""; // what the box held when browsing began, for ↓ to bring back

function loadReplyHistory() {
  replyHistory = [];
  historyPos = -1;
  historyDraft = "";
  if (!selectedRoot) return;
  try {
    const v = JSON.parse(localStorage.getItem("unire_reply_history_" + selectedRoot) || "[]");
    if (Array.isArray(v)) replyHistory = v.filter((x) => typeof x === "string" && x).slice(0, REPLY_HISTORY_MAX);
  } catch (_) { /* not remembered */ }
}

function rememberReply(text) {
  historyPos = -1;
  historyDraft = "";
  if (!text) return;
  replyHistory.unshift(text);
  if (replyHistory.length > REPLY_HISTORY_MAX) replyHistory.length = REPLY_HISTORY_MAX;
  try {
    if (selectedRoot) localStorage.setItem("unire_reply_history_" + selectedRoot, JSON.stringify(replyHistory));
  } catch (_) { /* not remembered */ }
}

function fillReplyFromHistory() {
  const box = $("reply-text");
  box.value = replyHistory[historyPos];
  box.setSelectionRange(box.value.length, box.value.length);
  autoGrow();
}

function historyUp() {
  if (!replyHistory.length) return false;
  if (historyPos === -1) {
    historyDraft = $("reply-text").value;
    historyPos = 0;
  } else if (historyPos < replyHistory.length - 1) {
    historyPos++;
  }
  fillReplyFromHistory();
  return true;
}

function historyDown() {
  if (historyPos === -1) return false;
  historyPos--;
  if (historyPos === -1) {
    const box = $("reply-text");
    box.value = historyDraft;
    historyDraft = "";
    box.setSelectionRange(box.value.length, box.value.length);
    autoGrow();
  } else {
    fillReplyFromHistory();
  }
  return true;
}

// ↑ pulls history when the box is empty or the caret is at its very start, so it
// still moves the caret inside a message being written; while browsing history,
// both arrows step through it.
$("reply-text").addEventListener("keydown", (e) => {
  if (e.ctrlKey || e.metaKey || e.altKey || e.isComposing) return;
  const box = $("reply-text");
  if (e.key === "ArrowUp" && (historyPos >= 0 || box.selectionStart === 0)) {
    if (historyUp()) e.preventDefault();
  } else if (e.key === "ArrowDown" && historyPos >= 0) {
    if (historyDown()) e.preventDefault();
  }
});

$("s-stop").addEventListener("click", () => guarded($("s-stop"), async () => {
  const tail = thread[thread.length - 1];
  if (!tail || !tail.s.id || tail.s.id.startsWith("pending-")) return;
  await api("POST", "/api/sessions/" + encodeURIComponent(tail.s.id) + "/stop");
  banner("Stopping…");
}));

// The private chat open now, if any. Leaving the page removes it.
let privateRoot = "";

function leavePrivateChat() {
  if (!privateRoot) return;
  const id = privateRoot;
  privateRoot = "";
  void discardPrivateChat(id);
}

async function discardPrivateChat(id) {
  try { localStorage.removeItem("unire_draft_reply_" + id); } catch (_) {}
  await api("POST", "/api/sessions/" + encodeURIComponent(id) + "/discard");
}

$("s-delete").addEventListener("click", () => {
  const priv = thread[0] && thread[0].s.private;
  if (!confirm(priv ? "Discard this private chat? The transcript is removed. Commits already pushed stay in git." : "Delete this conversation and its logs?")) return;
  guarded($("s-delete"), async () => {
    if (priv) {
      const id = privateRoot || (thread[0] && thread[0].s.id);
      privateRoot = "";
      await discardPrivateChat(id);
    } else {
      for (const t of [...thread].reverse()) await api("DELETE", "/api/sessions/" + encodeURIComponent(t.s.id));
    }
    await openSessions();
  });
});

// ---- an automation the agent proposed ----
// An "automation" event is the proposal as JSON (the fields of POST /api/automations,
// merging off). Nothing exists until the owner presses Save; Edit opens the
// Automations page with it filled in.
function automationProposalCard(t, e) {
  let p;
  try { p = JSON.parse(e.text); } catch (_) { return; }
  const when = p.everyMinutes
    ? (p.everyMinutes % 60 === 0 ? "every " + (p.everyMinutes === 60 ? "hour" : p.everyMinutes / 60 + " hours") : "every " + p.everyMinutes + " minutes")
    : "every day at " + p.dailyAt + " (your time)";
  const limits = [p.maxPerDay ? "at most " + p.maxPerDay + (p.maxPerDay === 1 ? " run" : " runs") + " a day" : "no daily limit",
    p.maxUsage ? "skips at " + p.maxUsage + "% usage" : "no usage limit", "does not merge pull requests"];
  const status = el("span", { class: "muted small" });
  const priv = thread[0] && thread[0].s.private;
  const save = el("button", { type: "button", class: "primary tiny" }, priv ? "Not saved" : "Save automation");
  const editBtn = el("button", { type: "button", class: "tiny" }, "Edit first");
  if (priv) {
    save.disabled = true;
    editBtn.disabled = true;
    status.textContent = "A private chat does not keep an automation.";
  }
  const saved = () => { save.disabled = true; save.textContent = "Saved"; status.textContent = "It runs on its schedule; see Automations."; };
  save.addEventListener("click", () => guarded(save, async () => {
    if (thread[0] && thread[0].s.private) return;
    await api("POST", "/api/automations", { ...p, mayMerge: false, enabled: true, timeZone: typeof BROWSER_TZ === "string" ? BROWSER_TZ : "" });
    saved();
    if (typeof refreshSidebar === "function") refreshSidebar();
  }));
  editBtn.addEventListener("click", () => guarded(editBtn, () => editProposal(p)));
  // Already saved (the page was reloaded): the same name and task exist.
  api("GET", "/api/automations").then((d) => {
    if ((d.automations || []).some((a) => a.name === p.name && a.prompt === p.prompt)) saved();
  }).catch(() => {});
  const card = el("div", { class: "proposal-card" },
    el("div", { class: "proposal-head" }, iconTile("clock", true),
      el("div", {}, el("div", { class: "name" }, "Automation proposed: " + p.name),
        el("div", { class: "muted small" }, when + " · " + (p.repos.length ? p.repos.map((r) => r.fullName).join(", ") : "no repos")))),
    el("div", { class: "proposal-prompt" }, p.prompt),
    el("div", { class: "muted small" }, limits.join(" · ")),
    el("div", { class: "item-actions" }, save, editBtn, status));
  t.shareBox.append(card);
}

// ---- files the agent shared with you ----
// A "share" event is "<name>\n<text|image>\n<content>" (an image is base64). It
// shows as a card you can expand, copy and download. Text goes through the same
// markdown renderer as the reply, so nothing in it is ever run as HTML.
const SHARE_FILES = {
  docx: "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
  xlsx: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
  pptx: "application/vnd.openxmlformats-officedocument.presentationml.presentation",
  odt: "application/vnd.oasis.opendocument.text",
  ods: "application/vnd.oasis.opendocument.spreadsheet",
  odp: "application/vnd.oasis.opendocument.presentation",
  pdf: "application/pdf",
};
const SHARE_FILE_LABELS = { docx: "Word document", xlsx: "Excel spreadsheet", pptx: "PowerPoint presentation", odt: "Text document", ods: "Spreadsheet", odp: "Presentation", pdf: "PDF document" };

// An office file is base64: it is shown as a box with a download button, never opened here.
function officeFileBody(name, content, ext, actions) {
  const mime = SHARE_FILES[ext] || "application/octet-stream";
  const save = el("button", { type: "button", class: "tiny" }, "Download");
  save.addEventListener("click", () => {
    const bytes = Uint8Array.from(atob(content), (c) => c.charCodeAt(0));
    download(name, new Blob([bytes], { type: mime }));
  });
  actions.append(save);
  return el("div", { class: "muted" }, (SHARE_FILE_LABELS[ext] || "File") + " · " + shareSizeKB("file", content) + " KB. Use Download to open it.");
}

function shareSizeKB(kind, content) {
  return Math.max(1, Math.round((kind === "file" ? content.length * 3 / 4 : content.length) / 1024));
}

const SHARE_IMAGES = { png: "image/png", jpg: "image/jpeg", jpeg: "image/jpeg", gif: "image/gif", webp: "image/webp" };

function download(name, blob) {
  const url = URL.createObjectURL(blob);
  const a = el("a", { href: url, download: name });
  document.body.append(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(url), 10000);
}

function shareCard(t, e) {
  const [name, rest] = splitEvent(e.text);
  const [kind, content] = splitEvent(rest);
  const ext = name.split(".").pop().toLowerCase();
  const mime = SHARE_IMAGES[ext];
  const actions = el("span", { class: "actions" });
  const viewSide = el("button", { type: "button", class: "tiny", title: "View this file in the side inspector" }, "View side");
  viewSide.addEventListener("click", () => viewSideFile(name));
  actions.append(viewSide);
  let body;
  if (kind === "image" && mime) {
    const src = "data:" + mime + ";base64," + content;
    const saveImage = () => {
      const bin = atob(content);
      const bytes = Uint8Array.from(bin, (c) => c.charCodeAt(0));
      download(name, new Blob([bytes], { type: mime }));
    };
    const doShare = () => {
      const bin = atob(content);
      const bytes = Uint8Array.from(bin, (c) => c.charCodeAt(0));
      shareImage({ src, name, blob: new Blob([bytes], { type: mime }) });
    };
    body = el("img", { class: "share-img", src, alt: name, title: name + " · Click to view full screen" });
    body.addEventListener("load", () => { if (typeof nearBottom === "function" && nearBottom()) scrollToBottom(); });
    body.addEventListener("click", () => openImageModal({ src, name, onDownload: saveImage, onShare: doShare }));
    const full = el("button", { type: "button", class: "tiny", title: "View this image full screen" }, "Full screen");
    full.addEventListener("click", () => openImageModal({ src, name, onDownload: saveImage, onShare: doShare }));
    const save = el("button", { type: "button", class: "tiny" }, "Download");
    save.addEventListener("click", saveImage);
    actions.append(full, save);
    if (navigator.share) {
      const share = el("button", { type: "button", class: "tiny", title: "Share this image" }, "Share");
      share.addEventListener("click", doShare);
      actions.append(share);
    }
  } else if (kind === "file") {
    body = officeFileBody(name, content, ext, actions);
  } else {
    const isMd = /\.(md|markdown)$/i.test(name);
    body = isMd ? el("div", { class: "md" }, renderMarkdown(content)) : el("pre", { class: "log" }, content);
    const copy = el("button", { type: "button", class: "tiny" }, "Copy");
    copy.addEventListener("click", () => copyText(content, copy));
    const save = el("button", { type: "button", class: "tiny" }, "Download");
    save.addEventListener("click", () => download(name, new Blob([content], { type: "text/plain;charset=utf-8" })));
    actions.append(copy, save);
  }
  const size = kind === "image" ? "" : " · " + shareSizeKB(kind, content) + " KB";
  const card = el("details", { class: "share-card" },
    el("summary", {}, el("span", { class: "share-name" }, name), el("span", { class: "muted" }, size)),
    el("div", { class: "share-actions" }, actions),
    el("div", { class: "share-body" }, body));
  card.dataset.filename = name;
  // An agent that shares a file again (after changing it) replaces the card it shared
  // before, so the chat shows the newest copy once.
  const older = [...t.shareBox.children].find((c) => c.dataset.filename === name);
  if (older) older.replaceWith(card);
  else t.shareBox.append(card);

  registerSideFile({ name, kind, content, ext, mime });
}

// ---- Side Panel: Files & Session Info Inspector ----
let sessionFiles = new Map();
let sidePanelOpen = false;
let sideActiveTab = "files";

const DEFAULT_RIGHT_WIDTH = 340;
const MIN_RIGHT_WIDTH = 240;
const MAX_RIGHT_WIDTH = 680;
const SNAP_RIGHT_ZONE = 16;
const COLLAPSE_RIGHT_THRESHOLD = 160;

function initRightResizer() {
  const ws = $("workspace");
  const resizer = $("side-panel-resizer");
  if (!ws || !resizer) return;

  // Restore saved width
  let savedWidth = DEFAULT_RIGHT_WIDTH;
  try {
    const w = parseInt(localStorage.getItem("unire_side_right_w"), 10);
    if (!isNaN(w) && w >= MIN_RIGHT_WIDTH && w <= MAX_RIGHT_WIDTH) {
      savedWidth = w;
    }
  } catch (_) {}
  ws.style.setProperty("--side-right-w", savedWidth + "px");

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

    const sessionBody = $("chat-side-panel");

    const onPointerMove = (ev) => {
      if (!dragging || !sessionBody) return;
      const rect = sessionBody.getBoundingClientRect();
      const rawWidth = rect.right - ev.clientX;

      if (rawWidth < COLLAPSE_RIGHT_THRESHOLD) {
        if (typeof showResizeTooltip === "function") {
          showResizeTooltip(0, false, DEFAULT_RIGHT_WIDTH, ev.clientX - 70, ev.clientY, "Minimize to side");
        }
        resizer.classList.remove("snapped-lock");
        return;
      }

      let width = rawWidth;
      let isLocked = false;
      if (Math.abs(rawWidth - DEFAULT_RIGHT_WIDTH) <= SNAP_RIGHT_ZONE) {
        width = DEFAULT_RIGHT_WIDTH;
        isLocked = true;
      } else {
        const maxW = Math.min(MAX_RIGHT_WIDTH, window.innerWidth * 0.5);
        width = Math.max(MIN_RIGHT_WIDTH, Math.min(maxW, rawWidth));
      }

      resizer.classList.toggle("snapped-lock", isLocked);
      if (typeof showResizeTooltip === "function") {
        showResizeTooltip(Math.round(width), isLocked, DEFAULT_RIGHT_WIDTH, ev.clientX - 70, ev.clientY);
      }
      ws.style.setProperty("--side-right-w", Math.round(width) + "px");
    };

    const onPointerUp = (ev) => {
      if (!dragging) return;
      dragging = false;
      if (resizer.releasePointerCapture && ev.pointerId) {
        try { resizer.releasePointerCapture(ev.pointerId); } catch (_) {}
      }
      ws.classList.remove("resizing");
      resizer.classList.remove("dragging", "snapped-lock");
      if (typeof hideResizeTooltip === "function") {
        hideResizeTooltip();
      }
      document.removeEventListener("pointermove", onPointerMove);
      window.removeEventListener("pointermove", onPointerMove);
      document.removeEventListener("pointerup", onPointerUp);
      window.removeEventListener("pointerup", onPointerUp);
      window.removeEventListener("pointercancel", onPointerUp);

      if (!sessionBody) return;
      const rect = sessionBody.getBoundingClientRect();
      const rawWidth = rect.right - ev.clientX;

      if (rawWidth < COLLAPSE_RIGHT_THRESHOLD) {
        setSidePanelOpen(false);
      } else {
        let finalWidth = rawWidth;
        if (Math.abs(rawWidth - DEFAULT_RIGHT_WIDTH) <= SNAP_RIGHT_ZONE) {
          finalWidth = DEFAULT_RIGHT_WIDTH;
        } else {
          const maxW = Math.min(MAX_RIGHT_WIDTH, window.innerWidth * 0.5);
          finalWidth = Math.max(MIN_RIGHT_WIDTH, Math.min(maxW, rawWidth));
        }
        finalWidth = Math.round(finalWidth);
        ws.style.setProperty("--side-right-w", finalWidth + "px");
        try { localStorage.setItem("unire_side_right_w", String(finalWidth)); } catch (_) {}
      }
    };

    window.addEventListener("pointermove", onPointerMove);
    window.addEventListener("pointerup", onPointerUp);
    window.addEventListener("pointercancel", onPointerUp);
  });

  resizer.addEventListener("dblclick", () => {
    ws.style.setProperty("--side-right-w", DEFAULT_RIGHT_WIDTH + "px");
    try { localStorage.setItem("unire_side_right_w", String(DEFAULT_RIGHT_WIDTH)); } catch (_) {}
    resizer.classList.add("snapped-lock");
    setTimeout(() => resizer.classList.remove("snapped-lock"), 450);
  });

  resizer.addEventListener("keydown", (e) => {
    let currentW = DEFAULT_RIGHT_WIDTH;
    try {
      const val = parseInt(ws.style.getPropertyValue("--side-right-w"), 10);
      if (!isNaN(val)) currentW = val;
    } catch (_) {}

    if (e.key === "ArrowRight") {
      e.preventDefault();
      const next = currentW - 15;
      if (next < COLLAPSE_RIGHT_THRESHOLD) {
        setSidePanelOpen(false);
      } else {
        const w = Math.max(MIN_RIGHT_WIDTH, next);
        ws.style.setProperty("--side-right-w", w + "px");
        try { localStorage.setItem("unire_side_right_w", String(w)); } catch (_) {}
      }
    } else if (e.key === "ArrowLeft") {
      e.preventDefault();
      const maxW = Math.min(MAX_RIGHT_WIDTH, window.innerWidth * 0.5);
      const next = Math.min(maxW, currentW + 15);
      ws.style.setProperty("--side-right-w", next + "px");
      try { localStorage.setItem("unire_side_right_w", String(next)); } catch (_) {}
    } else if (e.key === "Home" || e.key === "Enter") {
      e.preventDefault();
      ws.style.setProperty("--side-right-w", DEFAULT_RIGHT_WIDTH + "px");
      try { localStorage.setItem("unire_side_right_w", String(DEFAULT_RIGHT_WIDTH)); } catch (_) {}
      resizer.classList.add("snapped-lock");
      setTimeout(() => resizer.classList.remove("snapped-lock"), 450);
    }
  });
}

function initSidePanel() {
  const toggleBtn = $("s-toggle-side");
  const closeBtn = $("side-panel-close");
  const tabFiles = $("side-tab-files");
  const tabPrs = $("side-tab-prs");
  const tabInfo = $("side-tab-info");
  const viewerBack = $("side-viewer-back");

  if (toggleBtn) {
    toggleBtn.addEventListener("click", () => {
      if (sidePanelOpen && typeof liveClosedByOwner !== "undefined") liveClosedByOwner = true;
      setSidePanelOpen(!sidePanelOpen);
    });
  }
  if (closeBtn) {
    closeBtn.addEventListener("click", () => {
      if (typeof liveClosedByOwner !== "undefined") liveClosedByOwner = true;
      setSidePanelOpen(false);
    });
  }
  if (tabFiles) {
    tabFiles.addEventListener("click", () => selectSideTab("files"));
  }
  if (tabPrs) {
    tabPrs.addEventListener("click", () => selectSideTab("prs"));
  }
  if (tabInfo) {
    tabInfo.addEventListener("click", () => selectSideTab("info"));
  }
  if (viewerBack) {
    viewerBack.addEventListener("click", () => {
      const viewer = $("side-file-viewer");
      const list = $("side-files-list-view");
      if (viewer) viewer.hidden = true;
      if (list) list.hidden = false;
    });
  }

  document.addEventListener("pointerdown", (e) => {
    if (!sidePanelOpen || window.innerWidth > 1100) return;
    const panel = $("chat-side-panel");
    const toggleBtn = $("s-toggle-side");
    const previewBtn = $("s-open-preview");
    if (!panel || panel.contains(e.target)) return;
    if (toggleBtn && toggleBtn.contains(e.target)) return;
    if (previewBtn && previewBtn.contains(e.target)) return;
    if (e.target.closest && e.target.closest(".share-card")) return;
    setSidePanelOpen(false);
  });

  document.addEventListener("keydown", (e) => {
    if (e.key === "Escape" && sidePanelOpen && window.innerWidth <= 1100) {
      setSidePanelOpen(false);
    }
  });

  initRightResizer();
}

function setSidePanelOpen(open) {
  sidePanelOpen = open;
  const body = document.querySelector(".session-body");
  if (body) {
    body.classList.toggle("side-open", open);
  }
  const toggleBtn = $("s-toggle-side");
  if (toggleBtn) {
    toggleBtn.setAttribute("aria-expanded", String(open));
    toggleBtn.classList.toggle("active", open);
  }
  try { localStorage.setItem("unire_side_right_open", String(open)); } catch (_) {}
}

function selectSideTab(tab) {
  sideActiveTab = tab;
  const isFiles = tab === "files";
  const isPrs = tab === "prs";
  const isPreview = tab === "preview";
  const isInfo = tab === "info";
  const tabF = $("side-tab-files");
  const tabP = $("side-tab-prs");
  const tabPrev = $("side-tab-preview");
  const tabI = $("side-tab-info");
  const paneF = $("side-pane-files");
  const paneP = $("side-pane-prs");
  const panePrev = $("side-pane-preview");
  const paneI = $("side-pane-info");
  if (tabF) {
    tabF.classList.toggle("active", isFiles);
    tabF.setAttribute("aria-selected", String(isFiles));
  }
  if (tabP) {
    tabP.classList.toggle("active", isPrs);
    tabP.setAttribute("aria-selected", String(isPrs));
  }
  if (tabPrev) {
    tabPrev.classList.toggle("active", isPreview);
    tabPrev.setAttribute("aria-selected", String(isPreview));
  }
  if (tabI) {
    tabI.classList.toggle("active", isInfo);
    tabI.setAttribute("aria-selected", String(isInfo));
  }
  if (paneF) paneF.hidden = !isFiles;
  if (paneP) paneP.hidden = !isPrs;
  if (panePrev) panePrev.hidden = !isPreview;
  if (paneI) paneI.hidden = !isInfo;
  if (isPreview && typeof onPreviewTabOpen === "function") onPreviewTabOpen();
}

function updateSideBadge() {
  const sideBadge = $("s-side-badge");
  if (!sideBadge) return;
  const filesCount = sessionFiles ? sessionFiles.size : 0;
  const prsCount = (typeof pullsData !== "undefined" && pullsData && pullsData.pulls) ? pullsData.pulls.length : 0;
  const total = filesCount + prsCount;
  sideBadge.textContent = total;
  sideBadge.hidden = total === 0;
}

function resetSidePanel() {
  sessionFiles.clear();
  const fileViewer = $("side-file-viewer");
  const fileListView = $("side-files-list-view");
  if (fileViewer) fileViewer.hidden = true;
  if (fileListView) fileListView.hidden = false;
  const empty = $("side-files-empty");
  if (empty) empty.hidden = false;
  const list = $("side-files-list");
  if (list) {
    list.hidden = true;
    list.replaceChildren();
  }
  const badge = $("side-files-count");
  if (badge) badge.hidden = true;
  const prsBadge = $("side-prs-count");
  if (prsBadge) prsBadge.hidden = true;
  const sideBadge = $("s-side-badge");
  if (sideBadge) sideBadge.hidden = true;
  const prsEmpty = $("side-prs-empty");
  if (prsEmpty) prsEmpty.hidden = false;
  const prsList = $("side-prs-list");
  if (prsList) {
    prsList.hidden = true;
    prsList.replaceChildren();
  }
  if (typeof resetPreviews === "function") resetPreviews();
  if (typeof resetLiveFiles === "function") resetLiveFiles();
  if (typeof loadViewerList === "function") loadViewerList(true);
  selectSideTab("files");
  let shouldOpen = window.innerWidth >= 1100;
  try {
    const saved = localStorage.getItem("unire_side_right_open");
    if (saved !== null) {
      shouldOpen = saved === "true" && window.innerWidth >= 1100;
    }
  } catch (_) {}
  setSidePanelOpen(shouldOpen);
}

function renderSidePRs(data) {
  const prs = (data && data.pulls) || [];
  const proposals = (data && data.proposals) || [];
  const count = prs.length;
  const countBadge = $("side-prs-count");
  if (countBadge) {
    countBadge.textContent = count;
    countBadge.hidden = count === 0;
  }
  updateSideBadge();

  const empty = $("side-prs-empty");
  const list = $("side-prs-list");
  if (!list) return;

  if (count === 0 && proposals.length === 0) {
    if (empty) empty.hidden = false;
    list.hidden = true;
    list.replaceChildren();
    return;
  }

  if (empty) empty.hidden = true;
  list.hidden = false;

  const items = [];
  const ordered = [...prs].sort((a, b) => Number((b.state || "open") === "open") - Number((a.state || "open") === "open"));
  for (const p of ordered) {
    const state = p.state || "open";
    const failedChecks = (p.checks || []).filter((c) => c.state === "failure").length;
    let checksLabel = p.summary === "success" ? "checks passed" :
                      p.summary === "failure" ? (failedChecks + (failedChecks === 1 ? " check failing" : " checks failing")) :
                      p.summary === "pending" ? "checks running" : "no checks";
    const commentsCount = (p.comments || []).length;
    const commentsLabel = commentsCount ? (commentsCount + (commentsCount === 1 ? " comment" : " comments")) : "";
    const metaLine = [p.repo, "#" + p.number, p.branch + (p.base ? " → " + p.base : "")].join(" · ");
    const actionLine = typeof actionStatusSpan === "function" ? actionStatusSpan(p) : null;

    const extIcon = el("span", { class: "btn-icon", "aria-hidden": "true" });
    extIcon.innerHTML = iconSvg("external");
    const card = el("div", { class: "side-pr-card " + state },
      el("div", { class: "side-pr-head" },
        el("span", { class: "pr-state " + state }, state),
        el("a", { class: "side-pr-title", href: p.url, target: "_blank", rel: "noopener noreferrer" },
          "#" + p.number + " " + p.title)
      ),
      el("div", { class: "side-pr-meta muted" }, metaLine),
      el("div", { class: "side-pr-sub" },
        el("span", { class: "pr-checks " + (p.summary || "none") }, checksLabel),
        actionLine || "",
        commentsLabel ? el("span", { class: "muted" }, " · " + commentsLabel) : ""
      ),
      el("div", { class: "side-pr-actions" },
        el("a", { class: "button ghost tiny", href: p.url, target: "_blank", rel: "noopener noreferrer" }, "Open on git server", extIcon),
        (p.state === "merged" && p.branchSummary === "failure" && typeof branchFailureButton === "function")
          ? branchFailureButton(p, (typeof thread !== "undefined" && thread[0] && thread[0].s && thread[0].s.repos) || [])
          : ""
      )
    );
    items.push(card);
  }

  if (proposals.length > 0) {
    items.push(el("div", { class: "side-section-heading" }, "Proposed branches"));
    for (const prop of proposals) {
      const actions = el("div", { class: "side-pr-actions" });
      if (typeof dismissProposal === "function") {
        const drop = el("button", { type: "button", class: "ghost tiny", title: "Hide this offer everywhere unless a later turn pushes new changes" }, "Dismiss");
        drop.addEventListener("click", () => guarded(drop, () => dismissProposal(prop)));
        actions.append(drop);
      }
      const propCard = el("div", { class: "side-pr-card proposal" },
        el("div", { class: "side-pr-head" },
          el("span", { class: "pr-state proposal" }, "ready to open"),
          el("span", { class: "side-pr-title" }, prop.title || prop.branch)
        ),
        el("div", { class: "side-pr-meta muted" }, prop.repo + " · " + prop.branch + (prop.base ? " → " + prop.base : "")),
        actions.children.length ? actions : ""
      );
      items.push(propCard);
    }
  }

  list.replaceChildren(...items);
}

function registerSideFile(file) {
  sessionFiles.set(file.name, file);
  const count = sessionFiles.size;
  const badge = $("side-files-count");
  if (badge) {
    badge.textContent = count;
    badge.hidden = false;
  }
  updateSideBadge();
  const empty = $("side-files-empty");
  if (empty) empty.hidden = true;
  const list = $("side-files-list");
  if (list) {
    list.hidden = false;
    renderSideFilesList();
  }
}

function renderSideFilesList() {
  const list = $("side-files-list");
  if (!list) return;
  const items = [];
  for (const [name, file] of sessionFiles.entries()) {
    const isImg = file.kind === "image";
    const sizeStr = file.kind === "live" ? liveSubtitle(file)
      : isImg ? "Image preview" : shareSizeKB(file.kind, file.content) + " KB";
    const item = el("div", { class: "side-file-item", role: "button", tabindex: "0" },
      el("div", { class: "side-file-meta" },
        el("span", { class: "side-file-name" }, name),
        el("span", { class: "side-file-sub" }, sizeStr)),
      el("button", { type: "button", class: "ghost tiny" }, "View"));
    item.addEventListener("click", () => viewSideFile(name));
    item.addEventListener("keydown", (e) => {
      if (e.key === "Enter" || e.key === " ") {
        e.preventDefault();
        viewSideFile(name);
      }
    });
    items.push(item);
  }
  list.replaceChildren(...items);
}

function viewSideFile(name) {
  const file = sessionFiles.get(name);
  if (!file) return;
  setSidePanelOpen(true);
  selectSideTab("files");
  const fileListView = $("side-files-list-view");
  if (fileListView) fileListView.hidden = true;
  const viewer = $("side-file-viewer");
  if (!viewer) return;
  viewer.hidden = false;
  const viewerTitle = $("side-viewer-title");
  if (viewerTitle) {
    viewerTitle.textContent = name;
    viewerTitle.title = name;
  }

  const actions = $("side-viewer-actions");
  actions.replaceChildren();
  if (file.kind === "live") {
    showLiveFile(file, actions, $("side-viewer-body"));
    return;
  }
  if (typeof liveShown !== "undefined") liveShown = null;

  const isImg = file.kind === "image" && file.mime;
  let body;
  if (isImg) {
    const src = "data:" + file.mime + ";base64," + file.content;
    const saveImage = () => {
      const bin = atob(file.content);
      const bytes = Uint8Array.from(bin, (c) => c.charCodeAt(0));
      download(name, new Blob([bytes], { type: file.mime }));
    };
    const doShare = () => {
      const bin = atob(file.content);
      const bytes = Uint8Array.from(bin, (c) => c.charCodeAt(0));
      shareImage({ src, name, blob: new Blob([bytes], { type: file.mime }) });
    };
    body = el("img", { class: "share-img", src, alt: name, title: name + " · Click to view full screen" });
    body.addEventListener("load", () => { if (typeof nearBottom === "function" && nearBottom()) scrollToBottom(); });
    body.addEventListener("click", () => openImageModal({ src, name, onDownload: saveImage, onShare: doShare }));
    const full = el("button", { type: "button", class: "tiny", title: "View this image full screen" }, "Full screen");
    full.addEventListener("click", () => openImageModal({ src, name, onDownload: saveImage, onShare: doShare }));
    const save = el("button", { type: "button", class: "tiny" }, "Download");
    save.addEventListener("click", saveImage);
    actions.append(full, save);
    if (navigator.share) {
      const share = el("button", { type: "button", class: "tiny", title: "Share this image" }, "Share");
      share.addEventListener("click", doShare);
      actions.append(share);
    }
  } else if (file.kind === "file") {
    body = officeFileBody(name, file.content, file.ext, actions);
  } else {
    const isMd = /\.(md|markdown)$/i.test(name);
    body = isMd ? el("div", { class: "md" }, renderMarkdown(file.content)) : el("pre", { class: "log" }, file.content);
    const copy = el("button", { type: "button", class: "tiny" }, "Copy");
    copy.addEventListener("click", () => copyText(file.content, copy));
    const save = el("button", { type: "button", class: "tiny" }, "Download");
    save.addEventListener("click", () => download(name, new Blob([file.content], { type: "text/plain;charset=utf-8" })));
    actions.append(copy, save);
  }
  $("side-viewer-body").replaceChildren(body);
}

initSidePanel();
