package biz

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Importing audio from a link (POST /v0/audio/imports, a gateway extension).
// Suno has no import by URL: the gateway streams the file into ObjectStore in
// a first delivery and uploads it to Suno in the next delivery (each with its
// own full attempt timeout, so a slow download never truncates the Suno
// upload). A link that cannot be fetched is the client's fault and never moves
// the request to another account nor counts against one.
const (
	SunoOperationImport = "import"
	// SunoImportMaxBytes caps a fetched file, as upload sessions are capped.
	SunoImportMaxBytes = 80 << 20
	// ClipErrStageSourceDownload ends a task whose link could not be fetched.
	ClipErrStageSourceDownload = "source_download"
)

// Why a link could not be fetched.
const (
	RemoteAudioInvalidURL     = "source_invalid_url"
	RemoteAudioBlockedAddress = "source_blocked_address"
	RemoteAudioNotFound       = "source_not_found"
	RemoteAudioForbidden      = "source_forbidden"
	RemoteAudioRejected       = "source_rejected"
	RemoteAudioTooLarge       = "source_too_large"
	RemoteAudioNotAudio       = "source_not_audio"
	RemoteAudioUnreachable    = "source_unreachable"
	RemoteAudioTimeout        = "source_timeout"
)

// SunoRemoteAudio is metadata of a file streamed from a client's link into
// ObjectStore.
type SunoRemoteAudio struct {
	Filename    string
	ContentType string
	Size        int64
}

// SunoRemoteAudioFetcher streams a client's audio file from a public http(s)
// link directly into dst at key, refusing any address that is not public.
type SunoRemoteAudioFetcher interface {
	FetchAudioToStore(ctx context.Context, rawURL string, maxBytes int64, dst ObjectStore, key string) (*SunoRemoteAudio, error)
}

// SunoRemoteAudioError says why a link could not be fetched. Temporary ones
// (a timeout, the site's 5xx or 429, a dropped connection) are tried again
// until the submission's deadline; the others end the task at once.
type SunoRemoteAudioError struct {
	Code      string
	Message   string
	Temporary bool
}

func (e *SunoRemoteAudioError) Error() string {
	if e.Message == "" {
		return e.Code
	}
	return e.Code + ": " + e.Message
}

// UseRemoteAudioFetcher sets how audio imports download their file.
func (uc *SunoGatewayUsecase) UseRemoteAudioFetcher(f SunoRemoteAudioFetcher) {
	uc.fetcher = f
}

// importSourceKey is where an import keeps its downloaded file, so that a
// redelivery or a later attempt does not download it again.
func importSourceKey(taskID uuid.UUID) string {
	return "imports/" + taskID.String() + "/source"
}

// importTaskResult names the object an import task leaves behind, for the
// sweep to delete when the task is given up.
func importTaskResult(route SunoGatewayRoute, taskID uuid.UUID) *SunoTaskResult {
	if route.Operation != SunoOperationImport {
		return nil
	}
	return &SunoTaskResult{PendingObjectKeys: []string{importSourceKey(taskID)}}
}

// EncodeAudioUploadForm builds the multipart/form-data body of
// POST /v0/audio/uploads: the "file" part and an optional "title".
func EncodeAudioUploadForm(file []byte, filename, title string) (contentType string, body []byte, err error) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	filename = strings.TrimSpace(filename)
	if filename == "" {
		filename = "upload.mp3"
	}
	part, err := mw.CreateFormFile("file", filename)
	if err != nil {
		return "", nil, err
	}
	if _, err := part.Write(file); err != nil {
		return "", nil, err
	}
	if title = strings.TrimSpace(title); title != "" {
		if err := mw.WriteField("title", title); err != nil {
			return "", nil, err
		}
	}
	if err := mw.Close(); err != nil {
		return "", nil, err
	}
	return mw.FormDataContentType(), buf.Bytes(), nil
}

type sunoImportBody struct {
	URL   string `json:"url"`
	Title string `json:"title"`
}

// prepareImport runs the two-phase URL import:
//  1. If the file is not yet in ObjectStore, stream it straight from body.URL
//     into ObjectStore and immediately re-enqueue Attempt+1 (delay 0) so the
//     subsequent Suno upload gets a fresh full SubmitAttemptTimeout instead of
//     sharing time with a slow download.
//  2. Once stored, point req directly at the ObjectStore key (no 80 MiB RAM
//     buffering or redundant multipart re-encoding) and let SubmitClip upload
//     it to Suno.
func (uc *SunoGatewayUsecase) prepareImport(ctx context.Context, payload SunoSubmitClipPayload, req *SunoGatewayRequest, attempts []SunoUsageAttempt) (handled bool, err error) {
	var body sunoImportBody
	if json.Unmarshal(payload.Body, &body) != nil || strings.TrimSpace(body.URL) == "" {
		uc.failSubmittedTask(ctx, payload, attempts, nil, UsageErrBadRequest, RemoteAudioInvalidURL+": url is required", ClipErrStageSourceDownload)
		return true, nil
	}
	store := uc.pipeline.store
	if store == nil || uc.fetcher == nil {
		return true, uc.waitForSubmit(ctx, payload, errors.New("suno import: object storage or the downloader is not configured"))
	}

	key := importSourceKey(payload.TaskID)
	info, err := store.Stat(ctx, key)
	if err != nil && !errors.Is(err, ErrObjectNotFound) {
		return true, uc.waitForSubmit(ctx, payload, fmt.Errorf("suno import could not stat its stored file: %w", err))
	}
	if info == nil || errors.Is(err, ErrObjectNotFound) {
		fetched, ferr := uc.fetcher.FetchAudioToStore(ctx, body.URL, SunoImportMaxBytes, store, key)
		if ferr != nil {
			return true, uc.importFetchFailed(ctx, payload, attempts, ferr)
		}
		// Hand off to a fresh submit attempt so the Suno upload gets its own
		// full SubmitAttemptTimeout without being truncated by download time.
		next := payload
		next.Attempt++
		next.ImportFilename = importFilename(body.URL, fetched.Filename)
		if eerr := uc.pipeline.EnqueueSubmit(ctx, next, 0); eerr != nil {
			return true, fmt.Errorf("suno import could not hand off to upload attempt: %w", eerr)
		}
		return true, nil
	}
	if info.Size <= 0 || info.Size > SunoImportMaxBytes {
		dctx, dcancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		_ = store.Delete(dctx, key)
		dcancel()
		uc.failSubmittedTask(ctx, payload, attempts, nil, UsageErrBadRequest, RemoteAudioTooLarge+": stored audio size is invalid", ClipErrStageSourceDownload)
		return true, nil
	}

	filename := firstNonEmpty(strings.TrimSpace(payload.ImportFilename), importFilename(body.URL, ""))
	req.Method = "POST"
	req.Path = "/v0/audio/uploads"
	req.RawQuery = ""
	req.ContentType = ""
	req.Body = nil
	req.UploadObjectKey = key
	req.UploadFilename = filename
	req.UploadTitle = strings.TrimSpace(body.Title)
	return false, nil
}

// importFetchFailed ends or puts back an import whose link failed. A
// temporary failure is tried again until the deadline; past it, the task
// ends with what the last try met rather than a bare timeout.
func (uc *SunoGatewayUsecase) importFetchFailed(ctx context.Context, payload SunoSubmitClipPayload, attempts []SunoUsageAttempt, ferr error) error {
	var re *SunoRemoteAudioError
	if !errors.As(ferr, &re) {
		re = &SunoRemoteAudioError{Code: RemoteAudioUnreachable, Message: ferr.Error(), Temporary: true}
	}
	if !re.Temporary {
		uc.failSubmittedTask(ctx, payload, attempts, nil, UsageErrBadRequest, re.Error(), ClipErrStageSourceDownload)
		return nil
	}
	if ctx.Err() == nil && uc.canWaitForSubmit(ctx, payload) {
		return uc.waitForSubmit(ctx, payload, ferr)
	}
	if ctx.Err() != nil {
		// The worker is stopping: leave the task for a redelivery.
		return ctx.Err()
	}
	uc.failSubmittedTask(ctx, payload, attempts, nil, UsageErrNetwork, re.Error(), ClipErrStageSourceDownload)
	return nil
}

// canWaitForSubmit reports whether waitForSubmit can put the submission
// back before its deadline.
func (uc *SunoGatewayUsecase) canWaitForSubmit(ctx context.Context, payload SunoSubmitClipPayload) bool {
	step := uc.currentTuning(ctx).SubmitRetryInterval
	return !payload.DeadlineAt.IsZero() && !uc.now().Add(step).After(payload.DeadlineAt)
}

// cleanupImportSource deletes an import's downloaded file once its task no
// longer needs it: Suno has the upload, or the task is over.
func (uc *SunoGatewayUsecase) cleanupImportSource(ctx context.Context, payload SunoSubmitClipPayload) {
	store := uc.pipeline.store
	if store == nil {
		return
	}
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	task, err := uc.pipeline.GetTask(sctx, payload.TaskID)
	if err != nil && !errors.Is(err, ErrSunoTaskNotFound) {
		return
	}
	if task != nil && !task.IsTerminal() && !task.IsSubmitted() {
		return
	}
	_ = store.Delete(sctx, importSourceKey(payload.TaskID))
}

// importFilename names the uploaded file: the name the site gave it, or the
// last segment of the link's path. The upload adds an extension when there
// is none.
func importFilename(rawURL, given string) string {
	if name := strings.TrimSpace(path.Base(strings.ReplaceAll(given, "\\", "/"))); name != "" && name != "." && name != "/" {
		return name
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	name := path.Base(u.Path)
	if name == "." || name == "/" {
		return ""
	}
	if unescaped, uerr := url.PathUnescape(name); uerr == nil {
		name = unescaped
	}
	return strings.TrimSpace(name)
}
