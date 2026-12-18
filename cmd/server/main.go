package main

import (
	"flag"
	"fmt"
	"log/slog"
	"net"
	stdhttp "net/http"
	"os"
	"strings"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/server"

	"github.com/go-kratos/kratos/contrib/otel/v3/tracing"
	"github.com/go-kratos/kratos/v3"
	"github.com/go-kratos/kratos/v3/log"
	"github.com/go-kratos/kratos/v3/transport"
	"github.com/go-kratos/kratos/v3/transport/http"

	_ "go.uber.org/automaxprocs"
)

// go build -ldflags "-X main.Version=x.y.z"
var (
	// Name is the name of the compiled software.
	Name string
	// Version is the version of the compiled software.
	Version string
	// BuildChannel identifies how this binary was distributed ("source", "container", or "binary").
	BuildChannel = biz.BuildChannelSource
	// flagconf is the config flag.
	flagconf string

	id, _ = os.Hostname()
)

func init() {
	flag.StringVar(&flagconf, "conf", "", "config file or directory path (default: auto-discover or built-in defaults)")
	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(), "Usage: %s [flags] [command]\n\nCommands:\n  (none)            run the server\n  migrate           apply pending database migrations and exit\n  create-superuser  create a super administrator (prompts; or SUPERUSER_EMAIL / SUPERUSER_PASSWORD)\n  healthcheck       check local HTTP /api/health endpoint and exit\n\nFlags:\n", os.Args[0])
		flag.PrintDefaults()
	}
}

func newApp(logger *slog.Logger, hs *http.Server, metrics *server.Metrics, worker *server.Worker) *kratos.App {
	servers := []transport.Server{hs}
	stopTimeout := 30 * time.Second
	// The background worker, unless server.worker.enabled is false. The app
	// waits as long as the worker lets its tasks finish, and a little more.
	if worker != nil {
		servers = append(servers, worker)
		stopTimeout = max(stopTimeout, worker.ShutdownTimeout()+10*time.Second)
	}
	// The Prometheus endpoint runs on its own port, when configured.
	if metrics.Server != nil {
		servers = append(servers, metrics.Server)
	}
	return kratos.New(
		kratos.ID(id),
		kratos.Name(Name),
		kratos.Version(Version),
		kratos.Metadata(map[string]string{}),
		kratos.Logger(logger),
		kratos.StopTimeout(stopTimeout),
		kratos.Server(servers...),
	)
}

func runHealthcheck() error {
	addr := strings.TrimSpace(os.Getenv("SUNO2API_HTTP_ADDR"))
	if addr == "" {
		addr = "127.0.0.1:8000"
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid SUNO2API_HTTP_ADDR %q: %w", addr, err)
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	client := &stdhttp.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://" + net.JoinHostPort(host, port) + "/api/health")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != stdhttp.StatusOK {
		return fmt.Errorf("healthcheck returned status %d", resp.StatusCode)
	}
	return nil
}

func main() {
	flag.Parse()
	if flag.Arg(0) == "healthcheck" {
		if err := runHealthcheck(); err != nil {
			fmt.Fprintln(os.Stderr, "healthcheck:", err)
			os.Exit(1)
		}
		return
	}
	logger := log.NewLogger(
		slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{
			AddSource: true,
			Level:     slog.LevelInfo,
		}),
		log.WithExtractor(tracing.TraceAttrs),
	).With(
		slog.String("service.id", id),
		slog.String("service.name", Name),
		slog.String("service.version", Version),
	)
	log.SetDefault(logger)
	exePath, _ := os.Executable()
	bc, confSource, closeConfig, err := loadBootstrapConfig(flagconf, exePath)
	if err != nil {
		log.Error("failed to load configuration", "err", err)
		os.Exit(1)
	}
	defer closeConfig()
	log.Info("configuration loaded", "source", confSource)

	switch cmd := flag.Arg(0); cmd {
	case "":
	case "migrate":
		if err := migrate(bc.Data); err != nil {
			log.Error("migrate failed", "err", err)
			os.Exit(1)
		}
		return
	case "create-superuser":
		if err := createSuperuser(bc.Data, flag.Args()[1:]); err != nil {
			fmt.Fprintln(os.Stderr, "create-superuser:", err)
			os.Exit(1)
		}
		return
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n", cmd)
		flag.Usage()
		os.Exit(2)
	}

	app, cleanup, err := buildApp(bc.Server, bc.Data, bc.Auth, bc.Update, biz.BuildInfo{
		Version: Version,
		Channel: BuildChannel,
	}, logger)
	if err != nil {
		panic(err)
	}
	defer cleanup()

	// start and wait for stop signal
	if err := app.Run(); err != nil {
		panic(err)
	}
}
