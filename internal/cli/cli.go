package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/akisaya/scc/internal/config"
	"github.com/akisaya/scc/internal/s3x"
)

// ErrInterrupted is returned when Ctrl-C cancelled the command that was running.
var ErrInterrupted = errors.New("interrupted")

// UsageError marks a mistake in the command line itself rather than a failure
// of the operation, so main can exit with a distinct code.
type UsageError struct{ msg string }

func (e *UsageError) Error() string { return e.msg }

func usagef(format string, a ...any) error { return &UsageError{fmt.Sprintf(format, a...)} }

// commandCtx is cancelled by the first Ctrl-C. Commands pass it to every
// request, which stops the transfer and lets deferred cleanup run.
var commandCtx = context.Background()

// watchInterrupt cancels commandCtx on the first interrupt signal. A second
// signal exits at once, for the case where cleanup does not return. The
// returned function restores the default signal behaviour.
func watchInterrupt() func() {
	ctx, cancel := context.WithCancel(context.Background())
	commandCtx = ctx
	done := make(chan struct{})
	sig := make(chan os.Signal, 2)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	go func() {
		select {
		case <-sig:
			cancel()
			select {
			case <-sig:
				os.Exit(130)
			case <-done:
			}
		case <-done:
		}
	}()
	return func() {
		signal.Stop(sig)
		cancel()
		close(done)
	}
}

// parseFlags reports a bad flag with a pointer to the command's help instead
// of the flag package's bare "flag provided but not defined".
func parseFlags(fs *flag.FlagSet, command string, args []string) error {
	if err := fs.Parse(args); err != nil {
		return usagef("%v; run \"scc help %s\" for usage", err, command)
	}
	return nil
}

// parseCommandFlags parses a command's flags after moving them ahead of its
// positionals. valueFlags names the flags that consume the following argument.
func parseCommandFlags(fs *flag.FlagSet, command string, args []string, valueFlags ...string) error {
	ordered, err := flagsFirst(args, valueFlags...)
	if err != nil {
		return usagef("%v; run \"scc help %s\" for usage", err, command)
	}
	return parseFlags(fs, command, ordered)
}

const usageText = `scc - a small S3-compatible file browser

usage: scc <command> [args]

commands:
  account add <name> [flags]    add or update an account
  account list                  list accounts (secrets never printed)
  account rm <name>             remove an account
  account use <name> <bucket>   set the bucket <name>: resolves against
  account use <name> --clear    clear the default bucket
                                (<name>://bucket and <name>: work as well)
                                (acct is short for account: scc acct list)
  ls <acct>:[/path] [-p] [-r] [-n N]
  ls <acct>://bucket[/path] [-p] [-r] [-n N]
                                list objects or a directory
                                (-p: raw S3 prefix; -r: all directory levels)
                                (-n: entries to print; on a terminal 100 by
                                default, -n 0 prints everything)
  cat <acct>://bucket/key       write an object to stdout
  stat <acct>://bucket/key      show an object's size, type and metadata
  du [-p] [-d N] <S3-path>      total the size and number of objects
                                (-d N: also each directory N levels down)
  cp [-p] [-r] [-j N] [--skip-existing] <src> <dst>
                                copy between local and S3, or S3 to S3
                                (-p: raw S3 source prefix; -r: all levels;
                                -j: files at once, default 4)
  get [-p] [-r] [-j N] [--skip-existing] <src> [dst]
                                download from S3 to a local path (default .)
  put [-r] [-j N] [--skip-existing] <src> <dst>
                                upload local files or directory contents to S3
  mv [-p] [-r] [-j N] <src> <dst>
                                move: copy like cp, then delete each source
  rm [-p] [-r] [--dry-run] [--log FILE] <S3-path>
                                delete files or directory contents
                                (-p: raw prefix; --dry-run: preview only)
  lb <acct>                     list buckets (the default bucket does not apply)
  mb <acct>://bucket            create a bucket
  rb <acct>://bucket            delete an empty bucket
  web [-addr host:port]         start the browser UI (default from config listen)
  version (-v)                  print the version (stamped by the release build)
  help [command]                show command usage, options and examples

exit status: 0 success, 1 the operation failed, 2 wrong command line,
             130 interrupted with Ctrl-C

account add flags:
  -endpoint       S3 endpoint URL (omit for AWS)
  -region         region (default us-east-1)
  -access-key     access key id, or env:VAR
  -secret-key     secret access key, or env:VAR
  -path-style     use path-style addressing (default when -endpoint is set)
  -default-bucket default bucket used by "acct:" without a bucket
  (updating an account keeps the options that are not given)

object paths use "<account>:" for the default bucket's root and
"<account>:/dir/file" for a path inside it. A bucket is always named with a
double slash: "<account>://bucket/key" works with or without a default bucket.
Without a default bucket, "<account>:[/path]" names no bucket; set one with
"scc account use <account> <bucket>". "scc lb <account>" lists the buckets.

account names use letters, digits, '-', '_' and '.' (max 64 characters, and
must not start with '-')

config file: $SCC_CONFIG, else $XDG_CONFIG_HOME/scc/config.yaml,
             else ~/.config/scc/config.yaml
SCC_TIMEOUT: seconds to wait for the server to answer each request (default
             60; 0 waits forever), as "30s", "2m" or a number of seconds
`

func Run(args []string, version string) error {
	stop := watchInterrupt()
	defer stop()
	err := run(args, version)
	// A cancelled request surfaces as "context canceled"; name the cause instead.
	if err != nil && errors.Is(err, context.Canceled) && commandCtx.Err() != nil {
		return ErrInterrupted
	}
	return err
}

func run(args []string, version string) error {
	if len(args) == 0 {
		fmt.Print(usageText)
		return nil
	}
	if args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		return helpCmd(args[1:])
	}
	if helpRequested(args[1:], args[0]) {
		topic := []string{args[0]}
		if (args[0] == "account" || args[0] == "acct") && len(args) > 1 && !strings.HasPrefix(args[1], "-") {
			topic = append(topic, args[1])
		}
		return helpCmd(topic)
	}
	switch cmd, rest := args[0], args[1:]; cmd {
	case "account", "acct":
		return accountCmd(rest)
	case "ls", "list":
		return lsCmd(rest)
	case "lb":
		return lbCmd(rest)
	case "cat":
		return catCmd(rest)
	case "stat":
		return statCmd(rest)
	case "du":
		return duCmd(rest)
	case "cp":
		return cpCmd(rest)
	case "mv":
		return mvCmd(rest)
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
	case "version", "-v", "-V", "--version":
		for _, a := range rest {
			if a != "-v" && a != "-V" && a != "--version" {
				return usagef("usage: scc version")
			}
		}
		fmt.Println("scc", version)
		return nil
	default:
		return usagef("unknown command %q (try: scc help)", cmd)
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
		return target{}, usagef("expected <account>:<path> or <account>://bucket/key, got %q", s)
	}
	if strings.HasPrefix(rest, "//") {
		rest = strings.TrimPrefix(rest, "//")
		// "acct://" is the account root: it names no bucket, and never the
		// default one. lb and account use accept it; commands that need a
		// bucket reject it.
		if rest == "" || rest == "/" {
			return target{acct: acct, explicit: true}, nil
		}
		bucket, key, _ := strings.Cut(rest, "/")
		if bucket == "" {
			return target{}, usagef("expected <account>://bucket/key, got %q", s)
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

// lsTarget resolves an ls argument to a place inside a bucket. ls lists
// objects only, so each form that stops at the account — a bare account name,
// "acct://", or "acct:" without a default bucket — is an error that points at
// lb, the command that lists buckets.
func lsTarget(s string) (*s3x.Client, target, error) {
	if name, ok := bareAccountName(s); ok {
		return nil, target{}, usagef("expected <account>:[/path] or <account>://bucket[/path], got %q; to list buckets, use scc lb %s", s, name)
	}
	c, t, err := withTarget(s)
	if err != nil {
		return nil, t, err
	}
	if t.bucket != "" {
		return c, t, nil
	}
	if t.explicit {
		return nil, t, usagef("%q names no bucket; use %s://<bucket>/, or list buckets with scc lb %s", s, t.acct, t.acct)
	}
	return nil, t, fmt.Errorf("account %q has no default bucket; use %s://<bucket>/, set one with scc account use %s <bucket>, or list buckets with scc lb %s",
		t.acct, t.acct, t.acct, t.acct)
}

// noBucket explains a path that resolved to no bucket, the way ls does. The
// account root "acct://" names none, which is a command-line mistake; "acct:"
// has none because the account has no default bucket, which is configuration,
// so it exits 1 like any other state-dependent failure.
func noBucket(s string, t target) error {
	if t.explicit {
		return usagef("%q names no bucket; use %s://<bucket>/", s, t.acct)
	}
	return fmt.Errorf("account %q has no default bucket; use %s://<bucket>/, or set one with scc account use %s <bucket>", t.acct, t.acct, t.acct)
}

// accountArg reads lb's argument: a bare account name, or an account path that
// stops at the account ("acct:" or "acct://"). Anything naming a bucket or a
// key is a usage error.
func accountArg(s string) (string, error) {
	if name, ok := bareAccountName(s); ok {
		return name, nil
	}
	t, err := parseTarget(s)
	if err != nil || t.bucket != "" || t.key != "" {
		return "", usagef("expected <account>, got %q", s)
	}
	return t.acct, nil
}

// bareAccountName reports whether s is a bare account name: no colon and no
// path separators.
func bareAccountName(s string) (string, bool) {
	if s == "" || strings.ContainsAny(s, `:\/`) {
		return "", false
	}
	return s, true
}

// resolveTarget assigns the account's default bucket to a relative path.
// "acct://bucket/key" already names a bucket, so it is returned unchanged, and
// so is the account root "acct://". Without a default bucket only "acct:" (the
// account root) is valid; a relative path is an error because naming a bucket
// requires the double-slash form.
func resolveTarget(t target, def string) (target, error) {
	if t.explicit {
		return t, nil
	}
	if def == "" {
		if t.key == "" {
			return t, nil
		}
		return target{}, fmt.Errorf("account %q has no default bucket: a single-slash path needs one; use %s://bucket/key, or set one with scc account use %s <bucket>", t.acct, t.acct, t.acct)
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
	if !t.explicit || t.bucket == "" || t.key != "" {
		return nil, "", usagef("expected <account>://bucket, got %q", s)
	}
	c, _, err := clientFor(t.acct)
	return c, t.bucket, err
}

// flagsFirst moves flags ahead of positionals, because the flag package stops at
// the first positional argument ("ls acct: -n 5" should behave like "ls -n 5 acct:").
// valueFlags names the flags that consume the following argument. A value flag
// with nothing after it is an error: reordering would otherwise hand it the
// positional that follows, and the command would complain about the wrong thing.
func flagsFirst(args []string, valueFlags ...string) ([]string, error) {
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
			if takesValue(a) {
				if i+1 == len(args) {
					return nil, fmt.Errorf("flag needs an argument: %s", a)
				}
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
	return append(flags, pos...), nil
}

func ctx() context.Context { return commandCtx }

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
