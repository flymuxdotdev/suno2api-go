package main

import (
	"flag"
	"fmt"
	"log/slog"
	"os"

	"github.com/aapeli/suno2api-go/internal/conf"
	"github.com/aapeli/suno2api-go/internal/server"

	"github.com/go-kratos/kratos/contrib/otel/v3/tracing"
	"github.com/go-kratos/kratos/v3"
	"github.com/go-kratos/kratos/v3/config"
	"github.com/go-kratos/kratos/v3/config/env"
	"github.com/go-kratos/kratos/v3/config/file"
	"github.com/go-kratos/kratos/v3/log"
	"github.com/go-kratos/kratos/v3/transport"
	"github.com/go-kratos/kratos/v3/transport/grpc"
	"github.com/go-kratos/kratos/v3/transport/http"

	_ "go.uber.org/automaxprocs"
)

// go build -ldflags "-X main.Version=x.y.z"
var (
	// Name is the name of the compiled software.
	Name string
	// Version is the version of the compiled software.
	Version string
	// flagconf is the config flag.
	flagconf string

	id, _ = os.Hostname()
)

func init() {
	flag.StringVar(&flagconf, "conf", "../../configs", "config path, eg: -conf config.yaml")
	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(), "Usage: %s [flags] [command]\n\nCommands:\n  (none)            run the server\n  migrate           apply pending database migrations and exit\n  create-superuser  create a super administrator (prompts; or SUPERUSER_EMAIL / SUPERUSER_PASSWORD)\n\nFlags:\n", os.Args[0])
		flag.PrintDefaults()
	}
}

func newApp(logger *slog.Logger, gs *grpc.Server, hs *http.Server, metrics *server.Metrics) *kratos.App {
	servers := []transport.Server{hs}
	// gs is nil while gRPC is turned off (no server.grpc in the config).
	if gs != nil {
		servers = append(servers, gs)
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
		kratos.Server(servers...),
	)
}

func main() {
	flag.Parse()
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
	c := config.New(
		config.WithSource(
			file.NewSource(flagconf),
			env.NewSource("SUNO2API_"),
		),
		// ${VAR:default} placeholders resolve to strings; convert them back
		// to numbers and booleans so ports and flags can come from env.
		config.WithResolveActualTypes(true),
	)
	defer c.Close()

	if err := c.Load(); err != nil {
		panic(err)
	}

	var bc conf.Bootstrap
	if err := c.Scan(&bc); err != nil {
		panic(err)
	}

	switch cmd := flag.Arg(0); cmd {
	case "":
	case "migrate":
		if err := migrate(bc.Data); err != nil {
			log.Error("migrate failed", "err", err)
			os.Exit(1)
		}
		return
	case "create-superuser":
		if err := createSuperuser(bc.Data, bc.Auth); err != nil {
			fmt.Fprintln(os.Stderr, "create-superuser:", err)
			os.Exit(1)
		}
		return
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n", cmd)
		flag.Usage()
		os.Exit(2)
	}

	app, cleanup, err := wireApp(bc.Server, bc.Data, bc.Auth, logger)
	if err != nil {
		panic(err)
	}
	defer cleanup()

	// start and wait for stop signal
	if err := app.Run(); err != nil {
		panic(err)
	}
}
