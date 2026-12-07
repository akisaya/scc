package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/akisaya/scc/internal/config"
)

func TestRawLineEditing(t *testing.T) {
	for _, tc := range []struct {
		name, input, want string
		err               error
	}{
		{"enter", "s3cr3t\r", "s3cr3t", nil},
		{"newline", "s3cr3t\n", "s3cr3t", nil},
		{"backspace", "s3c\x7fcr3t\r", "s3cr3t", nil},
		{"backspace on a wide rune", "密\x7fok\r", "ok", nil},
		{"backspace on empty", "\x08\x08ok\r", "ok", nil},
		{"ctrl-u", "junk\x15s3cr3t\r", "s3cr3t", nil},
		{"end of input after text", "s3cr3t", "s3cr3t", nil},
		{"ctrl-c", "abc\x03rest\r", "", ErrInterrupted},
		{"ctrl-d on empty", "\x04", "", io.EOF},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := readRawLine(strings.NewReader(tc.input))
			if got != tc.want || !errors.Is(err, tc.err) {
				t.Errorf("readRawLine(%q) = %q, %v; want %q, %v", tc.input, got, err, tc.want, tc.err)
			}
		})
	}
}

func TestPipedSecretStopsOnInterrupt(t *testing.T) {
	t.Setenv("SCC_CONFIG", filepath.Join(t.TempDir(), "config.yaml"))
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close() // kept open and silent: the read would block forever
	oldStdin := os.Stdin
	os.Stdin = r
	defer func() { os.Stdin = oldStdin }()

	// What the first Ctrl-C does: cancel the command context. The blocked read
	// must not keep the command alive after that.
	oldCtx := commandCtx
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	commandCtx = cancelled
	defer func() { commandCtx = oldCtx }()

	result := make(chan error, 1)
	go func() {
		result <- accountsAdd([]string{"minio", "-access-key", "k", "-secret-key", "-"})
	}()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v, want context.Canceled (reported as interrupted)", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a cancelled command kept waiting for the secret on stdin")
	}
	if cfg, err := config.Load(); err != nil || len(cfg.Accounts) != 0 {
		t.Fatalf("an interrupted add saved the account: %+v, %v", cfg.Accounts, err)
	}
}

func TestRmRefusesAnUnwritableLogBeforeDeleting(t *testing.T) {
	mock := newS3Mock(t, []string{"docs/a", "docs/b"}, false)
	log := filepath.Join(t.TempDir(), "missing-dir", "deleted.log")
	_, _, err := runCLI(t, "rm", "-r", "--log", log, "local:/docs")
	if err == nil || !strings.Contains(err.Error(), "nothing was deleted") {
		t.Fatalf("error = %v, want the log error before any delete", err)
	}
	mock.mu.Lock()
	defer mock.mu.Unlock()
	if len(mock.deletes) != 0 || len(mock.objects) != 2 {
		t.Fatalf("objects were deleted although the log could not be written: deletes=%v objects=%v", mock.deletes, mock.objects)
	}
}

func TestRmLogLeavesDevicesAlone(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("relies on /dev/null")
	}
	before, err := os.Stat(os.DevNull)
	if err != nil {
		t.Skip(err)
	}
	newS3Mock(t, []string{"docs/a"}, false)
	if _, _, err := runCLI(t, "rm", "-r", "--log", os.DevNull, "local:/docs"); err != nil {
		t.Fatalf("rm --log %s: %v", os.DevNull, err)
	}
	if after, err := os.Stat(os.DevNull); err != nil || after.Mode() != before.Mode() {
		t.Fatalf("%s mode changed from %v to %v (%v)", os.DevNull, before.Mode(), after.Mode(), err)
	}
}

func TestRmLogAccountsForInterruptedAndUntriedBatches(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("signals are not delivered to the process on Windows")
	}
	keys := make([]string, 0, 2001)
	for i := range 2001 {
		keys = append(keys, fmt.Sprintf("docs/%04d", i))
	}
	mock := newS3Mock(t, keys, false)
	ready := make(chan struct{})
	mock.holdDelete = 2 // the second batch never gets an answer
	mock.onDeleteHold = func() { close(ready) }
	self, err := os.FindProcess(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		<-ready
		self.Signal(os.Interrupt) // Ctrl-C while the second batch is in flight
	}()
	log := filepath.Join(t.TempDir(), "deleted.log")
	_, stderr, err := runCLI(t, "rm", "-r", "--log", log, "local:/docs")
	if !errors.Is(err, ErrInterrupted) {
		t.Fatalf("error = %v, want ErrInterrupted", err)
	}
	if !strings.Contains(stderr, "deleted 1000 object(s)") ||
		!strings.Contains(stderr, "unconfirmed 1000; not attempted 1") ||
		!strings.Contains(stderr, "may already be gone") {
		t.Errorf("stderr = %q, want every key accounted for", stderr)
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		status, _, _ := strings.Cut(line, " ")
		counts[status]++
	}
	if counts["deleted"] != 1000 || counts["unconfirmed"] != 1000 || counts["not-attempted"] != 1 || len(counts) != 3 {
		t.Errorf("log statuses = %v, want 1000 deleted, 1000 unconfirmed, 1 not-attempted", counts)
	}
	if !strings.Contains(string(data), "not-attempted local://b/docs/2000\n") {
		t.Errorf("the untried key is not named in the log")
	}
}

func TestServerSideOperationsOutlastTheResponseTimeout(t *testing.T) {
	mock := newS3Mock(t, []string{"docs/a", "docs/b"}, false)
	// Every other request answers at once; copy and delete answer only after
	// longer than SCC_TIMEOUT, like servers that reply once the work is done.
	t.Setenv("SCC_TIMEOUT", "0.2")
	mock.serverSideDelay.Store(int64(600 * time.Millisecond))
	if _, _, err := runCLI(t, "cp", "local:/docs/a", "local:/copy/a"); err != nil {
		t.Fatalf("server-side copy hit the response timeout: %v", err)
	}
	if _, _, err := runCLI(t, "rm", "-r", "local:/docs"); err != nil {
		t.Fatalf("batch delete hit the response timeout: %v", err)
	}
	mock.mu.Lock()
	defer mock.mu.Unlock()
	if _, ok := mock.objects["copy/a"]; !ok || len(mock.deletes) != 1 {
		t.Fatalf("copy or delete did not happen exactly once: objects=%v deletes=%v", mock.objects, mock.deletes)
	}
}
