package cli

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/akisaya/scc/internal/config"
)

func TestLSFilesAndDirectories(t *testing.T) {
	keys := []string{
		"abc.txt", "abc.txt.bak", "abc.txt/child.txt", "README",
		"docs/", "docs/abc.txt", "docs/abc.txt.bak", "docs/sub/child.txt",
		"reports/cache/a.txt", "reports/cache-old/b.txt",
	}
	for _, tc := range []struct {
		name    string
		args    []string
		want    string
		warning bool
		denied  bool
		query   *listRequest
		wantErr string
		message string
	}{
		{name: "root file", args: []string{"local:/abc.txt"}, want: "abc.txt"},
		{name: "nested file", args: []string{"local:/docs/abc.txt"}, want: "abc.txt"},
		{name: "file without extension", args: []string{"local:/README"}, want: "README"},
		{name: "explicit bucket", args: []string{"local://b/docs/abc.txt"}, want: "abc.txt"},
		{name: "exact file with limit", args: []string{"local:/abc.txt", "-n", "1"}, want: "abc.txt"},
		{name: "directory without slash", args: []string{"local:/docs"}, want: "DIR sub/\nabc.txt\nabc.txt.bak"},
		{name: "directory with slash", args: []string{"local:/docs/"}, want: "DIR sub/\nabc.txt\nabc.txt.bak"},
		{name: "same named directory", args: []string{"local:/abc.txt/"}, want: "child.txt"},
		{name: "directory boundary", args: []string{"local:/reports/cache"}, want: "a.txt"},
		{name: "partial directory name", args: []string{"local:/reports/cac"}, wantErr: "does not exist"},
		{name: "missing file", args: []string{"local:/missing.txt"}, wantErr: "does not exist"},
		{name: "recursive exact file", args: []string{"local:/abc.txt", "-r"}, want: "abc.txt"},
		{name: "recursive nested file", args: []string{"local:/docs/abc.txt", "-r"}, want: "docs/abc.txt"},
		{name: "recursive directory without slash", args: []string{"local:/reports/cache", "-r"}, want: "reports/cache/a.txt", query: &listRequest{"reports/cache/", ""}},
		{name: "recursive same named directory", args: []string{"local:/abc.txt/", "-r"}, want: "abc.txt/child.txt"},
		{name: "prefix exact filename", args: []string{"local:/abc.txt", "-p"}, want: "DIR abc.txt/\nabc.txt\nabc.txt.bak", query: &listRequest{"abc.txt", "/"}},
		{name: "prefix partial filename", args: []string{"local:/docs/abc", "-p"}, want: "abc.txt\nabc.txt.bak", query: &listRequest{"docs/abc", "/"}},
		{name: "prefix partial directory", args: []string{"local:/reports/cac", "-p"}, want: "DIR cache-old/\nDIR cache/", query: &listRequest{"reports/cac", "/"}},
		{name: "prefix directory with slash", args: []string{"local:/docs/", "-p"}, want: "DIR sub/\nabc.txt\nabc.txt.bak"},
		{name: "recursive prefix", args: []string{"local:/abc.txt", "-p", "-r"}, want: "abc.txt\nabc.txt.bak\nabc.txt/child.txt", query: &listRequest{"abc.txt", ""}},
		{name: "recursive partial prefix", args: []string{"local:/reports/cac", "-p", "-r"}, want: "reports/cache-old/b.txt\nreports/cache/a.txt"},
		{name: "prefix missing", args: []string{"local:/missing", "-p"}, message: "no objects match prefix"},
		{name: "bucket root", args: []string{"local:"}, want: "DIR abc.txt/\nDIR docs/\nDIR reports/\nREADME\nabc.txt\nabc.txt.bak"},
		// The "docs/" placeholder takes a slot on the first page; -n still counts
		// only entries it prints, so a second page fills the listing.
		{name: "capped directory", args: []string{"local:/docs", "-n", "2"}, want: "abc.txt\nabc.txt.bak", warning: true},
		{name: "capped prefix", args: []string{"local:/abc.txt", "-p", "-n", "2"}, want: "abc.txt\nabc.txt.bak", warning: true},
		{name: "unlimited directory", args: []string{"local:/docs", "-n", "0"}, want: "DIR sub/\nabc.txt\nabc.txt.bak"},
		{name: "listing error", args: []string{"local:/abc.txt"}, denied: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mock := newS3Mock(t, keys, tc.denied)
			out, errOut, err := runCLI(t, append([]string{"ls"}, tc.args...)...)
			if tc.denied {
				if err == nil || !strings.Contains(err.Error(), "AccessDenied") {
					t.Fatalf("got error %v, want AccessDenied", err)
				}
			} else if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error = %v, want %q", err, tc.wantErr)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
				line = strings.TrimSpace(line)
				if line == "" {
					continue
				}
				if rest, ok := strings.CutPrefix(line, "DIR"); ok {
					got = append(got, "DIR "+strings.TrimSpace(rest))
				} else {
					// The mock stamps objects 2026-01-01 00:00 UTC; ls prints local time.
					metadata := "7B " + time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Local().Format("2006-01-02 15:04") + " "
					line = strings.Join(strings.Fields(line), " ")
					if !strings.HasPrefix(line, metadata) {
						t.Errorf("unexpected object metadata: %q", line)
					}
					got = append(got, strings.TrimPrefix(line, metadata))
				}
			}
			if strings.Join(got, "\n") != tc.want {
				t.Errorf("ls output = %q, want %q", strings.Join(got, "\n"), tc.want)
			}
			if tc.warning {
				if !strings.Contains(string(errOut), "showing the first 2 entries") {
					t.Errorf("missing truncation warning: %q", errOut)
				}
			} else if tc.message != "" {
				if !strings.Contains(errOut, tc.message) {
					t.Errorf("stderr = %q, want %q", errOut, tc.message)
				}
			} else if len(errOut) != 0 {
				t.Errorf("unexpected stderr: %q", errOut)
			}
			if tc.query != nil {
				mock.mu.Lock()
				defer mock.mu.Unlock()
				if n := len(mock.requests); n == 0 || mock.requests[n-1] != *tc.query {
					t.Errorf("S3 queries = %v, want final query %v", mock.requests, *tc.query)
				}
				if strings.Contains(strings.Join(tc.args, " "), "-p") && len(mock.requests) != 1 {
					t.Errorf("prefix mode made %d listing requests, want 1", len(mock.requests))
				}
			}
		})
	}
}

// addPlainAccount adds account "plain" on the mock endpoint, without a default
// bucket.
func addPlainAccount(t *testing.T, mock *s3Mock) {
	t.Helper()
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Upsert(config.Account{Name: "plain", Endpoint: mock.endpoint, AccessKey: "k", SecretKey: "s", PathStyle: true})
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
}

// ls lists objects only. Every form that stops at the account names no bucket,
// so it fails before any request, prints nothing on stdout and points at lb.
// A bare name and "acct://" are wrong command lines whatever the config says;
// "acct:" depends on the default bucket, so it is a plain failure.
func TestLSNeedsABucket(t *testing.T) {
	mock := newS3Mock(t, []string{"a.txt"}, false) // account "local", default bucket "b"
	addPlainAccount(t, mock)

	for _, tc := range []struct {
		arg   string
		usage bool
		hint  string
	}{
		{arg: "plain", usage: true, hint: "scc lb plain"},
		{arg: "plain://", usage: true, hint: "scc lb plain"},
		{arg: "plain:///", usage: true, hint: "scc lb plain"},
		{arg: "plain:", hint: "scc lb plain"},
		{arg: "plain:/", hint: "scc lb plain"},
		{arg: "local", usage: true, hint: "scc lb local"},
		{arg: "local://", usage: true, hint: "scc lb local"},
	} {
		t.Run(tc.arg, func(t *testing.T) {
			mock.mu.Lock()
			mock.requests = nil
			mock.mu.Unlock()
			out, _, err := runCLI(t, "ls", tc.arg)
			if err == nil || !strings.Contains(err.Error(), tc.hint) {
				t.Fatalf("ls %s error = %v, want it to mention %q", tc.arg, err, tc.hint)
			}
			var usage *UsageError
			if got := errors.As(err, &usage); got != tc.usage {
				t.Errorf("ls %s usage error = %t, want %t (%v)", tc.arg, got, tc.usage, err)
			}
			if out != "" {
				t.Errorf("ls %s stdout = %q, want nothing", tc.arg, out)
			}
			mock.mu.Lock()
			defer mock.mu.Unlock()
			if len(mock.requests) != 0 {
				t.Errorf("ls %s sent %v, want no listing", tc.arg, mock.requests)
			}
		})
	}
	// With a default bucket, "acct:" is that bucket's root.
	out, _, err := runCLI(t, "ls", "local:")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "a.txt") {
		t.Errorf("ls local: = %q, want the default bucket's contents", out)
	}
}

// lb prints bucket names one per line, takes the account in any form that
// stops at the account, and ignores the default bucket.
func TestLB(t *testing.T) {
	mock := newS3Mock(t, nil, false) // account "local", default bucket "b"
	mock.buckets = []string{"b", "other"}
	addPlainAccount(t, mock)

	for _, args := range [][]string{
		{"lb", "local"}, {"lb", "local:"}, {"lb", "local://"}, {"lb", "plain"},
	} {
		out, errOut, err := runCLI(t, args...)
		if err != nil {
			t.Fatalf("%s: %v", strings.Join(args, " "), err)
		}
		if want := "b\nother\n"; out != want {
			t.Errorf("%s = %q, want %q", strings.Join(args, " "), out, want)
		}
		if errOut != "" {
			t.Errorf("%s stderr = %q, want nothing", strings.Join(args, " "), errOut)
		}
	}
	for _, arg := range []string{"local://b", "local:/docs", "local://b/k"} {
		_, _, err := runCLI(t, "lb", arg)
		var usage *UsageError
		if err == nil || !errors.As(err, &usage) || !strings.Contains(err.Error(), "expected <account>") {
			t.Errorf("lb %s error = %v, want a usage error", arg, err)
		}
	}
	// mb and rb must still name a bucket outright.
	if _, _, err := runCLI(t, "mb", "local://"); err == nil {
		t.Error("mb local:// should fail without a bucket name")
	}
	// The old buckets command is gone.
	if _, _, err := runCLI(t, "buckets", "local"); err == nil || !strings.Contains(err.Error(), `unknown command "buckets"`) {
		t.Errorf("buckets local error = %v, want unknown command", err)
	}
}
