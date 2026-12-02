// Decide what the sidebar can show from an account's bucket probe.

// isListDenied reports whether a failed probe only means the credentials may not
// call ListBuckets. A 403 alone is not enough: a wrong secret key
// (SignatureDoesNotMatch) and an unknown access key are 403s too, and with those
// the default bucket cannot be opened either.
export function isListDenied(err) {
  return String(err?.message ?? err).toLowerCase().includes("accessdenied");
}

// resolveAccountBuckets keeps a scoped account usable when ListBuckets is
// forbidden: its configured default bucket is shown instead of the error. Any
// other failure (endpoint unreachable, bad keys) is still shown, since the
// default bucket would fail the same way.
export function resolveAccountBuckets(account, listed = [], probeError = null) {
  const buckets = !probeError && Array.isArray(listed) ? [...listed] : [];
  const def = account?.default_bucket || "";
  const usable = !probeError || isListDenied(probeError);
  const fallbackBucket = usable && def && !buckets.includes(def) ? def : "";

  return {
    buckets,
    fallbackBucket,
    error: probeError && !fallbackBucket ? probeError : null,
  };
}
