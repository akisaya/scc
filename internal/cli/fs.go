package cli

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/akisaya/scc/internal/s3x"
	"golang.org/x/term"
)

func lsCmd(args []string) error {
	fs := flag.NewFlagSet("ls", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	recursive := fs.Bool("r", false, "list recursively")
	prefixMode := fs.Bool("p", false, "treat the path as a raw S3 prefix")
	limit := fs.Int("n", -1, "max entries to print: -1 = all when piped, 100 on a terminal; 0 = unlimited")
	if err := parseCommandFlags(fs, "ls", args, "n"); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return usagef("usage: scc ls <account>:[/path] or <account>://bucket[/path] [-p] [-r] [-n N]")
	}
	// -1 is only the "not given" marker; a negative count typed by hand is a mistake.
	limitGiven := false
	fs.Visit(func(f *flag.Flag) { limitGiven = limitGiven || f.Name == "n" })
	if limitGiven && *limit < 0 {
		return usagef("-n takes a count of 0 or more (0 prints everything), got %d", *limit)
	}
	c, t, err := lsTarget(fs.Arg(0))
	if err != nil {
		return err
	}
	max := *limit
	if max < 0 {
		max = 0
		if isTerminal(os.Stdout) {
			max = defaultListLimit
		}
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	defer w.Flush()

	src, err := resolveSource(t.key, *prefixMode, func() (s3x.Object, error) {
		return c.ListedObject(ctx(), t.bucket, t.key)
	})
	if err != nil {
		return err
	}
	var l *s3x.Listing
	if src.object != nil {
		l = &s3x.Listing{Objects: []s3x.Object{*src.object}}
	} else {
		l, err = listSource(ctx(), c, t.bucket, fs.Arg(0), src, *recursive, *prefixMode, int32(max))
		if err != nil {
			return err
		}
	}
	if len(l.Objects) == 0 && len(l.Prefixes) == 0 && !l.Truncated {
		if *prefixMode {
			noMatchingFiles(fs.Arg(0), l)
		} else {
			fmt.Fprintf(os.Stderr, "empty directory: %s\n", fs.Arg(0))
		}
	}
	// A directory has no date; the empty cell keeps its name under the file names.
	for _, p := range l.Prefixes {
		fmt.Fprintf(w, "DIR\t\t%s\n", nameIn(p, src.prefix, *recursive))
	}
	for _, o := range l.Objects {
		// S3 reports UTC; the listing shows the local time, as the web UI does.
		fmt.Fprintf(w, "%s\t%s\t%s\n", humanSize(o.Size), o.LastModified.Local().Format("2006-01-02 15:04"), nameIn(o.Key, src.prefix, *recursive))
	}
	if l.Truncated {
		w.Flush()
		fmt.Fprintf(os.Stderr, "... showing the first %d entries; use -n 0 for all, or -n <count>\n", len(l.Prefixes)+len(l.Objects))
	}
	return nil
}

const defaultListLimit = 100

func isTerminal(f *os.File) bool {
	// A plain "is it a character device" check is wrong here: /dev/null is one,
	// and os.Stdout keeps the name "/dev/stdout" even when redirected there.
	// Only a real tty should enable terminal-only output.
	return term.IsTerminal(int(f.Fd()))
}

// nameIn prints names relative to the directory portion of the prefix, so a
// partial prefix never cuts a filename. A recursive listing keeps full keys.
func nameIn(key, prefix string, recursive bool) string {
	if recursive || prefix == "" {
		return key
	}
	return strings.TrimPrefix(key, parentPrefix(prefix))
}

// lbCmd lists an account's buckets, one name per line. Like mb and rb it works
// on the account itself, so the default bucket never changes what it lists.
func lbCmd(args []string) error {
	if len(args) != 1 {
		return usagef("usage: scc lb <account>")
	}
	name, err := accountArg(args[0])
	if err != nil {
		return err
	}
	c, _, err := clientFor(name)
	if err != nil {
		return err
	}
	names, err := c.Buckets(ctx())
	if err != nil {
		return err
	}
	for _, n := range names {
		fmt.Println(n)
	}
	return nil
}

func catCmd(args []string) error {
	if len(args) != 1 {
		return usagef("usage: scc cat <account>://bucket/key")
	}
	c, t, err := withTarget(args[0])
	if err != nil {
		return err
	}
	if t.bucket == "" {
		return noBucket(args[0], t)
	}
	if t.key == "" {
		return usagef("cat needs a full object path")
	}
	out, err := c.Get(ctx(), t.bucket, t.key)
	if s3x.IsNotFound(err) {
		// Name the cause the way ls and get do, instead of a bare 404. The
		// listing also tells a missing bucket (NoSuchBucket) from a missing key.
		dir, dirErr := c.IsDir(ctx(), t.bucket, t.key)
		switch {
		case dirErr != nil && !s3x.IsForbidden(dirErr):
			return dirErr
		case dir:
			return fmt.Errorf("%q is a directory; list it with scc ls %s", args[0], args[0])
		}
		return fmt.Errorf("path %q does not exist", args[0])
	}
	if err != nil {
		return err
	}
	defer out.Body.Close()
	_, err = io.Copy(os.Stdout, out.Body)
	return err
}

func mbCmd(args []string) error {
	if len(args) != 1 {
		return usagef("usage: scc mb <account>://bucket")
	}
	c, bucket, err := bucketTarget(args[0])
	if err != nil {
		return err
	}
	return c.MkBucket(ctx(), bucket)
}

func rbCmd(args []string) error {
	if len(args) != 1 {
		return usagef("usage: scc rb <account>://bucket")
	}
	c, bucket, err := bucketTarget(args[0])
	if err != nil {
		return err
	}
	return c.RemoveBucket(ctx(), bucket)
}
