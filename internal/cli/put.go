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
	jobs := jobsFlag(fs)
	if err := parseCommandFlags(fs, "put", args, "j"); err != nil {
		return err
	}
	if fs.NArg() != 2 {
		return usagef("usage: scc put [-r] [-j N] [--skip-existing] <local-source> <S3-destination>")
	}
	if err := checkJobs(*jobs); err != nil {
		return err
	}
	src, dst := fs.Arg(0), fs.Arg(1)
	if isS3(src) {
		return usagef("put source must be a local path")
	}
	if !isS3(dst) {
		return usagef("put requires an S3 destination")
	}
	return cpLocalToS3(src, dst, transferOptions{recursive: *recursive, skipExisting: *skipExisting, jobs: *jobs})
}
