package data

import (
	"bytes"
	"context"
	"io"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/aapeli/suno2api-go/internal/biz"

	fhttp "github.com/bogdanfinn/fhttp"
)

const (
	defaultSunoGatewayTimeout  = 60 * time.Second
	maxSunoGatewayResponseSize = 16 << 20 // 16 MiB
)

type sunoMCPDriver struct {
	apiBaseURL  string
	timeout     time.Duration
	doerFactory func(proxyURL *url.URL) (sunoDoer, error)

	directOnce sync.Once
	directDoer sunoDoer
	directErr  error
}

// NewSunoDrivers returns the registered upstream Suno drivers: the primary
// Clerk/Studio OAuth driver plus the transitional MCP driver.
func NewSunoDrivers(captcha *biz.CaptchaSolver) []biz.SunoDriver {
	return []biz.SunoDriver{
		newSunoOAuthDriver(defaultStudioBaseURL, captcha, nil),
		newSunoMCPDriver(defaultSunoAPIBaseURL, nil),
	}
}

func newSunoMCPDriver(apiBaseURL string, factory func(proxyURL *url.URL) (sunoDoer, error)) *sunoMCPDriver {
	return &sunoMCPDriver{
		apiBaseURL:  strings.TrimRight(apiBaseURL, "/"),
		timeout:     defaultSunoGatewayTimeout,
		doerFactory: factory,
	}
}

func (d *sunoMCPDriver) AuthType() string {
	return biz.SunoAuthTypeMCP
}

func (d *sunoMCPDriver) Supports(cap biz.SunoCapability) bool {
	switch cap {
	case biz.SunoCapAudio, biz.SunoCapUpload, biz.SunoCapSounds, biz.SunoCapSpeech, biz.SunoCapVoiceRead:
		return true
	default:
		return false
	}
}

func (d *sunoMCPDriver) doerFor(proxyURL *url.URL) (sunoDoer, error) {
	if d.doerFactory != nil {
		return d.doerFactory(proxyURL)
	}
	if proxyURL == nil {
		d.directOnce.Do(func() {
			d.directDoer, d.directErr = newSunoTLSClient(nil, d.timeout)
		})
		return d.directDoer, d.directErr
	}
	return newSunoTLSClient(proxyURL, d.timeout)
}

func (d *sunoMCPDriver) Forward(ctx context.Context, in biz.SunoUpstreamRequest) (*biz.SunoUpstreamResponse, error) {
	target := d.apiBaseURL + in.Path
	if in.RawQuery != "" {
		target += "?" + in.RawQuery
	}

	var bodyReader io.Reader
	if len(in.Body) > 0 {
		bodyReader = bytes.NewReader(in.Body)
	}
	req, err := fhttp.NewRequestWithContext(ctx, in.Method, target, bodyReader)
	if err != nil {
		return nil, err
	}
	applyChromeHeaders(req, in.ContentType, in.AccessToken)

	doer, err := d.doerFor(in.ProxyURL)
	if err != nil {
		return nil, err
	}
	resp, err := doer.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxSunoGatewayResponseSize))
	if err != nil {
		return nil, err
	}
	return &biz.SunoUpstreamResponse{
		StatusCode:  resp.StatusCode,
		ContentType: resp.Header.Get("Content-Type"),
		Body:        body,
	}, nil
}
