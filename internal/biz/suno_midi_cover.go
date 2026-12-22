package biz

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/go-kratos/kratos/v3/log"
	"github.com/google/uuid"
)

// Non-wild model MIDI-to-Audio -> Cover compatibility flattening.
//
// Live-verified against Suno Studio:
//   - Native `user_uploaded_midi_id` only takes effect on `-wild` models
//     (`v6-wild` / `chirp-hawk-wild`, `v6.1-wild` / `chirp-junco-wild`).
//     Non-`-wild` models (`v6`, `v6.1`, `v6-mini`) accept the request with
//     HTTP 200 but silently ignore the uploaded MIDI.
//   - Rendering the same MIDI score to WAV, uploading it via Suno's 0-credit
//     audio upload (`POST /v0/audio/uploads`), and submitting a `Cover`
//     (`POST /v0/audio/{cover_clip_id}/covers`, default `audio_influence=0.7`)
//     achieves 1:1 note-for-note melody fidelity plus full custom-lyrics
//     singing on `v6.1` / `v6` / `v6-mini` across any eligible account.
//
// Therefore, when POST /v0/audio carries `midi_upload_id` and targets a
// non-`-wild` model, the gateway transparently renders the stored `.mid` file
// to WAV (cached in ObjectStore), uploads it once per (account, midi_upload_id)
// (cached in ObjectStore for multi-replica reuse), and rewrites the generation
// into a Cover request while keeping `-wild` models on the native MIDI path.

const defaultMIDICoverAudioInfluence = 0.7

func midiUploadKeyHash(midiUploadID string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(midiUploadID)))
	return hex.EncodeToString(sum[:16])
}

func midiUploadSourceObjectKey(midiUploadID string) string {
	return "midi_uploads/" + midiUploadKeyHash(midiUploadID) + "/source.mid"
}

func midiUploadRenderedWAVKey(midiUploadID string) string {
	return "midi_uploads/" + midiUploadKeyHash(midiUploadID) + "/rendered.wav"
}

func midiUploadAccountClipKey(midiUploadID string, accountID uuid.UUID) string {
	return "midi_uploads/" + midiUploadKeyHash(midiUploadID) + "/accounts/" + accountID.String() + ".clip"
}

func (uc *SunoGatewayUsecase) midiObjectStore() ObjectStore {
	if store := uc.objectStore(); store != nil {
		return store
	}
	if uc.files != nil {
		return uc.files.store
	}
	return nil
}

// persistMIDIUploadSource copies the original .mid bytes under a canonical
// private key indexed by midi_upload_id so later POST /v0/audio requests on
// non-wild models can render the score even after the original upload file is
// purged or on a different replica.
func (uc *SunoGatewayUsecase) persistMIDIUploadSource(ctx context.Context, midiUploadID, fileObjectKey string) {
	midiUploadID = strings.TrimSpace(midiUploadID)
	fileObjectKey = strings.TrimSpace(fileObjectKey)
	if uc == nil || midiUploadID == "" || fileObjectKey == "" {
		return
	}
	store := uc.midiObjectStore()
	if store == nil {
		return
	}
	rc, err := store.Open(ctx, fileObjectKey)
	if err != nil {
		log.Warn("suno midi upload could not read source file for cover cache", "midi_upload_id", midiUploadID, "key", fileObjectKey, "err", err)
		return
	}
	midiBytes, rerr := io.ReadAll(io.LimitReader(rc, SunoMIDIUploadMaxBytes+1))
	_ = rc.Close()
	if rerr != nil || len(midiBytes) == 0 || len(midiBytes) > SunoMIDIUploadMaxBytes {
		log.Warn("suno midi upload source file unreadable for cover cache", "midi_upload_id", midiUploadID, "err", rerr)
		return
	}
	dstKey := midiUploadSourceObjectKey(midiUploadID)
	if _, perr := store.Put(ctx, dstKey, bytes.NewReader(midiBytes), int64(len(midiBytes)), "audio/midi"); perr != nil {
		log.Warn("suno midi upload persist source copy failed", "midi_upload_id", midiUploadID, "dst", dstKey, "err", perr)
	}
}

func extractMIDIUploadID(body []byte) string {
	if len(body) == 0 {
		return ""
	}
	var parsed struct {
		MIDIUploadID string `json:"midi_upload_id"`
	}
	if json.Unmarshal(body, &parsed) != nil {
		return ""
	}
	return strings.TrimSpace(parsed.MIDIUploadID)
}

// shouldFlattenMIDIToCover reports whether a POST /v0/audio request carrying
// midi_upload_id targets a non-wild model and should be flattened into
// MIDI -> WAV -> 0-credit audio upload -> Cover.
//
// Omitted model + midi_upload_id defaults to v6-wild (native MIDI path).
func shouldFlattenMIDIToCover(midiUploadID, model, requiredModel string) bool {
	if strings.TrimSpace(midiUploadID) == "" {
		return false
	}
	target := strings.TrimSpace(requiredModel)
	if target == "" {
		target = strings.TrimSpace(model)
	}
	if target == "" {
		return false
	}
	return !IsWildStudioModel(StudioModelFor(target))
}

// buildMIDICoverBody converts a POST /v0/audio request body carrying
// midi_upload_id into a POST /v0/audio/{cover_clip_id}/covers body:
//   - preserves lyrics, style, negative_style, title, model, vocal_gender,
//     max_mode, duration, instrumental, and controls;
//   - maps simple-mode description to style when style is empty;
//   - removes midi_upload_id;
//   - sets controls.audio_influence = 0.7 when caller did not specify one.
func buildMIDICoverBody(origBody []byte) ([]byte, error) {
	m := make(map[string]any)
	if len(origBody) > 0 {
		if err := json.Unmarshal(origBody, &m); err != nil {
			return nil, err
		}
	}
	delete(m, "midi_upload_id")

	// Cover runs in custom mode on Suno (style/tags + lyrics). When the caller
	// used simple mode (description without style), carry description over into
	// style so the vibe prompt is preserved.
	if desc, ok := m["description"].(string); ok && strings.TrimSpace(desc) != "" {
		if style, _ := m["style"].(string); strings.TrimSpace(style) == "" {
			m["style"] = strings.TrimSpace(desc)
		}
	}

	controls, _ := m["controls"].(map[string]any)
	if controls == nil {
		controls = make(map[string]any)
	}
	if _, exists := controls["audio_influence"]; !exists || controls["audio_influence"] == nil {
		controls["audio_influence"] = defaultMIDICoverAudioInfluence
	}
	m["controls"] = controls

	return json.Marshal(m)
}

func (uc *SunoGatewayUsecase) ensureMIDIRenderedWAV(ctx context.Context, midiUploadID string) (string, *SunoFailoverError) {
	store := uc.midiObjectStore()
	if store == nil {
		return "", &SunoFailoverError{
			Stage:      StageGateway,
			Scope:      ScopeRequest,
			Action:     ActionStop,
			StatusCode: http.StatusServiceUnavailable,
			ErrType:    UsageErrUpstreamError,
			Message:    "Object storage is not configured for MIDI-to-audio rendering",
		}
	}

	wavKey := midiUploadRenderedWAVKey(midiUploadID)
	if info, err := store.Stat(ctx, wavKey); err == nil && info != nil && info.Size > 0 {
		return wavKey, nil
	}

	srcKey := midiUploadSourceObjectKey(midiUploadID)
	rc, err := store.Open(ctx, srcKey)
	if errors.Is(err, ErrObjectNotFound) {
		return "", &SunoFailoverError{
			Stage:      StageGateway,
			Scope:      ScopeRequest,
			Action:     ActionStop,
			StatusCode: http.StatusNotFound,
			ErrType:    UsageErrBadRequest,
			Message:    "MIDI source file not found for midi_upload_id; please re-upload the MIDI file or use a -wild model",
		}
	}
	if err != nil {
		return "", &SunoFailoverError{
			Stage:          StageGateway,
			Scope:          ScopeGateway,
			Action:         ActionRequeue,
			StatusCode:     http.StatusServiceUnavailable,
			ErrType:        UsageErrUpstreamError,
			Message:        "Failed to read stored MIDI file",
			RetryableLater: true,
			Cause:          err,
		}
	}
	midiBytes, rerr := io.ReadAll(io.LimitReader(rc, SunoMIDIUploadMaxBytes+1))
	_ = rc.Close()
	if rerr != nil {
		return "", &SunoFailoverError{
			Stage:          StageGateway,
			Scope:          ScopeGateway,
			Action:         ActionRequeue,
			StatusCode:     http.StatusServiceUnavailable,
			ErrType:        UsageErrUpstreamError,
			Message:        "Failed to read stored MIDI file",
			RetryableLater: true,
			Cause:          rerr,
		}
	}

	wavBytes, renderErr := RenderMIDIToWAV(midiBytes)
	if renderErr != nil {
		return "", &SunoFailoverError{
			Stage:      StageGateway,
			Scope:      ScopeRequest,
			Action:     ActionStop,
			StatusCode: http.StatusBadRequest,
			ErrType:    UsageErrBadRequest,
			Message:    "Failed to render MIDI file to audio: " + renderErr.Error(),
		}
	}

	if _, perr := store.Put(ctx, wavKey, bytes.NewReader(wavBytes), int64(len(wavBytes)), "audio/wav"); perr != nil {
		return "", &SunoFailoverError{
			Stage:          StageGateway,
			Scope:          ScopeGateway,
			Action:         ActionRequeue,
			StatusCode:     http.StatusServiceUnavailable,
			ErrType:        UsageErrUpstreamError,
			Message:        "Failed to store rendered MIDI audio",
			RetryableLater: true,
			Cause:          perr,
		}
	}
	return wavKey, nil
}

func (uc *SunoGatewayUsecase) readCachedMIDICoverClip(ctx context.Context, midiUploadID string, accountID uuid.UUID) string {
	store := uc.midiObjectStore()
	if store == nil {
		return ""
	}
	rc, err := store.Open(ctx, midiUploadAccountClipKey(midiUploadID, accountID))
	if err != nil {
		return ""
	}
	raw, rerr := io.ReadAll(io.LimitReader(rc, 256))
	_ = rc.Close()
	if rerr != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

func (uc *SunoGatewayUsecase) writeCachedMIDICoverClip(ctx context.Context, midiUploadID string, accountID uuid.UUID, clipID string) {
	store := uc.midiObjectStore()
	if store == nil || strings.TrimSpace(clipID) == "" {
		return
	}
	data := []byte(strings.TrimSpace(clipID))
	if _, err := store.Put(ctx, midiUploadAccountClipKey(midiUploadID, accountID), bytes.NewReader(data), int64(len(data)), "text/plain"); err != nil {
		log.Warn("suno midi cover cache write failed", "midi_upload_id", midiUploadID, "account_id", accountID, "err", err)
	}
}

func (uc *SunoGatewayUsecase) uploadMIDIForCover(
	ctx context.Context,
	drv SunoDriver,
	acc *SunoAccount,
	midiUploadID, wavKey string,
) (string, *SunoFailoverError) {
	if drv == nil || !drv.Supports(SunoCapUpload) {
		return "", &SunoFailoverError{
			Stage:   StageGateway,
			Scope:   ScopeAccountCapability,
			Action:  ActionFailover,
			ErrType: UsageErrNoAccount,
			Message: "Upstream driver does not support audio upload for MIDI cover",
		}
	}
	uploadRoute := SunoGatewayRoute{
		Operation:   SunoOperationUpload,
		Capability:  SunoCapUpload,
		FreeCredits: true,
	}
	resp, _, fe := uc.executeAttempt(ctx, drv, acc, SunoGatewayRequest{
		Method:          http.MethodPost,
		Path:            "/v0/audio/uploads",
		ContentType:     "application/json",
		UploadObjectKey: wavKey,
		UploadTitle:     "midi-" + midiUploadKeyHash(midiUploadID)[:8],
		Route:           &uploadRoute,
	})
	if fe != nil {
		return "", fe
	}
	if resp == nil {
		return "", &SunoFailoverError{
			Stage:   StageUpstream,
			Scope:   ScopeAccount,
			Action:  ActionFailover,
			ErrType: UsageErrUpstreamError,
			Message: "Empty audio upload response for MIDI cover",
		}
	}
	var parsed struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(resp.Body, &parsed); err != nil || strings.TrimSpace(parsed.ID) == "" {
		return "", &SunoFailoverError{
			Stage:   StageUpstream,
			Scope:   ScopeRequest,
			Action:  ActionStop,
			ErrType: UsageErrUpstreamError,
			Message: "Audio upload response missing clip id",
		}
	}
	clipID := strings.TrimSpace(parsed.ID)
	uc.writeCachedMIDICoverClip(ctx, midiUploadID, acc.ID, clipID)
	return clipID, nil
}

// executeMIDICoverAttempt flattens a non-wild POST /v0/audio + midi_upload_id
// request into: render MIDI to WAV -> 0-credit audio upload (cached per
// account + midi_upload_id) -> POST /v0/audio/{cover_clip_id}/covers.
func (uc *SunoGatewayUsecase) executeMIDICoverAttempt(
	ctx context.Context,
	drv SunoDriver,
	acc *SunoAccount,
	req SunoGatewayRequest,
	midiUploadID string,
) (*SunoUpstreamResponse, int, *SunoFailoverError) {
	wavKey, fe := uc.ensureMIDIRenderedWAV(ctx, midiUploadID)
	if fe != nil {
		return nil, fe.StatusCode, fe
	}

	coverBody, berr := buildMIDICoverBody(req.Body)
	if berr != nil {
		return nil, http.StatusBadRequest, &SunoFailoverError{
			Stage:      StageGateway,
			Scope:      ScopeRequest,
			Action:     ActionStop,
			StatusCode: http.StatusBadRequest,
			ErrType:    UsageErrBadRequest,
			Message:    "invalid JSON body",
		}
	}

	coverClipID := uc.readCachedMIDICoverClip(ctx, midiUploadID, acc.ID)
	fromCache := coverClipID != ""
	if !fromCache {
		coverClipID, fe = uc.uploadMIDIForCover(ctx, drv, acc, midiUploadID, wavKey)
		if fe != nil {
			return nil, fe.StatusCode, fe
		}
	}

	submitCover := func(clipID string) (*SunoUpstreamResponse, int, *SunoFailoverError) {
		coverRoute := *req.Route
		coverRoute.Operation = "cover"
		coverReq := req
		coverReq.Path = "/v0/audio/" + url.PathEscape(clipID) + "/covers"
		coverReq.Body = coverBody
		coverReq.Route = &coverRoute
		return uc.executeAttempt(ctx, drv, acc, coverReq)
	}

	resp, status, fe := submitCover(coverClipID)
	if fe != nil && fromCache && status == http.StatusNotFound {
		// Cached uploaded clip was removed upstream; re-upload once and retry.
		if store := uc.midiObjectStore(); store != nil {
			_ = store.Delete(ctx, midiUploadAccountClipKey(midiUploadID, acc.ID))
		}
		coverClipID, ufe := uc.uploadMIDIForCover(ctx, drv, acc, midiUploadID, wavKey)
		if ufe != nil {
			return nil, ufe.StatusCode, ufe
		}
		return submitCover(coverClipID)
	}
	return resp, status, fe
}
