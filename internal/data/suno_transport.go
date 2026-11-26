package data

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"

	fhttp "github.com/bogdanfinn/fhttp"
	tls_client "github.com/bogdanfinn/tls-client"
	"github.com/bogdanfinn/tls-client/profiles"
	"github.com/google/uuid"
)

// sunoClientProfile pins the impersonated Android OkHttp TLS/HTTP2 fingerprint.
// Deliberately pinned rather than DefaultClientProfile so dependency upgrades
// do not silently drift our handshake away from the headers below.
var sunoClientProfile = profiles.Okhttp4Android13

// sunoAndroidUA matches OkHttp 4.12.0 used by Suno Android 1.98.0.
const sunoAndroidUA = "okhttp/4.12.0"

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

// newSunoTLSClient builds an Android OkHttp-fingerprinted tls-client. A non-nil
// proxyURL is validated and wired fail-closed (never falling back to direct on error).
func newSunoTLSClient(proxyURL *url.URL, timeout time.Duration) (sunoDoer, error) {
	return newSunoTLSClientWithRedirect(proxyURL, timeout, true)
}

// newSunoTLSClientNoRedirect builds a tls-client that never follows redirects
// automatically, used for S3 uploads so the shared redirect-following client is
// never mutated across concurrent uploads.
func newSunoTLSClientNoRedirect(proxyURL *url.URL, timeout time.Duration) (sunoDoer, error) {
	return newSunoTLSClientWithRedirect(proxyURL, timeout, false)
}

func newSunoTLSClientWithRedirect(proxyURL *url.URL, timeout time.Duration, followRedirects bool) (sunoDoer, error) {
	secs := int(timeout / time.Second)
	if secs <= 0 {
		secs = 20
	}
	opts := []tls_client.HttpClientOption{
		tls_client.WithTimeoutSeconds(secs),
		tls_client.WithClientProfile(sunoClientProfile),
	}
	if !followRedirects {
		opts = append(opts, tls_client.WithNotFollowRedirects())
	}
	if proxyURL != nil {
		raw := strings.TrimSpace(proxyURL.String())
		if raw == "" || proxyURL.Host == "" {
			return nil, fmt.Errorf("invalid proxy url")
		}
		switch proxyURL.Scheme {
		case "http", "https", "socks5h":
		case "socks5":
			cp := *proxyURL
			cp.Scheme = "socks5h"
			raw = cp.String()
		default:
			return nil, fmt.Errorf("unsupported proxy scheme %q", proxyURL.Scheme)
		}
		opts = append(opts, tls_client.WithProxyUrl(raw))
	}

	client, err := tls_client.NewHttpClient(tls_client.NewNoopLogger(), opts...)
	if err != nil {
		return nil, fmt.Errorf("new tls client: %w", err)
	}
	return client, nil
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

// readSunoResponseBody reads up to limit bytes from resp.Body and transparently
// gunzips when Content-Encoding is gzip (required because OkHttp sets
// accept-encoding: gzip explicitly).
func readSunoResponseBody(resp *fhttp.Response, limit int64) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return nil, err
	}
	if strings.EqualFold(resp.Header.Get("Content-Encoding"), "gzip") && len(raw) > 0 {
		zr, zerr := gzip.NewReader(bytes.NewReader(raw))
		if zerr == nil {
			defer func() { _ = zr.Close() }()
			if plain, rerr := io.ReadAll(io.LimitReader(zr, limit*4)); rerr == nil {
				return plain, nil
			}
		}
	}
	return raw, nil
}
