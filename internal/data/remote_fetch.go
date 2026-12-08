package data

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"

	"github.com/go-kratos/kratos/v3/log"
)

// The downloader behind file_url (POST /v0/files). It is not Suno traffic:
// it goes out directly (no account proxy, no Android fingerprint) and only to
// public addresses on standard HTTP(S) ports (80/443), every connection
// checked as it is dialled. The bytes stream straight into ObjectStore, as
// they are: what the file is, is for the operation that uses it to find out.
const (
	remoteFetchDialTimeout   = 10 * time.Second
	remoteFetchHeaderTimeout = 30 * time.Second
	remoteFetchTotalTimeout  = 3 * time.Minute
	remoteFetchMaxRedirects  = 3
	remoteFetchUserAgent     = "Suno2API-Fetch/1.0"
)

var (
	errRemoteFetchRedirect    = errors.New("redirect refused")
	errRemoteFetchExceededMax = errors.New("remote file exceeded max size")
)

type remoteFetcher struct {
	client        *http.Client
	allowLoopback bool
}

type remoteFetcherOptions struct {
	allowLoopback bool
}

// RemoteFetcherOption customizes NewRemoteFetcher.
type RemoteFetcherOption func(*remoteFetcherOptions)

// WithRemoteFetchAllowLoopback lets the downloader reach loopback addresses
// (on any port, besides public ones on 80/443). For tests against httptest only.
func WithRemoteFetchAllowLoopback() RemoteFetcherOption {
	return func(o *remoteFetcherOptions) { o.allowLoopback = true }
}

// NewRemoteFetcher returns the downloader for file_url.
func NewRemoteFetcher(opts ...RemoteFetcherOption) biz.SunoRemoteFetcher {
	var o remoteFetcherOptions
	for _, opt := range opts {
		opt(&o)
	}
	dialer := &net.Dialer{Timeout: remoteFetchDialTimeout, KeepAlive: 30 * time.Second}
	safe := safePublicDialContext(dialer)
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, fmt.Errorf("invalid dial address: %w", err)
		}
		if o.allowLoopback {
			if ip, perr := netip.ParseAddr(host); perr == nil && ip.Unmap().IsLoopback() {
				return dialer.DialContext(ctx, network, addr)
			}
		}
		if port != "80" && port != "443" {
			return nil, fmt.Errorf("%w: blocked target port %s", errBlockedAddress, port)
		}
		return safe(ctx, network, addr)
	}
	transport := &http.Transport{
		// Never a proxy: the dial check would then only see the proxy.
		Proxy:                 nil,
		DialContext:           dial,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          10,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: remoteFetchHeaderTimeout,
		ExpectContinueTimeout: time.Second,
	}
	return &remoteFetcher{
		allowLoopback: o.allowLoopback,
		client: &http.Client{
			Timeout:   remoteFetchTotalTimeout,
			Transport: transport,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) > remoteFetchMaxRedirects {
					return fmt.Errorf("%w: more than %d redirects", errRemoteFetchRedirect, remoteFetchMaxRedirects)
				}
				if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
					return fmt.Errorf("%w: to a %q link", errRemoteFetchRedirect, req.URL.Scheme)
				}
				if !isAllowedRemoteFetchPort(req.URL, o.allowLoopback) {
					return fmt.Errorf("%w: redirect to disallowed port %q", errBlockedAddress, req.URL.Port())
				}
				return nil
			},
		},
	}
}

func isAllowedRemoteFetchPort(u *url.URL, allowLoopback bool) bool {
	port := u.Port()
	if port == "" || port == "80" || port == "443" {
		return true
	}
	if allowLoopback {
		if ip, err := netip.ParseAddr(u.Hostname()); err == nil && ip.Unmap().IsLoopback() {
			return true
		}
	}
	return false
}

func (f *remoteFetcher) FetchToStore(ctx context.Context, rawURL string, maxBytes int64, dst biz.ObjectStore, key string) (*biz.SunoRemoteFile, error) {
	if dst == nil || strings.TrimSpace(key) == "" {
		return nil, temporaryRemoteFetch(biz.RemoteFetchUnreachable, "object storage is not configured")
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return nil, permanentRemoteFetch(biz.RemoteFetchInvalidURL, "the link must be a public http or https URL")
	}
	if !isAllowedRemoteFetchPort(u, f.allowLoopback) {
		return nil, permanentRemoteFetch(biz.RemoteFetchBlockedAddress, "the link must use standard http or https ports")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, permanentRemoteFetch(biz.RemoteFetchInvalidURL, "the link is not a valid URL")
	}
	req.Header.Set("User-Agent", remoteFetchUserAgent)

	resp, err := f.client.Do(req)
	if err != nil {
		fe := classifyRemoteFetchError(ctx, err)
		log.Warn("file fetch failed", "host", u.Hostname(), "code", fe.Code, "temporary", fe.Temporary)
		return nil, fe
	}
	defer func() { _ = resp.Body.Close() }()

	if fe := remoteFetchStatusError(resp.StatusCode); fe != nil {
		log.Warn("file fetch refused", "host", u.Hostname(), "status", resp.StatusCode)
		return nil, fe
	}
	if resp.ContentLength > maxBytes {
		return nil, permanentRemoteFetch(biz.RemoteFetchTooLarge, fmt.Sprintf("the file is %d bytes, more than the %d allowed", resp.ContentLength, maxBytes))
	}
	if resp.ContentLength == 0 {
		return nil, permanentRemoteFetch(biz.RemoteFetchEmpty, "the link returned an empty file")
	}

	stream := &cappedStreamReader{r: resp.Body, max: maxBytes}
	// Pass -1 when the length is not known up front, so ObjectStore streams
	// in bounded parts rather than buffering the whole file.
	putSize := int64(-1)
	if resp.ContentLength > 0 {
		putSize = resp.ContentLength
	}
	info, perr := dst.Put(ctx, key, stream, putSize, "application/octet-stream")
	if perr != nil || stream.n == 0 {
		dctx, dcancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		_ = dst.Delete(dctx, key)
		dcancel()
		switch {
		case errors.Is(perr, errRemoteFetchExceededMax) || stream.exceeded:
			return nil, permanentRemoteFetch(biz.RemoteFetchTooLarge, fmt.Sprintf("the file is more than the %d bytes allowed", maxBytes))
		case stream.readErr != nil:
			fe := classifyRemoteFetchError(ctx, stream.readErr)
			log.Warn("file fetch stream failed", "host", u.Hostname(), "code", fe.Code)
			return nil, fe
		case perr == nil:
			return nil, permanentRemoteFetch(biz.RemoteFetchEmpty, "the link returned an empty file")
		}
		return nil, temporaryRemoteFetch(biz.RemoteFetchUnreachable, "could not store the fetched file")
	}
	size := stream.n
	if info != nil && info.Size > 0 {
		size = info.Size
	}
	return &biz.SunoRemoteFile{
		Filename: contentDispositionFilename(resp.Header.Get("Content-Disposition")),
		Size:     size,
	}, nil
}

// cappedStreamReader counts bytes streamed from the remote body and stops with
// errRemoteFetchExceededMax as soon as more than max bytes arrive.
type cappedStreamReader struct {
	r        io.Reader
	max      int64
	n        int64
	exceeded bool
	readErr  error
}

func (c *cappedStreamReader) Read(p []byte) (int, error) {
	if c.exceeded {
		return 0, errRemoteFetchExceededMax
	}
	// Read at most remaining+1 bytes so we detect overflow without buffering.
	rem := c.max - c.n + 1
	if int64(len(p)) > rem {
		p = p[:rem]
	}
	n, err := c.r.Read(p)
	c.n += int64(n)
	if c.n > c.max {
		c.exceeded = true
		return 0, errRemoteFetchExceededMax
	}
	if err != nil && !errors.Is(err, io.EOF) {
		c.readErr = err
	}
	return n, err
}

func permanentRemoteFetch(code, msg string) *biz.SunoRemoteFetchError {
	return &biz.SunoRemoteFetchError{Code: code, Message: msg}
}

func temporaryRemoteFetch(code, msg string) *biz.SunoRemoteFetchError {
	return &biz.SunoRemoteFetchError{Code: code, Message: msg, Temporary: true}
}

// remoteFetchStatusError maps non-2xx answers to coarse categories without
// disclosing raw upstream HTTP status codes to callers (preventing status
// fingerprinting). Exact status codes are logged server-side. An expired
// signed link answers 401, 403, 404 or 410: final, as it will not come back.
func remoteFetchStatusError(status int) *biz.SunoRemoteFetchError {
	switch {
	case status >= 200 && status < 300:
		return nil
	case status == http.StatusNotFound || status == http.StatusGone:
		return permanentRemoteFetch(biz.RemoteFetchNotFound, "the link was not found or has expired")
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return permanentRemoteFetch(biz.RemoteFetchForbidden, "the link refused access or has expired")
	case status == http.StatusRequestTimeout || status == http.StatusTooManyRequests || status >= 500:
		return temporaryRemoteFetch(biz.RemoteFetchUnreachable, "the link is temporarily unavailable")
	default:
		return permanentRemoteFetch(biz.RemoteFetchRejected, "the link rejected the request")
	}
}

// classifyRemoteFetchError sorts a failed request into final and temporary.
func classifyRemoteFetchError(ctx context.Context, err error) *biz.SunoRemoteFetchError {
	switch {
	case errors.Is(err, errBlockedAddress):
		return permanentRemoteFetch(biz.RemoteFetchBlockedAddress, "the link points to an address or port that is not allowed")
	case errors.Is(err, errRemoteFetchRedirect):
		return permanentRemoteFetch(biz.RemoteFetchRejected, "the link redirects too often or to a link that is not http(s)")
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) && dnsErr.IsNotFound {
		return permanentRemoteFetch(biz.RemoteFetchUnreachable, "the link's host does not exist")
	}
	var netErr net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()) {
		if ctx.Err() == nil || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return temporaryRemoteFetch(biz.RemoteFetchTimeout, "the link took too long to answer")
		}
	}
	return temporaryRemoteFetch(biz.RemoteFetchUnreachable, "the link could not be reached")
}

func contentDispositionFilename(header string) string {
	if header == "" {
		return ""
	}
	_, params, err := mime.ParseMediaType(header)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(params["filename"])
}
