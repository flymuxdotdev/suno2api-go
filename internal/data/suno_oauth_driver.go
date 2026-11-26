package data

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aapeli/suno2api-go/internal/biz"

	fhttp "github.com/bogdanfinn/fhttp"
	"github.com/go-kratos/kratos/v3/log"
	"github.com/google/uuid"
)

const (
	sunoStudioTimeout          = 120 * time.Second
	maxSunoGatewayResponseSize = 10 << 20 // 10 MiB
	sunoMaxCiphertextBytes     = 80 << 20 // 80 MiB
	sunoMaxUploadErrorBytes    = 4096

	sunoDefaultMV = "chirp-hawk"
	sunoMiniMV    = "chirp-goose"
	sunoWildMV    = "chirp-hawk-wild"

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
	doerFactory   func(proxyURL *url.URL) (sunoDoer, error)
	// allowAnyUploadHost is only set in unit tests targeting httptest servers.
	allowAnyUploadHost bool
	// Pacing of the voice enrolment calls. Zero means the defaults, which
	// follow Suno's web app; tests shorten them.
	voiceStemDelay time.Duration
	voicePollEvery time.Duration

	// memKV is an in-memory fallback used only in unit tests when data == nil.
	memMu sync.Mutex
	memKV map[string][]byte

	directOnce sync.Once
	directDoer sunoDoer
	directErr  error

	directNoRedirectOnce sync.Once
	directNoRedirectDoer sunoDoer
	directNoRedirectErr  error
}

// NewSunoDrivers returns the registered upstream Suno drivers (oauth primary).
func NewSunoDrivers(d *Data, store biz.ObjectStore, captcha *biz.CaptchaSolver) []biz.SunoDriver {
	drv := newSunoOAuthDriver(defaultStudioBaseURL, captcha, nil)
	drv.data = d
	drv.store = store
	return []biz.SunoDriver{drv}
}

func newSunoOAuthDriver(studioBaseURL string, captcha *biz.CaptchaSolver, factory func(proxyURL *url.URL) (sunoDoer, error)) *sunoOAuthDriver {
	return &sunoOAuthDriver{
		studioBaseURL: strings.TrimRight(studioBaseURL, "/"),
		timeout:       sunoStudioTimeout,
		captcha:       captcha,
		doerFactory:   factory,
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

func (d *sunoOAuthDriver) doerFor(proxyURL *url.URL) (sunoDoer, error) {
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

func (d *sunoOAuthDriver) noRedirectDoerFor(proxyURL *url.URL) (sunoDoer, error) {
	if d.doerFactory != nil {
		return d.doerFactory(proxyURL)
	}
	if proxyURL == nil {
		d.directNoRedirectOnce.Do(func() {
			d.directNoRedirectDoer, d.directNoRedirectErr = newSunoTLSClientNoRedirect(nil, d.timeout)
		})
		return d.directNoRedirectDoer, d.directNoRedirectErr
	}
	return newSunoTLSClientNoRedirect(proxyURL, d.timeout)
}

func (d *sunoOAuthDriver) Forward(ctx context.Context, in biz.SunoUpstreamRequest) (*biz.SunoUpstreamResponse, error) {
	ctx = withSunoAnonID(ctx, in.Account)
	path := strings.TrimRight(strings.TrimSpace(in.Path), "/")
	segs := splitV0Path(path)

	switch {
	case in.Method == http.MethodPost && path == "/v0/audio":
		return d.handleCreateAudio(ctx, in)
	case in.Method == http.MethodPost && path == "/v0/sounds":
		return d.handleCreateSounds(ctx, in)
	case in.Method == http.MethodPost && path == "/v0/speech":
		return d.handleCreateSpeech(ctx, in)
	case in.Method == http.MethodPost && path == "/v0/audio/uploads":
		return d.handleUploadAudio(ctx, in)
	case in.Method == http.MethodPost && path == "/v0/audio/upload-sessions":
		return d.handleCreateUploadSession(ctx, in)
	case in.Method == http.MethodPost && path == "/v0/midi/uploads":
		return d.handleCreateMIDIUpload(ctx, in)

	// /v0/audio/upload-sessions/{id}/complete
	case len(segs) == 5 && segs[0] == "v0" && segs[1] == "audio" && segs[2] == "upload-sessions" && segs[4] == "complete":
		if in.Method == http.MethodPost {
			return d.handleCompleteUploadSession(ctx, in, segs[3])
		}

	// /v0/midi/uploads/{id}/complete
	case len(segs) == 5 && segs[0] == "v0" && segs[1] == "midi" && segs[2] == "uploads" && segs[4] == "complete":
		if in.Method == http.MethodPost {
			return d.handleCompleteMIDIUpload(ctx, in, segs[3])
		}

	// /v0/audio/{id}
	case len(segs) == 3 && segs[0] == "v0" && segs[1] == "audio":
		clipID := segs[2]
		switch in.Method {
		case http.MethodGet:
			return d.handleGetAudio(ctx, in, clipID)
		case http.MethodPatch:
			return d.handlePatchAudio(ctx, in, clipID)
		}

	// /v0/audio/{id}/stems/{group_id}
	case len(segs) == 5 && segs[0] == "v0" && segs[1] == "audio" && segs[3] == "stems":
		if in.Method == http.MethodGet {
			return d.handleGetStems(ctx, in, segs[2], segs[4])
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
		case in.Method == http.MethodPost && sub == "stems":
			return d.handleCreateStems(ctx, in, clipID)
		case in.Method == http.MethodPost && sub == "midi":
			return d.handleCreateMIDI(ctx, in, clipID)
		case in.Method == http.MethodGet && sub == "analysis":
			return d.handleGetAudioAnalysis(ctx, in, clipID)
		case in.Method == http.MethodGet && sub == "lyrics-alignment":
			return d.handleLyricsAlignment(ctx, in, clipID)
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
		return nil, "", fmt.Errorf("suno oauth fetch audio: empty audio url")
	}
	doer, err := d.doerFor(in.ProxyURL)
	if err != nil {
		return nil, "", err
	}

	raw, err := d.getCiphertext(ctx, doer, audioURL)
	if err != nil {
		return nil, "", err
	}
	// If upstream served a plaintext audio file directly, no mango/rights needed.
	if ct, ok := detectAudioContentType(raw); ok {
		return raw, ct, nil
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
		return nil, "", fmt.Errorf("suno oauth fetch media: empty media url")
	}
	doer, err := d.doerFor(in.ProxyURL)
	if err != nil {
		return nil, "", err
	}
	req, err := fhttp.NewRequestWithContext(ctx, fhttp.MethodGet, mediaURL, nil)
	if err != nil {
		return nil, "", err
	}
	applyAndroidHeaders(req, "", "", sunoAnonIDFromContext(ctx))
	resp, err := doer.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := readSunoResponseBody(resp, sunoMaxCiphertextBytes+1)
	if err != nil {
		return nil, "", err
	}
	if len(body) > sunoMaxCiphertextBytes {
		return nil, "", fmt.Errorf("suno media body exceeds %d bytes", sunoMaxCiphertextBytes)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", fmt.Errorf("suno media download status=%d", resp.StatusCode)
	}
	return body, resp.Header.Get("Content-Type"), nil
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
func (d *sunoOAuthDriver) solveCaptcha(ctx context.Context, in biz.SunoUpstreamRequest, captchaVersion int) (token string, errResp *biz.SunoUpstreamResponse, err error) {
	ch := biz.CaptchaChallenge{
		Kind:        biz.CaptchaKindHCaptcha,
		WebsiteURL:  sunoWebsiteURL,
		WebsiteKey:  sunoHCaptchaSiteKey,
		IsInvisible: true,
		UserAgent:   sunoAndroidUA,
	}
	if in.ProxyURL != nil {
		ch.ProxyURL = in.ProxyURL.String()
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

	doer, err := d.doerFor(in.ProxyURL)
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

	genReq := buildBaseAndroidGenerate(in.Account, model, req.Title, req.NegativeStyle, req.Instrumental, captchaToken)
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
		MaxMode       bool               `json:"max_mode"`
		Duration      *int32             `json:"duration"`
		Controls      *v0ControlsRequest `json:"controls"`
	}
	if len(in.Body) > 0 {
		if err := json.Unmarshal(in.Body, &req); err != nil {
			return v0DriverError(http.StatusBadRequest, "invalid_request", "invalid JSON body"), nil
		}
	}

	doer, err := d.doerFor(in.ProxyURL)
	if err != nil {
		return nil, err
	}
	captchaToken, errResp, err := d.resolveCaptcha(ctx, doer, in)
	if err != nil || errResp != nil {
		return errResp, err
	}

	instrumental := strings.TrimSpace(req.Lyrics) == "" && strings.TrimSpace(in.PersonaID) == ""
	genReq := buildBaseAndroidGenerate(in.Account, req.Model, req.Title, req.NegativeStyle, instrumental, captchaToken)
	genReq.Metadata.CreateMode = "custom"
	genReq.IsRemix = true
	genReq.Task = "cover"
	genReq.CoverClipID = strings.TrimSpace(clipID)
	genReq.PersonaID = strings.TrimSpace(in.PersonaID)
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
		MaxMode       bool               `json:"max_mode"`
		Duration      *int32             `json:"duration"`
		Controls      *v0ControlsRequest `json:"controls"`
	}
	if len(in.Body) > 0 {
		if err := json.Unmarshal(in.Body, &req); err != nil {
			return v0DriverError(http.StatusBadRequest, "invalid_request", "invalid JSON body"), nil
		}
	}

	doer, err := d.doerFor(in.ProxyURL)
	if err != nil {
		return nil, err
	}
	captchaToken, errResp, err := d.resolveCaptcha(ctx, doer, in)
	if err != nil || errResp != nil {
		return errResp, err
	}

	genReq := buildBaseAndroidGenerate(in.Account, req.Model, req.Title, req.NegativeStyle, req.Instrumental && strings.TrimSpace(in.PersonaID) == "", captchaToken)
	genReq.Metadata.CreateMode = "custom"
	genReq.ContinueClipID = strings.TrimSpace(clipID)
	genReq.ContinueAt = req.ContinueAt
	// Studio refuses a continuation that names no task ("Inconsistent task
	// and generation params"); its own clips carry task "extend".
	genReq.Task = "extend"
	genReq.PersonaID = strings.TrimSpace(in.PersonaID)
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
	doer, err := d.doerFor(in.ProxyURL)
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
	var out studioClipInfo
	status, raw, err := d.doStudioJSON(ctx, doer, fhttp.MethodPost, "/api/generate/concat/v2/", in.AccessToken, studioBody, &out)
	if err != nil {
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
	return v0JSONResponse(http.StatusOK, map[string]any{
		"id":         id,
		"status":     normalizeStudioClipStatus(out.Status),
		"created_at": out.CreatedAt,
	}), nil
}

func (d *sunoOAuthDriver) handleCreateInfill(ctx context.Context, in biz.SunoUpstreamRequest, clipID string) (*biz.SunoUpstreamResponse, error) {
	var req struct {
		StartS        float64  `json:"start_s"`
		EndS          float64  `json:"end_s"`
		Lyrics        string   `json:"lyrics"`
		FullLyrics    string   `json:"full_lyrics"`
		Style         string   `json:"style"`
		NegativeStyle string   `json:"negative_style"`
		Title         string   `json:"title"`
		Model         string   `json:"model"`
		ContextStartS *float64 `json:"context_start_s"`
		ContextEndS   *float64 `json:"context_end_s"`
	}
	if err := json.Unmarshal(in.Body, &req); err != nil {
		return v0DriverError(http.StatusBadRequest, "invalid_request", "invalid JSON body"), nil
	}
	if req.StartS < 0 || req.EndS <= req.StartS {
		return v0DriverError(http.StatusBadRequest, "invalid_request", "end_s must be greater than start_s"), nil
	}
	doer, err := d.doerFor(in.ProxyURL)
	if err != nil {
		return nil, err
	}

	// Fetch source clip metadata so callers can omit title/style/full_lyrics
	// and so prompt matches the ±30s infill window.
	var srcClip *studioClipInfo
	if c, ferr := d.fetchStudioClip(ctx, doer, in.AccessToken, clipID); ferr == nil && c != nil {
		srcClip = c
	}

	title := strings.TrimSpace(req.Title)
	tags := strings.TrimSpace(req.Style)
	fullLyrics := strings.TrimSpace(req.FullLyrics)
	srcPrompt := ""
	srcDuration := 0.0
	if srcClip != nil {
		p, t, dSec := parseStudioClipMeta(srcClip.Metadata)
		srcPrompt = p
		srcDuration = dSec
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

	ctxStart := req.StartS - 30
	if ctxStart < 0 {
		ctxStart = 0
	}
	if req.ContextStartS != nil && *req.ContextStartS >= 0 {
		ctxStart = *req.ContextStartS
	}
	ctxEnd := req.EndS + 30
	if srcDuration > 0 && ctxEnd > srcDuration {
		ctxEnd = srcDuration
	}
	if req.ContextEndS != nil && *req.ContextEndS > req.EndS {
		ctxEnd = *req.ContextEndS
	}

	// Use aligned_lyrics/v3 word timestamps to slice the ±30s context window
	// around [start_s, end_s] with replacement lyrics substituted in.
	contextPrompt := fullLyrics
	if words := d.fetchAlignedWordsV3(ctx, doer, in.AccessToken, clipID, srcPrompt); len(words) > 0 {
		slicedCtx, _, _ := buildInfillPrompts(words, ctxStart, ctxEnd, req.StartS, req.EndS, req.Lyrics)
		if slicedCtx != "" {
			contextPrompt = slicedCtx
		}
	}
	if contextPrompt == "" {
		contextPrompt = srcPrompt
	}

	captchaToken, errResp, err := d.resolveCaptcha(ctx, doer, in)
	if err != nil || errResp != nil {
		return errResp, err
	}

	genReq := buildBaseAndroidGenerate(in.Account, req.Model, title, req.NegativeStyle, false, captchaToken)
	genReq.Task = "infill"
	genReq.Tags = tags
	genReq.Prompt = contextPrompt
	genReq.ContinueClipID = strings.TrimSpace(clipID)
	genReq.InfillStartS = &req.StartS
	genReq.InfillEndS = &req.EndS
	genReq.IsRemix = true
	return d.submitGenerate(ctx, doer, in, genReq, false)
}

type studioAlignedWord struct {
	Word   string  `json:"word"`
	StartS float64 `json:"start_s"`
	EndS   float64 `json:"end_s"`
}

func (d *sunoOAuthDriver) fetchAlignedWordsV3(ctx context.Context, doer sunoDoer, token, clipID, fallbackLyrics string) []studioAlignedWord {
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
	status, _, err = d.doStudioJSON(ctx, doer, fhttp.MethodPost, v3Path, token, map[string]any{
		"lyrics":              fallbackLyrics,
		"enable_augmentation": true,
	}, &resp)
	if err == nil && status >= 200 && status < 300 && len(resp.Alignment) > 0 {
		return resp.Alignment
	}
	return nil
}

// buildInfillPrompts slices aligned words into the ±30s context prompt and full
// continued_aligned_prompt, replacing words whose midpoint falls inside [startS, endS].
func buildInfillPrompts(words []studioAlignedWord, ctxStart, ctxEnd, startS, endS float64, replacement string) (contextPrompt, fullPrompt, origSection string) {
	var beforeCtx, ctxBefore, orig, ctxAfter, afterCtx strings.Builder
	for _, w := range words {
		mid := (w.StartS + w.EndS) / 2
		switch {
		case mid < ctxStart:
			beforeCtx.WriteString(w.Word)
		case mid < startS:
			ctxBefore.WriteString(w.Word)
		case mid <= endS:
			orig.WriteString(w.Word)
		case mid <= ctxEnd:
			ctxAfter.WriteString(w.Word)
		default:
			afterCtx.WriteString(w.Word)
		}
	}
	origSection = orig.String()
	midText := origSection
	if replacement != "" {
		midText = replacement
	}
	contextPrompt = strings.TrimSpace(ctxBefore.String() + midText + ctxAfter.String())
	fullPrompt = strings.TrimSpace(beforeCtx.String() + ctxBefore.String() + midText + ctxAfter.String() + afterCtx.String())
	return contextPrompt, fullPrompt, origSection
}

func (d *sunoOAuthDriver) handleCreateMashup(ctx context.Context, in biz.SunoUpstreamRequest, clipID string) (*biz.SunoUpstreamResponse, error) {
	var req struct {
		AdditionalAudioID string             `json:"additional_audio_id"`
		Style             string             `json:"style"`
		NegativeStyle     string             `json:"negative_style"`
		Lyrics            string             `json:"lyrics"`
		Title             string             `json:"title"`
		Model             string             `json:"model"`
		MaxMode           bool               `json:"max_mode"`
		Duration          *int32             `json:"duration"`
		Controls          *v0ControlsRequest `json:"controls"`
	}
	if len(in.Body) > 0 {
		if err := json.Unmarshal(in.Body, &req); err != nil {
			return v0DriverError(http.StatusBadRequest, "invalid_request", "invalid JSON body"), nil
		}
	}

	doer, err := d.doerFor(in.ProxyURL)
	if err != nil {
		return nil, err
	}
	captchaToken, errResp, err := d.resolveCaptcha(ctx, doer, in)
	if err != nil || errResp != nil {
		return errResp, err
	}

	genReq := buildBaseAndroidGenerate(in.Account, req.Model, req.Title, req.NegativeStyle, strings.TrimSpace(req.Lyrics) == "", captchaToken)
	genReq.Metadata.CreateMode = "custom"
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

	doer, err := d.doerFor(in.ProxyURL)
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
	genReq := buildBaseAndroidGenerate(in.Account, "", req.Title, "", true, captchaToken)
	genReq.Metadata.CreateMode = "simple"
	genReq.Task = "agentic_thinking"
	genReq.GptDescriptionPrompt = desc
	return d.submitGenerate(ctx, doer, in, genReq, true)
}

func (d *sunoOAuthDriver) handleCreateSpeech(ctx context.Context, in biz.SunoUpstreamRequest) (*biz.SunoUpstreamResponse, error) {
	var req struct {
		Script        string `json:"script"`
		Prompt        string `json:"prompt"`
		Style         string `json:"style"`
		NegativeStyle string `json:"negative_style"`
		Title         string `json:"title"`
		BackingMusic  *bool  `json:"backing_music"`
		VocalGender   string `json:"vocal_gender"`
		Duration      *int32 `json:"duration"`
	}
	if len(in.Body) > 0 {
		if err := json.Unmarshal(in.Body, &req); err != nil {
			return v0DriverError(http.StatusBadRequest, "invalid_request", "invalid JSON body"), nil
		}
	}

	doer, err := d.doerFor(in.ProxyURL)
	if err != nil {
		return nil, err
	}
	captchaToken, errResp, err := d.resolveCaptcha(ctx, doer, in)
	if err != nil || errResp != nil {
		return errResp, err
	}

	genReq := buildBaseAndroidGenerate(in.Account, "", req.Title, req.NegativeStyle, false, captchaToken)
	genReq.Metadata.IsSpeech = true
	genReq.Metadata.BackingMusic = req.BackingMusic
	genReq.Metadata.VocalGender = normalizeVocalGender(req.VocalGender)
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
// is solved and the submission made once more. When no token can be had the
// refusal is passed on as it is.
func (d *sunoOAuthDriver) postGenerate(ctx context.Context, doer sunoDoer, in biz.SunoUpstreamRequest, genReq *androidGenParams, out any) (int, []byte, error) {
	status, raw, err := d.doStudioJSON(ctx, doer, fhttp.MethodPost, "/api/generate/v2/", in.AccessToken, genReq, out)
	if err != nil || status != http.StatusUnprocessableEntity || genReq.Token != "" || !studioErrorIs(raw, "token_validation_failed") {
		return status, raw, err
	}
	log.Warn("suno studio refused a generation for want of a captcha token; solving one and submitting again")
	token, errResp, serr := d.solveCaptcha(ctx, in, 0)
	if serr != nil {
		return status, raw, serr
	}
	if errResp != nil {
		log.Warn("suno oauth captcha could not be solved for a refused generation", "status", errResp.StatusCode)
		return status, raw, nil
	}
	genReq.Token = token
	return d.doStudioJSON(ctx, doer, fhttp.MethodPost, "/api/generate/v2/", in.AccessToken, genReq, out)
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
	status, raw, err := d.postGenerate(ctx, doer, in, genReq, &out)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return passthroughStudioError(status, raw), nil
	}
	if len(out.Clips) == 0 {
		return v0DriverError(http.StatusBadGateway, "upstream_error", "Studio generate returned no clips"), nil
	}

	clipIDs := make([]string, 0, len(out.Clips))
	for _, c := range out.Clips {
		if id := strings.TrimSpace(c.ID); id != "" {
			clipIDs = append(clipIDs, id)
		}
	}
	primary := out.Clips[0]
	payload := map[string]any{
		"id":         primary.ID,
		"status":     normalizeStudioClipStatus(primary.Status),
		"created_at": primary.CreatedAt,
	}
	if includeClipIDs || len(clipIDs) > 1 {
		payload["clip_ids"] = clipIDs
	}
	return v0JSONResponse(http.StatusOK, payload), nil
}

// --- Feed / Patch / Lyrics Alignment / Stems ---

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
	status, _, err := d.doStudioJSON(ctx, doer, fhttp.MethodPost, "/api/feed/v3", token, body, &feed)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 || len(feed.Clips) == 0 {
		return nil, nil
	}
	return &feed.Clips[0], nil
}

func (d *sunoOAuthDriver) handleGetAudio(ctx context.Context, in biz.SunoUpstreamRequest, clipID string) (*biz.SunoUpstreamResponse, error) {
	doer, err := d.doerFor(in.ProxyURL)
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

func (d *sunoOAuthDriver) handlePatchAudio(ctx context.Context, in biz.SunoUpstreamRequest, clipID string) (*biz.SunoUpstreamResponse, error) {
	var req struct {
		Title   *string `json:"title"`
		Caption *string `json:"caption"`
		Lyrics  *string `json:"lyrics"`
	}
	if len(in.Body) > 0 {
		if err := json.Unmarshal(in.Body, &req); err != nil {
			return v0DriverError(http.StatusBadRequest, "invalid_request", "invalid JSON body"), nil
		}
	}
	doer, err := d.doerFor(in.ProxyURL)
	if err != nil {
		return nil, err
	}
	studioBody := map[string]any{}
	if req.Title != nil {
		studioBody["title"] = *req.Title
	}
	if req.Caption != nil {
		studioBody["caption"] = *req.Caption
	}
	if req.Lyrics != nil {
		studioBody["lyrics"] = *req.Lyrics
	}
	status, raw, err := d.doStudioJSON(ctx, doer, fhttp.MethodPost, "/api/gen/"+url.PathEscape(clipID)+"/set_metadata/", in.AccessToken, studioBody, nil)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return passthroughStudioError(status, raw), nil
	}
	out := map[string]any{"id": clipID}
	if req.Title != nil {
		out["title"] = *req.Title
	}
	if req.Caption != nil {
		out["caption"] = *req.Caption
	}
	if req.Lyrics != nil {
		out["lyrics"] = *req.Lyrics
	}
	return v0JSONResponse(http.StatusOK, out), nil
}

func (d *sunoOAuthDriver) handleLyricsAlignment(ctx context.Context, in biz.SunoUpstreamRequest, clipID string) (*biz.SunoUpstreamResponse, error) {
	doer, err := d.doerFor(in.ProxyURL)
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
					"enable_augmentation": true,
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
	outStatus := "complete"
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

// --- 4-Step Studio Audio Upload ---

type studioAudioUpload struct {
	ID     string            `json:"id"`
	URL    string            `json:"url"`
	Fields map[string]string `json:"fields"`
}

func (d *sunoOAuthDriver) handleUploadAudio(ctx context.Context, in biz.SunoUpstreamRequest) (*biz.SunoUpstreamResponse, error) {
	fileBytes, filename, err := parseIncomingMultipartAudio(in.ContentType, in.Body)
	if err != nil {
		return v0DriverError(http.StatusBadRequest, "invalid_request", err.Error()), nil
	}
	return d.uploadAudioBytes(ctx, in, fileBytes, filename)
}

func (d *sunoOAuthDriver) uploadAudioBytes(ctx context.Context, in biz.SunoUpstreamRequest, fileBytes []byte, filename string) (*biz.SunoUpstreamResponse, error) {
	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(filename)), ".")
	if ext != "mp3" && ext != "m4a" {
		if ct, ok := detectAudioContentType(fileBytes); ok && ct == "audio/mp4" {
			ext = "m4a"
		} else {
			ext = "mp3"
		}
	}
	if filename == "" {
		filename = "upload." + ext
	}

	doer, err := d.doerFor(in.ProxyURL)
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
		return passthroughStudioError(status, raw), nil
	}
	if strings.TrimSpace(upload.ID) == "" || strings.TrimSpace(upload.URL) == "" || len(upload.Fields) == 0 {
		return v0DriverError(http.StatusBadGateway, "upstream_error", "Studio audio upload response is incomplete"), nil
	}

	// Step 2: POST audio binary to S3 presigned form (no Suno Bearer).
	if err := d.uploadAudioToS3(ctx, in.ProxyURL, &upload, filename, fileBytes); err != nil {
		return v0DriverError(http.StatusBadGateway, "upload_failed", err.Error()), nil
	}

	// Step 3: Notify Studio that S3 upload finished.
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
		return passthroughStudioError(status, raw), nil
	}

	// Step 4: Initialize uploaded clip to obtain clip_id.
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
		return passthroughStudioError(status, raw), nil
	}
	clipID := strings.TrimSpace(initResp.ClipID)
	if clipID == "" {
		return v0DriverError(http.StatusBadGateway, "upstream_error", "Studio initialize-clip returned empty clip_id"), nil
	}
	return v0JSONResponse(http.StatusOK, map[string]any{
		"id":         clipID,
		"status":     "complete",
		"created_at": time.Now().UTC().Format(time.RFC3339),
	}), nil
}

func (d *sunoOAuthDriver) uploadAudioToS3(ctx context.Context, proxyURL *url.URL, upload *studioAudioUpload, filename string, audio []byte) error {
	parsed, err := url.Parse(upload.URL)
	if err != nil {
		return fmt.Errorf("invalid upload URL")
	}
	if !d.allowAnyUploadHost && (parsed.Scheme != "https" || !strings.EqualFold(parsed.Hostname(), sunoUploadS3Host)) {
		return fmt.Errorf("disallowed upload host %q", parsed.Hostname())
	}

	doer, err := d.noRedirectDoerFor(proxyURL)
	if err != nil {
		return err
	}

	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if err := writeS3UploadFields(form, upload.Fields); err != nil {
		return err
	}
	fileType := strings.TrimSpace(upload.Fields["Content-Type"])
	if fileType == "" {
		fileType = "application/octet-stream"
	}
	hdr := make(textproto.MIMEHeader)
	hdr.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename="%s"`, s3QuoteEscaper.Replace(filename)))
	hdr.Set("Content-Type", fileType)
	part, err := form.CreatePart(hdr)
	if err != nil {
		return err
	}
	if _, err := part.Write(audio); err != nil {
		return err
	}
	if err := form.Close(); err != nil {
		return err
	}

	postURL := upload.URL
	var resp *fhttp.Response
	for hop := 0; hop < 3; hop++ {
		req, err := fhttp.NewRequestWithContext(ctx, fhttp.MethodPost, postURL, bytes.NewReader(body.Bytes()))
		if err != nil {
			return err
		}
		applyAndroidHeaders(req, form.FormDataContentType(), "", sunoAnonIDFromContext(ctx))
		req.ContentLength = int64(body.Len())
		resp, err = doer.Do(req)
		if err != nil {
			return err
		}
		if resp.StatusCode == http.StatusTemporaryRedirect || resp.StatusCode == http.StatusPermanentRedirect {
			loc := strings.TrimSpace(resp.Header.Get("Location"))
			_ = resp.Body.Close()
			resp = nil
			next, lerr := url.Parse(loc)
			if lerr != nil || loc == "" {
				return fmt.Errorf("s3 upload redirected without Location")
			}
			if !next.IsAbs() {
				base, _ := url.Parse(postURL)
				next = base.ResolveReference(next)
			}
			if !d.allowAnyUploadHost && (next.Scheme != "https" || !allowedSunoS3Host(next.Hostname())) {
				return fmt.Errorf("s3 upload redirect to disallowed host %q", next.Hostname())
			}
			postURL = next.String()
			continue
		}
		break
	}
	if resp == nil {
		return fmt.Errorf("s3 upload returned no response")
	}
	defer func() { _ = resp.Body.Close() }()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, sunoMaxUploadErrorBytes))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("s3 upload status=%d body=%s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	return nil
}

// --- Studio Low-Level HTTP Helpers ---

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
		return studioRights{}, fmt.Errorf("suno mango/rights status=%d body=%s", status, strings.TrimSpace(string(raw)))
	}
	if strings.TrimSpace(out.Key) == "" || strings.TrimSpace(out.IV) == "" {
		return studioRights{}, fmt.Errorf("suno mango/rights returned empty key or iv")
	}
	return out, nil
}

func (d *sunoOAuthDriver) getCiphertext(ctx context.Context, doer sunoDoer, rawURL string) ([]byte, error) {
	req, err := fhttp.NewRequestWithContext(ctx, fhttp.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	applyAndroidHeaders(req, "", "", sunoAnonIDFromContext(ctx))
	resp, err := doer.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := readSunoResponseBody(resp, sunoMaxCiphertextBytes+1)
	if err != nil {
		return nil, err
	}
	if len(body) > sunoMaxCiphertextBytes {
		return nil, fmt.Errorf("suno audio body exceeds %d bytes", sunoMaxCiphertextBytes)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("suno audio download status=%d", resp.StatusCode)
	}
	if len(body) == 0 {
		return nil, fmt.Errorf("suno audio download returned empty body")
	}
	return body, nil
}

func (d *sunoOAuthDriver) doStudioJSON(ctx context.Context, doer sunoDoer, method, path, bearer string, body any, out any) (int, []byte, error) {
	var reqBody io.Reader
	var contentType string
	if body != nil {
		enc, err := encodeJSONNoEscapeHTML(body)
		if err != nil {
			return 0, nil, err
		}
		reqBody = bytes.NewReader(enc)
		contentType = "application/json"
	}
	req, err := fhttp.NewRequestWithContext(ctx, method, d.studioBaseURL+path, reqBody)
	if err != nil {
		return 0, nil, err
	}
	applyAndroidHeaders(req, contentType, bearer, sunoAnonIDFromContext(ctx))

	resp, err := doer.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	respBody, err := readSunoResponseBody(resp, maxSunoGatewayResponseSize)
	if err != nil {
		return 0, nil, err
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 && out != nil && len(respBody) > 0 {
		if err := json.Unmarshal(respBody, out); err != nil {
			return resp.StatusCode, respBody, fmt.Errorf("decode studio %s: %w", path, err)
		}
	}
	return resp.StatusCode, respBody, nil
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

func buildBaseAndroidGenerate(acc *biz.SunoAccount, model, title, negTags string, instrumental bool, captchaToken string) *androidGenParams {
	accID := uuid.Nil
	var userTier string
	if acc != nil {
		accID = acc.ID
		if acc.Billing != nil {
			userTier = strings.TrimSpace(acc.Billing.PlanID)
		}
	}
	if userTier == "" {
		userTier = uuid.NewSHA1(sunoUserTierNamespace, []byte("suno-account:"+accID.String())).String()
	}
	return &androidGenParams{
		MV:               mapV0ModelToStudioMV(model),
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

func mapV0ModelToStudioMV(model string) string {
	m := strings.ToLower(strings.TrimSpace(model))
	switch m {
	case "", "auto", "v6":
		return sunoDefaultMV
	case "v6-mini":
		return sunoMiniMV
	case "v6-wild":
		return sunoWildMV
	default:
		if strings.HasPrefix(m, "chirp-") {
			return m
		}
		return sunoDefaultMV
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

func parseIncomingMultipartAudio(contentType string, body []byte) ([]byte, string, error) {
	_, params, err := mime.ParseMediaType(contentType)
	if err != nil || params["boundary"] == "" {
		return nil, "", fmt.Errorf("invalid multipart content-type")
	}
	mr := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	for {
		p, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, "", fmt.Errorf("read multipart upload: %w", err)
		}
		if p.FormName() == "file" {
			data, rerr := io.ReadAll(p)
			_ = p.Close()
			if rerr != nil {
				return nil, "", rerr
			}
			return data, strings.TrimSpace(p.FileName()), nil
		}
		_ = p.Close()
	}
	return nil, "", fmt.Errorf(`multipart field "file" is required`)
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

var s3QuoteEscaper = strings.NewReplacer("\\", "\\\\", `"`, `\"`)

func allowedSunoS3Host(host string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	return host == sunoUploadS3Host ||
		strings.HasSuffix(host, ".s3.amazonaws.com") ||
		(strings.Contains(host, ".s3.") && strings.HasSuffix(host, ".amazonaws.com"))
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
