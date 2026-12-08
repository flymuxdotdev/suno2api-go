package biz

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	kerrors "github.com/go-kratos/kratos/v3/errors"
)

// Uploads to Suno from a file (POST /v0/files). Every operation that takes a
// file runs in the background: POST /v0/audio/uploads makes a clip of it,
// POST /v0/midi/uploads a MIDI score, POST /v0/voices/recordings a voice
// recording. The request only checks the file is ready; the task reads it
// from storage.
const (
	SunoOperationUpload     = "upload"
	SunoOperationMIDIUpload = "midi_upload"
	// ClipErrStageFile ends a task whose file is gone or unusable.
	ClipErrStageFile = "file"
	// SunoMIDIUploadMaxBytes caps a MIDI upload, as Suno does.
	SunoMIDIUploadMaxBytes = 256 << 10
)

// sunoUploadBody is the body of POST /v0/audio/uploads and
// POST /v0/midi/uploads as it is queued.
type sunoUploadBody struct {
	FileID string `json:"file_id"`
	Title  string `json:"title"`
}

// UseFiles sets the file usecase that uploads read files through.
func (uc *SunoGatewayUsecase) UseFiles(f *SunoFileUsecase) {
	uc.files = f
}

// resolveUploadFile checks, before a task is made, that body names a ready
// file of at most maxBytes. It returns the error response to give otherwise.
func (uc *SunoGatewayUsecase) resolveUploadFile(ctx context.Context, reqID string, body []byte, maxBytes int64) (*SunoFile, *SunoGatewayResponse) {
	if uc.files == nil {
		return nil, v0ErrorResponse(reqID, http.StatusServiceUnavailable, "storage_unavailable", "File storage is not configured")
	}
	var in sunoUploadBody
	if json.Unmarshal(body, &in) != nil || strings.TrimSpace(in.FileID) == "" {
		return nil, v0ErrorResponse(reqID, http.StatusBadRequest, "invalid_request", "file_id is required")
	}
	f, err := uc.files.Resolve(ctx, in.FileID)
	if err != nil {
		return nil, fileErrorResponse(reqID, err)
	}
	if f.Size > maxBytes {
		return nil, v0ErrorResponse(reqID, http.StatusRequestEntityTooLarge, "file_too_large", "The file is larger than this operation takes")
	}
	return f, nil
}

// readRecordingFile reads the file a voice recording is made from, which is
// decoded in the request (at most VoiceMaxUploadBytes).
func (uc *SunoGatewayUsecase) readRecordingFile(ctx context.Context, reqID, fileID string) ([]byte, *SunoGatewayResponse) {
	if uc.files == nil {
		return nil, v0ErrorResponse(reqID, http.StatusServiceUnavailable, "storage_unavailable", "File storage is not configured")
	}
	f, err := uc.files.Resolve(ctx, fileID)
	if err != nil {
		return nil, fileErrorResponse(reqID, err)
	}
	if f.Size > VoiceMaxUploadBytes {
		return nil, VoiceStepErrorResponse(reqID, ErrVoiceSampleTooLarge)
	}
	data, err := uc.files.ReadFile(ctx, f, VoiceMaxUploadBytes)
	if err != nil {
		return nil, fileErrorResponse(reqID, err)
	}
	return data, nil
}

// fileErrorResponse turns a file usecase error into a /v0/ error reply.
func fileErrorResponse(reqID string, err error) *SunoGatewayResponse {
	if se := new(kerrors.Error); errors.As(err, &se) {
		return v0ErrorResponse(reqID, int(se.Code), strings.ToLower(se.Reason), se.Message)
	}
	return v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Internal server error")
}

// prepareUpload points an upload task's request at its file's bytes in
// storage, which the driver streams to Suno. When handled is true, the file
// is definitely gone or not ready and the task was failed as a client error;
// when retryErr is non-nil, a transient storage/DB error prevented resolving
// the file and the caller should retry later without failing the task.
func (uc *SunoGatewayUsecase) prepareUpload(ctx context.Context, payload SunoSubmitClipPayload, req *SunoGatewayRequest, attempts []SunoUsageAttempt) (handled bool, retryErr error) {
	var body sunoUploadBody
	_ = json.Unmarshal(payload.Body, &body)
	fileID := strings.TrimSpace(body.FileID)
	if uc.files == nil || fileID == "" {
		uc.failSubmittedTask(ctx, payload, attempts, nil, UsageErrBadRequest, "file_not_found: the file was deleted or is no longer ready", ClipErrStageFile)
		return true, nil
	}
	f, err := uc.files.Resolve(ctx, fileID)
	if err != nil {
		if isUploadFileUnavailable(err) {
			uc.failSubmittedTask(ctx, payload, attempts, nil, UsageErrBadRequest, "file_not_found: the file was deleted or is no longer ready", ClipErrStageFile)
			return true, nil
		}
		return false, err
	}
	if f == nil {
		uc.failSubmittedTask(ctx, payload, attempts, nil, UsageErrBadRequest, "file_not_found: the file was deleted or is no longer ready", ClipErrStageFile)
		return true, nil
	}
	if info, serr := uc.files.StatFile(ctx, f); serr != nil {
		if isUploadFileUnavailable(serr) {
			uc.failSubmittedTask(ctx, payload, attempts, nil, UsageErrBadRequest, "file_not_found: the file was deleted or is no longer ready", ClipErrStageFile)
			return true, nil
		}
		return false, serr
	} else if info != nil && info.Size <= 0 {
		uc.failSubmittedTask(ctx, payload, attempts, nil, UsageErrBadRequest, "invalid_request: the file is empty", ClipErrStageFile)
		return true, nil
	}
	req.Method = http.MethodPost
	req.Path = "/v0/audio/uploads"
	req.RawQuery = ""
	req.ContentType = ""
	req.Body = nil
	req.UploadObjectKey = f.ObjectKey
	// Suno titles the clip after the uploaded file's name.
	req.UploadTitle = firstNonEmpty(strings.TrimSpace(body.Title), f.ID.String())
	return false, nil
}

func isUploadFileUnavailable(err error) bool {
	if errors.Is(err, ErrSunoFileNotFound) {
		return true
	}
	if se := new(kerrors.Error); errors.As(err, &se) {
		return se.Reason == "FILE_NOT_FOUND" || se.Reason == "FILE_NOT_READY"
	}
	return false
}
