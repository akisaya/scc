package cli

import (
	"errors"
	"strings"
	"testing"

	"github.com/akisaya/scc/internal/config"
)

// account use sets and clears the default bucket, in the name-and-bucket form
// and the path form; the top-level use command it replaced is gone.
func TestAccountsUse(t *testing.T) {
	newS3Mock(t, nil, false) // account "local", default bucket "b"
	stored := func() string {
		t.Helper()
		cfg, err := config.Load()
		if err != nil {
			t.Fatal(err)
		}
		a, _ := cfg.Raw("local")
		return a.DefaultBucket
	}

	out, _, err := runCLI(t, "acct", "use", "local://other")
	if err != nil || !strings.Contains(out, `default bucket for "local" is now "other"`) {
		t.Fatalf("acct use local://other = %q, %v", out, err)
	}
	if got := stored(); got != "other" {
		t.Errorf("default bucket = %q, want other", got)
	}

	out, _, err = runCLI(t, "account", "use", "local:")
	if err != nil || !strings.Contains(out, `cleared default bucket for "local"`) {
		t.Fatalf("account use local: = %q, %v", out, err)
	}
	if got := stored(); got != "" {
		t.Errorf("default bucket = %q, want it cleared", got)
	}

	// The name and the bucket as separate arguments; --clear may go either side.
	if out, _, err = runCLI(t, "acct", "use", "local", "data"); err != nil || stored() != "data" {
		t.Fatalf("acct use local data = %q, %v; stored %q", out, err, stored())
	}
	for _, args := range [][]string{{"local", "--clear"}, {"--clear", "local"}} {
		runCLI(t, "acct", "use", "local", "data")
		out, _, err = runCLI(t, append([]string{"acct", "use"}, args...)...)
		if err != nil || !strings.Contains(out, "cleared default bucket") || stored() != "" {
			t.Errorf("acct use %s = %q, %v; stored %q", strings.Join(args, " "), out, err, stored())
		}
	}

	runCLI(t, "acct", "use", "local", "keep")
	for _, args := range [][]string{
		{"local"},                    // no bucket and no --clear
		{"local", "data", "--clear"}, // both
		{"local://data", "--clear"},  // --clear with a bucket
		{"local", "a/b"},             // not a bucket name
		{"local", "local://data"},    // a path where the bucket belongs
		{"local:", "data"},           // a path where the name belongs
		{"local", "data", "extra"},   // too many
		{"local:/dir"},               // a single-slash path
	} {
		_, _, err := runCLI(t, append([]string{"acct", "use"}, args...)...)
		var usage *UsageError
		if !errors.As(err, &usage) {
			t.Errorf("acct use %s error = %v, want a usage error", strings.Join(args, " "), err)
		}
	}
	if got := stored(); got != "keep" {
		t.Errorf("rejected commands changed the default bucket to %q", got)
	}

	if _, _, err := runCLI(t, "account", "use", "ghost://x"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("account use ghost://x error = %v, want account not found", err)
	}
	if _, _, err := runCLI(t, "account", "use", "ghost", "x"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("account use ghost x error = %v, want account not found", err)
	}
	if _, _, err := runCLI(t, "use", "local://b"); err == nil || !strings.Contains(err.Error(), `unknown command "use"`) {
		t.Errorf("use local://b error = %v, want unknown command", err)
	}
	// The command is account (or acct); the plural spelling is gone.
	if _, _, err := runCLI(t, "accounts", "list"); err == nil || !strings.Contains(err.Error(), `unknown command "accounts"`) {
		t.Errorf("accounts list error = %v, want unknown command", err)
	}
}
