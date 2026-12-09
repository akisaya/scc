package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"mime"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/akisaya/scc/internal/s3x"
)

func cpCmd(args []string) error {
	fs := flag.NewFlagSet("cp", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	recursive := fs.Bool("r", false, "copy recursively")
	prefixMode := fs.Bool("p", false, "treat the S3 source as a raw prefix")
	skipExisting := fs.Bool("skip-existing", false, "keep existing destination files or objects")
	if err := parseCommandFlags(fs, "cp", args); err != nil {
		return err
	}
	if fs.NArg() != 2 {
		return usagef("usage: scc cp [-p] [-r] [--skip-existing] <src> <dst>")
	}
	src, dst := fs.Arg(0), fs.Arg(1)
	if *prefixMode && !isS3(src) {
		return usagef("cp -p requires an S3 source")
	}
	switch {
	case isS3(src) && isS3(dst):
		return cpS3ToS3(src, dst, *recursive, *prefixMode, *skipExisting)
	case isS3(src):
		return cpS3ToLocal(src, dst, *recursive, *prefixMode, *skipExisting)
	case isS3(dst):
		return cpLocalToS3(src, dst, *recursive, *skipExisting)
	default:
		return usagef("one side must be <account>://bucket/key")
	}
}

func cpS3ToLocal(src, dst string, recursive, prefixMode, skipExisting bool) (err error) {
	c, t, err := withTarget(src)
	if err != nil {
		return err
	}
	if t.bucket == "" {
		return noBucket(src, t)
	}
	ctx := ctx()
	// HEAD shares the permission used by GET, so copying a file needs no listing access.
	selected, err := resolveSource(t.key, prefixMode, func() (s3x.Object, error) {
		return c.Lookup(ctx, t.bucket, t.key)
	})
	if err != nil {
		return err
	}

	if selected.object != nil {
		target := dst
		if fi, err := os.Stat(dst); (err == nil && fi.IsDir()) || strings.HasSuffix(dst, "/") || strings.HasSuffix(dst, string(os.PathSeparator)) {
			target = filepath.Join(dst, path.Base(t.key))
		}
		progress := newTransfer("downloaded", 1)
		defer func() { progress.finish(err) }()
		return download(ctx, c, t.bucket, *selected.object, target, skipExisting, progress)
	}
	if !prefixMode && !recursive {
		if _, err := listSource(ctx, c, t.bucket, src, selected, false, false, 1); err != nil {
			return err
		}
		return fmt.Errorf("source %q is not a file; pass -r to download directory contents", src)
	}

	l, err := listSource(ctx, c, t.bucket, src, selected, recursive, prefixMode, 0)
	if err != nil {
		return err
	}
	base := selected.prefix
	if prefixMode {
		base = parentPrefix(base)
	}
	targets, err := downloadTargets(l.Objects, base, dst)
	if err != nil {
		return err
	}
	progress := newTransfer("downloaded", len(targets))
	defer func() { progress.finish(err) }()
	if len(targets) == 0 {
		noFilesSelected(src, l, prefixMode)
	}
	tried := 0
	for _, o := range l.Objects {
		if strings.HasSuffix(o.Key, "/") {
			continue
		}
		tried++
		if err := download(ctx, c, t.bucket, o, targets[o.Key], skipExisting, progress); err != nil {
			return transferFailed(fullKey(t, o.Key), err, len(targets)-tried)
		}
	}
	return nil
}

// noFilesSelected explains an empty selection: prefix mode has nothing that
// matches, directory mode found a directory without files in it.
func noFilesSelected(name string, l *s3x.Listing, prefixMode bool) {
	if prefixMode {
		noMatchingFiles(name, l)
	} else if l.FolderMarker != nil {
		fmt.Fprintf(os.Stderr, "empty directory: %s\n", name)
	}
}

// Check the complete mapping before downloading: S3 keys can collide when
// represented as local paths, especially a file and a same-named directory.
func downloadTargets(objects []s3x.Object, base, dst string) (map[string]string, error) {
	targets := make(map[string]string)
	keys := make(map[string]string)
	for _, o := range objects {
		if strings.HasSuffix(o.Key, "/") {
			continue
		}
		rel := filepath.FromSlash(strings.TrimPrefix(o.Key, base))
		if !filepath.IsLocal(rel) || filepath.Clean(rel) == "." {
			return nil, fmt.Errorf("object %q cannot be mapped inside destination %q", o.Key, dst)
		}
		target := filepath.Join(dst, rel)
		if other, ok := keys[foldPath(target)]; ok {
			return nil, fmt.Errorf("objects %q and %q map to the same local path%s", other, o.Key, caseNote(other, o.Key))
		}
		targets[o.Key], keys[foldPath(target)] = target, o.Key
	}
	for _, o := range objects {
		target, ok := targets[o.Key]
		if !ok {
			continue
		}
		for dir := filepath.Dir(target); ; dir = filepath.Dir(dir) {
			if other, ok := keys[foldPath(dir)]; ok {
				return nil, fmt.Errorf("local file/directory conflict between objects %q and %q", other, o.Key)
			}
			if dir == filepath.Dir(dir) {
				break
			}
		}
	}
	return targets, nil
}

func download(ctx context.Context, c *s3x.Client, bucket string, object s3x.Object, dst string, skipExisting bool, progress *transfer) error {
	if skipExisting {
		exists, err := localFileExists(dst)
		if err != nil {
			return err
		}
		if exists {
			progress.skip(dst)
			return nil
		}
	}
	progress.begin(object.Key, object.Size)
	out, err := c.Get(ctx, bucket, object.Key)
	if err != nil {
		return err
	}
	defer out.Body.Close()
	expected := out.ContentLength
	if expected == nil || *expected < 0 {
		// Chunked responses still have the length obtained from HEAD or listing.
		expected = &object.Size
	}
	n, err := saveDownload(dst, out.Body, expected, progress, skipExisting)
	if errors.Is(err, errDestinationExists) {
		progress.skip(dst)
		return nil
	}
	if err != nil {
		return err
	}
	progress.success(object.Key, dst, n)
	return nil
}

func cpLocalToS3(src, dst string, recursive, skipExisting bool) (err error) {
	c, t, err := withTarget(dst)
	if err != nil {
		return err
	}
	if t.bucket == "" {
		return noBucket(dst, t)
	}
	ctx := ctx()

	fi, err := os.Stat(src)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		if !fi.Mode().IsRegular() {
			return fmt.Errorf("source %q is not a regular file", src)
		}
		// err is the named result the deferred summary reads; do not shadow it.
		var key string
		key, err = destinationKey(ctx, c, t.bucket, t.key, filepath.Base(src))
		if err != nil {
			return err
		}
		progress := newTransfer("uploaded", 1)
		defer func() { progress.finish(err) }()
		return upload(ctx, c, t.bucket, key, src, skipExisting, progress)
	}
	if !recursive {
		return fmt.Errorf("%s is a directory; pass -r to upload its contents", src)
	}
	type job struct {
		path, key string
	}
	var jobs []job
	walkRoot, err := filepath.EvalSymlinks(src)
	if err != nil {
		return err
	}
	err = filepath.WalkDir(walkRoot, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := os.Stat(p)
		if err != nil {
			return fmt.Errorf("read upload source %q: %w", p, err)
		}
		if info.IsDir() && d.Type()&os.ModeSymlink != 0 {
			fmt.Fprintf(os.Stderr, "skipped directory symlink %q (not traversed)\n", p)
			return nil
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("source %q is not a regular file", p)
		}
		rel, err := filepath.Rel(walkRoot, p)
		if err != nil {
			return err
		}
		key := joinKey(t.key, filepath.ToSlash(rel))
		jobs = append(jobs, job{filepath.Join(src, rel), key})
		return nil
	})
	if err != nil {
		return err
	}
	progress := newTransfer("uploaded", len(jobs))
	defer func() { progress.finish(err) }()
	for i, job := range jobs {
		if err := upload(ctx, c, t.bucket, job.key, job.path, skipExisting, progress); err != nil {
			return transferFailed(job.path, err, len(jobs)-i-1)
		}
	}
	return nil
}

func upload(ctx context.Context, c *s3x.Client, bucket, key, src string, skipExisting bool, progress *transfer) error {
	if skipExisting {
		exists, err := c.Exists(ctx, bucket, key)
		if err != nil {
			return err
		}
		if exists {
			progress.skip(key)
			return nil
		}
	}
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("source %q is not a regular file", src)
	}
	size := info.Size()
	progress.begin(key, size)
	ct := mime.TypeByExtension(filepath.Ext(src))
	if err := c.Put(ctx, bucket, key, &progressSeeker{f, progress}, size, ct); err != nil {
		return err
	}
	progress.success(src, key, size)
	return nil
}

func cpS3ToS3(src, dst string, recursive, prefixMode, skipExisting bool) (err error) {
	sc, st, err := withTarget(src)
	if err != nil {
		return err
	}
	dc, dt, err := withTarget(dst)
	if err != nil {
		return err
	}
	if st.bucket == "" {
		return noBucket(src, st)
	}
	if dt.bucket == "" {
		return noBucket(dst, dt)
	}
	if st.acct != dt.acct {
		return errors.New("cross-account copy is not supported; download and upload instead")
	}
	ctx := ctx()
	selected, err := resolveSource(st.key, prefixMode, func() (s3x.Object, error) {
		return sc.Lookup(ctx, st.bucket, st.key)
	})
	if err != nil {
		return err
	}

	if selected.object != nil {
		var key string
		key, err = destinationKey(ctx, dc, dt.bucket, dt.key, path.Base(st.key))
		if err != nil {
			return err
		}
		if dt.bucket == st.bucket && key == st.key {
			return usagef("source and destination are the same object: %s://%s/%s", st.acct, st.bucket, key)
		}
		progress := newTransfer("copied", 1)
		defer func() { progress.finish(err) }()
		return copyRemote(ctx, dc, st, dt, *selected.object, key, skipExisting, progress)
	}
	if !prefixMode && !recursive {
		if _, err := listSource(ctx, sc, st.bucket, src, selected, false, false, 1); err != nil {
			return err
		}
		return fmt.Errorf("source %q is not a file; pass -r to copy directory contents", src)
	}

	l, err := listSource(ctx, sc, st.bucket, src, selected, recursive, prefixMode, 0)
	if err != nil {
		return err
	}
	base := selected.prefix
	if prefixMode {
		base = parentPrefix(base)
	}
	total := 0
	for _, o := range l.Objects {
		if !strings.HasSuffix(o.Key, "/") {
			total++
		}
	}
	// Copying a directory onto itself rewrites every object in place: AWS
	// rejects each copy, other services report a copy that changed nothing.
	if dt.bucket == st.bucket {
		for _, o := range l.Objects {
			if !strings.HasSuffix(o.Key, "/") && joinKey(dt.key, strings.TrimPrefix(o.Key, base)) == o.Key {
				return usagef("source and destination are the same objects (%s maps onto itself); copy to another directory", fullKey(st, o.Key))
			}
		}
	}
	progress := newTransfer("copied", total)
	defer func() { progress.finish(err) }()
	if total == 0 {
		noFilesSelected(src, l, prefixMode)
	}
	tried := 0
	for _, o := range l.Objects {
		if strings.HasSuffix(o.Key, "/") {
			continue
		}
		tried++
		rel := strings.TrimPrefix(o.Key, base)
		key := joinKey(dt.key, rel)
		if err := copyRemote(ctx, dc, st, dt, o, key, skipExisting, progress); err != nil {
			return transferFailed(fullKey(st, o.Key), err, total-tried)
		}
	}
	return nil
}

// destinationKey is where a single file goes. A destination ending in "/" (or
// the bucket root) keeps the file's name. One without the slash that names an
// existing directory gets the file inside it, as cp does locally; otherwise
// "put a.txt acct:/docs" would add an object "docs" that hides the directory
// from "ls acct:/docs". An object of that name still wins, as it does for ls,
// get and rm, and so does a destination that names nothing yet.
func destinationKey(ctx context.Context, c *s3x.Client, bucket, key, name string) (string, error) {
	if key == "" || strings.HasSuffix(key, "/") {
		return joinKey(key, name), nil
	}
	dir, err := c.IsDir(ctx, bucket, key)
	if s3x.IsForbidden(err) {
		// A key that may be written but not listed is used as given.
		return key, nil
	}
	if err != nil || !dir {
		return key, err
	}
	exists, err := c.Exists(ctx, bucket, key)
	if err != nil || exists {
		return key, err
	}
	return joinKey(key, name), nil
}

func copyRemote(ctx context.Context, dc *s3x.Client, src, dst target, object s3x.Object, key string, skipExisting bool, progress *transfer) error {
	if skipExisting {
		exists, err := dc.Exists(ctx, dst.bucket, key)
		if err != nil {
			return err
		}
		if exists {
			progress.skip(key)
			return nil
		}
	}
	progress.beginCopy(object.Key, object.Size)
	if err := dc.Copy(ctx, dst.bucket, key, s3x.Ref{Account: src.acct, Bucket: src.bucket, Key: object.Key}); err != nil {
		return err
	}
	progress.success(src.acct+"://"+src.bucket+"/"+object.Key, dst.acct+"://"+dst.bucket+"/"+key, object.Size)
	return nil
}

// foldPath is the form of a local path that the file system compares. macOS
// (by default) and Windows ignore case, so "A.txt" and "a.txt" are one file
// there and the second download would silently replace the first.
func foldPath(p string) string {
	if caseInsensitiveFS {
		return strings.ToLower(p)
	}
	return p
}

var caseInsensitiveFS = runtime.GOOS == "darwin" || runtime.GOOS == "windows"

func caseNote(a, b string) string {
	if a != b && strings.EqualFold(a, b) {
		return " (this file system does not tell upper and lower case apart)"
	}
	return ""
}

// transferFailed names the object a multi-file transfer stopped at and the
// files it did not get to; the SDK's error alone ("unexpected EOF") says
// neither.
func transferFailed(name string, err error, left int) error {
	if left > 0 {
		return fmt.Errorf("%s: %w (%d more file(s) not attempted)", name, err, left)
	}
	return fmt.Errorf("%s: %w", name, err)
}

func fullKey(t target, key string) string { return t.acct + "://" + t.bucket + "/" + key }

func joinKey(a, b string) string {
	a = strings.TrimSuffix(a, "/")
	b = strings.TrimPrefix(b, "/")
	if a == "" {
		return b
	}
	return a + "/" + b
}
