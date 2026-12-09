#!/bin/bash
# Web API end-to-end test. Needs any S3-compatible endpoint; defaults to a local moto/minio.
#   SCC_TEST_ENDPOINT=http://127.0.0.1:9000 ./test/e2e-web.sh
set -u
cd "$(dirname "$0")/.."
ENDPOINT=${SCC_TEST_ENDPOINT:-http://127.0.0.1:19000}
BIN=$(mktemp -d)/scc
T=$(mktemp -d)
PORT=$((18000 + RANDOM % 1000))
BASE=http://127.0.0.1:$PORT
B=web$RANDOM
export SCC_CONFIG="$T/config.yaml"
SRV=
trap 'kill $SRV 2>/dev/null; rm -rf "$T" "$(dirname "$BIN")"' EXIT

go build -ldflags="-X main.version=v0.0.0-e2e" -o "$BIN" . || exit 1
if ! curl -s -o /dev/null --max-time 3 "$ENDPOINT"; then
  echo "no S3 endpoint at $ENDPOINT (start moto/minio or set SCC_TEST_ENDPOINT)" >&2
  exit 1
fi
fail=0
check() { if [ "$2" = "$3" ]; then echo "ok   $1"; else echo "FAIL $1: expected [$2] got [$3]"; fail=$((fail+1)); fi; }
code() { curl -s -o /dev/null -w '%{http_code}' "$@"; }
post_json() { # url, json-file, method
  curl -s -o /dev/null -w '%{http_code}' -X "${3:-POST}" -H 'Content-Type: application/json' --data @"$2" "$1"
}

AK=${SCC_TEST_KEY:-testkey}
SK=${SCC_TEST_SECRET:-testsecret123}
"$BIN" account add local -endpoint "$ENDPOINT" -access-key "$AK" -secret-key "$SK" >/dev/null
"$BIN" web -addr "127.0.0.1:$PORT" > "$T/web.log" 2>&1 &
SRV=$!
for _ in $(seq 1 40); do code "$BASE/api/accounts" >/dev/null 2>&1 && break; sleep 0.25; done

printf '{"name":"%s"}' "$B" > "$T/bucket.json"
printf '{"name":"added","replace":true,"endpoint":"%s","access_key":"k","secret_key":"topsecret"}' "$ENDPOINT" > "$T/acct-replace.json"
printf '{"name":"bad name","access_key":"k","secret_key":"s"}' > "$T/acct-bad.json"
printf '{"name":"nokeys"}' > "$T/acct-nokeys.json"
printf '{"from_bucket":"%s","from_key":"docs/hello.txt","to_key":"docs/renamed.txt"}' "$B" > "$T/copy.json"

check "index served" "1" "$(curl -s "$BASE/" | grep -c 'id="rows"')"
check "index shows build version" "1" "$(curl -s "$BASE/" | grep -c '>v0.0.0-e2e</span>')"
check "index loads main.js as a module" "1" "$(curl -s "$BASE/" | grep -c 'type="module" src="/static/js/main.js"')"
check "main.js served" "200" "$(code "$BASE/static/js/main.js")"
check "modules served as javascript" "1" "$(curl -s -o /dev/null -w '%{content_type}' "$BASE/static/js/state.js" | grep -c javascript)"
check "theme bootstrap served" "200" "$(code "$BASE/static/theme.js")"
check "accounts listed" "1" "$(curl -s "$BASE/api/accounts" | grep -c '"name":"local"')"

# adding an account from the web UI
printf '{"name":"added","endpoint":"%s","access_key":"k","secret_key":"topsecret","default_bucket":"%s"}' "$ENDPOINT" "$B" > "$T/acct.json"
check "add account" "201" "$(post_json "$BASE/api/accounts" "$T/acct.json")"
check "account listed" "1" "$(curl -s "$BASE/api/accounts" | grep -c '"name":"added"')"
check "secret never returned" "0" "$(curl -s "$BASE/api/accounts" | grep -c 'topsecret')"
check "duplicate account rejected" "409" "$(post_json "$BASE/api/accounts" "$T/acct.json")"
check "replace account" "201" "$(post_json "$BASE/api/accounts" "$T/acct-replace.json")"
check "invalid account name" "400" "$(post_json "$BASE/api/accounts" "$T/acct-bad.json")"
check "missing keys" "400" "$(post_json "$BASE/api/accounts" "$T/acct-nokeys.json")"
check "form post rejected" "415" "$(code -X POST -d 'name=x' "$BASE/api/accounts")"
check "create bucket" "204" "$(post_json "$BASE/api/b/local/buckets" "$T/bucket.json")"
check "buckets listed" "1" "$(curl -s "$BASE/api/b/local/buckets" | grep -c "\"$B\"")"

check "upload" "204" "$(printf 'hello web' | code -X PUT --data-binary @- -H 'Content-Type: text/plain' "$BASE/api/b/local/raw/$B/docs/hello.txt")"
check "list shows object" "1" "$(curl -s "$BASE/api/b/local/objects/$B?prefix=docs/" | grep -c '"key":"docs/hello.txt"')"
check "prefix equal to a key returns it" "1" "$(curl -s "$BASE/api/b/local/objects/$B?prefix=docs/hello.txt" | grep -c '"key":"docs/hello.txt"')"
check "partial key prefix matches" "1" "$(curl -s "$BASE/api/b/local/objects/$B?prefix=docs/hell" | grep -c '"key":"docs/hello.txt"')"

# stat answers "which of these keys already exist", used before an overwrite
printf '{"bucket":"%s","keys":["docs/hello.txt","docs/nope.txt"]}' "$B" > "$T/stat.json"
stat_body=$(curl -s -X POST -H 'Content-Type: application/json' --data @"$T/stat.json" "$BASE/api/b/local/stat")
check "stat finds existing key" "1" "$(printf '%s' "$stat_body" | grep -c 'docs/hello.txt')"
check "stat omits missing key" "0" "$(printf '%s' "$stat_body" | grep -c 'nope.txt')"
check "stat requires json" "415" "$(code -X POST -d 'x' "$BASE/api/b/local/stat")"
check "stat rejects empty keys" "400" "$(code -X POST -H 'Content-Type: application/json' -d '{"bucket":"x","keys":[]}' "$BASE/api/b/local/stat")"

# listing is paginated: one page at a time, with a cursor for the rest
for n in 1 2 3; do
  curl -s -o /dev/null -X PUT --data-binary "p$n" "$BASE/api/b/local/raw/$B/pag/$n.txt"
done
p1=$(curl -s "$BASE/api/b/local/objects/$B?prefix=pag/&limit=2")
check "page size is honoured" "2" "$(printf '%s' "$p1" | grep -o '"key":"' | wc -l | tr -d ' ')"
cur=$(printf '%s' "$p1" | python3 -c 'import json,sys; print(json.load(sys.stdin)["next_cursor"])')
check "page 1 returns a cursor" "yes" "$([ -n "$cur" ] && echo yes || echo no)"
check "page 2 returns the rest" "1" "$(curl -s "$BASE/api/b/local/objects/$B?prefix=pag/&limit=2&cursor=$cur" | grep -o '"key":"' | wc -l | tr -d ' ')"
check "last page has no cursor" "1" "$(curl -s "$BASE/api/b/local/objects/$B?prefix=pag/&limit=2&cursor=$cur" | grep -c '"next_cursor":""')"
check "preview body" "hello web" "$(curl -s "$BASE/api/b/local/raw/$B/docs/hello.txt")"
check "preview content-type" "text/plain" "$(curl -s -o /dev/null -w '%{content_type}' "$BASE/api/b/local/raw/$B/docs/hello.txt" | cut -d';' -f1)"
check "range request" "206" "$(code -H 'Range: bytes=0-4' "$BASE/api/b/local/raw/$B/docs/hello.txt")"
check "download disposition" "1" "$(curl -s -D- -o /dev/null "$BASE/api/b/local/raw/$B/docs/hello.txt?download=1" | grep -ci 'content-disposition: attachment')"

# an object's Content-Type is not a promise this server made: a document that can
# run script gets a sandbox, and no response lets the browser re-type it
curl -s -o /dev/null -X PUT -H 'Content-Type: text/html' --data-binary '<script>1</script>' "$BASE/api/b/local/raw/$B/docs/evil.html"
check "html preview is sandboxed" "1" "$(curl -s -D- -o /dev/null "$BASE/api/b/local/raw/$B/docs/evil.html" | grep -ci '^content-security-policy: sandbox')"
# every object is sandboxed except a well-formed PDF, which browsers only show
# outside a sandbox; a type a browser reads as HTML but Go cannot parse is too
curl -s -o /dev/null -X PUT -H 'Content-Type: text/html; x' --data-binary '<script>1</script>' "$BASE/api/b/local/raw/$B/docs/evil.pdf"
check "odd html type is sandboxed" "1" "$(curl -s -D- -o /dev/null "$BASE/api/b/local/raw/$B/docs/evil.pdf" | grep -ci '^content-security-policy: sandbox')"
curl -s -o /dev/null -X PUT -H 'Content-Type: application/pdf' --data-binary '%PDF-1.4' "$BASE/api/b/local/raw/$B/docs/real.pdf"
check "pdf preview is not sandboxed" "0" "$(curl -s -D- -o /dev/null "$BASE/api/b/local/raw/$B/docs/real.pdf" | grep -ci '^content-security-policy')"
check "plain text preview is sandboxed" "1" "$(curl -s -D- -o /dev/null "$BASE/api/b/local/raw/$B/docs/hello.txt" | grep -ci '^content-security-policy: sandbox')"
check "foreign host is refused" "403" "$(code -H 'Host: evil.example' "$BASE/api/accounts")"
curl -s -o /dev/null -X PUT --data-binary 'x' "$BASE/api/b/local/raw/$B/docs/a%2F%2Fb.txt"
check "encoded key keeps its double slash" "1" "$(curl -s "$BASE/api/b/local/objects/$B?prefix=docs/a/&recursive=1&limit=10" | grep -c '"docs/a//b.txt"')"
check "no type sniffing" "1" "$(curl -s -D- -o /dev/null "$BASE/api/b/local/raw/$B/docs/hello.txt" | grep -ci '^x-content-type-options: nosniff')"

check "new folder" "204" "$(code -X PUT --data-binary '' "$BASE/api/b/local/raw/$B/sub/")"
check "folder listed as prefix" "1" "$(curl -s "$BASE/api/b/local/objects/$B" | grep -c '"sub/"')"

check "copy/rename" "204" "$(post_json "$BASE/api/b/local/copy" "$T/copy.json")"
check "renamed readable" "hello web" "$(curl -s "$BASE/api/b/local/raw/$B/docs/renamed.txt")"

check "delete object" "204" "$(code -X DELETE "$BASE/api/b/local/raw/$B/docs/renamed.txt")"
check "delete prefix" "204" "$(code -X DELETE "$BASE/api/b/local/raw/$B/docs/?recursive=1")"
check "prefix gone" "0" "$(curl -s "$BASE/api/b/local/objects/$B?prefix=docs/" | grep -c '"key":"')"

check "non-empty bucket is 409" "409" "$(code -X DELETE "$BASE/api/b/local/buckets/$B")"
code -X DELETE "$BASE/api/b/local/raw/$B/sub/?recursive=1" >/dev/null
code -X DELETE "$BASE/api/b/local/raw/$B/pag/?recursive=1" >/dev/null
check "delete bucket" "204" "$(code -X DELETE "$BASE/api/b/local/buckets/$B")"
check "missing object is 404" "404" "$(code "$BASE/api/b/local/raw/$B/nope.txt")"

kill $SRV 2>/dev/null; wait $SRV 2>/dev/null

# token auth
sed -i.bak 's/^token: .*/token: seekrit/' "$SCC_CONFIG"
"$BIN" web -addr "127.0.0.1:$PORT" > "$T/web2.log" 2>&1 &
SRV=$!
for _ in $(seq 1 40); do code "$BASE/" >/dev/null 2>&1 && break; sleep 0.25; done
check "token required" "401" "$(code "$BASE/api/accounts")"
check "token query accepted" "303" "$(code "$BASE/?token=seekrit")"
check "wrong token rejected" "401" "$(code -H 'Authorization: Bearer nope' "$BASE/api/accounts")"
check "bearer accepted" "200" "$(code -H 'Authorization: Bearer seekrit' "$BASE/api/accounts")"

echo "---"
[ "$fail" -eq 0 ] && echo "ALL PASS" || echo "$fail FAILED"
[ "$fail" -eq 0 ]
