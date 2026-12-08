package main

import (
	"flag"
	"fmt"
	"log/slog"
	"net"
	stdhttp "net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/conf"
	"github.com/flymuxdotdev/suno2api-go/internal/server"

	"github.com/go-kratos/kratos/contrib/otel/v3/tracing"
	"github.com/go-kratos/kratos/v3"
	"github.com/go-kratos/kratos/v3/config"
	"github.com/go-kratos/kratos/v3/config/env"
	"github.com/go-kratos/kratos/v3/config/file"
	"github.com/go-kratos/kratos/v3/log"
	"github.com/go-kratos/kratos/v3/transport"
	"github.com/go-kratos/kratos/v3/transport/http"
	"google.golang.org/protobuf/reflect/protoreflect"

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
	flag.StringVar(&flagconf, "conf", "../../configs", "config path, eg: -conf config.yaml")
	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(), "Usage: %s [flags] [command]\n\nCommands:\n  (none)            run the server\n  migrate           apply pending database migrations and exit\n  create-superuser  create a super administrator (prompts; or SUPERUSER_EMAIL / SUPERUSER_PASSWORD)\n\nFlags:\n", os.Args[0])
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

var configPlaceholderRegexp = regexp.MustCompile(`\$\{([^}]+)\}`)

// newBootstrapResolver expands ${VAR:default} placeholders and converts scalar
// values strictly according to the target protobuf field's kind. Unlike Kratos'
// WithResolveActualTypes(true), string fields (secrets, passwords, API keys)
// are never coerced into numbers/booleans and never have surrounding quotes
// stripped.
func newBootstrapResolver(rootDesc protoreflect.MessageDescriptor) config.Resolver {
	return func(input map[string]any) error {
		resolveMap(input, input, rootDesc)
		return nil
	}
}

func resolveMap(root, sub map[string]any, desc protoreflect.MessageDescriptor) {
	for k, v := range sub {
		var fd protoreflect.FieldDescriptor
		if desc != nil {
			fd = desc.Fields().ByName(protoreflect.Name(k))
			if fd == nil {
				fd = desc.Fields().ByJSONName(k)
			}
		}
		switch vt := v.(type) {
		case string:
			expanded := expandPlaceholders(vt, root)
			sub[k] = coerceForField(expanded, fd)
		case map[string]any:
			var childDesc protoreflect.MessageDescriptor
			if fd != nil && fd.Kind() == protoreflect.MessageKind {
				childDesc = fd.Message()
			}
			resolveMap(root, vt, childDesc)
		case []any:
			var elemDesc protoreflect.MessageDescriptor
			if fd != nil && fd.Kind() == protoreflect.MessageKind {
				elemDesc = fd.Message()
			}
			for i, item := range vt {
				switch it := item.(type) {
				case string:
					expanded := expandPlaceholders(it, root)
					vt[i] = coerceForField(expanded, fd)
				case map[string]any:
					resolveMap(root, it, elemDesc)
				}
			}
			sub[k] = vt
		}
	}
}

func expandPlaceholders(s string, root map[string]any) string {
	return configPlaceholderRegexp.ReplaceAllStringFunc(s, func(match string) string {
		inner := match[2 : len(match)-1]
		name, defVal, hasDef := strings.Cut(inner, ":")
		name = strings.TrimSpace(name)
		if v, ok := lookupConfigValue(root, name); ok {
			return v
		}
		if hasDef {
			return defVal
		}
		return ""
	})
}

func lookupConfigValue(root map[string]any, name string) (string, bool) {
	if raw, ok := root[name]; ok {
		return scalarToString(raw)
	}
	parts := strings.Split(name, ".")
	cur := root
	for i, p := range parts {
		raw, ok := cur[p]
		if !ok {
			return "", false
		}
		if i == len(parts)-1 {
			return scalarToString(raw)
		}
		next, ok := raw.(map[string]any)
		if !ok {
			return "", false
		}
		cur = next
	}
	return "", false
}

func scalarToString(v any) (string, bool) {
	switch t := v.(type) {
	case string:
		return t, true
	case []byte:
		return string(t), true
	case bool:
		return strconv.FormatBool(t), true
	case int:
		return strconv.Itoa(t), true
	case int64:
		return strconv.FormatInt(t, 10), true
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64), true
	default:
		return "", false
	}
}

func coerceForField(s string, fd protoreflect.FieldDescriptor) any {
	if fd == nil {
		return s
	}
	switch fd.Kind() {
	case protoreflect.BoolKind:
		if b, err := strconv.ParseBool(strings.TrimSpace(s)); err == nil {
			return b
		}
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind,
		protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		if i, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64); err == nil {
			return i
		}
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind,
		protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		if u, err := strconv.ParseUint(strings.TrimSpace(s), 10, 64); err == nil {
			return u
		}
	case protoreflect.FloatKind, protoreflect.DoubleKind:
		if f, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err == nil {
			return f
		}
	}
	return s
}

// loadConfig reads the config files under path, with every SUNO2API_*
// variable over them, into a Bootstrap. What it returns releases the
// config's resources.
func loadConfig(path string) (*conf.Bootstrap, func(), error) {
	c := config.New(
		config.WithSource(
			file.NewSource(path),
			env.NewSource("SUNO2API_"),
		),
		config.WithResolver(newBootstrapResolver(new(conf.Bootstrap).ProtoReflect().Descriptor())),
	)
	if err := c.Load(); err != nil {
		c.Close()
		return nil, nil, err
	}
	var bc conf.Bootstrap
	if err := c.Scan(&bc); err != nil {
		c.Close()
		return nil, nil, err
	}
	return &bc, func() { c.Close() }, nil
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
	bc, closeConfig, err := loadConfig(flagconf)
	if err != nil {
		panic(err)
	}
	defer closeConfig()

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
