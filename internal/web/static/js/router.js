// The location in the URL hash: #/acct/bucket/prefix.

import { state } from "./state.js";

// The current location lives in the URL hash, so refresh and back/forward work.
// A directory is written without its trailing slash (#/acct/bucket/a/b). A
// partial prefix from the search box ("many/shard_03") gets a trailing "?",
// otherwise a refresh would reopen it as the directory many/shard_03/. Keys can
// never produce a bare "?": encodeURIComponent escapes it inside a segment.
//
// A prefix with an empty segment ("/x/", "a//b/", or "/" itself) cannot be
// written that way: the empty segments would vanish and the link would open
// another folder. Such a prefix is spelled out whole, "#/acct/bucket?prefix=…".
export function hrefFor(acct, bucket, prefix = "") {
  const body = prefix.endsWith("/") ? prefix.slice(0, -1) : prefix;
  if (prefix !== "" && body.split("/").includes("")) {
    return "#/" + [acct, bucket].map(encodeURIComponent).join("/") + "?prefix=" + encodeURIComponent(prefix);
  }
  const parts = prefix.split("/").filter(Boolean);
  const partial = prefix !== "" && !prefix.endsWith("/");
  return "#/" + [acct, bucket, ...parts].map(encodeURIComponent).join("/") +
    (parts.length ? "" : "/") + (partial ? "?" : "");
}

export const stateHash = () => hrefFor(state.acct, state.bucket, state.prefix);

export function parseHash(hash = location.hash) {
  let raw = hash.replace(/^#\/?/, "");
  let exact = null;
  const at = raw.indexOf("?prefix=");
  try {
    if (at >= 0) {
      exact = decodeURIComponent(raw.slice(at + "?prefix=".length));
      raw = raw.slice(0, at);
    }
  } catch {
    return null; // a hand-edited hash with a broken %-escape
  }
  const partial = exact === null && raw.endsWith("?");
  if (partial) raw = raw.slice(0, -1);
  if (!raw) return null;
  let segs;
  try {
    segs = raw.split("/").filter(Boolean).map(decodeURIComponent);
  } catch {
    return null;
  }
  if (segs.length < 2) return null;
  const [acct, bucket, ...rest] = segs;
  if (exact !== null) return { acct, bucket, prefix: exact };
  const prefix = rest.length ? rest.join("/") + (partial ? "" : "/") : "";
  return { acct, bucket, prefix };
}
