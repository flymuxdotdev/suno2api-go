package data

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"net/netip"
	"net/textproto"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"

	fhttp "github.com/bogdanfinn/fhttp"
	fhttptrace "github.com/bogdanfinn/fhttp/httptrace"
	"github.com/go-kratos/kratos/v3/log"
	"github.com/google/uuid"
)

const (
	sunoStudioTimeout          = 120 * time.Second
	minSunoSubmitPostBudget    = 30 * time.Second
	maxSunoGatewayResponseSize = 10 << 20 // 10 MiB
	sunoMaxCiphertextBytes     = 80 << 20 // 80 MiB
	sunoMaxUploadErrorBytes    = 4096

	// Android APK 1.98.0 hCaptcha sitekey (APK does not use Turnstile).
	sunoHCaptchaSiteKey = "a4009992-d7fe-47aa-948e-e746000840c2"
	sunoWebsiteURL      = "https://suno.com/create"

	sunoUploadS3Host = "suno-uploads.s3.amazonaws.com"
)

type sunoAnonIDCtxKey struct{}

func withSunoAnonID(ctx context.Context, acc *biz.SunoAccount) context.Context {
	var id uuid.UUID
	if acc != nil {
		id = acc.ID
	}
	return context.WithValue(ctx, sunoAnonIDCtxKey{}, sunoAndroidAnonID(id))
}

func sunoAnonIDFromContext(ctx context.Context) string {
	if v, ok := ctx.Value(sunoAnonIDCtxKey{}).(string); ok && v != "" {
		return v
	}
	return sunoAndroidAnonID(uuid.Nil)
}

var sunoUserTierNamespace = uuid.MustParse("6ba7b810-9dad-11d1-80b4-00c04fd430c8")

type sunoOAuthDriver struct {
	data          *Data
	store         biz.ObjectStore
	studioBaseURL string
	timeout       time.Duration
	captcha       *biz.CaptchaSolver
	doerFactory   func(chain biz.ProxyChain) (sunoDoer, error)
	// allowAnyUploadHost and allowAnyMediaHost are only set in unit tests
	// targeting httptest servers.
	allowAnyUploadHost bool
	allowAnyMediaHost  bool
	// Pacing of the voice enrolment calls. Zero means the defaults, which
	// follow Suno's web app; tests shorten them.
	voiceStemDelay  time.Duration
	voicePollEvery  time.Duration
	uploadPollEvery time.Duration
	uploadPollMax   time.Duration
	lyricsPollEvery time.Duration
	lyricsPollMax   time.Duration
	// minSubmitPostBudget overrides minSunoSubmitPostBudget in unit tests.
	minSubmitPostBudget time.Duration

	clients *sunoTLSClientPool
}

// NewSunoDrivers returns the registered upstream Suno drivers (oauth and v0).
func NewSunoDrivers(d *Data, store biz.ObjectStore, captcha *biz.CaptchaSolver) []biz.SunoDriver {
	oauthDrv := newSunoOAuthDriver(defaultStudioBaseURL, captcha, nil)
	oauthDrv.data = d
	oauthDrv.store = store
	v0Drv := newSunoV0Driver(store)
	return []biz.SunoDriver{oauthDrv, v0Drv}
}

func newSunoOAuthDriver(studioBaseURL string, captcha *biz.CaptchaSolver, factory func(chain biz.ProxyChain) (sunoDoer, error)) *sunoOAuthDriver {
	return &sunoOAuthDriver{
		studioBaseURL: strings.TrimRight(studioBaseURL, "/"),
		timeout:       sunoStudioTimeout,
		captcha:       captcha,
		doerFactory:   factory,
		clients:       newSunoTLSClientPool(defaultSunoTLSClientCap),
	}
}

var (
	_ biz.SunoDriver           = (*sunoOAuthDriver)(nil)
	_ biz.SunoClipMediaFetcher = (*sunoOAuthDriver)(nil)
)

func (d *sunoOAuthDriver) AuthType() string {
	return biz.SunoAuthTypeOAuth
}

func (d *sunoOAuthDriver) Supports(cap biz.SunoCapability) bool {
	switch cap {
	case biz.SunoCapAudio, biz.SunoCapUpload, biz.SunoCapSounds, biz.SunoCapSpeech,
		biz.SunoCapVoiceRead, biz.SunoCapVoiceEnroll, biz.SunoCapVoiceGenerate:
		return true
	default:
		return false
	}
}

func (d *sunoOAuthDriver) doerFor(chain biz.ProxyChain) (sunoDoer, error) {
	if d.doerFactory != nil {
		return d.doerFactory(chain)
	}
	return d.clients.get(chain, d.timeout, true)
}

func (d *sunoOAuthDriver) noRedirectDoerFor(chain biz.ProxyChain) (sunoDoer, error) {
	if d.doerFactory != nil {
		return d.doerFactory(chain)
	}
	return d.clients.get(chain, d.timeout, false)
}

type retryAfterSinkKey struct{}

func withRetryAfterSink(ctx context.Context, sink *time.Duration) context.Context {
	return context.WithValue(ctx, retryAfterSinkKey{}, sink)
}

func recordRetryAfter(ctx context.Context, d time.Duration) {
	if sink, ok := ctx.Value(retryAfterSinkKey{}).(*time.Duration); ok && sink != nil {
		if d > 0 {
			*sink = d
		} else {
			*sink = 0
		}
	}
}

const maxParsedRetryAfter = 365 * 24 * time.Hour

// parseRateLimitRetryAfter parses upstream rate-limit wait headers in the same
// precedence order as Suno Android 1.98.0 (Retry-After, Retry-After-Seconds,
// Retry-After-Ms, X-Ms-Retry-After-MS, RateLimit-Reset, X-RateLimit-Reset-After,
// X-RateLimit-Reset, X-Rate-Limit-Reset). Unusable, elapsed, non-positive, NaN,
// or infinite header values are skipped so they never mask a valid lower-precedence
// header or overflow time.Duration.
func parseRateLimitRetryAfter(h fhttp.Header, now time.Time) time.Duration {
	if len(h) == 0 {
		return 0
	}
	clampPositiveSec := func(sec float64) (time.Duration, bool) {
		if math.IsNaN(sec) || math.IsInf(sec, 0) || sec <= 0 {
			return 0, false
		}
		if sec >= maxParsedRetryAfter.Seconds() {
			return maxParsedRetryAfter, true
		}
		d := time.Duration(sec * float64(time.Second))
		if d <= 0 {
			return 0, false
		}
		return d, true
	}
	parsePositiveSec := func(raw string) (time.Duration, bool) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return 0, false
		}
		sec, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			return 0, false
		}
		return clampPositiveSec(sec)
	}
	parseHTTPDate := func(raw string) (time.Duration, bool) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return 0, false
		}
		ts, err := http.ParseTime(raw)
		if err != nil {
			return 0, false
		}
		d := ts.Sub(now)
		if d <= 0 {
			return 0, false
		}
		if d > maxParsedRetryAfter {
			d = maxParsedRetryAfter
		}
		return d, true
	}
	parsePositiveMs := func(raw string) (time.Duration, bool) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return 0, false
		}
		ms, err := strconv.ParseFloat(raw, 64)
		if err != nil || math.IsNaN(ms) || math.IsInf(ms, 0) || ms <= 0 {
			return 0, false
		}
		if ms >= float64(maxParsedRetryAfter/time.Millisecond) {
			return maxParsedRetryAfter, true
		}
		d := time.Duration(ms * float64(time.Millisecond))
		if d <= 0 {
			return 0, false
		}
		return d, true
	}
	parseResetValue := func(raw string) (time.Duration, bool) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return 0, false
		}
		if v, err := strconv.ParseFloat(raw, 64); err == nil {
			if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
				return 0, false
			}
			switch {
			case v >= 10_000_000_000: // Unix epoch milliseconds
				if v > 1e16 {
					return maxParsedRetryAfter, true
				}
				d := time.UnixMilli(int64(v)).Sub(now)
				if d <= 0 {
					return 0, false
				}
				if d > maxParsedRetryAfter {
					d = maxParsedRetryAfter
				}
				return d, true
			case v >= 1_000_000_000: // Unix epoch seconds (int or fractional)
				sec, frac := math.Modf(v)
				d := time.Unix(int64(sec), int64(frac*1e9)).Sub(now)
				if d <= 0 {
					return 0, false
				}
				if d > maxParsedRetryAfter {
					d = maxParsedRetryAfter
				}
				return d, true
			default: // Delta seconds
				return clampPositiveSec(v)
			}
		}
		return parseHTTPDate(raw)
	}

	if raw := strings.TrimSpace(h.Get("Retry-After")); raw != "" {
		if d, ok := parsePositiveSec(raw); ok {
			return d
		}
		if d, ok := parseHTTPDate(raw); ok {
			return d
		}
	}
	if d, ok := parsePositiveSec(h.Get("Retry-After-Seconds")); ok {
		return d
	}
	if d, ok := parsePositiveMs(h.Get("Retry-After-Ms")); ok {
		return d
	}
	if d, ok := parsePositiveMs(h.Get("X-Ms-Retry-After-MS")); ok {
		return d
	}
	if d, ok := parseResetValue(h.Get("RateLimit-Reset")); ok {
		return d
	}
	if d, ok := parseResetValue(h.Get("X-RateLimit-Reset-After")); ok {
		return d
	}
	if d, ok := parseResetValue(h.Get("X-RateLimit-Reset")); ok {
		return d
	}
	if d, ok := parseResetValue(h.Get("X-Rate-Limit-Reset")); ok {
		return d
	}
	return 0
}

func (d *sunoOAuthDriver) Forward(ctx context.Context, in biz.SunoUpstreamRequest) (*biz.SunoUpstreamResponse, error) {
	ctx = withSunoAnonID(ctx, in.Account)
	var lastRetryAfter time.Duration
	ctx = withRetryAfterSink(ctx, &lastRetryAfter)
	resp, err := d.forwardRoute(ctx, in)
	if err == nil && resp != nil &&
		(resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable) &&
		resp.RetryAfter == 0 && lastRetryAfter > 0 {
		resp.RetryAfter = lastRetryAfter
	}
	return resp, err
}

func (d *sunoOAuthDriver) forwardRoute(ctx context.Context, in biz.SunoUpstreamRequest) (*biz.SunoUpstreamResponse, error) {
	path := strings.TrimRight(strings.TrimSpace(in.Path), "/")
	segs := splitV0Path(path)

	switch {
	case in.Method == http.MethodPost && path == "/v0/audio":
		return d.handleCreateAudio(ctx, in)
	case in.Method == http.MethodPost && path == "/v0/sounds":
		return d.handleCreateSounds(ctx, in)
	case in.Method == http.MethodPost && path == "/v0/speech":
		return d.handleCreateSpeech(ctx, in)
	case in.Method == http.MethodPost && path == "/v0/lyrics":
		return d.handleCreateLyrics(ctx, in)
	case in.Method == http.MethodPost && path == "/v0/styles/upsample":
		return d.handleUpsampleStyle(ctx, in)
	case in.Method == http.MethodPost && path == "/v0/audio/uploads":
		return d.handleUploadAudio(ctx, in)
	case in.Method == http.MethodPost && path == "/v0/midi/uploads":
		return d.handleUploadMIDI(ctx, in)

	// /v0/audio/{id}
	case len(segs) == 3 && segs[0] == "v0" && segs[1] == "audio":
		if in.Method == http.MethodGet {
			return d.handleGetAudio(ctx, in, segs[2])
		}

	// /v0/audio/{id}/{sub}
	case len(segs) == 4 && segs[0] == "v0" && segs[1] == "audio":
		clipID, sub := segs[2], segs[3]
		switch {
		case in.Method == http.MethodPost && sub == "covers":
			return d.handleCreateCover(ctx, in, clipID)
		case in.Method == http.MethodPost && sub == "extensions":
			return d.handleCreateExtension(ctx, in, clipID)
		case in.Method == http.MethodPost && sub == "full-song":
			return d.handleCreateFullSong(ctx, in, clipID)
		case in.Method == http.MethodPost && sub == "infill":
			return d.handleCreateInfill(ctx, in, clipID)
		case in.Method == http.MethodPost && sub == "mashups":
			return d.handleCreateMashup(ctx, in, clipID)
		case in.Method == http.MethodPost && sub == "vocals":
			return d.handleAddVocals(ctx, in, clipID)
		case in.Method == http.MethodPost && sub == "instrumental":
			return d.handleAddInstrumental(ctx, in, clipID)
		case in.Method == http.MethodPost && sub == "stems":
			return d.handleCreateStems(ctx, in, clipID)
		case in.Method == http.MethodGet && sub == "analysis":
			return d.handleGetAudioAnalysis(ctx, in, clipID)
		case in.Method == http.MethodGet && sub == "lyrics-alignment":
			return d.handleLyricsAlignment(ctx, in, clipID)
		case in.Method == http.MethodGet && sub == "waveform":
			return d.handleGetAudioWaveform(ctx, in, clipID)
		}
	}

	if isVoicePath(segs) {
		return d.forwardVoice(ctx, in, segs)
	}

	return v0DriverError(http.StatusNotImplemented, "not_implemented", fmt.Sprintf("oauth driver does not support %s %s", in.Method, in.Path)), nil
}

// FetchClipAudio implements biz.SunoClipMediaFetcher for encrypted v6 clips.
func (d *sunoOAuthDriver) FetchClipAudio(ctx context.Context, in biz.SunoUpstreamRequest, clipID, audioURL string) ([]byte, string, error) {
	ctx = withSunoAnonID(ctx, in.Account)
	audioURL = strings.TrimSpace(audioURL)
	if audioURL == "" {
		return nil, "", fmt.Errorf("%w: suno oauth fetch audio: empty audio url", biz.ErrSunoMediaInvalid)
	}
	mediaDoer, err := d.noRedirectDoerFor(in.ProxyChain)
	if err != nil {
		return nil, "", err
	}

	raw, err := d.getCiphertext(ctx, mediaDoer, audioURL)
	if err != nil {
		return nil, "", err
	}
	// If upstream served a plaintext audio file directly, no mango/rights needed.
	// Skip plaintext sniffing when the URL/encoding indicates encrypted .m4a
	// (m4a-opus) so random AES-CTR prefixes can never bypass decryption.
	if !isEncryptedSunoAudioURL(audioURL) {
		if ct, ok := detectAudioContentType(raw); ok {
			return raw, ct, nil
		}
	}

	doer, err := d.doerFor(in.ProxyChain)
	if err != nil {
		return nil, "", err
	}
	rights, err := d.fetchRights(ctx, doer, in.AccessToken, clipID)
	if err != nil {
		return nil, "", err
	}
	return decryptSunoPlayback(in.AccessToken, clipID, rights.Key, rights.IV, raw)
}

// FetchMedia implements biz.SunoClipMediaFetcher for plain media assets (such
// as cover art on Suno's CDN) using the Android OkHttp TLS fingerprint and proxy.
func (d *sunoOAuthDriver) FetchMedia(ctx context.Context, in biz.SunoUpstreamRequest, mediaURL string) ([]byte, string, error) {
	ctx = withSunoAnonID(ctx, in.Account)
	mediaURL = strings.TrimSpace(mediaURL)
	if mediaURL == "" {
		return nil, "", fmt.Errorf("%w: suno oauth fetch media: empty media url", biz.ErrSunoMediaInvalid)
	}
	mediaDoer, err := d.noRedirectDoerFor(in.ProxyChain)
	if err != nil {
		return nil, "", err
	}
	return d.getValidatedMedia(ctx, mediaDoer, mediaURL, sunoMaxCiphertextBytes, "media")
}

// --- Studio Generation & Captcha ---

type studioGenerateResponse struct {
	ID        string           `json:"id"`
	Clips     []studioClipInfo `json:"clips"`
	BatchSize int              `json:"batch_size,omitempty"`
}

type studioClipInfo struct {
	ID            string           `json:"id"`
	Status        string           `json:"status"`
	Title         string           `json:"title"`
	CreatedAt     string           `json:"created_at"`
	AudioURL      string           `json:"audio_url"`
	ImageURL      string           `json:"image_url"`
	ImageLargeURL string           `json:"image_large_url"`
	ModelName     string           `json:"model_name"`
	MajorModelVer string           `json:"major_model_version"`
	MediaURLs     []studioMediaURL `json:"media_urls"`
	Metadata      json.RawMessage  `json:"metadata"`
	// PreviewSeconds is set only on a sample Suno adds to a free account's
	// answer; see dropPreviewClips.
	PreviewSeconds json.RawMessage `json:"preview_seconds,omitempty"`
}

type studioMediaURL struct {
	URL         string `json:"url"`
	ContentType string `json:"content_type"`
	Delivery    string `json:"delivery"`
	Encoding    string `json:"encoding"`
}

type studioRights struct {
	Key string `json:"key"`
	IV  string `json:"iv"`
}

// resolveCaptcha runs Studio's preflight and solves a challenge when it asks
// for one. The preflight only says whether a challenge is expected: a
// submission can still be refused for want of a token, which postGenerate
// deals with.
func (d *sunoOAuthDriver) resolveCaptcha(ctx context.Context, doer sunoDoer, in biz.SunoUpstreamRequest) (token string, errResp *biz.SunoUpstreamResponse, err error) {
	var checkResp struct {
		Required       bool `json:"required"`
		CaptchaVersion int  `json:"captcha_version"`
	}
	status, _, doErr := d.doStudioJSON(ctx, doer, fhttp.MethodPost, "/api/c/check", in.AccessToken, map[string]string{"ctype": "generation"}, &checkResp)
	if doErr != nil || status < 200 || status >= 300 {
		// Follow Android APK behavior: proceed with submission if preflight fails.
		log.Warn("suno oauth captcha preflight failed, proceeding without token", "status", status, "err", doErr)
		return "", nil, nil
	}
	if !checkResp.Required {
		return "", nil, nil
	}
	return d.solveCaptcha(ctx, in, checkResp.CaptchaVersion)
}

// solveCaptcha solves the challenge Studio puts in front of a generation.
// Outbound proxy credentials are intentionally never forwarded to third-party
// captcha providers; solving runs proxyless by default.
func (d *sunoOAuthDriver) solveCaptcha(ctx context.Context, _ biz.SunoUpstreamRequest, captchaVersion int) (token string, errResp *biz.SunoUpstreamResponse, err error) {
	ch := biz.CaptchaChallenge{
		Kind:        biz.CaptchaKindHCaptcha,
		WebsiteURL:  sunoWebsiteURL,
		WebsiteKey:  sunoHCaptchaSiteKey,
		IsInvisible: true,
		UserAgent:   sunoAndroidUA,
	}

	if d.captcha == nil {
		return "", v0DriverError(http.StatusServiceUnavailable, "captcha_required", "Upstream requires CAPTCHA but captcha solver is not configured"), nil
	}
	biz.NotifyDriverStage(ctx, "captcha", fmt.Sprintf("Solving %s challenge", ch.Kind))
	sol, serr := d.captcha.Solve(ctx, ch)
	if serr != nil {
		if errors.Is(serr, biz.ErrCaptchaDisabled) {
			return "", v0DriverError(http.StatusServiceUnavailable, "captcha_required", "Upstream requires CAPTCHA but captcha solver is disabled"), nil
		}
		log.Warn("suno oauth captcha solve failed", "kind", ch.Kind, "captcha_version", captchaVersion, "err", serr)
		return "", v0DriverError(http.StatusServiceUnavailable, "captcha_solve_failed", "Failed to solve upstream CAPTCHA"), nil
	}
	return sol.Token, nil, nil
}

type v0ControlsRequest struct {
	Weirdness      *float64 `json:"weirdness"`
	StyleInfluence *float64 `json:"style_influence"`
	AudioInfluence *float64 `json:"audio_influence"`
	Variety        *int32   `json:"variety"`
}

func toAndroidControlSliders(c *v0ControlsRequest) *androidControlSliders {
	if c == nil || (c.Weirdness == nil && c.StyleInfluence == nil && c.AudioInfluence == nil && c.Variety == nil) {
		return nil
	}
	return &androidControlSliders{
		Weirdness:     c.Weirdness,
		StyleWeight:   c.StyleInfluence,
		AudioWeight:   c.AudioInfluence,
		AugCreativity: c.Variety,
	}
}

func normalizeVocalGender(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "m", "male":
		return "m"
	case "f", "female":
		return "f"
	default:
		return ""
	}
}

func (d *sunoOAuthDriver) handleCreateAudio(ctx context.Context, in biz.SunoUpstreamRequest) (*biz.SunoUpstreamResponse, error) {
	var req struct {
		Description   string             `json:"description"`
		Style         string             `json:"style"`
		NegativeStyle string             `json:"negative_style"`
		Lyrics        string             `json:"lyrics"`
		Title         string             `json:"title"`
		Model         string             `json:"model"`
		Instrumental  bool               `json:"instrumental"`
		VocalGender   string             `json:"vocal_gender"`
		MIDIUploadID  string             `json:"midi_upload_id"`
		MaxMode       bool               `json:"max_mode"`
		Duration      *int32             `json:"duration"`
		Controls      *v0ControlsRequest `json:"controls"`
	}
	if len(in.Body) > 0 {
		if err := json.Unmarshal(in.Body, &req); err != nil {
			return v0DriverError(http.StatusBadRequest, "invalid_request", "invalid JSON body"), nil
		}
	}

	doer, err := d.doerFor(in.ProxyChain)
	if err != nil {
		return nil, err
	}
	captchaToken, errResp, err := d.resolveCaptcha(ctx, doer, in)
	if err != nil || errResp != nil {
		return errResp, err
	}

	desc := strings.TrimSpace(req.Description)
	style := strings.TrimSpace(req.Style)
	lyrics := strings.TrimSpace(req.Lyrics)
	midiID := strings.TrimSpace(req.MIDIUploadID)
	isSimple := (desc != "" || midiID != "") && style == "" && lyrics == ""

	model := strings.TrimSpace(req.Model)
	if model == "" && midiID != "" {
		model = "v6-wild"
	}

	genReq := buildBaseAndroidGenerate(in, model, req.Title, req.NegativeStyle, req.Instrumental, captchaToken)
	genReq.Metadata.VocalGender = normalizeVocalGender(req.VocalGender)
	genReq.Metadata.ControlSliders = toAndroidControlSliders(req.Controls)
	genReq.UserUploadedMIDIID = midiID
	applyGenOptions(genReq, req.MaxMode, req.Duration)
	if isSimple {
		genReq.Metadata.CreateMode = "simple"
		genReq.Task = "agentic_thinking"
		genReq.GptDescriptionPrompt = desc
	} else {
		genReq.Metadata.CreateMode = "custom"
		genReq.Prompt = lyrics
		genReq.Tags = style
	}

	// A voice persona sings the lyrics: no cover or continuation clip is
	// involved, so those stay omitted. Custom mode with task "vox" is the
	// combination Suno's own client sends; simple mode keeps its task.
	if personaID := strings.TrimSpace(in.PersonaID); personaID != "" {
		if !isSimple {
			genReq.Task = "vox"
		}
		genReq.PersonaID = personaID
	}

	return d.submitGenerate(ctx, doer, in, genReq, false)
}

func (d *sunoOAuthDriver) handleCreateCover(ctx context.Context, in biz.SunoUpstreamRequest, clipID string) (*biz.SunoUpstreamResponse, error) {
	var req struct {
		Style         string             `json:"style"`
		NegativeStyle string             `json:"negative_style"`
		Lyrics        string             `json:"lyrics"`
		Title         string             `json:"title"`
		Model         string             `json:"model"`
		Instrumental  *bool              `json:"instrumental"`
		VocalGender   string             `json:"vocal_gender"`
		MaxMode       bool               `json:"max_mode"`
		Duration      *int32             `json:"duration"`
		Controls      *v0ControlsRequest `json:"controls"`
	}
	if len(in.Body) > 0 {
		if err := json.Unmarshal(in.Body, &req); err != nil {
			return v0DriverError(http.StatusBadRequest, "invalid_request", "invalid JSON body"), nil
		}
	}

	doer, err := d.doerFor(in.ProxyChain)
	if err != nil {
		return nil, err
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		if srcClip, ferr := d.fetchStudioClip(ctx, doer, in.AccessToken, clipID); ferr == nil && srcClip != nil {
			title = strings.TrimSpace(srcClip.Title)
		}
	}
	captchaToken, errResp, err := d.resolveCaptcha(ctx, doer, in)
	if err != nil || errResp != nil {
		return errResp, err
	}

	personaID := strings.TrimSpace(in.PersonaID)
	instrumental := false
	if personaID == "" {
		if req.Instrumental != nil {
			instrumental = *req.Instrumental
		} else {
			instrumental = strings.TrimSpace(req.Lyrics) == ""
		}
	}
	genReq := buildBaseAndroidGenerate(in, req.Model, title, req.NegativeStyle, instrumental, captchaToken)
	genReq.Metadata.CreateMode = "custom"
	if !instrumental && personaID == "" {
		genReq.Metadata.VocalGender = normalizeVocalGender(req.VocalGender)
	}
	genReq.IsRemix = true
	genReq.CoverClipID = strings.TrimSpace(clipID)
	genReq.PersonaID = personaID
	if genReq.PersonaID != "" {
		genReq.Task = "vox_cover"
	} else {
		genReq.Task = "cover"
	}
	genReq.Prompt = strings.TrimSpace(req.Lyrics)
	genReq.Tags = strings.TrimSpace(req.Style)
	genReq.Metadata.ControlSliders = toAndroidControlSliders(req.Controls)
	applyGenOptions(genReq, req.MaxMode, req.Duration)
	return d.submitGenerate(ctx, doer, in, genReq, false)
}

func (d *sunoOAuthDriver) handleCreateExtension(ctx context.Context, in biz.SunoUpstreamRequest, clipID string) (*biz.SunoUpstreamResponse, error) {
	var req struct {
		ContinueAt    *float64           `json:"continue_at"`
		Style         string             `json:"style"`
		NegativeStyle string             `json:"negative_style"`
		Lyrics        string             `json:"lyrics"`
		Title         string             `json:"title"`
		Model         string             `json:"model"`
		Instrumental  bool               `json:"instrumental"`
		VocalGender   string             `json:"vocal_gender"`
		MaxMode       bool               `json:"max_mode"`
		Duration      *int32             `json:"duration"`
		Controls      *v0ControlsRequest `json:"controls"`
	}
	if len(in.Body) > 0 {
		if err := json.Unmarshal(in.Body, &req); err != nil {
			return v0DriverError(http.StatusBadRequest, "invalid_request", "invalid JSON body"), nil
		}
	}

	doer, err := d.doerFor(in.ProxyChain)
	if err != nil {
		return nil, err
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		if srcClip, ferr := d.fetchStudioClip(ctx, doer, in.AccessToken, clipID); ferr == nil && srcClip != nil {
			title = strings.TrimSpace(srcClip.Title)
		}
	}
	captchaToken, errResp, err := d.resolveCaptcha(ctx, doer, in)
	if err != nil || errResp != nil {
		return errResp, err
	}

	personaID := strings.TrimSpace(in.PersonaID)
	instrumental := req.Instrumental && personaID == ""
	genReq := buildBaseAndroidGenerate(in, req.Model, title, req.NegativeStyle, instrumental, captchaToken)
	genReq.Metadata.CreateMode = "custom"
	if !instrumental && personaID == "" {
		genReq.Metadata.VocalGender = normalizeVocalGender(req.VocalGender)
	}
	genReq.ContinueClipID = strings.TrimSpace(clipID)
	genReq.ContinueAt = req.ContinueAt
	// Studio refuses a continuation that names no task ("Inconsistent task
	// and generation params"); its own clips carry task "extend", or
	// "vox_extend" when singing with a voice persona.
	genReq.PersonaID = personaID
	if genReq.PersonaID != "" {
		genReq.Task = "vox_extend"
	} else {
		genReq.Task = "extend"
	}
	genReq.Prompt = strings.TrimSpace(req.Lyrics)
	genReq.Tags = strings.TrimSpace(req.Style)
	genReq.Metadata.ControlSliders = toAndroidControlSliders(req.Controls)
	applyGenOptions(genReq, req.MaxMode, req.Duration)
	return d.submitGenerate(ctx, doer, in, genReq, false)
}

func (d *sunoOAuthDriver) handleCreateFullSong(ctx context.Context, in biz.SunoUpstreamRequest, clipID string) (*biz.SunoUpstreamResponse, error) {
	var req struct {
		IsInfill *bool `json:"is_infill"`
	}
	if len(in.Body) > 0 {
		_ = json.Unmarshal(in.Body, &req)
	}
	doer, err := d.doerFor(in.ProxyChain)
	if err != nil {
		return nil, err
	}
	studioBody := map[string]any{
		"clip_id": clipID,
	}
	if req.IsInfill != nil && *req.IsInfill {
		studioBody["is_infill"] = true
		studioBody["project_id"] = nil
	}
	if !d.hasSubmitPostBudget(ctx) {
		return submitBudgetExhaustedResponse(), nil
	}
	var out studioClipInfo
	status, raw, wrote, err := d.doStudioJSONTraced(ctx, doer, fhttp.MethodPost, "/api/generate/concat/v2/", in.AccessToken, studioBody, &out)
	if err != nil {
		if wrote || (status >= 200 && status < 300) {
			log.Error("suno studio full-song submission failed after request was written", "status", status, "wrote", wrote, "err", err)
			return submitUnknownResponse("Suno submission may have been accepted before the connection or deadline ended"), nil
		}
		return nil, err
	}
	if status < 200 || status >= 300 {
		return passthroughStudioError(status, raw), nil
	}
	id := strings.TrimSpace(out.ID)
	if id == "" {
		var env studioGenerateResponse
		if json.Unmarshal(raw, &env) == nil && len(env.Clips) > 0 {
			out = env.Clips[0]
			id = strings.TrimSpace(out.ID)
		}
	}
	payload := map[string]any{
		"id":         id,
		"status":     normalizeStudioClipStatus(out.Status),
		"created_at": out.CreatedAt,
	}
	if t := strings.TrimSpace(out.Title); t != "" {
		payload["title"] = t
	}
	return v0JSONResponse(http.StatusOK, payload), nil
}

func (d *sunoOAuthDriver) handleCreateInfill(ctx context.Context, in biz.SunoUpstreamRequest, clipID string) (*biz.SunoUpstreamResponse, error) {
	var req struct {
		StartS        float64            `json:"start_s"`
		EndS          float64            `json:"end_s"`
		Lyrics        string             `json:"lyrics"`
		FullLyrics    string             `json:"full_lyrics"`
		Style         string             `json:"style"`
		NegativeStyle string             `json:"negative_style"`
		Title         string             `json:"title"`
		Model         string             `json:"model"`
		MaxMode       bool               `json:"max_mode"`
		VocalGender   string             `json:"vocal_gender"`
		Controls      *v0ControlsRequest `json:"controls"`
		LyricsUpdated *bool              `json:"lyrics_updated"`
		ContextStartS *float64           `json:"context_start_s"`
		ContextEndS   *float64           `json:"context_end_s"`
	}
	if err := json.Unmarshal(in.Body, &req); err != nil {
		return v0DriverError(http.StatusBadRequest, "invalid_request", "invalid JSON body"), nil
	}
	startS, origEndS, rangeErr := validateInfillBounds(req.StartS, req.EndS)
	if rangeErr != nil {
		return v0DriverError(http.StatusBadRequest, "invalid_request", rangeErr.Error()), nil
	}
	doer, err := d.doerFor(in.ProxyChain)
	if err != nil {
		return nil, err
	}

	// Fetch source clip metadata so callers can omit title/style/full_lyrics,
	// so concat clips skip duplicate alignment augmentation, and so the prompt
	// matches the ±30s infill window.
	var srcClip *studioClipInfo
	if c, ferr := d.fetchStudioClip(ctx, doer, in.AccessToken, clipID); ferr == nil && c != nil {
		srcClip = c
	}

	title := strings.TrimSpace(req.Title)
	tags := strings.TrimSpace(req.Style)
	fullLyrics := strings.TrimSpace(req.FullLyrics)
	srcPrompt := ""
	srcDuration := 0.0
	enableAugmentation := true
	if srcClip != nil {
		p, t, dSec := parseStudioClipMeta(srcClip.Metadata)
		srcPrompt = p
		srcDuration = dSec
		enableAugmentation = !isConcatStudioClip(srcClip.Metadata)
		if title == "" {
			title = strings.TrimSpace(srcClip.Title)
		}
		if tags == "" {
			tags = t
		}
		if fullLyrics == "" {
			fullLyrics = srcPrompt
		}
	}

	words := d.fetchAlignedWordsV3(ctx, doer, in.AccessToken, clipID, srcPrompt, enableAugmentation)
	hasAligned := len(words) > 0

	// Locate the replaced word span on the caller's requested [startS, origEndS],
	// then extend endS rightward to the next timed lyric word's start_s so
	// sustained vocal tails past forced-alignment end_s do not leak after the cut.
	var span infillWordSpan
	endS := origEndS
	if hasAligned {
		span = locateInfillWordSpan(words, startS, origEndS, req.Lyrics)
		endS = extendInfillEndToNextWord(words, span, startS, origEndS, srcDuration)
	}
	if minErr := validateInfillMinDuration(startS, endS); minErr != nil {
		return v0DriverError(http.StatusBadRequest, "invalid_request", minErr.Error()), nil
	}

	ctxStart := startS - 30
	if ctxStart < 0 {
		ctxStart = 0
	}
	if req.ContextStartS != nil && *req.ContextStartS >= 0 && *req.ContextStartS <= startS {
		ctxStart = *req.ContextStartS
	}
	ctxEnd := endS + 30
	if srcDuration > 0 && ctxEnd > srcDuration {
		ctxEnd = srcDuration
	}
	if ctxEnd < endS {
		ctxEnd = endS
	}
	if req.ContextEndS != nil && *req.ContextEndS > endS {
		ctxEnd = *req.ContextEndS
	}
	ctxStart = roundSunoSeconds(ctxStart)
	ctxEnd = roundSunoSeconds(ctxEnd)
	dur := roundSunoSeconds(endS - startS)

	// Slice the ±30s context window using aligned word timestamps and splice
	// replacement lyrics directly into the requested [startS, origEndS] span.
	contextPrompt := fullLyrics
	continuedPrompt := fullLyrics
	infillLyrics := strings.TrimSpace(req.Lyrics)
	origSection := ""
	if hasAligned {
		res := buildInfillPromptsForSpan(words, span, ctxStart, ctxEnd, req.Lyrics, req.FullLyrics)
		origSection = res.OrigSection
		if res.ContextPrompt != "" {
			contextPrompt = res.ContextPrompt
		}
		if strings.TrimSpace(req.FullLyrics) == "" && res.FullPrompt != "" {
			continuedPrompt = res.FullPrompt
		}
		if infillLyrics == "" {
			infillLyrics = res.OrigSection
		}
	}
	if continuedPrompt == "" {
		continuedPrompt = srcPrompt
	}
	if contextPrompt == "" {
		contextPrompt = continuedPrompt
	}

	lyricsUpdated := false
	if req.LyricsUpdated != nil {
		lyricsUpdated = *req.LyricsUpdated
	} else if strings.TrimSpace(req.Lyrics) != "" {
		lyricsUpdated = origSection == "" || strings.TrimSpace(req.Lyrics) != strings.TrimSpace(origSection)
	} else if strings.TrimSpace(req.FullLyrics) != "" && strings.TrimSpace(req.FullLyrics) != srcPrompt {
		lyricsUpdated = true
	}

	captchaToken, errResp, err := d.resolveCaptcha(ctx, doer, in)
	if err != nil || errResp != nil {
		return errResp, err
	}

	genReq := buildBaseAndroidGenerate(in, req.Model, title, req.NegativeStyle, false, captchaToken)
	genReq.Metadata.VocalGender = normalizeVocalGender(req.VocalGender)
	genReq.Metadata.ControlSliders = toAndroidControlSliders(req.Controls)
	applyGenOptions(genReq, req.MaxMode, nil)
	genReq.Metadata.InfillLyrics = &infillLyrics
	genReq.Metadata.LyricsUpdated = &lyricsUpdated
	genReq.Task = "infill"
	genReq.Tags = tags
	genReq.Prompt = contextPrompt
	genReq.ContinueClipID = strings.TrimSpace(clipID)
	genReq.ContinuedAlignedPrompt = &continuedPrompt
	genReq.InfillStartS = &startS
	genReq.InfillEndS = &endS
	genReq.InfillDurS = &dur
	genReq.InfillContextStartS = &ctxStart
	genReq.InfillContextEndS = &ctxEnd
	genReq.IsRemix = true
	return d.submitGenerate(ctx, doer, in, genReq, false)
}

func (d *sunoOAuthDriver) handleAddVocals(ctx context.Context, in biz.SunoUpstreamRequest, clipID string) (*biz.SunoUpstreamResponse, error) {
	var req struct {
		Lyrics        string             `json:"lyrics"`
		Style         string             `json:"style"`
		NegativeStyle string             `json:"negative_style"`
		Title         string             `json:"title"`
		Model         string             `json:"model"`
		VocalGender   string             `json:"vocal_gender"`
		Controls      *v0ControlsRequest `json:"controls"`
		StartS        *float64           `json:"start_s"`
		EndS          *float64           `json:"end_s"`
	}
	if len(in.Body) > 0 {
		if err := json.Unmarshal(in.Body, &req); err != nil {
			return v0DriverError(http.StatusBadRequest, "invalid_request", "invalid JSON body"), nil
		}
	}
	doer, err := d.doerFor(in.ProxyChain)
	if err != nil {
		return nil, err
	}
	captchaToken, errResp, err := d.resolveCaptcha(ctx, doer, in)
	if err != nil || errResp != nil {
		return errResp, err
	}

	genReq := buildBaseAndroidGenerate(in, req.Model, req.Title, req.NegativeStyle, false, captchaToken)
	genReq.Metadata.CreateMode = "custom"
	genReq.Metadata.VocalGender = normalizeVocalGender(req.VocalGender)
	genReq.Metadata.ControlSliders = toAndroidControlSliders(req.Controls)
	genReq.Task = "overpainting"
	genReq.OverpaintingClipID = strings.TrimSpace(clipID)
	genReq.OverpaintingStartS = req.StartS
	genReq.OverpaintingEndS = req.EndS
	genReq.IsRemix = true
	genReq.Prompt = strings.TrimSpace(req.Lyrics)
	genReq.Tags = strings.TrimSpace(req.Style)
	return d.submitGenerate(ctx, doer, in, genReq, false)
}

func (d *sunoOAuthDriver) handleAddInstrumental(ctx context.Context, in biz.SunoUpstreamRequest, clipID string) (*biz.SunoUpstreamResponse, error) {
	var req struct {
		Style         string             `json:"style"`
		NegativeStyle string             `json:"negative_style"`
		Title         string             `json:"title"`
		Model         string             `json:"model"`
		Lyrics        string             `json:"lyrics"`
		VocalGender   string             `json:"vocal_gender"`
		Controls      *v0ControlsRequest `json:"controls"`
		StartS        *float64           `json:"start_s"`
		EndS          *float64           `json:"end_s"`
	}
	if len(in.Body) > 0 {
		if err := json.Unmarshal(in.Body, &req); err != nil {
			return v0DriverError(http.StatusBadRequest, "invalid_request", "invalid JSON body"), nil
		}
	}
	doer, err := d.doerFor(in.ProxyChain)
	if err != nil {
		return nil, err
	}
	captchaToken, errResp, err := d.resolveCaptcha(ctx, doer, in)
	if err != nil || errResp != nil {
		return errResp, err
	}

	genReq := buildBaseAndroidGenerate(in, req.Model, req.Title, req.NegativeStyle, false, captchaToken)
	genReq.Metadata.CreateMode = "custom"
	genReq.Metadata.VocalGender = normalizeVocalGender(req.VocalGender)
	genReq.Metadata.ControlSliders = toAndroidControlSliders(req.Controls)
	genReq.Task = "underpainting"
	genReq.UnderpaintingClipID = strings.TrimSpace(clipID)
	genReq.UnderpaintingStartS = req.StartS
	genReq.UnderpaintingEndS = req.EndS
	genReq.IsRemix = true
	genReq.Prompt = strings.TrimSpace(req.Lyrics)
	genReq.Tags = strings.TrimSpace(req.Style)
	return d.submitGenerate(ctx, doer, in, genReq, false)
}

func (d *sunoOAuthDriver) fetchAlignedWordsV3(ctx context.Context, doer sunoDoer, token, clipID, fallbackLyrics string, enableAugmentation bool) []studioAlignedWord {
	v3Path := "/api/gen/" + url.PathEscape(clipID) + "/aligned_lyrics/v3"
	var resp struct {
		State     string              `json:"state"`
		Alignment []studioAlignedWord `json:"alignment"`
	}
	status, _, err := d.doStudioJSON(ctx, doer, fhttp.MethodGet, v3Path, token, nil, &resp)
	if err == nil && status >= 200 && status < 300 && len(resp.Alignment) > 0 {
		return resp.Alignment
	}
	if strings.TrimSpace(fallbackLyrics) == "" {
		return nil
	}
	resp.Alignment = nil
	resp.State = ""
	status, _, err = d.doStudioJSON(ctx, doer, fhttp.MethodPost, v3Path, token, map[string]any{
		"lyrics":              fallbackLyrics,
		"enable_augmentation": enableAugmentation,
	}, &resp)
	if err == nil && status >= 200 && status < 300 && len(resp.Alignment) > 0 {
		return resp.Alignment
	}
	// If POST started async alignment, poll briefly so infill can slice aligned lyrics cleanly.
	for i := 0; i < 4 && err == nil && status >= 200 && status < 300; i++ {
		switch strings.ToLower(strings.TrimSpace(resp.State)) {
		case "processing", "queued", "pending", "submitted":
		default:
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(time.Second):
		}
		resp.Alignment = nil
		resp.State = ""
		status, _, err = d.doStudioJSON(ctx, doer, fhttp.MethodGet, v3Path, token, nil, &resp)
		if err == nil && status >= 200 && status < 300 && len(resp.Alignment) > 0 {
			return resp.Alignment
		}
	}
	return nil
}

func (d *sunoOAuthDriver) handleCreateMashup(ctx context.Context, in biz.SunoUpstreamRequest, clipID string) (*biz.SunoUpstreamResponse, error) {
	var req struct {
		AdditionalAudioID string             `json:"additional_audio_id"`
		Style             string             `json:"style"`
		NegativeStyle     string             `json:"negative_style"`
		Lyrics            string             `json:"lyrics"`
		Title             string             `json:"title"`
		Model             string             `json:"model"`
		Instrumental      *bool              `json:"instrumental"`
		VocalGender       string             `json:"vocal_gender"`
		MaxMode           bool               `json:"max_mode"`
		Duration          *int32             `json:"duration"`
		Controls          *v0ControlsRequest `json:"controls"`
	}
	if len(in.Body) > 0 {
		if err := json.Unmarshal(in.Body, &req); err != nil {
			return v0DriverError(http.StatusBadRequest, "invalid_request", "invalid JSON body"), nil
		}
	}

	doer, err := d.doerFor(in.ProxyChain)
	if err != nil {
		return nil, err
	}
	captchaToken, errResp, err := d.resolveCaptcha(ctx, doer, in)
	if err != nil || errResp != nil {
		return errResp, err
	}

	instrumental := strings.TrimSpace(req.Lyrics) == ""
	if req.Instrumental != nil {
		instrumental = *req.Instrumental
	}
	genReq := buildBaseAndroidGenerate(in, req.Model, req.Title, req.NegativeStyle, instrumental, captchaToken)
	genReq.Metadata.CreateMode = "custom"
	if !instrumental {
		genReq.Metadata.VocalGender = normalizeVocalGender(req.VocalGender)
	}
	genReq.Metadata.ControlSliders = toAndroidControlSliders(req.Controls)
	genReq.IsRemix = true
	// Studio names a mashup "mashup_condition"; "mashup" is not one of its
	// tasks, and a submission naming it is refused.
	genReq.Task = "mashup_condition"
	genReq.MashupClipIDs = []string{strings.TrimSpace(clipID), strings.TrimSpace(req.AdditionalAudioID)}
	genReq.Prompt = strings.TrimSpace(req.Lyrics)
	genReq.Tags = strings.TrimSpace(req.Style)
	applyGenOptions(genReq, req.MaxMode, req.Duration)
	return d.submitGenerate(ctx, doer, in, genReq, false)
}

func (d *sunoOAuthDriver) handleCreateSounds(ctx context.Context, in biz.SunoUpstreamRequest) (*biz.SunoUpstreamResponse, error) {
	var req struct {
		Description string `json:"description"`
		Title       string `json:"title"`
		Key         string `json:"key"`
		Tempo       int32  `json:"tempo"`
		Loop        bool   `json:"loop"`
	}
	if len(in.Body) > 0 {
		if err := json.Unmarshal(in.Body, &req); err != nil {
			return v0DriverError(http.StatusBadRequest, "invalid_request", "invalid JSON body"), nil
		}
	}

	doer, err := d.doerFor(in.ProxyChain)
	if err != nil {
		return nil, err
	}
	captchaToken, errResp, err := d.resolveCaptcha(ctx, doer, in)
	if err != nil || errResp != nil {
		return errResp, err
	}

	desc := strings.TrimSpace(req.Description)
	if req.Loop {
		desc += ", seamless loop"
	}
	if req.Tempo > 0 {
		desc += fmt.Sprintf(", %d bpm", req.Tempo)
	}
	if k := strings.TrimSpace(req.Key); k != "" {
		desc += ", key of " + k
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = strings.TrimSpace(req.Description)
	}
	genReq := buildBaseAndroidGenerate(in, "", title, "", true, captchaToken)
	// Studio's "sound" task routes to chirp-sfx (2 credits for 2 clips, SOUND
	// badge) and ignores mv; pin the base MV directly so account v6 -> X
	// model_mapping rules do not rewrite it.
	genReq.MV = biz.StudioModelV6
	genReq.Metadata.CreateMode = "simple"
	genReq.Task = "sound"
	genReq.GptDescriptionPrompt = desc
	return d.submitGenerate(ctx, doer, in, genReq, true)
}

func (d *sunoOAuthDriver) handleCreateSpeech(ctx context.Context, in biz.SunoUpstreamRequest) (*biz.SunoUpstreamResponse, error) {
	var req struct {
		Script        string             `json:"script"`
		Prompt        string             `json:"prompt"`
		Style         string             `json:"style"`
		NegativeStyle string             `json:"negative_style"`
		Title         string             `json:"title"`
		BackingMusic  *bool              `json:"backing_music"`
		VocalGender   string             `json:"vocal_gender"`
		Duration      *int32             `json:"duration"`
		Controls      *v0ControlsRequest `json:"controls"`
	}
	if len(in.Body) > 0 {
		if err := json.Unmarshal(in.Body, &req); err != nil {
			return v0DriverError(http.StatusBadRequest, "invalid_request", "invalid JSON body"), nil
		}
	}

	doer, err := d.doerFor(in.ProxyChain)
	if err != nil {
		return nil, err
	}
	captchaToken, errResp, err := d.resolveCaptcha(ctx, doer, in)
	if err != nil || errResp != nil {
		return errResp, err
	}

	genReq := buildBaseAndroidGenerate(in, "v6-mini", req.Title, req.NegativeStyle, false, captchaToken)
	genReq.Metadata.IsSpeech = true
	genReq.Metadata.BackingMusic = req.BackingMusic
	genReq.Metadata.VocalGender = normalizeVocalGender(req.VocalGender)
	genReq.Metadata.ControlSliders = toAndroidControlSliders(req.Controls)
	isSimple := strings.TrimSpace(req.Script) == ""
	if !isSimple {
		genReq.Metadata.CreateMode = "custom"
		genReq.Prompt = strings.TrimSpace(req.Script)
		style := strings.TrimSpace(req.Style)
		if style == "" {
			style = "spoken word"
		}
		genReq.Tags = style
	} else {
		genReq.Metadata.CreateMode = "simple"
		genReq.Task = "agentic_thinking"
		genReq.GptDescriptionPrompt = strings.TrimSpace(req.Prompt)
	}
	if personaID := strings.TrimSpace(in.PersonaID); personaID != "" {
		if !isSimple {
			genReq.Task = "vox"
		}
		genReq.PersonaID = personaID
	}
	applyGenOptions(genReq, false, req.Duration)
	return d.submitGenerate(ctx, doer, in, genReq, false)
}

// postGenerate submits to /api/generate/v2/. The preflight only says whether
// a challenge is expected: Studio can still refuse a tokenless submission
// with 422 token_validation_failed (seen 2026-11-26), and then the challenge
// is solved and the submission made once more. When solving is unavailable or
// fails (or Studio rejects the solved token), a 503 captcha error is returned
// so the gateway classifies it accurately instead of as a 422 client error.
//
// usedToken is the access token the last submission went out with, which a
// read-back of the answer starts from. A 2xx whose body could not be read or
// decoded is answered as 502 submit_unknown: Suno took the generation (and
// its credits), so it is neither a network fault nor the account's.
func (d *sunoOAuthDriver) postGenerate(ctx context.Context, doer sunoDoer, in biz.SunoUpstreamRequest, genReq *androidGenParams, out any) (status int, raw []byte, usedToken string, err error) {
	if genReq.Token != "" {
		// The preflight's challenge was solved, which may have outlasted
		// the token the request came with.
		in.AccessToken = freshAccessToken(ctx, in)
	}
	if !d.hasSubmitPostBudget(ctx) {
		exhausted := submitBudgetExhaustedResponse()
		return exhausted.StatusCode, exhausted.Body, in.AccessToken, nil
	}
	status, raw, err = d.submitGenerateOnce(ctx, doer, in.AccessToken, genReq, out)
	if err != nil || status != http.StatusUnprocessableEntity || !studioErrorIs(raw, "token_validation_failed") {
		return status, raw, in.AccessToken, err
	}
	if genReq.Token != "" {
		// Studio refused a solved challenge: the solver's fault, not the
		// prompt's, and not something a 422 should say.
		status, raw, err = captchaRejected()
		return status, raw, in.AccessToken, err
	}
	log.Warn("suno studio refused a generation for want of a captcha token; solving one and submitting again")
	token, errResp, serr := d.solveCaptcha(ctx, in, 0)
	if serr != nil {
		return 0, nil, in.AccessToken, serr
	}
	if errResp != nil {
		log.Warn("suno oauth captcha could not be solved for a refused generation", "status", errResp.StatusCode)
		return errResp.StatusCode, errResp.Body, in.AccessToken, nil
	}
	genReq.Token = token
	in.AccessToken = freshAccessToken(ctx, in)
	if !d.hasSubmitPostBudget(ctx) {
		exhausted := submitBudgetExhaustedResponse()
		return exhausted.StatusCode, exhausted.Body, in.AccessToken, nil
	}
	status, raw, err = d.submitGenerateOnce(ctx, doer, in.AccessToken, genReq, out)
	if err == nil && status == http.StatusUnprocessableEntity && studioErrorIs(raw, "token_validation_failed") {
		status, raw, err = captchaRejected()
	}
	return status, raw, in.AccessToken, err
}

// submitGenerateOnce makes one POST to /api/generate/v2/. Any failure after
// request bytes were written to the wire (including a context deadline or
// dropped connection while waiting for headers) or a 2xx whose body could not
// be read or decoded becomes 502 submit_unknown.
func (d *sunoOAuthDriver) submitGenerateOnce(ctx context.Context, doer sunoDoer, token string, genReq *androidGenParams, out any) (int, []byte, error) {
	status, raw, wrote, err := d.doStudioJSONTraced(ctx, doer, fhttp.MethodPost, "/api/generate/v2/", token, genReq, out)
	if err != nil {
		// If Suno already returned definitive rejection headers (e.g. 429/5xx)
		// and only the response body was truncated, preserve the rejection status
		// (and any parsed Retry-After header) instead of mislabeling submit_unknown.
		if status >= 400 {
			log.Warn("suno studio generation returned rejection status with unreadable body", "status", status, "err", err)
			fallback := fmt.Appendf(nil, `{"detail":"upstream HTTP %d"}`, status)
			return status, fallback, nil
		}
		if wrote || (status >= 200 && status < 300) {
			log.Error("suno studio generation failed after request was written or accepted", "status", status, "wrote", wrote, "err", err)
			unknown := submitUnknownResponse("Suno submission may have been accepted before the connection or deadline ended")
			return unknown.StatusCode, unknown.Body, nil
		}
	}
	return status, raw, err
}

func (d *sunoOAuthDriver) submitPostBudget() time.Duration {
	if d != nil && d.minSubmitPostBudget > 0 {
		return d.minSubmitPostBudget
	}
	return minSunoSubmitPostBudget
}

func (d *sunoOAuthDriver) hasSubmitPostBudget(ctx context.Context) bool {
	deadline, ok := ctx.Deadline()
	if !ok {
		return true
	}
	return time.Until(deadline) >= d.submitPostBudget()
}

func submitBudgetExhaustedResponse() *biz.SunoUpstreamResponse {
	return v0DriverError(http.StatusServiceUnavailable, "submit_budget_exhausted", "Insufficient time remaining in attempt budget to submit generation safely")
}

// submitUnknownResponse answers a generation Suno accepted, and charged for,
// but whose answer gives the gateway nothing to track.
func submitUnknownResponse(msg string) *biz.SunoUpstreamResponse {
	return v0DriverError(http.StatusBadGateway, biz.SunoCodeSubmitUnknown, msg)
}

func captchaRejected() (int, []byte, error) {
	failResp := v0DriverError(http.StatusServiceUnavailable, "captcha_solve_failed", "Upstream rejected solved CAPTCHA token")
	return failResp.StatusCode, failResp.Body, nil
}

// freshAccessToken reads the account's token again after a wait, keeping the
// one the request came with when that cannot be done.
func freshAccessToken(ctx context.Context, in biz.SunoUpstreamRequest) string {
	if in.FreshToken == nil {
		return in.AccessToken
	}
	tok, err := in.FreshToken(ctx)
	if err != nil || tok == "" {
		log.Warn("suno oauth could not refresh the access token; reusing previous token", "err", err)
		return in.AccessToken
	}
	return tok
}

// studioErrorIs says whether a Studio error body names the error type.
func studioErrorIs(raw []byte, errorType string) bool {
	var parsed struct {
		ErrorType string `json:"error_type"`
	}
	return json.Unmarshal(raw, &parsed) == nil && strings.TrimSpace(parsed.ErrorType) == errorType
}

func (d *sunoOAuthDriver) submitGenerate(ctx context.Context, doer sunoDoer, in biz.SunoUpstreamRequest, genReq *androidGenParams, includeClipIDs bool) (*biz.SunoUpstreamResponse, error) {
	biz.NotifyDriverStage(ctx, "submitting", "Submitting generation request to Suno Studio")
	var out studioGenerateResponse
	status, raw, usedToken, err := d.postGenerate(ctx, doer, in, genReq, &out)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return passthroughStudioError(status, raw), nil
	}
	if len(out.Clips) == 0 {
		return submitUnknownResponse("Suno accepted the generation but returned no clips"), nil
	}
	in.AccessToken = usedToken
	clips, ok := d.leaveOutPreviews(ctx, doer, in, out, genReq.MV)
	if !ok {
		return v0DriverError(http.StatusBadGateway, biz.SunoCodePreviewUnresolved,
			"Suno answered with more clips than were asked for and the gateway could not tell its samples apart"), nil
	}

	clipIDs := make([]string, 0, len(clips))
	clipItems := make([]map[string]any, 0, len(clips))
	var primary studioClipInfo
	for _, c := range clips {
		if id := strings.TrimSpace(c.ID); id != "" {
			if len(clipIDs) == 0 {
				primary = c
			}
			clipIDs = append(clipIDs, id)
			item := map[string]any{
				"id":     id,
				"status": normalizeStudioClipStatus(c.Status),
			}
			if t := strings.TrimSpace(c.Title); t != "" {
				item["title"] = t
			}
			clipItems = append(clipItems, item)
		}
	}
	if len(clipIDs) == 0 {
		return submitUnknownResponse("Suno accepted the generation but returned no clip IDs"), nil
	}
	payload := map[string]any{
		"id":         primary.ID,
		"status":     normalizeStudioClipStatus(primary.Status),
		"created_at": primary.CreatedAt,
	}
	if t := strings.TrimSpace(primary.Title); t != "" {
		payload["title"] = t
	}
	if includeClipIDs || len(clipIDs) > 1 {
		payload["clip_ids"] = clipIDs
	}
	if len(clipItems) > 0 {
		payload["clips"] = clipItems
	}
	return v0JSONResponse(http.StatusOK, payload), nil
}

// --- Feed / Lyrics Alignment / Stems ---

func parseStudioClipMeta(raw json.RawMessage) (prompt, tags string, duration float64) {
	if len(raw) == 0 {
		return "", "", 0
	}
	var m struct {
		Prompt   string  `json:"prompt"`
		Tags     string  `json:"tags"`
		Duration float64 `json:"duration"`
	}
	if json.Unmarshal(raw, &m) != nil {
		return "", "", 0
	}
	return strings.TrimSpace(m.Prompt), strings.TrimSpace(m.Tags), m.Duration
}

// isConcatStudioClip reports whether a clip was produced by /api/generate/concat/v2/
// (metadata.type == "concat" or non-empty concat_history) so aligned_lyrics/v3
// avoids running duplicate augmentation on already-concatenated audio.
func isConcatStudioClip(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var m struct {
		Type          string            `json:"type"`
		ConcatHistory []json.RawMessage `json:"concat_history"`
	}
	if json.Unmarshal(raw, &m) != nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(m.Type), "concat") || len(m.ConcatHistory) > 0
}

func (d *sunoOAuthDriver) fetchStudioClip(ctx context.Context, doer sunoDoer, token, clipID string) (*studioClipInfo, error) {
	body := map[string]any{
		"filters": map[string]any{
			"ids": map[string]any{
				"presence": "True",
				"clipIds":  []string{clipID},
			},
		},
		"limit": 1,
	}
	var feed struct {
		Clips []studioClipInfo `json:"clips"`
	}
	status, raw, err := d.doStudioJSON(ctx, doer, fhttp.MethodPost, "/api/feed/v3", token, body, &feed)
	if err != nil {
		return nil, err
	}
	if status == http.StatusNotFound {
		return nil, nil
	}
	if status < 200 || status >= 300 {
		return nil, studioUpstreamError(status, raw)
	}
	if len(feed.Clips) == 0 {
		return nil, nil
	}
	return &feed.Clips[0], nil
}

func (d *sunoOAuthDriver) handleGetAudio(ctx context.Context, in biz.SunoUpstreamRequest, clipID string) (*biz.SunoUpstreamResponse, error) {
	doer, err := d.doerFor(in.ProxyChain)
	if err != nil {
		return nil, err
	}
	body := map[string]any{
		"filters": map[string]any{
			"ids": map[string]any{
				"presence": "True",
				"clipIds":  []string{clipID},
			},
		},
		"limit": 1,
	}
	var feed struct {
		Clips []studioClipInfo `json:"clips"`
	}
	status, raw, err := d.doStudioJSON(ctx, doer, fhttp.MethodPost, "/api/feed/v3", in.AccessToken, body, &feed)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return passthroughStudioError(status, raw), nil
	}
	if len(feed.Clips) == 0 {
		return v0DriverError(http.StatusNotFound, "not_found", "Audio clip not found"), nil
	}
	return v0JSONResponse(http.StatusOK, studioClipToV0Map(feed.Clips[0])), nil
}

func (d *sunoOAuthDriver) handleLyricsAlignment(ctx context.Context, in biz.SunoUpstreamRequest, clipID string) (*biz.SunoUpstreamResponse, error) {
	doer, err := d.doerFor(in.ProxyChain)
	if err != nil {
		return nil, err
	}
	var aligned struct {
		State        string           `json:"state"`
		Alignment    []map[string]any `json:"alignment"`
		AlignedWords []map[string]any `json:"aligned_words"`
	}
	v3Path := "/api/gen/" + url.PathEscape(clipID) + "/aligned_lyrics/v3"
	status, raw, err := d.doStudioJSON(ctx, doer, fhttp.MethodGet, v3Path, in.AccessToken, nil, &aligned)
	if err != nil {
		return nil, err
	}
	// If alignment has not been triggered yet (404 or empty state), fetch the
	// clip's lyrics and POST to aligned_lyrics/v3 to start/compute alignment.
	if status == http.StatusNotFound || (status >= 200 && status < 300 && strings.TrimSpace(aligned.State) == "" && len(aligned.Alignment) == 0) {
		if clip, ferr := d.fetchStudioClip(ctx, doer, in.AccessToken, clipID); ferr == nil && clip != nil {
			if lyrics, _, _ := parseStudioClipMeta(clip.Metadata); lyrics != "" {
				aligned = struct {
					State        string           `json:"state"`
					Alignment    []map[string]any `json:"alignment"`
					AlignedWords []map[string]any `json:"aligned_words"`
				}{}
				status, raw, err = d.doStudioJSON(ctx, doer, fhttp.MethodPost, v3Path, in.AccessToken, map[string]any{
					"lyrics":              lyrics,
					"enable_augmentation": !isConcatStudioClip(clip.Metadata),
				}, &aligned)
				if err != nil {
					return nil, err
				}
			}
		}
	}
	if status < 200 || status >= 300 {
		return passthroughStudioError(status, raw), nil
	}
	words := aligned.Alignment
	if words == nil {
		words = aligned.AlignedWords
	}
	if words == nil {
		words = []map[string]any{}
	}
	var outStatus string
	switch strings.ToLower(strings.TrimSpace(aligned.State)) {
	case "", "complete", "completed":
		outStatus = "complete"
	case "processing", "queued", "pending", "submitted", "running":
		outStatus = "processing"
	default:
		outStatus = "unavailable"
	}
	return v0JSONResponse(http.StatusOK, map[string]any{
		"audio_id": clipID,
		"status":   outStatus,
		"words":    words,
	}), nil
}

// --- 5-Step Studio Audio Upload ---

const (
	sunoUploadPollEvery = 2 * time.Second
	sunoUploadPollMax   = 60 * time.Second
)

type studioAudioUpload struct {
	ID     string            `json:"id"`
	URL    string            `json:"url"`
	Fields map[string]string `json:"fields"`
}

// handleUploadAudio uploads the stored file in.UploadObjectKey (a file from
// POST /v0/files) to Suno as a clip titled in.UploadTitle.
func (d *sunoOAuthDriver) handleUploadAudio(ctx context.Context, in biz.SunoUpstreamRequest) (*biz.SunoUpstreamResponse, error) {
	key := strings.TrimSpace(in.UploadObjectKey)
	if key == "" {
		return v0DriverError(http.StatusBadRequest, "invalid_request", "file_id is required"), nil
	}
	return d.uploadAudioFromStore(ctx, in, key, in.UploadTitle)
}

func (d *sunoOAuthDriver) uploadAudioFromStore(ctx context.Context, in biz.SunoUpstreamRequest, key, title string) (*biz.SunoUpstreamResponse, error) {
	if d.store == nil {
		return v0DriverError(http.StatusServiceUnavailable, "storage_unavailable", "Object storage is not configured"), nil
	}
	info, err := d.store.Stat(ctx, key)
	if errors.Is(err, biz.ErrObjectNotFound) {
		return v0DriverError(http.StatusBadRequest, "file_not_found", "The file was deleted"), nil
	}
	if err != nil {
		log.Warn("suno audio upload stat failed", "key", key, "err", err)
		return v0DriverError(http.StatusServiceUnavailable, "storage_error", "Could not stat the file"), nil
	}
	if info == nil || info.Size <= 0 {
		return v0DriverError(http.StatusBadRequest, "invalid_request", "The file is empty"), nil
	}
	rc, err := d.store.Open(ctx, key)
	if errors.Is(err, biz.ErrObjectNotFound) {
		return v0DriverError(http.StatusBadRequest, "file_not_found", "The file was deleted"), nil
	}
	if err != nil {
		log.Warn("suno audio upload open failed", "key", key, "err", err)
		return v0DriverError(http.StatusServiceUnavailable, "storage_error", "Could not open the file"), nil
	}
	head, rerr := io.ReadAll(io.LimitReader(rc, 512))
	_ = rc.Close()
	if rerr != nil {
		log.Warn("suno audio upload read header failed", "key", key, "err", rerr)
		return v0DriverError(http.StatusServiceUnavailable, "storage_error", "Could not read the file"), nil
	}
	return d.uploadAudioStream(ctx, in, head, info.Size, title, func() (io.ReadCloser, error) {
		return d.store.Open(ctx, key)
	})
}

// uploadAudioStream uploads audio to Suno as a clip titled title. Suno
// works out the format from the content and takes only "mp3" or "m4a" as
// the extension (live-checked 2026-12-03: WAV, FLAC and Ogg upload as
// "mp3"), so the extension is "m4a" for an MP4 container and "mp3" for
// anything else; nothing a client named the file decides it. Suno titles the
// clip after the uploaded file's name without its extension.
func (d *sunoOAuthDriver) uploadAudioStream(ctx context.Context, in biz.SunoUpstreamRequest, head []byte, size int64, title string, openAudio func() (io.ReadCloser, error)) (*biz.SunoUpstreamResponse, error) {
	ext := "mp3"
	if ct, ok := detectAudioContentType(head); ok && ct == "audio/mp4" {
		ext = "m4a"
	}
	title = strings.TrimSpace(title)
	if title == "" {
		title = "upload"
	}
	filename := title + "." + ext

	doer, err := d.doerFor(in.ProxyChain)
	if err != nil {
		return nil, err
	}

	// Step 1: Request presigned S3 upload form.
	var upload studioAudioUpload
	status, raw, err := d.doStudioJSON(ctx, doer, fhttp.MethodPost, "/api/uploads/audio/", in.AccessToken, map[string]string{
		"extension":   ext,
		"upload_type": "file_upload",
	}, &upload)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		log.Warn("suno audio upload step failed", "step", "create", "status", status, "body", truncateUploadErrBody(raw))
		return passthroughStudioError(status, raw), nil
	}
	if strings.TrimSpace(upload.ID) == "" || strings.TrimSpace(upload.URL) == "" || len(upload.Fields) == 0 {
		return v0DriverError(http.StatusBadGateway, "upstream_error", "Studio audio upload response is incomplete"), nil
	}

	// Step 2: Stream audio binary to S3 presigned form (no Suno Bearer).
	if err := d.uploadAudioStreamToS3(ctx, in.ProxyChain, &upload, filename, size, openAudio); err != nil {
		return handleS3UploadError(err)
	}

	// Step 3: Notify Studio that S3 upload finished. Refresh the JWT first in
	// case a large upload outlasted the token's remaining lifetime.
	in.AccessToken = freshAccessToken(ctx, in)
	finishPath := "/api/uploads/audio/" + url.PathEscape(upload.ID) + "/upload-finish/"
	status, raw, err = d.doStudioJSON(ctx, doer, fhttp.MethodPost, finishPath, in.AccessToken, map[string]any{
		"upload_type":                "file_upload",
		"upload_filename":            filename,
		"agreed_to_vip_upload_terms": true,
	}, nil)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		log.Warn("suno audio upload step failed", "step", "upload-finish", "upload_id", upload.ID, "status", status, "body", truncateUploadErrBody(raw))
		return passthroughStudioError(status, raw), nil
	}

	// Step 4: Poll GET /api/uploads/audio/{id}/ until Suno finishes inspecting
	// and transcoding the uploaded audio. Calling initialize-clip immediately
	// after upload-finish returns HTTP 400 while the upload is still processing.
	if errResp, err := d.waitAudioUploadReady(ctx, doer, &in, upload.ID); err != nil || errResp != nil {
		return errResp, err
	}

	// Step 5: Initialize uploaded clip to obtain clip_id.
	in.AccessToken = freshAccessToken(ctx, in)
	var initResp struct {
		ClipID string `json:"clip_id"`
	}
	initPath := "/api/uploads/audio/" + url.PathEscape(upload.ID) + "/initialize-clip/"
	status, raw, err = d.doStudioJSON(ctx, doer, fhttp.MethodPost, initPath, in.AccessToken, map[string]bool{
		"user_reviewed_tags": true,
	}, &initResp)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		log.Warn("suno audio upload step failed", "step", "initialize-clip", "upload_id", upload.ID, "status", status, "body", truncateUploadErrBody(raw))
		return passthroughStudioError(status, raw), nil
	}
	clipID := strings.TrimSpace(initResp.ClipID)
	if clipID == "" {
		return v0DriverError(http.StatusBadGateway, "upstream_error", "Studio initialize-clip returned empty clip_id"), nil
	}
	payload := map[string]any{
		"id":         clipID,
		"status":     "complete",
		"created_at": time.Now().UTC().Format(time.RFC3339),
	}
	if title != "" {
		payload["title"] = title
	}
	return v0JSONResponse(http.StatusOK, payload), nil
}

func (d *sunoOAuthDriver) waitAudioUploadReady(ctx context.Context, doer sunoDoer, in *biz.SunoUpstreamRequest, uploadID string) (*biz.SunoUpstreamResponse, error) {
	pollEvery := pace(d.uploadPollEvery, sunoUploadPollEvery)
	pollMax := pace(d.uploadPollMax, sunoUploadPollMax)
	deadline := time.Now().Add(pollMax)
	statusPath := "/api/uploads/audio/" + url.PathEscape(uploadID) + "/"

	for attempt := 0; ; attempt++ {
		if attempt > 0 {
			if time.Now().After(deadline) {
				return v0DriverError(http.StatusGatewayTimeout, "upstream_timeout", "Timed out waiting for uploaded audio processing"), nil
			}
			if err := sleepContext(ctx, pollEvery); err != nil {
				return nil, err
			}
			in.AccessToken = freshAccessToken(ctx, *in)
		}

		var state struct {
			Status       string `json:"status"`
			ErrorMessage string `json:"error_message"`
			Detail       string `json:"detail"`
		}
		status, raw, err := d.doStudioJSON(ctx, doer, fhttp.MethodGet, statusPath, in.AccessToken, nil, &state)
		if err != nil {
			return nil, err
		}
		if status == http.StatusTooManyRequests || status >= 500 {
			if time.Now().After(deadline) {
				log.Warn("suno audio upload step failed", "step", "poll", "upload_id", uploadID, "status", status, "body", truncateUploadErrBody(raw))
				return passthroughStudioError(status, raw), nil
			}
			continue
		}
		if status < 200 || status >= 300 {
			log.Warn("suno audio upload step failed", "step", "poll", "upload_id", uploadID, "status", status, "body", truncateUploadErrBody(raw))
			return passthroughStudioError(status, raw), nil
		}

		switch strings.ToLower(strings.TrimSpace(state.Status)) {
		case "complete", "completed":
			return nil, nil
		case "error", "failed":
			msg := strings.TrimSpace(state.ErrorMessage)
			if msg == "" {
				msg = strings.TrimSpace(state.Detail)
			}
			if msg == "" {
				msg = "Uploaded audio was rejected by Suno"
			}
			log.Warn("suno audio upload rejected during processing", "upload_id", uploadID, "status", state.Status, "error", msg)
			return v0DriverError(http.StatusBadRequest, "invalid_request", msg), nil
		}
	}
}

func truncateUploadErrBody(raw []byte) string {
	s := strings.TrimSpace(string(raw))
	if len(s) > 512 {
		return s[:512] + "…"
	}
	return s
}

var errInvalidS3Upload = errors.New("invalid s3 upload target")

// s3LocalStorageError wraps an error opening the local object storage stream
// inside uploadAudioStreamToS3 so handleS3UploadError classifies it as a local
// file/storage fault rather than an account transport error.
type s3LocalStorageError struct {
	err error
}

func (e *s3LocalStorageError) Error() string {
	return "local object storage read: " + e.err.Error()
}

func (e *s3LocalStorageError) Unwrap() error {
	return e.err
}

type s3UploadStatusError struct {
	StatusCode int
	Body       string
}

func (e *s3UploadStatusError) Error() string {
	return fmt.Sprintf("s3 upload status=%d body=%s", e.StatusCode, e.Body)
}

// s3ErrorCode extracts the <Code> element from an S3 XML error body, if any.
func s3ErrorCode(body string) string {
	var parsed struct {
		Code string `xml:"Code"`
	}
	if err := xml.Unmarshal([]byte(body), &parsed); err != nil {
		return ""
	}
	return strings.TrimSpace(parsed.Code)
}

// s3UploadTransient400 reports whether an S3 HTTP 400 XML error reflects a
// transport, proxy, or presigned-credential problem rather than a rejected
// client file. AWS S3 notably returns HTTP 400 RequestTimeout when a slow or
// stalled connection stops writing before the upload finishes.
func s3UploadTransient400(body string) bool {
	switch s3ErrorCode(body) {
	case "RequestTimeout", "IncompleteBody", "BadDigest", "ExpiredToken", "TokenRefreshRequired", "RequestTimeTooSkewed":
		return true
	default:
		return false
	}
}

// s3UploadRefusedFile says whether S3 refused the file itself: a 400
// (EntityTooLarge, EntityTooSmall, a malformed form) or a 413 is about what
// was sent, and another account would be refused the same. Transient S3 400
// errors (such as RequestTimeout on a slow proxy), 403 signature/policy
// errors, 5xx responses, and transport faults stay the upstream's so callers
// can retry or fail over.
func s3UploadRefusedFile(status int, body string) bool {
	if status == http.StatusRequestEntityTooLarge {
		return true
	}
	return status == http.StatusBadRequest && !s3UploadTransient400(body)
}

func handleS3UploadError(err error) (*biz.SunoUpstreamResponse, error) {
	var localErr *s3LocalStorageError
	if errors.As(err, &localErr) {
		if errors.Is(localErr, biz.ErrObjectNotFound) {
			return v0DriverError(http.StatusBadRequest, "file_not_found", "The file was deleted"), nil
		}
		log.Warn("suno s3 upload local storage open failed", "err", localErr.err)
		return v0DriverError(http.StatusServiceUnavailable, "storage_error", "Could not open the file"), nil
	}
	var s3Err *s3UploadStatusError
	if errors.As(err, &s3Err) {
		log.Warn("suno s3 upload failed", "status", s3Err.StatusCode, "body", s3Err.Body)
		if s3UploadRefusedFile(s3Err.StatusCode, s3Err.Body) {
			return v0DriverError(http.StatusBadRequest, "upload_rejected", fmt.Sprintf("Upstream storage refused the file (HTTP %d); check its size and type", s3Err.StatusCode)), nil
		}
		return v0DriverError(http.StatusBadGateway, "upload_failed", fmt.Sprintf("Upstream media upload failed (HTTP %d)", s3Err.StatusCode)), nil
	}
	if errors.Is(err, errInvalidS3Upload) {
		log.Warn("suno s3 upload rejected target", "err", err)
		return v0DriverError(http.StatusBadGateway, "upload_failed", "Upstream media upload target is invalid"), nil
	}
	// Return transport/proxy errors cleanly as Go errors so the gateway
	// classifies them as transport failures and fails over without leaking
	// internal proxy or socket details in a /v0/ 502 body.
	return nil, err
}

func (d *sunoOAuthDriver) uploadAudioToS3(ctx context.Context, chain biz.ProxyChain, upload *studioAudioUpload, filename string, audio []byte) error {
	return d.uploadAudioStreamToS3(ctx, chain, upload, filename, int64(len(audio)), func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(audio)), nil
	})
}

// uploadAudioStreamToS3 streams the multipart/form-data S3 POST body with an
// exact Content-Length computed from the small multipart prefix/suffix plus
// audioSize, avoiding buffering the whole audio file in memory.
func (d *sunoOAuthDriver) uploadAudioStreamToS3(ctx context.Context, chain biz.ProxyChain, upload *studioAudioUpload, filename string, audioSize int64, openAudio func() (io.ReadCloser, error)) error {
	parsed, err := url.Parse(upload.URL)
	if err != nil {
		return fmt.Errorf("%w: invalid upload URL", errInvalidS3Upload)
	}
	if !d.allowAnyUploadHost && (parsed.Scheme != "https" || !allowedSunoS3Host(parsed.Hostname())) {
		return fmt.Errorf("%w: disallowed upload host %q", errInvalidS3Upload, parsed.Hostname())
	}

	doer, err := d.noRedirectDoerFor(chain)
	if err != nil {
		return err
	}

	var prefixBuf bytes.Buffer
	form := multipart.NewWriter(&prefixBuf)
	if err := writeS3UploadFields(form, upload.Fields); err != nil {
		return err
	}
	fileType := strings.TrimSpace(upload.Fields["Content-Type"])
	if fileType == "" {
		fileType = "application/octet-stream"
	}
	hdr := make(textproto.MIMEHeader)
	hdr.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename="%s"`, sanitizeS3Filename(filename)))
	hdr.Set("Content-Type", fileType)
	if _, err := form.CreatePart(hdr); err != nil {
		return err
	}
	prefix := append([]byte(nil), prefixBuf.Bytes()...)
	suffix := []byte("\r\n--" + form.Boundary() + "--\r\n")
	formCT := form.FormDataContentType()
	totalLen := int64(len(prefix)) + audioSize + int64(len(suffix))

	postURL := upload.URL
	var resp *fhttp.Response
	for hop := 0; hop < 3; hop++ {
		rc, oerr := openAudio()
		if oerr != nil {
			return &s3LocalStorageError{err: oerr}
		}
		bodyReader := io.MultiReader(bytes.NewReader(prefix), io.LimitReader(rc, audioSize), bytes.NewReader(suffix))
		req, err := fhttp.NewRequestWithContext(ctx, fhttp.MethodPost, postURL, bodyReader)
		if err != nil {
			_ = rc.Close()
			return err
		}
		applyAndroidHeaders(req, formCT, "", sunoAnonIDFromContext(ctx))
		req.ContentLength = totalLen
		resp, err = doer.Do(req)
		_ = rc.Close()
		if err != nil {
			return err
		}
		if resp.StatusCode == http.StatusTemporaryRedirect || resp.StatusCode == http.StatusPermanentRedirect {
			loc := strings.TrimSpace(resp.Header.Get("Location"))
			_ = resp.Body.Close()
			resp = nil
			next, lerr := url.Parse(loc)
			if lerr != nil || loc == "" {
				return fmt.Errorf("%w: s3 upload redirected without Location", errInvalidS3Upload)
			}
			if !next.IsAbs() {
				base, _ := url.Parse(postURL)
				next = base.ResolveReference(next)
			}
			if !d.allowAnyUploadHost && (next.Scheme != "https" || !allowedSunoS3Host(next.Hostname())) {
				return fmt.Errorf("%w: s3 upload redirect to disallowed host %q", errInvalidS3Upload, next.Hostname())
			}
			postURL = next.String()
			continue
		}
		break
	}
	if resp == nil {
		return fmt.Errorf("%w: s3 upload returned no response", errInvalidS3Upload)
	}
	defer func() { _ = resp.Body.Close() }()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, sunoMaxUploadErrorBytes))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &s3UploadStatusError{
			StatusCode: resp.StatusCode,
			Body:       strings.TrimSpace(string(respBody)),
		}
	}
	return nil
}

// --- Studio Low-Level HTTP Helpers ---

// studioUpstreamError builds a structured *biz.SunoUpstreamError from a non-2xx
// Studio API response, reusing passthroughStudioError so WAF challenges,
// validation details, and error codes are preserved for biz failure classification.
func studioUpstreamError(status int, raw []byte) error {
	resp := passthroughStudioError(status, raw)
	var body struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	_ = json.Unmarshal(resp.Body, &body)
	return &biz.SunoUpstreamError{StatusCode: status, Code: body.Code, Message: body.Error}
}

func (d *sunoOAuthDriver) fetchRights(ctx context.Context, doer sunoDoer, bearer, clipID string) (studioRights, error) {
	var out studioRights
	status, raw, err := d.doStudioJSON(ctx, doer, fhttp.MethodPost, "/api/mango/rights", bearer, map[string]any{
		"content_params": map[string]string{
			"content_id":   strings.TrimSpace(clipID),
			"content_type": "clip",
		},
	}, &out)
	if err != nil {
		return studioRights{}, err
	}
	if status < 200 || status >= 300 {
		return studioRights{}, studioUpstreamError(status, raw)
	}
	if strings.TrimSpace(out.Key) == "" || strings.TrimSpace(out.IV) == "" {
		return studioRights{}, fmt.Errorf("%w: suno mango/rights returned empty key or iv", biz.ErrSunoMediaInvalid)
	}
	return out, nil
}

const maxSunoMediaRedirects = 3

func (d *sunoOAuthDriver) getCiphertext(ctx context.Context, doer sunoDoer, rawURL string) ([]byte, error) {
	body, _, err := d.getValidatedMedia(ctx, doer, rawURL, sunoMaxCiphertextBytes, "audio")
	if err != nil {
		return nil, err
	}
	if len(body) == 0 {
		return nil, fmt.Errorf("%w: suno audio download returned empty body", biz.ErrSunoMediaInvalid)
	}
	return body, nil
}

func (d *sunoOAuthDriver) getValidatedMedia(ctx context.Context, doer sunoDoer, rawURL string, maxBytes int64, kind string) ([]byte, string, error) {
	curURL, err := d.validateSunoMediaURL(rawURL)
	if err != nil {
		return nil, "", fmt.Errorf("%w: suno %s url rejected: %v", biz.ErrSunoMediaInvalid, kind, err)
	}

	var resp *fhttp.Response
	for hop := 0; hop <= maxSunoMediaRedirects; hop++ {
		req, err := fhttp.NewRequestWithContext(ctx, fhttp.MethodGet, curURL.String(), nil)
		if err != nil {
			return nil, "", fmt.Errorf("%w: %v", biz.ErrSunoMediaInvalid, err)
		}
		applyAndroidHeaders(req, "", "", sunoAnonIDFromContext(ctx))
		resp, err = doer.Do(req)
		if err != nil {
			return nil, "", err
		}
		if isRedirectStatus(resp.StatusCode) {
			loc := strings.TrimSpace(resp.Header.Get("Location"))
			_ = resp.Body.Close()
			resp = nil
			if hop == maxSunoMediaRedirects {
				return nil, "", fmt.Errorf("%w: suno %s download exceeded max redirects", biz.ErrSunoMediaInvalid, kind)
			}
			if loc == "" {
				return nil, "", fmt.Errorf("%w: suno %s download redirected without Location", biz.ErrSunoMediaInvalid, kind)
			}
			next, lerr := url.Parse(loc)
			if lerr != nil {
				return nil, "", fmt.Errorf("%w: suno %s download invalid redirect location", biz.ErrSunoMediaInvalid, kind)
			}
			if !next.IsAbs() {
				next = curURL.ResolveReference(next)
			}
			validated, verr := d.validateSunoMediaURL(next.String())
			if verr != nil {
				return nil, "", fmt.Errorf("%w: suno %s redirect rejected: %v", biz.ErrSunoMediaInvalid, kind, verr)
			}
			curURL = validated
			continue
		}
		break
	}
	if resp == nil {
		return nil, "", fmt.Errorf("%w: suno %s download returned no response", biz.ErrSunoMediaInvalid, kind)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := readSunoResponseBody(resp, maxBytes)
	if err != nil {
		return nil, "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", &biz.SunoUpstreamError{
			StatusCode: resp.StatusCode,
			Code:       biz.SunoCodeMediaDownloadFailed,
			Message:    fmt.Sprintf("suno %s download status=%d", kind, resp.StatusCode),
		}
	}
	return body, resp.Header.Get("Content-Type"), nil
}

func isRedirectStatus(status int) bool {
	switch status {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther,
		http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		return true
	default:
		return false
	}
}

func (d *sunoOAuthDriver) validateSunoMediaURL(rawURL string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Hostname() == "" {
		return nil, fmt.Errorf("invalid media url")
	}
	if u.User != nil {
		return nil, fmt.Errorf("media url must not contain userinfo")
	}
	if d.allowAnyMediaHost {
		if u.Scheme != "http" && u.Scheme != "https" {
			return nil, fmt.Errorf("unsupported media url scheme %q", u.Scheme)
		}
		return u, nil
	}
	if u.Scheme != "https" {
		return nil, fmt.Errorf("media url must use https")
	}
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(u.Hostname()), "."))
	if addr, perr := netip.ParseAddr(host); perr == nil {
		if isPrivateOrSpecialIP(addr) {
			return nil, fmt.Errorf("disallowed private or special ip %q", host)
		}
		return nil, fmt.Errorf("disallowed ip literal host %q", host)
	}
	if !allowedSunoMediaHost(host) {
		return nil, fmt.Errorf("disallowed media host %q", host)
	}
	return u, nil
}

func isPrivateOrSpecialIP(addr netip.Addr) bool {
	addr = addr.Unmap()
	if addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified() ||
		addr.IsInterfaceLocalMulticast() {
		return true
	}
	// RFC 6598 Carrier-Grade NAT (100.64.0.0/10).
	cgnat := netip.MustParsePrefix("100.64.0.0/10")
	return cgnat.Contains(addr)
}

func allowedSunoMediaHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return false
	}
	if host == "suno.ai" || strings.HasSuffix(host, ".suno.ai") {
		return true
	}
	if host == "suno.com" || strings.HasSuffix(host, ".suno.com") {
		return true
	}
	if strings.HasSuffix(host, ".cloudfront.net") {
		sub := strings.TrimSuffix(host, ".cloudfront.net")
		return isDNSLabel(sub)
	}
	return allowedSunoMediaS3Host(host)
}

func allowedSunoMediaS3Host(host string) bool {
	// Allow Suno-owned S3 buckets (e.g. suno-uploads.s3.amazonaws.com,
	// suno-data-uploads.s3.us-east-2.amazonaws.com).
	const suffix = ".amazonaws.com"
	if !strings.HasSuffix(host, suffix) || !strings.HasPrefix(host, "suno-") {
		return false
	}
	rest := strings.TrimSuffix(host, suffix)
	parts := strings.Split(rest, ".")
	switch len(parts) {
	case 2:
		return parts[1] == "s3" && isDNSLabel(parts[0])
	case 3:
		return parts[1] == "s3" && isDNSLabel(parts[0]) && isDNSLabel(parts[2])
	default:
		return false
	}
}

func isEncryptedSunoAudioURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		lower := strings.ToLower(rawURL)
		return strings.Contains(lower, "m4a-opus") || strings.HasSuffix(lower, ".m4a")
	}
	pathLower := strings.ToLower(u.Path)
	if strings.HasSuffix(pathLower, ".m4a") {
		return true
	}
	return strings.Contains(strings.ToLower(rawURL), "m4a-opus")
}

func (d *sunoOAuthDriver) doStudioJSON(ctx context.Context, doer sunoDoer, method, path, bearer string, body any, out any) (int, []byte, error) {
	status, raw, _, err := d.doStudioJSONCore(ctx, doer, method, path, bearer, body, out, false)
	return status, raw, err
}

func (d *sunoOAuthDriver) doStudioJSONTraced(ctx context.Context, doer sunoDoer, method, path, bearer string, body any, out any) (int, []byte, bool, error) {
	return d.doStudioJSONCore(ctx, doer, method, path, bearer, body, out, true)
}

func (d *sunoOAuthDriver) doStudioJSONCore(ctx context.Context, doer sunoDoer, method, path, bearer string, body any, out any, traceWrite bool) (int, []byte, bool, error) {
	var reqBody io.Reader
	var contentType string
	if body != nil {
		enc, err := encodeJSONNoEscapeHTML(body)
		if err != nil {
			return 0, nil, false, err
		}
		reqBody = bytes.NewReader(enc)
		contentType = "application/json"
	}
	var wrote atomic.Bool
	reqCtx := ctx
	if traceWrite {
		reqCtx = fhttptrace.WithClientTrace(ctx, &fhttptrace.ClientTrace{
			WroteHeaders: func() { wrote.Store(true) },
			WroteRequest: func(fhttptrace.WroteRequestInfo) { wrote.Store(true) },
		})
	}
	req, err := fhttp.NewRequestWithContext(reqCtx, method, d.studioBaseURL+path, reqBody)
	if err != nil {
		return 0, nil, false, err
	}
	applyAndroidHeaders(req, contentType, bearer, sunoAnonIDFromContext(ctx))

	resp, err := doer.Do(req)
	if err != nil {
		return 0, nil, wrote.Load(), err
	}
	defer func() { _ = resp.Body.Close() }()
	// Capture rate-limit headers BEFORE reading the body (and reset the sink
	// for non-429/503 responses) so a truncated 429 body still carries Retry-After
	// and an earlier retry's Retry-After never leaks onto a later response.
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable {
		recordRetryAfter(ctx, parseRateLimitRetryAfter(resp.Header, time.Now()))
	} else {
		recordRetryAfter(ctx, 0)
	}
	respBody, err := readSunoResponseBody(resp, maxSunoGatewayResponseSize)
	if err != nil {
		// The status is kept: a 2xx cut off mid-body was still answered,
		// while a 4xx/5xx cut off mid-body is still a definitive rejection.
		return resp.StatusCode, nil, wrote.Load(), err
	}
	if resp.StatusCode >= 400 && isCloudflareChallenge(resp.Header, respBody) {
		waf := v0DriverError(http.StatusServiceUnavailable, biz.SunoCodeWAFChallenge, wafChallengeMessage)
		return waf.StatusCode, waf.Body, wrote.Load(), nil
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 && out != nil && len(respBody) > 0 {
		if err := json.Unmarshal(respBody, out); err != nil {
			return resp.StatusCode, respBody, wrote.Load(), fmt.Errorf("decode studio %s: %w", path, err)
		}
	}
	return resp.StatusCode, respBody, wrote.Load(), nil
}

// --- Pure Mapping Helpers ---

// applyGenOptions sets the two generation options Suno's Android app has no
// field for, and so sends only when a client asks: Max mode, which is
// metadata, and a target length in seconds, which is top-level. max_mode is
// a plain bool, so false is the same as not asking.
func applyGenOptions(genReq *androidGenParams, maxMode bool, duration *int32) {
	if maxMode {
		genReq.Metadata.IsMaxMode = &maxMode
	}
	genReq.Duration = duration
}

func buildBaseAndroidGenerate(in biz.SunoUpstreamRequest, model, title, negTags string, instrumental bool, captchaToken string) *androidGenParams {
	acc := in.Account
	accID := uuid.Nil
	var userTier string
	if acc != nil {
		accID = acc.ID
		userTier = strings.TrimSpace(acc.PlanID)
		if userTier == "" && acc.Billing != nil {
			userTier = strings.TrimSpace(acc.Billing.PlanID)
		}
	}
	if userTier == "" {
		userTier = uuid.NewSHA1(sunoUserTierNamespace, []byte("suno-account:"+accID.String())).String()
	}
	mv := strings.TrimSpace(in.ResolvedModel)
	if mv == "" {
		mv = biz.ResolveUpstreamMV(acc, model)
	}
	return &androidGenParams{
		MV:               mv,
		Title:            strings.TrimSpace(title),
		NegativeTags:     strings.TrimSpace(negTags),
		MakeInstrumental: instrumental,
		GenerationType:   "TEXT",
		Token:            captchaToken,
		Metadata: androidGenMetadata{
			UserTier:   userTier,
			CreateMode: "custom",
			IsSpeech:   false,
		},
		OverrideFields: []any{},
	}
}

func studioClipToV0Map(clip studioClipInfo) map[string]any {
	out := map[string]any{
		"id":         clip.ID,
		"title":      clip.Title,
		"status":     normalizeStudioClipStatus(clip.Status),
		"created_at": clip.CreatedAt,
		"song_url":   "https://suno.com/song/" + clip.ID,
	}
	if audioURL := selectStudioPlaybackURL(clip); audioURL != "" {
		out["audio_url"] = audioURL
	}
	if u := strings.TrimSpace(clip.ImageURL); u != "" {
		out["cover_image_url"] = u
	}
	if u := strings.TrimSpace(clip.ImageLargeURL); u != "" {
		out["cover_image_large_url"] = u
	}

	meta := map[string]any{}
	if len(clip.Metadata) > 0 {
		var rawMeta struct {
			Prompt               string          `json:"prompt"`
			Tags                 string          `json:"tags"`
			GptDescriptionPrompt string          `json:"gpt_description_prompt"`
			Duration             json.RawMessage `json:"duration"`
			Type                 string          `json:"type"`
			ErrorMessage         string          `json:"error_message"`
		}
		if json.Unmarshal(clip.Metadata, &rawMeta) == nil {
			if rawMeta.GptDescriptionPrompt != "" {
				meta["description"] = rawMeta.GptDescriptionPrompt
			}
			if rawMeta.Prompt != "" {
				meta["lyrics"] = rawMeta.Prompt
			}
			if rawMeta.Tags != "" {
				meta["style"] = rawMeta.Tags
			}
			if rawMeta.Type != "" {
				meta["type"] = rawMeta.Type
			}
			if dur := parseStudioDuration(rawMeta.Duration); dur > 0 {
				meta["duration"] = dur
			}
			if rawMeta.ErrorMessage != "" {
				out["error"] = rawMeta.ErrorMessage
			}
		}
	}
	if clip.MajorModelVer != "" {
		meta["model"] = clip.MajorModelVer
	} else if clip.ModelName != "" {
		meta["model"] = clip.ModelName
	}
	if len(meta) > 0 {
		out["metadata"] = meta
	}
	return out
}

func selectStudioPlaybackURL(clip studioClipInfo) string {
	for _, m := range clip.MediaURLs {
		u := strings.TrimSpace(m.URL)
		if u == "" {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(m.ContentType), "m4a-opus") {
			return u
		}
		if strings.Contains(u, "/clip/") && strings.HasSuffix(strings.ToLower(u), ".m4a") {
			return u
		}
	}
	au := strings.TrimSpace(clip.AudioURL)
	if au != "" && !strings.Contains(au, "/api/forbidden") {
		return au
	}
	return ""
}

func parseStudioDuration(raw json.RawMessage) float64 {
	if len(raw) == 0 {
		return 0
	}
	var f float64
	if json.Unmarshal(raw, &f) == nil && f > 0 {
		return f
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		if parsed, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err == nil && parsed > 0 {
			return parsed
		}
	}
	return 0
}

func normalizeStudioClipStatus(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "complete", "completed":
		return biz.ClipUpstreamComplete
	case "streaming":
		return biz.ClipUpstreamStreaming
	case "queued", "pending":
		return biz.ClipUpstreamQueued
	case "error", "failed":
		return biz.ClipUpstreamError
	default:
		return biz.ClipUpstreamSubmitted
	}
}

func writeS3UploadFields(form *multipart.Writer, fields map[string]string) error {
	written := make(map[string]struct{}, 2)
	for _, k := range []string{"key", "Content-Type"} {
		if v, ok := fields[k]; ok {
			if err := form.WriteField(k, v); err != nil {
				return err
			}
			written[k] = struct{}{}
		}
	}
	rest := make([]string, 0, len(fields))
	for k := range fields {
		if _, ok := written[k]; !ok {
			rest = append(rest, k)
		}
	}
	sort.Strings(rest)
	for _, k := range rest {
		if err := form.WriteField(k, fields[k]); err != nil {
			return err
		}
	}
	return nil
}

var s3QuoteEscaper = strings.NewReplacer("\\", "\\\\", `"`, `\"`, "\r", "", "\n", "")

func sanitizeS3Filename(filename string) string {
	cleaned := strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, filename)
	return s3QuoteEscaper.Replace(cleaned)
}

func isDNSLabel(s string) bool {
	if len(s) == 0 || len(s) > 63 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isAlnum := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
		if !isAlnum && c != '-' {
			return false
		}
		if (i == 0 || i == len(s)-1) && c == '-' {
			return false
		}
	}
	return true
}

func allowedSunoS3Host(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if host == sunoUploadS3Host {
		return true
	}
	const prefix = "suno-uploads.s3."
	const suffix = ".amazonaws.com"
	if !strings.HasPrefix(host, prefix) || !strings.HasSuffix(host, suffix) {
		return false
	}
	region := host[len(prefix) : len(host)-len(suffix)]
	return isDNSLabel(region)
}

const wafChallengeMessage = "Upstream request was challenged by Cloudflare WAF"

func isCloudflareChallenge(headers fhttp.Header, body []byte) bool {
	if headers != nil && strings.EqualFold(strings.TrimSpace(headers.Get("cf-mitigated")), "challenge") {
		return true
	}
	return isCloudflareChallengeHTML(body)
}

func isCloudflareChallengeHTML(body []byte) bool {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || trimmed[0] == '{' || trimmed[0] == '[' {
		return false
	}
	lower := strings.ToLower(string(trimmed))
	if strings.Contains(lower, "/cdn-cgi/challenge-platform") ||
		strings.Contains(lower, "challenge-platform") ||
		strings.Contains(lower, "cf_chl_opt") ||
		strings.Contains(lower, "__cf_chl_") ||
		strings.Contains(lower, "<title>just a moment...</title>") ||
		strings.Contains(lower, "attention required! | cloudflare") {
		return true
	}
	return strings.Contains(lower, "cloudflare") && strings.Contains(lower, "enable javascript and cookies")
}

func splitV0Path(path string) []string {
	trimmed := strings.Trim(path, "/")
	if trimmed == "" {
		return nil
	}
	return strings.Split(trimmed, "/")
}

func v0JSONResponse(status int, payload any) *biz.SunoUpstreamResponse {
	b, _ := json.Marshal(payload)
	return &biz.SunoUpstreamResponse{
		StatusCode:  status,
		ContentType: "application/json",
		Body:        b,
	}
}

func v0DriverError(status int, code, msg string) *biz.SunoUpstreamResponse {
	return v0JSONResponse(status, map[string]string{
		"error": msg,
		"code":  code,
	})
}

// passthroughStudioError turns a Studio error into a /v0/ error response,
// keeping what Studio said about it. Studio explains a refusal twice over:
// detail is a sentence, or for a failed validation a list of the fields
// that were wrong, and detail_fallback says in plainer terms what the
// matter was. Both are passed on, so that a client can tell a field it got
// wrong from a refusal it can do nothing about.
func passthroughStudioError(status int, raw []byte) *biz.SunoUpstreamResponse {
	if status >= 400 && isCloudflareChallengeHTML(raw) {
		return v0DriverError(http.StatusServiceUnavailable, biz.SunoCodeWAFChallenge, wafChallengeMessage)
	}
	var parsed struct {
		Detail         json.RawMessage `json:"detail"`
		DetailFallback string          `json:"detail_fallback"`
		Error          string          `json:"error"`
		Message        string          `json:"message"`
		Code           string          `json:"code"`
	}
	_ = json.Unmarshal(raw, &parsed)
	detail := studioErrorDetail(parsed.Detail)
	msg := detail
	if fallback := strings.TrimSpace(parsed.DetailFallback); fallback != "" {
		switch {
		case detail == "":
			msg = fallback
		case fallback != detail:
			msg += " (" + fallback + ")"
		}
	}
	if msg == "" {
		msg = strings.TrimSpace(parsed.Error)
	}
	if msg == "" {
		msg = strings.TrimSpace(parsed.Message)
	}
	if msg == "" {
		msg = http.StatusText(status)
	}
	if r := []rune(msg); len(r) > maxStudioErrorRunes {
		msg = string(r[:maxStudioErrorRunes]) + "…"
	}
	code := strings.TrimSpace(parsed.Code)
	if code == "" {
		switch status {
		case http.StatusUnauthorized:
			code = "unauthorized"
		case http.StatusForbidden:
			code = "forbidden"
		case http.StatusNotFound:
			code = "not_found"
		case http.StatusTooManyRequests:
			code = "rate_limited"
		case http.StatusPaymentRequired:
			code = "insufficient_credits"
		default:
			if status >= 500 {
				code = "upstream_error"
			} else {
				code = "invalid_request"
			}
		}
	}
	return v0DriverError(status, code, msg)
}

// maxStudioErrorRunes is how much of what Studio said is passed on. The
// list a field was checked against can be long.
const maxStudioErrorRunes = 512

// studioErrorDetail reads the detail of a Studio error: a sentence, or the
// list of fields that failed validation joined into one line, each as
// "params.task: Input should be …". It is empty when there is none.
func studioErrorDetail(detail json.RawMessage) string {
	if len(detail) == 0 {
		return ""
	}
	var sentence string
	if json.Unmarshal(detail, &sentence) == nil {
		return strings.TrimSpace(sentence)
	}
	var issues []any
	if json.Unmarshal(detail, &issues) != nil {
		return ""
	}
	parts := make([]string, 0, len(issues))
	for _, issue := range issues {
		switch issue := issue.(type) {
		case string:
			parts = append(parts, issue)
		case map[string]any:
			msg, _ := issue["msg"].(string)
			if msg == "" {
				continue
			}
			if field := errorField(issue["loc"]); field != "" {
				msg = field + ": " + msg
			}
			parts = append(parts, msg)
		}
	}
	return strings.Join(parts, "; ")
}

// errorField names the field a validation issue is about, from where the
// issue says it is: "body", "params" and "task" becomes "body.params.task".
func errorField(loc any) string {
	at, _ := loc.([]any)
	var field []string
	for _, one := range at {
		if s, ok := one.(string); ok && s != "" {
			field = append(field, s)
		}
	}
	return strings.Join(field, ".")
}
