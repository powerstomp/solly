package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/powerstomp/sovlseek/internal/api"
	"github.com/powerstomp/sovlseek/internal/config"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		slog.Error("sovlseekd exited with error", "err", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("sovlseekd", flag.ContinueOnError)
	configPath := fs.String("config", "config.json", "path to JSON config file")
	httpAddr := fs.String("http", "", "override HTTP listen address (e.g. 127.0.0.1:12235 or unix:/tmp/sovlseek.sock)")
	listenPort := fs.Uint("port", 0, "override Soulseek peer listen port")
	dataDir := fs.String("data-dir", "", "override SQLite/state data directory")
	noConnect := fs.Bool("no-connect", false, "do not auto-connect to Soulseek on startup")
	noScan := fs.Bool("no-scan", false, "do not scan shares on startup")
	defaultLogLevel := strings.TrimSpace(os.Getenv("SOVLSEEK_LOG_LEVEL"))
	if defaultLogLevel == "" {
		defaultLogLevel = "info"
	}
	logLevel := fs.String("log-level", defaultLogLevel, "log level (debug, info, warn, error; env: SOVLSEEK_LOG_LEVEL)")
	defaultPprof := parseEnvBool(os.Getenv("SOVLSEEK_PPROF"))
	enablePprof := fs.Bool("pprof", defaultPprof, "mount auth-protected /debug/pprof/ endpoints (env: SOVLSEEK_PPROF)")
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

	d, err := newDaemon(ctx, logger, *configPath, cfg)
	if err != nil {
		return err
	}
	d.enableDebug = *enablePprof

	d.Start(ctx, *noConnect, *noScan)

	logger.Info("sovlseekd started",
		"http", cfg.HTTPListenAddr,
		"slsk_port", cfg.ListenPort,
		"data_dir", cfg.DataDir,
	)

	httpErr := api.ListenAndServe(ctx, secCfg, d.httpHandler())

	logger.Info("sovlseekd shutting down")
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
