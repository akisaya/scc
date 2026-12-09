package s3x

import (
	"context"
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
	"sync/atomic"
	"testing"
	"time"

	"github.com/akisaya/scc/internal/config"
)

// partServer is enough of S3 for multipart uploads and copies into bucket "b".
type partServer struct {
	mu        sync.Mutex
	objects   map[string]string
	types     map[string]string
	meta      map[string]map[string]string
	parts     map[int]string // the current upload's parts by number
	puts      int            // PutObject requests
	creates   []string       // Content-Type of each CreateMultipartUpload
	metaSent  []string       // x-amz-meta-color of each CreateMultipartUpload
	ranges    []string       // x-amz-copy-source-range of each UploadPartCopy
	ifMatch   []string       // x-amz-copy-source-if-match of each UploadPartCopy
	aborts    int
	completes int
	failPart  int           // part number answered with an error
	holdPart  int           // part number held until the client goes away
	onHold    func()        // called when holdPart arrives
	inFlight  atomic.Int32  // parts being received right now
	maxFlight atomic.Int32  // most parts received at once
	release   chan struct{} // when set, every part waits for it
}

func newPartServer(t *testing.T) (*partServer, *Client) {
	t.Helper()
	p := &partServer{objects: map[string]string{}, types: map[string]string{}, meta: map[string]map[string]string{}, parts: map[int]string{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key, ok := strings.CutPrefix(r.URL.Path, "/b/")
		if !ok {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			return
		}
		q := r.URL.Query()
		switch {
		case r.Method == http.MethodPost && q.Has("uploads"):
			p.mu.Lock()
			p.creates = append(p.creates, r.Header.Get("Content-Type"))
			p.metaSent = append(p.metaSent, r.Header.Get("X-Amz-Meta-Color"))
			p.parts = map[int]string{}
			p.mu.Unlock()
			fmt.Fprintf(w, `<InitiateMultipartUploadResult><Bucket>b</Bucket><Key>%s</Key><UploadId>u1</UploadId></InitiateMultipartUploadResult>`, key)
		case r.Method == http.MethodPut && q.Has("partNumber"):
			n, _ := strconv.Atoi(q.Get("partNumber"))
			now := p.inFlight.Add(1)
			defer p.inFlight.Add(-1)
			for {
				seen := p.maxFlight.Load()
				if now <= seen || p.maxFlight.CompareAndSwap(seen, now) {
					break
				}
			}
			if n == p.holdPart {
				io.Copy(io.Discard, r.Body)
				if p.onHold != nil {
					p.onHold()
				}
				<-r.Context().Done()
				return
			}
			if p.release != nil {
				<-p.release
			}
			if n == p.failPart {
				w.WriteHeader(http.StatusBadRequest)
				io.WriteString(w, `<Error><Code>InvalidArgument</Code><Message>bad part</Message></Error>`)
				return
			}
			var body string
			if src := r.Header.Get("X-Amz-Copy-Source"); src != "" {
				name, _ := url.PathUnescape(strings.TrimPrefix(src, "b/"))
				var first, last int
				fmt.Sscanf(r.Header.Get("X-Amz-Copy-Source-Range"), "bytes=%d-%d", &first, &last)
				p.mu.Lock()
				body = p.objects[name][first : last+1]
				p.ranges = append(p.ranges, r.Header.Get("X-Amz-Copy-Source-Range"))
				p.ifMatch = append(p.ifMatch, r.Header.Get("X-Amz-Copy-Source-If-Match"))
				p.mu.Unlock()
				fmt.Fprintf(w, `<CopyPartResult><ETag>"p%d"</ETag><LastModified>2026-01-01T00:00:00Z</LastModified></CopyPartResult>`, n)
			} else {
				b, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
				}
				body = string(b)
				w.Header().Set("ETag", fmt.Sprintf(`"p%d"`, n))
			}
			p.mu.Lock()
			p.parts[n] = body
			p.mu.Unlock()
		case r.Method == http.MethodPost && q.Has("uploadId"):
			var done struct {
				Parts []struct {
					PartNumber int
					ETag       string
				} `xml:"Part"`
			}
			if err := xml.NewDecoder(r.Body).Decode(&done); err != nil {
				t.Error(err)
			}
			p.mu.Lock()
			var whole strings.Builder
			for i, part := range done.Parts {
				if part.PartNumber != i+1 || part.ETag != fmt.Sprintf(`"p%d"`, i+1) {
					t.Errorf("completed part %d = %+v", i, part)
				}
				whole.WriteString(p.parts[part.PartNumber])
			}
			p.objects[key] = whole.String()
			p.completes++
			p.mu.Unlock()
			fmt.Fprintf(w, `<CompleteMultipartUploadResult><Bucket>b</Bucket><Key>%s</Key><ETag>"x-%d"</ETag></CompleteMultipartUploadResult>`, key, len(done.Parts))
		case r.Method == http.MethodDelete && q.Has("uploadId"):
			p.mu.Lock()
			p.aborts++
			p.mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPut:
			b, _ := io.ReadAll(r.Body)
			p.mu.Lock()
			p.puts++
			p.objects[key] = string(b)
			p.mu.Unlock()
			w.Header().Set("ETag", `"e"`)
		case r.Method == http.MethodHead:
			p.mu.Lock()
			body, ok := p.objects[key]
			if ok {
				w.Header().Set("Content-Length", strconv.Itoa(len(body)))
				w.Header().Set("ETag", `"src"`)
				w.Header().Set("Content-Type", p.types[key])
				for k, v := range p.meta[key] {
					w.Header().Set("X-Amz-Meta-"+k, v)
				}
			}
			p.mu.Unlock()
			if !ok {
				w.WriteHeader(http.StatusNotFound)
			}
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
	}))
	t.Cleanup(srv.Close)
	c, err := Open(config.Account{Name: "t", Endpoint: srv.URL, AccessKey: "k", SecretKey: "s", PathStyle: true})
	if err != nil {
		t.Fatal(err)
	}
	return p, c
}

// tinyParts makes a 10-byte file multipart, in 4-byte parts, 2 at a time.
func tinyParts(t *testing.T) {
	old := []int64{multipartThreshold, partSize, maxCopySize, copyPartSize}
	oldConcurrency := partConcurrency
	multipartThreshold, partSize, maxCopySize, copyPartSize, partConcurrency = 8, 4, 8, 4, 2
	t.Cleanup(func() {
		multipartThreshold, partSize, maxCopySize, copyPartSize = old[0], old[1], old[2], old[3]
		partConcurrency = oldConcurrency
	})
}

func writeTemp(t *testing.T, content string) *os.File {
	t.Helper()
	path := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

func TestPutFileInParts(t *testing.T) {
	tinyParts(t)
	p, c := newPartServer(t)
	const content = "0123456789"
	var sent atomic.Int64
	err := c.Put(context.Background(), "b", "k", writeTemp(t, content), int64(len(content)), "text/plain", func(n int64) { sent.Add(n) })
	if err != nil {
		t.Fatal(err)
	}
	if p.objects["k"] != content || p.completes != 1 || p.puts != 0 || len(p.parts) != 3 {
		t.Fatalf("object %q, %d completes, %d puts, %d parts; want %q in 3 parts", p.objects["k"], p.completes, p.puts, len(p.parts), content)
	}
	if p.creates[0] != "text/plain" {
		t.Errorf("Content-Type = %q", p.creates[0])
	}
	// Plain http makes the SDK read each part twice: once to sign it.
	if sent.Load() != int64(len(content)) {
		t.Errorf("progress = %d bytes, want %d", sent.Load(), len(content))
	}
	if p.maxFlight.Load() > 2 {
		t.Errorf("%d parts at once, want at most 2", p.maxFlight.Load())
	}
}

func TestPutSmallFileInOneRequest(t *testing.T) {
	tinyParts(t)
	p, c := newPartServer(t)
	if err := c.Put(context.Background(), "b", "k", writeTemp(t, "0123"), 4, "", nil); err != nil {
		t.Fatal(err)
	}
	if p.puts != 1 || len(p.creates) != 0 || p.objects["k"] != "0123" {
		t.Fatalf("%d puts, %d multipart uploads, object %q", p.puts, len(p.creates), p.objects["k"])
	}
}

func TestPutStreamInParts(t *testing.T) {
	tinyParts(t)
	p, c := newPartServer(t)
	const content = "abcdefghij"
	// io.MultiReader hides the reader's ReaderAt and Seeker, like a request body.
	body := io.MultiReader(strings.NewReader(content))
	if err := c.Put(context.Background(), "b", "k", body, -1, "", nil); err != nil {
		t.Fatal(err)
	}
	if p.objects["k"] != content || p.completes != 1 || len(p.parts) != 3 {
		t.Fatalf("object %q in %d parts, %d completes", p.objects["k"], len(p.parts), p.completes)
	}
}

func TestPutShortStreamInOneRequest(t *testing.T) {
	tinyParts(t)
	p, c := newPartServer(t)
	for _, content := range []string{"", "abc"} {
		if err := c.Put(context.Background(), "b", "k", io.MultiReader(strings.NewReader(content)), int64(len(content)), "", nil); err != nil {
			t.Fatal(err)
		}
		if p.objects["k"] != content || len(p.creates) != 0 {
			t.Fatalf("object %q, %d multipart uploads; want %q in one PutObject", p.objects["k"], len(p.creates), content)
		}
	}
}

// A stream is read one part at a time as slots free up, never further ahead.
func TestPutStreamHoldsFewParts(t *testing.T) {
	tinyParts(t)
	p, c := newPartServer(t)
	p.release = make(chan struct{})
	var read atomic.Int64
	body := &countReads{r: strings.NewReader(strings.Repeat("x", 40)), n: &read}
	done := make(chan error, 1)
	go func() { done <- c.Put(context.Background(), "b", "k", body, -1, "", nil) }()
	for p.inFlight.Load() < 2 {
		runtimeYield()
	}
	// Two parts are being sent and nothing frees a slot: the reader may hold
	// at most those two parts.
	if n := read.Load(); n > 8 {
		t.Errorf("read %d bytes ahead with 2 parts of 4 in flight", n)
	}
	close(p.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if len(p.objects["k"]) != 40 {
		t.Fatalf("object has %d bytes, want 40", len(p.objects["k"]))
	}
}

type countReads struct {
	r io.Reader
	n *atomic.Int64
}

func (c *countReads) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n.Add(int64(n))
	return n, err
}

func runtimeYield() { time.Sleep(time.Millisecond) }

func TestFailedPartAbortsTheUpload(t *testing.T) {
	tinyParts(t)
	p, c := newPartServer(t)
	p.failPart = 2
	err := c.Put(context.Background(), "b", "k", writeTemp(t, "0123456789"), 10, "", nil)
	if err == nil || !strings.Contains(err.Error(), "bad part") {
		t.Fatalf("err = %v, want the part's error", err)
	}
	if p.aborts != 1 || p.completes != 0 {
		t.Fatalf("%d aborts, %d completes; want the upload aborted", p.aborts, p.completes)
	}
	if _, ok := p.objects["k"]; ok {
		t.Error("a failed upload left an object")
	}
}

// Ctrl-C cancels the command's context; the abort still has to go out.
func TestCancelledUploadIsAborted(t *testing.T) {
	tinyParts(t)
	p, c := newPartServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	p.holdPart = 1
	p.onHold = cancel
	err := c.Put(ctx, "b", "k", writeTemp(t, "0123456789"), 10, "", nil)
	if err == nil || ctx.Err() == nil {
		t.Fatalf("err = %v, want the cancellation", err)
	}
	if p.aborts != 1 {
		t.Fatalf("%d aborts after cancelling, want 1", p.aborts)
	}
}

func TestLargeCopyGoesInRanges(t *testing.T) {
	tinyParts(t)
	p, c := newPartServer(t)
	const content = "0123456789"
	p.objects["src"], p.types["src"] = content, "image/png"
	p.meta["src"] = map[string]string{"Color": "blue"}
	if err := c.Copy(context.Background(), "b", "dst", Ref{Bucket: "b", Key: "src"}, int64(len(content))); err != nil {
		t.Fatal(err)
	}
	if p.objects["dst"] != content {
		t.Fatalf("copy = %q, want %q", p.objects["dst"], content)
	}
	sort.Strings(p.ranges)
	if want := []string{"bytes=0-3", "bytes=4-7", "bytes=8-9"}; strings.Join(p.ranges, " ") != strings.Join(want, " ") {
		t.Errorf("ranges = %q, want %q", p.ranges, want)
	}
	if p.creates[0] != "image/png" || p.metaSent[0] != "blue" {
		t.Errorf("new upload got type %q, color %q; want the source's", p.creates[0], p.metaSent[0])
	}
	for _, m := range p.ifMatch {
		if m != `"src"` {
			t.Errorf("range copied without pinning the source's ETag: %q", m)
		}
	}
}

func TestPartSizeGrowsForHugeObjects(t *testing.T) {
	const mib = 1 << 20
	if got := partSizeFor(100*mib, 16*mib); got != 16*mib {
		t.Errorf("100 MiB: part size %d, want 16 MiB", got)
	}
	if got := partSizeFor(-1, 16*mib); got != 16*mib {
		t.Errorf("unknown size: part size %d, want 16 MiB", got)
	}
	size := int64(1) << 40 // 1 TiB needs parts of about 105 MiB
	got := partSizeFor(size, 16*mib)
	if got%mib != 0 || (size+got-1)/got > maxParts {
		t.Errorf("1 TiB: part size %d gives %d parts", got, (size+got-1)/got)
	}
}
