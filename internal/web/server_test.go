package web

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/akisaya/scc/internal/config"
)

func TestRenderIndexEscapesVersion(t *testing.T) {
	const version = `v1.2.3"><script>alert(1)</script>`
	page, err := renderIndex(version)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(page, []byte(version)) {
		t.Fatal("version was inserted without escaping")
	}
	if bytes.Contains(page, []byte(versionPlaceholder)) {
		t.Fatal("version placeholder was not replaced")
	}
	const escaped = `v1.2.3&#34;&gt;&lt;script&gt;alert(1)&lt;/script&gt;`
	if !bytes.Contains(page, []byte("<title>scc "+escaped+"</title>")) {
		t.Fatal("title does not contain the escaped version")
	}
	if !bytes.Contains(page, []byte(">"+escaped+"</span>")) {
		t.Fatal("brand does not contain the escaped version")
	}
}

// fakeS3 is just enough of S3 for the web handlers: path-style bucket "b",
// ordered listings, HEAD, GET, PUT and multi-object delete.
type fakeS3 struct {
	mu          sync.Mutex
	objects     map[string]string
	types       map[string]string // Content-Type stored with an object
	denyHead    bool              // answer every HEAD with 403, as S3 does without ListBucket
	failDeletes map[string]bool   // keys DeleteObjects refuses
	deleted     []string
}

func newFakeS3(t *testing.T, keys ...string) (*fakeS3, *httptest.Server) {
	t.Helper()
	f := &fakeS3{objects: map[string]string{}, types: map[string]string{}, failDeletes: map[string]bool{}}
	for _, k := range keys {
		f.objects[k] = "data"
	}
	srv := httptest.NewServer(http.HandlerFunc(f.serve(t)))
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeS3) serve(t *testing.T) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		q := r.URL.Query()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/b" && q.Get("list-type") == "2":
			f.list(w, q)
		case r.Method == http.MethodPost && r.URL.Path == "/b" && q.Has("delete"):
			var req struct {
				Objects []struct{ Key string } `xml:"Object"`
			}
			if err := xml.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
			}
			var out strings.Builder
			out.WriteString("<DeleteResult>")
			for _, o := range req.Objects {
				if f.failDeletes[o.Key] {
					fmt.Fprintf(&out, "<Error><Key>%s</Key><Code>AccessDenied</Code><Message>denied</Message></Error>", o.Key)
					continue
				}
				delete(f.objects, o.Key)
				f.deleted = append(f.deleted, o.Key)
			}
			out.WriteString("</DeleteResult>")
			w.Header().Set("Content-Type", "application/xml")
			io.WriteString(w, out.String())
		case strings.HasPrefix(r.URL.Path, "/b/"):
			key := strings.TrimPrefix(r.URL.Path, "/b/")
			body, ok := f.objects[key]
			switch r.Method {
			case http.MethodHead:
				if f.denyHead {
					w.WriteHeader(http.StatusForbidden)
				} else if !ok {
					w.WriteHeader(http.StatusNotFound)
				} else {
					w.Header().Set("Content-Length", strconv.Itoa(len(body)))
				}
			case http.MethodGet:
				if !ok {
					w.WriteHeader(http.StatusNotFound)
					io.WriteString(w, "<Error><Code>NoSuchKey</Code></Error>")
					return
				}
				if ct := f.types[key]; ct != "" {
					w.Header().Set("Content-Type", ct)
				}
				io.WriteString(w, body)
			case http.MethodPut:
				if src := r.Header.Get("X-Amz-Copy-Source"); src != "" {
					name, _ := url.PathUnescape(strings.TrimPrefix(src, "b/"))
					f.objects[key] = f.objects[name]
					io.WriteString(w, `<CopyObjectResult><ETag>"e"</ETag></CopyObjectResult>`)
					return
				}
				b, _ := io.ReadAll(r.Body)
				f.objects[key] = string(b)
				f.types[key] = r.Header.Get("Content-Type")
			case http.MethodDelete:
				delete(f.objects, key)
				f.deleted = append(f.deleted, key)
				w.WriteHeader(http.StatusNoContent)
			}
		default:
			t.Errorf("unexpected S3 request %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusBadRequest)
		}
	}
}

func (f *fakeS3) list(w http.ResponseWriter, q url.Values) {
	prefix, delim := q.Get("prefix"), q.Get("delimiter")
	entries := map[string]bool{} // name -> is a common prefix
	for key := range f.objects {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		if rest := strings.TrimPrefix(key, prefix); delim == "/" && strings.Contains(rest, "/") {
			entries[prefix+rest[:strings.Index(rest, "/")+1]] = true
			continue
		}
		entries[key] = false
	}
	names := make([]string, 0, len(entries))
	for n := range entries {
		names = append(names, n)
	}
	sort.Strings(names)
	truncated := false
	if max, _ := strconv.Atoi(q.Get("max-keys")); max > 0 && len(names) > max {
		names, truncated = names[:max], true
	}
	var out strings.Builder
	fmt.Fprintf(&out, "<ListBucketResult><IsTruncated>%t</IsTruncated>", truncated)
	if truncated {
		fmt.Fprintf(&out, "<NextContinuationToken>%s</NextContinuationToken>", names[len(names)-1])
	}
	for _, n := range names {
		if entries[n] {
			fmt.Fprintf(&out, "<CommonPrefixes><Prefix>%s</Prefix></CommonPrefixes>", n)
		} else {
			fmt.Fprintf(&out, "<Contents><Key>%s</Key><Size>%d</Size><LastModified>2026-01-01T00:00:00Z</LastModified></Contents>", n, len(f.objects[n]))
		}
	}
	out.WriteString("</ListBucketResult>")
	w.Header().Set("Content-Type", "application/xml")
	io.WriteString(w, out.String())
}

// newTestServer serves the web handler for an account "a" on the fake S3.
func newTestServer(t *testing.T, endpoint, token string, extra ...config.Account) http.Handler {
	t.Helper()
	t.Setenv("SCC_CONFIG", filepath.Join(t.TempDir(), "config.yaml"))
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Upsert(config.Account{Name: "a", Endpoint: endpoint, AccessKey: "k", SecretKey: "s", PathStyle: true})
	for _, a := range extra {
		cfg.Upsert(a)
	}
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	cfg.Listen, cfg.Token = "127.0.0.1:8080", token
	h, err := newHandler(cfg, "test")
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func do(h http.Handler, method, target string, body io.Reader, header ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, body)
	r.Host = "127.0.0.1:8080"
	for i := 0; i+1 < len(header); i += 2 {
		if header[i] == "Host" {
			r.Host = header[i+1]
		} else {
			r.Header.Set(header[i], header[i+1])
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// Without a token, a page that rebinds its own name to 127.0.0.1 sends that
// name as Host; only names that cannot be rebound are served.
func TestHostCheckBlocksRebinding(t *testing.T) {
	_, s3 := newFakeS3(t)
	h := newTestServer(t, s3.URL, "")
	for host, want := range map[string]int{
		"127.0.0.1:8080":        200,
		"localhost:8080":        200,
		"LOCALHOST:8080":        200,
		"app.localhost:8080":    403, // not every browser resolves *.localhost itself
		"[::1]:8080":            200,
		"192.168.1.20:8080":     200,
		"evil.example:8080":     403,
		"127.0.0.1.nip.io:8080": 403,
		"":                      403,
	} {
		if got := do(h, "GET", "/api/accounts", nil, "Host", host).Code; got != want {
			t.Errorf("Host %q: status %d, want %d", host, got, want)
		}
	}
	// With a token the cookie and the bearer header already tie requests to
	// someone who knows the token, so other host names (a LAN name) work.
	h = newTestServer(t, s3.URL, "secret")
	if got := do(h, "GET", "/api/accounts", nil, "Host", "nas.lan:8080", "Authorization", "Bearer secret").Code; got != 200 {
		t.Errorf("token request for another host name: status %d, want 200", got)
	}
}

func TestIsLocal(t *testing.T) {
	for addr, want := range map[string]bool{
		"127.0.0.1:8080": true, "localhost:8080": true, "[::1]:8080": true,
		":8080": false, "0.0.0.0:8080": false, "192.168.1.2:8080": false, "nonsense": false,
	} {
		if got := isLocal(addr); got != want {
			t.Errorf("isLocal(%q) = %t, want %t", addr, got, want)
		}
	}
	if got := displayURL(":8080"); !strings.HasPrefix(got, "http://127.0.0.1:8080") {
		t.Errorf("displayURL(:8080) = %q", got)
	}
}

// Every object response is sandboxed except a PDF whose type parses cleanly.
func TestObjectResponsesAreSandboxed(t *testing.T) {
	for ct, want := range map[string]struct {
		sandbox bool
		sent    string
	}{
		"text/html":                  {true, "text/html"},
		"text/html; x":               {true, "application/octet-stream"},
		"application/x+xml":          {true, "application/x+xml"},
		"image/svg+xml":              {true, "image/svg+xml"},
		"image/png":                  {true, "image/png"},
		"application/pdf":            {false, "application/pdf"},
		"Application/PDF":            {false, "application/pdf"},
		"application/pdf; x":         {true, "application/octet-stream"},
		"application/pdf, text/html": {true, "application/octet-stream"},
		"":                           {true, ""},
	} {
		h := http.Header{}
		objectHeaders(h, ct)
		if got := h.Get("Content-Security-Policy") == "sandbox"; got != want.sandbox {
			t.Errorf("%q: sandbox = %t, want %t", ct, got, want.sandbox)
		}
		if got := h.Get("Content-Type"); got != want.sent {
			t.Errorf("%q: Content-Type sent as %q, want %q", ct, got, want.sent)
		}
	}

	f, s3 := newFakeS3(t, "report.pdf")
	f.types["report.pdf"] = "text/html; x"
	h := newTestServer(t, s3.URL, "")
	w := do(h, "GET", "/api/b/a/raw/b/report.pdf", nil)
	if w.Code != 200 || w.Header().Get("Content-Security-Policy") != "sandbox" {
		t.Errorf("GET report.pdf stored as %q: status %d, CSP %q", f.types["report.pdf"], w.Code, w.Header().Get("Content-Security-Policy"))
	}
}

// A key is sent as one escaped component; "a//b.txt" must reach S3 as itself
// instead of being cleaned (and redirected) to "a/b.txt".
func TestEscapedKeysReachS3Unchanged(t *testing.T) {
	f, s3 := newFakeS3(t, "a/b.txt")
	h := newTestServer(t, s3.URL, "")
	if w := do(h, "PUT", "/api/b/a/raw/b/a%2F%2Fb.txt", strings.NewReader("x")); w.Code != 204 {
		t.Fatalf("PUT status %d: %s", w.Code, w.Body)
	}
	if w := do(h, "DELETE", "/api/b/a/raw/b/a%2F%2Fb.txt", nil); w.Code != 204 {
		t.Fatalf("DELETE status %d: %s", w.Code, w.Body)
	}
	if strings.Join(f.deleted, ",") != "a//b.txt" {
		t.Errorf("deleted %q, want only a//b.txt", f.deleted)
	}
	if _, ok := f.objects["a/b.txt"]; !ok {
		t.Error("a/b.txt was touched")
	}
}

func TestRecursiveDeleteStaysInTheDirectory(t *testing.T) {
	f, s3 := newFakeS3(t, "docs/", "docs/a.txt", "docs/sub/b.txt", "docs-old/c.txt", "docs.txt")
	h := newTestServer(t, s3.URL, "")
	if w := do(h, "DELETE", "/api/b/a/raw/b/docs?recursive=1", nil); w.Code != 204 {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	var left []string
	for k := range f.objects {
		left = append(left, k)
	}
	sort.Strings(left)
	if strings.Join(left, ",") != "docs-old/c.txt,docs.txt" {
		t.Errorf("left %q, want docs-old/c.txt and docs.txt", left)
	}
}

func TestFolderDeleteReportsRefusedObjects(t *testing.T) {
	f, s3 := newFakeS3(t, "docs/a.txt", "docs/b.txt")
	f.failDeletes["docs/b.txt"] = true
	h := newTestServer(t, s3.URL, "")
	w := do(h, "DELETE", "/api/b/a/raw/b/docs/", nil)
	if w.Code < 400 || !strings.Contains(w.Body.String(), "docs/b.txt") {
		t.Errorf("status %d body %q, want an error naming docs/b.txt", w.Code, w.Body)
	}
}

// Without ListBucket, S3 answers HEAD on a missing key with 403. The overwrite
// check then lists instead of failing as a whole.
func TestStatSettlesForbiddenHeadByListing(t *testing.T) {
	f, s3 := newFakeS3(t, "x/old.txt")
	f.denyHead = true
	h := newTestServer(t, s3.URL, "")
	body := `{"bucket":"b","keys":["x/old.txt","x/new.txt"]}`
	w := do(h, "POST", "/api/b/a/stat", strings.NewReader(body), "Content-Type", "application/json")
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"existing":["x/old.txt"]}` {
		t.Errorf("stat = %d %s", w.Code, w.Body)
	}
}

func TestAccountsResolveEnv(t *testing.T) {
	_, s3 := newFakeS3(t)
	t.Setenv("SCC_TEST_BUCKET", "data")
	h := newTestServer(t, s3.URL, "",
		config.Account{Name: "e", Endpoint: s3.URL, AccessKey: "k", SecretKey: "s", DefaultBucket: "env:SCC_TEST_BUCKET"},
		config.Account{Name: "unset", Endpoint: s3.URL, AccessKey: "k", SecretKey: "s", DefaultBucket: "env:SCC_TEST_UNSET_VAR"})
	w := do(h, "GET", "/api/accounts", nil)
	got := w.Body.String()
	if !strings.Contains(got, `"name":"e","endpoint":"`+s3.URL+`","default_bucket":"data"`) {
		t.Errorf("accounts = %s, want e's default bucket resolved to data", got)
	}
	if strings.Contains(got, "env:") {
		t.Errorf("accounts = %s, still holds an env: reference", got)
	}
}

func TestTokenHandling(t *testing.T) {
	_, s3 := newFakeS3(t)
	h := newTestServer(t, s3.URL, "secret")

	w := do(h, "GET", "/api/accounts", nil)
	if w.Code != 401 || !strings.Contains(w.Body.String(), "?token=") {
		t.Errorf("no token: %d %q, want 401 that says how to pass it", w.Code, w.Body)
	}
	if do(h, "GET", "/api/accounts", nil, "Authorization", "secret").Code != 401 {
		t.Error("a bare token without Bearer was accepted")
	}

	w = do(h, "GET", "/?token=secret", nil)
	cookie := w.Header().Get("Set-Cookie")
	if w.Code != http.StatusSeeOther || !strings.Contains(cookie, "SameSite=Lax") || !strings.Contains(cookie, "Max-Age=") {
		t.Errorf("token login: %d, cookie %q", w.Code, cookie)
	}
	// A script passing ?token= to the API gets the answer, not a redirect.
	if w := do(h, "GET", "/api/accounts?token=secret", nil); w.Code != 200 {
		t.Errorf("API with ?token=: status %d", w.Code)
	}
	u, _ := url.Parse("/api/accounts?token=secret&x=1")
	if got := loggedURI(u); strings.Contains(got, "secret") {
		t.Errorf("logged URI %q shows the token", got)
	}
}

func TestAddAccountRejectsPathAsDefaultBucket(t *testing.T) {
	_, s3 := newFakeS3(t)
	h := newTestServer(t, s3.URL, "")
	body := `{"name":"n","access_key":"k","secret_key":"s","default_bucket":"minio://data"}`
	if w := do(h, "POST", "/api/accounts", strings.NewReader(body), "Content-Type", "application/json"); w.Code != 400 {
		t.Errorf("status %d, want 400", w.Code)
	}
}

func TestUIRefusesForeignFraming(t *testing.T) {
	_, s3 := newFakeS3(t)
	h := newTestServer(t, s3.URL, "")
	for _, path := range []string{"/", "/api/accounts"} {
		if got := do(h, "GET", path, nil).Header().Get("X-Frame-Options"); got != "SAMEORIGIN" {
			t.Errorf("GET %s: X-Frame-Options = %q, want SAMEORIGIN", path, got)
		}
	}
}

func TestListLimitIsCapped(t *testing.T) {
	keys := make([]string, 1200)
	for i := range keys {
		keys[i] = fmt.Sprintf("k%04d", i)
	}
	_, s3 := newFakeS3(t, keys...)
	h := newTestServer(t, s3.URL, "")
	w := do(h, "GET", "/api/b/a/objects/b?limit=5000", nil)
	if n := strings.Count(w.Body.String(), `"key":`); n != 1000 {
		t.Errorf("limit=5000 returned %d objects, want 1000", n)
	}
}

func TestLoggedURIRedactsOddTokens(t *testing.T) {
	for _, raw := range []string{"token=s3cr;et", "a=1&token=%zz-secret", "token=plain&x=2"} {
		u := &url.URL{Path: "/api/accounts", RawQuery: raw}
		if got := loggedURI(u); strings.Contains(got, "s3cr") || strings.Contains(got, "secret") || strings.Contains(got, "plain") {
			t.Errorf("loggedURI(%q) = %q, still shows the token", raw, got)
		}
	}
}

func TestCopyNeedsAnExistingSource(t *testing.T) {
	f, srv := newFakeS3(t, "a.txt")
	h := newTestServer(t, srv.URL, "")
	copyReq := func(from string) *httptest.ResponseRecorder {
		body := fmt.Sprintf(`{"from_bucket":"b","from_key":%q,"to_key":"c.txt"}`, from)
		return do(h, "POST", "/api/b/a/copy", strings.NewReader(body), "Content-Type", "application/json")
	}
	if w := copyReq("a.txt"); w.Code != http.StatusNoContent || f.objects["c.txt"] != "data" {
		t.Fatalf("copy = %d %q, object %q", w.Code, w.Body, f.objects["c.txt"])
	}
	delete(f.objects, "c.txt")
	if w := copyReq("missing.txt"); w.Code != http.StatusNotFound {
		t.Errorf("copy of a missing key = %d %q, want 404", w.Code, w.Body)
	}
	if _, ok := f.objects["c.txt"]; ok {
		t.Error("a missing source still produced a copy")
	}
}

// The request body goes straight to S3; it used to be spilled to a temp file.
func TestUploadIsNotWrittenToDisk(t *testing.T) {
	f, srv := newFakeS3(t)
	h := newTestServer(t, srv.URL, "")
	// A read-only TMPDIR makes any temp file fail the upload.
	tmp := t.TempDir()
	if err := os.Chmod(tmp, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(tmp, 0o700) })
	t.Setenv("TMPDIR", tmp)
	w := do(h, "PUT", "/api/b/a/raw/b/up.txt", io.MultiReader(strings.NewReader("hello")))
	if w.Code != http.StatusNoContent || f.objects["up.txt"] != "hello" {
		t.Fatalf("upload = %d %q, object %q", w.Code, w.Body, f.objects["up.txt"])
	}
}
