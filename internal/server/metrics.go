package server

import (
	"context"
	"fmt"
	stdhttp "net/http"

	"github.com/flymuxdotdev/suno2api-go/internal/conf"

	kmetrics "github.com/go-kratos/kratos/contrib/otel/v3/metrics"
	"github.com/go-kratos/kratos/v3/middleware"
	"github.com/go-kratos/kratos/v3/transport/http"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.opentelemetry.io/otel/attribute"
	otelprom "go.opentelemetry.io/otel/exporters/prometheus"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
)

const defaultMetricsPath = "/metrics"

// Metrics records API request metrics and serves them, with Go runtime and
// process metrics, in Prometheus format on a listener of its own.
//
// Request metrics come from Kratos' OpenTelemetry middleware:
//
//	server_requests_code_total{kind, operation, code, reason}
//	server_requests_seconds{kind, operation}   (histogram)
//
// operation is the RPC (/iam.v1.AuthService/Login), so label cardinality is
// bounded by the API surface. Requests rejected before an operation runs
// (unknown paths, the CSRF filter, the SPA) are not counted.
type Metrics struct {
	middleware middleware.Middleware
	// Server is nil when server.metrics has no addr (metrics off).
	Server   *http.Server
	provider *sdkmetric.MeterProvider
}

// NewMetrics builds the meter provider and, when configured, the scrape
// server. The middleware records even when the scrape server is off, which
// costs little and keeps the HTTP server's middleware chain fixed.
func NewMetrics(c *conf.Server) (*Metrics, func(), error) {
	reg := prometheus.NewRegistry()
	reg.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
	)
	exporter, err := otelprom.New(otelprom.WithRegisterer(reg), otelprom.WithoutScopeInfo())
	if err != nil {
		return nil, nil, fmt.Errorf("metrics: prometheus exporter: %w", err)
	}
	provider := sdkmetric.NewMeterProvider(
		sdkmetric.WithResource(resource.NewSchemaless(attribute.String("service.name", "suno2api"))),
		sdkmetric.WithReader(exporter),
		sdkmetric.WithView(kmetrics.DefaultSecondsHistogramView(kmetrics.DefaultServerSecondsHistogramName)),
	)
	meter := provider.Meter("suno2api/server")
	requests, err := kmetrics.DefaultRequestsCounter(meter, kmetrics.DefaultServerRequestsCounterName)
	if err != nil {
		return nil, nil, err
	}
	seconds, err := kmetrics.DefaultSecondsHistogram(meter, kmetrics.DefaultServerSecondsHistogramName)
	if err != nil {
		return nil, nil, err
	}

	m := &Metrics{
		middleware: kmetrics.Server(kmetrics.WithRequests(requests), kmetrics.WithSeconds(seconds)),
		provider:   provider,
	}
	if mc := c.GetMetrics(); mc.GetAddr() != "" {
		path := mc.GetPath()
		if path == "" {
			path = defaultMetricsPath
		}
		opts := []http.ServerOption{http.Address(mc.GetAddr())}
		if mc.GetNetwork() != "" {
			opts = append(opts, http.Network(mc.GetNetwork()))
		}
		m.Server = http.NewServer(opts...)
		applyHTTPServerLimits(m.Server)
		m.Server.Handle(path, promhttp.HandlerFor(reg, promhttp.HandlerOpts{}))
		m.Server.HandleFunc("/", stdhttp.NotFound)
	}
	cleanup := func() { _ = provider.Shutdown(context.Background()) }
	return m, cleanup, nil
}

// Middleware records request metrics for the API servers.
func (m *Metrics) Middleware() middleware.Middleware { return m.middleware }
