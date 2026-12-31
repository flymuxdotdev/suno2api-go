package data

import (
	"bytes"
	"compress/gzip"
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	fhttp "github.com/bogdanfinn/fhttp"
	"github.com/flymuxdotdev/suno2api-go/internal/biz"
)

type trackingProbeClient struct {
	inner  *fhttp.Client
	closed atomic.Int32
}

func (c *trackingProbeClient) Do(req *fhttp.Request) (*fhttp.Response, error) {
	return c.inner.Do(req)
}

func (c *trackingProbeClient) CloseIdleConnections() {
	c.closed.Add(1)
	c.inner.CloseIdleConnections()
}

func gzipBytes(t *testing.T, raw []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestSunoProxyProberGunzipsBodiesAndClosesIdleConnections(t *testing.T) {
	ipSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(gzipBytes(t, []byte(`{"ip":"198.51.100.42","country_code":"US","city":"New York"}`)))
	}))
	defer ipSrv.Close()

	sunoSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write(gzipBytes(t, []byte(`<html><body><script src="/cdn-cgi/challenge-platform/v1"></script></body></html>`)))
	}))
	defer sunoSrv.Close()

	tracker := &trackingProbeClient{inner: &fhttp.Client{}}
	prober := &sunoProxyProber{
		ipProbeURL:   ipSrv.URL,
		sunoProbeURL: sunoSrv.URL,
		timeout:      5 * time.Second,
		doerFactory: func(_ biz.ProxyChain) (sunoClosableDoer, error) {
			return tracker, nil
		},
	}

	check := prober.Probe(context.Background(), nil)
	if !check.OK {
		t.Fatalf("Probe failed: %+v", check)
	}
	if check.ExitIP != "198.51.100.42" || check.Country != "US" || check.City != "New York" {
		t.Fatalf("gzipped IP probe not decoded: %+v", check)
	}
	if check.Suno != "captcha" {
		t.Fatalf("gzipped Suno challenge classified as %q, want captcha", check.Suno)
	}
	if tracker.closed.Load() != 1 {
		t.Fatalf("CloseIdleConnections called %d times, want 1", tracker.closed.Load())
	}
}
