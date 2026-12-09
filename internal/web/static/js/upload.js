// Uploading from the button or by dropping files on the page.

import { $ } from "./dom.js";
import { state } from "./state.js";
import { base, dirOf } from "./format.js";
import { here, isHere, rawUrl } from "./api.js";
import { hideBar, showBar, flash } from "./toast.js";
import { askConfirm } from "./dialogs.js";
import { load } from "./browse.js";
import { existingKeys } from "./ops.js";

// Files go into the folder on screen. After Enter jumped to a partial prefix
// ("photos/2024-0") that is the folder the prefix sits in, not "photos/2024-0"
// glued to the file name.
const uploadDir = (prefix) => dirOf(prefix);

// note is appended to the final message; the drop handler uses it to say which
// folders it left out, since the one toast slot would otherwise overwrite it.
export async function uploadFiles(files, note = "") {
  if (!state.acct || !state.bucket || !files.length) return;
  const loc = here();
  const dir = uploadDir(loc.prefix);
  const uploadKey = (f) => dir + f.name;
  const targets = files.map(uploadKey);
  const loaded = targets.filter((k) => state.objectKeys.has(k));
  const unknown = targets.filter((k) => !state.objectKeys.has(k));
  // Every target is checked, 200 per request (the server's limit), so a big
  // drop cannot overwrite the files past the first 200 without asking.
  const remote = new Set();
  try {
    for (let i = 0; i < unknown.length; i += 200) {
      showBar(`检查同名文件 ${Math.min(i + 200, unknown.length)}/${unknown.length}`, (i / unknown.length) * 100);
      for (const k of await existingKeys(unknown.slice(i, i + 200), loc)) remote.add(k);
    }
    hideBar();
  } catch (e) {
    hideBar();
    // Going ahead silently would overwrite whatever the check could not see.
    const ask = `没能确认这些文件是否已存在（${e.message.split("\n")[0]}），继续上传可能覆盖同名文件。仍要上传？`;
    if (!(await askConfirm(ask, "仍然上传"))) return;
  }
  const dupes = [...new Set([...loaded, ...remote])].map((k) => base(k));
  if (dupes.length && !(await askConfirm(`${dupes.join("、")} 已存在，覆盖？`, "覆盖"))) return;

  const total = files.length;
  let done = 0;
  let cancelled = false;
  let cur = null;
  // the files that did go up must show in the list however the run ends.
  // title is the line naming the file; the server's text goes under it, so a
  // file called timeout.log is not mistaken for the cause of the failure.
  const halt = (msg, title) => {
    hideBar();
    flash(msg + note, true, title);
    if (done && isHere(loc)) load();
  };
  const stop = () => {
    cancelled = true;
    if (cur) cur.abort();
    halt(`已取消上传：完成 ${done}/${total}`);
  };
  const next = () => {
    if (cancelled) return;
    if (done >= total) {
      hideBar();
      flash(`已上传 ${total} 个文件` + note);
      if (isHere(loc)) load();
      return;
    }
    const file = files[done];
    const xhr = new XMLHttpRequest();
    cur = xhr;
    xhr.open("PUT", rawUrl(uploadKey(file), false, loc));
    xhr.upload.onprogress = (ev) => {
      if (cancelled || !ev.lengthComputable) return;
      const pct = ((done + ev.loaded / ev.total) / total) * 100;
      showBar(`上传 ${file.name} (${done + 1}/${total})`, pct, stop);
    };
    // The bar measures the bytes reaching scc. scc then stores the file and
    // sends it to S3 in one request, which for a large file takes a while.
    xhr.upload.onload = () => {
      if (cancelled) return;
      showBar(`${file.name} 已传到 scc，正在写入 S3… (${done + 1}/${total})`, ((done + 1) / total) * 100, stop);
    };
    xhr.onload = () => {
      if (cancelled) return;
      if (xhr.status >= 200 && xhr.status < 300) {
        done++;
        next();
      } else {
        halt(String(xhr.responseText || xhr.status), `上传失败 ${file.name}（已完成 ${done}/${total}）`);
      }
    };
    xhr.onerror = () => { if (!cancelled) halt("网络错误", `上传失败 ${file.name}（已完成 ${done}/${total}）`); };
    xhr.send(file);
  };
  showBar(`上传 ${files[0].name} (1/${total})`, 0, stop);
  next();
}

export function initUpload() {
  const dropzone = $("#dropzone");
  let dragDepth = 0;
  const dragFiles = (ev) => ev.dataTransfer && [...ev.dataTransfer.types].includes("Files");

  document.addEventListener("dragenter", (ev) => {
    if (!state.bucket || !dragFiles(ev)) return;
    ev.preventDefault();
    dragDepth++;
    $("#dzprefix").textContent = uploadDir(state.prefix) || `${state.acct}/${state.bucket}`;
    dropzone.hidden = false;
  });
  document.addEventListener("dragover", (ev) => {
    if (!dragFiles(ev)) return;
    ev.preventDefault();
  });
  document.addEventListener("dragleave", (ev) => {
    // depth counting, not a types check: some browsers drop dataTransfer.types on
    // the leave event, which would leave the overlay stuck on screen
    if (dragDepth === 0) return;
    dragDepth = Math.max(0, dragDepth - 1);
    if (dragDepth === 0) dropzone.hidden = true;
  });
  document.addEventListener("drop", (ev) => {
    ev.preventDefault();
    dragDepth = 0;
    dropzone.hidden = true;
    if (!dragFiles(ev) || !state.bucket) return;
    // A dropped folder arrives as one unreadable File; uploading it ended in a bare
    // 网络错误. Folders are left out and named instead.
    const items = [...ev.dataTransfer.items].filter((it) => it.kind === "file");
    const files = [];
    const folders = [];
    for (const it of items) {
      const entry = it.webkitGetAsEntry && it.webkitGetAsEntry();
      const f = it.getAsFile();
      if (entry && entry.isDirectory) folders.push(entry.name);
      else if (f) files.push(f);
    }
    const note = folders.length ? ` · 已跳过文件夹 ${folders.join("、")}（暂不支持上传文件夹）` : "";
    if (files.length) uploadFiles(files, note);
    else if (folders.length) flash(note.replace(/^ · /, ""), true);
  });
}
