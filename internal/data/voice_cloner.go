package data

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
)

// Voice cloning providers behind biz.VoiceCloner.
//
// Each provider is one file: voice_cloner_volcengine.go and
// voice_cloner_siliconflow.go. A cloner is built per call from the live
// VoiceSettings, so nothing is kept between calls but the HTTP transport
// all of them share: a provider is reached only over https at a public
// address, with the key on a header a redirect never carries along, and
// every answer is read whole with a cap.

const (
	// voiceProviderMaxAudioBytes caps what is read of a synthesized clip.
	// A phrase is seconds of audio; anything larger is refused.
	voiceProviderMaxAudioBytes = 32 << 20
	// voiceProviderMaxJSONBytes caps what is read of a JSON answer.
	voiceProviderMaxJSONBytes = 1 << 20
	// voiceProviderMaxErrorBytes is how much of a provider's error body is
	// kept for its message; the rest is dropped.
	voiceProviderMaxErrorBytes = 512
)

var (
	// voiceProviderTransport is shared by every cloner: one pool of idle
	// connections per provider host instead of one per call.
	voiceProviderTransportOnce sync.Once
	voiceProviderTransport     *http.Transport
)

func voiceProviderNoRedirect(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

// sharedVoiceProviderTransport is the transport of the production clients.
// It dials public addresses only (safePublicDialContext, as the OIDC and
// remote-fetch clients do) and closes connections idle for a while.
func sharedVoiceProviderTransport() *http.Transport {
	voiceProviderTransportOnce.Do(func() {
		// No ResponseHeaderTimeout: a clone is synchronous on the provider's
		// side and may take longer than a minute to answer, and how long to
		// wait is the operator's timeout_seconds, not a fixed number here.
		voiceProviderTransport = &http.Transport{
			Proxy:               nil,
			DialContext:         safePublicDialContext(&net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}),
			ForceAttemptHTTP2:   true,
			TLSHandshakeTimeout: 10 * time.Second,
			IdleConnTimeout:     90 * time.Second,
			MaxIdleConns:        32,
			MaxIdleConnsPerHost: 16,
		}
	})
	return voiceProviderTransport
}

// validateVoiceProviderBaseURL checks the base URL a provider is reached
// at: https, a host, no credentials, nothing after the path. allowInsecure
// is for tests: it permits http and the loopback servers of httptest.
func validateVoiceProviderBaseURL(raw string, allowInsecure bool) (string, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("voice provider: invalid URL %q", raw)
	}
	if u.User != nil {
		return "", errors.New("voice provider: URL must not include credentials")
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !allowInsecure {
			return "", errors.New("voice provider: URL must use https")
		}
	default:
		return "", fmt.Errorf("voice provider: unsupported URL scheme %q", u.Scheme)
	}
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.ContainsAny(trimmed, "?#") {
		return "", errors.New("voice provider: URL must not contain query or fragment")
	}
	return trimmed, nil
}

// validateVoiceProviderDownloadURL checks a URL a provider hands out for a
// download. Unlike a base URL it may carry a query: the presigned object
// links Volcengine returns for demo clips do.
func validateVoiceProviderDownloadURL(raw string, allowInsecure bool) (string, error) {
	trimmed := strings.TrimSpace(raw)
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("voice provider: invalid URL %q", raw)
	}
	if u.User != nil {
		return "", errors.New("voice provider: URL must not include credentials")
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !allowInsecure {
			return "", errors.New("voice provider: URL must use https")
		}
	default:
		return "", fmt.Errorf("voice provider: unsupported URL scheme %q", u.Scheme)
	}
	if u.Fragment != "" {
		return "", errors.New("voice provider: URL must not contain a fragment")
	}
	return trimmed, nil
}

// newVoiceProviderClients returns the download clients of a cloner and
// its checked base URL. Both share the one transport.
func newVoiceProviderClients(baseURL string, timeout time.Duration, allowInsecure bool) (api, dl *http.Client, normBase string, err error) {
	normBase, err = validateVoiceProviderBaseURL(baseURL, allowInsecure)
	if err != nil {
		return nil, nil, "", err
	}
	api = &http.Client{Timeout: timeout, Transport: sharedVoiceProviderTransport(), CheckRedirect: voiceProviderNoRedirect}
	dl = &http.Client{Timeout: timeout, Transport: sharedVoiceProviderTransport(), CheckRedirect: voiceProviderNoRedirect}
	return api, dl, normBase, nil
}

// readBody reads a whole answer, up to limit bytes.
func readBody(resp *http.Response, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("voice provider: the answer is too large")
	}
	return data, nil
}

// truncateMessage keeps the first max bytes of s, cut at a rune boundary.
func truncateMessage(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := s[:max]
	for len(cut) > 0 && !utf8.ValidString(cut) {
		cut = cut[:len(cut)-1]
	}
	return cut
}

func sleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// Voice cloning providers behind biz.VoiceClonerFactory.

type voiceClonerFactory struct{}

// NewVoiceClonerFactory constructs a biz.VoiceClonerFactory that builds
// provider-backed cloners from runtime VoiceConfig and reports AAC support.
func NewVoiceClonerFactory() biz.VoiceClonerFactory {
	return voiceClonerFactory{}
}

func (voiceClonerFactory) AACSupported() bool {
	return AACDecodingEnabled()
}

// Providers is what Build can make: the provider identifiers, their
// models, and the languages each clones in.
func (voiceClonerFactory) Providers() []biz.VoiceProviderInfo {
	return []biz.VoiceProviderInfo{
		{ID: biz.VoiceProviderVolcengine, Languages: volcengineLanguageCodes()},
		{
			ID: biz.VoiceProviderSiliconFlow,
			// IndexTTS-2 first: it is the default, and the one that needs
			// no transcript. CosyVoice2 is offered for an operator who has
			// a transcript to give; see voice_cloner_siliconflow.go.
			Models:    []string{siliconflowDefaultModel, "FunAudioLLM/CosyVoice2-0.5B"},
			Languages: siliconflowLanguageCodes(),
		},
		{
			ID:              biz.VoiceProviderOpenAICompatible,
			Languages:       []string{"*"},
			CustomModel:     true,
			OptionalAPIKey:  true,
			RequiresBaseURL: true,
		},
	}
}

func (voiceClonerFactory) Build(cfg biz.VoiceConfig) (biz.VoiceCloner, error) {
	provider := strings.ToLower(strings.TrimSpace(cfg.Provider))
	if provider == "" {
		provider = biz.VoiceProviderVolcengine
	}
	switch provider {
	case biz.VoiceProviderVolcengine:
		return NewVolcengineVoiceCloner(cfg.APIKey, cfg.BaseURL, cfg.Timeout), nil
	case biz.VoiceProviderSiliconFlow:
		return NewSiliconFlowVoiceCloner(cfg.APIKey, cfg.BaseURL, cfg.Model, cfg.Timeout), nil
	case biz.VoiceProviderOpenAICompatible:
		return NewOpenAICompatibleVoiceCloner(cfg.APIKey, cfg.BaseURL, cfg.Model, cfg.Timeout), nil
	}
	return nil, fmt.Errorf("voice provider %q is not supported", provider)
}
