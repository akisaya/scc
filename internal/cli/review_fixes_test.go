package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akisaya/scc/internal/s3x"
)

// S3 caps a listing page (1000 keys on AWS) below a large -n; ls keeps paging
// until it has the entries asked for, and the footer counts what it printed.
func TestLSLimitSpansPages(t *testing.T) {
	keys := []string{"d/1", "d/2", "d/3", "d/4", "d/5", "d/6"}
	m := newS3Mock(t, keys, false)
	m.pageCap = 2

	out, stderr, err := runCLI(t, "ls", "-n", "5", "local:/d/")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(out, "\n"); n != 5 {
		t.Errorf("ls -n 5 printed %d lines:\n%s", n, out)
	}
	if !strings.Contains(stderr, "showing the first 5 entries") {
		t.Errorf("stderr = %q, want the footer for 5 entries", stderr)
	}

	out, stderr, err = runCLI(t, "ls", "-n", "0", "local:/d/")
	if err != nil || strings.Count(out, "\n") != 6 || stderr != "" {
		t.Errorf("ls -n 0 = %q, %q, %v; want all 6 entries", out, stderr, err)
	}
}

func TestLSRejectsNegativeLimit(t *testing.T) {
	newS3Mock(t, []string{"a"}, false)
	_, _, err := runCLI(t, "ls", "-n", "-5", "local:")
	var usage *UsageError
	if !errors.As(err, &usage) {
		t.Errorf("ls -n -5 error = %v, want a usage error", err)
	}
}

func TestLSAlignsDirectoryNames(t *testing.T) {
	newS3Mock(t, []string{"sub/x", "a.txt"}, false)
	out, _, err := runCLI(t, "ls", "local:")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) != 2 || strings.Index(lines[0], "sub/") != strings.Index(lines[1], "a.txt") {
		t.Errorf("names are not aligned:\n%s", out)
	}
}

func TestCatNamesTheMissingPath(t *testing.T) {
	newS3Mock(t, []string{"docs/a.txt"}, false)
	if _, _, err := runCLI(t, "cat", "local:/nope.txt"); err == nil || err.Error() != `path "local:/nope.txt" does not exist` {
		t.Errorf("cat missing = %v", err)
	}
	if _, _, err := runCLI(t, "cat", "local:/docs"); err == nil || !strings.Contains(err.Error(), "is a directory") {
		t.Errorf("cat directory = %v", err)
	}
}

// A destination without "/" that names an existing directory takes the file
// inside it, as local cp does. An object of that name still wins.
func TestPutIntoExistingDirectory(t *testing.T) {
	m := newS3Mock(t, []string{"docs/old.txt", "report"}, false)
	src := filepath.Join(t.TempDir(), "a.txt")
	if err := os.WriteFile(src, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	for dst, want := range map[string]string{
		"local:/docs":    "docs/a.txt",
		"local:/report":  "report",
		"local:/renamed": "renamed",
		"local:/docs/":   "docs/a.txt",
	} {
		m.writes = nil
		out, _, err := runCLI(t, "put", src, dst)
		if err != nil || len(m.writes) != 1 || m.writes[0] != want {
			t.Errorf("put a.txt %s wrote %q (%q, %v), want %s", dst, m.writes, out, err, want)
		}
	}

	// S3 to S3 follows the same rule.
	m.writes = nil
	if _, _, err := runCLI(t, "cp", "local:/report", "local:/docs"); err != nil || len(m.writes) != 1 || m.writes[0] != "docs/report" {
		t.Errorf("cp report docs wrote %q, %v; want docs/report", m.writes, err)
	}
	_, _, err := runCLI(t, "cp", "local:/report", "local:/report")
	var usage *UsageError
	if !errors.As(err, &usage) {
		t.Errorf("copy onto itself error = %v, want a usage error", err)
	}
}

func TestRMPrintsOneSummary(t *testing.T) {
	newS3Mock(t, []string{"a.txt"}, false)
	out, stderr, err := runCLI(t, "rm", "local:/a.txt")
	if err != nil || out != "" || strings.Count(stderr, "deleted") != 1 {
		t.Errorf("rm = %q, %q, %v; want one summary on stderr", out, stderr, err)
	}
}

func TestFailedTransferSkipsTheEmptySummary(t *testing.T) {
	newS3Mock(t, nil, true) // every request is denied
	src := filepath.Join(t.TempDir(), "a.txt")
	if err := os.WriteFile(src, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, stderr, err := runCLI(t, "put", src, "local:/a.txt")
	if err == nil || strings.Contains(stderr, "uploaded 0 file(s)") {
		t.Errorf("put = %q, %v; want the error without a summary of zeros", stderr, err)
	}
}

func TestAccountAddChecksDefaultBucket(t *testing.T) {
	newS3Mock(t, nil, false)
	_, _, err := runCLI(t, "account", "add", "x", "-access-key", "k", "-secret-key", "s", "-default-bucket", "minio://data")
	var usage *UsageError
	if !errors.As(err, &usage) {
		t.Errorf("path as -default-bucket error = %v, want a usage error", err)
	}
	if _, _, err := runCLI(t, "account", "add", "x", "-access-key", "k", "-secret-key", "s", "-default-bucket", "env:BUCKET"); err != nil {
		t.Errorf("env: reference as -default-bucket = %v", err)
	}
}

// On a file system that ignores case, two keys that differ only in case are
// one local file; the download must refuse before writing either.
func TestRecursiveGetRefusesCaseOnlyCollisions(t *testing.T) {
	old := caseInsensitiveFS
	caseInsensitiveFS = true
	t.Cleanup(func() { caseInsensitiveFS = old })
	m := newS3Mock(t, []string{"d/A.txt", "d/a.txt"}, false)
	out := t.TempDir()
	_, _, err := runCLI(t, "get", "-r", "local:/d", out)
	if err == nil || !strings.Contains(err.Error(), "same local path") {
		t.Fatalf("get -r = %v, want a conflict", err)
	}
	if len(m.gets) != 0 {
		t.Errorf("downloaded %q before refusing", m.gets)
	}
}

func TestRecursiveCopyOntoItself(t *testing.T) {
	m := newS3Mock(t, []string{"d/a", "d/b"}, false)
	_, _, err := runCLI(t, "cp", "-r", "local:/d", "local:/d")
	var usage *UsageError
	if !errors.As(err, &usage) || len(m.writes) != 0 {
		t.Errorf("cp -r onto itself = %v, writes %q; want a usage error and no copy", err, m.writes)
	}
}

func TestFailedRecursiveTransferNamesTheObject(t *testing.T) {
	m := newS3Mock(t, []string{"d/a", "d/b", "d/c"}, false)
	m.shortGet = "d/b"
	// One at a time, so the file after the failure is never started.
	_, _, err := runCLI(t, "get", "-r", "-j", "1", "local:/d", t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "local://b/d/b") || !strings.Contains(err.Error(), "1 more file(s) not attempted") {
		t.Errorf("get -r error = %v, want it to name d/b and the one file left", err)
	}
}

// What is stored or configured decides these, so they exit 1 like ls does.
func TestStateDependentFailuresExitOne(t *testing.T) {
	m := newS3Mock(t, []string{"docs/a"}, false)
	dir := t.TempDir()
	cases := [][]string{
		{"rm", "local:/docs"},
		{"put", dir, "local:/x/"},
	}
	// an account without a default bucket
	if _, _, err := runCLI(t, "account", "add", "nob", "-endpoint", m.endpoint, "-access-key", "k", "-secret-key", "s"); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(dir, "f.txt")
	os.WriteFile(src, []byte("x"), 0o600)
	cases = append(cases, []string{"put", src, "nob:"}, []string{"get", "nob:/a", dir}, []string{"rm", "nob:/a"}, []string{"cat", "nob:/a"})
	for _, args := range cases {
		_, _, err := runCLI(t, args...)
		var usage *UsageError
		if err == nil || errors.As(err, &usage) {
			t.Errorf("%s = %v, want a non-usage error", strings.Join(args, " "), err)
		}
		if strings.HasPrefix(args[len(args)-1], "nob") || (len(args) > 1 && strings.HasPrefix(args[1], "nob")) {
			if !strings.Contains(err.Error(), "has no default bucket") {
				t.Errorf("%s = %v, want the no-default-bucket message", strings.Join(args, " "), err)
			}
		}
	}
}

func TestAccountUseRootIsNotClear(t *testing.T) {
	newS3Mock(t, nil, false)
	_, _, err := runCLI(t, "account", "use", "local://")
	var usage *UsageError
	if !errors.As(err, &usage) {
		t.Errorf("account use local:// = %v, want a usage error", err)
	}
}

func TestRMPartialFailureKeepsTheHint(t *testing.T) {
	m := newS3Mock(t, []string{"d/a", "d/b"}, false)
	m.deleteFailure = "d/b"
	_, _, err := runCLI(t, "rm", "-r", "local:/d")
	if err == nil || s3x.Hint(err) == "" {
		t.Errorf("rm -r with a refused object: error %v, hint %q; want the permissions hint", err, s3x.Hint(err))
	}
}
