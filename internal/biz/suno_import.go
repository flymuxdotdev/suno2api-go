package biz

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Importing audio from a link (POST /v0/audio/imports, a gateway extension).
// Suno has no import by URL: the gateway downloads the file and uploads it
// as POST /v0/audio/uploads would, in the async submission, before any
// account is chosen. A link that cannot be fetched is the client's fault and
// never moves the request to another account nor counts against one.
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

// SunoRemoteAudio is a file fetched from a client's link.
type SunoRemoteAudio struct {
	Data        []byte
	Filename    string
	ContentType string
}

// SunoRemoteAudioFetcher downloads a client's audio file from a public
// http(s) link, refusing any address that is not public.
type SunoRemoteAudioFetcher interface {
	FetchAudio(ctx context.Context, rawURL string, maxBytes int64) (*SunoRemoteAudio, error)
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

// prepareImport turns an import submission into the upload it stands for:
// it fetches the file (or reads the copy an earlier delivery kept) and
// rewrites req as POST /v0/audio/uploads. When it returns handled, the
// submission ends here with err for the worker: the task was failed, or
// put back to wait.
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
	data, err := readImportSource(ctx, store, key)
	if err != nil {
		return true, uc.waitForSubmit(ctx, payload, fmt.Errorf("suno import could not read its stored file: %w", err))
	}
	filename := importFilename(body.URL, "")
	if data == nil {
		fetched, ferr := uc.fetcher.FetchAudio(ctx, body.URL, SunoImportMaxBytes)
		if ferr != nil {
			return true, uc.importFetchFailed(ctx, payload, attempts, ferr)
		}
		data = fetched.Data
		filename = importFilename(body.URL, fetched.Filename)
		if _, perr := store.Put(ctx, key, bytes.NewReader(data), int64(len(data)), firstNonEmpty(fetched.ContentType, "application/octet-stream")); perr != nil {
			return true, uc.waitForSubmit(ctx, payload, fmt.Errorf("suno import could not store the fetched file: %w", perr))
		}
	}

	ct, form, err := EncodeAudioUploadForm(data, filename, body.Title)
	if err != nil {
		return true, uc.waitForSubmit(ctx, payload, fmt.Errorf("suno import could not encode the upload: %w", err))
	}
	req.Method = "POST"
	req.Path = "/v0/audio/uploads"
	req.RawQuery = ""
	req.ContentType = ct
	req.Body = form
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

// readImportSource returns the file an earlier delivery stored, or nil.
func readImportSource(ctx context.Context, store ObjectStore, key string) ([]byte, error) {
	if _, err := store.Stat(ctx, key); err != nil {
		if errors.Is(err, ErrObjectNotFound) {
			return nil, nil
		}
		return nil, err
	}
	rc, err := store.Open(ctx, key)
	if err != nil {
		if errors.Is(err, ErrObjectNotFound) {
			return nil, nil
		}
		return nil, err
	}
	defer func() { _ = rc.Close() }()
	data, err := io.ReadAll(io.LimitReader(rc, SunoImportMaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) == 0 || len(data) > SunoImportMaxBytes {
		return nil, nil
	}
	return data, nil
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
