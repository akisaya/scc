package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWindowsAbsoluteCopyPaths(t *testing.T) {
	for _, forwardSlashes := range []bool{false, true} {
		name := "backslashes"
		if forwardSlashes {
			name = "forward slashes"
		}
		t.Run(name, func(t *testing.T) {
			mock := newS3Mock(t, []string{"download.txt"}, false)
			root := t.TempDir()
			src := filepath.Join(root, "upload.txt")
			if err := os.WriteFile(src, []byte("local payload"), 0o600); err != nil {
				t.Fatal(err)
			}
			dst := filepath.Join(root, "new-directory") + `\`
			if forwardSlashes {
				src, dst = filepath.ToSlash(src), filepath.ToSlash(dst)
			}
			if _, _, err := runCLI(t, "cp", src, "local:/uploaded.txt"); err != nil {
				t.Fatal(err)
			}
			if _, _, err := runCLI(t, "cp", "local:/download.txt", dst); err != nil {
				t.Fatal(err)
			}
			body, err := os.ReadFile(filepath.Join(root, "new-directory", "download.txt"))
			if err != nil || string(body) != "payload" {
				t.Fatalf("download = %q, %v", body, err)
			}
			mock.mu.Lock()
			defer mock.mu.Unlock()
			if mock.objects["uploaded.txt"] != "local payload" {
				t.Fatalf("upload = %q", mock.objects["uploaded.txt"])
			}
		})
	}
}

func TestWindowsSingleLetterAccountPath(t *testing.T) {
	if isS3("C:/data/a.txt") || isS3(`C:\data\a.txt`) {
		t.Fatal("drive paths are remote")
	}
	if !isS3("c://bucket/a.txt") {
		t.Fatal("explicit single-letter account is local")
	}
	_, _, err := runCLI(t, "get", "local:/a.txt", "c://bucket/a.txt")
	if err == nil || !strings.Contains(err.Error(), "local path") {
		t.Fatalf("S3 destination accepted as local: %v", err)
	}
}
