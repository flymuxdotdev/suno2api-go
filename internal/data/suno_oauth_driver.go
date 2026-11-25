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
	"unicode/utf8"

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

	sunoTokenProviderHCaptcha  = 1
	sunoTokenProviderTurnstile = 2

	sunoHCaptchaSiteKey  = "d65453de-3f1a-4aac-9366-a0f06e52b2ce"
	sunoTurnstileSiteKey = "0x4AAAAAADI7xDNyj-3LcIbi"
	sunoWebsiteURL       = "https://suno.com/create"

	sunoUploadS3Host = "suno-uploads.s3.amazonaws.com"
)

var sunoUserTierNamespace = uuid.MustParse("6ba7b810-9dad-11d1-80b4-00c04fd430c8")

type sunoOAuthDriver struct {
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

	directOnce sync.Once
	directDoer sunoDoer
	directErr  error
}

// NewSunoDrivers returns the registered upstream Suno drivers (oauth primary).
func NewSunoDrivers(captcha *biz.CaptchaSolver) []biz.SunoDriver {
	return []biz.SunoDriver{
		newSunoOAuthDriver(defaultStudioBaseURL, captcha, nil),
	}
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

func (d *sunoOAuthDriver) Forward(ctx context.Context, in biz.SunoUpstreamRequest) (*biz.SunoUpstreamResponse, error) {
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

	// /v0/audio/{id}
	case len(segs) == 3 && segs[0] == "v0" && segs[1] == "audio":
		clipID := segs[2]
		switch in.Method {
		case http.MethodGet:
			return d.handleGetAudio(ctx, in, clipID)
		case http.MethodPatch:
			return d.handlePatchAudio(ctx, in, clipID)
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

// --- Studio Generation & Captcha ---

type studioGenerateRequest struct {
	Token          string `json:"token"`
	TokenProvider  *int   `json:"token_provider"`
	GenerationType string `json:"generation_type"`
	Title          string `json:"title"`
	Prompt         string `json:"prompt"`
	Tags           string `json:"tags"`
	NegativeTags   string `json:"negative_tags"`
	MV             string `json:"mv"`

	MakeInstrumental *bool                  `json:"make_instrumental,omitempty"`
	Metadata         studioGenerateMetadata `json:"metadata"`
	OverrideFields   []any                  `json:"override_fields"`

	CoverClipID            *string  `json:"cover_clip_id"`
	CoverStartSeconds      *float64 `json:"cover_start_s"`
	CoverEndSeconds        *float64 `json:"cover_end_s"`
	PersonaID              *string  `json:"persona_id"`
	ArtistClipID           *string  `json:"artist_clip_id"`
	ArtistStartSeconds     *float64 `json:"artist_start_s"`
	ArtistEndSeconds       *float64 `json:"artist_end_s"`
	ContinueClipID         *string  `json:"continue_clip_id"`
	ContinuedAlignedPrompt *string  `json:"continued_aligned_prompt"`
	ContinueAtSeconds      *float64 `json:"continue_at"`
	MashupClipIDs          []string `json:"mashup_clip_ids,omitempty"`
	InfillContextStartS    *float64 `json:"infill_context_start_s,omitempty"`
	InfillContextEndS      *float64 `json:"infill_context_end_s,omitempty"`
	InfillStartS           *float64 `json:"infill_start_s,omitempty"`
	InfillEndS             *float64 `json:"infill_end_s,omitempty"`
	InfillDurS             *float64 `json:"infill_dur_s,omitempty"`

	TransactionUUID       string  `json:"transaction_uuid"`
	LyricsProjectID       string  `json:"lyrics_project_id,omitempty"`
	UserUploadedImagesB64 *string `json:"user_uploaded_images_b64"`
	Task                  string  `json:"task,omitempty"`
	GptDescriptionPrompt  string  `json:"gpt_description_prompt,omitempty"`
}

type studioGenerateMetadata struct {
	CreateMode                 string                `json:"create_mode"`
	IsMaxMode                  bool                  `json:"is_max_mode"`
	IsMumble                   bool                  `json:"is_mumble"`
	WebClientPathname          string                `json:"web_client_pathname"`
	UserTier                   string                `json:"user_tier"`
	CreateSessionToken         string                `json:"create_session_token"`
	DisableVolumeNormalization bool                  `json:"disable_volume_normalization"`
	IsRemix                    bool                  `json:"is_remix,omitempty"`
	InfillLyrics               string                `json:"infill_lyrics,omitempty"`
	LyricsUpdated              *bool                 `json:"lyrics_updated,omitempty"`
	VocalGender                string                `json:"vocal_gender,omitempty"`
	ControlSliders             *studioControlSliders `json:"control_sliders,omitempty"`
}

type studioControlSliders struct {
	Weirdness   *float64 `json:"weirdness_constraint,omitempty"`
	StyleWeight *float64 `json:"style_weight,omitempty"`
}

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

func (d *sunoOAuthDriver) resolveCaptcha(ctx context.Context, doer sunoDoer, in biz.SunoUpstreamRequest) (token string, provider *int, errResp *biz.SunoUpstreamResponse, err error) {
	var checkResp struct {
		Required       bool `json:"required"`
		CaptchaVersion int  `json:"captcha_version"`
	}
	status, raw, doErr := d.doStudioJSON(ctx, doer, fhttp.MethodPost, "/api/c/check", in.AccessToken, map[string]string{"ctype": "generation"}, &checkResp)
	if doErr != nil {
		return "", nil, nil, doErr
	}
	if status < 200 || status >= 300 {
		return "", nil, passthroughStudioError(status, raw), nil
	}
	if !checkResp.Required {
		return "", nil, nil, nil
	}

	ch := biz.CaptchaChallenge{
		WebsiteURL: sunoWebsiteURL,
	}
	if in.ProxyURL != nil {
		ch.ProxyURL = in.ProxyURL.String()
	}
	provID := sunoTokenProviderHCaptcha
	if checkResp.CaptchaVersion == sunoTokenProviderTurnstile {
		ch.Kind = biz.CaptchaKindTurnstile
		ch.WebsiteKey = sunoTurnstileSiteKey
		provID = sunoTokenProviderTurnstile
	} else {
		ch.Kind = biz.CaptchaKindHCaptcha
		ch.WebsiteKey = sunoHCaptchaSiteKey
		ch.IsInvisible = true
		ch.UserAgent = sunoChromeUA
	}

	if d.captcha == nil {
		return "", nil, v0DriverError(http.StatusServiceUnavailable, "captcha_required", "Upstream requires CAPTCHA but captcha solver is not configured"), nil
	}
	biz.NotifyDriverStage(ctx, "captcha", fmt.Sprintf("Solving %s challenge", ch.Kind))
	sol, serr := d.captcha.Solve(ctx, ch)
	if serr != nil {
		if errors.Is(serr, biz.ErrCaptchaDisabled) {
			return "", nil, v0DriverError(http.StatusServiceUnavailable, "captcha_required", "Upstream requires CAPTCHA but captcha solver is disabled"), nil
		}
		log.Warn("suno oauth captcha solve failed", "kind", ch.Kind, "captcha_version", checkResp.CaptchaVersion, "err", serr)
		return "", nil, v0DriverError(http.StatusServiceUnavailable, "captcha_solve_failed", "Failed to solve upstream CAPTCHA"), nil
	}
	return sol.Token, &provID, nil, nil
}

func (d *sunoOAuthDriver) handleCreateAudio(ctx context.Context, in biz.SunoUpstreamRequest) (*biz.SunoUpstreamResponse, error) {
	var req struct {
		Description   string `json:"description"`
		Style         string `json:"style"`
		NegativeStyle string `json:"negative_style"`
		Lyrics        string `json:"lyrics"`
		Title         string `json:"title"`
		Model         string `json:"model"`
		Instrumental  bool   `json:"instrumental"`
		MaxMode       bool   `json:"max_mode"`
		VocalGender   string `json:"vocal_gender"`
		Controls      *struct {
			Weirdness      *float64 `json:"weirdness"`
			StyleInfluence *float64 `json:"style_influence"`
		} `json:"controls"`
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
	captchaToken, captchaProvider, errResp, err := d.resolveCaptcha(ctx, doer, in)
	if err != nil || errResp != nil {
		return errResp, err
	}

	desc := strings.TrimSpace(req.Description)
	style := strings.TrimSpace(req.Style)
	lyrics := strings.TrimSpace(req.Lyrics)
	isSimple := desc != "" && style == "" && lyrics == ""

	genReq := buildBaseStudioGenerate(in.Account, req.Model, req.Title, req.NegativeStyle, req.Instrumental, req.MaxMode, captchaToken, captchaProvider)
	switch strings.ToLower(strings.TrimSpace(req.VocalGender)) {
	case "m", "male":
		genReq.Metadata.VocalGender = "m"
	case "f", "female":
		genReq.Metadata.VocalGender = "f"
	}
	if req.Controls != nil && (req.Controls.Weirdness != nil || req.Controls.StyleInfluence != nil) {
		genReq.Metadata.ControlSliders = &studioControlSliders{
			Weirdness:   req.Controls.Weirdness,
			StyleWeight: req.Controls.StyleInfluence,
		}
	}
	if isSimple {
		genReq.Metadata.CreateMode = "simple"
		genReq.Task = "agentic_thinking"
		genReq.GptDescriptionPrompt = desc
	} else {
		genReq.Metadata.CreateMode = "custom"
		genReq.Prompt = lyrics
		genReq.Tags = style
		if lyrics != "" {
			if projID := d.tryCreateLyricsProject(ctx, doer, in.AccessToken, style, lyrics); projID != "" {
				genReq.LyricsProjectID = projID
			}
		}
	}

	// A voice persona sings the lyrics: no cover or continuation clip is
	// involved, so those stay null. Custom mode with task "vox" is the
	// combination Suno's own client sends; simple mode keeps its task.
	if personaID := strings.TrimSpace(in.PersonaID); personaID != "" {
		if !isSimple {
			genReq.Task = "vox"
		}
		genReq.PersonaID = &personaID
	}

	return d.submitGenerate(ctx, doer, in.AccessToken, genReq, false)
}

func (d *sunoOAuthDriver) handleCreateCover(ctx context.Context, in biz.SunoUpstreamRequest, clipID string) (*biz.SunoUpstreamResponse, error) {
	var req struct {
		Style         string `json:"style"`
		NegativeStyle string `json:"negative_style"`
		Lyrics        string `json:"lyrics"`
		Title         string `json:"title"`
		Model         string `json:"model"`
		MaxMode       bool   `json:"max_mode"`
		Controls      *struct {
			Weirdness      *float64 `json:"weirdness"`
			StyleInfluence *float64 `json:"style_influence"`
		} `json:"controls"`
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
	captchaToken, captchaProvider, errResp, err := d.resolveCaptcha(ctx, doer, in)
	if err != nil || errResp != nil {
		return errResp, err
	}

	instrumental := strings.TrimSpace(req.Lyrics) == ""
	genReq := buildBaseStudioGenerate(in.Account, req.Model, req.Title, req.NegativeStyle, instrumental, req.MaxMode, captchaToken, captchaProvider)
	genReq.Metadata.CreateMode = "custom"
	genReq.Metadata.IsRemix = true
	genReq.Task = "cover"
	cid := strings.TrimSpace(clipID)
	genReq.CoverClipID = &cid
	genReq.Prompt = strings.TrimSpace(req.Lyrics)
	genReq.Tags = strings.TrimSpace(req.Style)
	if req.Controls != nil && (req.Controls.Weirdness != nil || req.Controls.StyleInfluence != nil) {
		genReq.Metadata.ControlSliders = &studioControlSliders{
			Weirdness:   req.Controls.Weirdness,
			StyleWeight: req.Controls.StyleInfluence,
		}
	}
	return d.submitGenerate(ctx, doer, in.AccessToken, genReq, false)
}

func (d *sunoOAuthDriver) handleCreateExtension(ctx context.Context, in biz.SunoUpstreamRequest, clipID string) (*biz.SunoUpstreamResponse, error) {
	var req struct {
		ContinueAt    *float64 `json:"continue_at"`
		Style         string   `json:"style"`
		NegativeStyle string   `json:"negative_style"`
		Lyrics        string   `json:"lyrics"`
		Title         string   `json:"title"`
		Model         string   `json:"model"`
		Instrumental  bool     `json:"instrumental"`
		MaxMode       bool     `json:"max_mode"`
		Controls      *struct {
			Weirdness      *float64 `json:"weirdness"`
			StyleInfluence *float64 `json:"style_influence"`
		} `json:"controls"`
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
	captchaToken, captchaProvider, errResp, err := d.resolveCaptcha(ctx, doer, in)
	if err != nil || errResp != nil {
		return errResp, err
	}

	genReq := buildBaseStudioGenerate(in.Account, req.Model, req.Title, req.NegativeStyle, req.Instrumental, req.MaxMode, captchaToken, captchaProvider)
	genReq.Metadata.CreateMode = "custom"
	cid := strings.TrimSpace(clipID)
	genReq.ContinueClipID = &cid
	genReq.ContinueAtSeconds = req.ContinueAt
	genReq.Prompt = strings.TrimSpace(req.Lyrics)
	genReq.Tags = strings.TrimSpace(req.Style)
	if req.Controls != nil && (req.Controls.Weirdness != nil || req.Controls.StyleInfluence != nil) {
		genReq.Metadata.ControlSliders = &studioControlSliders{
			Weirdness:   req.Controls.Weirdness,
			StyleWeight: req.Controls.StyleInfluence,
		}
	}
	return d.submitGenerate(ctx, doer, in.AccessToken, genReq, false)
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
		LyricsUpdated *bool    `json:"lyrics_updated"`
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
	// and so prompt / continued_aligned_prompt match Suno web's exact infill window.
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
	dur := req.EndS - req.StartS

	// Use aligned_lyrics/v3 word timestamps to slice:
	//   - prompt: lyrics inside [ctxStart, ctxEnd] with [start_s, end_s] replaced
	//   - continued_aligned_prompt: full lyrics with [start_s, end_s] replaced
	//   - metadata.infill_lyrics: replacement lyrics (or original slice if omitted)
	contextPrompt := fullLyrics
	continuedPrompt := fullLyrics
	infillLyrics := req.Lyrics
	origSection := ""
	if words := d.fetchAlignedWordsV3(ctx, doer, in.AccessToken, clipID, srcPrompt); len(words) > 0 {
		slicedCtx, slicedFull, orig := buildInfillPrompts(words, ctxStart, ctxEnd, req.StartS, req.EndS, req.Lyrics)
		origSection = orig
		if slicedCtx != "" {
			contextPrompt = slicedCtx
		}
		if strings.TrimSpace(req.FullLyrics) == "" && slicedFull != "" {
			continuedPrompt = slicedFull
		}
		if infillLyrics == "" {
			infillLyrics = orig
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

	captchaToken, captchaProvider, errResp, err := d.resolveCaptcha(ctx, doer, in)
	if err != nil || errResp != nil {
		return errResp, err
	}

	contID := clipID
	alignedPrompt := continuedPrompt
	genReq := buildBaseStudioGenerate(in.Account, req.Model, title, req.NegativeStyle, false, false, captchaToken, captchaProvider)
	genReq.Task = "infill"
	genReq.MakeInstrumental = nil
	genReq.Tags = tags
	genReq.Prompt = contextPrompt
	genReq.ContinueClipID = &contID
	genReq.ContinuedAlignedPrompt = &alignedPrompt
	genReq.InfillStartS = &req.StartS
	genReq.InfillEndS = &req.EndS
	genReq.InfillDurS = &dur
	genReq.InfillContextStartS = &ctxStart
	genReq.InfillContextEndS = &ctxEnd
	genReq.Metadata.WebClientPathname = "/edit-legacy/" + clipID
	genReq.Metadata.IsRemix = true
	genReq.Metadata.InfillLyrics = infillLyrics
	genReq.Metadata.LyricsUpdated = &lyricsUpdated
	return d.submitGenerate(ctx, doer, in.AccessToken, genReq, false)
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
		AdditionalAudioID string `json:"additional_audio_id"`
		Style             string `json:"style"`
		NegativeStyle     string `json:"negative_style"`
		Lyrics            string `json:"lyrics"`
		Title             string `json:"title"`
		Model             string `json:"model"`
		MaxMode           bool   `json:"max_mode"`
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
	captchaToken, captchaProvider, errResp, err := d.resolveCaptcha(ctx, doer, in)
	if err != nil || errResp != nil {
		return errResp, err
	}

	genReq := buildBaseStudioGenerate(in.Account, req.Model, req.Title, req.NegativeStyle, strings.TrimSpace(req.Lyrics) == "", req.MaxMode, captchaToken, captchaProvider)
	genReq.Metadata.CreateMode = "custom"
	genReq.Metadata.IsRemix = true
	genReq.Task = "mashup"
	genReq.MashupClipIDs = []string{strings.TrimSpace(clipID), strings.TrimSpace(req.AdditionalAudioID)}
	genReq.Prompt = strings.TrimSpace(req.Lyrics)
	genReq.Tags = strings.TrimSpace(req.Style)
	return d.submitGenerate(ctx, doer, in.AccessToken, genReq, false)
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
	captchaToken, captchaProvider, errResp, err := d.resolveCaptcha(ctx, doer, in)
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
	genReq := buildBaseStudioGenerate(in.Account, "", req.Title, "", true, false, captchaToken, captchaProvider)
	genReq.Metadata.CreateMode = "simple"
	genReq.Task = "agentic_thinking"
	genReq.GptDescriptionPrompt = desc
	return d.submitGenerate(ctx, doer, in.AccessToken, genReq, true)
}

func (d *sunoOAuthDriver) handleCreateSpeech(ctx context.Context, in biz.SunoUpstreamRequest) (*biz.SunoUpstreamResponse, error) {
	var req struct {
		Script        string `json:"script"`
		Prompt        string `json:"prompt"`
		Style         string `json:"style"`
		NegativeStyle string `json:"negative_style"`
		Title         string `json:"title"`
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
	captchaToken, captchaProvider, errResp, err := d.resolveCaptcha(ctx, doer, in)
	if err != nil || errResp != nil {
		return errResp, err
	}

	genReq := buildBaseStudioGenerate(in.Account, "", req.Title, req.NegativeStyle, false, false, captchaToken, captchaProvider)
	if script := strings.TrimSpace(req.Script); script != "" {
		genReq.Metadata.CreateMode = "custom"
		genReq.Prompt = script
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
	return d.submitGenerate(ctx, doer, in.AccessToken, genReq, false)
}

func (d *sunoOAuthDriver) submitGenerate(ctx context.Context, doer sunoDoer, bearer string, genReq *studioGenerateRequest, includeClipIDs bool) (*biz.SunoUpstreamResponse, error) {
	biz.NotifyDriverStage(ctx, "submitting", "Submitting generation request to Suno Studio")
	var out studioGenerateResponse
	status, raw, err := d.doStudioJSON(ctx, doer, fhttp.MethodPost, "/api/generate/v2-web/", bearer, genReq, &out)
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

func (d *sunoOAuthDriver) tryCreateLyricsProject(ctx context.Context, doer sunoDoer, bearer, tags, lyrics string) string {
	title := strings.TrimSpace(tags)
	if title == "" {
		title = strings.TrimSpace(lyrics)
	}
	if utf8.RuneCountInString(title) > 200 {
		title = string([]rune(title)[:200])
	}
	var created struct {
		ID string `json:"id"`
	}
	status, _, err := d.doStudioJSON(ctx, doer, fhttp.MethodPost, "/api/lyrics-projects", bearer, map[string]string{"title": title}, &created)
	if err != nil || status < 200 || status >= 300 || strings.TrimSpace(created.ID) == "" {
		return ""
	}
	body := lyrics
	if tags != "" && !strings.Contains(lyrics, "[Style of Music]") {
		body = "[Style of Music]\n" + strings.TrimRight(tags, "\n") + "\n\n" + lyrics
	}
	_, _, _ = d.doStudioJSON(ctx, doer, fhttp.MethodPost, "/api/lyrics-projects/"+url.PathEscape(created.ID)+"/flush", bearer, map[string]string{"lyrics": body}, nil)
	return created.ID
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
		studioBody["prompt"] = *req.Lyrics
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
	case "processing", "queued", "pending", "submitted":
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

func (d *sunoOAuthDriver) handleCreateStems(ctx context.Context, in biz.SunoUpstreamRequest, clipID string) (*biz.SunoUpstreamResponse, error) {
	var req struct {
		Mode string `json:"mode"`
	}
	if len(in.Body) > 0 {
		_ = json.Unmarshal(in.Body, &req)
	}
	doer, err := d.doerFor(in.ProxyURL)
	if err != nil {
		return nil, err
	}
	body := map[string]any{}
	if req.Mode == "twelve" {
		body["stem_type_id"] = 91
	}
	var out studioGenerateResponse
	status, raw, err := d.doStudioJSON(ctx, doer, fhttp.MethodPost, "/api/edit/stem/"+url.PathEscape(clipID), in.AccessToken, body, &out)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return passthroughStudioError(status, raw), nil
	}
	id := strings.TrimSpace(out.ID)
	if id == "" && len(out.Clips) > 0 {
		id = out.Clips[0].ID
	}
	return v0JSONResponse(http.StatusOK, map[string]any{
		"id":     id,
		"status": "submitted",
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
	if err := d.uploadAudioToS3(ctx, doer, &upload, filename, fileBytes); err != nil {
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
		"id":     clipID,
		"status": "complete",
	}), nil
}

func (d *sunoOAuthDriver) uploadAudioToS3(ctx context.Context, doer sunoDoer, upload *studioAudioUpload, filename string, audio []byte) error {
	parsed, err := url.Parse(upload.URL)
	if err != nil {
		return fmt.Errorf("invalid upload URL")
	}
	if !d.allowAnyUploadHost && (parsed.Scheme != "https" || !strings.EqualFold(parsed.Hostname(), sunoUploadS3Host)) {
		return fmt.Errorf("disallowed upload host %q", parsed.Hostname())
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

	resume := pauseSunoRedirects(doer)
	defer resume()

	postURL := upload.URL
	var resp *fhttp.Response
	for hop := 0; hop < 3; hop++ {
		req, err := fhttp.NewRequestWithContext(ctx, fhttp.MethodPost, postURL, bytes.NewReader(body.Bytes()))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", form.FormDataContentType())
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
	req.Header = sunoCiphertextHeaders()
	resp, err := doer.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, sunoMaxCiphertextBytes+1))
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
	if body != nil {
		enc, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		reqBody = bytes.NewReader(enc)
	}
	req, err := fhttp.NewRequestWithContext(ctx, method, d.studioBaseURL+path, reqBody)
	if err != nil {
		return 0, nil, err
	}
	req.Header = sunoStudioXHRHeaders(bearer, body != nil)

	resp, err := doer.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxSunoGatewayResponseSize))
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

func sunoStudioXHRHeaders(bearer string, hasBody bool) fhttp.Header {
	order := []string{"accept", "accept-language"}
	if hasBody {
		order = append(order, "content-type")
	}
	order = append(order,
		"authorization",
		"origin",
		"referer",
		"sec-ch-ua",
		"sec-ch-ua-mobile",
		"sec-ch-ua-platform",
		"sec-fetch-dest",
		"sec-fetch-mode",
		"sec-fetch-site",
		"user-agent",
	)
	h := fhttp.Header{
		"accept":             {"application/json"},
		"accept-language":    {"en-US,en;q=0.9"},
		"authorization":      {"Bearer " + bearer},
		"origin":             {"https://suno.com"},
		"referer":            {"https://suno.com/"},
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
	if hasBody {
		h["content-type"] = []string{"application/json"}
	}
	return h
}

func sunoCiphertextHeaders() fhttp.Header {
	return fhttp.Header{
		"accept":             {"*/*"},
		"accept-language":    {"en-US,en;q=0.9"},
		"origin":             {"https://suno.com"},
		"referer":            {"https://suno.com/"},
		"sec-ch-ua":          {sunoSecChUA},
		"sec-ch-ua-mobile":   {"?0"},
		"sec-ch-ua-platform": {`"macOS"`},
		"sec-fetch-dest":     {"empty"},
		"sec-fetch-mode":     {"cors"},
		"sec-fetch-site":     {"cross-site"},
		"user-agent":         {sunoChromeUA},

		fhttp.HeaderOrderKey: []string{
			"accept", "accept-language", "origin", "referer",
			"sec-ch-ua", "sec-ch-ua-mobile", "sec-ch-ua-platform",
			"sec-fetch-dest", "sec-fetch-mode", "sec-fetch-site", "user-agent",
		},
		fhttp.PHeaderOrderKey: {":method", ":authority", ":scheme", ":path"},
	}
}

// --- Pure Mapping Helpers ---

func buildBaseStudioGenerate(acc *biz.SunoAccount, model, title, negTags string, instrumental, maxMode bool, captchaToken string, captchaProvider *int) *studioGenerateRequest {
	accID := uuid.Nil
	if acc != nil {
		accID = acc.ID
	}
	inst := instrumental
	return &studioGenerateRequest{
		Token:            captchaToken,
		TokenProvider:    captchaProvider,
		GenerationType:   "TEXT",
		Title:            strings.TrimSpace(title),
		NegativeTags:     strings.TrimSpace(negTags),
		MV:               mapV0ModelToStudioMV(model),
		MakeInstrumental: &inst,
		Metadata: studioGenerateMetadata{
			CreateMode:         "custom",
			IsMaxMode:          maxMode,
			WebClientPathname:  "/create",
			UserTier:           uuid.NewSHA1(sunoUserTierNamespace, []byte("suno-account:"+accID.String())).String(),
			CreateSessionToken: uuid.NewString(),
		},
		OverrideFields:  []any{},
		TransactionUUID: uuid.NewString(),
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

type sunoRedirectController interface {
	SetFollowRedirect(bool)
	GetFollowRedirect() bool
}

func pauseSunoRedirects(doer sunoDoer) func() {
	c, ok := doer.(sunoRedirectController)
	if !ok {
		return func() {}
	}
	prev := c.GetFollowRedirect()
	c.SetFollowRedirect(false)
	return func() { c.SetFollowRedirect(prev) }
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

func passthroughStudioError(status int, raw []byte) *biz.SunoUpstreamResponse {
	var parsed struct {
		Detail  string `json:"detail"`
		Error   string `json:"error"`
		Message string `json:"message"`
		Code    string `json:"code"`
	}
	_ = json.Unmarshal(raw, &parsed)
	msg := strings.TrimSpace(parsed.Detail)
	if msg == "" {
		msg = strings.TrimSpace(parsed.Error)
	}
	if msg == "" {
		msg = strings.TrimSpace(parsed.Message)
	}
	if msg == "" {
		msg = http.StatusText(status)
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
