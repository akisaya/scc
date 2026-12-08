package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/akisaya/scc/internal/config"
)

func TestDownloadDoesNotOverwriteConcurrentFile(t *testing.T) {
	for _, command := range []string{"get", "cp"} {
		t.Run(command, func(t *testing.T) {
			mock := newS3Mock(t, []string{"a.txt"}, false)
			dir := t.TempDir()
			dst := filepath.Join(dir, "a.txt")
			mock.mu.Lock()
			mock.onGet = func() {
				deadline := time.Now().Add(5 * time.Second)
				for time.Now().Before(deadline) {
					parts, err := filepath.Glob(filepath.Join(dir, ".scc-download-*.part"))
					if err != nil {
						t.Error(err)
						return
					}
					if len(parts) > 0 {
						if err := os.WriteFile(dst, []byte("new local contents"), 0o640); err != nil {
							t.Error(err)
						}
						return
					}
					time.Sleep(5 * time.Millisecond)
				}
				t.Error("download never created its temporary file")
			}
			mock.mu.Unlock()
			out, summary, err := runCLI(t, command, "local:/a.txt", dst, "--skip-existing")
			if err != nil {
				t.Fatal(err)
			}
			body, err := os.ReadFile(dst)
			if err != nil || string(body) != "new local contents" {
				t.Fatalf("concurrent file = %q, error = %v", body, err)
			}
			if out != "" || !strings.Contains(summary, "downloaded 0 file(s), 0B; skipped 1") {
				t.Fatalf("output = %q, summary = %q", out, summary)
			}
			parts, err := filepath.Glob(filepath.Join(dir, ".scc-download-*.part"))
			if err != nil || len(parts) != 0 {
				t.Fatalf("temporary files = %v, error = %v", parts, err)
			}
		})
	}
}

func TestAccountArgumentsRejectExtras(t *testing.T) {
	for _, args := range [][]string{
		{"accounts", "add", "alpha", "-access-key", "new", "-secret-key", "s", "unexpected", "-default-bucket", "data"},
		{"accounts", "rm", "alpha", "beta"},
		{"accounts", "list", "extra"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			t.Setenv("SCC_CONFIG", filepath.Join(t.TempDir(), "config.yaml"))
			cfg, err := config.Load()
			if err != nil {
				t.Fatal(err)
			}
			cfg.Upsert(config.Account{Name: "alpha", AccessKey: "k", SecretKey: "s"})
			cfg.Upsert(config.Account{Name: "beta", AccessKey: "k", SecretKey: "s"})
			if err := cfg.Save(); err != nil {
				t.Fatal(err)
			}
			before, err := os.ReadFile(config.Path())
			if err != nil {
				t.Fatal(err)
			}
			out, _, err := runCLI(t, args...)
			if err == nil || out != "" {
				t.Errorf("invalid arguments succeeded: output=%q, error=%v", out, err)
			}
			after, err := os.ReadFile(config.Path())
			if err != nil || !bytes.Equal(before, after) {
				t.Fatalf("invalid arguments changed configuration: %v", err)
			}
		})
	}
}

func TestDownloadBucketRoot(t *testing.T) {
	for _, command := range []string{"get", "cp"} {
		for _, source := range []string{"local:", "local://b", "local://b/"} {
			t.Run(command+"/"+source, func(t *testing.T) {
				newS3Mock(t, []string{"a.txt", "docs/b.txt", "empty/"}, false)
				dst := t.TempDir()
				_, summary, err := runCLI(t, command, "-r", source, dst)
				if err != nil {
					t.Fatal(err)
				}
				for _, key := range []string{"a.txt", "docs/b.txt"} {
					body, err := os.ReadFile(filepath.Join(dst, filepath.FromSlash(key)))
					if err != nil || string(body) != "payload" {
						t.Errorf("root download %q = %q, error = %v", key, body, err)
					}
				}
				if !strings.Contains(summary, "downloaded 2 file(s), 14B") {
					t.Error(summary)
				}
			})
		}
	}
}

func TestWindowsDrivePathClassification(t *testing.T) {
	for _, path := range []string{`C:\data\a.txt`, `D:\out\`, `C:\data\a.txt:stream`} {
		if isS3(path) {
			t.Errorf("Windows path %q was classified as S3", path)
		}
	}
	if runtime.GOOS == "windows" && isS3("C:/data/a.txt") {
		t.Error("forward-slash Windows path was classified as S3")
	}
	for _, path := range []string{"c://bucket/key", "c:", "minio:/docs/a.txt", "a:b"} {
		if !isS3(path) {
			t.Errorf("S3 reference %q was classified as local", path)
		}
	}
}

func TestRecursiveUploadFileSymlink(t *testing.T) {
	for _, command := range []string{"put", "cp"} {
		t.Run(command, func(t *testing.T) {
			mock := newS3Mock(t, nil, false)
			root := t.TempDir()
			if err := os.Mkdir(filepath.Join(root, "tree"), 0o755); err != nil {
				t.Fatal(err)
			}
			payload := "target-content:" + strings.Repeat("x", 64)
			if err := os.WriteFile(filepath.Join(root, "target.txt"), []byte(payload), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("../target.txt", filepath.Join(root, "tree", "alias.txt")); err != nil {
				t.Skipf("symlinks unavailable: %v", err)
			}
			_, summary, err := runCLI(t, command, "-r", filepath.Join(root, "tree"), "local:/upload/")
			if err != nil {
				t.Fatal(err)
			}
			mock.mu.Lock()
			defer mock.mu.Unlock()
			if mock.objects["upload/alias.txt"] != payload {
				t.Fatalf("uploaded symlink body = %q", mock.objects["upload/alias.txt"])
			}
			if !strings.Contains(summary, "uploaded 1 file(s), 79B") {
				t.Error(summary)
			}
		})
	}
}

func TestRecursiveUploadDirectorySymlinks(t *testing.T) {
	for _, command := range []string{"put", "cp"} {
		t.Run(command, func(t *testing.T) {
			mock := newS3Mock(t, nil, false)
			root := t.TempDir()
			for _, dir := range []string{"tree", "outside"} {
				if err := os.Mkdir(filepath.Join(root, dir), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(root, "tree", "a.txt"), []byte("alpha"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, "outside", "b.txt"), []byte("beta"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("../outside", filepath.Join(root, "tree", "child-link")); err != nil {
				t.Skipf("symlinks unavailable: %v", err)
			}
			if err := os.Symlink(".", filepath.Join(root, "tree", "cycle")); err != nil {
				t.Skipf("symlinks unavailable: %v", err)
			}
			if err := os.Symlink("tree", filepath.Join(root, "entry-link")); err != nil {
				t.Skipf("symlinks unavailable: %v", err)
			}
			_, summary, err := runCLI(t, command, "-r", filepath.Join(root, "entry-link"), "local:/upload/")
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(summary, "skipped directory symlink") || !strings.Contains(summary, "uploaded 1 file(s), 5B") {
				t.Error(summary)
			}
			mock.mu.Lock()
			defer mock.mu.Unlock()
			if !reflect.DeepEqual(mock.objects, map[string]string{"upload/a.txt": "alpha"}) {
				t.Errorf("directory symlinks were traversed: %v", mock.objects)
			}
		})
	}
}

func TestAccountAddInterspersedFlags(t *testing.T) {
	t.Setenv("SCC_CONFIG", filepath.Join(t.TempDir(), "config.yaml"))
	_, _, err := runCLI(t, "accounts", "add", "-region", "eu-west-1", "alpha", "-access-key", "k", "-secret-key", "s", "-default-bucket", "data", "-endpoint", "http://localhost:19000")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	account, err := cfg.Account("alpha")
	if err != nil {
		t.Fatal(err)
	}
	if account.Region != "eu-west-1" || account.DefaultBucket != "data" || !account.PathStyle {
		t.Fatalf("flags did not apply: region=%q, bucket=%q, path-style=%t", account.Region, account.DefaultBucket, account.PathStyle)
	}
}

func TestAccountNameLookingLikeFlagIsRejected(t *testing.T) {
	t.Setenv("SCC_CONFIG", filepath.Join(t.TempDir(), "config.yaml"))
	// The "--" terminator still delivers "-h" as a literal name; it is the name
	// rule, not flag parsing, that rejects it now.
	_, _, err := runCLI(t, "accounts", "add", "-access-key", "k", "-secret-key", "s", "--", "-h")
	if err == nil {
		t.Fatal(`account name "-h" was accepted`)
	}
	if !strings.Contains(err.Error(), "must not start with '-'") {
		t.Fatalf("unexpected error: %v", err)
	}
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Exists("-h") {
		t.Fatal("rejected account was still stored")
	}
}

func TestCopyBucketRootToS3(t *testing.T) {
	mock := newS3Mock(t, []string{"a.txt", "docs/b.txt", "empty/"}, false)
	_, summary, err := runCLI(t, "cp", "-r", "local://b/", "local:/copied/")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(summary, "copied 2 file(s), 14B") {
		t.Error(summary)
	}
	mock.mu.Lock()
	defer mock.mu.Unlock()
	for _, key := range []string{"copied/a.txt", "copied/docs/b.txt"} {
		if mock.objects[key] != "payload" {
			t.Errorf("missing copied root file %q", key)
		}
	}
	if len(mock.deletes) != 0 {
		t.Fatal("root copy deleted source data")
	}
}

func TestEmptyBucketDownloadAndRootRequiresRecursion(t *testing.T) {
	newS3Mock(t, nil, false)
	dst := t.TempDir()
	_, summary, err := runCLI(t, "get", "-r", "local:", dst)
	if err != nil || !strings.Contains(summary, "downloaded 0 file(s), 0B") {
		t.Fatalf("empty root = %q, %v", summary, err)
	}
	_, _, err = runCLI(t, "get", "local:", dst)
	if err == nil || !strings.Contains(err.Error(), "pass -r") {
		t.Fatalf("non-recursive root error = %v", err)
	}
}

func TestBrokenUploadSymlinkFailsBeforeWriting(t *testing.T) {
	mock := newS3Mock(t, nil, false)
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("alpha"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("missing-target", filepath.Join(root, "z-broken")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	_, _, err := runCLI(t, "put", "-r", root, "local:/upload/")
	if err == nil || !strings.Contains(err.Error(), "read upload source") {
		t.Fatalf("error = %v", err)
	}
	mock.mu.Lock()
	defer mock.mu.Unlock()
	if len(mock.writes) != 0 {
		t.Fatalf("preflight failure still uploaded files: %v", mock.writes)
	}
}

func TestExplicitBucketReferencesInLocalArguments(t *testing.T) {
	for _, args := range [][]string{
		{"get", "local:/a.txt", "c://bucket/a.txt"},
		{"put", "c://bucket/a.txt", "local:/out/"},
	} {
		_, _, err := runCLI(t, args...)
		if err == nil || !strings.Contains(err.Error(), "local path") {
			t.Fatalf("explicit bucket reference accepted as local: %v", err)
		}
	}
}
