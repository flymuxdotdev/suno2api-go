package biz

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	kerrors "github.com/go-kratos/kratos/v3/errors"
	"github.com/google/uuid"
)

// Uploads to Suno from a file (POST /v0/files) or an inline file_url. Every
// operation that takes a file runs in the background: POST /v0/audio/uploads
// makes a clip of it, POST /v0/midi/uploads a MIDI score, POST /v0/voices
// enrols a voice. When a file_id is passed, the request checks it is ready;
// when a file_url is passed, the request records a processing file and
// enqueues TaskSunoFileFetch on the files queue so the worker waits for it to
// land in ObjectStore before calling Suno.
const (
	SunoOperationUpload     = "upload"
	SunoOperationMIDIUpload = "midi_upload"
	// ClipErrStageFile ends a task whose file is gone or unusable.
	ClipErrStageFile = "file"
	// SunoMIDIUploadMaxBytes caps a MIDI upload, as Suno does.
	SunoMIDIUploadMaxBytes = 256 << 10
	// defaultTaskFileWaitWindow is how long a background upload/voice task
	// polls a processing file_url in-process before requeuing with a short delay.
	defaultTaskFileWaitWindow = 15 * time.Second
	// uploadFileRequeueDelay is the short requeue delay while a file_url is
	// still downloading.
	uploadFileRequeueDelay = 5 * time.Second
	// midiFileRequeueDelay is the short requeue delay for a MIDI file_url.
	midiFileRequeueDelay = 3 * time.Second
)

// sunoUploadBody is the body of POST /v0/audio/uploads and
// POST /v0/midi/uploads. Before queuing, any file_url is replaced by the
// server-generated file_id so raw links never enter task payloads or logs.
type sunoUploadBody struct {
	FileID  string `json:"file_id,omitempty"`
	FileURL string `json:"file_url,omitempty"`
	Title   string `json:"title,omitempty"`
}

// UseFiles sets the file usecase that uploads read files through.
func (uc *SunoGatewayUsecase) UseFiles(f *SunoFileUsecase) {
	uc.files = f
}

func (uc *SunoGatewayUsecase) taskFileWaitWindow() time.Duration {
	if uc.fileWaitWindow > 0 {
		return uc.fileWaitWindow
	}
	return defaultTaskFileWaitWindow
}

// clampFileWaitWindow bounds an in-worker WaitForReady poll window by the
// remaining time before deadline so workers never hold a slot past DeadlineAt.
func clampFileWaitWindow(window time.Duration, now, deadline time.Time) time.Duration {
	if deadline.IsZero() {
		return window
	}
	rem := deadline.Sub(now)
	if rem <= 0 {
		return 0
	}
	if rem < window {
		return rem
	}
	return window
}

// precheckUploadFile validates the upload body and, when file_id is supplied,
// performs a read-only existence, readiness, and size check before account
// scheduling so client file errors (400/404/409/413) are not masked by
// 503 pool_unavailable when the pool is cooling down or empty.
func (uc *SunoGatewayUsecase) precheckUploadFile(ctx context.Context, reqID string, body []byte, maxBytes int64) *SunoGatewayResponse {
	if uc.files == nil {
		return v0ErrorResponse(reqID, http.StatusServiceUnavailable, "storage_unavailable", "File storage is not configured")
	}
	var in sunoUploadBody
	if json.Unmarshal(body, &in) != nil {
		return v0ErrorResponse(reqID, http.StatusBadRequest, "invalid_request", "either file_id or file_url is required")
	}
	fileID, fileURL, msg := ValidateSunoFileRef("file_id", "file_url", in.FileID, in.FileURL)
	if msg != "" {
		return v0ErrorResponse(reqID, http.StatusBadRequest, "invalid_request", msg)
	}
	if fileURL != "" {
		return nil
	}
	f, err := uc.files.CheckReady(ctx, fileID)
	if err != nil {
		return fileErrorResponse(reqID, err)
	}
	if f.Size > maxBytes {
		return v0ErrorResponse(reqID, http.StatusRequestEntityTooLarge, "file_too_large", "The file is larger than this operation takes")
	}
	return nil
}

// resolveOrCreateUploadFile handles file_id (must exist, be ready, and fit
// maxBytes) or file_url (creates a processing file and queues TaskSunoFileFetch
// with maxBytes) for POST /v0/audio/uploads and POST /v0/midi/uploads.
func (uc *SunoGatewayUsecase) resolveOrCreateUploadFile(ctx context.Context, reqID string, keyID uuid.UUID, body []byte, maxBytes int64) (file *SunoFile, createdFromURL bool, title string, errResp *SunoGatewayResponse) {
	if uc.files == nil {
		return nil, false, "", v0ErrorResponse(reqID, http.StatusServiceUnavailable, "storage_unavailable", "File storage is not configured")
	}
	var in sunoUploadBody
	if json.Unmarshal(body, &in) != nil {
		return nil, false, "", v0ErrorResponse(reqID, http.StatusBadRequest, "invalid_request", "either file_id or file_url is required")
	}
	fileID, fileURL, msg := ValidateSunoFileRef("file_id", "file_url", in.FileID, in.FileURL)
	if msg != "" {
		return nil, false, "", v0ErrorResponse(reqID, http.StatusBadRequest, "invalid_request", msg)
	}
	title = strings.TrimSpace(in.Title)
	if fileURL != "" {
		f, err := uc.files.CreateFromURLForKey(ctx, keyID, fileURL, maxBytes)
		if err != nil {
			return nil, false, "", fileErrorResponse(reqID, err)
		}
		return f, true, title, nil
	}
	f, err := uc.files.Resolve(ctx, fileID)
	if err != nil {
		return nil, false, "", fileErrorResponse(reqID, err)
	}
	if f.Size > maxBytes {
		return nil, false, "", v0ErrorResponse(reqID, http.StatusRequestEntityTooLarge, "file_too_large", "The file is larger than this operation takes")
	}
	return f, false, title, nil
}

// fileErrorResponse turns a file usecase error into a /v0/ error reply.
func fileErrorResponse(reqID string, err error) *SunoGatewayResponse {
	if se := new(kerrors.Error); errors.As(err, &se) {
		return v0ErrorResponse(reqID, int(se.Code), strings.ToLower(se.Reason), se.Message)
	}
	return v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Internal server error")
}

// prepareUpload points an upload task's request at its file's bytes in
// storage, which the driver streams to Suno.
//   - handled=true: the file failed permanently or is gone, and the task was
//     failed as a client error;
//   - waiting=true: the file is still downloading from file_url; the caller
//     should requeue shortly without counting a gateway failure;
//   - retryErr!=nil: a transient storage/DB error prevented resolving the file.
func (uc *SunoGatewayUsecase) prepareUpload(ctx context.Context, payload SunoSubmitClipPayload, req *SunoGatewayRequest, attempts []SunoUsageAttempt) (handled bool, waiting bool, retryErr error) {
	var body sunoUploadBody
	_ = json.Unmarshal(payload.Body, &body)
	fileID := strings.TrimSpace(body.FileID)
	if uc.files == nil || fileID == "" {
		uc.failSubmittedTask(ctx, payload, attempts, nil, UsageErrBadRequest, "file_not_found: the file was deleted or is no longer ready", ClipErrStageFile, "file_not_found")
		return true, false, nil
	}
	waitWindow := clampFileWaitWindow(uc.taskFileWaitWindow(), uc.now(), payload.DeadlineAt)
	f, err := uc.files.WaitForReady(ctx, fileID, waitWindow)
	if err != nil {
		if errors.Is(err, ErrSunoFileStillProcessing) {
			return false, true, nil
		}
		var failed *SunoFileFailedError
		if errors.As(err, &failed) {
			uc.failSubmittedTask(ctx, payload, attempts, nil, UsageErrBadRequest, failed.Error(), ClipErrStageFile, extractFileErrorCode(failed.Error()))
			return true, false, nil
		}
		if isUploadFileUnavailable(err) {
			uc.failSubmittedTask(ctx, payload, attempts, nil, UsageErrBadRequest, "file_not_found: the file was deleted or is no longer ready", ClipErrStageFile, "file_not_found")
			return true, false, nil
		}
		return false, false, err
	}
	if f == nil {
		uc.failSubmittedTask(ctx, payload, attempts, nil, UsageErrBadRequest, "file_not_found: the file was deleted or is no longer ready", ClipErrStageFile, "file_not_found")
		return true, false, nil
	}
	if info, serr := uc.files.StatFile(ctx, f); serr != nil {
		if isUploadFileUnavailable(serr) {
			uc.failSubmittedTask(ctx, payload, attempts, nil, UsageErrBadRequest, "file_not_found: the file was deleted or is no longer ready", ClipErrStageFile, "file_not_found")
			return true, false, nil
		}
		return false, false, serr
	} else if info != nil && info.Size <= 0 {
		uc.failSubmittedTask(ctx, payload, attempts, nil, UsageErrBadRequest, "invalid_request: the file is empty", ClipErrStageFile, "invalid_request")
		return true, false, nil
	} else if info != nil && info.Size > SunoFileMaxBytes {
		uc.failSubmittedTask(ctx, payload, attempts, nil, UsageErrBadRequest, "file_too_large: The file is larger than this operation takes", ClipErrStageFile, "file_too_large")
		return true, false, nil
	}
	req.Method = http.MethodPost
	req.Path = "/v0/audio/uploads"
	req.RawQuery = ""
	req.ContentType = ""
	req.Body = nil
	req.UploadObjectKey = f.ObjectKey
	// Suno titles the clip after the uploaded file's name.
	req.UploadTitle = firstNonEmpty(strings.TrimSpace(body.Title), f.ID.String())
	return false, false, nil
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
