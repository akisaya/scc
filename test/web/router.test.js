import { test, beforeEach } from "node:test";
import assert from "node:assert/strict";
import { state } from "../../internal/web/static/js/state.js";
import { hrefFor, stateHash, parseHash } from "../../internal/web/static/js/router.js";

beforeEach(() => {
  globalThis.location = { hash: "" };
});

const at = (prefix) => Object.assign(state, { acct: "mock", bucket: "models", prefix });

test("every prefix survives a trip through the hash", () => {
  for (const p of ["", "a/", "a/b/", "many/shard_03", "x", "a b/中文/", "q?x/"]) {
    at(p);
    location.hash = stateHash();
    assert.deepEqual(parseHash(), { acct: "mock", bucket: "models", prefix: p }, location.hash);
  }
});

test("a partial prefix is marked, a directory is not", () => {
  at("a/b/");
  assert.equal(stateHash(), "#/mock/models/a/b");
  at("many/shard_03");
  assert.equal(stateHash(), "#/mock/models/many/shard_03?");
  at("");
  assert.equal(stateHash(), "#/mock/models/");
});

test("hrefFor builds the same hash the current location would", () => {
  assert.equal(hrefFor("a b", "bk", "x/中/"), "#/a%20b/bk/x/%E4%B8%AD");
  assert.equal(hrefFor("a", "bk"), "#/a/bk/");
  assert.equal(hrefFor("a", "bk", "pre"), "#/a/bk/pre?");
});

test("links written before the partial marker still open a directory", () => {
  location.hash = "#/mock/models/a/b";
  assert.equal(parseHash().prefix, "a/b/");
});

test("a hash that is not a location parses to null", () => {
  for (const h of ["", "#", "#/", "#/mock", "#/mock/models/%E0"]) {
    location.hash = h;
    assert.equal(parseHash(), null, h);
  }
});

test("prefixes with empty segments survive the hash too", () => {
  for (const p of ["/", "/x/", "a//b/", "a//b", "//", "/x", "a/b//"]) {
    at(p);
    location.hash = stateHash();
    assert.deepEqual(parseHash(), { acct: "mock", bucket: "models", prefix: p }, location.hash);
  }
  at("/x/");
  assert.equal(stateHash(), "#/mock/models?prefix=%2Fx%2F");
  // ordinary folders keep the readable form
  at("a/b/");
  assert.equal(stateHash(), "#/mock/models/a/b");
});
