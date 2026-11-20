package data

import (
	"fmt"
	"net/url"
	"strings"
	"time"

	fhttp "github.com/bogdanfinn/fhttp"
	tls_client "github.com/bogdanfinn/tls-client"
	"github.com/bogdanfinn/tls-client/profiles"
)

// sunoClientProfile pins the impersonated Chrome TLS/HTTP2 fingerprint.
// Deliberately pinned rather than DefaultClientProfile so dependency upgrades
// do not silently drift our handshake away from the headers below.
var sunoClientProfile = profiles.Chrome_146

// sunoChromeUA matches sunoClientProfile (Chrome 146).
const sunoChromeUA = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/146.0.0.0 Safari/537.36"

const sunoSecChUA = `"Chromium";v="146", "Google Chrome";v="146", "Not?A_Brand";v="24"`

// sunoDoer is the subset of tls_client.HttpClient needed by the Suno client
// and proxy prober, allowing unit tests to substitute an httptest-backed doer.
type sunoDoer interface {
	Do(req *fhttp.Request) (*fhttp.Response, error)
}

// newSunoTLSClient builds a Chrome-fingerprinted tls-client. A non-nil proxyURL
// is validated and wired fail-closed (never falling back to direct on error).
func newSunoTLSClient(proxyURL *url.URL, timeout time.Duration) (sunoDoer, error) {
	secs := int(timeout / time.Second)
	if secs <= 0 {
		secs = 20
	}
	opts := []tls_client.HttpClientOption{
		tls_client.WithTimeoutSeconds(secs),
		tls_client.WithClientProfile(sunoClientProfile),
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

// applyChromeHeaders populates Chrome 146 headers with explicit HTTP/2 pseudo-header
// and header ordering via fhttp.HeaderOrderKey / fhttp.PHeaderOrderKey.
func applyChromeHeaders(req *fhttp.Request, contentType, bearer string) {
	order := []string{"accept", "accept-language"}
	if bearer != "" {
		order = append(order, "authorization")
	}
	if contentType != "" {
		order = append(order, "content-type")
	}
	order = append(order,
		"sec-ch-ua",
		"sec-ch-ua-mobile",
		"sec-ch-ua-platform",
		"sec-fetch-dest",
		"sec-fetch-mode",
		"sec-fetch-site",
		"user-agent",
	)

	h := fhttp.Header{
		"accept":             {"application/json, text/plain, */*"},
		"accept-language":    {"en-US,en;q=0.9"},
		"sec-ch-ua":          {sunoSecChUA},
		"sec-ch-ua-mobile":   {"?0"},
		"sec-ch-ua-platform": {`"macOS"`},
		"sec-fetch-dest":     {"empty"},
		"sec-fetch-mode":     {"cors"},
		"sec-fetch-site":     {"same-site"},
		"user-agent":         {sunoChromeUA},

		fhttp.HeaderOrderKey:  order,
		fhttp.PHeaderOrderKey: {":method", ":authority", ":scheme", ":path"},
	}
	if bearer != "" {
		h["authorization"] = []string{"Bearer " + bearer}
	}
	if contentType != "" {
		h["content-type"] = []string{contentType}
	}
	req.Header = h
}
