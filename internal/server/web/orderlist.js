// A list of options in the order they are tried, each one on or off: the widget for
// an add-on setting of type "order" (docs/addon-settings.md). Drag a row by its
// handle, or use the arrows (they also work from the keyboard), to change the order;
// the eye turns an option on or off and greys the row out.
//
// The value is the option ids in order, comma separated, an id that is off with a
// leading "!": "searxng,!google,ollama". An option left out of a value is off, at
// the end. Needs app.js: el, iconSvg.

function parseOrder(options, value) {
  const seen = new Set();
  const rows = [];
  for (const part of String(value || "").split(",")) {
    const p = part.trim();
    if (!p) continue;
    const on = !p.startsWith("!");
    const id = on ? p : p.slice(1);
    if (options.includes(id) && !seen.has(id)) { seen.add(id); rows.push({ id, on }); }
  }
  for (const o of options) if (!seen.has(o)) rows.push({ id: o, on: false });
  return rows;
}

// orderList(options, labels, value, onChange) returns {node, value()}.
function orderList(options, labels, value, onChange) {
  let rows = parseOrder(options, value);
  let drag = null; // the row being dragged: its index
  const box = el("div", { class: "order-list", role: "list" });
  const label = (id) => (labels && labels[id]) || id;
  const changed = () => { if (onChange) onChange(); };

  function move(from, to) {
    if (to < 0 || to >= rows.length || from === to) return;
    const [item] = rows.splice(from, 1);
    rows.splice(to, 0, item);
    changed();
    render();
  }

  function render() {
    box.replaceChildren(...rows.map((r, i) => {
      const row = el("div", { class: "order-row" + (r.on ? "" : " off"), role: "listitem", "data-order-id": r.id });
      const grip = el("span", { class: "order-grip", title: "Drag to change the order" });
      grip.innerHTML = iconSvg("grip");
      // Only the handle starts a drag, so text in a nearby field can still be selected.
      grip.addEventListener("pointerdown", () => { row.draggable = true; });
      grip.addEventListener("pointerup", () => { row.draggable = false; });
      grip.addEventListener("pointercancel", () => { row.draggable = false; });
      row.addEventListener("dragstart", (e) => {
        drag = i;
        e.dataTransfer.effectAllowed = "move";
        e.dataTransfer.setData("text/plain", r.id);
        row.classList.add("dragging");
      });
      row.addEventListener("dragend", () => {
        drag = null;
        row.draggable = false;
        row.classList.remove("dragging");
        box.querySelectorAll(".order-row.over").forEach((n) => n.classList.remove("over"));
      });
      row.addEventListener("dragover", (e) => {
        if (drag === null) return;
        e.preventDefault();
        e.dataTransfer.dropEffect = "move";
        row.classList.add("over");
      });
      row.addEventListener("dragleave", () => row.classList.remove("over"));
      row.addEventListener("drop", (e) => {
        if (drag === null) return;
        e.preventDefault();
        const from = drag;
        drag = null;
        move(from, i);
      });

      const eye = el("button", { type: "button", class: "icon-btn order-eye", "aria-pressed": String(r.on),
        "aria-label": (r.on ? "Turn off " : "Turn on ") + label(r.id), title: r.on ? "On: click to turn off" : "Off: click to turn on" });
      eye.innerHTML = iconSvg(r.on ? "eye" : "eyeOff");
      eye.addEventListener("click", () => { r.on = !r.on; changed(); render(); });

      const mk = (cls, icon, text, disabled, to) => {
        const b = el("button", { type: "button", class: "icon-btn " + cls, "aria-label": text + " " + label(r.id), title: text });
        b.innerHTML = iconSvg(icon);
        b.disabled = disabled;
        b.addEventListener("click", () => {
          move(i, to);
          const again = box.querySelector('[data-order-id="' + r.id + '"] .' + cls);
          if (again) again.focus();
        });
        return b;
      };
      row.append(grip, el("span", { class: "order-num" }, String(i + 1)), eye, el("span", { class: "order-label" }, label(r.id)),
        el("span", { class: "order-actions" }, mk("order-up", "up", "Move up", i === 0, i - 1), mk("order-down", "down", "Move down", i === rows.length - 1, i + 1)));
      return row;
    }));
  }
  render();
  return { node: box, value: () => rows.map((r) => (r.on ? "" : "!") + r.id).join(",") };
}
