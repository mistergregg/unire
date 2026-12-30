"use strict";

// ---- files attached to a message ----
// The owner can attach files to the first message, a reply, or a message to a
// working agent: with the paperclip, by pasting files into the message box, or by
// pasting a long text, which becomes a text file instead of filling the box.
// Images are sent base64-encoded with the message. Any other file is uploaded on
// its own as soon as it is picked (POST /api/uploads, streamed to disk, so it may
// be big), and the message names it by the id it got. The server checks them
// again (size, count), keeps them, and gives them to the agent (see
// sessions/attach.go). Images show as thumbnails, other files as a chip with their
// name and, while it uploads, how far along it is.

const ATTACH_MAX = 5;
const ATTACH_SIZE = 1024 * 1024 * 1024; // any file (sessions.MaxAttachmentSize)
const ATTACH_IMAGE_SIZE = 5 * 1024 * 1024; // an image (sessions.MaxImageSize)
const ATTACH_IMAGES = ["image/png", "image/jpeg", "image/jpg", "image/gif", "image/webp"];
const PASTE_AS_FILE = 4000; // pasted text longer than this (in characters) is attached as a file

const isImageName = (name) => /\.(png|jpe?g|gif|webp)$/i.test(name);

function readDataURL(file) {
  return new Promise((resolve, reject) => {
    const r = new FileReader();
    r.onload = () => resolve(String(r.result));
    r.onerror = () => reject(new Error("Could not read " + file.name));
    r.readAsDataURL(file);
  });
}

// uploadFile sends a file to be attached to a message, calling progress(0..1) as it
// goes. It resolves to the upload's id; abort() stops it.
function uploadFile(file, progress) {
  const xhr = new XMLHttpRequest();
  const done = new Promise((resolve, reject) => {
    xhr.open("POST", "/api/uploads?name=" + encodeURIComponent(file.name || "file"));
    xhr.setRequestHeader("X-Requested-With", "unire");
    xhr.setRequestHeader("Content-Type", "application/octet-stream");
    xhr.upload.onprogress = (e) => { if (e.lengthComputable) progress(e.loaded / e.total); };
    xhr.onload = () => {
      let data = {};
      try { data = JSON.parse(xhr.responseText); } catch (_) { /* not JSON */ }
      if (xhr.status === 401) { showAuth(true); reject(new Error("Please log in again.")); return; }
      if (xhr.status < 200 || xhr.status >= 300 || !data.upload) {
        reject(new Error(data.error || "The upload of " + file.name + " failed (" + xhr.status + ")"));
        return;
      }
      resolve(data.upload);
    };
    xhr.onerror = () => reject(new Error("The upload of " + file.name + " failed."));
    xhr.onabort = () => reject(new Error(""));
    xhr.send(file);
  });
  return { done, abort: () => xhr.abort() };
}

const percent = (x) => Math.floor(x * 100) + "%";

// attachPicker wires a file input, the button that opens it, the message box (for
// pasted files and long texts) and a row of previews. list() is what to send:
// [{name, data, image}] for an image, [{name, upload}] for another file. busy()
// says whether a file is still uploading (the message must wait for it).
function attachPicker(input, button, box, previews) {
  let picked = [];
  let pastes = 0;
  const render = () => {
    previews.hidden = picked.length === 0;
    previews.replaceChildren(...picked.map((p, i) => {
      const remove = el("button", { type: "button", class: "attach-remove", title: "Remove " + p.name, "aria-label": "Remove " + p.name }, "×");
      remove.addEventListener("click", () => { picked.splice(i, 1); drop(p); render(); });
      const look = p.image ? el("img", { src: p.data, alt: p.name, title: p.name + " · Click to view full screen" }) : el("span", { class: "attach-file-name" }, p.name);
      if (p.image) {
        look.addEventListener("click", () => openImageModal({
          src: p.data,
          name: p.name,
          onDownload: () => downloadUrl(p.name, p.data),
          onShare: () => shareImage({ src: p.data, name: p.name }),
        }));
      }
      return el("span", { class: "attach-preview" + (p.image ? "" : " file") + (p.sending ? " sending" : ""), title: p.name }, look, ...(p.sending ? [el("span", { class: "attach-progress" }, percent(p.progress || 0))] : []), remove);
    }));
  };
  // drop forgets a file taken off the message: its upload stops, or is deleted.
  const drop = (p) => {
    if (p.sending) p.sending.abort();
    else if (p.upload) api("DELETE", "/api/uploads/" + encodeURIComponent(p.upload)).catch(() => {});
  };
  const send = (f) => {
    const p = { name: f.name || "file", image: false, progress: 0 };
    let shown = "";
    p.sending = uploadFile(f, (x) => {
      p.progress = x;
      if (percent(x) !== shown) { shown = percent(x); render(); }
    });
    picked.push(p);
    p.sending.done.then((id) => {
      p.upload = id;
      p.sending = null;
      if (!picked.includes(p)) drop(p); // taken off while it finished
      render();
    }, (e) => {
      p.sending = null;
      const i = picked.indexOf(p);
      if (i >= 0) picked.splice(i, 1);
      if (e.message) banner(e.message, true);
      render();
    });
  };
  const add = async (files) => {
    for (const f of files) {
      if (picked.length >= ATTACH_MAX) { banner("Attach at most " + ATTACH_MAX + " files to a message.", true); break; }
      if (!f.size) { banner((f.name || "That file") + " is empty.", true); continue; }
      const isImg = ATTACH_IMAGES.includes((f.type || "").toLowerCase()) || isImageName(f.name || "");
      if (isImg && f.size > ATTACH_IMAGE_SIZE) { banner(f.name + " is too big (5 MB at most for an image).", true); continue; }
      if (f.size > ATTACH_SIZE) { banner(f.name + " is too big (1 GB at most).", true); continue; }
      if (!isImg) { send(f); continue; }
      try {
        picked.push({ name: f.name || "file", data: await readDataURL(f), image: isImg });
      } catch (e) { banner(e.message, true); }
    }
    render();
  };
  button.addEventListener("click", () => input.click());
  input.addEventListener("change", () => { add([...input.files]); input.value = ""; });
  box.addEventListener("paste", (e) => {
    const cd = e.clipboardData;
    if (!cd) return;
    const files = [...cd.files];
    if (files.length) {
      e.preventDefault();
      add(files);
      return;
    }
    if (cd.items) {
      const imgFiles = [...cd.items]
        .filter((it) => it.kind === "file" && (it.type.startsWith("image/") || isImageName(it.type)))
        .map((it) => it.getAsFile())
        .filter(Boolean);
      if (imgFiles.length) {
        e.preventDefault();
        add(imgFiles);
        return;
      }
    }
    const text = cd.getData("text/plain");
    if (text.length > PASTE_AS_FILE) {
      e.preventDefault();
      pastes++;
      add([new File([text], "pasted text" + (pastes > 1 ? " " + pastes : "") + ".txt", { type: "text/plain" })]);
    }
  });
  return {
    list: () => picked.map((p) => (p.upload ? { name: p.name, upload: p.upload, image: false } : { name: p.name, data: p.data, image: p.image })),
    busy: () => picked.some((p) => p.sending),
    set: (list) => { picked = list.slice(); render(); },
    clear: () => { picked = []; render(); },
    // discard is clear for files that are not being sent: their uploads go too.
    discard: () => { picked.forEach(drop); picked = []; render(); },
  };
}

// attachThumbs shows files sent with a message: [{name, src, image, href?}].
// Images are thumbnails; other files a chip that downloads them.
function attachThumbs(list) {
  return list.map((a) => {
    if (!a.image) {
      const chip = el("span", { class: "attach-chip", title: a.name }, a.name);
      return a.href ? el("a", { href: a.href, download: a.name, class: "attach-chip-link" }, chip) : chip;
    }
    const img = el("img", { src: a.src, alt: a.name, title: a.name + " · Click to view full screen", loading: "lazy" });
    img.addEventListener("load", () => {
      if (typeof nearBottom === "function" && nearBottom() && typeof scrollToBottom === "function") {
        scrollToBottom();
      }
    });
    const link = el("a", {
      href: a.href || a.src,
      class: "attach-thumb-link",
      title: a.name + " · Click to view full screen",
      "aria-label": "View " + a.name + " full screen",
    }, img);
    link.addEventListener("click", (e) => {
      e.preventDefault();
      openImageModal({
        src: a.src,
        name: a.name,
        href: a.href,
        onDownload: () => downloadUrl(a.name, a.href || a.src),
        onShare: () => shareImage({ src: a.src, name: a.name, href: a.href }),
      });
    });
    return link;
  });
}
