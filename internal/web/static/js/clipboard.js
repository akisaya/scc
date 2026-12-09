// Copying an object's location to the clipboard.
//
// navigator.clipboard only exists in a secure context: 127.0.0.1 and
// localhost count, but `scc web -addr 0.0.0.0:8080` with a token is served
// over plain http and is not one, so the older selection copy is kept as a
// fallback. It is also what Safari and Firefox need when the async API is
// denied by the user's permission settings.

import { state } from "./state.js";
import { s3Uri } from "./format.js";
import { flash } from "./toast.js";

async function copyText(text) {
  if (window.isSecureContext && navigator.clipboard) {
    try {
      await navigator.clipboard.writeText(text);
      return true;
    } catch {
      // fall through to the selection copy
    }
  }
  const area = document.createElement("textarea");
  area.value = text;
  area.readOnly = true;
  // off-screen rather than display:none, which cannot be selected
  area.style.position = "fixed";
  area.style.top = "0";
  area.style.left = "-9999px";
  document.body.append(area);
  area.select();
  let ok = false;
  try {
    ok = document.execCommand("copy");
  } catch {
    ok = false;
  }
  area.remove();
  return ok;
}

// copyUri copies the account-qualified path, acct://bucket/key, because that is
// the form every scc command accepts; a directory keeps its trailing slash.
export async function copyUri(key, loc = state) {
  const uri = s3Uri(loc.acct, loc.bucket, key);
  if (await copyText(uri)) {
    flash(`已复制 ${uri}`);
    return;
  }
  flash(`浏览器不允许访问剪贴板；路径是 ${uri}`, true);
}
