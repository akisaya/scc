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
	deleted, failures, deleteErr := c.DeleteKeys(ctx(), t.bucket, keys)
	sizeByKey := make(map[string]int64, len(objects))
	for _, object := range objects {
		sizeByKey[object.Key] = object.Size
	}
	var deletedSize int64
	for _, key := range deleted {
		deletedSize += sizeByKey[key]
	}
	fullName := func(key string) string {
		return fmt.Sprintf("%s://%s/%s", t.acct, t.bucket, key)
	}

	// A large recursive delete would otherwise flood stderr. Keep the console
	// short and put the complete, line-by-line audit trail in a file when asked.
	var logErr error
	if *logPath != "" {
		var f *os.File
		f, logErr = os.OpenFile(*logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if logErr == nil {
			w := bufio.NewWriter(f)
			for _, key := range deleted {
				if _, logErr = fmt.Fprintf(w, "deleted %s\n", fullName(key)); logErr != nil {
					break
				}
			}
			if logErr == nil {
				for _, failure := range failures {
					if _, logErr = fmt.Fprintf(w, "failed %s: %s\n", fullName(failure.Key), failure.Code); logErr != nil {
						break
					}
				}
			}
			if logErr == nil {
				logErr = w.Flush()
			}
			if err := f.Close(); logErr == nil {
				logErr = err
			}
			// OpenFile only applies 0600 to a new file; tighten an existing one.
			if logErr == nil {
				logErr = os.Chmod(*logPath, 0o600)
			}
		}
	}

	fmt.Fprintf(os.Stderr, "deleted %d object(s), %s", len(deleted), humanSize(deletedSize))
	if len(failures) > 0 {
		fmt.Fprintf(os.Stderr, "; failed %d", len(failures))
	}
	fmt.Fprintln(os.Stderr)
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
		return fmt.Errorf("deleted %d object(s) before error: %w", len(deleted), deleteErr)
	}
	if logErr != nil {
		return fmt.Errorf("deleted %d object(s), %s; %w", len(deleted), humanSize(deletedSize), logErr)
	}
	fmt.Printf("deleted %d object(s)\n", len(deleted))
	return nil
}
