package server

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/conf"

	kerrors "github.com/go-kratos/kratos/v3/errors"
	"github.com/go-kratos/kratos/v3/transport"
)

type fakeTransport struct{ op string }

func (f fakeTransport) Kind() transport.Kind            { return transport.KindHTTP }
func (f fakeTransport) Endpoint() string                { return "" }
func (f fakeTransport) Operation() string               { return f.op }
func (f fakeTransport) RequestHeader() transport.Header { return nil }
func (f fakeTransport) ReplyHeader() transport.Header   { return nil }

func TestMetricsOffWithoutAddr(t *testing.T) {
	m, cleanup, err := NewMetrics(&conf.Server{})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if m.Server != nil {
		t.Fatal("a scrape server was built without server.metrics")
	}
}

func TestMetricsRecordAndServe(t *testing.T) {
	m, cleanup, err := NewMetrics(&conf.Server{Metrics: &conf.Server_Metrics{Addr: "127.0.0.1:0"}})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()

	ctx := transport.NewServerContext(context.Background(), fakeTransport{op: "/iam.v1.AuthService/Login"})
	handler := m.Middleware()(func(context.Context, any) (any, error) {
		return nil, kerrors.Unauthorized("INVALID_CREDENTIALS", "no")
	})
	_, _ = handler(ctx, nil)

	scrape := func(path string) (int, string) {
		rec := httptest.NewRecorder()
		m.Server.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		body, _ := io.ReadAll(rec.Body)
		return rec.Code, string(body)
	}
	code, body := scrape("/metrics")
	if code != http.StatusOK {
		t.Fatalf("/metrics = %d", code)
	}
	for _, want := range []string{
		`server_requests_code_total{code="401",kind="http",operation="/iam.v1.AuthService/Login",reason="INVALID_CREDENTIALS"} 1`,
		`server_requests_seconds_count{kind="http",operation="/iam.v1.AuthService/Login"} 1`,
		`service_name="suno2api"`,
		"go_goroutines",
		"process_",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("/metrics lacks %s", want)
		}
	}
	// The scrape port serves nothing else.
	if code, _ := scrape("/api/auth/config"); code != http.StatusNotFound {
		t.Fatalf("/api/auth/config on the metrics port = %d, want 404", code)
	}
	if m.Server.ReadHeaderTimeout != 10*time.Second || m.Server.IdleTimeout != 60*time.Second || m.Server.MaxHeaderBytes != 64<<10 {
		t.Fatalf("unexpected metrics server limits: ReadHeaderTimeout=%v IdleTimeout=%v MaxHeaderBytes=%d",
			m.Server.ReadHeaderTimeout, m.Server.IdleTimeout, m.Server.MaxHeaderBytes)
	}
}
