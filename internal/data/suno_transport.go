package data

import (
	"bufio"
	"compress/flate"
	"compress/gzip"
	"container/list"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"sync"
	"time"

	fhttp "github.com/bogdanfinn/fhttp"
	tls_client "github.com/bogdanfinn/tls-client"
	"github.com/bogdanfinn/tls-client/profiles"
	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/google/uuid"
)

// sunoClientProfile pins the impersonated Android OkHttp TLS/HTTP2 fingerprint.
// Deliberately pinned rather than DefaultClientProfile so dependency upgrades
// do not silently drift our handshake away from the headers below.
var sunoClientProfile = profiles.Okhttp4Android13

// sunoAndroidUA matches OkHttp 4.12.0 used by Suno Android 1.98.0.
const (
	sunoAndroidUA           = "okhttp/4.12.0"
	defaultSunoTLSClientCap = 128
)

var sunoAnonIDNamespace = uuid.MustParse("c3b2a9d1-7f44-4e89-9a61-5e1d8c2f4b03")

// sunoAndroidAnonID returns a deterministic anonymous-id UUID for an account
// (or a fresh UUID when no account ID is available).
func sunoAndroidAnonID(accountID uuid.UUID) string {
	if accountID == uuid.Nil {
		return uuid.NewString()
	}
	return uuid.NewSHA1(sunoAnonIDNamespace, []byte("suno-android-anon:"+accountID.String())).String()
}

// sunoDoer is the subset of tls_client.HttpClient needed by the Suno client
// and proxy prober, allowing unit tests to substitute an httptest-backed doer.
type sunoDoer interface {
	Do(req *fhttp.Request) (*fhttp.Response, error)
}

// sunoClosableDoer is a sunoDoer that can release idle connections when evicted
// from the pool or finished with a one-off probe.
type sunoClosableDoer interface {
	sunoDoer
	CloseIdleConnections()
}

type sunoTLSClientKey struct {
	proxyURL        string
	followRedirects bool
	timeoutSecs     int
}

type sunoTLSClientEntry struct {
	key    sunoTLSClientKey
	client sunoClosableDoer
}

// sunoTLSClientPool caches bounded Android-fingerprinted tls_client.HttpClient
// instances keyed by (normalizedProxyURL, followRedirects, timeoutSecs) so
// proxied requests reuse connection pools instead of leaking sockets/goroutines.
type sunoTLSClientPool struct {
	mu      sync.Mutex
	maxSize int
	order   *list.List // front = MRU, back = LRU
	entries map[sunoTLSClientKey]*list.Element
	buildFn func(normalizedProxy string, timeoutSecs int, followRedirects bool) (sunoClosableDoer, error)
}

func newSunoTLSClientPool(maxSize int) *sunoTLSClientPool {
	if maxSize <= 0 {
		maxSize = defaultSunoTLSClientCap
	}
	return &sunoTLSClientPool{
		maxSize: maxSize,
		order:   list.New(),
		entries: make(map[sunoTLSClientKey]*list.Element),
		buildFn: func(normalizedProxy string, timeoutSecs int, followRedirects bool) (sunoClosableDoer, error) {
			return buildSunoTLSClient(normalizedProxy, timeoutSecs, followRedirects)
		},
	}
}

func (p *sunoTLSClientPool) get(proxyURL *url.URL, timeout time.Duration, followRedirects bool) (sunoDoer, error) {
	proxyStr, err := normalizeSunoProxyString(proxyURL)
	if err != nil {
		return nil, err
	}
	secs := normalizeSunoTimeoutSecs(timeout)
	key := sunoTLSClientKey{
		proxyURL:        proxyStr,
		followRedirects: followRedirects,
		timeoutSecs:     secs,
	}

	p.mu.Lock()
	if elem, ok := p.entries[key]; ok {
		p.order.MoveToFront(elem)
		client := elem.Value.(*sunoTLSClientEntry).client
		p.mu.Unlock()
		return client, nil
	}
	p.mu.Unlock()

	created, err := p.buildFn(proxyStr, secs, followRedirects)
	if err != nil {
		return nil, err
	}

	var toClose []sunoClosableDoer
	p.mu.Lock()
	if elem, ok := p.entries[key]; ok {
		p.order.MoveToFront(elem)
		existing := elem.Value.(*sunoTLSClientEntry).client
		p.mu.Unlock()
		created.CloseIdleConnections()
		return existing, nil
	}
	elem := p.order.PushFront(&sunoTLSClientEntry{key: key, client: created})
	p.entries[key] = elem
	for p.order.Len() > p.maxSize {
		oldest := p.order.Back()
		if oldest == nil {
			break
		}
		p.order.Remove(oldest)
		entry := oldest.Value.(*sunoTLSClientEntry)
		delete(p.entries, entry.key)
		toClose = append(toClose, entry.client)
	}
	p.mu.Unlock()

	for _, c := range toClose {
		c.CloseIdleConnections()
	}
	return created, nil
}

func normalizeSunoTimeoutSecs(timeout time.Duration) int {
	secs := int(timeout / time.Second)
	if secs <= 0 {
		return 20
	}
	return secs
}

func normalizeSunoProxyString(proxyURL *url.URL) (string, error) {
	if proxyURL == nil {
		return "", nil
	}
	raw := strings.TrimSpace(proxyURL.String())
	if raw == "" || proxyURL.Host == "" {
		return "", fmt.Errorf("invalid proxy url")
	}
	switch proxyURL.Scheme {
	case "http", "https", "socks5h":
		return raw, nil
	case "socks5":
		cp := *proxyURL
		cp.Scheme = "socks5h"
		return cp.String(), nil
	default:
		return "", fmt.Errorf("unsupported proxy scheme %q", proxyURL.Scheme)
	}
}

func buildSunoTLSClient(normalizedProxy string, timeoutSecs int, followRedirects bool) (tls_client.HttpClient, error) {
	opts := []tls_client.HttpClientOption{
		tls_client.WithTimeoutSeconds(timeoutSecs),
		tls_client.WithClientProfile(sunoClientProfile),
	}
	if !followRedirects {
		opts = append(opts, tls_client.WithNotFollowRedirects())
	}
	if normalizedProxy != "" {
		opts = append(opts, tls_client.WithProxyUrl(normalizedProxy))
	}
	client, err := tls_client.NewHttpClient(tls_client.NewNoopLogger(), opts...)
	if err != nil {
		return nil, fmt.Errorf("new tls client: %w", err)
	}
	return client, nil
}

// newSunoTLSClient builds an Android OkHttp-fingerprinted tls-client. A non-nil
// proxyURL is validated and wired fail-closed (never falling back to direct on error).
func newSunoTLSClient(proxyURL *url.URL, timeout time.Duration) (sunoDoer, error) {
	return newSunoTLSClientWithRedirect(proxyURL, timeout, true)
}

func newSunoTLSHTTPClient(proxyURL *url.URL, timeout time.Duration, followRedirects bool) (tls_client.HttpClient, error) {
	proxyStr, err := normalizeSunoProxyString(proxyURL)
	if err != nil {
		return nil, err
	}
	return buildSunoTLSClient(proxyStr, normalizeSunoTimeoutSecs(timeout), followRedirects)
}

func newSunoTLSClientWithRedirect(proxyURL *url.URL, timeout time.Duration, followRedirects bool) (sunoDoer, error) {
	return newSunoTLSHTTPClient(proxyURL, timeout, followRedirects)
}

// applyAndroidHeaders populates Suno Android OkHttp 4.12.0 headers with explicit
// HTTP/2 pseudo-header and header ordering via fhttp.HeaderOrderKey / PHeaderOrderKey.
func applyAndroidHeaders(req *fhttp.Request, contentType, bearer, anonID string) {
	order := make([]string, 0, 6)
	h := fhttp.Header{
		"accept-encoding": {"gzip"},
		"user-agent":      {sunoAndroidUA},
		"accept-language": {"en-US"},
	}
	if contentType != "" {
		order = append(order, "content-type")
		h["content-type"] = []string{contentType}
	}
	order = append(order, "accept-encoding", "user-agent")
	if anonID != "" {
		order = append(order, "anonymous-id")
		h["anonymous-id"] = []string{anonID}
	}
	order = append(order, "accept-language")
	if bearer != "" {
		order = append(order, "authorization")
		h["authorization"] = []string{"Bearer " + bearer}
	}
	h[fhttp.HeaderOrderKey] = order
	h[fhttp.PHeaderOrderKey] = []string{":method", ":path", ":scheme", ":authority"}
	req.Header = h
}

// readSunoResponseBody reads up to limit bytes from resp.Body, stream-gunzipping
// directly from resp.Body when Content-Encoding is gzip and the transport has
// not already decompressed it (fhttp's HTTP/2 transport wraps resp.Body via
// DecompressBody and sets resp.Uncompressed = true while leaving
// Content-Encoding in resp.Header). Corrupt gzip payloads and bodies exceeding
// limit return an error instead of falling back to raw bytes.
//
// A failure while reading is marked biz.ErrSunoTransport: the HTTP/2 stream
// resets and TLS record errors fhttp raises mid-body are not net.Error, and
// biz could not tell them from a local fault otherwise. Only a payload that
// arrived whole and is itself unusable is marked biz.ErrSunoMediaInvalid.
func readSunoResponseBody(resp *fhttp.Response, limit int64) ([]byte, error) {
	if limit <= 0 {
		return nil, fmt.Errorf("invalid response body limit %d", limit)
	}
	if !resp.Uncompressed && strings.EqualFold(strings.TrimSpace(resp.Header.Get("Content-Encoding")), "gzip") {
		br := bufio.NewReader(resp.Body)
		if _, err := br.Peek(1); errors.Is(err, io.EOF) {
			return nil, nil
		}
		zr, err := gzip.NewReader(br)
		if err != nil {
			return nil, gzipReadError("open gzip response", err)
		}
		defer func() { _ = zr.Close() }()
		plain, err := io.ReadAll(io.LimitReader(zr, limit+1))
		if err != nil {
			return nil, gzipReadError("read gzip response", err)
		}
		if int64(len(plain)) > limit {
			return nil, fmt.Errorf("%w: response body exceeds %d bytes", biz.ErrSunoMediaInvalid, limit)
		}
		return plain, nil
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, bodyReadError("read response body", err)
	}
	if int64(len(raw)) > limit {
		return nil, fmt.Errorf("%w: response body exceeds %d bytes", biz.ErrSunoMediaInvalid, limit)
	}
	return raw, nil
}

// gzipReadError tells a corrupt gzip stream, which arrived whole and would be
// the same on another try, from a body cut short or a read that failed on the
// way, which is the network's.
func gzipReadError(step string, err error) error {
	var corrupt flate.CorruptInputError
	if errors.Is(err, gzip.ErrHeader) || errors.Is(err, gzip.ErrChecksum) || errors.As(err, &corrupt) {
		return fmt.Errorf("%w: %s: %v", biz.ErrSunoMediaInvalid, step, err)
	}
	return bodyReadError(step, err)
}

// bodyReadError marks a failed body read as the network's. A cancelled or
// expired context is returned as it is: the caller stopped waiting, which
// is nobody's fault.
func bodyReadError(step string, err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return fmt.Errorf("%w: %s: %w", biz.ErrSunoTransport, step, err)
}
