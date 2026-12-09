package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	mcpserver "github.com/flymuxdotdev/suno2api-go/internal/mcp"

	_ "go.uber.org/automaxprocs"
)

// go build -ldflags "-X main.Version=x.y.z"
var Version = "dev"

func envString(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

// envDuration reads a duration from key. An unset or blank variable yields
// fallback; one that is set but cannot be parsed is an error, never a
// silent fallback.
func envDuration(key string, fallback time.Duration) (time.Duration, error) {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return fallback, fmt.Errorf("%s: invalid duration %q (use e.g. \"60s\")", key, v)
	}
	return d, nil
}

// envBool reads a boolean from key, as envDuration does. A switch such as
// SUNO2API_MCP_REQUIRE_AUTH_HEADER=yes must stop the server rather than
// quietly leave the switch off.
func envBool(key string, fallback bool) (bool, error) {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return fallback, fmt.Errorf("%s: invalid boolean %q (use true or false)", key, v)
	}
	return b, nil
}

// envErrors collects the environment variables that failed to parse, so all
// of them are reported at once.
type envErrors []error

func (e *envErrors) duration(key string, fallback time.Duration) time.Duration {
	d, err := envDuration(key, fallback)
	if err != nil {
		*e = append(*e, err)
	}
	return d
}

func (e *envErrors) boolean(key string, fallback bool) bool {
	b, err := envBool(key, fallback)
	if err != nil {
		*e = append(*e, err)
	}
	return b
}

func runHealthcheck(addr string) error {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		addr = mcpserver.DefaultAddr
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid listen address %q: %w", addr, err)
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://" + net.JoinHostPort(host, port) + "/health")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("healthcheck returned status %d", resp.StatusCode)
	}
	return nil
}

func main() {
	defaults := mcpserver.DefaultConfig()

	var (
		addr                       string
		path                       string
		upstreamURL                string
		profile                    string
		requestTimeout             time.Duration
		waitTimeout                time.Duration
		pollInterval               time.Duration
		corsOrigins                string
		disableLocalhostProtection bool
		requireAuthHeader          bool
		envErrs                    envErrors
	)

	flag.StringVar(&addr, "addr", envString("SUNO2API_MCP_ADDR", defaults.Addr), "HTTP listen address (env: SUNO2API_MCP_ADDR)")
	flag.StringVar(&path, "path", envString("SUNO2API_MCP_PATH", defaults.Path), "Streamable HTTP MCP endpoint path (env: SUNO2API_MCP_PATH)")
	flag.StringVar(&upstreamURL, "upstream", envString("SUNO2API_MCP_UPSTREAM_URL", defaults.UpstreamURL), "Upstream Suno /v0/ base URL (Flymux or suno2api-go) (env: SUNO2API_MCP_UPSTREAM_URL)")
	flag.StringVar(&profile, "profile", envString("SUNO2API_MCP_PROFILE", string(defaults.Profile)), "Tool profile: gateway (Flymux + suno2api-go) or direct (suno2api-go direct) (env: SUNO2API_MCP_PROFILE)")
	flag.DurationVar(&requestTimeout, "request-timeout", envErrs.duration("SUNO2API_MCP_REQUEST_TIMEOUT", defaults.RequestTimeout), "Per-request upstream timeout (env: SUNO2API_MCP_REQUEST_TIMEOUT)")
	flag.DurationVar(&waitTimeout, "wait-timeout", envErrs.duration("SUNO2API_MCP_WAIT_TIMEOUT", defaults.WaitTimeout), "Max wait duration for task-wait / audio-wait (env: SUNO2API_MCP_WAIT_TIMEOUT)")
	flag.DurationVar(&pollInterval, "poll-interval", envErrs.duration("SUNO2API_MCP_POLL_INTERVAL", defaults.PollInterval), "Polling interval for task-wait / audio-wait (env: SUNO2API_MCP_POLL_INTERVAL)")
	flag.StringVar(&corsOrigins, "cors-origins", envString("SUNO2API_MCP_CORS_ORIGINS", defaults.CORSAllowedOrigins), "Allowed CORS origins ('*' or comma-separated list; empty disables CORS) (env: SUNO2API_MCP_CORS_ORIGINS)")
	flag.BoolVar(&disableLocalhostProtection, "disable-localhost-protection", envErrs.boolean("SUNO2API_MCP_DISABLE_LOCALHOST_PROTECTION", defaults.DisableLocalhostProtection), "Disable SDK localhost DNS-rebinding guard for reverse-proxied deployments (env: SUNO2API_MCP_DISABLE_LOCALHOST_PROTECTION)")
	flag.BoolVar(&requireAuthHeader, "require-auth-header", envErrs.boolean("SUNO2API_MCP_REQUIRE_AUTH_HEADER", defaults.RequireAuthHeader), "Require Bearer authentication (Authorization header or ?token query param) on all MCP HTTP calls including initialize and tools/list (env: SUNO2API_MCP_REQUIRE_AUTH_HEADER)")
	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(), "Usage: %s [flags] [command]\n\nCommands:\n  (none)       run the Streamable HTTP MCP server\n  healthcheck  probe /health and exit\n\nFlags:\n", os.Args[0])
		flag.PrintDefaults()
	}
	flag.Parse()

	if err := errors.Join(envErrs...); err != nil {
		fmt.Fprintln(os.Stderr, "invalid environment:", err)
		os.Exit(2)
	}

	if flag.Arg(0) == "healthcheck" {
		if err := runHealthcheck(addr); err != nil {
			fmt.Fprintln(os.Stderr, "healthcheck:", err)
			os.Exit(1)
		}
		return
	}
	if cmd := flag.Arg(0); cmd != "" {
		fmt.Fprintf(os.Stderr, "unknown command %q\n", cmd)
		flag.Usage()
		os.Exit(2)
	}

	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	})).With(
		slog.String("service.name", "suno2api-mcp"),
		slog.String("service.version", Version),
	)
	slog.SetDefault(logger)

	cfg := mcpserver.Config{
		Addr:                       addr,
		Path:                       path,
		UpstreamURL:                upstreamURL,
		Profile:                    mcpserver.Profile(strings.ToLower(strings.TrimSpace(profile))),
		RequestTimeout:             requestTimeout,
		WaitTimeout:                waitTimeout,
		PollInterval:               pollInterval,
		CORSAllowedOrigins:         corsOrigins,
		DisableLocalhostProtection: disableLocalhostProtection,
		RequireAuthHeader:          requireAuthHeader,
		Version:                    Version,
	}
	normalized, err := cfg.Normalize()
	if err != nil {
		logger.Error("invalid configuration", "err", err)
		os.Exit(1)
	}

	handler, err := mcpserver.NewHTTPHandler(normalized, logger)
	if err != nil {
		logger.Error("failed to initialize MCP server", "err", err)
		os.Exit(1)
	}

	httpServer := &http.Server{
		Addr:              normalized.Addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("starting Suno2API MCP server",
			"addr", normalized.Addr,
			"path", normalized.Path,
			"upstream", normalized.UpstreamURL,
			"profile", normalized.Profile,
			"require_auth_header", normalized.RequireAuthHeader,
		)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	select {
	case err := <-errCh:
		if err != nil {
			logger.Error("MCP server stopped with error", "err", err)
			os.Exit(1)
		}
	case sig := <-sigCh:
		logger.Info("shutting down MCP server", "signal", sig.String())
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := httpServer.Shutdown(shutdownCtx); err != nil {
			logger.Error("graceful shutdown failed", "err", err)
			os.Exit(1)
		}
	}
}
