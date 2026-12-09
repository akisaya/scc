package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func keysOf(m *s3Mock) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var keys []string
	for k := range m.objects {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func TestConcurrentDownloadGetsEveryFile(t *testing.T) {
	var keys []string
	for i := range 20 {
		keys = append(keys, fmt.Sprintf("d/f%02d", i))
	}
	newS3Mock(t, keys, false)
	dir := t.TempDir()
	out, stderr, err := runCLI(t, "get", "-r", "-j", "8", "local:/d", dir)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(out, " -> "); n != 20 {
		t.Errorf("%d transfer lines, want 20:\n%s", n, out)
	}
	if !strings.Contains(stderr, "downloaded 20 file(s)") {
		t.Errorf("summary = %q", stderr)
	}
	for _, k := range keys {
		if b, err := os.ReadFile(filepath.Join(dir, strings.TrimPrefix(k, "d/"))); err != nil || string(b) != "payload" {
			t.Errorf("%s: %q, %v", k, b, err)
		}
	}
}

func TestConcurrentTransferStopsStartingAfterAFailure(t *testing.T) {
	var keys []string
	for i := range 10 {
		keys = append(keys, fmt.Sprintf("d/f%d", i))
	}
	m := newS3Mock(t, keys, false)
	m.shortGet = "d/f0"
	_, _, err := runCLI(t, "get", "-r", "-j", "2", "local:/d", t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "local://b/d/f0") || !strings.Contains(err.Error(), "not attempted") {
		t.Fatalf("err = %v, want it to name d/f0 and the files never started", err)
	}
	if len(m.gets) == len(keys) {
		t.Errorf("every file was fetched after the first failed")
	}
}

func TestJobsMustBePositive(t *testing.T) {
	newS3Mock(t, []string{"a"}, false)
	for _, args := range [][]string{
		{"cp", "-j", "0", "local:/a", t.TempDir()},
		{"get", "-j", "-1", "local:/a"},
		{"put", "-j", "0", "x", "local:/a"},
		{"mv", "-j", "0", "local:/a", "local:/b"},
	} {
		_, _, err := runCLI(t, args...)
		var usage *UsageError
		if !errors.As(err, &usage) || !strings.Contains(err.Error(), "-j") {
			t.Errorf("%q: %v, want a usage error about -j", args, err)
		}
	}
}

func TestMoveInsideS3(t *testing.T) {
	m := newS3Mock(t, []string{"d/", "d/a", "d/sub/", "d/sub/b", "keep"}, false)
	out, _, err := runCLI(t, "mv", "-r", "local:/d", "local:/e")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(keysOf(m), " "), "e/ e/a e/sub/ e/sub/b keep"; got != want {
		t.Errorf("objects after mv = %s, want %s", got, want)
	}
	if strings.Count(out, " -> ") != 2 {
		t.Errorf("mv printed %q, want a line per file", out)
	}
}

func TestMoveSingleObject(t *testing.T) {
	m := newS3Mock(t, []string{"a.txt"}, false)
	if _, _, err := runCLI(t, "mv", "local:/a.txt", "local:/b.txt"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(keysOf(m), " "); got != "b.txt" {
		t.Errorf("objects = %s, want b.txt", got)
	}
}

func TestMoveDownloadsAndDeletes(t *testing.T) {
	m := newS3Mock(t, []string{"d/a", "d/empty/"}, false)
	dir := filepath.Join(t.TempDir(), "out")
	if _, _, err := runCLI(t, "mv", "-r", "local:/d", dir); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "a")); err != nil || string(b) != "payload" {
		t.Errorf("a = %q, %v", b, err)
	}
	if fi, err := os.Stat(filepath.Join(dir, "empty")); err != nil || !fi.IsDir() {
		t.Errorf("the empty folder did not become a directory: %v", err)
	}
	if keys := keysOf(m); len(keys) != 0 {
		t.Errorf("sources left behind: %q", keys)
	}
}

func TestMoveUploadsAndRemovesTheSource(t *testing.T) {
	m := newS3Mock(t, nil, false)
	src := filepath.Join(t.TempDir(), "src")
	if err := os.MkdirAll(filepath.Join(src, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a", filepath.Join("sub", "b")} {
		if err := os.WriteFile(filepath.Join(src, name), []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := runCLI(t, "mv", "-r", src, "local:/up/"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(keysOf(m), " "); got != "up/a up/sub/b" {
		t.Errorf("objects = %s", got)
	}
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Errorf("the emptied source directory is still there: %v", err)
	}
}

func TestMoveReportsASourceItCouldNotDelete(t *testing.T) {
	m := newS3Mock(t, []string{"a.txt"}, false)
	m.deleteFailure = "a.txt"
	_, _, err := runCLI(t, "mv", "local:/a.txt", "local:/b.txt")
	if err == nil || !strings.Contains(err.Error(), "could not delete the source") {
		t.Fatalf("err = %v, want it to say the source stayed", err)
	}
	if got := strings.Join(keysOf(m), " "); got != "a.txt b.txt" {
		t.Errorf("objects = %s, want both", got)
	}
}

// Files go several at a time, so a destination key that is also a source key
// could be replaced before it was copied.
func TestOverlappingDestinationIsRefused(t *testing.T) {
	for _, command := range []string{"cp", "mv"} {
		m := newS3Mock(t, []string{"a/x", "a/b/x"}, false)
		_, _, err := runCLI(t, command, "-r", "local:/a", "local:/a/b")
		var usage *UsageError
		if !errors.As(err, &usage) || !strings.Contains(err.Error(), "overlaps the source") {
			t.Errorf("%s into its own subdirectory: %v, want a usage error", command, err)
		}
		if len(m.writes) != 0 {
			t.Errorf("%s wrote %q before refusing", command, m.writes)
		}
	}
}

func TestStatPrintsMetadata(t *testing.T) {
	m := newS3Mock(t, []string{"docs/a.txt"}, false)
	m.meta = map[string]map[string]string{"docs/a.txt": {"Color": "blue"}}
	out, _, err := runCLI(t, "stat", "local:/docs/a.txt")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Path:", "local://b/docs/a.txt", "7B (7 bytes)", `"e"`, "Metadata:", "color:", "blue"} {
		if !strings.Contains(strings.ToLower(out), strings.ToLower(want)) {
			t.Errorf("stat output lacks %q:\n%s", want, out)
		}
	}
}

func TestStatOfADirectoryPointsAtDu(t *testing.T) {
	newS3Mock(t, []string{"docs/a.txt"}, false)
	_, _, err := runCLI(t, "stat", "local:/docs")
	if err == nil || !strings.Contains(err.Error(), "is a directory") || !strings.Contains(err.Error(), "scc du") {
		t.Fatalf("err = %v", err)
	}
	if _, _, err := runCLI(t, "stat", "local:/nope"); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("missing key: %v", err)
	}
}

func TestDuTotalsAndDirectories(t *testing.T) {
	m := newS3Mock(t, []string{"d/", "d/a", "d/sub/", "d/sub/b", "d/sub/deep/c", "d/empty/", "other"}, false)
	m.pageCap = 2 // several pages
	out, _, err := runCLI(t, "du", "local:/d")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "SIZE") || strings.Join(strings.Fields(lines[1]), " ") != "21B 3 local:/d" {
		t.Errorf("du = %q, want a header and 21B 3 local:/d", out)
	}

	out, _, err = runCLI(t, "du", "-d", "1", "local:/d")
	if err != nil {
		t.Fatal(err)
	}
	var rows []string
	for _, line := range strings.Split(strings.TrimSpace(out), "\n")[1:] {
		rows = append(rows, strings.Join(strings.Fields(line), " "))
	}
	if got, want := strings.Join(rows, "\n"), "0B 0 empty/\n14B 2 sub/\n21B 3 local:/d"; got != want {
		t.Errorf("du -d 1 =\n%s\nwant\n%s", got, want)
	}
}

func TestDuOfMissingPath(t *testing.T) {
	newS3Mock(t, []string{"d/a"}, false)
	if _, _, err := runCLI(t, "du", "local:/nope"); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Errorf("err = %v", err)
	}
	_, _, err := runCLI(t, "du", "-d", "-1", "local:/d")
	var usage *UsageError
	if !errors.As(err, &usage) {
		t.Errorf("-d -1: %v, want a usage error", err)
	}
}
