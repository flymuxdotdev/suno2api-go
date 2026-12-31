package data

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net"
	"net/url"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	fhttp "github.com/bogdanfinn/fhttp"
	"github.com/bogdanfinn/tls-client/profiles"
	"github.com/flymuxdotdev/suno2api-go/internal/biz"
)

func TestNewSunoTLSClient(t *testing.T) {
	gotID := sunoClientProfile.GetClientHelloId()
	wantID := profiles.Okhttp4Android13.GetClientHelloId()
	if gotID.Str() != wantID.Str() {
		t.Fatalf("sunoClientProfile = %q, want %q", gotID.Str(), wantID.Str())
	}
	// Direct connection succeeds.
	if _, err := newSunoTLSClient(nil, 5*time.Second); err != nil {
		t.Fatalf("direct newSunoTLSClient: %v", err)
	}
	// Valid socks5 proxy succeeds (upgraded to socks5h internally).
	u, _ := url.Parse("socks5://user:pass@127.0.0.1:1080")
	if _, err := newSunoTLSClient(biz.ProxyChain{u}, 5*time.Second); err != nil {
		t.Fatalf("socks5 newSunoTLSClient: %v", err)
	}
	// Valid 2-hop nested proxy chain succeeds.
	hop1, _ := url.Parse("http://relay:pass@127.0.0.1:8080")
	if _, err := newSunoTLSClient(biz.ProxyChain{hop1, u}, 5*time.Second); err != nil {
		t.Fatalf("chained newSunoTLSClient: %v", err)
	}
	// Unsupported scheme fails closed (both single hop and in a chain).
	bad, _ := url.Parse("ftp://127.0.0.1:21")
	if _, err := newSunoTLSClient(biz.ProxyChain{bad}, 5*time.Second); err == nil {
		t.Fatal("expected unsupported proxy scheme to fail")
	}
	if _, err := newSunoTLSClient(biz.ProxyChain{hop1, bad}, 5*time.Second); err == nil {
		t.Fatal("expected unsupported scheme in chain to fail")
	}
}

func TestApplyAndroidHeadersOrder(t *testing.T) {
	req, err := fhttp.NewRequest(fhttp.MethodPost, "https://studio-api-prod.suno.com/api/generate/v2/", nil)
	if err != nil {
		t.Fatal(err)
	}
	applyAndroidHeaders(req, "application/json", "tok_123", "anon-uuid-1")

	if got := req.Header["user-agent"]; !slices.Equal(got, []string{sunoAndroidUA}) {
		t.Fatalf("user-agent = %v, want [%q]", got, sunoAndroidUA)
	}
	if got := req.Header["authorization"]; !slices.Equal(got, []string{"Bearer tok_123"}) {
		t.Fatalf("authorization = %v", got)
	}
	if got := req.Header["anonymous-id"]; !slices.Equal(got, []string{"anon-uuid-1"}) {
		t.Fatalf("anonymous-id = %v", got)
	}
	for _, forbidden := range []string{"sec-ch-ua", "sec-ch-ua-mobile", "sec-ch-ua-platform", "origin", "referer"} {
		if _, exists := req.Header[forbidden]; exists {
			t.Fatalf("unexpected web header %q in Android request", forbidden)
		}
	}
	wantOrder := []string{
		"content-type",
		"accept-encoding",
		"user-agent",
		"anonymous-id",
		"accept-language",
		"authorization",
	}
	if !slices.Equal(req.Header[fhttp.HeaderOrderKey], wantOrder) {
		t.Fatalf("HeaderOrderKey = %v, want %v", req.Header[fhttp.HeaderOrderKey], wantOrder)
	}
	wantPOrder := []string{":method", ":path", ":scheme", ":authority"}
	if !slices.Equal(req.Header[fhttp.PHeaderOrderKey], wantPOrder) {
		t.Fatalf("PHeaderOrderKey = %v, want %v", req.Header[fhttp.PHeaderOrderKey], wantPOrder)
	}
}

func TestReadSunoResponseBodyGunzips(t *testing.T) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	_, _ = zw.Write([]byte(`{"ok":true}`))
	_ = zw.Close()

	resp := &fhttp.Response{
		Header: fhttp.Header{"Content-Encoding": {"gzip"}},
		Body:   io.NopCloser(bytes.NewReader(buf.Bytes())),
	}
	got, err := readSunoResponseBody(resp, 1<<20)
	if err != nil {
		t.Fatalf("readSunoResponseBody: %v", err)
	}
	if string(got) != `{"ok":true}` {
		t.Fatalf("got %q, want %q", string(got), `{"ok":true}`)
	}
}

func TestReadSunoResponseBodyRejectsGzipBombAndCorruptGzip(t *testing.T) {
	// 1. Gzip bomb: small compressed payload expanding past limit must error.
	var bomb bytes.Buffer
	zw := gzip.NewWriter(&bomb)
	_, _ = zw.Write(bytes.Repeat([]byte("A"), 1024))
	_ = zw.Close()

	resp := &fhttp.Response{
		Header: fhttp.Header{"Content-Encoding": {"gzip"}},
		Body:   io.NopCloser(bytes.NewReader(bomb.Bytes())),
	}
	if _, err := readSunoResponseBody(resp, 512); err == nil {
		t.Fatal("expected error for gzip response exceeding limit")
	}

	// 2. Corrupt gzip bytes must return an error, never fall back to raw compressed bytes.
	corrupt := &fhttp.Response{
		Header: fhttp.Header{"Content-Encoding": {"gzip"}},
		Body:   io.NopCloser(bytes.NewReader([]byte("not-valid-gzip-data"))),
	}
	if got, err := readSunoResponseBody(corrupt, 1024); err == nil {
		t.Fatalf("expected error on corrupt gzip, got %q", string(got))
	}

	// 3. Empty body with Content-Encoding: gzip succeeds cleanly.
	empty := &fhttp.Response{
		Header: fhttp.Header{"Content-Encoding": {"gzip"}},
		Body:   io.NopCloser(bytes.NewReader(nil)),
	}
	if got, err := readSunoResponseBody(empty, 1024); err != nil || len(got) != 0 {
		t.Fatalf("empty gzip response = %q, %v; want empty nil error", string(got), err)
	}
}

// failingReader yields some bytes, then fails, as a body cut by an HTTP/2
// stream reset does.
type failingReader struct {
	data []byte
	err  error
}

func (r *failingReader) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, r.err
	}
	n := copy(p, r.data)
	r.data = r.data[n:]
	return n, nil
}

func TestReadSunoResponseBodyTellsNetworkFromBadPayload(t *testing.T) {
	streamReset := errors.New("stream error: stream ID 3; INTERNAL_ERROR")
	var zipped bytes.Buffer
	zw := gzip.NewWriter(&zipped)
	_, _ = zw.Write(bytes.Repeat([]byte(`{"ok":true}`), 64))
	_ = zw.Close()

	cases := []struct {
		name      string
		resp      *fhttp.Response
		transport bool
		media     bool
		wantCause error
	}{
		{
			name:      "plain body reset mid-read",
			resp:      &fhttp.Response{Body: io.NopCloser(&failingReader{data: []byte(`{"ok":`), err: streamReset})},
			transport: true, wantCause: streamReset,
		},
		{
			name:      "gzip body cut short",
			resp:      &fhttp.Response{Header: fhttp.Header{"Content-Encoding": {"gzip"}}, Body: io.NopCloser(bytes.NewReader(zipped.Bytes()[:zipped.Len()/2]))},
			transport: true,
		},
		{
			name:      "gzip body reset mid-read",
			resp:      &fhttp.Response{Header: fhttp.Header{"Content-Encoding": {"gzip"}}, Body: io.NopCloser(&failingReader{data: zipped.Bytes()[:20], err: streamReset})},
			transport: true, wantCause: streamReset,
		},
		{
			name:  "not gzip at all",
			resp:  &fhttp.Response{Header: fhttp.Header{"Content-Encoding": {"gzip"}}, Body: io.NopCloser(bytes.NewReader([]byte("not-valid-gzip-data")))},
			media: true,
		},
		{
			name:      "context cancelled while reading",
			resp:      &fhttp.Response{Body: io.NopCloser(&failingReader{data: []byte(`{`), err: context.Canceled})},
			wantCause: context.Canceled,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := readSunoResponseBody(tc.resp, 1<<20)
			if err == nil {
				t.Fatal("want an error")
			}
			if got := errors.Is(err, biz.ErrSunoTransport); got != tc.transport {
				t.Errorf("ErrSunoTransport = %v, want %v (err %v)", got, tc.transport, err)
			}
			if got := errors.Is(err, biz.ErrSunoMediaInvalid); got != tc.media {
				t.Errorf("ErrSunoMediaInvalid = %v, want %v (err %v)", got, tc.media, err)
			}
			if tc.wantCause != nil && !errors.Is(err, tc.wantCause) {
				t.Errorf("err %v lost its cause %v", err, tc.wantCause)
			}
		})
	}
}

// Every failure of the client's Do (refused connection, a proxy refusing
// CONNECT, a handshake error) comes back as a *url.Error, which biz takes for
// a transport failure. That is why only body reads are marked
// biz.ErrSunoTransport; this test notices if a tls-client/fhttp upgrade stops
// wrapping them.
func TestSunoTLSClientDoErrorsAreURLErrors(t *testing.T) {
	refused, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	refusedAddr := refused.Addr().String()
	_ = refused.Close()

	// A proxy that answers CONNECT with 403.
	proxy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = proxy.Close() }()
	go func() {
		for {
			conn, err := proxy.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				buf := make([]byte, 4096)
				_, _ = c.Read(buf)
				_, _ = c.Write([]byte("HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\n\r\n"))
			}(conn)
		}
	}()

	cases := map[string]struct {
		proxy  string
		target string
	}{
		"connection refused":     {target: "https://" + refusedAddr + "/"},
		"proxy refuses CONNECT":  {proxy: "http://" + proxy.Addr().String(), target: "https://studio-api.prod.suno.com/"},
		"proxy connection fails": {proxy: "http://" + refusedAddr, target: "https://studio-api.prod.suno.com/"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var chain biz.ProxyChain
			if tc.proxy != "" {
				proxyURL, _ := url.Parse(tc.proxy)
				chain = biz.ProxyChain{proxyURL}
			}
			doer, err := newSunoTLSClient(chain, 5*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			req, _ := fhttp.NewRequest(fhttp.MethodGet, tc.target, nil)
			resp, err := doer.Do(req)
			if err == nil {
				_ = resp.Body.Close()
				t.Fatal("want an error")
			}
			var urlErr *url.Error
			if !errors.As(err, &urlErr) {
				t.Fatalf("Do error %T %v is not a *url.Error", err, err)
			}
		})
	}
}

func TestReadSunoResponseBodyAlreadyUncompressedByTransport(t *testing.T) {
	// fhttp's HTTP/2 transport transparently decompresses gzip bodies and sets
	// Uncompressed=true while keeping Content-Encoding: gzip in Header.
	resp := &fhttp.Response{
		Header:       fhttp.Header{"Content-Encoding": {"gzip"}},
		Uncompressed: true,
		Body:         io.NopCloser(bytes.NewReader([]byte(`{"credits":100}`))),
	}
	got, err := readSunoResponseBody(resp, 1024)
	if err != nil {
		t.Fatalf("readSunoResponseBody(Uncompressed=true): %v", err)
	}
	if string(got) != `{"credits":100}` {
		t.Fatalf("got %q, want %q", string(got), `{"credits":100}`)
	}

	// Limit is still enforced when the transport already decompressed the stream.
	oversized := &fhttp.Response{
		Header:       fhttp.Header{"Content-Encoding": {"gzip"}},
		Uncompressed: true,
		Body:         io.NopCloser(bytes.NewReader(bytes.Repeat([]byte("A"), 1024))),
	}
	if _, err := readSunoResponseBody(oversized, 512); err == nil {
		t.Fatal("expected error when already-uncompressed response exceeds limit")
	}
}

type fakeClosableDoer struct {
	id     int
	closed atomic.Int32
}

func (f *fakeClosableDoer) Do(*fhttp.Request) (*fhttp.Response, error) { return nil, nil }
func (f *fakeClosableDoer) CloseIdleConnections()                      { f.closed.Add(1) }

func TestSunoTLSClientPoolCachesAndEvictsWithCloseIdle(t *testing.T) {
	var nextID atomic.Int32
	pool := newSunoTLSClientPool(2)
	pool.buildFn = func(normalizedHops []*url.URL, timeoutSecs int, followRedirects bool) (sunoClosableDoer, error) {
		return &fakeClosableDoer{id: int(nextID.Add(1))}, nil
	}

	p1a, _ := url.Parse("socks5://user:pass@127.0.0.1:1080")
	p1b, _ := url.Parse("socks5h://user:pass@127.0.0.1:1080")
	p2, _ := url.Parse("http://127.0.0.1:8080")
	p3, _ := url.Parse("http://127.0.0.1:8081")

	c1a, err := pool.get(biz.ProxyChain{p1a}, 10*time.Second, true)
	if err != nil {
		t.Fatal(err)
	}
	c1b, err := pool.get(biz.ProxyChain{p1b}, 10*time.Second, true)
	if err != nil {
		t.Fatal(err)
	}
	if c1a != c1b {
		t.Fatal("socks5 and socks5h for the same proxy must share one pooled client")
	}

	// Same exit hop with a different upstream hop must get a distinct pooled client.
	cChained, err := pool.get(biz.ProxyChain{p2, p1a}, 10*time.Second, true)
	if err != nil || cChained == c1a {
		t.Fatalf("expected distinct pooled client for chained proxy, got err=%v", err)
	}
	// Evict cChained cleanly before checking followRedirects eviction.
	cChainedSame, err := pool.get(biz.ProxyChain{p2, p1b}, 10*time.Second, true)
	if err != nil || cChainedSame != cChained {
		t.Fatalf("chained socks5 and socks5h for the same hops must share one pooled client, err=%v", err)
	}

	// Re-acquire c1a so entries are {c1a, cChained}, then request followRedirects=false -> evicts cChained.
	_, _ = pool.get(biz.ProxyChain{p1a}, 10*time.Second, true)
	c1NoRedir, err := pool.get(biz.ProxyChain{p1a}, 10*time.Second, false)
	if err != nil || c1NoRedir == c1a {
		t.Fatalf("expected distinct client for followRedirects=false, got err=%v", err)
	}
	if cChained.(*fakeClosableDoer).closed.Load() != 1 {
		t.Fatalf("evicted chained client CloseIdleConnections = %d, want 1", cChained.(*fakeClosableDoer).closed.Load())
	}

	// Touch c1a so c1NoRedir becomes LRU, then insert p2 -> c1NoRedir evicted & closed.
	_, _ = pool.get(biz.ProxyChain{p1a}, 10*time.Second, true)
	if _, err := pool.get(biz.ProxyChain{p2}, 10*time.Second, true); err != nil {
		t.Fatal(err)
	}
	if c1NoRedir.(*fakeClosableDoer).closed.Load() != 1 {
		t.Fatalf("evicted LRU client CloseIdleConnections = %d, want 1", c1NoRedir.(*fakeClosableDoer).closed.Load())
	}

	// Concurrent gets on same & different keys are race-free.
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = pool.get(biz.ProxyChain{p3}, 10*time.Second, true)
			_, _ = pool.get(biz.ProxyChain{p2, p3}, 10*time.Second, true)
		}()
	}
	wg.Wait()
}
