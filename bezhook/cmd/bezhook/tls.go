package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/megamen32/gptadmin/bezhook/internal/bezhook"
	"github.com/megamen32/gptadmin/bezhook/readeridentity"
)

func runTLS(args []string) int {
	var req bezhook.TLSRequest
	fs := flag.NewFlagSet("bezhook tls", flag.ContinueOnError)
	fs.StringVar(&req.Sub, "sub", "", "required exact DNS label; shared fleet requires tls-<label>")
	fs.StringVar(&req.TTL, "ttl", "", "publication lifetime (default 72h); 0 unlimited on own frps")
	fs.StringVar(&req.Domain, "domain", "", "own frps public DNS suffix")
	fs.StringVar(&req.Endpoint, "endpoints", "", "one own frps control endpoint, host:port")
	fs.StringVar(&req.Token, "token", "", "own frps auth token (prefer BEZHOOK_TOKEN or config)")
	fs.IntVar(&req.PublicPort, "public-port", 443, "public HTTPS port")
	startup := fs.Duration("startup-timeout", 20*time.Second, "deadline for startup and public TLS readiness")
	config := fs.String("config", "", "settings file (default ~/.bezhook.toml)")
	identityDir := fs.String("identity-dir", "", "shared TLS identity directory (default: bezhook/tls-publisher under the user config directory)")
	if err := fs.Parse(reorderLeadingPort(args)); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() != 1 || *startup <= 0 {
		return complain("usage: bezhook tls --sub <name> [flags] <local-TLS-port>; startup timeout must be positive")
	}
	port, err := strconv.Atoi(fs.Arg(0))
	if err != nil {
		return complain("invalid local TLS port")
	}
	req.Port = port
	fc, env, err := bezhook.Settings(*config, os.Environ())
	if err != nil {
		return complain(err.Error())
	}
	plan, err := bezhook.ResolveTLS(req, fc, env, readerPort)
	if err != nil {
		return complain(err.Error())
	}
	if !plan.Reader && *identityDir != "" {
		return complain("--identity-dir applies only to the shared fleet")
	}
	quietFRP()
	ctx, interrupt := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer interrupt()
	engine, id, err := claim(plan.Plan)
	if err != nil {
		return complain(err.Error())
	}
	defer engine.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if link, ok := engine.Context(id); ok {
		defer context.AfterFunc(link, cancel)()
	} else {
		return complain("publication closed before startup")
	}
	err = bezhook.RunTLS(ctx, plan, *startup, func() (string, error) {
		return tlsIdentity(*identityDir)
	}, func() error {
		engine.Move(id, bezhook.Hostname(plan.URL))
		return json.NewEncoder(os.Stdout).Encode(struct {
			URL   string `json:"url"`
			Ready bool   `json:"ready"`
		}{plan.URL, true})
	})
	if err != nil && !errors.Is(err, context.Canceled) {
		return complain(err.Error())
	}
	return 0
}

func tlsIdentity(dir string) (string, error) {
	if dir == "" {
		config, err := os.UserConfigDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(config, "bezhook", "tls-publisher")
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0700); err != nil {
		return "", err
	}
	id, err := readeridentity.Prepare(dir, true)
	return id.Key, err
}
