package cli

import (
	"fmt"
	"os"
	"sort"
	"text/tabwriter"

	"github.com/akisaya/scc/internal/s3x"
)

// statCmd prints what HEAD reports about one object.
func statCmd(args []string) error {
	if len(args) != 1 {
		return usagef("usage: scc stat <S3-file>")
	}
	c, t, err := withTarget(args[0])
	if err != nil {
		return err
	}
	if t.bucket == "" {
		return noBucket(args[0], t)
	}
	if t.key == "" {
		return usagef("stat needs a file; for a bucket or directory use scc du %s", args[0])
	}
	info, err := c.Head(ctx(), t.bucket, t.key)
	if s3x.IsNotFound(err) {
		dir, dirErr := c.IsDir(ctx(), t.bucket, t.key)
		switch {
		case dirErr != nil && !s3x.IsForbidden(dirErr):
			return dirErr
		case dir:
			return fmt.Errorf("%q is a directory; list it with scc ls %s, or total it with scc du %s", args[0], args[0], args[0])
		}
		return fmt.Errorf("path %q does not exist", args[0])
	}
	if err != nil {
		return err
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 1, ' ', 0)
	field := func(name, value string) {
		if value != "" {
			fmt.Fprintf(w, "%s:\t%s\n", name, value)
		}
	}
	field("Path", fullKey(t, t.key))
	field("Size", fmt.Sprintf("%s (%d bytes)", humanSize(info.Size), info.Size))
	field("Last modified", info.LastModified.Local().Format("2006-01-02 15:04:05 -0700"))
	field("ETag", info.ETag)
	field("Content-Type", info.ContentType)
	field("Storage class", info.StorageClass)
	field("Version ID", info.VersionID)
	field("Cache-Control", info.CacheControl)
	field("Content-Encoding", info.ContentEncoding)
	field("Content-Disposition", info.ContentDisposition)
	if len(info.Metadata) > 0 {
		fmt.Fprintln(w, "Metadata:")
		names := make([]string, 0, len(info.Metadata))
		for name := range info.Metadata {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			fmt.Fprintf(w, "  %s:\t%s\n", name, info.Metadata[name])
		}
	}
	return w.Flush()
}
