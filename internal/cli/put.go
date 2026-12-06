package cli

import (
	"flag"
	"io"
)

func putCmd(args []string) error {
	fs := flag.NewFlagSet("put", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	recursive := fs.Bool("r", false, "upload directory contents recursively")
	skipExisting := fs.Bool("skip-existing", false, "keep existing S3 objects")
	if err := parseFlags(fs, "put", flagsFirst(args)); err != nil {
		return err
	}
	if fs.NArg() != 2 {
		return usagef("usage: scc put [-r] [--skip-existing] <local-source> <S3-destination>")
	}
	src, dst := fs.Arg(0), fs.Arg(1)
	if isS3(src) {
		return usagef("put source must be a local path")
	}
	if !isS3(dst) {
		return usagef("put requires an S3 destination")
	}
	return cpLocalToS3(src, dst, *recursive, *skipExisting)
}
