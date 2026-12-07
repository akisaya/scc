package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestSaveLoadRoundTrip(t *testing.T) {
	t.Setenv("SCC_CONFIG", filepath.Join(t.TempDir(), "nested", "config.yaml"))

	c, err := Load()
	if err != nil {
		t.Fatalf("load missing file: %v", err)
	}
	if c.Listen != "127.0.0.1:8080" {
		t.Errorf("default listen = %q", c.Listen)
	}
	c.Upsert(Account{Name: "a", Endpoint: "http://x", AccessKey: "env:AK", SecretKey: "sk", DefaultBucket: "data"})
	c.Upsert(Account{Name: "b", Endpoint: "http://b"})
	c.Upsert(Account{Name: "a", Endpoint: "http://y", AccessKey: "env:AK", SecretKey: "sk2"}) // update in place
	if len(c.Accounts) != 2 {
		t.Fatalf("upsert added a duplicate: %d accounts", len(c.Accounts))
	}
	if err := c.Save(); err != nil {
		t.Fatalf("save: %v", err)
	}

	fi, err := os.Stat(Path())
	if err != nil {
		t.Fatal(err)
	}
	if perm := fi.Mode().Perm(); perm != 0o600 {
		t.Errorf("config mode = %o, want 600", perm)
	}

	c2, err := Load()
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	t.Setenv("AK", "resolved")
	a, err := c2.Account("a")
	if err != nil {
		t.Fatal(err)
	}
	if a.AccessKey != "resolved" {
		t.Errorf("env: indirection = %q", a.AccessKey)
	}
	if a.Endpoint != "http://y" || a.SecretKey != "sk2" {
		t.Errorf("account = %+v", *a)
	}
	if _, err := c2.Account("missing"); err == nil {
		t.Error("expected error for unknown account")
	}
	c2.Remove("a")
	if c2.Remove("a") {
		t.Error("second remove should report false")
	}
	if len(c2.Accounts) != 1 {
		t.Errorf("accounts left after remove: %d", len(c2.Accounts))
	}
}

func TestPath(t *testing.T) {
	t.Setenv("SCC_CONFIG", "/tmp/custom.yaml")
	if got := Path(); got != "/tmp/custom.yaml" {
		t.Errorf("SCC_CONFIG not honoured: %q", got)
	}
	t.Setenv("SCC_CONFIG", "")
	t.Setenv("XDG_CONFIG_HOME", "/tmp/xdg")
	if got := Path(); got != "/tmp/xdg/scc/config.yaml" {
		t.Errorf("XDG_CONFIG_HOME not honoured: %q", got)
	}
	t.Setenv("XDG_CONFIG_HOME", "")
	want := filepath.Join(mustHome(t), ".config", "scc", "config.yaml")
	if got := Path(); got != want {
		t.Errorf("default path = %q, want %q", got, want)
	}
}

func mustHome(t *testing.T) string {
	t.Helper()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home dir")
	}
	return home
}

func TestValidName(t *testing.T) {
	ok := []string{"minio", "r2", "my-bucket", "a_b.c", "A1", "x.y-z_1"}
	for _, n := range ok {
		if err := ValidName(n); err != nil {
			t.Errorf("ValidName(%q) = %v, want nil", n, err)
		}
	}
	bad := []string{"", ".", "..", "a/b", "a b", "a:b", "a@b", "中文", "café",
		strings.Repeat("x", 65)}
	for _, n := range bad {
		if err := ValidName(n); err == nil {
			t.Errorf("ValidName(%q) = nil, want error", n)
		}
	}
}

func TestExists(t *testing.T) {
	c := &Config{}
	c.Upsert(Account{Name: "a"})
	if !c.Exists("a") {
		t.Error("Exists(a) = false")
	}
	if c.Exists("b") {
		t.Error("Exists(b) = true")
	}
}

func TestSetDefaultBucket(t *testing.T) {
	c := &Config{}
	c.Upsert(Account{Name: "a"})
	if err := c.SetDefaultBucket("a", "data"); err != nil {
		t.Fatal(err)
	}
	if c.Accounts[0].DefaultBucket != "data" {
		t.Errorf("default = %q", c.Accounts[0].DefaultBucket)
	}
	if err := c.SetDefaultBucket("a", ""); err != nil {
		t.Fatal(err)
	}
	if c.Accounts[0].DefaultBucket != "" {
		t.Errorf("clear failed: %q", c.Accounts[0].DefaultBucket)
	}
	if err := c.SetDefaultBucket("ghost", "data"); err == nil {
		t.Error("expected error for unknown account")
	}
}

func TestExpand(t *testing.T) {
	t.Setenv("SCC_TEST_SECRET", "sccr3t")
	got, err := expand("env:SCC_TEST_SECRET")
	if err != nil || got != "sccr3t" {
		t.Errorf("expand = %q, %v", got, err)
	}
	if got, err := expand("plain"); err != nil || got != "plain" {
		t.Errorf("expand plain = %q, %v", got, err)
	}
	if _, err := expand("env:SCC_TEST_UNSET"); err == nil {
		t.Error("an unset variable should be an error, not an empty string")
	}
	if _, err := expand("env:"); err == nil {
		t.Error(`"env:" without a name should be an error`)
	}
}

func TestAccountResolvesEveryStringField(t *testing.T) {
	t.Setenv("SCC_TEST_BUCKET", "reports")
	t.Setenv("SCC_TEST_REGION", "eu-west-1")
	c := &Config{Accounts: []Account{{
		Name:          "a",
		Region:        "env:SCC_TEST_REGION",
		AccessKey:     "k",
		SecretKey:     "s",
		DefaultBucket: "env:SCC_TEST_BUCKET",
	}}}
	a, err := c.Account("a")
	if err != nil {
		t.Fatal(err)
	}
	if a.Region != "eu-west-1" || a.DefaultBucket != "reports" {
		t.Errorf("env: fields were not resolved: %+v", *a)
	}
	if raw, _ := c.Raw("a"); raw.DefaultBucket != "env:SCC_TEST_BUCKET" {
		t.Errorf("Raw resolved env: references: %+v", raw)
	}
	if _, ok := c.Raw("missing"); ok {
		t.Error("Raw found an unknown account")
	}
}

func TestAccountNamesTheMissingVariable(t *testing.T) {
	c := &Config{Accounts: []Account{{Name: "a", AccessKey: "k", SecretKey: "env:SCC_TEST_UNSET_SECRET"}}}
	_, err := c.Account("a")
	if err == nil || !strings.Contains(err.Error(), "SCC_TEST_UNSET_SECRET") || !strings.Contains(err.Error(), "secret_key") {
		t.Fatalf("error = %v, want the field and the variable name", err)
	}
}

func TestSaveReplacesAtomicallyAndKeepsTheOldFileOnFailure(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("SCC_CONFIG", filepath.Join(dir, "config.yaml"))
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	c.Upsert(Account{Name: "a", AccessKey: "k", SecretKey: "s"})
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(Path(), 0o644); err != nil {
		t.Fatal(err)
	}
	c.Upsert(Account{Name: "b"})
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(Path())
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode after save = %v, %v; want 600", info, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "config.yaml" {
		t.Fatalf("temporary files were left behind: %v", entries)
	}
	before, err := os.ReadFile(Path())
	if err != nil {
		t.Fatal(err)
	}

	// A directory that cannot be written must fail without touching the old file.
	if runtime.GOOS == "windows" {
		return // directory modes are not enforced there
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	c.Upsert(Account{Name: "c"})
	if err := c.Save(); err == nil {
		t.Fatal("saving into a read-only directory succeeded")
	}
	after, err := os.ReadFile(Path())
	if err != nil || string(after) != string(before) {
		t.Fatalf("failed save changed the configuration: %q, %v", after, err)
	}
}

func TestSaveWritesThroughASymlinkedConfig(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating symlinks needs extra privileges on Windows")
	}
	dotfiles := t.TempDir()
	target := filepath.Join(dotfiles, "scc.yaml")
	if err := os.WriteFile(target, []byte("accounts: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "config.yaml")
	// A relative link, as dotfile managers usually create them.
	rel, err := filepath.Rel(filepath.Dir(link), target)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(rel, link); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SCC_CONFIG", link)
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	c.Upsert(Account{Name: "a", AccessKey: "k", SecretKey: "s"})
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the symlink was replaced: %v, %v", fi, err)
	}
	data, err := os.ReadFile(target)
	if err != nil || !strings.Contains(string(data), "name: a") {
		t.Fatalf("the link target was not updated: %q, %v", data, err)
	}
	entries, err := os.ReadDir(dotfiles)
	if err != nil || len(entries) != 1 {
		t.Fatalf("temporary files left next to the target: %v, %v", entries, err)
	}
}

func TestSaveCreatesTheTargetOfADanglingSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating symlinks needs extra privileges on Windows")
	}
	target := filepath.Join(t.TempDir(), "scc.yaml")
	link := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SCC_CONFIG", link)
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	c.Upsert(Account{Name: "a", AccessKey: "k", SecretKey: "s"})
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the symlink was replaced: %v, %v", fi, err)
	}
	if data, err := os.ReadFile(target); err != nil || !strings.Contains(string(data), "name: a") {
		t.Fatalf("the missing target was not created: %q, %v", data, err)
	}
}
