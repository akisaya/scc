package config

import (
	"os"
	"path/filepath"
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
	bad := []string{"", ".", "..", "-h", "-minio", "a/b", "a b", "a:b", "a@b", "中文", "café",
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

// Saving after a CLI change keeps the comments of a hand-edited file next to
// the keys and accounts they were written for.
func TestSaveKeepsComments(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.yaml")
	t.Setenv("SCC_CONFIG", p)
	const original = `# scc config, edited by hand
listen: 127.0.0.1:8080 # local only
token: ""
accounts:
    # the lab MinIO
    - name: lab
      endpoint: http://10.0.0.5:9000
      access_key: k
      secret_key: env:LAB_SECRET # from the keychain
    # scratch account, safe to delete
    - name: scratch
      endpoint: http://127.0.0.1:9000
      access_key: k
      secret_key: s
`
	if err := os.WriteFile(p, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	// Remove the first account and change the other: comments follow by name.
	c.Remove("lab")
	if err := c.SetDefaultBucket("scratch", "data"); err != nil {
		t.Fatal(err)
	}
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	got := string(b)
	for _, want := range []string{"# scc config, edited by hand", "# local only", "# scratch account, safe to delete", "default_bucket: data"} {
		if !strings.Contains(got, want) {
			t.Errorf("saved file lost %q:\n%s", want, got)
		}
	}
	for _, gone := range []string{"the lab MinIO", "from the keychain"} {
		if strings.Contains(got, gone) {
			t.Errorf("comment %q of the removed account is still there:\n%s", gone, got)
		}
	}
}

// The file is replaced in one step, through a symlink when there is one, and
// no temporary file stays behind.
func TestSaveReplacesTheFileAtomically(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "dotfiles", "scc.yaml")
	if err := os.MkdirAll(filepath.Dir(real), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(real, []byte("listen: 127.0.0.1:9999\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "config.yaml")
	if err := os.Symlink(real, link); err != nil {
		t.Skip("symlinks unavailable:", err)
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
		t.Errorf("the symlink was replaced: %v", err)
	}
	b, _ := os.ReadFile(real)
	if !strings.Contains(string(b), "name: a") || !strings.Contains(string(b), "127.0.0.1:9999") {
		t.Errorf("target file = %q", b)
	}
	for _, d := range []string{dir, filepath.Dir(real)} {
		entries, _ := os.ReadDir(d)
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".scc-config-") {
				t.Errorf("temporary file %s left in %s", e.Name(), d)
			}
		}
	}
}

func TestServerResolvesEnv(t *testing.T) {
	c := &Config{Listen: "env:SCC_T_LISTEN", Token: "env:SCC_T_TOKEN"}
	t.Setenv("SCC_T_LISTEN", "127.0.0.1:9999")
	t.Setenv("SCC_T_TOKEN", "s3cret")
	listen, token, err := c.Server()
	if err != nil || listen != "127.0.0.1:9999" || token != "s3cret" {
		t.Errorf("Server() = %q, %q, %v", listen, token, err)
	}
	t.Setenv("SCC_T_TOKEN", "")
	if _, _, err := c.Server(); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Errorf("empty token variable: %v, want an error", err)
	}
	c.Token = "env:SCC_T_UNSET_TOKEN"
	if _, _, err := c.Server(); err == nil {
		t.Error("unset token variable: want an error")
	}
	if l, tok, err := (&Config{Listen: "127.0.0.1:1", Token: "plain"}).Server(); err != nil || l != "127.0.0.1:1" || tok != "plain" {
		t.Errorf("plain values = %q, %q, %v", l, tok, err)
	}
}
