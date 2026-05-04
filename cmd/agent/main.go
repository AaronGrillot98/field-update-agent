// Command field-update-agent keeps a forward-deployed device updated
// against a central distribution endpoint under DDIL conditions.
//
// Subcommands:
//
//	run        — daemon mode, poll forever
//	check      — single update cycle, exit 0 on success / 1 on failure
//	status     — print current state JSON
//	rollback   — manually revert to previous version
//	version    — print agent version
//
// Common flags:
//
//	--config PATH   path to TOML config (default /etc/field-update-agent.toml)
//	--log-format    json (default) | text
//	--log-level     debug | info (default) | warn | error
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/AaronGrillot98/field-update-agent/internal/agent"
	"github.com/AaronGrillot98/field-update-agent/internal/config"
	"github.com/AaronGrillot98/field-update-agent/internal/install"
	"github.com/AaronGrillot98/field-update-agent/internal/state"
	"github.com/AaronGrillot98/field-update-agent/internal/verify"
)

const version = "0.1.0"

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "run":
		os.Exit(cmdRun(os.Args[2:]))
	case "check":
		os.Exit(cmdCheck(os.Args[2:]))
	case "status":
		os.Exit(cmdStatus(os.Args[2:]))
	case "rollback":
		os.Exit(cmdRollback(os.Args[2:]))
	case "version", "-V", "--version":
		fmt.Println(version)
	case "help", "-h", "--help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "unknown subcommand: %s\n", os.Args[1])
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, `field-update-agent — DDIL-aware Sigstore-verified updater

Usage:
  field-update-agent run        [--config PATH] [--log-format json|text] [--log-level LEVEL]
  field-update-agent check      [--config PATH] [--log-format json|text]
  field-update-agent status     [--config PATH]
  field-update-agent rollback   [--config PATH]
  field-update-agent version

Default config: /etc/field-update-agent.toml`)
}

type commonFlags struct {
	configPath string
	logFormat  string
	logLevel   string
}

func bindCommon(fs *flag.FlagSet) *commonFlags {
	c := &commonFlags{}
	fs.StringVar(&c.configPath, "config", "/etc/field-update-agent.toml", "path to TOML config")
	fs.StringVar(&c.logFormat, "log-format", "json", "json | text")
	fs.StringVar(&c.logLevel, "log-level", "info", "debug | info | warn | error")
	return c
}

func newLogger(format, level string) *slog.Logger {
	var lvl slog.Level
	switch level {
	case "debug":
		lvl = slog.LevelDebug
	case "warn":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	default:
		lvl = slog.LevelInfo
	}
	opts := &slog.HandlerOptions{Level: lvl}
	if format == "text" {
		return slog.New(slog.NewTextHandler(os.Stderr, opts))
	}
	return slog.New(slog.NewJSONHandler(os.Stderr, opts))
}

func cmdRun(args []string) int {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	cf := bindCommon(fs)
	_ = fs.Parse(args)

	cfg, st, log, code := bootstrap(cf)
	if code != 0 {
		return code
	}

	v := &verify.CosignVerifier{}
	a := agent.New(cfg, st, v, log)

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	if err := a.Run(ctx); err != nil && err != context.Canceled {
		log.Error("agent exited with error", "err", err)
		return 1
	}
	return 0
}

func cmdCheck(args []string) int {
	fs := flag.NewFlagSet("check", flag.ExitOnError)
	cf := bindCommon(fs)
	_ = fs.Parse(args)

	cfg, st, log, code := bootstrap(cf)
	if code != 0 {
		return code
	}

	v := &verify.CosignVerifier{}
	a := agent.New(cfg, st, v, log)

	if err := a.CheckOnce(context.Background()); err != nil {
		log.Error("check failed", "err", err)
		_ = state.Save(cfg.StateDir, st)
		return 1
	}
	if err := state.Save(cfg.StateDir, st); err != nil {
		log.Error("could not persist state", "err", err)
		return 1
	}
	return 0
}

func cmdStatus(args []string) int {
	fs := flag.NewFlagSet("status", flag.ExitOnError)
	cf := bindCommon(fs)
	_ = fs.Parse(args)

	cfg, st, _, code := bootstrap(cf)
	if code != 0 {
		return code
	}
	out := map[string]any{
		"version":      version,
		"manifest_url": cfg.ManifestURL,
		"state_dir":    cfg.StateDir,
		"state":        st,
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(out); err != nil {
		fmt.Fprintln(os.Stderr, "encode status:", err)
		return 1
	}
	return 0
}

func cmdRollback(args []string) int {
	fs := flag.NewFlagSet("rollback", flag.ExitOnError)
	cf := bindCommon(fs)
	_ = fs.Parse(args)

	cfg, st, log, code := bootstrap(cf)
	if code != 0 {
		return code
	}

	if st.PreviousVersion == "" || st.PreviousPath == "" {
		log.Error("no previous version to roll back to")
		return 1
	}
	layout := install.Layout{StateDir: cfg.StateDir}
	if err := layout.Rollback(st.PreviousPath); err != nil {
		log.Error("rollback failed", "err", err)
		return 1
	}
	st.Rollback()
	if err := state.Save(cfg.StateDir, st); err != nil {
		log.Error("persist rolled-back state", "err", err)
		return 1
	}
	log.Info("rolled back",
		"now_current", st.CurrentVersion, "now_previous", st.PreviousVersion)
	return 0
}

// bootstrap loads config + state and returns them along with a logger.
// On error, prints to stderr and returns a non-zero exit code so the
// subcommand can ``return code``.
func bootstrap(cf *commonFlags) (*config.Config, *state.State, *slog.Logger, int) {
	log := newLogger(cf.logFormat, cf.logLevel)

	configPath, _ := filepath.Abs(cf.configPath)
	cfg, err := config.Load(configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "config: %v\n", err)
		return nil, nil, log, 2
	}
	st, err := state.Load(cfg.StateDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "state: %v\n", err)
		return nil, nil, log, 2
	}
	return cfg, st, log, 0
}
