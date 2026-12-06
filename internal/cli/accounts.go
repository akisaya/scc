package cli

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/akisaya/scc/internal/config"

	"golang.org/x/term"
)

var accountAddValueFlags = []string{"endpoint", "region", "access-key", "secret-key", "default-bucket"}

func accountsCmd(args []string) error {
	if len(args) == 0 {
		return usagef("usage: scc accounts <add|list|rm>")
	}
	command, want := "", 0
	switch args[0] {
	case "add":
		return accountsAdd(args[1:])
	case "list", "ls":
		command = "accounts list"
	case "rm", "remove":
		command, want = "accounts rm", 1
	default:
		return usagef("unknown subcommand %q", args[0])
	}
	fs := flag.NewFlagSet(command, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	if err := parseFlags(fs, command, flagsFirst(args[1:])); err != nil {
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
		return accountsList(cfg)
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

func accountsAdd(args []string) error {
	fs := flag.NewFlagSet("accounts add", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	endpoint := fs.String("endpoint", "", "S3 endpoint URL")
	region := fs.String("region", "us-east-1", "region")
	ak := fs.String("access-key", "", "access key id")
	sk := fs.String("secret-key", "", "secret access key, env:VAR, or - to read from stdin")
	pathStyle := fs.Bool("path-style", false, "use path-style addressing")
	defBucket := fs.String("default-bucket", "", "default bucket")
	if err := parseFlags(fs, "accounts add", flagsFirst(args, accountAddValueFlags...)); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return usagef("usage: scc accounts add <name> [flags]")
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
		return usagef("-access-key and -secret-key are required (env:VAR is allowed; -secret-key - reads stdin)")
	}
	if account.SecretKey == "-" {
		if account.SecretKey, err = readSecret(); err != nil {
			return err
		}
		if account.SecretKey == "" {
			return errors.New("the secret key read from stdin is empty")
		}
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

// readSecret reads a secret given as "-" from standard input: without echo
// when a terminal is attached, otherwise the first line, which suits
// "printf '%s' "$SECRET" | scc accounts add ...".
func readSecret() (string, error) {
	if term.IsTerminal(int(os.Stdin.Fd())) {
		fmt.Fprint(os.Stderr, "secret key: ")
		secret, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		if err != nil {
			return "", fmt.Errorf("could not read the secret key: %w", err)
		}
		return strings.TrimRight(string(secret), "\r\n"), nil
	}
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && line == "" {
		if errors.Is(err, io.EOF) {
			return "", errors.New("no secret key on standard input")
		}
		return "", fmt.Errorf("could not read the secret key: %w", err)
	}
	return strings.TrimRight(line, "\r\n"), nil
}

func accountsList(cfg *config.Config) error {
	if len(cfg.Accounts) == 0 {
		fmt.Printf("no accounts yet, add one:\n  scc accounts add local -endpoint http://127.0.0.1:9000 -access-key .. -secret-key ..\n")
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
