package cli

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/akisaya/scc/internal/config"
	"github.com/akisaya/scc/internal/s3x"
)

const usageText = `scc - a small S3-compatible file browser

usage: scc <command> [args]

commands:
  accounts add <name> [flags]   add or update an account
  accounts list                 list accounts (secrets never printed)
  accounts rm <name>            remove an account
  use <acct>://bucket           switch the bucket <acct>: resolves against
                                (use <acct>: to clear it)
  ls <acct>:[/path] [-p] [-r] [-n N]
  ls <acct>://bucket[/path] [-p] [-r] [-n N]
                                list buckets, objects or a directory
                                (-p: raw S3 prefix; -r: all directory levels)
                                (-n: entries to print; on a terminal 100 by
                                default, -n 0 prints everything)
  buckets <acct>                list buckets (use when a default bucket is set)
  cat <acct>://bucket/key       write an object to stdout
  cp [-p] [-r] [--skip-existing] <src> <dst>
                                copy between local and S3, or S3 to S3
                                (-p: raw S3 source prefix; -r: all levels)
  get [-p] [-r] [--skip-existing] <src> [dst]
                                download from S3 to a local path (default .)
                                (-p: raw S3 source prefix; -r: all levels)
  put [-r] [--skip-existing] <src> <dst>
                                upload local files or directory contents to S3
  rm [-p] [-r] [--dry-run] <S3-path>
                                delete files or directory contents
                                (-p: raw prefix; --dry-run: preview only)
  mb <acct>://bucket            create a bucket
  rb <acct>://bucket            delete an empty bucket
  web [-addr host:port]         start the browser UI (default from config listen)
  version                       print the version (stamped by the release build)
  help [command]                show command usage, options and examples

accounts add flags:
  -endpoint       S3 endpoint URL (omit for AWS)
  -region         region (default us-east-1)
  -access-key     access key id, or env:VAR
  -secret-key     secret access key, or env:VAR
  -path-style     use path-style addressing (default when -endpoint is set)
  -default-bucket default bucket used by "acct:" without a bucket

object paths use "<account>:" for the account root and "<account>:/dir/file"
for a path inside the default bucket. A bucket is always named with a double
slash: "<account>://bucket/key" works with or without a default bucket. Without
a default bucket, "<account>:/dir/file" is an error; set one with
"scc use <account>://bucket".

account names use letters, digits, '-', '_' and '.' (max 64 characters)

config file: $SCC_CONFIG, else $XDG_CONFIG_HOME/scc/config.yaml,
             else ~/.config/scc/config.yaml
`

func Run(args []string, version string) error {
	if len(args) == 0 {
		fmt.Print(usageText)
		return nil
	}
	if args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		return helpCmd(args[1:])
	}
	if helpRequested(args[1:], args[0]) {
		topic := []string{args[0]}
		if (args[0] == "accounts" || args[0] == "acct") && len(args) > 1 && !strings.HasPrefix(args[1], "-") {
			topic = append(topic, args[1])
		}
		return helpCmd(topic)
	}
	switch cmd, rest := args[0], args[1:]; cmd {
	case "accounts", "acct":
		return accountsCmd(rest)
	case "use":
		return useCmd(rest)
	case "ls", "list":
		return lsCmd(rest)
	case "buckets":
		return bucketsCmd(rest)
	case "cat":
		return catCmd(rest)
	case "cp":
		return cpCmd(rest)
	case "get":
		return getCmd(rest)
	case "put":
		return putCmd(rest)
	case "rm":
		return rmCmd(rest)
	case "mb":
		return mbCmd(rest)
	case "rb":
		return rbCmd(rest)
	case "web":
		return webCmd(rest, version)
	default:
		return fmt.Errorf("unknown command %q (try: scc help)", cmd)
	}
}

// target is an "<account>:" reference. A double slash ("acct://bucket/key")
// always names a bucket; a single slash ("acct:/dir/file") is relative to the
// account's default bucket.
type target struct {
	acct     string
	bucket   string
	key      string
	explicit bool // written as acct://bucket/...
}

func parseTarget(s string) (target, error) {
	acct, rest, ok := strings.Cut(s, ":")
	if !ok || acct == "" {
		return target{}, fmt.Errorf("expected <account>:<path> or <account>://bucket/key, got %q", s)
	}
	if strings.HasPrefix(rest, "//") {
		rest = strings.TrimPrefix(rest, "//")
		bucket, key, _ := strings.Cut(rest, "/")
		if bucket == "" {
			return target{}, fmt.Errorf("expected <account>://bucket/key, got %q", s)
		}
		return target{acct: acct, bucket: bucket, key: key, explicit: true}, nil
	}
	rest = strings.TrimPrefix(rest, "/")
	return target{acct: acct, key: rest}, nil
}

func isS3(s string) bool {
	i := strings.Index(s, ":")
	if i <= 0 || strings.ContainsAny(s[:i], "/\\") {
		return false
	}
	// The explicit bucket form wins even for one-letter account names on Windows.
	if strings.HasPrefix(s[i+1:], "//") {
		return true
	}
	if filepath.IsAbs(s) {
		return false
	}
	// Also recognize unambiguous Windows absolute paths when supplied on Unix.
	if i == 1 && len(s) > 2 && s[2] == '\\' && ((s[0] >= 'A' && s[0] <= 'Z') || (s[0] >= 'a' && s[0] <= 'z')) {
		return false
	}
	return true
}

// clientFor resolves an account from the config file.
func clientFor(name string) (*s3x.Client, *config.Account, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, nil, err
	}
	acct, err := cfg.Account(name)
	if err != nil {
		return nil, nil, err
	}
	c, err := s3x.Open(*acct)
	if err != nil {
		return nil, nil, err
	}
	return c, acct, nil
}

// withTarget opens the client and resolves the account's default bucket when none was given.
func withTarget(s string) (*s3x.Client, target, error) {
	t, err := parseTarget(s)
	if err != nil {
		return nil, t, err
	}
	c, acct, err := clientFor(t.acct)
	if err != nil {
		return nil, t, err
	}
	t, err = resolveTarget(t, acct.DefaultBucket)
	if err != nil {
		return nil, t, err
	}
	return c, t, nil
}

// resolveTarget assigns the account's default bucket to a relative path.
// "acct://bucket/key" already names a bucket, so it is returned unchanged.
// Without a default bucket only "acct:" (the account root) is valid; a relative
// path is an error because naming a bucket requires the double-slash form.
func resolveTarget(t target, def string) (target, error) {
	if t.explicit {
		return t, nil
	}
	if def == "" {
		if t.key == "" {
			return t, nil
		}
		return target{}, fmt.Errorf("account %q has no default bucket; use %s://bucket/... or set one with scc use %s://bucket", t.acct, t.acct, t.acct)
	}
	t.bucket = def
	return t, nil
}

// bucketTarget handles commands that must name a bucket outright (mb, rb).
func bucketTarget(s string) (*s3x.Client, string, error) {
	t, err := parseTarget(s)
	if err != nil {
		return nil, "", err
	}
	if !t.explicit || t.key != "" {
		return nil, "", fmt.Errorf("expected <account>://bucket, got %q", s)
	}
	c, _, err := clientFor(t.acct)
	return c, t.bucket, err
}

// flagsFirst moves flags ahead of positionals, because the flag package stops at
// the first positional argument ("ls acct: -n 5" should behave like "ls -n 5 acct:").
// valueFlags names the flags that consume the following argument.
func flagsFirst(args []string, valueFlags ...string) []string {
	takesValue := func(a string) bool {
		name := strings.TrimLeft(a, "-")
		if i := strings.IndexByte(name, '='); i >= 0 {
			return false
		}
		for _, v := range valueFlags {
			if name == v {
				return true
			}
		}
		return false
	}
	var flags, pos []string
	literal := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			literal = true
			pos = append(pos, args[i+1:]...)
			break
		}
		if len(a) > 1 && a[0] == '-' {
			flags = append(flags, a)
			if takesValue(a) && i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
			continue
		}
		pos = append(pos, a)
	}
	if literal {
		flags = append(flags, "--")
	}
	return append(flags, pos...)
}

func ctx() context.Context { return context.Background() }

func humanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%dB", n)
	}
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f%c", float64(n)/float64(div), "KMGTPE"[exp])
}
