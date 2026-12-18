package data

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
)

// Self-hosted OpenAI-compatible TTS voice cloning provider.
//
// Reuses the reference-audio /audio/speech JSON request shape (model, input,
// empty voice, references[].audio data URI) and converts the returned audio to
// 44.1 kHz mono PCM WAV. Unlike cloud providers, self-hosted endpoints are not
// restricted by scheme (HTTP/HTTPS) or IP range (private LAN / loopback are
// permitted per operator configuration).

const (
	openaiSpeechPath = "/audio/speech"
	openaiModelsPath = "/models"
)

var (
	openaiVoiceTransportOnce sync.Once
	openaiVoiceTransport     *http.Transport
)

// sharedOpenAIVoiceTransport uses the standard dialer so operators can reach
// localhost, loopback, Docker service names, or private LAN TTS servers over
// HTTP or HTTPS without weakening safePublicDialContext used elsewhere.
func sharedOpenAIVoiceTransport() *http.Transport {
	openaiVoiceTransportOnce.Do(func() {
		openaiVoiceTransport = &http.Transport{
			Proxy:               http.ProxyFromEnvironment,
			DialContext:         (&net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			ForceAttemptHTTP2:   true,
			TLSHandshakeTimeout: 10 * time.Second,
			IdleConnTimeout:     90 * time.Second,
			MaxIdleConns:        32,
			MaxIdleConnsPerHost: 16,
		}
	})
	return openaiVoiceTransport
}

func normalizeOpenAIVoiceBaseURL(raw string) (string, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("openai_compatible voice provider: invalid base URL")
	}
	if u.User != nil {
		return "", errors.New("openai_compatible voice provider: base URL must not include credentials")
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
	default:
		return "", fmt.Errorf("openai_compatible voice provider: unsupported URL scheme %q", u.Scheme)
	}
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.ContainsAny(trimmed, "?#") {
		return "", errors.New("openai_compatible voice provider: base URL must not contain query or fragment")
	}
	return trimmed, nil
}

func openaiSpeechURL(baseURL string) string {
	if strings.HasSuffix(baseURL, openaiSpeechPath) {
		return baseURL
	}
	return baseURL + openaiSpeechPath
}

func openaiModelsURL(baseURL string) string {
	trimmed := strings.TrimSuffix(baseURL, openaiSpeechPath)
	return trimmed + openaiModelsPath
}

type openaiCompatibleVoiceCloner struct {
	apiKey    string
	baseURL   string
	model     string
	configErr error
	timeout   time.Duration
	http      *http.Client
}

// NewOpenAICompatibleVoiceCloner returns a biz.VoiceCloner talking to an
// operator-supplied OpenAI-compatible reference-audio /audio/speech server.
// API key is optional; HTTP, HTTPS, private IPs, and loopback are all allowed.
func NewOpenAICompatibleVoiceCloner(apiKey, baseURL, model string, timeout time.Duration) biz.VoiceCloner {
	if timeout <= 0 {
		timeout = time.Minute
	}
	normBase, cfgErr := normalizeOpenAIVoiceBaseURL(baseURL)
	return &openaiCompatibleVoiceCloner{
		apiKey:    strings.TrimSpace(apiKey),
		baseURL:   normBase,
		model:     strings.TrimSpace(model),
		configErr: cfgErr,
		timeout:   timeout,
		http: &http.Client{
			Timeout:       timeout,
			Transport:     sharedOpenAIVoiceTransport(),
			CheckRedirect: voiceProviderNoRedirect,
		},
	}
}

func (c *openaiCompatibleVoiceCloner) Ping(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	// Try GET /models first (standard OpenAI-compatible servers).
	resp, err := c.doURL(ctx, http.MethodGet, openaiModelsURL(c.baseURL), nil, "")
	if err != nil {
		return err
	}
	_, rerr := readBody(resp, voiceProviderMaxJSONBytes)
	_ = resp.Body.Close()
	if rerr != nil {
		return rerr
	}
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return nil
	case resp.StatusCode == http.StatusUnauthorized:
		return fmt.Errorf("%w: %w", biz.ErrVoiceProviderUnauthorized, newOpenAIVoiceError(resp.StatusCode))
	case resp.StatusCode == http.StatusForbidden:
		return fmt.Errorf("%w: %w", biz.ErrVoiceProviderAccountUnavailable, newOpenAIVoiceError(resp.StatusCode))
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed:
		// Minimal self-hosted TTS servers may only expose POST /audio/speech
		// without /models. Probe /audio/speech with GET: 2xx or 405 confirms
		// the endpoint is reachable and auth passed.
		sresp, serr := c.doURL(ctx, http.MethodGet, openaiSpeechURL(c.baseURL), nil, "")
		if serr != nil {
			return serr
		}
		_, srerr := readBody(sresp, voiceProviderMaxJSONBytes)
		_ = sresp.Body.Close()
		if srerr != nil {
			return srerr
		}
		switch {
		case (sresp.StatusCode >= 200 && sresp.StatusCode < 300) || sresp.StatusCode == http.StatusMethodNotAllowed:
			return nil
		case sresp.StatusCode == http.StatusUnauthorized:
			return fmt.Errorf("%w: %w", biz.ErrVoiceProviderUnauthorized, newOpenAIVoiceError(sresp.StatusCode))
		case sresp.StatusCode == http.StatusForbidden:
			return fmt.Errorf("%w: %w", biz.ErrVoiceProviderAccountUnavailable, newOpenAIVoiceError(sresp.StatusCode))
		default:
			return newOpenAIVoiceError(sresp.StatusCode)
		}
	default:
		return newOpenAIVoiceError(resp.StatusCode)
	}
}

func (c *openaiCompatibleVoiceCloner) Speak(ctx context.Context, in biz.VoiceSpeechInput) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	text := strings.TrimSpace(in.Text)
	if text == "" || len(text) > siliconflowTextMaxBytes {
		return nil, fmt.Errorf("openai_compatible: a text of %d bytes is outside 1-%d", len(text), siliconflowTextMaxBytes)
	}
	if len(in.Sample) == 0 {
		return nil, errors.New("openai_compatible: the voice sample is empty")
	}

	reqBody, err := json.Marshal(siliconflowSpeechRequest{
		Model: c.model,
		Input: text,
		Voice: "",
		References: []siliconflowReference{{
			Audio: "data:audio/wav;base64," + base64.StdEncoding.EncodeToString(in.Sample),
		}},
	})
	if err != nil {
		return nil, err
	}

	resp, err := c.doURL(ctx, http.MethodPost, openaiSpeechURL(c.baseURL), reqBody, "application/json")
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	audio, err := readBody(resp, voiceProviderMaxAudioBytes)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "application/json") {
		return nil, newOpenAIVoiceError(resp.StatusCode)
	}
	if len(audio) < 1024 {
		return nil, fmt.Errorf("openai_compatible: the synthesis returned %d bytes, not audio", len(audio))
	}
	wav, _, err := (audioConverter{}).ToWAV(ctx, audio, "", biz.VoiceVocalMaxSeconds)
	return wav, err
}

func (c *openaiCompatibleVoiceCloner) doURL(ctx context.Context, method, targetURL string, body []byte, contentType string) (*http.Response, error) {
	if c.configErr != nil {
		return nil, c.configErr
	}
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, targetURL, rd)
	if err != nil {
		return nil, err
	}
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
	if body != nil && contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("openai_compatible request: %w", err)
	}
	return resp, nil
}

type openaiVoiceError struct {
	httpStatus int
}

// newOpenAIVoiceError classifies remote failures solely by HTTP status code so
// logs never leak echoed API keys, voice sample data URIs, or arbitrary remote
// response bodies.
func newOpenAIVoiceError(httpStatus int) *openaiVoiceError {
	return &openaiVoiceError{httpStatus: httpStatus}
}

func (e *openaiVoiceError) Error() string {
	switch {
	case e.httpStatus == http.StatusUnauthorized:
		return "openai_compatible http 401: unauthorized"
	case e.httpStatus == http.StatusForbidden:
		return "openai_compatible http 403: forbidden"
	case e.httpStatus == http.StatusNotFound:
		return "openai_compatible http 404: endpoint not found"
	case e.httpStatus == http.StatusTooManyRequests:
		return "openai_compatible http 429: rate limited"
	case e.httpStatus >= 400 && e.httpStatus < 500:
		return fmt.Sprintf("openai_compatible http %d: request rejected", e.httpStatus)
	case e.httpStatus >= 500:
		return fmt.Sprintf("openai_compatible http %d: upstream server error", e.httpStatus)
	default:
		return fmt.Sprintf("openai_compatible http %d: unexpected response", e.httpStatus)
	}
}
