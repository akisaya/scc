package web

import (
	"context"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"io/fs"
	"log"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	smithyhttp "github.com/aws/smithy-go/transport/http"

	"github.com/akisaya/scc/internal/config"
	"github.com/akisaya/scc/internal/s3x"
)

//go:embed static
var static embed.FS

func Serve(cfg *config.Config, version string) error {
	handler, err := newHandler(cfg, version)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}
	fmt.Printf("scc web on %s\n", displayURL(cfg.Listen))
	if cfg.Token == "" && !isLocal(cfg.Listen) {
		fmt.Fprintln(os.Stderr, "warning: no token set and the listener is not local-only.")
		fmt.Fprintln(os.Stderr, "         anyone who can reach this port can use your S3 credentials.")
	}

	errCh := make(chan error, 1)
	go func() { errCh <- srv.ListenAndServe() }()
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	select {
	case err := <-errCh:
		return err
	case <-sig:
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		return srv.Shutdown(ctx)
	}
}

// newHandler builds the whole server: the routes behind the token check and,
// without a token, the Host check.
func newHandler(cfg *config.Config, version string) (http.Handler, error) {
	mux := http.NewServeMux()

	index, err := renderIndex(version)
	if err != nil {
		return nil, err
	}

	mux.HandleFunc("GET /api/accounts", handleAccounts)
	mux.HandleFunc("POST /api/accounts", handleAddAccount)
	mux.HandleFunc("GET /api/b/{acct}/buckets", handleBuckets)
	mux.HandleFunc("POST /api/b/{acct}/buckets", handleMkBucket)
	mux.HandleFunc("DELETE /api/b/{acct}/buckets/{bucket}", handleRmBucket)
	mux.HandleFunc("GET /api/b/{acct}/objects/{bucket}", handleList)
	mux.HandleFunc("GET /api/b/{acct}/raw/{bucket}/{key...}", handleGet)
	mux.HandleFunc("PUT /api/b/{acct}/raw/{bucket}/{key...}", handlePut)
	mux.HandleFunc("DELETE /api/b/{acct}/raw/{bucket}/{key...}", handleDelete)
	mux.HandleFunc("POST /api/b/{acct}/copy", handleCopy)
	mux.HandleFunc("POST /api/b/{acct}/stat", handleStat)

	sub, err := fs.Sub(static, "static")
	if err != nil {
		return nil, err
	}
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(sub)))
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(index)
	})

	handler := auth(cfg.Token, defaultHeaders(mux))
	if cfg.Token == "" {
		handler = checkHost(cfg.Listen, handler)
	}
	return logRequests(handler), nil
}

// displayURL is the address to print. A listener on every interface (":8080",
// "0.0.0.0:8080") is reachable on this machine through 127.0.0.1.
func displayURL(listen string) string {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return "http://" + listen
	}
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		return fmt.Sprintf("http://127.0.0.1:%s (listening on all interfaces)", port)
	}
	return "http://" + net.JoinHostPort(host, port)
}

// checkHost refuses requests whose Host header does not name this server.
// Without a token, the browser's same-origin rule is all that keeps another
// web page away from the API, and DNS rebinding gets around it: the page points
// its own host name at 127.0.0.1, so its requests become same-origin and carry
// that name as Host. IP literals and localhost cannot be rebound like that.
func checkHost(listen string, next http.Handler) http.Handler {
	listenHost, _, _ := net.SplitHostPort(listen)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !hostAllowed(r.Host, listenHost) {
			http.Error(w, fmt.Sprintf("scc web: refusing a request for host %q; open the address scc web printed, or set a token in the config to use other host names", r.Host), http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func hostAllowed(host, listenHost string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.ToLower(strings.TrimSuffix(strings.Trim(host, "[]"), "."))
	switch {
	case host == "":
		return false
	case net.ParseIP(host) != nil:
		return true
	case host == "localhost":
		// Not "*.localhost": not every browser resolves those names itself,
		// and one that asks DNS can be answered with a rebinding address.
		return true
	}
	return listenHost != "" && strings.EqualFold(host, strings.TrimSuffix(listenHost, "."))
}

const versionPlaceholder = "{{SCC_VERSION}}"

func renderIndex(version string) ([]byte, error) {
	page, err := static.ReadFile("static/index.html")
	if err != nil {
		return nil, err
	}
	if version == "" {
		version = "dev"
	}
	return []byte(strings.ReplaceAll(string(page), versionPlaceholder, html.EscapeString(version))), nil
}

// logRequests prints one line per API call, so a browser-side failure can be
// checked against what actually reached the server.
func logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			next.ServeHTTP(w, r)
			return
		}
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		log.Printf("%s %s %d %s", r.Method, loggedURI(r.URL), rec.status,
			time.Since(start).Round(time.Millisecond))
	})
}

// loggedURI is the request URI with the token, if any, taken out. The raw
// query is rewritten pair by pair: parsing it would drop a pair it rejects
// (one holding ';' or a bad escape) and so leave such a token in the log.
func loggedURI(u *url.URL) string {
	if u.RawQuery == "" {
		return u.RequestURI()
	}
	pairs := strings.Split(u.RawQuery, "&")
	for i, p := range pairs {
		if name, _, _ := strings.Cut(p, "="); name == "token" {
			pairs[i] = "token=REDACTED"
		}
	}
	redacted := *u
	redacted.RawQuery = strings.Join(pairs, "&")
	return redacted.RequestURI()
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// defaultHeaders keeps browsers from serving stale embedded assets after an
// upgrade, and stops one from second-guessing a Content-Type this server chose.
// No other site may frame the UI: inside a frame on a hostile page, a user can
// be steered into clicking delete and then confirming it (clickjacking). The
// UI's own PDF preview is a same-origin frame, which stays allowed.
func defaultHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		next.ServeHTTP(w, r)
	})
}

// objectHeaders sets the type of an object's response. Anyone who can write to
// the bucket chooses an object's type, so it is not a promise this origin made:
// a document type such as text/html, a "+xml" type, or a header that only a
// browser can make sense of ("text/html; x") would run script on this origin,
// where it can reach the API the UI uses. Every object response therefore gets
// the sandbox CSP, which keeps the markup rendering but gives it an opaque
// origin and no script. PDFs are the exception: browsers refuse to start their
// PDF viewer in a sandboxed document, and the viewer runs a PDF's own scripts
// apart from this origin. Their type is sent in its parsed form, so the browser
// reads exactly what was checked.
func objectHeaders(h http.Header, ct string) {
	if ct == "" {
		// Go sniffs the body for a type; the sandbox covers whatever it picks.
		h.Set("Content-Security-Policy", "sandbox")
		return
	}
	mediaType, params, err := mime.ParseMediaType(ct)
	if err != nil {
		h.Set("Content-Type", "application/octet-stream")
		h.Set("Content-Security-Policy", "sandbox")
		return
	}
	if formatted := mime.FormatMediaType(mediaType, params); formatted != "" {
		ct = formatted
	} else {
		ct = mediaType
	}
	h.Set("Content-Type", ct)
	if mediaType != "application/pdf" {
		h.Set("Content-Security-Policy", "sandbox")
	}
}

// isLocal reports whether addr only listens on the loopback interface. An empty
// host (":8080") listens on every interface.
func isLocal(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

const (
	tokenCookie = "scc_token"
	// tokenCookieAge keeps a browser signed in across restarts, so the token
	// is typed once per month rather than once per browser session.
	tokenCookieAge = 30 * 24 * 60 * 60
)

// auth accepts the token as a bearer header, a ?token= query param, or the cookie
// that the query param sets so the browser only sees the token once.
func auth(token string, next http.Handler) http.Handler {
	if token == "" {
		return next
	}
	match := func(v string) bool { return subtle.ConstantTimeCompare([]byte(v), []byte(token)) == 1 }
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if q := r.URL.Query().Get("token"); q != "" && match(q) {
			if strings.HasPrefix(r.URL.Path, "/api/") {
				// A script calling the API wants the answer, not the page.
				next.ServeHTTP(w, r)
				return
			}
			// Lax rather than Strict: a link to this page from another site
			// (a chat message, a bookmark manager) still arrives signed in.
			// Cross-site requests other than top-level navigation carry no
			// cookie either way, and navigation can only read.
			http.SetCookie(w, &http.Cookie{Name: tokenCookie, Value: token, Path: "/", MaxAge: tokenCookieAge, HttpOnly: true, SameSite: http.SameSiteLaxMode})
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		if c, err := r.Cookie(tokenCookie); err == nil && match(c.Value) {
			next.ServeHTTP(w, r)
			return
		}
		if v, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok && match(v) {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("WWW-Authenticate", `Bearer realm="scc"`)
		http.Error(w, "unauthorized: open this address once with ?token=<the token from the scc config file>, or send Authorization: Bearer <token>", http.StatusUnauthorized)
	})
}

// client resolves an account on every request, so accounts added by the CLI show up live.
func client(name string) (*s3x.Client, *config.Account, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, nil, err
	}
	a, err := cfg.Account(name)
	if err != nil {
		return nil, nil, err
	}
	c, err := s3x.Open(*a)
	return c, a, err
}

func handleAccounts(w http.ResponseWriter, r *http.Request) {
	cfg, err := config.Load()
	if err != nil {
		writeErr(w, err)
		return
	}
	type row struct {
		Name          string `json:"name"`
		Endpoint      string `json:"endpoint"`
		DefaultBucket string `json:"default_bucket"`
	}
	out := make([]row, 0, len(cfg.Accounts))
	for _, a := range cfg.Accounts {
		// env: references are resolved, as every other request resolves them;
		// the UI would otherwise open a bucket literally named "env:B". An
		// account whose variables are unset shows without a default bucket and
		// reports the missing variable when it is used.
		item := row{Name: a.Name, Endpoint: a.Endpoint}
		if resolved, err := cfg.Account(a.Name); err == nil {
			item.Endpoint, item.DefaultBucket = resolved.Endpoint, resolved.DefaultBucket
		}
		out = append(out, item)
	}
	writeJSON(w, out)
}

// handleAddAccount writes a new account to the config file. Credentials never
// come back out through the API.
func handleAddAccount(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name          string `json:"name"`
		Endpoint      string `json:"endpoint"`
		Region        string `json:"region"`
		AccessKey     string `json:"access_key"`
		SecretKey     string `json:"secret_key"`
		PathStyle     *bool  `json:"path_style"`
		DefaultBucket string `json:"default_bucket"`
		Replace       bool   `json:"replace"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if err := config.ValidName(body.Name); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if body.AccessKey == "" || body.SecretKey == "" {
		http.Error(w, "access_key and secret_key are required", http.StatusBadRequest)
		return
	}
	if b := strings.TrimSpace(body.DefaultBucket); !strings.HasPrefix(b, "env:") && strings.ContainsAny(b, ":/") {
		http.Error(w, fmt.Sprintf("default_bucket takes a bucket name, got %q", b), http.StatusBadRequest)
		return
	}
	cfg, err := config.Load()
	if err != nil {
		writeErr(w, err)
		return
	}
	if cfg.Exists(body.Name) && !body.Replace {
		http.Error(w, fmt.Sprintf("account %q already exists", body.Name), http.StatusConflict)
		return
	}

	region := body.Region
	if region == "" {
		region = "us-east-1"
	}
	endpoint := strings.TrimRight(strings.TrimSpace(body.Endpoint), "/")
	pathStyle := endpoint != ""
	if body.PathStyle != nil {
		pathStyle = *body.PathStyle
	}
	cfg.Upsert(config.Account{
		Name:          body.Name,
		Endpoint:      endpoint,
		Region:        region,
		AccessKey:     body.AccessKey,
		SecretKey:     body.SecretKey,
		PathStyle:     pathStyle,
		DefaultBucket: strings.TrimSpace(body.DefaultBucket),
	})
	if err := cfg.Save(); err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusCreated)
}

func handleBuckets(w http.ResponseWriter, r *http.Request) {
	c, _, err := client(r.PathValue("acct"))
	if err != nil {
		writeErr(w, err)
		return
	}
	names, err := c.Buckets(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, names)
}

func handleMkBucket(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name string `json:"name"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.Name == "" {
		http.Error(w, `expected {"name": "..."}`, http.StatusBadRequest)
		return
	}
	c, _, err := client(r.PathValue("acct"))
	if err != nil {
		writeErr(w, err)
		return
	}
	if err := c.MkBucket(r.Context(), body.Name); err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func handleRmBucket(w http.ResponseWriter, r *http.Request) {
	c, _, err := client(r.PathValue("acct"))
	if err != nil {
		writeErr(w, err)
		return
	}
	if err := c.RemoveBucket(r.Context(), r.PathValue("bucket")); err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func handleList(w http.ResponseWriter, r *http.Request) {
	c, _, err := client(r.PathValue("acct"))
	if err != nil {
		writeErr(w, err)
		return
	}
	bucket := r.PathValue("bucket")
	q := r.URL.Query()
	prefix := q.Get("prefix")
	recursive := q.Get("recursive") == "1"

	// One page at a time: the UI asks for the next page by handing back next_cursor.
	limit := int32(200)
	if v, err := strconv.Atoi(q.Get("limit")); err == nil && v > 0 {
		limit = int32(min(v, 1000)) // S3 returns at most 1000 keys a page anyway
	}
	l, err := c.ListPage(r.Context(), bucket, prefix, recursive, limit, q.Get("cursor"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, map[string]any{
		"prefix":      prefix,
		"prefixes":    l.Prefixes,
		"objects":     l.Objects,
		"truncated":   l.Truncated,
		"next_cursor": l.Cursor,
	})
}

func handleGet(w http.ResponseWriter, r *http.Request) {
	c, _, err := client(r.PathValue("acct"))
	if err != nil {
		writeErr(w, err)
		return
	}
	key := r.PathValue("key")
	if key == "" {
		http.Error(w, "missing key", 400)
		return
	}
	// Rebuild the Range header from the validated request value only.
	rng := r.Header.Get("Range")
	out, err := c.GetRange(r.Context(), r.PathValue("bucket"), key, rng)
	if err != nil {
		writeErr(w, err)
		return
	}
	defer out.Body.Close()

	h := w.Header()
	ct := aws.ToString(out.ContentType)
	if ct == "" || ct == "application/octet-stream" || ct == "binary/octet-stream" {
		if guess := mime.TypeByExtension(path.Ext(key)); guess != "" {
			ct = guess
		}
	}
	objectHeaders(h, ct)
	if out.ContentLength != nil {
		h.Set("Content-Length", strconv.FormatInt(*out.ContentLength, 10))
	}
	if out.ContentRange != nil {
		h.Set("Content-Range", *out.ContentRange)
	}
	if out.AcceptRanges != nil {
		h.Set("Accept-Ranges", *out.AcceptRanges)
	} else {
		h.Set("Accept-Ranges", "bytes")
	}
	disp := "inline"
	if r.URL.Query().Get("download") == "1" {
		disp = "attachment"
	}
	h.Set("Content-Disposition", fmt.Sprintf("%s; filename*=UTF-8''%s", disp, urlEscape(path.Base(key))))

	status := http.StatusOK
	if rng != "" && out.ContentRange != nil {
		status = http.StatusPartialContent
	}
	w.WriteHeader(status)
	io.Copy(w, out.Body)
}

func handlePut(w http.ResponseWriter, r *http.Request) {
	c, _, err := client(r.PathValue("acct"))
	if err != nil {
		writeErr(w, err)
		return
	}
	key := r.PathValue("key")
	if key == "" {
		http.Error(w, "missing key", 400)
		return
	}
	ct := r.Header.Get("Content-Type")
	if ct == "" || ct == "application/octet-stream" {
		ct = mime.TypeByExtension(path.Ext(key))
	}
	// The body goes on to S3 in parts as it arrives; nothing is written to disk.
	if err := c.Put(r.Context(), r.PathValue("bucket"), key, r.Body, r.ContentLength, ct, nil); err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func handleDelete(w http.ResponseWriter, r *http.Request) {
	c, _, err := client(r.PathValue("acct"))
	if err != nil {
		writeErr(w, err)
		return
	}
	bucket, key := r.PathValue("bucket"), r.PathValue("key")
	if key == "" {
		http.Error(w, "missing key", 400)
		return
	}
	if strings.HasSuffix(key, "/") || r.URL.Query().Get("recursive") == "1" {
		// A recursive delete removes the directory key/, never every key that
		// merely starts with the name: "docs" must not take "docs-old/" along.
		if !strings.HasSuffix(key, "/") {
			key += "/"
		}
		if _, err := c.DeletePrefix(r.Context(), bucket, key); err != nil {
			writeErr(w, err)
			return
		}
	} else if err := c.Delete(r.Context(), bucket, key); err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func handleCopy(w http.ResponseWriter, r *http.Request) {
	var body struct {
		FromBucket string `json:"from_bucket"`
		FromKey    string `json:"from_key"`
		ToBucket   string `json:"to_bucket"`
		ToKey      string `json:"to_key"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.FromKey == "" || body.ToKey == "" {
		http.Error(w, "expected {from_bucket, from_key, to_bucket, to_key}", http.StatusBadRequest)
		return
	}
	acct := r.PathValue("acct")
	c, _, err := client(acct)
	if err != nil {
		writeErr(w, err)
		return
	}
	if body.ToBucket == "" {
		body.ToBucket = body.FromBucket
	}
	// Objects over 5 GiB are copied in ranges, so the size is needed first.
	object, err := c.Lookup(r.Context(), body.FromBucket, body.FromKey)
	if err == nil && object.Key == "" {
		http.Error(w, fmt.Sprintf("%s does not exist", body.FromKey), http.StatusNotFound)
		return
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	src := s3x.Ref{Account: acct, Bucket: body.FromBucket, Key: body.FromKey}
	if err := c.Copy(r.Context(), body.ToBucket, body.ToKey, src, object.Size); err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleStat answers "which of these keys already exist" in one round trip.
// The UI only knows about the pages it has loaded, so it asks the server before
// an upload or a rename would silently overwrite something further down the list.
func handleStat(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Bucket string   `json:"bucket"`
		Keys   []string `json:"keys"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.Bucket == "" || len(body.Keys) == 0 {
		http.Error(w, "expected {bucket, keys}", http.StatusBadRequest)
		return
	}
	if len(body.Keys) > statLimit {
		http.Error(w, fmt.Sprintf("at most %d keys per request", statLimit), http.StatusBadRequest)
		return
	}
	c, _, err := client(r.PathValue("acct"))
	if err != nil {
		writeErr(w, err)
		return
	}
	// The checks run a few at a time: one after another, 200 of them against a
	// remote endpoint keep an upload waiting for tens of seconds.
	found := make([]bool, len(body.Keys))
	errs := make([]error, len(body.Keys))
	sem := make(chan struct{}, statWorkers)
	var wg sync.WaitGroup
	for i, key := range body.Keys {
		if key == "" {
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			// Without ListBucket permission S3 answers a HEAD for a missing key
			// with 403 rather than 404; Exists falls back to listing for that.
			found[i], errs[i] = c.Exists(r.Context(), body.Bucket, key)
		}()
	}
	wg.Wait()
	existing := make([]string, 0, len(body.Keys))
	for i, key := range body.Keys {
		if errs[i] != nil {
			writeErr(w, errs[i])
			return
		}
		if found[i] {
			existing = append(existing, key)
		}
	}
	writeJSON(w, map[string]any{"existing": existing})
}

const statWorkers = 8

// statLimit caps one stat call so a huge drag-and-drop cannot turn into an
// unbounded number of HEAD requests.
const statLimit = 200

// decodeJSON rejects anything that is not a JSON body, which also stops a
// cross-site form post from reaching a handler without a CORS preflight.
func decodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		http.Error(w, "expected Content-Type: application/json", http.StatusUnsupportedMediaType)
		return false
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(v); err != nil {
		http.Error(w, "invalid json: "+err.Error(), http.StatusBadRequest)
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, err error) {
	code := http.StatusBadGateway
	var re *smithyhttp.ResponseError
	if errors.As(err, &re) {
		if sc := re.HTTPStatusCode(); sc >= 400 && sc < 500 {
			code = sc
		}
	} else if strings.Contains(err.Error(), "not found") {
		code = http.StatusNotFound
	}
	msg := s3x.Describe(err)
	if h := s3x.Hint(err); h != "" {
		msg += "\n" + h
	}
	http.Error(w, msg, code)
}

// urlEscape keeps the Content-Disposition header RFC 5987-safe.
func urlEscape(s string) string {
	var b strings.Builder
	for _, c := range []byte(s) {
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || strings.ContainsRune("-._~", rune(c)) {
			b.WriteByte(c)
		} else {
			b.WriteString(fmt.Sprintf("%%%02X", c))
		}
	}
	return b.String()
}
