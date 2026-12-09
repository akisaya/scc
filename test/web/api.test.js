import { test } from "node:test";
import assert from "node:assert/strict";
import { state } from "../../internal/web/static/js/state.js";
import { encKey, here, isHere, rawUrl } from "../../internal/web/static/js/api.js";

test("a key is one encoded path component, slashes included", () => {
  // Raw slashes would let the server clean "a//b" or "a/./b" into another key.
  assert.equal(encKey("a//b.txt"), "a%2F%2Fb.txt");
  assert.equal(encKey("/x/./y"), "%2Fx%2F.%2Fy");
  assert.equal(encKey("docs/a b+c?.txt"), "docs%2Fa%20b%2Bc%3F.txt");
});

test("rawUrl targets the location it is given, not the current one", () => {
  Object.assign(state, { acct: "now", bucket: "prod", prefix: "" });
  const loc = { acct: "then", bucket: "backup", prefix: "x/" };
  assert.equal(rawUrl("x/a.txt", false, loc), "/api/b/then/raw/backup/x%2Fa.txt");
  assert.equal(rawUrl("x/a.txt", true), "/api/b/now/raw/prod/x%2Fa.txt?download=1");
});

test("here copies the location, so later navigation does not move it", () => {
  Object.assign(state, { acct: "a", bucket: "b", prefix: "p/" });
  const loc = here();
  Object.assign(state, { acct: "c", bucket: "d", prefix: "" });
  assert.deepEqual(loc, { acct: "a", bucket: "b", prefix: "p/" });
});

test("isHere tells whether the user is still where an operation started", () => {
  Object.assign(state, { acct: "a", bucket: "b", prefix: "p/" });
  const loc = here();
  assert.equal(isHere(loc), true);
  state.prefix = "q/";
  assert.equal(isHere(loc), false);
});
