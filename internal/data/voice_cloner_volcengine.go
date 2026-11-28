package data

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/aapeli/suno2api-go/internal/biz"

	"github.com/google/uuid"
)

// Volcengine (Doubao) voice cloning.
//
// A voice is registered from a sample together with a demo text, and the
// response carries a short clip of that text spoken in the voice. The
// gateway registers a throwaway voice per call, with Suno's verification
// phrase as the demo text, so the clip is the phrase recording it needs.
// Throwaway voices are never used for synthesis beyond that demo: formal
// synthesis is what bills a voice slot, and Volcengine deletes an unused
// voice after seven days. The demo itself is billed as synthesis, by its
// characters.
//
// https://docs.volcengine.com/docs/doubao-voice/sound-replica-api-v3

const (
	volcengineDefaultBaseURL = "https://openspeech.bytedance.com"
	volcengineClonePath      = "/api/v3/tts/voice_clone"
	volcengineGetVoicePath   = "/api/v3/tts/get_voice"

	// A postpaid voice picks its own name, and speaker_id is this fixed value.
	volcengineCustomSpeaker = "custom_speaker_id"
	// Bounds of the demo text, in characters.
	volcengineMinDemoRunes = 4
	volcengineMaxDemoRunes = 300

	volcengineMaxDemoBytes    = 32 << 20
	volcengineMaxBodyBytes    = 1 << 20
	volcenginePollEvery       = time.Second
	volcengineMaxPollAttempts = 60
	volcengineMaxPollDuration = 2 * time.Minute
)

// volcengineBlockedPrefixes covers non-global IP ranges beyond netip.Addr's
// built-in private/loopback/link-local/multicast checks (CGNAT, 0.0.0.0/8,
// benchmark, documentation, and reserved blocks).
var volcengineBlockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001:db8::/32"),
}

// volcengineLanguages maps the gateway's language codes to Volcengine's.
// These are the languages its voice cloning documents; a voice in another
// one cannot be rebuilt while Volcengine is the provider.
var volcengineLanguages = map[string]int{
	"zh": 0, "en": 1, "ja": 2, "es": 3, "pt": 5,
	"de": 6, "fr": 7, "ko": 8,
}

// volcengineSampleRefused lists the codes that say the sample itself was
// refused: no clone of it will ever pass. Only these count against the
// voice. Every other answer may pass later, an unknown code included:
// 55xxxxxx are the service's own failures, and the remaining 45xxxxxx are
// about the account, the phrase or a check that had a bad moment.
var volcengineSampleRefused = map[int]bool{
	45001104: true, // 声纹检测未通过
	45001114: true, // 音频质量较差
	45001122: true, // asr未检测到人声
	45001127: true, // prompt音频审核拒绝
	45001128: true, // prompt音频文本审核拒绝
}

type volcengineVoiceCloner struct {
	apiKey        string
	baseURL       string
	configErr     error
	apiHTTP       *http.Client
	dlHTTP        *http.Client
	allowInsecure bool // test-only: permits http:// and loopback httptest servers
	pollEvery     time.Duration
	maxPolls      int
}

func volcengineNoRedirect(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

func volcengineIsBlockedIP(ip net.IP) bool {
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	addr = addr.Unmap()
	if !addr.IsValid() ||
		addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsUnspecified() ||
		addr.IsInterfaceLocalMulticast() {
		return true
	}
	for _, pfx := range volcengineBlockedPrefixes {
		if pfx.Contains(addr) {
			return true
		}
	}
	return false
}

func volcengineSafeTransport() *http.Transport {
	dialer := &net.Dialer{
		Timeout:   15 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	return &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil {
				return nil, err
			}
			if len(ips) == 0 {
				return nil, fmt.Errorf("volcengine: host %q resolved to no IP addresses", host)
			}
			for _, ipAddr := range ips {
				if volcengineIsBlockedIP(ipAddr.IP) {
					return nil, fmt.Errorf("volcengine: blocked non-public IP for host %q", host)
				}
			}
			var lastErr error
			for _, ipAddr := range ips {
				conn, derr := dialer.DialContext(ctx, network, net.JoinHostPort(ipAddr.IP.String(), port))
				if derr == nil {
					return conn, nil
				}
				lastErr = derr
			}
			return nil, lastErr
		},
		TLSHandshakeTimeout: 10 * time.Second,
	}
}

func validateVolcengineURL(raw string, allowInsecure bool) (string, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("volcengine: invalid URL %q", raw)
	}
	if u.User != nil {
		return "", fmt.Errorf("volcengine: URL must not include credentials")
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !allowInsecure {
			return "", fmt.Errorf("volcengine: URL must use https")
		}
	default:
		return "", fmt.Errorf("volcengine: unsupported URL scheme %q", u.Scheme)
	}
	return trimmed, nil
}

// NewVolcengineVoiceCloner returns a biz.VoiceCloner backed by Volcengine.
func NewVolcengineVoiceCloner(apiKey, baseURL string, timeout time.Duration) biz.VoiceCloner {
	if strings.TrimSpace(baseURL) == "" {
		baseURL = volcengineDefaultBaseURL
	}
	if timeout <= 0 {
		timeout = time.Minute
	}
	normBase, cfgErr := validateVolcengineURL(baseURL, false)
	if cfgErr == nil {
		if u, err := url.Parse(normBase); err == nil && (u.RawQuery != "" || u.ForceQuery || u.Fragment != "") {
			cfgErr = errors.New("volcengine: base URL must not contain query or fragment")
		}
	}
	transport := volcengineSafeTransport()
	return &volcengineVoiceCloner{
		apiKey:    strings.TrimSpace(apiKey),
		baseURL:   normBase,
		configErr: cfgErr,
		apiHTTP:   &http.Client{Timeout: timeout, Transport: transport, CheckRedirect: volcengineNoRedirect},
		dlHTTP:    &http.Client{Timeout: timeout, Transport: transport, CheckRedirect: volcengineNoRedirect},
		pollEvery: volcenginePollEvery,
		maxPolls:  volcengineMaxPollAttempts,
	}
}

type voiceClonerFactory struct{}

// NewVoiceClonerFactory constructs a biz.VoiceClonerFactory that builds
// provider-backed cloners from runtime VoiceConfig and reports AAC support.
func NewVoiceClonerFactory() biz.VoiceClonerFactory {
	return voiceClonerFactory{}
}

func (voiceClonerFactory) AACSupported() bool {
	return AACDecodingEnabled()
}

func (voiceClonerFactory) Build(cfg biz.VoiceConfig) (biz.VoiceCloner, error) {
	provider := strings.ToLower(strings.TrimSpace(cfg.Provider))
	if provider == "" {
		provider = biz.VoiceProviderVolcengine
	}
	if provider != biz.VoiceProviderVolcengine {
		return nil, fmt.Errorf("voice provider %q is not supported", provider)
	}
	return NewVolcengineVoiceCloner(cfg.APIKey, cfg.BaseURL, cfg.Timeout), nil
}

// volcengineVoice is the body of voice_clone and get_voice responses.
type volcengineVoice struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	// 0 NotFound, 1 Training, 2 Success, 3 Failed, 4 Active.
	Status        int `json:"status"`
	SpeakerStatus []struct {
		ModelType int    `json:"model_type"`
		DemoAudio string `json:"demo_audio"`
	} `json:"speaker_status"`
}

// DemoAudio is the clip of the demo text. Several models can serve one
// voice; the largest model_type is the newest.
func (v *volcengineVoice) DemoAudio() string {
	best, bestType := "", -1
	for _, s := range v.SpeakerStatus {
		if audio := strings.TrimSpace(s.DemoAudio); audio != "" && s.ModelType >= bestType {
			best, bestType = audio, s.ModelType
		}
	}
	return best
}

// volcengineError is a failed provider call. The ones that say the sample
// was refused wrap biz.ErrVoiceClonerRejected: the voice cannot be rebuilt
// from it. Nothing else does, so that a provider that is out of order
// leaves the voices as they are.
type volcengineError struct {
	httpStatus int
	code       int
	message    string
}

func newVolcengineError(httpStatus, code int, message string) *volcengineError {
	return &volcengineError{httpStatus: httpStatus, code: code, message: message}
}

// sampleRefused reports that Volcengine refused the sample itself.
func (e *volcengineError) sampleRefused() bool {
	return volcengineSampleRefused[e.code]
}

func (e *volcengineError) Error() string {
	if e.code != 0 {
		return fmt.Sprintf("volcengine code %d: %s", e.code, e.message)
	}
	return fmt.Sprintf("volcengine http %d: %s", e.httpStatus, e.message)
}

func (e *volcengineError) Unwrap() error {
	if e.sampleRefused() {
		return biz.ErrVoiceClonerRejected
	}
	return nil
}

func (c *volcengineVoiceCloner) Ping(ctx context.Context) error {
	if c.apiKey == "" {
		return errors.New("volcengine: no api key")
	}
	// Probe /api/v3/tts/voice_clone with empty audio data (zero cost; never
	// registers a voice). Live Volcengine rejects bad keys with 401/45000010,
	// missing voice-cloning grants with 45000030, and valid authorized keys
	// with 400/45001108 ("data cannot be empty") at parameter validation.
	// Note: /api/v3/tts/get_voice cannot be used for probing unregistered
	// speakers because Volcengine's gateway returns 55000000 (resource mismatch)
	// before reaching the voice_clone service.
	var out volcengineVoice
	err := c.call(ctx, volcengineClonePath, map[string]any{
		"speaker_id":        volcengineCustomSpeaker,
		"custom_speaker_id": "ping" + c.randomName(),
		"audio": map[string]string{
			"data":   "",
			"format": "wav",
		},
		"language": 0,
	}, &out)
	var ve *volcengineError
	if errors.As(err, &ve) {
		switch {
		case ve.code == 45001108:
			return nil
		case ve.code == 45001105 && strings.Contains(strings.ToLower(ve.message), "empty"):
			return nil
		case ve.httpStatus == http.StatusUnauthorized || ve.code == 45000010:
			return fmt.Errorf("%w: %w", biz.ErrVoiceProviderUnauthorized, err)
		case ve.code == 45000030:
			return fmt.Errorf("%w: %w", biz.ErrVoiceProviderResourceNotGranted, err)
		}
	}
	return err
}

func (c *volcengineVoiceCloner) Speak(ctx context.Context, in biz.VoiceSpeechInput) ([]byte, error) {
	lang, ok := volcengineLanguages[in.Language]
	if !ok {
		return nil, fmt.Errorf("volcengine does not clone voices in language %q", in.Language)
	}
	if n := utf8.RuneCountInString(in.Text); n < volcengineMinDemoRunes || n > volcengineMaxDemoRunes {
		return nil, fmt.Errorf("volcengine: a demo text of %d characters is outside %d-%d", n, volcengineMinDemoRunes, volcengineMaxDemoRunes)
	}
	if len(in.Sample) == 0 {
		return nil, errors.New("volcengine: the voice sample is empty")
	}

	name := "sz" + c.randomName()
	var voice volcengineVoice
	err := c.call(ctx, volcengineClonePath, map[string]any{
		"speaker_id":        volcengineCustomSpeaker,
		"custom_speaker_id": name,
		"audio": map[string]string{
			"data":   base64.StdEncoding.EncodeToString(in.Sample),
			"format": "wav",
		},
		"language":     lang,
		"extra_params": map[string]any{"demo_text": in.Text},
	}, &voice)
	if err != nil {
		return nil, err
	}

	// Registration usually finishes before the response; when it does not,
	// ask until it does, bounded by both iteration count and wall-clock deadline.
	pollDeadline := time.Now().Add(volcengineMaxPollDuration)
	maxPolls := c.maxPolls
	if maxPolls <= 0 {
		maxPolls = volcengineMaxPollAttempts
	}
	for polls := 0; voice.Status == 1; polls++ {
		if polls >= maxPolls || !time.Now().Before(pollDeadline) {
			return nil, errors.New("volcengine: voice training timed out")
		}
		if err := sleepContext(ctx, c.pollEvery); err != nil {
			return nil, err
		}
		if err := c.call(ctx, volcengineGetVoicePath, map[string]string{
			"speaker_id":        volcengineCustomSpeaker,
			"custom_speaker_id": name,
		}, &voice); err != nil {
			return nil, err
		}
	}
	if voice.Status != 2 && voice.Status != 4 {
		// NotFound and Failed both say nothing about the sample for sure.
		return nil, fmt.Errorf("volcengine: the voice ended in status %d", voice.Status)
	}
	audioURL := voice.DemoAudio()
	if audioURL == "" {
		return nil, fmt.Errorf("volcengine registered the voice without a demo clip")
	}

	audio, err := c.download(ctx, audioURL)
	if err != nil {
		return nil, err
	}
	// The demo comes as whatever the provider serves, an MP3 or a WAV;
	// its content says which. Cap to Suno's maximum vocal duration (30s).
	wav, _, err := audioConverter{}.ToWAV(ctx, audio, "", biz.VoiceVocalMaxSeconds)
	return wav, err
}

// call posts body to path and decodes out, turning every failure into a
// *volcengineError.
func (c *volcengineVoiceCloner) call(ctx context.Context, path string, body any, out *volcengineVoice) error {
	if c.configErr != nil {
		return c.configErr
	}
	if c.apiKey == "" {
		return errors.New("volcengine: no api key")
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Api-Key", c.apiKey)
	req.Header.Set("X-Api-Request-Id", uuid.NewString())

	resp, err := c.apiHTTP.Do(req)
	if err != nil {
		return fmt.Errorf("volcengine request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, volcengineMaxBodyBytes))
	if err != nil {
		return fmt.Errorf("volcengine response: %w", err)
	}

	failed := resp.StatusCode < 200 || resp.StatusCode >= 300
	if err := json.Unmarshal(data, out); err != nil && failed {
		return newVolcengineError(resp.StatusCode, 0, strings.TrimSpace(string(data)))
	} else if err != nil {
		return fmt.Errorf("decode volcengine %s: %w", path, err)
	}
	if failed || out.Code != 0 {
		return newVolcengineError(resp.StatusCode, out.Code, out.Message)
	}
	return nil
}

func (c *volcengineVoiceCloner) download(ctx context.Context, rawURL string) ([]byte, error) {
	if _, err := validateVolcengineURL(rawURL, c.allowInsecure); err != nil {
		return nil, fmt.Errorf("volcengine demo download: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSpace(rawURL), nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.dlHTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("volcengine demo download: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("volcengine demo download status=%d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, volcengineMaxDemoBytes+1))
	if err != nil {
		return nil, fmt.Errorf("volcengine demo download: %w", err)
	}
	if len(data) == 0 || len(data) > volcengineMaxDemoBytes {
		return nil, fmt.Errorf("volcengine demo clip is empty or too large")
	}
	return data, nil
}

// randomName returns 20 lowercase letters and digits. With the "sz" prefix
// the name satisfies every rule Volcengine puts on custom voice names.
func (c *volcengineVoiceCloner) randomName() string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	raw := make([]byte, 20)
	if _, err := rand.Read(raw); err != nil {
		return strings.ReplaceAll(uuid.NewString(), "-", "")[:20]
	}
	for i, b := range raw {
		raw[i] = alphabet[int(b)%len(alphabet)]
	}
	return string(raw)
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
