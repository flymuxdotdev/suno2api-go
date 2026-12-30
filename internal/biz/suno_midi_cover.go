package biz

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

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
// non-`-wild` model, the gateway transparently streams the stored `.mid` file
// into a short-lived WAV staged in ObjectStore (cleaned up immediately after
// upload and tracked by SunoFileUsecase for file:purge crash recovery), uploads
// it once per (account, midi_upload_id) (coalesced per process and cached in
// ObjectStore for multi-replica reuse), and rewrites the generation into a
// Cover request while keeping `-wild` models on the native MIDI path.

const defaultMIDICoverAudioInfluence = 0.7

// sharedFlight deduplicates concurrent in-process calls for the same key while
// propagating context cancellation only once every active waiter has canceled.
type sharedFlight struct {
	mu    sync.Mutex
	calls map[string]*sharedFlightCall
}

type sharedFlightCall struct {
	done          chan struct{}
	cancel        context.CancelFunc
	waiters       int
	val           any
	err           error
	effectClaimed atomic.Bool
}

func (g *sharedFlight) Do(ctx context.Context, key string, fn func(context.Context) (any, error)) (any, error, bool, func() bool) {
	if err := ctx.Err(); err != nil {
		return nil, err, false, nil
	}
	g.mu.Lock()
	if g.calls == nil {
		g.calls = make(map[string]*sharedFlightCall)
	}
	call := g.calls[key]
	leader := false
	if call != nil {
		call.waiters++
		g.mu.Unlock()
	} else {
		leader = true
		fctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		call = &sharedFlightCall{
			done:    make(chan struct{}),
			cancel:  cancel,
			waiters: 1,
		}
		g.calls[key] = call
		g.mu.Unlock()

		go func() {
			defer func() {
				g.mu.Lock()
				if g.calls[key] == call {
					delete(g.calls, key)
				}
				g.mu.Unlock()
				cancel()
				close(call.done)
			}()
			call.val, call.err = fn(fctx)
		}()
	}

	select {
	case <-call.done:
		return call.val, call.err, leader, func() bool {
			return call.effectClaimed.CompareAndSwap(false, true)
		}
	case <-ctx.Done():
		g.mu.Lock()
		call.waiters--
		if call.waiters == 0 {
			if g.calls[key] == call {
				delete(g.calls, key)
			}
			call.cancel()
		}
		g.mu.Unlock()
		return nil, ctx.Err(), leader, nil
	}
}

func midiUploadKeyHash(midiUploadID string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(midiUploadID)))
	return hex.EncodeToString(sum[:16])
}

func midiUploadSourceObjectKey(midiUploadID string) string {
	return "midi_uploads/" + midiUploadKeyHash(midiUploadID) + "/source.mid"
}

func midiUploadTempWAVKey(midiUploadID string) string {
	return "midi_uploads/" + midiUploadKeyHash(midiUploadID) + "/tmp/" + uuid.NewString() + ".wav"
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
func (uc *SunoGatewayUsecase) persistMIDIUploadSource(ctx context.Context, midiUploadID, fileObjectKey string) error {
	midiUploadID = strings.TrimSpace(midiUploadID)
	fileObjectKey = strings.TrimSpace(fileObjectKey)
	if uc == nil || midiUploadID == "" || fileObjectKey == "" {
		return errors.New("missing MIDI upload source metadata")
	}
	store := uc.midiObjectStore()
	if store == nil {
		return ErrSunoFileStorage
	}
	rc, err := store.Open(ctx, fileObjectKey)
	if err != nil {
		return fmt.Errorf("read source MIDI file: %w", err)
	}
	midiBytes, rerr := io.ReadAll(io.LimitReader(rc, SunoMIDIUploadMaxBytes+1))
	_ = rc.Close()
	if rerr != nil {
		return fmt.Errorf("read source MIDI file: %w", rerr)
	}
	if len(midiBytes) == 0 {
		return ErrSunoFileEmpty
	}
	if len(midiBytes) > SunoMIDIUploadMaxBytes {
		return ErrMIDIFileTooLarge
	}
	dstKey := midiUploadSourceObjectKey(midiUploadID)
	if _, perr := store.Put(ctx, dstKey, bytes.NewReader(midiBytes), int64(len(midiBytes)), "audio/midi"); perr != nil {
		return fmt.Errorf("store source MIDI copy: %w", perr)
	}
	return nil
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
	return !IsWildStudioModel(target) && !IsWildStudioModel(StudioModelFor(target))
}

// authorizeMIDIUploadAccess verifies that midiUploadID exists in resource
// ownership records and belongs to an upstream account within groupID, aligning
// with resolveRouteCandidates in suno_retry.go so non-wild MIDI Cover
// flattening and voice+MIDI combinations cannot reference another group's MIDI.
func (uc *SunoGatewayUsecase) authorizeMIDIUploadAccess(
	ctx context.Context,
	groupID *uuid.UUID,
	midiUploadID string,
) (*SunoResource, int, string, string) {
	res, err := uc.resourceOwner(ctx, SunoResourceMIDIUpload, midiUploadID)
	if err != nil {
		log.Error("suno gateway midi upload lookup failed", "midi_upload_id", midiUploadID, "err", err)
		return nil, http.StatusInternalServerError, "internal_error", "Internal server error"
	}
	if res == nil {
		return nil, http.StatusNotFound, "not_found", "Resource not found"
	}
	if groupID != nil {
		if uc.accounts == nil {
			return nil, http.StatusForbidden, "account_unavailable", "The resource belongs to an upstream account outside this API key's group"
		}
		acc, aerr := uc.accounts.Get(ctx, res.AccountID)
		if aerr != nil && !errors.Is(aerr, ErrSunoAccountNotFound) {
			log.Error("suno gateway midi owner lookup failed", "midi_upload_id", midiUploadID, "account_id", res.AccountID, "err", aerr)
			return nil, http.StatusInternalServerError, "internal_error", "Internal server error"
		}
		if acc == nil || acc.GroupID == nil || *acc.GroupID != *groupID {
			return nil, http.StatusForbidden, "account_unavailable", "The resource belongs to an upstream account outside this API key's group"
		}
	}
	return res, 0, "", ""
}

// verifyNativeMIDIOwner ensures that a native -wild MIDI generation only runs
// on the upstream account that actually owns midiUploadID, preventing account
// model_mapping or voice+MIDI routing from sending another account's MIDI ID.
func (uc *SunoGatewayUsecase) verifyNativeMIDIOwner(ctx context.Context, acc *SunoAccount, midiUploadID string) *SunoFailoverError {
	res, err := uc.resourceOwner(ctx, SunoResourceMIDIUpload, midiUploadID)
	if err != nil {
		return &SunoFailoverError{
			Stage:                 StageGateway,
			Scope:                 ScopeGateway,
			Action:                ActionRequeue,
			StatusCode:            http.StatusServiceUnavailable,
			ErrType:               UsageErrUpstreamError,
			Message:               "Failed to look up MIDI upload owner",
			RetryableLater:        true,
			UnchargedBeforeSubmit: true,
			Cause:                 err,
		}
	}
	if res == nil {
		return midiCoverRequestError(http.StatusNotFound, "not_found", "Resource not found")
	}
	if acc == nil || res.AccountID != acc.ID {
		return &SunoFailoverError{
			Stage:                 StageGateway,
			Scope:                 ScopeAccountCapability,
			Action:                ActionFailover,
			StatusCode:            http.StatusServiceUnavailable,
			ErrType:               UsageErrNoAccount,
			Message:               "Upstream account does not own the referenced midi_upload_id for native -wild MIDI generation",
			UnchargedBeforeSubmit: true,
		}
	}
	return nil
}

// prepareV0MIDIUploadForAccount ensures a POST /v0/audio carrying midi_upload_id
// targeting a v0 upstream account only references a midi_upload_id owned by
// that account. When the MIDI was originally uploaded on another account, it
// re-uploads the locally archived .mid copy to acc (0-credit pre-submit step)
// and rewrites midi_upload_id in the JSON body.
func (uc *SunoGatewayUsecase) prepareV0MIDIUploadForAccount(
	ctx context.Context,
	drv SunoDriver,
	acc *SunoAccount,
	origBody []byte,
	midiUploadID string,
) ([]byte, *SunoFailoverError) {
	res, err := uc.resourceOwner(ctx, SunoResourceMIDIUpload, midiUploadID)
	if err != nil {
		return nil, &SunoFailoverError{
			Stage:                 StageGateway,
			Scope:                 ScopeGateway,
			Action:                ActionRequeue,
			StatusCode:            http.StatusServiceUnavailable,
			ErrType:               UsageErrUpstreamError,
			Message:               "Failed to look up MIDI upload owner",
			RetryableLater:        true,
			UnchargedBeforeSubmit: true,
			Cause:                 err,
		}
	}
	if res == nil {
		return nil, midiCoverRequestError(http.StatusNotFound, "not_found", "Resource not found")
	}
	if acc != nil && res.AccountID == acc.ID {
		return origBody, nil
	}
	if drv == nil || !drv.Supports(SunoCapUpload) {
		return nil, &SunoFailoverError{
			Stage:                 StageGateway,
			Scope:                 ScopeAccountCapability,
			Action:                ActionFailover,
			StatusCode:            http.StatusServiceUnavailable,
			ErrType:               UsageErrNoAccount,
			Message:               "Upstream v0 account cannot re-upload cross-account MIDI",
			UnchargedBeforeSubmit: true,
		}
	}
	srcKey := midiUploadSourceObjectKey(midiUploadID)
	store := uc.midiObjectStore()
	if store == nil {
		return nil, &SunoFailoverError{
			Stage:                 StageGateway,
			Scope:                 ScopeAccountCapability,
			Action:                ActionFailover,
			StatusCode:            http.StatusServiceUnavailable,
			ErrType:               UsageErrNoAccount,
			Message:               "MIDI source storage unavailable for cross-account v0 upload",
			UnchargedBeforeSubmit: true,
		}
	}
	if info, serr := store.Stat(ctx, srcKey); serr != nil || info == nil || info.Size <= 0 {
		return nil, &SunoFailoverError{
			Stage:                 StageGateway,
			Scope:                 ScopeAccountCapability,
			Action:                ActionFailover,
			StatusCode:            http.StatusServiceUnavailable,
			ErrType:               UsageErrNoAccount,
			Message:               "Local MIDI source file missing for cross-account v0 re-upload",
			UnchargedBeforeSubmit: true,
		}
	}
	uploadRoute := SunoGatewayRoute{
		Operation:   SunoOperationMIDIUpload,
		Capability:  SunoCapUpload,
		FreeCredits: true,
	}
	upResp, _, ufe := uc.executeAttempt(withoutAttemptSubmissionFence(ctx), drv, acc, SunoGatewayRequest{
		Method:          http.MethodPost,
		Path:            "/v0/midi/uploads",
		ContentType:     "application/json",
		UploadObjectKey: srcKey,
		Route:           &uploadRoute,
	})
	if ufe != nil {
		cp := *ufe
		cp.UnchargedBeforeSubmit = true
		return nil, &cp
	}
	if upResp == nil {
		return nil, &SunoFailoverError{
			Stage:                 StageUpstream,
			Scope:                 ScopeAccount,
			Action:                ActionFailover,
			StatusCode:            http.StatusBadGateway,
			ErrType:               UsageErrUpstreamError,
			Message:               "Empty cross-account MIDI upload response",
			UnchargedBeforeSubmit: true,
		}
	}
	var parsed struct {
		MIDIUploadID string `json:"midi_upload_id"`
	}
	if json.Unmarshal(upResp.Body, &parsed) != nil || strings.TrimSpace(parsed.MIDIUploadID) == "" {
		return nil, &SunoFailoverError{
			Stage:                 StageUpstream,
			Scope:                 ScopeAccount,
			Action:                ActionFailover,
			StatusCode:            http.StatusBadGateway,
			ErrType:               UsageErrUpstreamError,
			Message:               "Cross-account MIDI upload returned no midi_upload_id",
			UnchargedBeforeSubmit: true,
		}
	}
	newID := strings.TrimSpace(parsed.MIDIUploadID)
	var bodyMap map[string]any
	if err := json.Unmarshal(origBody, &bodyMap); err != nil || bodyMap == nil {
		return nil, midiCoverRequestError(http.StatusBadRequest, "invalid_request", "invalid JSON body")
	}
	bodyMap["midi_upload_id"] = newID
	rewritten, err := json.Marshal(bodyMap)
	if err != nil {
		return nil, midiCoverRequestError(http.StatusBadRequest, "invalid_request", "invalid JSON body")
	}
	return rewritten, nil
}

// buildMIDICoverBody converts a POST /v0/audio request body carrying
// midi_upload_id into a POST /v0/audio/{cover_clip_id}/covers body:
//   - preserves lyrics, style, negative_style, title, model, vocal_gender,
//     max_mode, duration, instrumental, and controls;
//   - maps simple-mode description to style when style is empty;
//   - explicitly writes instrumental=false when omitted so Simple mode (and
//     other no-lyrics /v0/audio requests) keep vocals instead of tripping
//     Cover's empty-lyrics instrumental default;
//   - removes midi_upload_id and description;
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
	delete(m, "description")

	// POST /v0/audio defaults to vocals (instrumental=false) unless the caller
	// explicitly passed instrumental=true, and protojson omits false bools.
	// Cover infers instrumental=true when both instrumental and lyrics are
	// omitted, so explicitly pin instrumental=false when unset.
	if _, exists := m["instrumental"]; !exists || m["instrumental"] == nil {
		m["instrumental"] = false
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

func midiCoverRequestError(status int, code, msg string) *SunoFailoverError {
	raw, _ := json.Marshal(map[string]string{"error": msg, "code": code})
	return &SunoFailoverError{
		Stage:                 StageGateway,
		Scope:                 ScopeRequest,
		Action:                ActionStop,
		StatusCode:            status,
		UpstreamCode:          code,
		ErrType:               UsageErrBadRequest,
		Message:               msg,
		UnchargedBeforeSubmit: true,
		Response: &SunoUpstreamResponse{
			StatusCode:  status,
			ContentType: "application/json",
			Body:        raw,
		},
	}
}

// renderTempMIDIWAV reads the stored source.mid for midiUploadID and streams a
// chunk-synthesized WAV directly into a short-lived ObjectStore object. The
// caller MUST invoke the returned release function once upload finishes; when
// SunoFileUsecase is configured, the object is also tracked in suno_files so
// file:purge automatically reclaims it after any crash or transient delete error.
func (uc *SunoGatewayUsecase) renderTempMIDIWAV(ctx context.Context, midiUploadID string) (string, func(), *SunoFailoverError) {
	store := uc.midiObjectStore()
	if store == nil {
		return "", nil, &SunoFailoverError{
			Stage:                 StageGateway,
			Scope:                 ScopeRequest,
			Action:                ActionStop,
			StatusCode:            http.StatusServiceUnavailable,
			ErrType:               UsageErrUpstreamError,
			Message:               "Object storage is not configured for MIDI-to-audio rendering",
			UnchargedBeforeSubmit: true,
		}
	}

	// Acquire the process-wide render concurrency slot BEFORE reading,
	// parsing, allocating note plans, or opening a Store.Put multipart buffer.
	releaseRenderSlot, semErr := acquireMIDIRenderSlot(ctx)
	if semErr != nil {
		return "", nil, &SunoFailoverError{
			Stage:                 StageGateway,
			Scope:                 ScopeGateway,
			Action:                ActionRequeue,
			StatusCode:            http.StatusServiceUnavailable,
			ErrType:               UsageErrUpstreamError,
			Message:               "MIDI rendering canceled while waiting for render slot",
			RetryableLater:        true,
			UnchargedBeforeSubmit: true,
			Cause:                 semErr,
		}
	}
	defer releaseRenderSlot()

	srcKey := midiUploadSourceObjectKey(midiUploadID)
	rc, err := store.Open(ctx, srcKey)
	if errors.Is(err, ErrObjectNotFound) {
		return "", nil, midiCoverRequestError(
			http.StatusNotFound,
			"not_found",
			"MIDI source file not found for midi_upload_id; please re-upload the MIDI file or use a -wild model",
		)
	}
	if err != nil {
		return "", nil, &SunoFailoverError{
			Stage:                 StageGateway,
			Scope:                 ScopeGateway,
			Action:                ActionRequeue,
			StatusCode:            http.StatusServiceUnavailable,
			ErrType:               UsageErrUpstreamError,
			Message:               "Failed to read stored MIDI file",
			RetryableLater:        true,
			UnchargedBeforeSubmit: true,
			Cause:                 err,
		}
	}
	midiBytes, rerr := io.ReadAll(io.LimitReader(rc, SunoMIDIUploadMaxBytes+1))
	_ = rc.Close()
	if rerr != nil {
		return "", nil, &SunoFailoverError{
			Stage:                 StageGateway,
			Scope:                 ScopeGateway,
			Action:                ActionRequeue,
			StatusCode:            http.StatusServiceUnavailable,
			ErrType:               UsageErrUpstreamError,
			Message:               "Failed to read stored MIDI file",
			RetryableLater:        true,
			UnchargedBeforeSubmit: true,
			Cause:                 rerr,
		}
	}
	if len(midiBytes) == 0 {
		return "", nil, midiCoverRequestError(http.StatusBadRequest, "invalid_request", "Stored MIDI file is empty")
	}
	if len(midiBytes) > SunoMIDIUploadMaxBytes {
		return "", nil, midiCoverRequestError(http.StatusRequestEntityTooLarge, "file_too_large", ErrMIDIFileTooLarge.Error())
	}

	plan, planErr := prepareMIDIRender(midiBytes)
	if planErr != nil {
		status, code := http.StatusBadRequest, "invalid_request"
		if errors.Is(planErr, ErrMIDIFileTooLarge) {
			status, code = http.StatusRequestEntityTooLarge, "file_too_large"
		}
		return "", nil, midiCoverRequestError(status, code, "Failed to render MIDI file to audio: "+planErr.Error())
	}

	var (
		wavKey     string
		releaseWAV func()
	)
	if uc.files != nil && uc.files.repo != nil && uc.files.store == store {
		tmpFile, ferr := uc.files.ReserveTempObject(ctx, "midi-"+midiUploadKeyHash(midiUploadID)[:8]+".wav")
		if ferr != nil {
			return "", nil, &SunoFailoverError{
				Stage:                 StageGateway,
				Scope:                 ScopeGateway,
				Action:                ActionRequeue,
				StatusCode:            http.StatusServiceUnavailable,
				ErrType:               UsageErrUpstreamError,
				Message:               "Failed to reserve temporary rendered MIDI audio object",
				RetryableLater:        true,
				UnchargedBeforeSubmit: true,
				Cause:                 ferr,
			}
		}
		wavKey = tmpFile.ObjectKey
		releaseWAV = func() {
			uc.files.ReleaseTempObject(context.Background(), tmpFile)
		}
	} else {
		wavKey = midiUploadTempWAVKey(midiUploadID)
		releaseWAV = func() {
			dctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_ = store.Delete(dctx, wavKey)
		}
	}

	// Stream chunked PCM WAV directly into ObjectStore through io.Pipe so a
	// full 180s WAV (~15.88 MiB) never needs to sit in heap alongside buffers.
	pr, pw := io.Pipe()
	renderErrCh := make(chan error, 1)
	go func() {
		err := renderMIDIPlanToWAVLocked(ctx, plan, pw)
		_ = pw.CloseWithError(err)
		renderErrCh <- err
	}()
	_, putErr := store.Put(ctx, wavKey, pr, plan.wavSize(), "audio/wav")
	_ = pr.CloseWithError(putErr)
	renderErr := <-renderErrCh

	if renderErr != nil && !errors.Is(renderErr, errMIDIWAVWrite) {
		releaseWAV()
		if errors.Is(renderErr, context.Canceled) || errors.Is(renderErr, context.DeadlineExceeded) {
			return "", nil, &SunoFailoverError{
				Stage:                 StageGateway,
				Scope:                 ScopeGateway,
				Action:                ActionRequeue,
				StatusCode:            http.StatusServiceUnavailable,
				ErrType:               UsageErrUpstreamError,
				Message:               "MIDI rendering canceled before completion",
				RetryableLater:        true,
				UnchargedBeforeSubmit: true,
				Cause:                 renderErr,
			}
		}
		return "", nil, midiCoverRequestError(http.StatusBadRequest, "invalid_request", "Failed to render MIDI file to audio: "+renderErr.Error())
	}
	if putErr != nil {
		releaseWAV()
		return "", nil, &SunoFailoverError{
			Stage:                 StageGateway,
			Scope:                 ScopeGateway,
			Action:                ActionRequeue,
			StatusCode:            http.StatusServiceUnavailable,
			ErrType:               UsageErrUpstreamError,
			Message:               "Failed to store rendered MIDI audio",
			RetryableLater:        true,
			UnchargedBeforeSubmit: true,
			Cause:                 putErr,
		}
	}
	return wavKey, releaseWAV, nil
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
	midiUploadID string,
) (string, *SunoFailoverError) {
	if drv == nil || !drv.Supports(SunoCapUpload) {
		return "", &SunoFailoverError{
			Stage:                 StageGateway,
			Scope:                 ScopeAccountCapability,
			Action:                ActionFailover,
			ErrType:               UsageErrNoAccount,
			Message:               "Upstream driver does not support audio upload for MIDI cover",
			UnchargedBeforeSubmit: true,
		}
	}
	uploadRoute := SunoGatewayRoute{
		Operation:   SunoOperationUpload,
		Capability:  SunoCapUpload,
		FreeCredits: true,
	}
	if uc.state != nil {
		if ops, err := uc.state.UnsupportedOperations(ctx, acc.ID); err == nil && hasAnyUnsupportedFeature(ops, uploadRoute.RequiredFeatures()) {
			return "", &SunoFailoverError{
				Stage:                 StageGateway,
				Scope:                 ScopeAccountCapability,
				Action:                ActionFailover,
				ErrType:               UsageErrNoAccount,
				Message:               "Upstream account does not support audio upload for MIDI cover",
				UnchargedBeforeSubmit: true,
			}
		}
	}

	wavKey, releaseWAV, fe := uc.renderTempMIDIWAV(ctx, midiUploadID)
	if fe != nil {
		return "", fe
	}
	defer releaseWAV()

	resp, _, fe := uc.executeAttempt(withoutAttemptSubmissionFence(ctx), drv, acc, SunoGatewayRequest{
		Method:          http.MethodPost,
		Path:            "/v0/audio/uploads",
		ContentType:     "application/json",
		UploadObjectKey: wavKey,
		UploadTitle:     "midi-" + midiUploadKeyHash(midiUploadID)[:8],
		Route:           &uploadRoute,
	})
	if fe != nil {
		// Isolate free audio upload failures from the outer paid generate route:
		// never classify an upload transport failure as paid submit_unknown, and
		// never let an upload 403 block "generate" on the account.
		out := *fe
		out.UnchargedBeforeSubmit = true
		switch out.Effect {
		case EffectBlockOperation:
			out.BlockOperations = uploadRoute.PlanBlockKeys()
		case EffectBlockModel:
			out.Effect = EffectNone
		}
		return "", &out
	}
	if resp == nil {
		return "", &SunoFailoverError{
			Stage:                 StageUpstream,
			Scope:                 ScopeAccount,
			Action:                ActionFailover,
			ErrType:               UsageErrUpstreamError,
			Message:               "Empty audio upload response for MIDI cover",
			UnchargedBeforeSubmit: true,
		}
	}
	var parsed struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(resp.Body, &parsed); err != nil || strings.TrimSpace(parsed.ID) == "" {
		return "", &SunoFailoverError{
			Stage:                 StageUpstream,
			Scope:                 ScopeRequest,
			Action:                ActionStop,
			ErrType:               UsageErrUpstreamError,
			Message:               "Audio upload response missing clip id",
			UnchargedBeforeSubmit: true,
		}
	}
	clipID := strings.TrimSpace(parsed.ID)
	uc.writeCachedMIDICoverClip(ctx, midiUploadID, acc.ID, clipID)
	return clipID, nil
}

// ensureMIDICoverClip returns a Suno uploaded clip ID for (acc.ID, midiUploadID),
// coalescing normal fills and stale-clip refreshes under a single key. When
// staleClipID is non-empty, cache eviction and re-upload occur only if the
// stored cache still equals staleClipID, preventing a late 404 from deleting a
// freshly refreshed clip ID.
func (uc *SunoGatewayUsecase) ensureMIDICoverClip(
	ctx context.Context,
	drv SunoDriver,
	acc *SunoAccount,
	midiUploadID string,
	staleClipID string,
) (string, *SunoFailoverError) {
	staleClipID = strings.TrimSpace(staleClipID)
	sfKey := acc.ID.String() + ":" + midiUploadID
	for attempt := 0; attempt < 2; attempt++ {
		val, err, leader, claimEffect := uc.midiUploadFlight.Do(ctx, sfKey, func(fctx context.Context) (any, error) {
			cached := uc.readCachedMIDICoverClip(fctx, midiUploadID, acc.ID)
			if cached != "" && cached != staleClipID {
				return cached, nil
			}
			if staleClipID != "" && cached == staleClipID {
				if store := uc.midiObjectStore(); store != nil {
					_ = store.Delete(fctx, midiUploadAccountClipKey(midiUploadID, acc.ID))
				}
			}
			clipID, fe := uc.uploadMIDIForCover(fctx, drv, acc, midiUploadID)
			if fe != nil {
				return "", fe
			}
			return clipID, nil
		})
		if err != nil {
			var fe *SunoFailoverError
			if errors.As(err, &fe) {
				out := *fe
				if claimEffect != nil && !claimEffect() {
					out.SharedFailure = true
				}
				return "", &out
			}
			return "", &SunoFailoverError{
				Stage:                 StageGateway,
				Scope:                 ScopeGateway,
				Action:                ActionRequeue,
				StatusCode:            http.StatusServiceUnavailable,
				ErrType:               UsageErrUpstreamError,
				Message:               err.Error(),
				RetryableLater:        true,
				UnchargedBeforeSubmit: true,
				Cause:                 err,
			}
		}
		clipID, _ := val.(string)
		if !leader && staleClipID != "" && clipID == staleClipID {
			continue
		}
		return clipID, nil
	}
	return "", &SunoFailoverError{
		Stage:                 StageGateway,
		Scope:                 ScopeGateway,
		Action:                ActionRequeue,
		StatusCode:            http.StatusServiceUnavailable,
		ErrType:               UsageErrUpstreamError,
		Message:               "Failed to refresh stale MIDI cover clip cache",
		RetryableLater:        true,
		UnchargedBeforeSubmit: true,
	}
}

func isClipNotFoundMessage(msg string) bool {
	lower := strings.ToLower(msg)
	return strings.Contains(lower, "clip not found") ||
		strings.Contains(lower, "cover clip not found") ||
		strings.Contains(lower, "audio clip not found") ||
		strings.Contains(lower, "could not find clip") ||
		strings.Contains(lower, "couldn't find that clip")
}

// isMIDICoverClipGone reports whether a 404 response from POST
// /v0/audio/{coverClipID}/covers definitively proves the cached uploaded clip
// itself no longer exists upstream. Persona 404s return false immediately;
// ambiguous 404s are verified via a 0-credit GET /v0/audio/{coverClipID}, and
// only an explicit clip-not-found response triggers cache invalidation.
func (uc *SunoGatewayUsecase) isMIDICoverClipGone(
	ctx context.Context,
	drv SunoDriver,
	acc *SunoAccount,
	coverClipID string,
	fe *SunoFailoverError,
) bool {
	if fe == nil || fe.StatusCode != http.StatusNotFound {
		return false
	}
	if fe.UpstreamCode == SunoCodePersonaMissing || isPersonaNotFoundMessage(fe.Message) {
		return false
	}
	if isClipNotFoundMessage(fe.Message) {
		return true
	}
	if drv == nil || !drv.Supports(SunoCapAudio) {
		return false
	}
	_, getStatus, getFE := uc.executeAttempt(withoutAttemptSubmissionFence(ctx), drv, acc, SunoGatewayRequest{
		Method: http.MethodGet,
		Path:   "/v0/audio/" + url.PathEscape(coverClipID),
	})
	return getFE != nil && getStatus == http.StatusNotFound && isClipNotFoundMessage(getFE.Message)
}

// executeMIDICoverAttempt flattens a non-wild POST /v0/audio + midi_upload_id
// request into: render MIDI to temp WAV -> 0-credit audio upload (coalesced &
// cached per account + midi_upload_id) -> POST /v0/audio/{cover_clip_id}/covers.
func (uc *SunoGatewayUsecase) executeMIDICoverAttempt(
	ctx context.Context,
	drv SunoDriver,
	acc *SunoAccount,
	req SunoGatewayRequest,
	midiUploadID string,
) (*SunoUpstreamResponse, int, *SunoFailoverError) {
	coverRoute := *req.Route
	coverRoute.Operation = "cover"
	if uc.state != nil {
		if ops, err := uc.state.UnsupportedOperations(ctx, acc.ID); err == nil && hasAnyUnsupportedFeature(ops, coverRoute.RequiredFeatures()) {
			return nil, 0, &SunoFailoverError{
				Stage:                 StageGateway,
				Scope:                 ScopeAccountCapability,
				Action:                ActionFailover,
				ErrType:               UsageErrNoAccount,
				Message:               "Upstream account does not support cover for MIDI flattening",
				UnchargedBeforeSubmit: true,
			}
		}
	}

	coverBody, berr := buildMIDICoverBody(req.Body)
	if berr != nil {
		fe := midiCoverRequestError(http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return nil, fe.StatusCode, fe
	}

	coverClipID := uc.readCachedMIDICoverClip(ctx, midiUploadID, acc.ID)
	fromCache := coverClipID != ""
	if !fromCache {
		var fe *SunoFailoverError
		coverClipID, fe = uc.ensureMIDICoverClip(ctx, drv, acc, midiUploadID, "")
		if fe != nil {
			return nil, fe.StatusCode, fe
		}
	}

	submitCover := func(clipID string) (*SunoUpstreamResponse, int, *SunoFailoverError) {
		routeCopy := coverRoute
		coverReq := req
		coverReq.Path = "/v0/audio/" + url.PathEscape(clipID) + "/covers"
		coverReq.Body = coverBody
		coverReq.Route = &routeCopy
		resp, status, fe := uc.executeAttempt(ctx, drv, acc, coverReq)
		if fe != nil && fe.Effect == EffectBlockOperation {
			out := *fe
			out.BlockOperations = routeCopy.PlanBlockKeys()
			fe = &out
		}
		return resp, status, fe
	}

	resp, status, fe := submitCover(coverClipID)
	if fe != nil && fromCache && uc.isMIDICoverClipGone(ctx, drv, acc, coverClipID, fe) {
		// Release the submission fence before the free re-upload so a crash
		// during re-upload does not leave SubmittingAttempt armed.
		if !releaseAttemptSubmissionFence(ctx) {
			return nil, 0, nil
		}
		newClipID, ufe := uc.ensureMIDICoverClip(ctx, drv, acc, midiUploadID, coverClipID)
		if ufe != nil {
			return nil, ufe.StatusCode, ufe
		}
		return submitCover(newClipID)
	}
	return resp, status, fe
}
