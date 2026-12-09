package cli

import (
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/akisaya/scc/internal/config"
)

var accountAddValueFlags = []string{"endpoint", "region", "access-key", "secret-key", "default-bucket"}

func accountCmd(args []string) error {
	if len(args) == 0 {
		return usagef("usage: scc account <add|list|rm|use>")
	}
	command, want := "", 0
	switch args[0] {
	case "add":
		return accountAdd(args[1:])
	case "use":
		return accountUse(args[1:])
	case "list", "ls":
		command = "account list"
	case "rm", "remove":
		command, want = "account rm", 1
	default:
		return usagef("unknown subcommand %q", args[0])
	}
	fs := flag.NewFlagSet(command, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	if err := parseCommandFlags(fs, command, args[1:]); err != nil {
		return err
	}
	if fs.NArg() != want {
		usage := "usage: scc " + command
		if want == 1 {
			usage += " <name>"
		}
		return usagef("%s", usage)
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if want == 0 {
		return accountList(cfg)
	}
	name := fs.Arg(0)
	if !cfg.Remove(name) {
		return fmt.Errorf("account %q not found", name)
	}
	if err := cfg.Save(); err != nil {
		return err
	}
	fmt.Printf("removed account %q\n", name)
	return nil
}

func accountAdd(args []string) error {
	fs := flag.NewFlagSet("account add", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	endpoint := fs.String("endpoint", "", "S3 endpoint URL")
	region := fs.String("region", "us-east-1", "region")
	ak := fs.String("access-key", "", "access key id")
	sk := fs.String("secret-key", "", "secret access key")
	pathStyle := fs.Bool("path-style", false, "use path-style addressing")
	defBucket := fs.String("default-bucket", "", "default bucket")
	if err := parseCommandFlags(fs, "account add", args, accountAddValueFlags...); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return usagef("usage: scc account add <name> [flags]")
	}
	name := fs.Arg(0)
	if err := config.ValidName(name); err != nil {
		return err
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	// An existing account is the base, so updating one flag (rotating the
	// secret, say) keeps the endpoint, region, default bucket and path style.
	// Only flags given on this command line replace stored values.
	account, exists := cfg.Raw(name)
	account.Name = name
	given := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })
	set := func(flag string, to *string, value string) {
		if !exists || given[flag] {
			*to = value
		}
	}
	set("endpoint", &account.Endpoint, strings.TrimRight(*endpoint, "/"))
	set("region", &account.Region, *region)
	set("access-key", &account.AccessKey, *ak)
	set("secret-key", &account.SecretKey, *sk)
	set("default-bucket", &account.DefaultBucket, *defBucket)
	switch {
	case given["path-style"]:
		account.PathStyle = *pathStyle
	case !exists || given["endpoint"]:
		// Every self-hosted S3 needs path-style; only real AWS wants virtual-host.
		account.PathStyle = account.Endpoint != ""
	}

	if account.AccessKey == "" || account.SecretKey == "" {
		return usagef("-access-key and -secret-key are required (env:VAR is allowed)")
	}
	if b := account.DefaultBucket; given["default-bucket"] && b != "" && !strings.HasPrefix(b, "env:") && !bucketName(b) {
		return usagef("-default-bucket takes a bucket name, got %q", b)
	}
	if err := validEndpoint(account.Endpoint); err != nil {
		return err
	}

	cfg.Upsert(account)
	if err := cfg.Save(); err != nil {
		return err
	}
	fmt.Printf("saved account %q to %s\n", account.Name, config.Path())
	return nil
}

const accountUseUsage = "usage: scc account use <account> <bucket> | <account> --clear"

// accountUse sets the bucket an account's single-slash paths resolve against.
// "account use acct bucket" sets it and "account use acct --clear" clears it.
// The path forms "acct://bucket" and "acct:" do the same.
func accountUse(args []string) error {
	fs := flag.NewFlagSet("account use", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	clearDefault := fs.Bool("clear", false, "clear the default bucket")
	if err := parseCommandFlags(fs, "account use", args); err != nil {
		return err
	}
	name, bucket, err := useArgs(fs.Args(), *clearDefault)
	if err != nil {
		return err
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if err := cfg.SetDefaultBucket(name, bucket); err != nil {
		return err
	}
	if err := cfg.Save(); err != nil {
		return err
	}
	if bucket == "" {
		fmt.Printf("cleared default bucket for %q\n", name)
		return nil
	}
	fmt.Printf("default bucket for %q is now %q\n", name, bucket)
	return nil
}

// useArgs reads the account and the bucket from account use's positionals.
// An empty bucket means clear the default.
func useArgs(args []string, clearDefault bool) (name, bucket string, err error) {
	if clearDefault {
		if len(args) != 1 {
			return "", "", usagef("--clear takes only the account: scc account use <account> --clear")
		}
		name, err := accountArg(args[0])
		return name, "", err
	}
	switch len(args) {
	case 2:
		name, ok := bareAccountName(args[0])
		if !ok {
			return "", "", usagef("expected <account> <bucket>, got %q %q", args[0], args[1])
		}
		if args[1] == "" || !bucketName(args[1]) {
			return "", "", usagef("expected a bucket name, got %q", args[1])
		}
		return name, args[1], nil
	case 1:
		if name, ok := bareAccountName(args[0]); ok {
			return "", "", usagef("account use needs a bucket: scc account use %s <bucket>, or scc account use %s --clear", name, name)
		}
		t, err := parseTarget(args[0])
		if err != nil {
			return "", "", err
		}
		if t.key != "" {
			return "", "", usagef("expected <account>://bucket, got %q", args[0])
		}
		// "acct://" with the bucket left out is a slip, not a request to clear;
		// clearing is spelled "acct:" or --clear.
		if t.explicit && t.bucket == "" {
			return "", "", usagef("%q names no bucket; to clear the default, use scc account use %s --clear", args[0], t.acct)
		}
		return t.acct, t.bucket, nil
	}
	return "", "", usagef("%s", accountUseUsage)
}

// bucketName reports whether s can be a bucket name. Only ':' and '/' are
// checked: a bucket name never holds either, and one of them means a path
// ("minio://data") was given where the name belongs. The service judges the
// rest of the naming rules.
func bucketName(s string) bool { return !strings.ContainsAny(s, ":/") }

// validEndpoint rejects endpoints the SDK cannot use before they are stored,
// so a typo does not surface later as an obscure request error.
func validEndpoint(raw string) error {
	if raw == "" || strings.HasPrefix(raw, "env:") {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return usagef("-endpoint must be an http:// or https:// URL, got %q", raw)
	}
	return nil
}

func accountList(cfg *config.Config) error {
	if len(cfg.Accounts) == 0 {
		fmt.Printf("no accounts yet, add one:\n  scc account add local -endpoint http://127.0.0.1:9000 -access-key .. -secret-key ..\n")
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tENDPOINT\tREGION\tPATH_STYLE\tDEFAULT BUCKET\tACCESS KEY")
	for _, a := range cfg.Accounts {
		ep := a.Endpoint
		if ep == "" {
			ep = "aws"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%t\t%s\t%s\n", a.Name, ep, a.Region, a.PathStyle, a.DefaultBucket, a.AccessKey)
	}
	w.Flush()
	fmt.Printf("\nconfig: %s\n", config.Path())
	return nil
}
