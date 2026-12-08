package data

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	fhttp "github.com/bogdanfinn/fhttp"
	"github.com/flymuxdotdev/suno2api-go/internal/biz"
)

const sunoMaxWAVBytes = 100 << 20 // 100 MiB (~10 min stereo 44.1 kHz 16-bit WAV)

var (
	_ biz.SunoWAVDriver            = (*sunoOAuthDriver)(nil)
	_ biz.SunoExternalAudioFetcher = (*sunoOAuthDriver)(nil)
)

// ExportWAV requests a lossless WAV export from Suno Studio on the clip's
// owning account. It checks the legacy free convert_wav / wav_file endpoints
// first, and falls back to Android 1.98.0's download/authorize +
// download/clip/{id}?format=wav flow when the legacy path is unavailable.
func (d *sunoOAuthDriver) ExportWAV(ctx context.Context, in biz.SunoUpstreamRequest, clipID string) (*biz.SunoWAVExportResult, error) {
	ctx = withSunoAnonID(ctx, in.Account)
	clipID = strings.TrimSpace(clipID)
	if clipID == "" {
		return &biz.SunoWAVExportResult{Status: "unavailable"}, nil
	}
	doer, err := d.doerFor(in.ProxyChain)
	if err != nil {
		return nil, err
	}
	mediaDoer, err := d.noRedirectDoerFor(in.ProxyChain)
	if err != nil {
		return nil, err
	}

	// Path A: Legacy Studio WAV conversion (GET wav_file/ + POST convert_wav/).
	wavFilePath := "/api/gen/" + url.PathEscape(clipID) + "/wav_file/"
	var wavFileResp struct {
		WAVFileURL string `json:"wav_file_url"`
		URL        string `json:"url"`
		Detail     string `json:"detail"`
	}
	wStatus, wRaw, wErr := d.doStudioJSON(ctx, doer, fhttp.MethodGet, wavFilePath, in.AccessToken, nil, &wavFileResp)
	if wErr != nil {
		return nil, wErr
	}
	if wStatus >= 200 && wStatus < 300 {
		if dlURL := firstNonEmptyStr(wavFileResp.WAVFileURL, wavFileResp.URL); dlURL != "" {
			return d.fetchWAVBytes(ctx, mediaDoer, dlURL)
		}
		// Not converted yet: trigger POST /api/gen/{clip_id}/convert_wav/.
		convPath := "/api/gen/" + url.PathEscape(clipID) + "/convert_wav/"
		var convResp struct {
			WAVFileURL string `json:"wav_file_url"`
			URL        string `json:"url"`
			Detail     string `json:"detail"`
		}
		cStatus, cRaw, cErr := d.doStudioJSON(ctx, doer, fhttp.MethodPost, convPath, in.AccessToken, map[string]any{}, &convResp)
		if cErr != nil {
			return nil, cErr
		}
		if cStatus >= 200 && cStatus < 300 {
			if dlURL := firstNonEmptyStr(convResp.WAVFileURL, convResp.URL); dlURL != "" {
				return d.fetchWAVBytes(ctx, mediaDoer, dlURL)
			}
			return &biz.SunoWAVExportResult{
				Status:  "processing",
				Message: "WAV conversion is in progress; call again in a few seconds",
			}, nil
		}
		if res := classifyWAVDenial(cStatus, cRaw); res != nil {
			return res, nil
		}
		// If convert_wav returned 404/405/410, fall through to Path B.
		if cStatus != http.StatusNotFound && cStatus != http.StatusMethodNotAllowed && cStatus != http.StatusGone {
			return nil, studioUpstreamError(cStatus, cRaw)
		}
	} else if wStatus != http.StatusNotFound && wStatus != http.StatusMethodNotAllowed && wStatus != http.StatusGone {
		if res := classifyWAVDenial(wStatus, wRaw); res != nil {
			return res, nil
		}
		return nil, studioUpstreamError(wStatus, wRaw)
	}

	// Path B: Android 1.98.0 DownloadAuthorizationService:
	// POST /api/download/authorize -> GET /api/download/clip/{id}?format=wav
	return d.exportWAVViaDownloadAuth(ctx, doer, mediaDoer, in.AccessToken, clipID)
}

func (d *sunoOAuthDriver) exportWAVViaDownloadAuth(
	ctx context.Context,
	doer, mediaDoer sunoDoer,
	bearer, clipID string,
) (*biz.SunoWAVExportResult, error) {
	// 1. Check whether clip is already authorized before calling authorize.
	dlPath := "/api/download/clip/" + url.PathEscape(clipID) + "?format=wav"
	res, needAuth, err := d.queryDownloadClipWAV(ctx, doer, mediaDoer, bearer, dlPath)
	if err != nil || !needAuth {
		return res, err
	}

	// 2. Authorize download (Kotlin RemoteDownloadAuthorizeBody order: item_id, item_type, surface).
	authBody := json.RawMessage(orderedJSON([]kv{
		{"item_id", clipID, false},
		{"item_type", "clip", false},
		{"surface", "library", false},
	}))
	var authResp struct {
		OK     bool   `json:"ok"`
		Reason string `json:"reason"`
		Detail string `json:"detail"`
	}
	aStatus, aRaw, aErr := d.doStudioJSON(ctx, doer, fhttp.MethodPost, "/api/download/authorize", bearer, authBody, &authResp)
	if aErr != nil {
		return nil, aErr
	}
	if aStatus < 200 || aStatus >= 300 {
		if denied := classifyWAVDenial(aStatus, aRaw); denied != nil {
			return denied, nil
		}
		return nil, studioUpstreamError(aStatus, aRaw)
	}
	if !authResp.OK {
		if denied := classifyDownloadReason(authResp.Reason, authResp.Detail); denied != nil {
			return denied, nil
		}
		return nil, &biz.SunoUpstreamError{
			StatusCode: http.StatusBadGateway,
			Code:       biz.SunoCodeWAVExportRejected,
			Message:    fmt.Sprintf("suno download/authorize rejected: reason=%q detail=%q", authResp.Reason, authResp.Detail),
		}
	}

	// 3. Re-query download URL after authorization.
	res, _, err = d.queryDownloadClipWAV(ctx, doer, mediaDoer, bearer, dlPath)
	return res, err
}

func (d *sunoOAuthDriver) queryDownloadClipWAV(
	ctx context.Context,
	doer, mediaDoer sunoDoer,
	bearer, dlPath string,
) (*biz.SunoWAVExportResult, bool, error) {
	var dlResp struct {
		OK          bool   `json:"ok"`
		DownloadURL string `json:"download_url"`
		Status      string `json:"status"`
		Reason      string `json:"reason"`
		Message     string `json:"message"`
	}
	status, raw, err := d.doStudioJSON(ctx, doer, fhttp.MethodGet, dlPath, bearer, nil, &dlResp)
	if err != nil {
		return nil, false, err
	}
	if status < 200 || status >= 300 {
		if denied := classifyWAVDenial(status, raw); denied != nil {
			return denied, false, nil
		}
		return nil, false, studioUpstreamError(status, raw)
	}
	if dlResp.OK && strings.TrimSpace(dlResp.DownloadURL) != "" {
		out, ferr := d.fetchWAVBytes(ctx, mediaDoer, dlResp.DownloadURL)
		return out, false, ferr
	}
	if strings.EqualFold(dlResp.Status, "processing") || strings.EqualFold(dlResp.Status, "pending") || strings.EqualFold(dlResp.Status, "running") {
		return &biz.SunoWAVExportResult{
			Status:  "processing",
			Message: "WAV conversion is in progress; call again in a few seconds",
		}, false, nil
	}
	reasonLower := strings.ToLower(strings.TrimSpace(dlResp.Reason))
	if reasonLower == "not_authorized" {
		return nil, true, nil
	}
	if denied := classifyDownloadReason(dlResp.Reason, dlResp.Message); denied != nil {
		return denied, false, nil
	}
	return nil, false, &biz.SunoUpstreamError{
		StatusCode: http.StatusBadGateway,
		Code:       biz.SunoCodeWAVExportRejected,
		Message:    fmt.Sprintf("suno download/clip rejected: reason=%q message=%q", dlResp.Reason, dlResp.Message),
	}
}

func (d *sunoOAuthDriver) fetchWAVBytes(ctx context.Context, mediaDoer sunoDoer, rawURL string) (*biz.SunoWAVExportResult, error) {
	body, _, err := d.getValidatedMedia(ctx, mediaDoer, rawURL, sunoMaxWAVBytes, "wav")
	if err != nil {
		return nil, err
	}
	if len(body) < 12 || string(body[0:4]) != "RIFF" || string(body[8:12]) != "WAVE" {
		return nil, fmt.Errorf("%w: suno wav download returned non-WAV payload (%d bytes)", biz.ErrSunoMediaInvalid, len(body))
	}
	return &biz.SunoWAVExportResult{
		Status: "ok",
		WAV:    body,
	}, nil
}

func classifyWAVDenial(status int, raw []byte) *biz.SunoWAVExportResult {
	// Transient upstream / auth / rate-limit errors must never put an account
	// into WAV cooldown or trigger a permanent lossy cache overwrite.
	if status == http.StatusTooManyRequests || status == http.StatusUnauthorized || status >= http.StatusInternalServerError {
		return nil
	}
	lower := strings.ToLower(string(raw))
	switch {
	case status == http.StatusPaymentRequired || isWAVQuotaMessage(lower):
		return &biz.SunoWAVExportResult{
			Status:      "quota_exhausted",
			Message:     strings.TrimSpace(string(raw)),
			CooldownTTL: 24 * time.Hour,
		}
	case isWAVPlanMessage(lower):
		return &biz.SunoWAVExportResult{
			Status:      "unavailable",
			Message:     strings.TrimSpace(string(raw)),
			CooldownTTL: 24 * time.Hour,
		}
	case status == http.StatusForbidden && isWAVClipDenialMessage(lower):
		// Only treat a 403 as a per-clip denial when the body explicitly names
		// a clip-level refusal (e.g. no_permission / clip_not_found). Generic
		// 403 responses such as Cloudflare/WAF HTML challenges return nil so
		// Asynq retries them transiently instead of caching a lossy WAV.
		return &biz.SunoWAVExportResult{
			Status:  "clip_unavailable",
			Message: strings.TrimSpace(string(raw)),
		}
	default:
		return nil
	}
}

func classifyDownloadReason(reason, msg string) *biz.SunoWAVExportResult {
	lower := strings.ToLower(strings.TrimSpace(reason) + " " + strings.TrimSpace(msg))
	switch {
	case isWAVQuotaMessage(lower):
		return &biz.SunoWAVExportResult{
			Status:      "quota_exhausted",
			Message:     firstNonEmptyStr(msg, reason),
			CooldownTTL: 24 * time.Hour,
		}
	case isWAVPlanMessage(lower):
		return &biz.SunoWAVExportResult{
			Status:      "unavailable",
			Message:     firstNonEmptyStr(msg, reason),
			CooldownTTL: 24 * time.Hour,
		}
	case isWAVClipDenialMessage(lower):
		return &biz.SunoWAVExportResult{
			Status:  "clip_unavailable",
			Message: firstNonEmptyStr(msg, reason),
		}
	default:
		// Unknown reasons may be transient upstream states (e.g. service_busy);
		// return nil so the caller retries instead of caching a lossy fallback.
		return nil
	}
}

func isWAVClipDenialMessage(lower string) bool {
	for _, needle := range []string{
		"no_permission",
		"no permission",
		"not_found",
		"clip_not_found",
		"not found",
		"deleted",
		"private",
		"not_eligible",
		"not eligible",
		"inappropriate",
	} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}

func isWAVQuotaMessage(lower string) bool {
	for _, needle := range []string{
		"download limit",
		"download_limit",
		"monthly limit",
		"limit reached",
		"quota",
		"out of credits",
		"insufficient credits",
		"no downloads remaining",
		"exhausted",
	} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}

func isWAVPlanMessage(lower string) bool {
	for _, needle := range []string{
		"upgrade",
		"subscription",
		"requires_subscription",
		"not entitled",
		"feature not available",
		"wav not available",
		"pro plan",
		"premier plan",
		"platinum plan",
		"paid plan",
		"free plan",
	} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}

// FetchExternalClipAudio reads any Suno clip's metadata via POST /api/feed/v3
// and decrypts its audio stream via FetchClipAudio (mango/rights) at zero
// credit cost, enabling download/WAV fallback for migrated external clips.
func (d *sunoOAuthDriver) FetchExternalClipAudio(ctx context.Context, in biz.SunoUpstreamRequest, clipID string) (*biz.SunoExternalClipAudioResult, error) {
	ctx = withSunoAnonID(ctx, in.Account)
	clipID = strings.TrimSpace(clipID)
	if clipID == "" {
		return &biz.SunoExternalClipAudioResult{Status: "not_found"}, nil
	}
	doer, err := d.doerFor(in.ProxyChain)
	if err != nil {
		return nil, err
	}
	clip, err := d.fetchStudioClip(ctx, doer, in.AccessToken, clipID)
	if err != nil {
		return nil, err
	}
	if clip == nil || strings.TrimSpace(clip.ID) == "" {
		return &biz.SunoExternalClipAudioResult{Status: "not_found"}, nil
	}
	statusLower := strings.ToLower(strings.TrimSpace(clip.Status))
	if statusLower != "complete" && statusLower != "completed" {
		if statusLower == "error" || statusLower == "failed" {
			return &biz.SunoExternalClipAudioResult{Status: "not_found"}, nil
		}
		return &biz.SunoExternalClipAudioResult{
			Title:  clip.Title,
			Status: "processing",
		}, nil
	}
	audioURL := selectStudioPlaybackURL(*clip)
	if audioURL == "" {
		return &biz.SunoExternalClipAudioResult{
			Title:  clip.Title,
			Status: "processing",
		}, nil
	}
	audioBytes, ct, err := d.FetchClipAudio(ctx, in, clipID, audioURL)
	if err != nil {
		return nil, err
	}
	return &biz.SunoExternalClipAudioResult{
		Title:       clip.Title,
		Audio:       audioBytes,
		ContentType: ct,
		Status:      "complete",
	}, nil
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
