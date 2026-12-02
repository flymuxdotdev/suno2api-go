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

	"github.com/aapeli/suno2api-go/internal/biz"

	"github.com/go-kratos/kratos/v3/log"
)

// The downloader behind POST /v0/audio/imports. It is not Suno traffic: it
// goes out directly (no account proxy, no Android fingerprint) and only to
// public addresses, every connection checked as it is dialled.
const (
	remoteAudioDialTimeout   = 10 * time.Second
	remoteAudioHeaderTimeout = 30 * time.Second
	remoteAudioTotalTimeout  = 3 * time.Minute
	remoteAudioMaxRedirects  = 3
	remoteAudioUserAgent     = "Suno2API-Import/1.0"
)

var errRemoteAudioRedirect = errors.New("redirect refused")

type remoteAudioFetcher struct {
	client *http.Client
}

type remoteAudioOptions struct {
	allowLoopback bool
}

// RemoteAudioFetcherOption customizes NewRemoteAudioFetcher.
type RemoteAudioFetcherOption func(*remoteAudioOptions)

// WithRemoteAudioAllowLoopback lets the downloader reach loopback addresses
// (and only those, besides public ones). For tests against httptest only.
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
	dial := safePublicDialContext(dialer)
	if o.allowLoopback {
		safe := dial
		dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
			if host, _, err := net.SplitHostPort(addr); err == nil {
				if ip, perr := netip.ParseAddr(host); perr == nil && ip.Unmap().IsLoopback() {
					return dialer.DialContext(ctx, network, addr)
				}
			}
			return safe(ctx, network, addr)
		}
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
	return &remoteAudioFetcher{client: &http.Client{
		Timeout:   remoteAudioTotalTimeout,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > remoteAudioMaxRedirects {
				return fmt.Errorf("%w: more than %d redirects", errRemoteAudioRedirect, remoteAudioMaxRedirects)
			}
			if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
				return fmt.Errorf("%w: to a %q link", errRemoteAudioRedirect, req.URL.Scheme)
			}
			return nil
		},
	}}
}

func (f *remoteAudioFetcher) FetchAudio(ctx context.Context, rawURL string, maxBytes int64) (*biz.SunoRemoteAudio, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return nil, permanentRemoteAudio(biz.RemoteAudioInvalidURL, "the link must be a public http or https URL")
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
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		fe := classifyRemoteAudioError(ctx, err)
		log.Warn("audio import read failed", "host", u.Hostname(), "code", fe.Code)
		return nil, fe
	}
	if int64(len(data)) > maxBytes {
		return nil, permanentRemoteAudio(biz.RemoteAudioTooLarge, fmt.Sprintf("the file is more than the %d bytes allowed", maxBytes))
	}
	if len(data) == 0 {
		return nil, permanentRemoteAudio(biz.RemoteAudioNotAudio, "the link returned an empty file")
	}

	declared, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	contentType, ok := detectAudioContentType(data)
	if !ok {
		// Suno decides what audio it takes; only what is plainly not audio
		// (a web page, an API answer) is refused here.
		if declaredNotAudio(declared) {
			return nil, permanentRemoteAudio(biz.RemoteAudioNotAudio, fmt.Sprintf("the link returned %s, not an audio file", declared))
		}
		contentType = declared
	}
	return &biz.SunoRemoteAudio{
		Data:        data,
		Filename:    contentDispositionFilename(resp.Header.Get("Content-Disposition")),
		ContentType: contentType,
	}, nil
}

func permanentRemoteAudio(code, msg string) *biz.SunoRemoteAudioError {
	return &biz.SunoRemoteAudioError{Code: code, Message: msg}
}

func temporaryRemoteAudio(code, msg string) *biz.SunoRemoteAudioError {
	return &biz.SunoRemoteAudioError{Code: code, Message: msg, Temporary: true}
}

// remoteAudioStatusError says what a non-2xx answer means: gone and refused
// are final, a busy or failing site is tried again.
func remoteAudioStatusError(status int) *biz.SunoRemoteAudioError {
	switch {
	case status >= 200 && status < 300:
		return nil
	case status == http.StatusNotFound || status == http.StatusGone:
		return permanentRemoteAudio(biz.RemoteAudioNotFound, fmt.Sprintf("the link answered %d", status))
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return permanentRemoteAudio(biz.RemoteAudioForbidden, fmt.Sprintf("the link answered %d", status))
	case status == http.StatusRequestTimeout || status == http.StatusTooManyRequests || status >= 500:
		return temporaryRemoteAudio(biz.RemoteAudioUnreachable, fmt.Sprintf("the link answered %d", status))
	default:
		return permanentRemoteAudio(biz.RemoteAudioRejected, fmt.Sprintf("the link answered %d", status))
	}
}

// classifyRemoteAudioError sorts a failed request into final and temporary.
func classifyRemoteAudioError(ctx context.Context, err error) *biz.SunoRemoteAudioError {
	switch {
	case errors.Is(err, errBlockedAddress):
		return permanentRemoteAudio(biz.RemoteAudioBlockedAddress, "the link points to an address that is not public")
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
