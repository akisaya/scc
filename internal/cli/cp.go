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
	"time"

	"github.com/akisaya/scc/internal/s3x"
)

func cpCmd(args []string) error {
	fs := flag.NewFlagSet("cp", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	recursive := fs.Bool("r", false, "copy recursively")
	prefixMode := fs.Bool("p", false, "treat the S3 source as a raw prefix")
	skipExisting := fs.Bool("skip-existing", false, "keep existing destination files or objects")
	jobs := jobsFlag(fs)
	if err := parseCommandFlags(fs, "cp", args, "j"); err != nil {
		return err
	}
	if fs.NArg() != 2 {
		return usagef("usage: scc cp [-p] [-r] [-j N] [--skip-existing] <src> <dst>")
	}
	if err := checkJobs(*jobs); err != nil {
		return err
	}
	return transferCmd("cp", fs.Arg(0), fs.Arg(1), transferOptions{
		recursive: *recursive, prefixMode: *prefixMode, skipExisting: *skipExisting, jobs: *jobs,
	})
}

// transferOptions are the choices cp, get, put and mv share.
type transferOptions struct {
	recursive, prefixMode, skipExisting bool
	// move deletes each source once it has been transferred. mv never sets
	// skipExisting with it: a skipped file must keep its source.
	move bool
	jobs int // files transferred at once
}

func (o transferOptions) action(verb string) string {
	if o.move {
		return "moved"
	}
	return verb
}

// transferCmd picks the direction from the kind of each side.
func transferCmd(command, src, dst string, o transferOptions) error {
	if o.prefixMode && !isS3(src) {
		return usagef("%s -p requires an S3 source", command)
	}
	switch {
	case isS3(src) && isS3(dst):
		return cpS3ToS3(src, dst, o)
	case isS3(src):
		return cpS3ToLocal(src, dst, o)
	case isS3(dst):
		return cpLocalToS3(src, dst, o)
	default:
		return usagef("one side must be <account>://bucket/key")
	}
}

func cpS3ToLocal(src, dst string, o transferOptions) (err error) {
	c, t, err := withTarget(src)
	if err != nil {
		return err
	}
	if t.bucket == "" {
		return noBucket(src, t)
	}
	ctx := ctx()
	// HEAD shares the permission used by GET, so copying a file needs no listing access.
	selected, err := resolveSource(t.key, o.prefixMode, func() (s3x.Object, error) {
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
		progress := newTransfer(o.action("downloaded"), 1, selected.object.Size)
		defer func() { progress.finish(err) }()
		if err = download(ctx, c, t.bucket, *selected.object, target, o.skipExisting, progress); err != nil {
			return err
		}
		if o.move {
			err = removeObject(ctx, c, t.bucket, t.key, target)
		}
		return err
	}
	if !o.prefixMode && !o.recursive {
		if _, err := listSource(ctx, c, t.bucket, src, selected, false, false, 1); err != nil {
			return err
		}
		return fmt.Errorf("source %q is not a file; pass -r to download directory contents", src)
	}

	l, err := listSource(ctx, c, t.bucket, src, selected, o.recursive, o.prefixMode, 0)
	if err != nil {
		return err
	}
	base := selected.prefix
	if o.prefixMode {
		base = parentPrefix(base)
	}
	targets, err := downloadTargets(l.Objects, base, dst)
	if err != nil {
		return err
	}
	var dirs map[string]string
	if o.move {
		if dirs, err = markerDirs(l, base, dst); err != nil {
			return err
		}
	}
	files, size := filesOf(l)
	progress := newTransfer(o.action("downloaded"), len(files), size)
	defer func() { progress.finish(err) }()
	if len(files) == 0 {
		noFilesSelected(src, l, o.prefixMode)
	}
	failures, notStarted := runJobs(ctx, o.jobs, len(files), func(i int) error {
		object := files[i]
		err := download(ctx, c, t.bucket, object, targets[object.Key], o.skipExisting, progress)
		if err == nil && o.move {
			err = removeObject(ctx, c, t.bucket, object.Key, targets[object.Key])
		}
		return err
	})
	if err = jobsFailed(progress, failures, func(i int) string { return fullKey(t, files[i].Key) }, notStarted); err != nil {
		return err
	}
	// The folder placeholders go last, once every file is out of them. They
	// hold no data; an empty directory takes their place.
	for key, dir := range dirs {
		if err = os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		if err = removeObject(ctx, c, t.bucket, key, dir); err != nil {
			return err
		}
	}
	return nil
}

// filesOf returns the listed objects that are files, not folder placeholders,
// and their total size.
func filesOf(l *s3x.Listing) ([]s3x.Object, int64) {
	var files []s3x.Object
	var size int64
	for _, o := range l.Objects {
		if !strings.HasSuffix(o.Key, "/") {
			files = append(files, o)
			size += o.Size
		}
	}
	return files, size
}

// markersOf returns the folder placeholders in a listing, the listed
// directory's own one included.
func markersOf(l *s3x.Listing) []s3x.Object {
	var markers []s3x.Object
	if l.FolderMarker != nil {
		markers = append(markers, *l.FolderMarker)
	}
	for _, o := range l.Objects {
		if strings.HasSuffix(o.Key, "/") {
			markers = append(markers, o)
		}
	}
	return markers
}

// markerDirs maps each folder placeholder of a moved directory to the local
// directory that replaces it.
func markerDirs(l *s3x.Listing, base, dst string) (map[string]string, error) {
	dirs := map[string]string{}
	for _, m := range markersOf(l) {
		rel := filepath.FromSlash(strings.TrimPrefix(m.Key, base))
		if rel != "" && !filepath.IsLocal(rel) {
			return nil, fmt.Errorf("folder %q cannot be mapped inside destination %q", m.Key, dst)
		}
		dirs[m.Key] = filepath.Join(dst, rel)
	}
	return dirs, nil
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
			progress.skip(nil, dst)
			return nil
		}
	}
	it := progress.begin(object.Key, object.Size)
	defer progress.end(it)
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
	n, err := saveDownload(dst, out.Body, expected, it, skipExisting)
	if errors.Is(err, errDestinationExists) {
		progress.skip(it, dst)
		return nil
	}
	if err != nil {
		return err
	}
	progress.success(it, object.Key, dst, n)
	return nil
}

// removeObject deletes a moved object once its copy at dst is in place. The
// delete runs even after Ctrl-C, so a file that was copied is also moved and
// a move never leaves a file in both places it could have avoided.
func removeObject(ctx context.Context, c *s3x.Client, bucket, key, dst string) error {
	dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if err := c.Delete(dctx, bucket, key); err != nil {
		return fmt.Errorf("copied to %s but could not delete the source: %w", dst, err)
	}
	return nil
}

func removeFile(path, dst string) error {
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("uploaded to %s but could not delete the source: %w", dst, err)
	}
	return nil
}

func cpLocalToS3(src, dst string, o transferOptions) (err error) {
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
		progress := newTransfer(o.action("uploaded"), 1, fi.Size())
		defer func() { progress.finish(err) }()
		if err = upload(ctx, c, t.bucket, key, src, o.skipExisting, progress); err != nil {
			return err
		}
		if o.move {
			err = removeFile(src, fullKey(t, key))
		}
		return err
	}
	if !o.recursive {
		return fmt.Errorf("%s is a directory; pass -r to upload its contents", src)
	}
	type job struct {
		path, key string
	}
	var jobs []job
	var dirs []string
	var size int64
	walkRoot, err := filepath.EvalSymlinks(src)
	if err != nil {
		return err
	}
	err = filepath.WalkDir(walkRoot, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(walkRoot, p)
		if err != nil {
			return err
		}
		if d.IsDir() {
			dirs = append(dirs, filepath.Join(src, rel))
			return nil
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
		key := joinKey(t.key, filepath.ToSlash(rel))
		jobs = append(jobs, job{filepath.Join(src, rel), key})
		size += info.Size()
		return nil
	})
	if err != nil {
		return err
	}
	progress := newTransfer(o.action("uploaded"), len(jobs), size)
	defer func() { progress.finish(err) }()
	failures, notStarted := runJobs(ctx, o.jobs, len(jobs), func(i int) error {
		j := jobs[i]
		err := upload(ctx, c, t.bucket, j.key, j.path, o.skipExisting, progress)
		if err == nil && o.move {
			err = removeFile(j.path, fullKey(t, j.key))
		}
		return err
	})
	if err = jobsFailed(progress, failures, func(i int) string { return jobs[i].path }, notStarted); err != nil {
		return err
	}
	if o.move && len(jobs) > 0 {
		removeEmptyDirs(src, dirs)
	}
	return nil
}

// removeEmptyDirs removes the directories a move emptied, deepest first. One
// that still holds something, such as a symlink that was not followed, stays
// with its parents. A symlinked source directory keeps its target: only the
// link was named, and Unix mv would move the link itself.
func removeEmptyDirs(src string, dirs []string) {
	keepRoot := false
	if fi, err := os.Lstat(src); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		keepRoot = true
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		if keepRoot && dirs[i] == filepath.Join(src, ".") {
			continue
		}
		os.Remove(dirs[i])
	}
}

func upload(ctx context.Context, c *s3x.Client, bucket, key, src string, skipExisting bool, progress *transfer) error {
	if skipExisting {
		exists, err := c.Exists(ctx, bucket, key)
		if err != nil {
			return err
		}
		if exists {
			progress.skip(nil, key)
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
	it := progress.begin(key, size)
	defer progress.end(it)
	ct := mime.TypeByExtension(filepath.Ext(src))
	if err := c.Put(ctx, bucket, key, f, size, ct, it.add); err != nil {
		return err
	}
	progress.success(it, src, key, size)
	return nil
}

func cpS3ToS3(src, dst string, o transferOptions) (err error) {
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
	selected, err := resolveSource(st.key, o.prefixMode, func() (s3x.Object, error) {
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
		progress := newTransfer(o.action("copied"), 1, selected.object.Size)
		defer func() { progress.finish(err) }()
		if err = copyRemote(ctx, dc, st, dt, *selected.object, key, o.skipExisting, progress); err != nil {
			return err
		}
		if o.move {
			err = removeObject(ctx, sc, st.bucket, st.key, fullKey(dt, key))
		}
		return err
	}
	if !o.prefixMode && !o.recursive {
		if _, err := listSource(ctx, sc, st.bucket, src, selected, false, false, 1); err != nil {
			return err
		}
		return fmt.Errorf("source %q is not a file; pass -r to copy directory contents", src)
	}

	l, err := listSource(ctx, sc, st.bucket, src, selected, o.recursive, o.prefixMode, 0)
	if err != nil {
		return err
	}
	base := selected.prefix
	if o.prefixMode {
		base = parentPrefix(base)
	}
	destKey := func(key string) string {
		rel := strings.TrimPrefix(key, base)
		if rel == "" {
			// The moved directory's own placeholder becomes the destination's.
			return strings.TrimSuffix(dt.key, "/") + "/"
		}
		return joinKey(dt.key, rel)
	}
	files, size := filesOf(l)
	var markers []s3x.Object
	if o.move {
		markers = markersOf(l)
	}
	if dt.bucket == st.bucket {
		moving := append([]s3x.Object(nil), files...)
		for _, m := range markers {
			if destKey(m.Key) != "/" {
				moving = append(moving, m)
			}
		}
		if err := checkOverlap(st, l, moving, destKey, o); err != nil {
			return err
		}
	}
	progress := newTransfer(o.action("copied"), len(files), size)
	defer func() { progress.finish(err) }()
	if len(files) == 0 {
		noFilesSelected(src, l, o.prefixMode)
	}
	failures, notStarted := runJobs(ctx, o.jobs, len(files), func(i int) error {
		object := files[i]
		key := destKey(object.Key)
		err := copyRemote(ctx, dc, st, dt, object, key, o.skipExisting, progress)
		if err == nil && o.move {
			err = removeObject(ctx, sc, st.bucket, object.Key, fullKey(dt, key))
		}
		return err
	})
	if err = jobsFailed(progress, failures, func(i int) string { return fullKey(st, files[i].Key) }, notStarted); err != nil {
		return err
	}
	// Placeholders keep empty directories; they move once their files have.
	for _, m := range markers {
		// The bucket root has no placeholder; the source's is only deleted.
		if key := destKey(m.Key); key != "/" {
			if err = dc.Copy(ctx, dt.bucket, key, s3x.Ref{Account: st.acct, Bucket: st.bucket, Key: m.Key}, m.Size); err != nil {
				return fmt.Errorf("%s: %w", fullKey(st, m.Key), err)
			}
		}
		if err = removeObject(ctx, sc, st.bucket, m.Key, fullKey(dt, destKey(m.Key))); err != nil {
			return err
		}
	}
	return nil
}

// checkOverlap refuses a copy inside one bucket whose destination keys are
// also source keys. A key copied onto itself changes nothing (AWS rejects it).
// One copied onto another source key would replace it while that one may not
// have been copied yet, since files go several at a time, and a move would
// then delete what it had just written.
func checkOverlap(st target, l *s3x.Listing, moving []s3x.Object, destKey func(string) string, o transferOptions) error {
	listed := make(map[string]bool, len(l.Objects))
	for _, object := range l.Objects {
		listed[object.Key] = true
	}
	verb, command := "copied", "copy"
	if o.move {
		verb, command = "moved", "move"
	}
	for _, object := range moving {
		key := destKey(object.Key)
		if key == object.Key {
			return usagef("source and destination are the same objects (%s maps onto itself); %s to another directory", fullKey(st, object.Key), command)
		}
		if listed[key] {
			return usagef("the destination overlaps the source: %s would replace %s, which is itself being %s; %s to a directory outside the source", fullKey(st, object.Key), fullKey(st, key), verb, command)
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
			progress.skip(nil, key)
			return nil
		}
	}
	it := progress.beginCopy(object.Key, object.Size)
	defer progress.end(it)
	if err := dc.Copy(ctx, dst.bucket, key, s3x.Ref{Account: src.acct, Bucket: src.bucket, Key: object.Key}, object.Size); err != nil {
		return err
	}
	progress.success(it, fullKey(src, object.Key), fullKey(dst, key), object.Size)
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
