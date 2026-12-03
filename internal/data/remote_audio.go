package data

import (
	"bytes"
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

	"github.com/aapeli/suno2api-go/internal/biz"

	"github.com/go-kratos/kratos/v3/log"
)

// The downloader behind POST /v0/audio/imports. It is not Suno traffic: it
// goes out directly (no account proxy, no Android fingerprint) and only to
// public addresses on standard HTTP(S) ports (80/443), every connection
// checked as it is dialled. Audio bytes stream straight into ObjectStore so
// large files never accumulate in worker memory.
const (
	remoteAudioDialTimeout   = 10 * time.Second
	remoteAudioHeaderTimeout = 30 * time.Second
	remoteAudioTotalTimeout  = 3 * time.Minute
	remoteAudioMaxRedirects  = 3
	remoteAudioSniffBytes    = 512
	remoteAudioUserAgent     = "Suno2API-Import/1.0"
)

var (
	errRemoteAudioRedirect    = errors.New("redirect refused")
	errRemoteAudioExceededMax = errors.New("remote audio exceeded max size")
)

type remoteAudioFetcher struct {
	client        *http.Client
	allowLoopback bool
}

type remoteAudioOptions struct {
	allowLoopback bool
}

// RemoteAudioFetcherOption customizes NewRemoteAudioFetcher.
type RemoteAudioFetcherOption func(*remoteAudioOptions)

// WithRemoteAudioAllowLoopback lets the downloader reach loopback addresses
// (on any port, besides public ones on 80/443). For tests against httptest only.
func WithRemoteAudioAllowLoopback() RemoteAudioFetcherOption {
	return func(o *remoteAudioOptions) { o.allowLoopback = true }
}

// NewRemoteAudioFetcher returns the downloader for audio imports.
func NewRemoteAudioFetcher(opts ...RemoteAudioFetcherOption) biz.SunoRemoteAudioFetcher {
	var o remoteAudioOptions
	for _, opt := range opts {
		opt(&o)
	}
	dialer := &net.Dialer{Timeout: remoteAudioDialTimeout, KeepAlive: 30 * time.Second}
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
		ResponseHeaderTimeout: remoteAudioHeaderTimeout,
		ExpectContinueTimeout: time.Second,
	}
	return &remoteAudioFetcher{
		allowLoopback: o.allowLoopback,
		client: &http.Client{
			Timeout:   remoteAudioTotalTimeout,
			Transport: transport,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) > remoteAudioMaxRedirects {
					return fmt.Errorf("%w: more than %d redirects", errRemoteAudioRedirect, remoteAudioMaxRedirects)
				}
				if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
					return fmt.Errorf("%w: to a %q link", errRemoteAudioRedirect, req.URL.Scheme)
				}
				if !isAllowedRemoteAudioPort(req.URL, o.allowLoopback) {
					return fmt.Errorf("%w: redirect to disallowed port %q", errBlockedAddress, req.URL.Port())
				}
				return nil
			},
		},
	}
}

func isAllowedRemoteAudioPort(u *url.URL, allowLoopback bool) bool {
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

func (f *remoteAudioFetcher) FetchAudioToStore(
	ctx context.Context,
	rawURL string,
	maxBytes int64,
	dst biz.ObjectStore,
	key string,
) (*biz.SunoRemoteAudio, error) {
	if dst == nil || strings.TrimSpace(key) == "" {
		return nil, temporaryRemoteAudio(biz.RemoteAudioUnreachable, "object storage is not configured")
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return nil, permanentRemoteAudio(biz.RemoteAudioInvalidURL, "the link must be a public http or https URL")
	}
	if !isAllowedRemoteAudioPort(u, f.allowLoopback) {
		return nil, permanentRemoteAudio(biz.RemoteAudioBlockedAddress, "the link must use standard http or https ports")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, permanentRemoteAudio(biz.RemoteAudioInvalidURL, "the link is not a valid URL")
	}
	req.Header.Set("User-Agent", remoteAudioUserAgent)
	req.Header.Set("Accept", "audio/*, video/mp4;q=0.9, */*;q=0.5")

	resp, err := f.client.Do(req)
	if err != nil {
		fe := classifyRemoteAudioError(ctx, err)
		log.Warn("audio import fetch failed", "host", u.Hostname(), "code", fe.Code, "temporary", fe.Temporary)
		return nil, fe
	}
	defer func() { _ = resp.Body.Close() }()

	if fe := remoteAudioStatusError(resp.StatusCode); fe != nil {
		log.Warn("audio import fetch refused", "host", u.Hostname(), "status", resp.StatusCode)
		return nil, fe
	}
	if resp.ContentLength > maxBytes {
		return nil, permanentRemoteAudio(biz.RemoteAudioTooLarge, fmt.Sprintf("the file is %d bytes, more than the %d allowed", resp.ContentLength, maxBytes))
	}

	// Read only a small prefix to detect non-audio payloads and empty bodies
	// before streaming the rest straight into object storage.
	sniffCap := int64(remoteAudioSniffBytes)
	if maxBytes+1 < sniffCap {
		sniffCap = maxBytes + 1
	}
	head, err := io.ReadAll(io.LimitReader(resp.Body, sniffCap))
	if err != nil {
		fe := classifyRemoteAudioError(ctx, err)
		log.Warn("audio import read failed", "host", u.Hostname(), "code", fe.Code)
		return nil, fe
	}
	if int64(len(head)) > maxBytes {
		return nil, permanentRemoteAudio(biz.RemoteAudioTooLarge, fmt.Sprintf("the file is more than the %d bytes allowed", maxBytes))
	}
	if len(head) == 0 {
		return nil, permanentRemoteAudio(biz.RemoteAudioNotAudio, "the link returned an empty file")
	}

	declared, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	contentType, ok := detectAudioContentType(head)
	if !ok {
		// Suno decides what audio it takes; only what is plainly not audio
		// (a web page, an API answer) is refused here.
		if declaredNotAudio(declared) {
			return nil, permanentRemoteAudio(biz.RemoteAudioNotAudio, fmt.Sprintf("the link returned %s, not an audio file", declared))
		}
		contentType = declared
	}

	stream := &cappedStreamReader{
		r:   io.MultiReader(bytes.NewReader(head), resp.Body),
		max: maxBytes,
	}
	// Pass -1 when length is unknown or unverified so ObjectStore streams in
	// bounded parts rather than buffering the whole file in memory.
	putSize := int64(-1)
	if resp.ContentLength >= int64(len(head)) && resp.ContentLength <= maxBytes && int64(len(head)) < sniffCap {
		// Entire body already fit in head.
		putSize = int64(len(head))
	}
	info, perr := dst.Put(ctx, key, stream, putSize, firstNonEmptyString(contentType, "application/octet-stream"))
	if perr != nil {
		dctx, dcancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		_ = dst.Delete(dctx, key)
		dcancel()
		if errors.Is(perr, errRemoteAudioExceededMax) || stream.exceeded {
			return nil, permanentRemoteAudio(biz.RemoteAudioTooLarge, fmt.Sprintf("the file is more than the %d bytes allowed", maxBytes))
		}
		if stream.readErr != nil {
			fe := classifyRemoteAudioError(ctx, stream.readErr)
			log.Warn("audio import stream failed", "host", u.Hostname(), "code", fe.Code)
			return nil, fe
		}
		return nil, temporaryRemoteAudio(biz.RemoteAudioUnreachable, "could not store the fetched file")
	}
	size := stream.n
	if info != nil && info.Size > 0 {
		size = info.Size
	}
	return &biz.SunoRemoteAudio{
		Filename:    contentDispositionFilename(resp.Header.Get("Content-Disposition")),
		ContentType: contentType,
		Size:        size,
	}, nil
}

// cappedStreamReader counts bytes streamed from the remote body and stops with
// errRemoteAudioExceededMax as soon as more than max bytes arrive.
type cappedStreamReader struct {
	r        io.Reader
	max      int64
	n        int64
	exceeded bool
	readErr  error
}

func (c *cappedStreamReader) Read(p []byte) (int, error) {
	if c.exceeded {
		return 0, errRemoteAudioExceededMax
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
		return 0, errRemoteAudioExceededMax
	}
	if err != nil && !errors.Is(err, io.EOF) {
		c.readErr = err
	}
	return n, err
}

func firstNonEmptyString(values ...string) string {
	for _, v := range values {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func permanentRemoteAudio(code, msg string) *biz.SunoRemoteAudioError {
	return &biz.SunoRemoteAudioError{Code: code, Message: msg}
}

func temporaryRemoteAudio(code, msg string) *biz.SunoRemoteAudioError {
	return &biz.SunoRemoteAudioError{Code: code, Message: msg, Temporary: true}
}

// remoteAudioStatusError maps non-2xx answers to coarse categories without
// disclosing raw upstream HTTP status codes to callers (preventing status
// fingerprinting). Exact status codes are logged server-side.
func remoteAudioStatusError(status int) *biz.SunoRemoteAudioError {
	switch {
	case status >= 200 && status < 300:
		return nil
	case status == http.StatusNotFound || status == http.StatusGone:
		return permanentRemoteAudio(biz.RemoteAudioNotFound, "the link was not found")
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return permanentRemoteAudio(biz.RemoteAudioForbidden, "the link refused access")
	case status == http.StatusRequestTimeout || status == http.StatusTooManyRequests || status >= 500:
		return temporaryRemoteAudio(biz.RemoteAudioUnreachable, "the link is temporarily unavailable")
	default:
		return permanentRemoteAudio(biz.RemoteAudioRejected, "the link rejected the request")
	}
}

// classifyRemoteAudioError sorts a failed request into final and temporary.
func classifyRemoteAudioError(ctx context.Context, err error) *biz.SunoRemoteAudioError {
	switch {
	case errors.Is(err, errBlockedAddress):
		return permanentRemoteAudio(biz.RemoteAudioBlockedAddress, "the link points to an address or port that is not allowed")
	case errors.Is(err, errRemoteAudioRedirect):
		return permanentRemoteAudio(biz.RemoteAudioRejected, "the link redirects too often or to a link that is not http(s)")
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) && dnsErr.IsNotFound {
		return permanentRemoteAudio(biz.RemoteAudioUnreachable, "the link's host does not exist")
	}
	var netErr net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()) {
		if ctx.Err() == nil || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return temporaryRemoteAudio(biz.RemoteAudioTimeout, "the link took too long to answer")
		}
	}
	return temporaryRemoteAudio(biz.RemoteAudioUnreachable, "the link could not be reached")
}

// declaredNotAudio reports a Content-Type that is plainly not an audio file.
func declaredNotAudio(mediaType string) bool {
	mediaType = strings.ToLower(strings.TrimSpace(mediaType))
	switch {
	case mediaType == "":
		return false
	case strings.HasPrefix(mediaType, "text/"),
		strings.Contains(mediaType, "html"),
		strings.Contains(mediaType, "json"),
		strings.Contains(mediaType, "xml"),
		strings.HasPrefix(mediaType, "image/"):
		return true
	}
	return false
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
