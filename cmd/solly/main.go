package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/powerstomp/solly/internal/api"
	"github.com/powerstomp/solly/internal/buildinfo"
	"github.com/powerstomp/solly/internal/config"
	"github.com/powerstomp/solly/internal/daemon"
	"github.com/powerstomp/solly/internal/selfupdate"
)

func main() {
	selfupdate.CleanupStaleExecutable()
	if err := run(os.Args[1:], os.Stderr); err != nil {
		if !errors.Is(err, flag.ErrHelp) {
			slog.Error("solly exited with error", "err", err)
			os.Exit(1)
		}
		os.Exit(0)
	}
}

func run(args []string, out io.Writer) error {
	if len(args) == 0 {
		printUsage(out)
		return errors.New("subcommand required (e.g. \"solly serve\")")
	}

	switch args[0] {
	case "serve":
		return runServe(args[1:])
	case "update":
		return runUpdate(args[1:], out)
	case "version", "-v", "--version":
		_, err := fmt.Fprintln(out, buildinfo.Get().String())
		return err
	case "help", "-h", "--help":
		printUsage(out)
		return nil
	default:
		printUsage(out)
		return fmt.Errorf("unknown subcommand %q", args[0])
	}
}

func printUsage(out io.Writer) {
	_, _ = fmt.Fprint(out, `solly - headless Soulseek daemon and embedded Web UI

Usage:
  solly <command> [flags]

Commands:
  serve    Start the Soulseek daemon and HTTP/Web UI server
  update   Manually check for or install a new release
  version  Print build version information
  help     Show this help message

Run "solly serve -h" for server flags, or "solly update -h" for update flags.
`)
}

func runServe(args []string) error {
	fs := flag.NewFlagSet("solly serve", flag.ContinueOnError)
	configPath := fs.String("config", "config.json", "path to JSON config file")
	httpAddr := fs.String("http", "", "override HTTP listen address (e.g. 127.0.0.1:12235 or unix:/tmp/solly.sock)")
	listenPort := fs.Uint("port", 0, "override Soulseek peer listen port")
	dataDir := fs.String("data-dir", "", "override SQLite/state data directory")
	noConnect := fs.Bool("no-connect", false, "do not auto-connect to Soulseek on startup")
	noScan := fs.Bool("no-scan", false, "do not scan shares on startup")
	defaultLogLevel := strings.TrimSpace(os.Getenv("SOLLY_LOG_LEVEL"))
	if defaultLogLevel == "" {
		defaultLogLevel = "info"
	}
	logLevel := fs.String("log-level", defaultLogLevel, "log level (debug, info, warn, error; env: SOLLY_LOG_LEVEL)")
	defaultPprof := parseEnvBool(os.Getenv("SOLLY_PPROF"))
	enablePprof := fs.Bool("pprof", defaultPprof, "mount auth-protected /debug/pprof/ endpoints (env: SOLLY_PPROF)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{
		Level: parseLogLevel(*logLevel),
	}))

	cfg, err := config.Load(*configPath)
	if err != nil {
		return fmt.Errorf("load config %q: %w", *configPath, err)
	}
	if *httpAddr != "" {
		cfg.HTTPListenAddr = *httpAddr
	}
	if *listenPort > 0 && *listenPort <= 65535 {
		cfg.ListenPort = uint16(*listenPort)
	}
	if *dataDir != "" {
		cfg.DataDir = *dataDir
	}
	cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		return fmt.Errorf("invalid config: %w", err)
	}

	secCfg := api.SecurityConfig{
		ListenAddr:     cfg.HTTPListenAddr,
		AuthToken:      cfg.HTTPAuthToken,
		AllowedOrigins: cfg.AllowedOrigins,
	}
	if err := api.ValidateSecurity(secCfg); err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	d, err := daemon.New(ctx, logger, *configPath, cfg)
	if err != nil {
		return err
	}
	d.SetDebug(*enablePprof)

	d.Start(ctx, *noConnect, *noScan)

	logger.Info("solly started",
		"http", cfg.HTTPListenAddr,
		"slsk_port", cfg.ListenPort,
		"data_dir", cfg.DataDir,
	)

	httpErr := api.ListenAndServe(ctx, secCfg, d.HTTPHandler())

	logger.Info("solly shutting down")
	shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := d.Shutdown(shutCtx); err != nil {
		return fmt.Errorf("graceful shutdown: %w", err)
	}
	return httpErr
}

func parseEnvBool(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func parseLogLevel(lvl string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(lvl)) {
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}
