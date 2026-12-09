package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/akisaya/scc/internal/cli"
	"github.com/akisaya/scc/internal/s3x"
)

// version is stamped by the release workflow (-X main.version=v1.2.3).
var version = "dev"

// Exit codes: 0 success, 1 the operation failed, 2 the command line was
// wrong, 130 interrupted with Ctrl-C (128 + SIGINT, the shell convention).
func main() {
	if len(os.Args) == 2 {
		switch os.Args[1] {
		case "--version", "version", "-v", "-V":
			fmt.Println("scc", version)
			return
		}
	}
	if err := cli.Run(os.Args[1:], version); err != nil {
		fmt.Fprintln(os.Stderr, "scc:", s3x.Describe(err))
		if h := s3x.Hint(err); h != "" {
			fmt.Fprintln(os.Stderr, "hint:", h)
		}
		var usage *cli.UsageError
		switch {
		case errors.Is(err, cli.ErrInterrupted):
			os.Exit(130)
		case errors.As(err, &usage):
			os.Exit(2)
		default:
			os.Exit(1)
		}
	}
}
