// The preview dialog.

import { $, el, ICON, icon } from "./dom.js";
import { state } from "./state.js";
import { base, ext, fmtSize, fmtFull } from "./format.js";
import { rawUrl } from "./api.js";
import { copyUri } from "./clipboard.js";

const IMG = ["png", "jpg", "jpeg", "gif", "webp", "svg", "bmp", "avif", "ico"];
const VIDEO = ["mp4", "webm", "mov", "m4v", "ogv"];
const AUDIO = ["mp3", "wav", "ogg", "flac", "m4a", "aac"];
const TEXT = ["txt", "md", "json", "js", "mjs", "ts", "css", "html", "xml", "yaml", "yml",
  "toml", "ini", "conf", "log", "csv", "tsv", "sh", "go", "py", "rs", "java", "c", "h",
  "sql", "env", "gitignore", "dockerfile", "makefile", "readme", "license"];
// how much of a text object the preview reads; the rest stays on the server
const TEXT_PREVIEW_BYTES = 200000;

export function openModal() {
  const dlg = $("#modal");
  if (!dlg.open) dlg.showModal();
}

// Closing is the browser's job (Esc, backdrop, the close button all call this);
// the reset lives in the close listener so every path runs it.
export function closeModal() {
  const dlg = $("#modal");
  if (dlg.open) dlg.close();
}

// The files the preview steps through: the ones on screen, in screen order, so
// the filter and the sort carry over. Directories cannot be previewed.
const siblings = () => state.visible.filter((k) => !k.endsWith("/"));
let current = "";
let seq = 0;

function step(by) {
  const list = siblings();
  const next = list[list.indexOf(current) + by];
  if (next) preview(next, true);
}

function paintPager() {
  const list = siblings();
  const i = list.indexOf(current);
  $("#mpager").hidden = list.length < 2 || i < 0;
  $("#mprev").disabled = i <= 0;
  $("#mnext").disabled = i < 0 || i >= list.length - 1;
  $("#mpos").textContent = `${i + 1} / ${list.length}`;
}

// stepping keeps focus where it is (on ← / → or the arrow key's target);
// opening from the table moves it into the dialog
export function preview(key, stepping) {
  const obj = state.objectByKey.get(key);
  const body = $("#mbody");
  const mine = ++seq;
  current = key;
  body.innerHTML = "";
  body.scrollTop = 0;
  $("#mtitle").textContent = key;
  $("#mmeta").textContent = obj
    ? `${fmtSize(obj.size)} · ${fmtFull(obj.last_modified)}`
    : "";
  $("#mdownload").href = rawUrl(key, true);
  $("#mopen").href = rawUrl(key);
  $("#modal .head-actions").hidden = false;
  $("#modal").classList.remove("narrow");
  paintPager();
  openModal();
  if (!stepping || !$("#modal").contains(document.activeElement)) $("#mclose").focus();

  const e = ext(key);
  if (IMG.includes(e)) {
    const img = new Image();
    img.src = rawUrl(key);
    img.alt = base(key);
    body.append(img);
  } else if (VIDEO.includes(e) || AUDIO.includes(e)) {
    // Built node by node, never by string: the key belongs to whoever can write
    // to the bucket, so a quote in the name would otherwise close the attribute
    // it sits in and turn the rest into markup.
    const media = document.createElement(VIDEO.includes(e) ? "video" : "audio");
    media.src = rawUrl(key);
    media.controls = true;
    media.autoplay = true;
    if (media.tagName === "VIDEO") media.playsInline = true;
    body.append(media);
  } else if (e === "pdf") {
    const frame = document.createElement("iframe");
    frame.src = rawUrl(key);
    frame.title = base(key);
    body.append(frame);
  } else if (TEXT.includes(e)) {
    body.append(el("pre", null, "加载中…"));
    // Only the head is fetched: a 2 GB log used to download in full just to show
    // its first 200 KB. No Range when the object is small or its size unknown,
    // since S3 answers a Range on an empty object with InvalidRange.
    const big = obj && obj.size > TEXT_PREVIEW_BYTES;
    const opts = big ? { headers: { Range: `bytes=0-${TEXT_PREVIEW_BYTES - 1}` } } : {};
    fetch(rawUrl(key), opts)
      .then(async (r) => {
        // the server's last line is its hint, the line a user can act on
        if (!r.ok) throw new Error((await r.text()).trim().split("\n").pop() || `HTTP ${r.status}`);
        return r.text();
      })
      .then((t) => {
        if (mine !== seq) return; // the user stepped on before this arrived
        const cut = t.slice(0, TEXT_PREVIEW_BYTES);
        const more = big || t.length > cut.length;
        const note = more ? `\n\n… (已截断，只显示前 ${fmtSize(TEXT_PREVIEW_BYTES)}；完整内容请下载)` : "";
        body.replaceChildren(el("pre", null, cut + note));
      })
      .catch((err) => { if (mine === seq) body.replaceChildren(el("div", "err", `读取失败：${err.message}`)); });
  } else {
    body.append(noPreview(key, obj));
  }
}

export function initPreview() {
  $("#mprev").onclick = () => step(-1);
  $("#mnext").onclick = () => step(1);
  // The header copies the file being shown, which is also the one the pager
  // stepped to; the row buttons copy without opening the preview.
  $("#mcopy").onclick = () => copyUri(current);
  // the account form shares this dialog; closing it must not leave the previous
  // file's body or the narrow class behind
  $("#modal").addEventListener("close", () => {
    $("#modal").classList.remove("narrow");
    $("#modal .head-actions").hidden = false;
    $("#mbody").innerHTML = "";
    $("#mbody").scrollTop = 0;
  });
  $("#modal").addEventListener("keydown", (ev) => {
    if (ev.key !== "ArrowLeft" && ev.key !== "ArrowRight") return;
    if (ev.metaKey || ev.ctrlKey || ev.altKey || ev.shiftKey) return;
    // the account form shares this dialog; media and fields use the arrows themselves
    if ($("#modal .head-actions").hidden) return;
    if (ev.target.closest("input, textarea, select, video, audio")) return;
    ev.preventDefault();
    step(ev.key === "ArrowLeft" ? -1 : 1);
  });
}

// noPreview is the card shown for types the browser cannot render.
function noPreview(key, obj) {
  const box = el("div", "no-preview");
  box.append(icon(ICON.file));
  box.append(el("strong", null, "这个类型无法在浏览器里预览"));
  const bits = [base(key)];
  if (obj) bits.push(fmtSize(obj.size));
  box.append(el("div", "meta", bits.join(" · ")));
  // the header's icon buttons have no text, so the card names the two ways out
  const dl = el("a", "btn btn-primary");
  dl.href = rawUrl(key, true);
  dl.append(icon(ICON.download), "下载");
  const open = el("a", "btn btn-secondary");
  open.href = rawUrl(key);
  open.target = "_blank";
  open.rel = "noopener";
  open.append(icon(ICON.external), "新标签打开");
  const acts = el("div", "acts");
  acts.append(dl, open);
  box.append(acts);
  return box;
}
