package biz

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/go-kratos/kratos/v3/log"
	"github.com/google/uuid"
)

const (
	sunoWAVWorkerAttemptTimeout = 75 * time.Second
	sunoMP3WorkerAttemptTimeout = 75 * time.Second
	sunoWAVErrorTTL             = 60 * time.Second
	sunoMP3ErrorTTL             = 60 * time.Second
	sunoWAVPlanCooldownTTL      = 24 * time.Hour
	sunoWAVQuotaCooldownTTL     = 24 * time.Hour
	// How long a definitive failure of a clip's lossless export sends its
	// callers to the transcoded fallback before lossless is tried again.
	sunoWAVLosslessUnavailableTTL = 30 * time.Minute
	sunoWAVTranscodeConcurrency   = 2
	sunoWAVTranscodeWait          = 3 * time.Second
)

// SunoWAVExportResult is the outcome of asking an upstream account for a
// lossless WAV export of one of its own clips.
type SunoWAVExportResult struct {
	// Status is one of:
	//   - "ok": lossless WAV bytes are in WAV
	//   - "processing": Suno is still converting the WAV; caller should poll
	//   - "unavailable": account plan lacks WAV export (cools down account WAV)
	//   - "quota_exhausted": account monthly download quota is exhausted (cools down account WAV)
	//   - "clip_unavailable": this specific clip cannot be exported as WAV (no account cooldown)
	Status      string
	WAV         []byte
	Message     string
	CooldownTTL time.Duration
}

// SunoWAVDriver is an optional interface implemented by upstream drivers that
// support Suno's lossless WAV export on a clip's owning account.
type SunoWAVDriver interface {
	ExportWAV(ctx context.Context, in SunoUpstreamRequest, clipID string) (*SunoWAVExportResult, error)
}

// SunoExternalClipAudioResult holds decrypted audio fetched on demand for a
// clip not yet stored locally (for example, a clip migrated from another account).
type SunoExternalClipAudioResult struct {
	Title       string
	Audio       []byte
	ContentType string
	// Status is "complete", "processing", or "not_found".
	Status string
}

// SunoExternalAudioFetcher is an optional interface implemented by upstream
// drivers that can fetch and playback-decrypt any Suno clip at zero credit cost.
type SunoExternalAudioFetcher interface {
	FetchExternalClipAudio(ctx context.Context, in SunoUpstreamRequest, clipID string) (*SunoExternalClipAudioResult, error)
}

func (uc *SunoGatewayUsecase) objectStore() ObjectStore {
	if uc.pipeline != nil {
		return uc.pipeline.store
	}
	return nil
}

func (uc *SunoGatewayUsecase) handleDownload(
	ctx context.Context,
	reqID string,
	key *SunoAPIKey,
	route SunoGatewayRoute,
	body []byte,
) *SunoGatewayResponse {
	clipID := strings.TrimSpace(route.AffinityID)
	if clipID == "" {
		return v0ErrorResponse(reqID, http.StatusBadRequest, "invalid_request", "clip id is required")
	}

	var req V0DownloadAudioRequest
	_ = json.Unmarshal(body, &req)
	reqFmt := strings.ToLower(strings.TrimSpace(req.Format))
	if reqFmt == "" {
		reqFmt = "mp3"
	}
	if reqFmt != "mp3" && reqFmt != "m4a" && reqFmt != "wav" {
		return v0ErrorResponse(reqID, http.StatusBadRequest, "invalid_request", `format must be "mp3", "m4a", or "wav"`)
	}

	var clip *SunoClip
	if uc.pipeline != nil {
		c, err := uc.pipeline.GetClip(ctx, clipID)
		if err != nil && !errors.Is(err, ErrSunoClipNotFound) {
			log.Error("suno gateway download clip lookup failed", "request_id", reqID, "clip_id", clipID, "err", err)
			return v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Internal server error")
		}
		clip = c
	}

	if req.Confirm == nil || !*req.Confirm {
		msg := "Call again with confirm: true to mint a download URL."
		return v0DownloadJSONResponse(reqID, &V0AudioDownloadResponse{
			Status:  "requires_credit",
			Format:  reqFmt,
			Message: &msg,
		})
	}

	// If the clip is tracked locally and still generating or failed, report truthfully.
	if clip != nil && clip.AudioObjectKey == "" {
		if clip.UpstreamStatus == ClipUpstreamError || clip.UpstreamStatus == ClipUpstreamUnknown || clip.MediaStatus == ClipMediaFailed {
			return v0ErrorResponse(reqID, http.StatusUnprocessableEntity, "not_ready", "Audio clip failed to generate or ingest")
		}
		msg := "the file is being prepared; call again in a few seconds"
		return v0DownloadJSONResponse(reqID, &V0AudioDownloadResponse{
			Status:  "processing",
			Format:  reqFmt,
			Message: &msg,
		})
	}

	switch reqFmt {
	case "wav":
		return uc.handleDownloadWAV(ctx, reqID, key, clipID, clip)
	case "m4a":
		return uc.handleDownloadM4A(ctx, reqID, key, clipID, clip)
	default:
		return uc.handleDownloadMP3(ctx, reqID, key, clipID, clip)
	}
}

func (uc *SunoGatewayUsecase) handleDownloadM4A(
	ctx context.Context,
	reqID string,
	key *SunoAPIKey,
	clipID string,
	clip *SunoClip,
) *SunoGatewayResponse {
	// 1. Local tracked clip already stored in ObjectStore as M4A.
	if clip != nil && clip.AudioObjectKey != "" && uc.pipeline != nil {
		if audioExtFromObjectKey(clip.AudioObjectKey) == "m4a" {
			dl, ok, derr := uc.pipeline.BuildLocalDownloadResponse(ctx, clip, "m4a")
			if derr != nil {
				log.Error("suno gateway presign m4a clip download failed", "request_id", reqID, "clip_id", clipID, "err", derr)
				return v0ErrorResponse(reqID, http.StatusServiceUnavailable, "storage_unavailable", "Failed to generate download URL")
			}
			if !ok {
				return v0ErrorResponse(reqID, http.StatusServiceUnavailable, "storage_unavailable", "Media storage is unavailable")
			}
			return v0DownloadJSONResponse(reqID, dl)
		}
		return v0ErrorResponse(reqID, http.StatusUnprocessableEntity, "unsupported_format", `M4A source audio is not available for this clip; request format "mp3" or "wav"`)
	}

	store := uc.objectStore()
	if store == nil {
		return v0ErrorResponse(reqID, http.StatusNotFound, "not_found", "Audio clip not found")
	}

	// 2. Check S3 cache for previously fetched external clip.
	if info, err := store.Stat(ctx, clipM4AObjectKey(clipID)); err == nil && info != nil {
		dl, err := uc.presignDownload(ctx, store, clipM4AObjectKey(clipID), clipID, "", "m4a")
		if err != nil {
			log.Error("suno gateway presign cached external m4a failed", "request_id", reqID, "clip_id", clipID, "err", err)
			return v0ErrorResponse(reqID, http.StatusServiceUnavailable, "storage_unavailable", "Failed to generate download URL")
		}
		return v0DownloadJSONResponse(reqID, dl)
	} else if err != nil && !errors.Is(err, ErrObjectNotFound) {
		log.Error("suno gateway stat external m4a failed", "request_id", reqID, "clip_id", clipID, "err", err)
		return v0ErrorResponse(reqID, http.StatusServiceUnavailable, "storage_unavailable", "Media storage is unavailable")
	}
	if info, err := store.Stat(ctx, clipMP3ObjectKey(clipID)); err == nil && info != nil {
		return v0ErrorResponse(reqID, http.StatusUnprocessableEntity, "unsupported_format", `M4A source audio is not available for this clip; request format "mp3" or "wav"`)
	} else if err != nil && !errors.Is(err, ErrObjectNotFound) {
		log.Error("suno gateway stat external mp3 failed", "request_id", reqID, "clip_id", clipID, "err", err)
		return v0ErrorResponse(reqID, http.StatusServiceUnavailable, "storage_unavailable", "Media storage is unavailable")
	}

	// 3. External clip not cached locally: fetch & playback-decrypt via any active
	// pool account (0 credits; allowed even on credit-cooled accounts).
	extRes, errResp := uc.fetchExternalAudio(ctx, reqID, key, clipID)
	if errResp != nil {
		return errResp
	}
	if extRes.Status == "processing" {
		msg := "the file is being prepared; call again in a few seconds"
		return v0DownloadJSONResponse(reqID, &V0AudioDownloadResponse{
			Status:  "processing",
			Format:  "m4a",
			Message: &msg,
		})
	}
	if extRes.Status == "not_found" || len(extRes.Audio) == 0 {
		return v0ErrorResponse(reqID, http.StatusNotFound, "not_found", "Audio clip not found")
	}

	objKey, ct := audioObjectKey(clipID, extRes.ContentType)
	if _, err := store.Put(ctx, objKey, bytes.NewReader(extRes.Audio), int64(len(extRes.Audio)), ct); err != nil {
		log.Error("suno gateway store external audio failed", "request_id", reqID, "clip_id", clipID, "err", err)
		return v0ErrorResponse(reqID, http.StatusServiceUnavailable, "storage_unavailable", "Failed to store audio")
	}
	if audioExtFromObjectKey(objKey) != "m4a" {
		return v0ErrorResponse(reqID, http.StatusUnprocessableEntity, "unsupported_format", `M4A source audio is not available for this clip; request format "mp3" or "wav"`)
	}
	dl, err := uc.presignDownload(ctx, store, objKey, clipID, extRes.Title, "m4a")
	if err != nil {
		log.Error("suno gateway presign external m4a failed", "request_id", reqID, "clip_id", clipID, "err", err)
		return v0ErrorResponse(reqID, http.StatusServiceUnavailable, "storage_unavailable", "Failed to generate download URL")
	}
	return v0DownloadJSONResponse(reqID, dl)
}

func (uc *SunoGatewayUsecase) handleDownloadMP3(
	ctx context.Context,
	reqID string,
	key *SunoAPIKey,
	clipID string,
	clip *SunoClip,
) *SunoGatewayResponse {
	// 1. Local tracked clip already ingested directly as MP3: instant presign.
	if clip != nil && clip.AudioObjectKey != "" && audioExtFromObjectKey(clip.AudioObjectKey) == "mp3" && uc.pipeline != nil {
		dl, ok, derr := uc.pipeline.BuildLocalDownloadResponse(ctx, clip, "mp3")
		if derr != nil {
			log.Error("suno gateway presign clip mp3 download failed", "request_id", reqID, "clip_id", clipID, "err", derr)
			return v0ErrorResponse(reqID, http.StatusServiceUnavailable, "storage_unavailable", "Failed to generate download URL")
		}
		if !ok {
			return v0ErrorResponse(reqID, http.StatusServiceUnavailable, "storage_unavailable", "Media storage is unavailable")
		}
		return v0DownloadJSONResponse(reqID, dl)
	}

	store := uc.objectStore()
	if store == nil {
		if clip == nil {
			return v0ErrorResponse(reqID, http.StatusNotFound, "not_found", "Audio clip not found")
		}
		return v0ErrorResponse(reqID, http.StatusServiceUnavailable, "storage_unavailable", "Media storage is unavailable")
	}
	title := ""
	if clip != nil {
		title = clip.Title
	}
	mp3Key := clipMP3ObjectKey(clipID)

	// 2. Cached MP3 hit (previously transcoded or external clip stored as MP3):
	// shared across all callers, instant presign.
	if info, err := store.Stat(ctx, mp3Key); err == nil && info != nil {
		dl, perr := uc.presignDownload(ctx, store, mp3Key, clipID, title, "mp3")
		if perr != nil {
			log.Error("suno gateway presign cached mp3 failed", "request_id", reqID, "clip_id", clipID, "err", perr)
			return v0ErrorResponse(reqID, http.StatusServiceUnavailable, "storage_unavailable", "Failed to generate download URL")
		}
		return v0DownloadJSONResponse(reqID, dl)
	}

	// Preserve the caller's GroupID so that if local S3 media is missing or
	// unreadable and the worker falls back to upstream playback decryption,
	// group-bound API keys never touch accounts outside their group. The
	// resulting MP3 is still stored at the shared clips/{id}/audio.mp3 key.
	var taskGroupID *uuid.UUID
	if key != nil {
		taskGroupID = key.GroupID
	}

	// 3. Surface any one-shot terminal error recorded by the background worker
	// (GETDEL clears it so a subsequent client retry starts a fresh export).
	if errState, err := uc.state.TakeMP3ExportError(ctx, mp3ErrorKey(clipID, taskGroupID)); err == nil && errState != nil {
		status := errState.StatusCode
		if status < 400 || status > 599 {
			status = http.StatusBadGateway
		}
		code := errState.Code
		if code == "" {
			code = "mp3_transcode_failed"
		}
		msg := errState.Message
		if msg == "" {
			msg = "Failed to export MP3"
		}
		return v0ErrorResponse(reqID, status, code, msg)
	}

	// 3b. Uncached external clip (no local suno_clips record and no cached
	// source audio) requires an upstream account to fetch audio; fail fast
	// when the target group/pool has no eligible non-cooled account.
	if clip == nil {
		if srcKey, _ := uc.findCachedSourceAudioKey(ctx, store, clipID); srcKey == "" {
			if errResp := uc.checkExternalAudioAccountAvailable(ctx, reqID, taskGroupID); errResp != nil {
				return errResp
			}
		}
	}

	// 4. Enqueue asynchronous local MP3 transcode via Asynq (TaskID deduplicates
	// across all replicas without any distributed Redis lock).
	if uc.pipeline == nil || uc.pipeline.queue == nil {
		return v0ErrorResponse(reqID, http.StatusServiceUnavailable, "queue_unavailable", "Background MP3 conversion queue is unavailable")
	}
	if err := uc.pipeline.queue.EnqueueExportMP3(ctx, SunoExportMP3Payload{
		ClipID:  clipID,
		GroupID: taskGroupID,
	}); err != nil {
		log.Error("suno gateway enqueue mp3 export failed", "request_id", reqID, "clip_id", clipID, "err", err)
		return v0ErrorResponse(reqID, http.StatusServiceUnavailable, "queue_unavailable", "Failed to schedule MP3 conversion")
	}
	msg := "MP3 conversion is in progress; call again in a few seconds"
	return v0DownloadJSONResponse(reqID, &V0AudioDownloadResponse{
		Status:  "processing",
		Format:  "mp3",
		Message: &msg,
	})
}

func clipM4AObjectKey(clipID string) string         { return "clips/" + clipID + "/audio.m4a" }
func clipMP3ObjectKey(clipID string) string         { return "clips/" + clipID + "/audio.mp3" }
func clipWAVObjectKey(clipID string) string         { return "clips/" + clipID + "/audio.wav" }
func clipFallbackWAVObjectKey(clipID string) string { return "clips/" + clipID + "/audio_fallback.wav" }

func mp3ErrorKey(clipID string, groupID *uuid.UUID) string {
	return wavErrorKey(clipID, groupID)
}

func wavErrorKey(clipID string, groupID *uuid.UUID) string {
	if groupID != nil {
		return clipID + ":" + groupID.String()
	}
	return clipID
}

func isDeterministicProxyUnavailable(err error) bool {
	return errors.Is(err, ErrSunoProxyInvalid) || errors.Is(err, ErrSunoProxyNotFound)
}

// canAttemptOwnerLossless reports whether the caller has an eligible same-group
// active owner account that is not currently in WAV download cooldown. When
// false, the caller can immediately serve a cached lossy fallback WAV without
// blocking a future lossless export by an eligible owner/group.
func (uc *SunoGatewayUsecase) canAttemptOwnerLossless(
	ctx context.Context,
	groupID *uuid.UUID,
	clipID string,
	clip *SunoClip,
) bool {
	if uc.accounts == nil || uc.tokens == nil {
		return false
	}
	ownerID := uc.resolveClipOwnerAccountID(ctx, clipID, clip)
	if ownerID == uuid.Nil {
		return false
	}
	acc, err := uc.accounts.Get(ctx, ownerID)
	if err != nil || acc == nil || acc.Status != SunoAccountStatusActive {
		return false
	}
	if groupID != nil && (acc.GroupID == nil || *acc.GroupID != *groupID) {
		return false
	}
	grp := loadGroup(ctx, uc.groups, groupID)
	if !accountMatchesPlanAndGroup(acc, grp, true) {
		return false
	}
	if _, ok := uc.drivers[acc.AuthType].(SunoWAVDriver); !ok {
		return false
	}
	if uc.proxies != nil && acc.ProxyID != nil {
		if _, perr := uc.proxies.ResolveProxyChain(ctx, acc.ProxyID); isDeterministicProxyUnavailable(perr) {
			return false
		}
	}
	if cooled, _, err := uc.state.IsWAVDownloadCooledDown(ctx, ownerID); err == nil && cooled {
		return false
	}
	// The owner's export of this clip just failed for good: serve the
	// fallback rather than queue an export that would only fall back again.
	if marked, err := uc.state.IsWAVLosslessUnavailable(ctx, clipID); err == nil && marked {
		return false
	}
	return true
}

func (uc *SunoGatewayUsecase) handleDownloadWAV(
	ctx context.Context,
	reqID string,
	key *SunoAPIKey,
	clipID string,
	clip *SunoClip,
) *SunoGatewayResponse {
	store := uc.objectStore()
	if store == nil {
		return v0ErrorResponse(reqID, http.StatusServiceUnavailable, "storage_unavailable", "Media storage is unavailable")
	}
	title := ""
	if clip != nil {
		title = clip.Title
	}
	wavKey := clipWAVObjectKey(clipID)

	// 1. Primary lossless (or permanently clip_unavailable) WAV cache hit:
	// shared across all callers, instant presign.
	if info, err := store.Stat(ctx, wavKey); err == nil && info != nil {
		dl, perr := uc.presignDownload(ctx, store, wavKey, clipID, title, "wav")
		if perr != nil {
			log.Error("suno gateway presign cached wav failed", "request_id", reqID, "clip_id", clipID, "err", perr)
			return v0ErrorResponse(reqID, http.StatusServiceUnavailable, "storage_unavailable", "Failed to generate download URL")
		}
		return v0DownloadJSONResponse(reqID, dl)
	}

	var groupID *uuid.UUID
	if key != nil {
		groupID = key.GroupID
	}

	// 2. Fallback WAV cache hit: only served when this caller cannot currently
	// obtain an upstream lossless WAV (external clip, cross-group owner,
	// inactive owner, or owner in WAV cooldown). Eligible callers skip this so
	// they can still fetch and promote the true lossless WAV into audio.wav.
	if !uc.canAttemptOwnerLossless(ctx, groupID, clipID, clip) {
		fbKey := clipFallbackWAVObjectKey(clipID)
		if info, err := store.Stat(ctx, fbKey); err == nil && info != nil {
			dl, perr := uc.presignDownload(ctx, store, fbKey, clipID, title, "wav")
			if perr != nil {
				log.Error("suno gateway presign fallback wav failed", "request_id", reqID, "clip_id", clipID, "err", perr)
				return v0ErrorResponse(reqID, http.StatusServiceUnavailable, "storage_unavailable", "Failed to generate download URL")
			}
			return v0DownloadJSONResponse(reqID, dl)
		}
	}

	// 3. Surface any one-shot terminal error recorded by the background worker
	// (GETDEL clears it so a subsequent client retry starts a fresh export).
	if errState, err := uc.state.TakeWAVExportError(ctx, wavErrorKey(clipID, groupID)); err == nil && errState != nil {
		status := errState.StatusCode
		if status < 400 || status > 599 {
			status = http.StatusBadGateway
		}
		code := errState.Code
		if code == "" {
			code = "upstream_error"
		}
		msg := errState.Message
		if msg == "" {
			msg = "Failed to export WAV"
		}
		return v0ErrorResponse(reqID, status, code, msg)
	}

	// 3b. Uncached external clip (no local suno_clips record and no cached
	// source audio) requires an upstream account to fetch audio; fail fast
	// when the target group/pool has no eligible non-cooled account.
	if clip == nil {
		if srcKey, _ := uc.findCachedSourceAudioKey(ctx, store, clipID); srcKey == "" {
			if errResp := uc.checkExternalAudioAccountAvailable(ctx, reqID, groupID); errResp != nil {
				return errResp
			}
		}
	}

	// 4. Enqueue asynchronous background export via Asynq (TaskID deduplicates
	// across all replicas without any distributed Redis lock).
	if uc.pipeline == nil || uc.pipeline.queue == nil {
		return v0ErrorResponse(reqID, http.StatusServiceUnavailable, "queue_unavailable", "Background WAV export queue is unavailable")
	}
	if err := uc.pipeline.queue.EnqueueExportWAV(ctx, SunoExportWAVPayload{
		ClipID:  clipID,
		GroupID: groupID,
	}); err != nil {
		log.Error("suno gateway enqueue wav export failed", "request_id", reqID, "clip_id", clipID, "err", err)
		return v0ErrorResponse(reqID, http.StatusServiceUnavailable, "queue_unavailable", "Failed to schedule WAV export")
	}
	msg := "WAV export is in progress; call again in a few seconds"
	return v0DownloadJSONResponse(reqID, &V0AudioDownloadResponse{
		Status:  "processing",
		Format:  "wav",
		Message: &msg,
	})
}

type wavWorkerOutcome int

const (
	wavWorkerFallback wavWorkerOutcome = iota
	wavWorkerDone
	wavWorkerRetry
)

// ProcessExportWAV executes a background suno:export_wav Asynq task.
//
// Returning nil releases Asynq's TaskID immediately; returning a non-nil error
// keeps TaskID occupied while Asynq schedules a retry. On any non-retryable
// failure or on the final retry attempt (retried >= maxRetry), this method
// records the terminal error in Redis (suno_wav_error) and returns nil so the
// TaskID is never stranded in Asynq's archive queue.
func (uc *SunoGatewayUsecase) ProcessExportWAV(ctx context.Context, p SunoExportWAVPayload, retried, maxRetry int) error {
	clipID := strings.TrimSpace(p.ClipID)
	if clipID == "" {
		return nil
	}
	workCtx, cancel := context.WithTimeout(ctx, sunoWAVWorkerAttemptTimeout)
	defer cancel()

	errKey := wavErrorKey(clipID, p.GroupID)
	failOrRetry := func(status int, code, msg string, retryable bool) error {
		if !retryable || (maxRetry > 0 && retried >= maxRetry) {
			uc.recordWAVExportError(workCtx, errKey, &SunoWAVExportError{
				StatusCode: status,
				Code:       code,
				Message:    msg,
			})
			return nil
		}
		return fmt.Errorf("%s: %s", code, msg)
	}

	store := uc.objectStore()
	if store == nil {
		return failOrRetry(http.StatusServiceUnavailable, "storage_unavailable", "Media storage is unavailable", true)
	}
	wavKey := clipWAVObjectKey(clipID)

	// 1. Idempotent fast exit if primary WAV already exists in S3.
	if info, err := store.Stat(workCtx, wavKey); err == nil && info != nil {
		return nil
	}

	var clip *SunoClip
	if uc.pipeline != nil {
		if c, err := uc.pipeline.GetClip(workCtx, clipID); err == nil && c != nil {
			clip = c
		}
	}

	// 2. Prefer Suno's lossless WAV export on the owning account when known,
	// within the caller's group, active, and not in WAV download cooldown.
	permanentClipDenial := false
	if ownerID := uc.resolveClipOwnerAccountID(workCtx, clipID, clip); ownerID != uuid.Nil {
		outcome, clipDenied, errState := uc.tryOwnerLosslessWAVWorker(workCtx, store, p.GroupID, ownerID, clipID, wavKey)
		switch outcome {
		case wavWorkerDone:
			return nil
		case wavWorkerRetry:
			if errState == nil {
				errState = &SunoWAVExportError{
					StatusCode: http.StatusBadGateway,
					Code:       "upstream_error",
					Message:    "Failed to export lossless WAV from upstream; retry shortly",
				}
			}
			return failOrRetry(errState.StatusCode, errState.Code, errState.Message, true)
		}
		permanentClipDenial = clipDenied
	}

	// 3. Fallback: write to clips/{id}/audio_fallback.wav so cross-group,
	// inactive-owner, or WAV-cooled fallbacks never overwrite audio.wav and
	// block a future lossless export. Only promote directly to audio.wav when
	// the clip's own account explicitly confirmed this clip cannot be exported.
	targetKey := clipFallbackWAVObjectKey(clipID)
	if permanentClipDenial {
		targetKey = wavKey
	}
	if info, err := store.Stat(workCtx, targetKey); err == nil && info != nil {
		return nil
	}

	if uc.audio == nil {
		return failOrRetry(http.StatusServiceUnavailable, "wav_unavailable", "Lossless WAV export unavailable and local audio converter is not configured", false)
	}
	rawAudio, srcExt, srcStatus, srcErr := uc.loadOrFetchSourceAudioForWorker(workCtx, p.GroupID, store, clipID, clip)
	if srcErr != nil {
		return failOrRetry(srcErr.StatusCode, srcErr.Code, srcErr.Message, srcErr.StatusCode >= 500)
	}
	if srcStatus == "processing" || len(rawAudio) == 0 {
		return failOrRetry(http.StatusServiceUnavailable, "wav_processing_timeout", "Audio clip is still being prepared; retry shortly", true)
	}

	if uc.wavSem != nil {
		timer := time.NewTimer(sunoWAVTranscodeWait)
		select {
		case uc.wavSem <- struct{}{}:
			timer.Stop()
			defer func() { <-uc.wavSem }()
		case <-timer.C:
			return failOrRetry(http.StatusServiceUnavailable, "wav_busy", "WAV conversion queue is busy; retry shortly", true)
		case <-workCtx.Done():
			timer.Stop()
			return failOrRetry(http.StatusServiceUnavailable, "wav_timeout", "WAV export timed out; retry shortly", true)
		}
	}

	wavBytes, terr := uc.audio.ToStereoWAV(workCtx, rawAudio, "."+srcExt)
	if terr != nil {
		log.Warn("suno worker local wav transcode failed", "clip_id", clipID, "ext", srcExt, "err", terr)
		if errors.Is(terr, context.DeadlineExceeded) || errors.Is(terr, context.Canceled) {
			return failOrRetry(http.StatusServiceUnavailable, "wav_timeout", "WAV transcoding timed out; retry shortly", true)
		}
		return failOrRetry(http.StatusInternalServerError, "wav_transcode_failed", "Failed to convert audio to WAV", false)
	}
	if _, err := store.Put(workCtx, targetKey, bytes.NewReader(wavBytes), int64(len(wavBytes)), "audio/wav"); err != nil {
		log.Error("suno worker store transcoded wav failed", "clip_id", clipID, "key", targetKey, "err", err)
		return failOrRetry(http.StatusServiceUnavailable, "storage_unavailable", "Failed to store WAV file", true)
	}
	return nil
}

// AbandonExportWAV is a safety net invoked by Asynq's ErrorHandler if the final
// retry is forcibly terminated (e.g. hard Asynq timeout) before ProcessExportWAV
// records its own terminal error.
func (uc *SunoGatewayUsecase) AbandonExportWAV(ctx context.Context, p SunoExportWAVPayload, err error) {
	clipID := strings.TrimSpace(p.ClipID)
	if clipID == "" {
		return
	}
	log.Warn("suno wav export task exhausted", "clip_id", clipID, "err", err)
	uc.recordWAVExportError(ctx, wavErrorKey(clipID, p.GroupID), &SunoWAVExportError{
		StatusCode: http.StatusServiceUnavailable,
		Code:       "upstream_unavailable",
		Message:    "WAV export timed out; retry shortly",
	})
}

func (uc *SunoGatewayUsecase) recordWAVExportError(ctx context.Context, errKey string, state *SunoWAVExportError) {
	if state == nil {
		return
	}
	sctx, cancel := settleCtx(ctx)
	defer cancel()
	if err := uc.state.SetWAVExportError(sctx, errKey, state, sunoWAVErrorTTL); err != nil {
		log.Warn("suno gateway record wav export error failed", "key", errKey, "err", err)
	}
}

// ProcessExportMP3 executes a background suno:export_mp3 Asynq task.
//
// It decodes the clip's locally stored (or zero-credit playback-decrypted)
// source audio and encodes a 192 kbps CBR MP3 cached at clips/{id}/audio.mp3
// without ever spending Suno's upstream download quota.
func (uc *SunoGatewayUsecase) ProcessExportMP3(ctx context.Context, p SunoExportMP3Payload, retried, maxRetry int) error {
	clipID := strings.TrimSpace(p.ClipID)
	if clipID == "" {
		return nil
	}
	workCtx, cancel := context.WithTimeout(ctx, sunoMP3WorkerAttemptTimeout)
	defer cancel()

	errKey := mp3ErrorKey(clipID, p.GroupID)
	failOrRetry := func(status int, code, msg string, retryable bool) error {
		if !retryable || (maxRetry > 0 && retried >= maxRetry) {
			uc.recordMP3ExportError(workCtx, errKey, &SunoWAVExportError{
				StatusCode: status,
				Code:       code,
				Message:    msg,
			})
			return nil
		}
		return fmt.Errorf("%s: %s", code, msg)
	}

	store := uc.objectStore()
	if store == nil {
		return failOrRetry(http.StatusServiceUnavailable, "storage_unavailable", "Media storage is unavailable", true)
	}
	mp3Key := clipMP3ObjectKey(clipID)

	// 1. Idempotent fast exit if MP3 already exists in S3.
	if info, err := store.Stat(workCtx, mp3Key); err == nil && info != nil {
		return nil
	}

	var clip *SunoClip
	if uc.pipeline != nil {
		if c, err := uc.pipeline.GetClip(workCtx, clipID); err == nil && c != nil {
			clip = c
		}
	}

	rawAudio, srcExt, srcStatus, srcErr := uc.loadOrFetchSourceAudioForWorker(workCtx, p.GroupID, store, clipID, clip)
	if srcErr != nil {
		return failOrRetry(srcErr.StatusCode, srcErr.Code, srcErr.Message, srcErr.StatusCode >= 500)
	}
	if srcStatus == "processing" || len(rawAudio) == 0 {
		return failOrRetry(http.StatusServiceUnavailable, "mp3_processing_timeout", "Audio clip is still being prepared; retry shortly", true)
	}

	// If the source audio is already MP3 (e.g. legacy Suno clip or external MP3),
	// ensure it is stored under clips/{id}/audio.mp3 without lossy re-encoding.
	if srcExt == "mp3" {
		if info, err := store.Stat(workCtx, mp3Key); err == nil && info != nil {
			return nil
		}
		if _, err := store.Put(workCtx, mp3Key, bytes.NewReader(rawAudio), int64(len(rawAudio)), "audio/mpeg"); err != nil {
			log.Error("suno worker store source mp3 failed", "clip_id", clipID, "key", mp3Key, "err", err)
			return failOrRetry(http.StatusServiceUnavailable, "storage_unavailable", "Failed to store MP3 file", true)
		}
		return nil
	}

	if uc.audio == nil {
		return failOrRetry(http.StatusServiceUnavailable, "mp3_unavailable", "Local audio converter is not configured", false)
	}

	if uc.wavSem != nil {
		timer := time.NewTimer(sunoWAVTranscodeWait)
		select {
		case uc.wavSem <- struct{}{}:
			timer.Stop()
			defer func() { <-uc.wavSem }()
		case <-timer.C:
			return failOrRetry(http.StatusServiceUnavailable, "mp3_busy", "Audio conversion queue is busy; retry shortly", true)
		case <-workCtx.Done():
			timer.Stop()
			return failOrRetry(http.StatusServiceUnavailable, "mp3_timeout", "MP3 conversion timed out; retry shortly", true)
		}
	}

	mp3Bytes, terr := uc.audio.ToMP3(workCtx, rawAudio, "."+srcExt)
	if terr != nil {
		log.Warn("suno worker local mp3 transcode failed", "clip_id", clipID, "ext", srcExt, "err", terr)
		if errors.Is(terr, context.DeadlineExceeded) || errors.Is(terr, context.Canceled) {
			return failOrRetry(http.StatusServiceUnavailable, "mp3_timeout", "MP3 transcoding timed out; retry shortly", true)
		}
		return failOrRetry(http.StatusInternalServerError, "mp3_transcode_failed", "Failed to convert audio to MP3", false)
	}
	if _, err := store.Put(workCtx, mp3Key, bytes.NewReader(mp3Bytes), int64(len(mp3Bytes)), "audio/mpeg"); err != nil {
		log.Error("suno worker store transcoded mp3 failed", "clip_id", clipID, "key", mp3Key, "err", err)
		return failOrRetry(http.StatusServiceUnavailable, "storage_unavailable", "Failed to store MP3 file", true)
	}
	return nil
}

// AbandonExportMP3 is a safety net invoked by Asynq's ErrorHandler if the final
// retry is forcibly terminated before ProcessExportMP3 records its own error.
func (uc *SunoGatewayUsecase) AbandonExportMP3(ctx context.Context, p SunoExportMP3Payload, err error) {
	clipID := strings.TrimSpace(p.ClipID)
	if clipID == "" {
		return
	}
	log.Warn("suno mp3 export task exhausted", "clip_id", clipID, "err", err)
	uc.recordMP3ExportError(ctx, mp3ErrorKey(clipID, p.GroupID), &SunoWAVExportError{
		StatusCode: http.StatusServiceUnavailable,
		Code:       "mp3_timeout",
		Message:    "MP3 conversion timed out; retry shortly",
	})
}

func (uc *SunoGatewayUsecase) recordMP3ExportError(ctx context.Context, errKey string, state *SunoWAVExportError) {
	if state == nil {
		return
	}
	sctx, cancel := settleCtx(ctx)
	defer cancel()
	if err := uc.state.SetMP3ExportError(sctx, errKey, state, sunoMP3ErrorTTL); err != nil {
		log.Warn("suno gateway record mp3 export error failed", "key", errKey, "err", err)
	}
}

func (uc *SunoGatewayUsecase) resolveClipOwnerAccountID(ctx context.Context, clipID string, clip *SunoClip) uuid.UUID {
	if clip != nil && clip.AccountID != uuid.Nil {
		return clip.AccountID
	}
	if uc.resources != nil {
		if res, err := uc.resources.Get(ctx, SunoResourceClip, clipID); err == nil && res != nil && res.AccountID != uuid.Nil {
			return res.AccountID
		}
	}
	return uuid.Nil
}

// tryOwnerLosslessWAVWorker attempts Suno's lossless WAV export on the clip's
// owning account. Transient failures return wavWorkerRetry so Asynq retries
// without permanently overwriting clips/{id}/audio.wav with a lossy transcode.
// Deterministic unavailability returns wavWorkerFallback (and permanentClipDenial
// is true ONLY when the clip's own account explicitly confirmed this specific
// clip cannot be exported as lossless WAV).
func (uc *SunoGatewayUsecase) tryOwnerLosslessWAVWorker(
	ctx context.Context,
	store ObjectStore,
	groupID *uuid.UUID,
	ownerID uuid.UUID,
	clipID, wavKey string,
) (wavWorkerOutcome, bool, *SunoWAVExportError) {
	if uc.accounts == nil || uc.tokens == nil {
		return wavWorkerFallback, false, nil
	}
	acc, err := uc.accounts.Get(ctx, ownerID)
	if err != nil || acc == nil || acc.Status != SunoAccountStatusActive {
		return wavWorkerFallback, false, nil
	}
	// Never spend another group's lossless WAV download quota when the client
	// API key is bound to a specific account group.
	if groupID != nil && (acc.GroupID == nil || *acc.GroupID != *groupID) {
		return wavWorkerFallback, false, nil
	}
	grp := loadGroup(ctx, uc.groups, groupID)
	if !accountMatchesPlanAndGroup(acc, grp, true) {
		return wavWorkerFallback, false, nil
	}
	if cooled, _, err := uc.state.IsWAVDownloadCooledDown(ctx, ownerID); err == nil && cooled {
		return wavWorkerFallback, false, nil
	}
	if marked, err := uc.state.IsWAVLosslessUnavailable(ctx, clipID); err == nil && marked {
		return wavWorkerFallback, false, nil
	}
	// Credit-only cooldowns (out_of_credits / past_due) do NOT block WAV
	// downloads. Transient fault/rate-limit cooldowns trigger retry rather than
	// permanently caching a lossy fallback WAV.
	if acc.CooldownUntil != nil && acc.CooldownUntil.After(uc.now()) && !isCreditsOnlyCooldown(acc) {
		return wavWorkerRetry, false, &SunoWAVExportError{
			StatusCode: http.StatusServiceUnavailable,
			Code:       "upstream_unavailable",
			Message:    "Owning account is temporarily cooling down; retry in a moment",
		}
	}
	drv := uc.drivers[acc.AuthType]
	wavDrv, ok := drv.(SunoWAVDriver)
	if !ok {
		return wavWorkerFallback, false, nil
	}
	wavRoute := SunoGatewayRoute{Operation: "export", Capability: SunoCapAudio, FreeCredits: true, RequiresPaidPlan: true}
	recordOwnerWAVFailure := func(target *SunoAccount, fe *SunoFailoverError) {
		if ctx.Err() != nil || target == nil || fe == nil || !fe.ShouldFailover() {
			return
		}
		if fe.CountsAgainstAccount() && uc.accounts != nil {
			_ = uc.accounts.RecordCallResult(ctx, target.ID, false, uc.now())
		}
		uc.applyAccountEffect(ctx, target, wavRoute, fe)
	}

	tok, freshAcc, err := uc.tokens.AccessToken(ctx, acc.ID)
	if err != nil {
		log.Warn("suno wav worker owner token refresh failed", "account_id", acc.ID, "clip_id", clipID, "err", err)
		recordOwnerWAVFailure(acc, classifyTokenFailure(err))
		return wavWorkerRetry, false, &SunoWAVExportError{
			StatusCode: http.StatusServiceUnavailable,
			Code:       "upstream_unavailable",
			Message:    "Failed to authenticate owning account for WAV export; retry shortly",
		}
	}
	if freshAcc != nil {
		acc = freshAcc
	}
	var proxyChain ProxyChain
	if uc.proxies != nil {
		p, perr := uc.proxies.ResolveProxyChain(ctx, acc.ProxyID)
		if perr != nil {
			if isDeterministicProxyUnavailable(perr) {
				log.Info("suno wav worker owner proxy disabled/expired; falling back to local transcode",
					"account_id", acc.ID, "clip_id", clipID, "err", perr)
				return wavWorkerFallback, false, nil
			}
			log.Warn("suno wav worker owner proxy resolution failed", "account_id", acc.ID, "clip_id", clipID, "err", perr)
			recordOwnerWAVFailure(acc, classifyTokenFailure(perr))
			return wavWorkerRetry, false, &SunoWAVExportError{
				StatusCode: http.StatusServiceUnavailable,
				Code:       "upstream_unavailable",
				Message:    "Upstream proxy unavailable for WAV export; retry shortly",
			}
		}
		proxyChain = p
	}
	callExport := func(accessTok string) (*SunoWAVExportResult, error) {
		return wavDrv.ExportWAV(ctx, SunoUpstreamRequest{
			Account:     acc,
			AccessToken: accessTok,
			ProxyChain:  proxyChain,
		}, clipID)
	}
	res, err := callExport(tok)
	if err != nil && SunoUpstreamStatus(err) == http.StatusUnauthorized {
		freshTok, refreshedAcc, rerr := uc.tokens.ForceRefreshAccessToken(ctx, acc.ID)
		if rerr != nil {
			log.Warn("suno wav worker owner token force refresh failed", "account_id", acc.ID, "clip_id", clipID, "err", rerr)
			recordOwnerWAVFailure(acc, classifyTokenFailure(rerr))
			return wavWorkerRetry, false, &SunoWAVExportError{
				StatusCode: http.StatusServiceUnavailable,
				Code:       "upstream_unavailable",
				Message:    "Failed to authenticate owning account for WAV export; retry shortly",
			}
		}
		if refreshedAcc != nil {
			acc = refreshedAcc
		}
		res, err = callExport(freshTok)
	}
	if err != nil {
		if ctx.Err() != nil {
			return wavWorkerRetry, false, &SunoWAVExportError{
				StatusCode: http.StatusServiceUnavailable,
				Code:       "wav_timeout",
				Message:    "WAV export timed out; retry shortly",
			}
		}
		fe := classifySunoError(err)
		if fe.ShouldFailover() {
			log.Warn("suno wav worker upstream export transient failure", "account_id", acc.ID, "clip_id", clipID, "err", err)
			recordOwnerWAVFailure(acc, fe)
			return wavWorkerRetry, false, &SunoWAVExportError{
				StatusCode: http.StatusBadGateway,
				Code:       "upstream_error",
				Message:    "Failed to export lossless WAV from upstream; retry shortly",
			}
		}
		if fe.Action == ActionRequeue {
			log.Warn("suno wav worker gateway transient failure", "account_id", acc.ID, "clip_id", clipID, "err", err)
			return wavWorkerRetry, false, &SunoWAVExportError{
				StatusCode: http.StatusServiceUnavailable,
				Code:       "upstream_unavailable",
				Message:    "WAV export is temporarily unavailable; retry shortly",
			}
		}
		// A definitive refusal or an unusable payload: the lossless export is
		// not to be had, so the clip is transcoded instead. The copy goes to
		// the fallback key and never takes the place of a later lossless one.
		// The clip is marked for a while so the download handler serves that
		// copy instead of queueing another export: without the mark, a caller
		// that may still try the owner would poll "processing" for good.
		var merr error = errors.New("account state store is not configured")
		merr = uc.state.MarkWAVLosslessUnavailable(ctx, clipID, sunoWAVLosslessUnavailableTTL)
		if merr != nil {
			log.Warn("suno wav worker could not mark lossless export unavailable", "clip_id", clipID, "err", merr)
			return wavWorkerRetry, false, &SunoWAVExportError{
				StatusCode: http.StatusServiceUnavailable,
				Code:       "upstream_unavailable",
				Message:    "WAV export is temporarily unavailable; retry shortly",
			}
		}
		log.Warn("suno wav worker lossless export unavailable; falling back to local transcode", "account_id", acc.ID, "clip_id", clipID, "err", err)
		return wavWorkerFallback, false, nil
	}
	if res == nil {
		log.Warn("suno wav worker upstream export returned nil result", "account_id", acc.ID, "clip_id", clipID)
		return wavWorkerRetry, false, &SunoWAVExportError{
			StatusCode: http.StatusBadGateway,
			Code:       "upstream_error",
			Message:    "Failed to export lossless WAV from upstream; retry shortly",
		}
	}

	switch res.Status {
	case "ok":
		if len(res.WAV) == 0 {
			return wavWorkerRetry, false, &SunoWAVExportError{
				StatusCode: http.StatusBadGateway,
				Code:       "upstream_error",
				Message:    "Upstream returned empty WAV payload; retry shortly",
			}
		}
		if _, err := store.Put(ctx, wavKey, bytes.NewReader(res.WAV), int64(len(res.WAV)), "audio/wav"); err != nil {
			log.Error("suno wav worker store lossless wav failed", "clip_id", clipID, "err", err)
			return wavWorkerRetry, false, &SunoWAVExportError{
				StatusCode: http.StatusServiceUnavailable,
				Code:       "storage_unavailable",
				Message:    "Failed to store WAV file",
			}
		}
		uc.recordSuccess(ctx, acc.ID)
		return wavWorkerDone, false, nil
	case "processing":
		return wavWorkerRetry, false, &SunoWAVExportError{
			StatusCode: http.StatusServiceUnavailable,
			Code:       "wav_processing_timeout",
			Message:    "Upstream WAV conversion timed out; retry shortly",
		}
	case "quota_exhausted", "unavailable":
		ttl := res.CooldownTTL
		if ttl <= 0 {
			if res.Status == "quota_exhausted" {
				ttl = sunoWAVQuotaCooldownTTL
			} else {
				ttl = sunoWAVPlanCooldownTTL
			}
		}
		_ = uc.state.SetWAVDownloadCooldown(ctx, acc.ID, ttl, res.Status)
		log.Info("suno account wav download cooled down; falling back to local transcode",
			"account_id", acc.ID, "clip_id", clipID, "reason", res.Status)
		return wavWorkerFallback, false, nil
	case "clip_unavailable":
		log.Info("suno clip lossless wav unavailable; falling back to local transcode without account cooldown",
			"account_id", acc.ID, "clip_id", clipID, "message", res.Message)
		return wavWorkerFallback, true, nil
	default:
		return wavWorkerFallback, false, nil
	}
}

func (uc *SunoGatewayUsecase) loadOrFetchSourceAudioForWorker(
	ctx context.Context,
	groupID *uuid.UUID,
	store ObjectStore,
	clipID string,
	clip *SunoClip,
) (raw []byte, ext string, status string, errState *SunoWAVExportError) {
	// 1. Try local clip's stored audio key first.
	var objKey string
	if clip != nil && clip.AudioObjectKey != "" {
		objKey = clip.AudioObjectKey
		ext = audioExtFromObjectKey(objKey)
	} else {
		objKey, ext = uc.findCachedSourceAudioKey(ctx, store, clipID)
	}
	if objKey != "" {
		rc, err := store.Open(ctx, objKey)
		if err == nil {
			defer rc.Close()
			b, rerr := io.ReadAll(io.LimitReader(rc, 100<<20))
			if rerr == nil && len(b) > 0 {
				return b, ext, "complete", nil
			}
		}
	}

	// 2. Not cached in S3 yet (external clip or uncached audio): fetch & decrypt
	// across accounts using any active pool account in the caller's group (0 credits).
	extRes, fetchErr := uc.fetchExternalAudioByGroup(ctx, "", groupID, clipID)
	if fetchErr != nil {
		return nil, "", "", fetchErr
	}
	if extRes.Status == "processing" {
		return nil, "", "processing", nil
	}
	if extRes.Status == "not_found" || len(extRes.Audio) == 0 {
		return nil, "", "", &SunoWAVExportError{
			StatusCode: http.StatusNotFound,
			Code:       "not_found",
			Message:    "Audio clip not found",
		}
	}

	storedKey, ct := audioObjectKey(clipID, extRes.ContentType)
	if _, err := store.Put(ctx, storedKey, bytes.NewReader(extRes.Audio), int64(len(extRes.Audio)), ct); err != nil {
		log.Warn("suno worker cache external audio before wav transcode failed", "clip_id", clipID, "err", err)
	}
	return extRes.Audio, audioExtFromObjectKey(storedKey), "complete", nil
}

// checkExternalAudioAccountAvailable performs a lightweight preflight check
// before enqueueing an asynchronous WAV/MP3 export for an uncached external
// clip (no local suno_clips record and no cached source audio). If no eligible
// non-cooled account exists in the target group/pool, callers fail fast with
// 503 pool_unavailable instead of polling "processing" until timeout.
func (uc *SunoGatewayUsecase) checkExternalAudioAccountAvailable(
	ctx context.Context,
	reqID string,
	groupID *uuid.UUID,
) *SunoGatewayResponse {
	if uc.accounts == nil || uc.tokens == nil {
		return v0ErrorResponse(reqID, http.StatusServiceUnavailable, SunoCodePoolUnavailable, "No active Suno account is available to fetch audio")
	}
	fetchRoute := SunoGatewayRoute{
		Operation:    "export",
		Capability:   SunoCapAudio,
		AffinityMode: AffinityNone,
		FreeCredits:  true,
	}
	res := uc.resolveRouteCandidates(ctx, groupID, fetchRoute, false)
	if len(res.Candidates) == 0 {
		if res.StatusCode == http.StatusInternalServerError {
			return v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Internal server error")
		}
		msg := res.ErrMsg
		if msg == "" {
			msg = "No active Suno account is available to fetch audio"
		}
		return v0ErrorResponse(reqID, http.StatusServiceUnavailable, SunoCodePoolUnavailable, msg)
	}
	for _, acc := range res.Candidates {
		if _, ok := uc.drivers[acc.AuthType].(SunoExternalAudioFetcher); ok {
			return nil
		}
	}
	return v0ErrorResponse(reqID, http.StatusServiceUnavailable, SunoCodePoolUnavailable, "No capable Suno account is available to fetch audio")
}

func (uc *SunoGatewayUsecase) fetchExternalAudio(
	ctx context.Context,
	reqID string,
	key *SunoAPIKey,
	clipID string,
) (*SunoExternalClipAudioResult, *SunoGatewayResponse) {
	var groupID *uuid.UUID
	if key != nil {
		groupID = key.GroupID
	}
	res, errState := uc.fetchExternalAudioByGroup(ctx, reqID, groupID, clipID)
	if errState != nil {
		return nil, v0ErrorResponse(reqID, errState.StatusCode, errState.Code, errState.Message)
	}
	return res, nil
}

func (uc *SunoGatewayUsecase) fetchExternalAudioByGroup(
	ctx context.Context,
	reqID string,
	groupID *uuid.UUID,
	clipID string,
) (*SunoExternalClipAudioResult, *SunoWAVExportError) {
	if uc.accounts == nil || uc.tokens == nil {
		return nil, &SunoWAVExportError{StatusCode: http.StatusServiceUnavailable, Code: SunoCodePoolUnavailable, Message: "Account pool is unavailable"}
	}
	fetchRoute := SunoGatewayRoute{
		Operation:    "export",
		Capability:   SunoCapAudio,
		AffinityMode: AffinityNone,
		FreeCredits:  true,
	}
	res := uc.resolveRouteCandidates(ctx, groupID, fetchRoute, false)
	if len(res.Candidates) == 0 {
		status := res.StatusCode
		if status < http.StatusInternalServerError {
			status = http.StatusServiceUnavailable
		}
		code := res.Code
		if code == "" {
			code = SunoCodePoolUnavailable
		}
		msg := res.ErrMsg
		if msg == "" {
			msg = "No active Suno account is available to fetch audio"
		}
		return nil, &SunoWAVExportError{StatusCode: status, Code: code, Message: msg}
	}
	eligible := make([]*SunoAccount, 0, len(res.Candidates))
	for _, acc := range res.Candidates {
		if _, ok := uc.drivers[acc.AuthType].(SunoExternalAudioFetcher); ok {
			eligible = append(eligible, acc)
		}
	}
	if len(eligible) == 0 {
		return nil, &SunoWAVExportError{StatusCode: http.StatusServiceUnavailable, Code: SunoCodePoolUnavailable, Message: "No capable Suno account is available to fetch audio"}
	}

	run := runWithFailover(ctx, uc, eligible, fetchRoute, nil, nil, func(ctx context.Context, acc *SunoAccount) (*SunoExternalClipAudioResult, int, *SunoFailoverError) {
		fetcher := uc.drivers[acc.AuthType].(SunoExternalAudioFetcher)
		tok, freshAcc, err := uc.tokens.AccessToken(ctx, acc.ID)
		if err != nil {
			return nil, 0, classifyTokenFailure(err)
		}
		if freshAcc != nil {
			acc = freshAcc
		}
		var proxyChain ProxyChain
		if uc.proxies != nil {
			p, perr := uc.proxies.ResolveProxyChain(ctx, acc.ProxyID)
			if perr != nil {
				return nil, 0, classifyTokenFailure(perr)
			}
			proxyChain = p
		}
		callFetch := func(accessTok string) (*SunoExternalClipAudioResult, error) {
			return fetcher.FetchExternalClipAudio(ctx, SunoUpstreamRequest{
				Account:     acc,
				AccessToken: accessTok,
				ProxyChain:  proxyChain,
			}, clipID)
		}
		out, err := callFetch(tok)
		if err != nil && SunoUpstreamStatus(err) == http.StatusUnauthorized {
			freshTok, refreshedAcc, rerr := uc.tokens.ForceRefreshAccessToken(ctx, acc.ID)
			if rerr != nil {
				return nil, 0, classifyTokenFailure(rerr)
			}
			if refreshedAcc != nil {
				acc = refreshedAcc
			}
			out, err = callFetch(freshTok)
		}
		if err != nil {
			fe := classifySunoError(err)
			return nil, fe.StatusCode, fe
		}
		return out, http.StatusOK, nil
	})
	if run.Succeeded && run.Value != nil {
		uc.recordSuccess(ctx, run.Account.ID)
		return run.Value, nil
	}
	if run.LastErr != nil {
		if run.LastErr.StatusCode == http.StatusNotFound {
			return nil, &SunoWAVExportError{StatusCode: http.StatusNotFound, Code: "not_found", Message: "Audio clip not found"}
		}
		if errors.Is(run.LastErr, ErrSunoMediaInvalid) {
			log.Warn("suno external clip audio invalid payload", "request_id", reqID, "clip_id", clipID, "err", run.LastErr)
			return nil, &SunoWAVExportError{StatusCode: http.StatusBadGateway, Code: "upstream_error", Message: "Failed to fetch external audio clip"}
		}
		if run.LastErr.Scope == ScopeRequest {
			status := run.LastErr.StatusCode
			if status < 400 || status >= 500 {
				status = http.StatusBadRequest
			}
			return nil, &SunoWAVExportError{
				StatusCode: status,
				Code:       firstNonEmpty(strings.TrimSpace(run.LastErr.UpstreamCode), defaultV0ErrorCodeForStatus(status)),
				Message:    firstNonEmpty(trimErr(run.LastErr.Message), "Failed to fetch external audio clip"),
			}
		}
		if run.LastErr.UpstreamCode == "upstream_timeout" {
			return nil, &SunoWAVExportError{StatusCode: http.StatusGatewayTimeout, Code: "upstream_timeout", Message: "Timed out fetching external audio clip"}
		}
		log.Warn("suno external clip audio fetch failed", "request_id", reqID, "clip_id", clipID, "err", run.LastErr)
		return nil, &SunoWAVExportError{StatusCode: http.StatusServiceUnavailable, Code: SunoCodePoolUnavailable, Message: "No eligible upstream Suno account available to fetch audio"}
	}
	return nil, &SunoWAVExportError{StatusCode: http.StatusNotFound, Code: "not_found", Message: "Audio clip not found"}
}

func (uc *SunoGatewayUsecase) findCachedSourceAudioKey(ctx context.Context, store ObjectStore, clipID string) (string, string) {
	for _, cand := range []struct {
		key string
		ext string
	}{
		{"clips/" + clipID + "/audio.m4a", "m4a"},
		{"clips/" + clipID + "/audio.mp3", "mp3"},
	} {
		if info, err := store.Stat(ctx, cand.key); err == nil && info != nil {
			return cand.key, cand.ext
		}
	}
	return "", ""
}

func (uc *SunoGatewayUsecase) presignDownload(
	ctx context.Context,
	store ObjectStore,
	objKey, clipID, title, ext string,
) (*V0AudioDownloadResponse, error) {
	filename := sanitizeFilename(title, clipID) + "." + ext
	dl, err := ResolveDownloadURL(ctx, store, uc.now(), objKey, sunoPresignTTL, filename)
	if err != nil {
		return nil, err
	}
	resp := &V0AudioDownloadResponse{
		Status: "ok",
		Format: ext,
		URL:    &dl.URL,
	}
	if dl.ExpiresAt != nil {
		exp := dl.ExpiresAt.UTC().Format(time.RFC3339)
		resp.ExpiresAt = &exp
	}
	return resp, nil
}

func v0DownloadJSONResponse(reqID string, dl *V0AudioDownloadResponse) *SunoGatewayResponse {
	raw, _ := json.Marshal(dl)
	return &SunoGatewayResponse{
		StatusCode:  http.StatusOK,
		ContentType: "application/json",
		Body:        raw,
		RequestID:   reqID,
	}
}

func audioObjectKey(clipID, contentType string) (string, string) {
	key := ClipAudioObjectKeyForContentType(clipID, contentType)
	ct := strings.TrimSpace(contentType)
	if ct == "" {
		switch audioExtFromObjectKey(key) {
		case "m4a":
			ct = "audio/mp4"
		case "ogg":
			ct = "audio/ogg"
		case "wav":
			ct = "audio/wav"
		default:
			ct = "audio/mpeg"
		}
	}
	return key, ct
}

func isCreditsOnlyCooldown(a *SunoAccount) bool {
	if a == nil {
		return false
	}
	return a.CooldownReason == cooldownOutOfCredits || a.CooldownReason == cooldownPastDue
}
