package cli

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/akisaya/scc/internal/config"
)

func TestAccountUpdateKeepsUntouchedOptions(t *testing.T) {
	t.Setenv("SCC_CONFIG", filepath.Join(t.TempDir(), "config.yaml"))
	t.Setenv("SCC_TEST_SECRET", "sccr3t")
	_, _, err := runCLI(t, "accounts", "add", "minio",
		"-endpoint", "http://127.0.0.1:9000/", "-region", "eu-west-1",
		"-access-key", "AK", "-secret-key", "env:SCC_TEST_SECRET", "-default-bucket", "data")
	if err != nil {
		t.Fatal(err)
	}
	stored := func(t *testing.T) config.Account {
		t.Helper()
		cfg, err := config.Load()
		if err != nil {
			t.Fatal(err)
		}
		account, ok := cfg.Raw("minio")
		if !ok {
			t.Fatal("account minio is gone")
		}
		return account
	}

	// Rotating the secret must not touch anything that was not given.
	if _, _, err := runCLI(t, "accounts", "add", "minio", "-secret-key", "new-secret"); err != nil {
		t.Fatal(err)
	}
	a := stored(t)
	if a.Endpoint != "http://127.0.0.1:9000" || a.Region != "eu-west-1" || a.DefaultBucket != "data" || !a.PathStyle {
		t.Fatalf("updating the secret changed other options: %+v", a)
	}
	if a.AccessKey != "AK" || a.SecretKey != "new-secret" {
		t.Fatalf("credentials = %+v", a)
	}

	// The secret is saved as written, so env: references stay out of the file.
	if _, _, err := runCLI(t, "accounts", "add", "minio", "-secret-key", "env:SCC_TEST_SECRET", "-default-bucket", ""); err != nil {
		t.Fatal(err)
	}
	if a = stored(t); a.SecretKey != "env:SCC_TEST_SECRET" || a.DefaultBucket != "" || !a.PathStyle {
		t.Fatalf("stored account = %+v", a)
	}

	// A new endpoint resets the path-style default unless -path-style is set.
	if _, _, err := runCLI(t, "accounts", "add", "minio", "-endpoint", "https://s3.example.com", "-path-style=false"); err != nil {
		t.Fatal(err)
	}
	if a = stored(t); a.PathStyle || a.Endpoint != "https://s3.example.com" || a.Region != "eu-west-1" {
		t.Fatalf("endpoint update = %+v", a)
	}
	// An explicit -path-style wins on its own.
	if _, _, err := runCLI(t, "accounts", "add", "minio", "-path-style"); err != nil {
		t.Fatal(err)
	}
	if a = stored(t); !a.PathStyle {
		t.Fatalf("-path-style was ignored: %+v", a)
	}
	// Clearing the endpoint switches back to AWS and its virtual-host style.
	if _, _, err := runCLI(t, "accounts", "add", "minio", "-endpoint", ""); err != nil {
		t.Fatal(err)
	}
	if a = stored(t); a.PathStyle || a.Endpoint != "" || a.AccessKey != "AK" {
		t.Fatalf("endpoint reset = %+v", a)
	}
}

func TestAccountAddRejectsUnusableEndpoint(t *testing.T) {
	t.Setenv("SCC_CONFIG", filepath.Join(t.TempDir(), "config.yaml"))
	t.Setenv("SCC_TEST_ENDPOINT", "http://127.0.0.1:9000")
	for _, endpoint := range []string{"127.0.0.1:9000", "ftp://example.com", "http://", "s3.example.com"} {
		_, _, err := runCLI(t, "accounts", "add", "minio", "-endpoint", endpoint, "-access-key", "k", "-secret-key", "s")
		var usage *UsageError
		if err == nil || !errors.As(err, &usage) || !strings.Contains(err.Error(), "http:// or https://") {
			t.Errorf("-endpoint %q: error = %v", endpoint, err)
		}
	}
	if cfg, err := config.Load(); err != nil || len(cfg.Accounts) != 0 {
		t.Fatalf("a rejected endpoint was stored: %+v, %v", cfg.Accounts, err)
	}
	// A reference is resolved when the account is used, so it is accepted as is.
	if _, _, err := runCLI(t, "accounts", "add", "minio", "-endpoint", "env:SCC_TEST_ENDPOINT", "-access-key", "k", "-secret-key", "s"); err != nil {
		t.Fatalf("env: endpoint rejected: %v", err)
	}
}

func TestSecretKeyFromStdin(t *testing.T) {
	for name, input := range map[string]string{"line": "s3cr3t\n", "no newline": "s3cr3t", "crlf": "s3cr3t\r\n"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("SCC_CONFIG", filepath.Join(t.TempDir(), "config.yaml"))
			secret := filepath.Join(t.TempDir(), "stdin")
			if err := os.WriteFile(secret, []byte(input), 0o600); err != nil {
				t.Fatal(err)
			}
			f, err := os.Open(secret)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			old := os.Stdin
			os.Stdin = f
			defer func() { os.Stdin = old }()
			if _, _, err := runCLI(t, "accounts", "add", "minio", "-endpoint", "http://127.0.0.1:9000", "-access-key", "k", "-secret-key", "-"); err != nil {
				t.Fatal(err)
			}
			cfg, err := config.Load()
			if err != nil {
				t.Fatal(err)
			}
			if a, _ := cfg.Raw("minio"); a.SecretKey != "s3cr3t" {
				t.Fatalf("stored secret = %q", a.SecretKey)
			}
		})
	}
}

func TestSecretKeyFromEmptyStdinIsAnError(t *testing.T) {
	t.Setenv("SCC_CONFIG", filepath.Join(t.TempDir(), "config.yaml"))
	f, err := os.CreateTemp(t.TempDir(), "stdin")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	old := os.Stdin
	os.Stdin = f
	defer func() { os.Stdin = old }()
	if _, _, err := runCLI(t, "accounts", "add", "minio", "-access-key", "k", "-secret-key", "-"); err == nil {
		t.Fatal("an empty secret from stdin was accepted")
	}
}

func TestMissingSecretVariableIsNamed(t *testing.T) {
	t.Setenv("SCC_CONFIG", filepath.Join(t.TempDir(), "config.yaml"))
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Upsert(config.Account{Name: "minio", Endpoint: "http://127.0.0.1:9000", AccessKey: "k", SecretKey: "env:SCC_TEST_UNSET_SECRET"})
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	_, _, err = runCLI(t, "ls", "minio:/")
	if err == nil || !strings.Contains(err.Error(), "SCC_TEST_UNSET_SECRET") || strings.Contains(err.Error(), "is empty") {
		t.Fatalf("error = %v, want the name of the unset variable", err)
	}
}

func TestUsageErrorsAreDistinguishableFromFailures(t *testing.T) {
	t.Setenv("SCC_CONFIG", filepath.Join(t.TempDir(), "config.yaml"))
	// The account exists, so only the command line itself can be wrong.
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Upsert(config.Account{Name: "minio", Endpoint: "http://127.0.0.1:1", AccessKey: "k", SecretKey: "s", DefaultBucket: "data"})
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"nope"},
		{"help", "nope"},
		{"ls"},
		{"ls", "-x", "minio:"},
		{"ls", "-n", "abc", "minio:"},
		{"cp", "./only-one"},
		{"get", "./local-file"},
		{"put", "minio:/key", "./local-file"},
		{"cp", "-p", "./local", "minio:/key"},
		{"rm", "-r", "minio://bucket"},
		{"mb", "minio:/bucket/key"},
		{"use", "minio:/bucket/key"},
		{"cat", "minio:"},
		{"accounts"},
		{"accounts", "nope"},
		{"accounts", "add", "-access-key", "k"},
		{"accounts", "rm", "extra", "more"},
		{"web", "unexpected"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			_, _, err := runCLI(t, args...)
			var usage *UsageError
			if err == nil || !errors.As(err, &usage) {
				t.Fatalf("error = %v, want a usage error", err)
			}
		})
	}
	// Failures of the operation itself keep their own exit status.
	_, _, err = runCLI(t, "ls", "ghost:/")
	var usage *UsageError
	if err == nil || errors.As(err, &usage) {
		t.Fatalf("unknown account = %v, want a plain failure", err)
	}
}

func TestUnknownFlagPointsAtTheHelp(t *testing.T) {
	_, _, err := runCLI(t, "ls", "-x", "minio:")
	if err == nil || !strings.Contains(err.Error(), `run "scc help ls"`) {
		t.Fatalf("error = %v", err)
	}
}

func TestInterruptedDownloadLeavesNoPartialFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("signals are not delivered to the process on Windows")
	}
	mock := newS3Mock(t, []string{"a.txt"}, false)
	dir := t.TempDir()
	ready := make(chan struct{})
	mock.onGet = func() {
		close(ready)
	}
	mock.holdBodies.Store(true)
	self, err := os.FindProcess(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		<-ready
		self.Signal(os.Interrupt) // Ctrl-C while the body is being read
	}()
	_, _, err = runCLI(t, "get", "local:/a.txt", dir)
	if !errors.Is(err, ErrInterrupted) {
		t.Fatalf("error = %v, want ErrInterrupted", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".scc-download-") {
			t.Errorf("interrupted download left %q behind", e.Name())
		}
	}
}

func TestUnansweredRequestsTimeOut(t *testing.T) {
	mock := newS3Mock(t, []string{"a.txt"}, false)
	mock.hangGets.Store(true)
	t.Setenv("SCC_TIMEOUT", "0.3")
	started := time.Now()
	_, _, err := runCLI(t, "get", "local:/a.txt", t.TempDir())
	if err == nil {
		t.Fatal("a request that was never answered succeeded")
	}
	if lower := strings.ToLower(err.Error()); !strings.Contains(lower, "timeout") && !strings.Contains(lower, "deadline") {
		t.Fatalf("error = %v, want a timeout", err)
	}
	if elapsed := time.Since(started); elapsed > 10*time.Second {
		t.Fatalf("the timeout was not applied: %s", elapsed)
	}
	t.Setenv("SCC_TIMEOUT", "soon")
	if _, _, err := runCLI(t, "get", "local:/a.txt", t.TempDir()); err == nil || !strings.Contains(err.Error(), "SCC_TIMEOUT") {
		t.Fatalf("invalid SCC_TIMEOUT: error = %v", err)
	}
}

func TestDevNullIsNotATerminal(t *testing.T) {
	f, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Skipf("cannot open %s: %v", os.DevNull, err)
	}
	defer f.Close()
	if isTerminal(f) {
		t.Errorf("%s was treated as a terminal, which would truncate ls output", os.DevNull)
	}
}

func TestRedirectedStdoutIsNotATerminal(t *testing.T) {
	const helperEnv = "SCC_TEST_TERMINAL_HELPER"
	if os.Getenv(helperEnv) == "1" {
		fmt.Fprintln(os.Stderr, isTerminal(os.Stdout))
		return
	}
	if runtime.GOOS == "windows" {
		t.Skip("relies on /dev/null")
	}
	devnull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Skipf("cannot open %s: %v", os.DevNull, err)
	}
	defer devnull.Close()
	// A forked test binary sees fd 1 as "/dev/stdout" even when the shell
	// redirects it to /dev/null, which is exactly the case a name-based check
	// got wrong.
	cmd := exec.Command(os.Args[0], "-test.run=^TestRedirectedStdoutIsNotATerminal$")
	cmd.Env = append(os.Environ(), helperEnv+"=1")
	cmd.Stdout = devnull
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("helper process: %v; stderr=%q", err, stderr.String())
	}
	if got := strings.TrimSpace(stderr.String()); got != "false" {
		t.Errorf("stdout redirected to %s: isTerminal = %s, want false (stderr=%q)", os.DevNull, got, stderr.String())
	}
}

func TestRmSummarizesAndLogsDeletedObjects(t *testing.T) {
	newS3Mock(t, []string{"docs/a", "docs/b", "empty/"}, false)
	log := filepath.Join(t.TempDir(), "deleted.log")
	if err := os.WriteFile(log, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, stderr, err := runCLI(t, "rm", "-r", "-log", log, "local:/docs")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stderr, "deleted 2 object(s), 14B") {
		t.Errorf("stderr = %q, want a compact summary", stderr)
	}
	if strings.Contains(stderr, "deleted local://b/docs/") {
		t.Errorf("stderr = %q, per-object lines should go to --log", stderr)
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"deleted local://b/docs/a", "deleted local://b/docs/b"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("log = %q, want %q", data, want)
		}
	}
	info, err := os.Stat(log)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("log mode = %v, %v; want 600", info, err)
	}
	if strings.Contains(out, "local://b/") {
		t.Errorf("object names went to stdout: %q", out)
	}
}

func TestPartialDeleteNamesOnlyFailedObjects(t *testing.T) {
	mock := newS3Mock(t, []string{"docs/a", "docs/b"}, false)
	mock.deleteFailure = "docs/b"
	log := filepath.Join(t.TempDir(), "deleted.log")
	_, stderr, err := runCLI(t, "rm", "-r", "-log", log, "local:/docs")
	if err == nil || !strings.Contains(err.Error(), "deleted 1 object(s) before error") {
		t.Fatalf("error = %v, want a partial-failure report", err)
	}
	if !strings.Contains(stderr, "deleted 1 object(s), 7B; failed 1") ||
		!strings.Contains(stderr, "failed local://b/docs/b: AccessDenied") {
		t.Errorf("stderr = %q, want the summary and the failed object", stderr)
	}
	if strings.Contains(stderr, "deleted local://b/docs/a") {
		t.Errorf("stderr = %q, per-object lines should go to --log", stderr)
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "deleted local://b/docs/a") ||
		!strings.Contains(string(data), "failed local://b/docs/b: AccessDenied") {
		t.Errorf("log = %q, want both the removed and failed objects", data)
	}
}

func TestRmFailureLinesAreCapped(t *testing.T) {
	keys := make([]string, 0, 25)
	failures := make(map[string]bool, 25)
	for i := range 25 {
		key := fmt.Sprintf("docs/f%02d", i)
		keys = append(keys, key)
		failures[key] = true
	}
	mock := newS3Mock(t, keys, false)
	mock.deleteFailures = failures
	_, stderr, err := runCLI(t, "rm", "-r", "local:/docs")
	if err == nil || !strings.Contains(err.Error(), "25 failed object(s)") {
		t.Fatalf("error = %v, want all 25 failures reported", err)
	}
	if got := strings.Count(stderr, "failed local://b/docs/"); got != 20 {
		t.Errorf("failure lines = %d, want 20; stderr = %q", got, stderr)
	}
	if !strings.Contains(stderr, "... 5 more failed object(s); rerun with --log FILE for the full list") {
		t.Errorf("stderr = %q, want the truncation hint", stderr)
	}
}

func TestEmptyDirectoryDownloadSaysSo(t *testing.T) {
	for _, args := range [][]string{
		{"get", "-r", "local:/empty"},
		{"cp", "-r", "local:/empty"},
	} {
		newS3Mock(t, []string{"empty/"}, false)
		dst := t.TempDir()
		_, stderr, err := runCLI(t, append(args, dst)...)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(stderr, "empty directory") || !strings.Contains(stderr, "downloaded 0 file(s)") {
			t.Errorf("%v: feedback = %q", args, stderr)
		}
	}
}

func TestDisplayWidthAndTrimming(t *testing.T) {
	if got := displayWidth("abc"); got != 3 {
		t.Errorf("displayWidth(abc) = %d", got)
	}
	if got := displayWidth("中文"); got != 4 {
		t.Errorf("displayWidth(中文) = %d, want 4", got)
	}
	if got := trimToWidth("reports/2026/q4.pdf", 0); got != "reports/2026/q4.pdf" {
		t.Errorf("unknown width changed the label: %q", got)
	}
	if got := trimToWidth("reports/2026/q4.pdf", 40); got != "reports/2026/q4.pdf" {
		t.Errorf("a fitting label was changed: %q", got)
	}
	got := trimToWidth("reports/2026/q4.pdf", 8)
	if got != "…/q4.pdf" || displayWidth(got) != 8 {
		t.Errorf("trimToWidth = %q (width %d), want …/q4.pdf", got, displayWidth(got))
	}
	if got := trimToWidth("报告/2026/q4.pdf", 9); got != "…6/q4.pdf" || displayWidth(got) != 9 {
		t.Errorf("trimToWidth with wide runes = %q (width %d)", got, displayWidth(got))
	}
	if got := trimToWidth("long", 1); got != "…" {
		t.Errorf("nothing fits: %q", got)
	}
}

func TestProgressLineFitsTheTerminal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("relies on /dev/null")
	}
	devnull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Skip(err)
	}
	defer devnull.Close()
	old := os.Stderr
	os.Stderr = devnull
	defer func() { os.Stderr = old }()

	progress := &transfer{action: "downloaded", total: 1000, interactive: true, width: 60, streaming: true}
	progress.begin("a/very/long/path/to/the/file/that/keeps/going/and-going/q4.pdf", 1<<20)
	progress.mu.Lock()
	line := progress.fitLine()
	progress.mu.Unlock()
	if w := displayWidth(strings.TrimPrefix(line, progressPrefix)); w > 59 {
		t.Errorf("progress line is %d columns wide in a 60-column terminal: %q", w, line)
	}
	if !strings.Contains(line, "and-going/q4.pdf") || strings.Contains(line, "very/long") {
		t.Errorf("the end of the label should survive trimming: %q", line)
	}
}
