package cli

import (
	"flag"
	"io"
)

// mvCmd moves files the way cp copies them, deleting each source once its
// copy is in place. S3 has no rename, so a move inside S3 is a server-side
// copy and a delete.
func mvCmd(args []string) error {
	fs := flag.NewFlagSet("mv", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	recursive := fs.Bool("r", false, "move directory contents recursively")
	prefixMode := fs.Bool("p", false, "treat the S3 source as a raw prefix")
	jobs := jobsFlag(fs)
	if err := parseCommandFlags(fs, "mv", args, "j"); err != nil {
		return err
	}
	if fs.NArg() != 2 {
		return usagef("usage: scc mv [-p] [-r] [-j N] <src> <dst>")
	}
	if err := checkJobs(*jobs); err != nil {
		return err
	}
	return transferCmd("mv", fs.Arg(0), fs.Arg(1), transferOptions{
		recursive: *recursive, prefixMode: *prefixMode, move: true, jobs: *jobs,
	})
}
