package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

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
