package s3x

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/akisaya/scc/internal/config"
)

// listServer answers ListObjectsV2 with one page of keys per call, truncated while
// pages remain, so both the capped and the paginated paths can be exercised.
func listServer(t *testing.T, keys []string) *httptest.Server {
	t.Helper()
	var call atomic.Int32
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("list-type") != "2" {
			t.Errorf("unexpected request %s", r.URL)
		}
		n := int(call.Add(1))
		page, total := keys[:1], len(keys)
		if n > 1 {
			page = keys[1:]
		}
		truncated := "true"
		if n > 1 || len(keys) == 1 {
			truncated = "false"
		}
		w.Header().Set("Content-Type", "application/xml")
		fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?>
<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">
<Name>b</Name><Prefix></Prefix><KeyCount>%d</KeyCount><MaxKeys>1000</MaxKeys>
<IsTruncated>%s</IsTruncated>`, total, truncated)
		for _, k := range page {
			fmt.Fprintf(w, `<Contents><Key>%s</Key><Size>1</Size>
<LastModified>2026-01-01T00:00:00.000Z</LastModified><ETag>"e"</ETag></Contents>`, k)
		}
		if truncated == "true" {
			io.WriteString(w, `<NextContinuationToken>tok</NextContinuationToken>`)
		}
		io.WriteString(w, `</ListBucketResult>`)
	}))
}

// S3 returns at most 1000 keys a page whatever MaxKeys asks for, so a capped
// listing keeps paging until it has the entries it was asked for.
func TestListCappedFollowsShortPages(t *testing.T) {
	srv := listServer(t, []string{"a.txt", "b.txt", "c.txt"})
	defer srv.Close()

	c, err := Open(config.Account{Name: "t", Endpoint: srv.URL, AccessKey: "k", SecretKey: "s", PathStyle: true})
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.List(context.Background(), "b", "", false, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Objects) != 3 || got.Truncated {
		t.Fatalf("capped list = %d objects, truncated=%t; want 3, false", len(got.Objects), got.Truncated)
	}
}

func TestListCappedStopsAtTheLimit(t *testing.T) {
	srv := listServer(t, []string{"a.txt", "b.txt", "c.txt"})
	defer srv.Close()

	c, err := Open(config.Account{Name: "t", Endpoint: srv.URL, AccessKey: "k", SecretKey: "s", PathStyle: true})
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.List(context.Background(), "b", "", false, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Objects) != 1 || !got.Truncated || got.Cursor != "tok" {
		t.Fatalf("capped list = %d objects, truncated=%t, cursor %q; want 1, true, tok", len(got.Objects), got.Truncated, got.Cursor)
	}
}

func TestListUncappedFollowsPages(t *testing.T) {
	srv := listServer(t, []string{"a.txt", "b.txt", "c.txt"})
	defer srv.Close()

	c, err := Open(config.Account{Name: "t", Endpoint: srv.URL, AccessKey: "k", SecretKey: "s", PathStyle: true})
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.List(context.Background(), "b", "", true, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Objects) != 3 || got.Truncated {
		t.Fatalf("uncapped list = %d objects, truncated=%t; want 3, false", len(got.Objects), got.Truncated)
	}
}

// A key that equals the listed prefix is a real object, not the zero-byte "dir/"
// placeholder, and must not be dropped.
func TestListKeepsObjectEqualToPrefix(t *testing.T) {
	serve := func(key string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/xml")
			fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?>
<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">
<Name>b</Name><Prefix>%s</Prefix><KeyCount>1</KeyCount><MaxKeys>1000</MaxKeys>
<IsTruncated>false</IsTruncated>
<Contents><Key>%s</Key><Size>7</Size>
<LastModified>2026-01-01T00:00:00.000Z</LastModified><ETag>"e"</ETag></Contents>
</ListBucketResult>`, r.URL.Query().Get("prefix"), key)
		}))
	}

	for _, tc := range []struct {
		prefix  string
		key     string
		wantLen int
	}{
		{"README", "README", 1}, // exact file name as prefix
		{"docs/", "docs/", 0},   // a real folder placeholder is still skipped
		{"docs/a.txt", "docs/a.txt", 1},
	} {
		srv := serve(tc.key)
		c, err := Open(config.Account{Name: "t", Endpoint: srv.URL, AccessKey: "k", SecretKey: "s", PathStyle: true})
		if err != nil {
			t.Fatal(err)
		}
		got, err := c.List(context.Background(), "b", tc.prefix, false, 0)
		srv.Close()
		if err != nil {
			t.Fatalf("prefix %q: %v", tc.prefix, err)
		}
		if len(got.Objects) != tc.wantLen {
			t.Errorf("prefix %q, key %q: got %d objects, want %d", tc.prefix, tc.key, len(got.Objects), tc.wantLen)
		}
	}
}

// Listing.Objects goes out as JSON from the Web API, so its field names are a
// contract that client scripts read; Go's default capitalisation is not.
func TestObjectJSONUsesSnakeCase(t *testing.T) {
	b, err := json.Marshal(Object{
		Key:          "docs/a.txt",
		Size:         7,
		LastModified: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		ETag:         "abc",
	})
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"key":"docs/a.txt","size":7,"last_modified":"2026-01-02T03:04:05Z","etag":"abc"}`
	if string(b) != want {
		t.Fatalf("got  %s\nwant %s", b, want)
	}
}

// AWS outside us-east-1 rejects CreateBucket without a location constraint;
// MkBucket sends the region only after being told so.
func TestMkBucketRetriesWithLocationConstraint(t *testing.T) {
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(b))
		if !strings.Contains(string(b), "LocationConstraint") {
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `<Error><Code>IllegalLocationConstraintException</Code><Message>The unspecified location constraint is incompatible for the region specific endpoint this request was sent to.</Message></Error>`)
			return
		}
	}))
	defer srv.Close()
	c, err := Open(config.Account{Name: "t", Endpoint: srv.URL, Region: "eu-west-1", AccessKey: "k", SecretKey: "s", PathStyle: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.MkBucket(context.Background(), "nb"); err != nil {
		t.Fatal(err)
	}
	if len(bodies) != 2 || bodies[0] != "" || !strings.Contains(bodies[1], "<LocationConstraint>eu-west-1</LocationConstraint>") {
		t.Errorf("CreateBucket bodies = %q, want an empty one, then one naming eu-west-1", bodies)
	}
}

func TestEscapeCopySourceEncodesReservedCharacters(t *testing.T) {
	got := escapeCopySource("b", "dir/a+b c&d=e?.txt")
	if want := "b/dir/a%2Bb%20c%26d%3De%3F.txt"; got != want {
		t.Errorf("escapeCopySource = %q, want %q", got, want)
	}
	if got := escapeCopySource("b", "中/x~y_z-1.0"); got != "b/%E4%B8%AD/x~y_z-1.0" {
		t.Errorf("escapeCopySource = %q", got)
	}
}
