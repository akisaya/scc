package cli

import (
	"bufio"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/akisaya/scc/internal/s3x"
)

func rmCmd(args []string) error {
	fs := flag.NewFlagSet("rm", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	recursive := fs.Bool("r", false, "delete directory contents recursively")
	prefixMode := fs.Bool("p", false, "treat the path as a raw S3 prefix")
	dryRun := fs.Bool("dry-run", false, "show selected objects without deleting")
	logPath := fs.String("log", "", "write the full list of deleted and failed objects to FILE")
	if err := parseFlags(fs, "rm", flagsFirst(args, "log")); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return usagef("usage: scc rm [-p] [-r] [--dry-run] [--log FILE] <S3-path>")
	}
	c, t, err := withTarget(fs.Arg(0))
	if err != nil {
		return err
	}
	if t.bucket == "" || t.key == "" {
		return usagef("rm needs a file, directory or non-empty prefix; refusing to delete a whole bucket")
	}
	selected, err := resolveSource(t.key, *prefixMode, func() (s3x.Object, error) {
		return listedObject(ctx(), c, t.bucket, t.key)
	})
	if err != nil {
		return err
	}
	var objects []s3x.Object
	if selected.object != nil {
		objects = []s3x.Object{*selected.object}
	} else {
		limit := int32(0)
		if !*prefixMode && !*recursive {
			limit = 1
		}
		l, err := listSource(ctx(), c, t.bucket, fs.Arg(0), selected, *recursive, *prefixMode, limit)
		if err != nil {
			return err
		}
		if !*prefixMode && !*recursive {
			return usagef("%q is a directory; pass -r to delete its contents", fs.Arg(0))
		}
		objects = l.Objects
		if l.FolderMarker != nil {
			objects = append(objects, *l.FolderMarker)
		}
		if len(objects) == 0 && *prefixMode {
			noMatchingFiles(fs.Arg(0), l)
		}
	}
	keys := make([]string, 0, len(objects))
	var size int64
	for _, object := range objects {
		keys = append(keys, object.Key)
		size += object.Size
		if *dryRun {
			fmt.Printf("would delete %s://%s/%s\n", t.acct, t.bucket, object.Key)
		}
	}
	if *dryRun {
		fmt.Fprintf(os.Stderr, "dry run: %d object(s), %s; nothing deleted\n", len(keys), humanSize(size))
		return nil
	}
	// A large recursive delete would otherwise flood stderr. Keep the console
	// short and put the complete, line-by-line audit trail in a file when asked.
	// The file is opened before anything is deleted, so a path that cannot be
	// written stops the command instead of losing the record afterwards.
	var logFile *os.File
	if *logPath != "" {
		if logFile, err = openDeleteLog(*logPath); err != nil {
			return err
		}
	}
	result, deleteErr := c.DeleteKeys(ctx(), t.bucket, keys)
	sizeByKey := make(map[string]int64, len(objects))
	for _, object := range objects {
		sizeByKey[object.Key] = object.Size
	}
	var deletedSize int64
	for _, key := range result.Deleted {
		deletedSize += sizeByKey[key]
	}
	fullName := func(key string) string {
		return fmt.Sprintf("%s://%s/%s", t.acct, t.bucket, key)
	}
	var logErr error
	if logFile != nil {
		logErr = writeDeleteLog(logFile, result, fullName)
	}

	failures := result.Failed
	fmt.Fprintf(os.Stderr, "deleted %d object(s), %s", len(result.Deleted), humanSize(deletedSize))
	if len(failures) > 0 {
		fmt.Fprintf(os.Stderr, "; failed %d", len(failures))
	}
	if n := len(result.Unconfirmed); n > 0 {
		fmt.Fprintf(os.Stderr, "; unconfirmed %d", n)
	}
	if n := len(result.NotAttempted); n > 0 {
		fmt.Fprintf(os.Stderr, "; not attempted %d", n)
	}
	fmt.Fprintln(os.Stderr)
	if n := len(result.Unconfirmed); n > 0 {
		fmt.Fprintf(os.Stderr, "the request for %d object(s) ended without an answer; some or all of them may already be gone (rerun with --dry-run to see what is left)\n", n)
	}
	const maxFailureLines = 20
	for i, f := range failures {
		if i == maxFailureLines {
			hint := "; rerun with --log FILE for the full list"
			if *logPath != "" {
				hint = "; see " + *logPath
			}
			fmt.Fprintf(os.Stderr, "... %d more failed object(s)%s\n", len(failures)-maxFailureLines, hint)
			break
		}
		fmt.Fprintf(os.Stderr, "failed %s: %s\n", fullName(f.Key), f.Code)
	}
	if deleteErr != nil {
		return fmt.Errorf("deleted %d object(s) before error: %w", len(result.Deleted), deleteErr)
	}
	if logErr != nil {
		return fmt.Errorf("deleted %d object(s), %s; %w", len(result.Deleted), humanSize(deletedSize), logErr)
	}
	fmt.Printf("deleted %d object(s)\n", len(result.Deleted))
	return nil
}

// openDeleteLog creates or truncates the --log file. A regular file is made
// private before anything is written to it, since OpenFile applies 0600 only
// when it creates the file. A device such as /dev/stdout is used as it is:
// changing its mode would affect every other user of that device.
func openDeleteLog(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, fmt.Errorf("cannot write the --log file; nothing was deleted: %w", err)
	}
	fi, err := f.Stat()
	if err == nil && fi.Mode().IsRegular() {
		err = f.Chmod(0o600)
	}
	if err != nil {
		f.Close()
		return nil, fmt.Errorf("cannot prepare the --log file; nothing was deleted: %w", err)
	}
	return f, nil
}

// writeDeleteLog writes one line per key, starting with its outcome:
// deleted, failed (with the service's error code), unconfirmed (the request
// ended without an answer, so the object may be gone) or not-attempted.
func writeDeleteLog(f *os.File, r s3x.DeleteResult, name func(string) string) error {
	// bufio.Writer keeps the first write error and returns it from Flush.
	w := bufio.NewWriter(f)
	for _, key := range r.Deleted {
		fmt.Fprintf(w, "deleted %s\n", name(key))
	}
	for _, failure := range r.Failed {
		fmt.Fprintf(w, "failed %s: %s\n", name(failure.Key), failure.Code)
	}
	for _, key := range r.Unconfirmed {
		fmt.Fprintf(w, "unconfirmed %s\n", name(key))
	}
	for _, key := range r.NotAttempted {
		fmt.Fprintf(w, "not-attempted %s\n", name(key))
	}
	err := w.Flush()
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}
