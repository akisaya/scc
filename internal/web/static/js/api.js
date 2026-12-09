// fetch wrapper and the /raw URL builder.

import { state } from "./state.js";

export async function api(path, opts = {}) {
  let res;
  try {
    res = await fetch(path, opts);
  } catch {
    // the browser only says "Failed to fetch" for connection-level failures
    throw new Error("连不上 scc web：终端里的服务可能已经停止或重启。确认它还在运行，然后刷新页面重试。");
  }
  if (!res.ok) {
    const msg = (await res.text()).trim() || res.statusText;
    const err = new Error(msg);
    err.status = res.status;
    throw err;
  }
  const ct = res.headers.get("content-type") || "";
  return ct.includes("json") ? res.json() : res.text();
}

// here is the current location, copied. An operation that outlives a click
// (an upload, a batch delete, a rename) takes it when it starts, so moving to
// another bucket or folder meanwhile cannot send the rest of it there.
export const here = () => ({ acct: state.acct, bucket: state.bucket, prefix: state.prefix });

// isHere reports whether loc is still the location on screen. An operation
// that finishes elsewhere must not reload the folder the user moved on to: that
// would drop their selection and every page after the first.
export const isHere = (loc) =>
  loc.acct === state.acct && loc.bucket === state.bucket && loc.prefix === state.prefix;

// The whole key is one encoded component, slashes included. Left raw, "a//b",
// "a/./b" or a leading "/" form a path the server cleans up and redirects to a
// different key, and fetch follows that redirect with the same DELETE or PUT.
export const encKey = (k) => encodeURIComponent(k);

export const rawUrl = (key, download, loc = state) =>
  `/api/b/${encodeURIComponent(loc.acct)}/raw/${encodeURIComponent(loc.bucket)}/${encKey(key)}` +
  (download ? "?download=1" : "");
