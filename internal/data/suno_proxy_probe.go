package data

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"

	fhttp "github.com/bogdanfinn/fhttp"
)

const (
	defaultIPProbeURL   = "https://ipwho.is/"
	defaultSunoProbeURL = "https://studio-api-prod.suno.com/api/v2/external/oauth/.well-known/oauth-authorization-server"
	ipProbeMaxBytes     = 64 << 10
	sunoProbeMaxBytes   = 256 << 10
)

type sunoProxyProber struct {
	ipProbeURL   string
	sunoProbeURL string
	timeout      time.Duration
	doerFactory  func(proxyURL *url.URL) (sunoClosableDoer, error)
}

// NewSunoProxyProber creates a biz.SunoProxyProber that tests exit IP and Suno
// reachability through a proxy URL using the same Android OkHttp TLS fingerprint
// as production Suno traffic.
func NewSunoProxyProber() biz.SunoProxyProber {
	return &sunoProxyProber{
		ipProbeURL:   defaultIPProbeURL,
		sunoProbeURL: defaultSunoProbeURL,
		timeout:      10 * time.Second,
	}
}

func (p *sunoProxyProber) Probe(ctx context.Context, proxyURL *url.URL) *biz.SunoProxyCheck {
	now := time.Now().UTC()
	var (
		client sunoClosableDoer
		err    error
	)
	if p.doerFactory != nil {
		client, err = p.doerFactory(proxyURL)
	} else {
		client, err = newSunoTLSHTTPClient(proxyURL, p.timeout, true)
	}
	if err != nil {
		return &biz.SunoProxyCheck{OK: false, Error: trimProbeErr(err.Error()), CheckedAt: now}
	}
	defer client.CloseIdleConnections()

	// 1. Measure latency and resolve exit IP + region.
	start := time.Now()
	ipReq, err := fhttp.NewRequestWithContext(ctx, fhttp.MethodGet, p.ipProbeURL, nil)
	if err != nil {
		return &biz.SunoProxyCheck{OK: false, Error: err.Error(), CheckedAt: now}
	}
	applyAndroidHeaders(ipReq, "", "", "")
	ipResp, err := client.Do(ipReq)
	if err != nil {
		return &biz.SunoProxyCheck{OK: false, Error: trimProbeErr(err.Error()), CheckedAt: now}
	}
	latency := int(time.Since(start).Milliseconds())
	ipBody, _ := readSunoResponseBody(ipResp, ipProbeMaxBytes)
	ipResp.Body.Close()

	if ipResp.StatusCode < 200 || ipResp.StatusCode >= 400 {
		return &biz.SunoProxyCheck{
			OK:        false,
			LatencyMs: &latency,
			Error:     "exit IP probe returned HTTP " + http.StatusText(ipResp.StatusCode),
			CheckedAt: now,
		}
	}

	var geo struct {
		IP          string `json:"ip"`
		CountryCode string `json:"country_code"`
		City        string `json:"city"`
	}
	_ = json.Unmarshal(ipBody, &geo)

	// 2. Check whether Suno is reachable through this proxy with the Android OkHttp fingerprint.
	sunoStatus := "blocked"
	sunoReq, err := fhttp.NewRequestWithContext(ctx, fhttp.MethodGet, p.sunoProbeURL, nil)
	if err == nil {
		applyAndroidHeaders(sunoReq, "", "", "")
		if sunoResp, serr := client.Do(sunoReq); serr == nil {
			sunoBody, _ := readSunoResponseBody(sunoResp, sunoProbeMaxBytes)
			sunoResp.Body.Close()
			sunoStatus = classifySunoProbe(sunoResp.StatusCode, sunoResp.Header, string(sunoBody))
		}
	}

	return &biz.SunoProxyCheck{
		OK:        true,
		LatencyMs: &latency,
		ExitIP:    geo.IP,
		Country:   geo.CountryCode,
		City:      geo.City,
		Suno:      sunoStatus,
		CheckedAt: now,
	}
}

func classifySunoProbe(status int, headers fhttp.Header, body string) string {
	if status >= 200 && status < 400 {
		return "ok"
	}
	lower := strings.ToLower(body)
	if strings.EqualFold(headers.Get("cf-mitigated"), "challenge") ||
		strings.Contains(lower, "captcha") ||
		strings.Contains(lower, "challenge-platform") {
		return "captcha"
	}
	return "blocked"
}

func trimProbeErr(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 200 {
		return s[:200]
	}
	return s
}
