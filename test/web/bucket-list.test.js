import { test } from "node:test";
import assert from "node:assert/strict";
import { isListDenied, resolveAccountBuckets } from "../../internal/web/static/js/bucket-list.js";

// the text handleBuckets sends back for scoped credentials, as seen on a real gateway
const DENIED = "operation error S3: ListBuckets, https response error StatusCode: 403, " +
  "api error AccessDenied: You are forbidden to oss:ListBuckets\n" +
  "the credentials are valid but not allowed to do this; check the account's permissions";

const httpErr = (msg, status) => Object.assign(new Error(msg), { status });

test("a successful bucket probe lists every returned bucket", () => {
  const view = resolveAccountBuckets(
    { default_bucket: "models" },
    ["models", "logs"],
  );

  assert.deepEqual(view, {
    buckets: ["models", "logs"],
    fallbackBucket: "",
    error: null,
  });
});

test("a default bucket missing from a successful probe is added as a fallback", () => {
  const view = resolveAccountBuckets(
    { default_bucket: "models" },
    ["logs"],
  );

  assert.deepEqual(view, {
    buckets: ["logs"],
    fallbackBucket: "models",
    error: null,
  });
});

test("ListBuckets denied falls back to the default bucket and hides the error", () => {
  const view = resolveAccountBuckets(
    { default_bucket: "models" },
    [],
    httpErr(DENIED, 403),
  );

  assert.deepEqual(view, {
    buckets: [],
    fallbackBucket: "models",
    error: null,
  });
});

test("ListBuckets denied is shown when there is no default bucket", () => {
  const denied = httpErr(DENIED, 403);
  const view = resolveAccountBuckets({ default_bucket: "" }, [], denied);

  assert.deepEqual(view, {
    buckets: [],
    fallbackBucket: "",
    error: denied,
  });
});

test("failures other than a denied listing are shown even with a default bucket", () => {
  const cases = [
    httpErr("api error SignatureDoesNotMatch: The request signature we calculated does not match", 403),
    httpErr("api error InvalidAccessKeyId: The access key Id you provided does not exist", 403),
    httpErr("dial tcp 10.0.0.1:80: connect: connection refused\ncannot reach the endpoint", 502),
  ];
  for (const err of cases) {
    const view = resolveAccountBuckets({ default_bucket: "models" }, [], err);
    assert.deepEqual(view, { buckets: [], fallbackBucket: "", error: err }, err.message);
  }
});

test("isListDenied recognises AccessDenied only", () => {
  assert.equal(isListDenied(httpErr(DENIED, 403)), true);
  assert.equal(isListDenied(httpErr("api error SignatureDoesNotMatch", 403)), false);
  assert.equal(isListDenied(null), false);
});
