package cli

import (
	"flag"
	"io"

	"github.com/akisaya/scc/internal/config"
	"github.com/akisaya/scc/internal/web"
)

func webCmd(args []string, version string) error {
	fs := flag.NewFlagSet("web", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	addr := fs.String("addr", "", "listen address, e.g. 127.0.0.1:8080")
	if err := parseFlags(fs, "web", args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return usagef("usage: scc web [-addr host:port]")
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	listen, token, err := cfg.Server()
	if err != nil {
		return err
	}
	cfg.Listen, cfg.Token = listen, token
	if *addr != "" {
		cfg.Listen = *addr
	}
	if cfg.Listen == "" {
		cfg.Listen = "127.0.0.1:8080"
	}
	return web.Serve(cfg, version)
}
