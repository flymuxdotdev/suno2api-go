package data

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"

	fhttp "github.com/bogdanfinn/fhttp"
	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/go-kratos/kratos/v3/log"
)

const (
	sunoLyricsPollEvery = 1500 * time.Millisecond
	sunoLyricsPollMax   = 45 * time.Second
)

// androidLyricsSpec models Suno Android 1.98.0's GenLyricsSpec for
// POST /api/generate/lyrics/ with Kotlin kotlinx.serialization field order
// (encodeDefaults=true, explicitNulls=false).
type androidLyricsSpec struct {
	Prompt           string
	GenType          string
	Tags             string
	MakeInstrumental bool
}

func (s androidLyricsSpec) MarshalJSON() ([]byte, error) {
	genType := strings.TrimSpace(s.GenType)
	if genType == "" {
		genType = "full"
	}
	return orderedJSON([]kv{
		{"prompt", s.Prompt, false},
		{"gen_type", genType, false},
		{"tags", s.Tags, s.Tags == ""},
		{"make_instrumental", s.MakeInstrumental, false},
	}), nil
}

type studioLyricsResult struct {
	Title        string `json:"title"`
	Text         string `json:"text"`
	Status       string `json:"status"`
	ErrorMessage string `json:"error_message"`
}

func (d *sunoOAuthDriver) submitLyrics(
	ctx context.Context,
	doer sunoDoer,
	bearer string,
	spec androidLyricsSpec,
) (string, *biz.SunoUpstreamResponse, error) {
	var resp struct {
		ID string `json:"id"`
	}
	status, raw, err := d.doStudioJSON(ctx, doer, fhttp.MethodPost, "/api/generate/lyrics/", bearer, spec, &resp)
	if err != nil {
		return "", nil, err
	}
	if status < 200 || status >= 300 {
		return "", passthroughStudioError(status, raw), nil
	}
	id := strings.TrimSpace(resp.ID)
	if id == "" {
		return "", v0DriverError(http.StatusBadGateway, "upstream_error", "Studio lyrics submission returned empty request id"), nil
	}
	return id, nil, nil
}

func (d *sunoOAuthDriver) pollLyrics(
	ctx context.Context,
	doer sunoDoer,
	bearer string,
	requestID string,
) (*studioLyricsResult, int, []byte, error) {
	var out studioLyricsResult
	pollPath := "/api/generate/lyrics/" + url.PathEscape(requestID)
	status, raw, err := d.doStudioJSON(ctx, doer, fhttp.MethodGet, pollPath, bearer, nil, &out)
	if err != nil {
		return nil, status, raw, err
	}
	return &out, status, raw, nil
}

func (d *sunoOAuthDriver) handleCreateLyrics(ctx context.Context, in biz.SunoUpstreamRequest) (*biz.SunoUpstreamResponse, error) {
	var req struct {
		Prompt       string `json:"prompt"`
		Style        string `json:"style"`
		GenType      string `json:"gen_type"`
		Instrumental bool   `json:"instrumental"`
	}
	if len(in.Body) > 0 {
		if err := json.Unmarshal(in.Body, &req); err != nil {
			return v0DriverError(http.StatusBadRequest, "invalid_request", "Invalid JSON body"), nil
		}
	}

	doer, err := d.doerFor(in.ProxyChain)
	if err != nil {
		return nil, err
	}

	spec := androidLyricsSpec{
		Prompt:           req.Prompt,
		GenType:          req.GenType,
		Tags:             strings.TrimSpace(req.Style),
		MakeInstrumental: req.Instrumental,
	}
	requestID, errResp, err := d.submitLyrics(ctx, doer, in.AccessToken, spec)
	if err != nil || errResp != nil {
		return errResp, err
	}

	pollEvery := pace(d.lyricsPollEvery, sunoLyricsPollEvery)
	pollMax := pace(d.lyricsPollMax, sunoLyricsPollMax)
	deadline := time.Now().Add(pollMax)
	token := in.AccessToken
	refreshed401 := false

	for attempt := 0; ; attempt++ {
		if attempt > 0 {
			if time.Now().After(deadline) {
				return v0DriverError(http.StatusGatewayTimeout, "upstream_timeout", "Timed out waiting for lyrics generation"), nil
			}
			if err := sleepContext(ctx, pollEvery); err != nil {
				return nil, err
			}
			token = freshAccessToken(ctx, in)
		}

		res, status, raw, err := d.pollLyrics(ctx, doer, token, requestID)
		if err != nil {
			return nil, err
		}
		if status == http.StatusUnauthorized && !refreshed401 && time.Now().Before(deadline) {
			refreshed401 = true
			if next := freshAccessToken(ctx, in); next != "" && next != token {
				token = next
				continue
			}
		}
		if status == http.StatusTooManyRequests || status >= 500 {
			if time.Now().After(deadline) {
				log.Warn("suno lyrics poll failed", "request_id", requestID, "status", status, "body", truncateUploadErrBody(raw))
				return passthroughStudioError(status, raw), nil
			}
			continue
		}
		if status < 200 || status >= 300 {
			log.Warn("suno lyrics poll rejected", "request_id", requestID, "status", status, "body", truncateUploadErrBody(raw))
			return passthroughStudioError(status, raw), nil
		}

		switch strings.ToLower(strings.TrimSpace(res.Status)) {
		case "complete", "completed":
			return v0JSONResponse(http.StatusOK, map[string]any{
				"title": res.Title,
				"text":  res.Text,
			}), nil
		case "error", "failed":
			msg := strings.TrimSpace(res.ErrorMessage)
			if msg == "" {
				msg = "Lyrics generation failed"
			}
			return v0DriverError(http.StatusUnprocessableEntity, "lyrics_generation_failed", msg), nil
		case "running", "queued", "pending", "submitted", "":
			continue
		default:
			if strings.TrimSpace(res.Text) != "" {
				return v0JSONResponse(http.StatusOK, map[string]any{
					"title": res.Title,
					"text":  res.Text,
				}), nil
			}
		}
	}
}

func (d *sunoOAuthDriver) handleGetAudioWaveform(ctx context.Context, in biz.SunoUpstreamRequest, clipID string) (*biz.SunoUpstreamResponse, error) {
	doer, err := d.doerFor(in.ProxyChain)
	if err != nil {
		return nil, err
	}

	isRunning := func(state string) bool {
		switch strings.ToLower(strings.TrimSpace(state)) {
		case "running", "processing", "queued", "pending", "submitted":
			return true
		default:
			return false
		}
	}

	// Primary source (live-verified 200 on Android 1.98.0):
	// GET /api/gen/{clip_id}/aligned_lyrics/v2 returns waveform_data.
	var alignedV2 struct {
		State        string    `json:"state"`
		Status       string    `json:"status"`
		WaveformData []float64 `json:"waveform_data"`
	}
	v2Path := "/api/gen/" + url.PathEscape(clipID) + "/aligned_lyrics/v2"
	v2Status, v2Raw, err := d.doStudioJSON(ctx, doer, fhttp.MethodGet, v2Path, in.AccessToken, nil, &alignedV2)
	if err != nil {
		return nil, err
	}
	if v2Status >= 200 && v2Status < 300 {
		if len(alignedV2.WaveformData) > 0 {
			return v0JSONResponse(http.StatusOK, map[string]any{
				"audio_id": clipID,
				"status":   "complete",
				"waveform": alignedV2.WaveformData,
			}), nil
		}
		if isRunning(alignedV2.State) || isRunning(alignedV2.Status) {
			return v0JSONResponse(http.StatusOK, map[string]any{
				"audio_id": clipID,
				"status":   "processing",
				"waveform": []float64{},
			}), nil
		}
	} else if v2Status == http.StatusUnauthorized || v2Status == http.StatusForbidden ||
		v2Status == http.StatusTooManyRequests || v2Status >= 500 {
		return passthroughStudioError(v2Status, v2Raw), nil
	}

	// Secondary source (Android VoiceService.getWaveformAggregates):
	// GET /api/processed_clip/{id}/waveform-aggregates returns amplitudes.
	var agg struct {
		Amplitudes []float64 `json:"amplitudes"`
	}
	aggPath := "/api/processed_clip/" + url.PathEscape(clipID) + "/waveform-aggregates"
	aggStatus, aggRaw, err := d.doStudioJSON(ctx, doer, fhttp.MethodGet, aggPath, in.AccessToken, nil, &agg)
	if err != nil {
		return nil, err
	}
	if aggStatus >= 200 && aggStatus < 300 && len(agg.Amplitudes) > 0 {
		return v0JSONResponse(http.StatusOK, map[string]any{
			"audio_id": clipID,
			"status":   "complete",
			"waveform": agg.Amplitudes,
		}), nil
	}
	if aggStatus == http.StatusUnauthorized || aggStatus == http.StatusForbidden ||
		aggStatus == http.StatusTooManyRequests || aggStatus >= 500 {
		return passthroughStudioError(aggStatus, aggRaw), nil
	}

	return v0JSONResponse(http.StatusOK, map[string]any{
		"audio_id": clipID,
		"status":   "unavailable",
		"waveform": []float64{},
	}), nil
}

// androidRewriteStylesBody models Suno Android 1.98.0's RemoteRewriteStylesBody
// for POST /api/prompts/upsample in Kotlin kotlinx.serialization field order.
type androidRewriteStylesBody struct {
	OriginalTags   string
	UserGuidance   string
	Lyrics         string
	IsInstrumental bool
}

func (b androidRewriteStylesBody) MarshalJSON() ([]byte, error) {
	return orderedJSON([]kv{
		{"original_tags", b.OriginalTags, false},
		{"user_guidance", b.UserGuidance, b.UserGuidance == ""},
		{"lyrics", b.Lyrics, b.Lyrics == ""},
		{"is_instrumental", b.IsInstrumental, false},
	}), nil
}

func (d *sunoOAuthDriver) handleUpsampleStyle(ctx context.Context, in biz.SunoUpstreamRequest) (*biz.SunoUpstreamResponse, error) {
	var req struct {
		Style        string `json:"style"`
		Guidance     string `json:"guidance"`
		Lyrics       string `json:"lyrics"`
		Instrumental bool   `json:"instrumental"`
	}
	if len(in.Body) > 0 {
		if err := json.Unmarshal(in.Body, &req); err != nil {
			return v0DriverError(http.StatusBadRequest, "invalid_request", "Invalid JSON body"), nil
		}
	}
	style := strings.TrimSpace(req.Style)
	if style == "" {
		return v0DriverError(http.StatusBadRequest, "invalid_request", "style is required"), nil
	}

	doer, err := d.doerFor(in.ProxyChain)
	if err != nil {
		return nil, err
	}

	// Primary: Android 1.98.0 AskSunoService POST /api/prompts/upsample.
	body := androidRewriteStylesBody{
		OriginalTags:   style,
		UserGuidance:   strings.TrimSpace(req.Guidance),
		Lyrics:         strings.TrimSpace(req.Lyrics),
		IsInstrumental: req.Instrumental,
	}
	var primaryResp struct {
		Upsampled string `json:"upsampled"`
	}
	status, raw, err := d.doStudioJSON(ctx, doer, fhttp.MethodPost, "/api/prompts/upsample", in.AccessToken, body, &primaryResp)
	if err != nil {
		return nil, err
	}
	if status >= 200 && status < 300 {
		return v0JSONResponse(http.StatusOK, map[string]any{
			"style": strings.TrimSpace(primaryResp.Upsampled),
		}), nil
	}

	// Fallback: GenerateService POST /api/generate/upsample-tags/ if prompts/upsample
	// is unavailable and no guidance/lyrics overrides were provided.
	if (status == http.StatusNotFound || status == http.StatusGone) &&
		body.UserGuidance == "" && body.Lyrics == "" && !body.IsInstrumental {
		var legacyResp struct {
			UpsampledTags string `json:"upsampled_tags"`
		}
		legacyBody := json.RawMessage(orderedJSON([]kv{{"original_tags", style, false}}))
		lStatus, lRaw, lErr := d.doStudioJSON(ctx, doer, fhttp.MethodPost, "/api/generate/upsample-tags/", in.AccessToken, legacyBody, &legacyResp)
		if lErr != nil {
			return nil, lErr
		}
		if lStatus >= 200 && lStatus < 300 {
			return v0JSONResponse(http.StatusOK, map[string]any{
				"style": strings.TrimSpace(legacyResp.UpsampledTags),
			}), nil
		}
		return passthroughStudioError(lStatus, lRaw), nil
	}
	return passthroughStudioError(status, raw), nil
}
