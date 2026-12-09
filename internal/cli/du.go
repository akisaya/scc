package cli

import (
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/akisaya/scc/internal/s3x"
)

// duCmd totals the objects under a path. It reads the listing page by page and
// keeps only the sums, so a bucket of millions of objects needs no more memory
// than a small one.
func duCmd(args []string) error {
	fs := flag.NewFlagSet("du", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	prefixMode := fs.Bool("p", false, "treat the path as a raw S3 prefix")
	depth := fs.Int("d", 0, "also total each directory down to this depth")
	if err := parseCommandFlags(fs, "du", args, "d"); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return usagef("usage: scc du [-p] [-d N] <S3-path>")
	}
	if *depth < 0 {
		return usagef("-d takes a depth of 0 or more, got %d", *depth)
	}
	name := fs.Arg(0)
	c, t, err := withTarget(name)
	if err != nil {
		return err
	}
	if t.bucket == "" {
		return noBucket(name, t)
	}
	src, err := resolveSource(t.key, *prefixMode, func() (s3x.Object, error) {
		return c.ListedObject(ctx(), t.bucket, t.key)
	})
	if err != nil {
		return err
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "SIZE\tOBJECTS\tPATH")
	if src.object != nil {
		fmt.Fprintf(w, "%s\t1\t%s\n", humanSize(src.object.Size), name)
		return w.Flush()
	}

	base := src.prefix
	if *prefixMode {
		base = parentPrefix(base)
	}
	type sum struct {
		size  int64
		count int64
	}
	var all sum
	dirs := map[string]*sum{}
	// addDirs credits each directory of key down to the depth asked for. A
	// placeholder ("a/b/") only makes its directory show up, empty.
	addDirs := func(key string, size int64, file bool) {
		segments := strings.Split(strings.TrimPrefix(key, base), "/")
		for d := 1; d <= *depth && d < len(segments); d++ {
			dir := strings.Join(segments[:d], "/") + "/"
			s := dirs[dir]
			if s == nil {
				s = &sum{}
				dirs[dir] = s
			}
			if file {
				s.size += size
				s.count++
			}
		}
	}
	interactive := isTerminal(os.Stderr)
	matched := false
	cursor := ""
	for {
		page, err := c.ListPage(ctx(), t.bucket, src.prefix, true, 1000, cursor)
		if err != nil {
			if interactive {
				fmt.Fprint(os.Stderr, progressPrefix)
			}
			return err
		}
		matched = matched || page.HasMatches
		for _, o := range page.Objects {
			file := !strings.HasSuffix(o.Key, "/")
			if file {
				all.size += o.Size
				all.count++
			}
			if *depth > 0 {
				addDirs(o.Key, o.Size, file)
			}
		}
		if interactive {
			fmt.Fprintf(os.Stderr, progressPrefix+"counting: %d objects, %s", all.count, humanSize(all.size))
		}
		// A token that does not move would ask for the same page forever.
		if page.Cursor == "" || page.Cursor == cursor {
			break
		}
		cursor = page.Cursor
	}
	if interactive {
		fmt.Fprint(os.Stderr, progressPrefix)
	}
	if !*prefixMode && src.prefix != "" && !matched {
		return fmt.Errorf("path %q does not exist", name)
	}
	names := make([]string, 0, len(dirs))
	for dir := range dirs {
		names = append(names, dir)
	}
	sort.Strings(names)
	for _, dir := range names {
		fmt.Fprintf(w, "%s\t%d\t%s\n", humanSize(dirs[dir].size), dirs[dir].count, dir)
	}
	fmt.Fprintf(w, "%s\t%d\t%s\n", humanSize(all.size), all.count, name)
	return w.Flush()
}
