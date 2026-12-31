package biz

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	kerrors "github.com/go-kratos/kratos/v3/errors"
	"github.com/go-kratos/kratos/v3/log"
	"github.com/google/uuid"
)

// Files (POST /v0/files, a gateway extension). A file is bytes the gateway
// keeps in its own object storage; nothing about it touches Suno. The
// operations that take audio (uploads, MIDI uploads, voice recordings) take
// a file_id and read the bytes from storage in their own background task.
//
// A file belongs to no API key: any valid key that knows its id may use it.
// Only the gateway cleans up files. The storage key is made of the id
// alone: nothing a client sends (a file name, an extension, a link) ever
// reaches a storage path.
const (
	// TaskSunoFileFetch downloads a file_url into storage.
	TaskSunoFileFetch = "file:fetch"
	// TaskSunoFilePurge deletes failed, abandoned and (when configured)
	// idle files.
	TaskSunoFilePurge = "file:purge"

	// SunoFileQueueName is the asynq queue file tasks run on, served by
	// workers of their own so a link is fetched at once, never behind
	// long Suno submissions.
	SunoFileQueueName = "files"

	// SunoFileMaxBytes caps a file, as Suno caps an audio upload.
	SunoFileMaxBytes = 80 << 20

	// SunoFileUploadTimeout bounds storing an uploaded file: the request
	// body must have arrived by then (the HTTP server gives POST /v0/files
	// bodies as long), so a slow client cannot hold the upload open for
	// longer.
	SunoFileUploadTimeout = 5 * time.Minute
	// sunoFileUploadAbandonAfter is how long after it began an upload that
	// is still processing is taken for one a stopped replica left behind.
	sunoFileUploadAbandonAfter = SunoFileUploadTimeout + 10*time.Minute
	// SunoFileFetchDeadline bounds the retries of a link download: a link
	// that keeps failing for the moment fails for good after it.
	SunoFileFetchDeadline = 10 * time.Minute
	// sunoFileErrorRetention is how long a failed file is kept so its
	// error can be read.
	sunoFileErrorRetention = 24 * time.Hour
	// sunoFileTouchInterval is how often a use is written down at most.
	sunoFileTouchInterval = time.Hour
	// sunoFilePurgeBatch is how many files one purge run deletes at most.
	sunoFilePurgeBatch = 500
	// sunoFileNameMaxBytes caps the display name kept for a file.
	sunoFileNameMaxBytes = 255
	// sunoFileURLMaxLength caps a file_url.
	sunoFileURLMaxLength = 2048
)

// File statuses.
const (
	SunoFileProcessing = "processing"
	SunoFileReady      = "ready"
	SunoFileError      = "error"
)

// File sources: how the bytes arrive.
const (
	SunoFileSourceUpload = "upload" // multipart, stored in the request
	SunoFileSourceURL    = "url"    // downloaded from file_url
)

var (
	ErrSunoFileUnauthorized = kerrors.Unauthorized("UNAUTHORIZED", "Missing or invalid API key")
	ErrSunoFileNotFound     = kerrors.NotFound("FILE_NOT_FOUND", "File not found")
	ErrSunoFileNotReady     = kerrors.New(http.StatusConflict, "FILE_NOT_READY", "File is not ready")
	ErrSunoFileTooLarge     = kerrors.New(http.StatusRequestEntityTooLarge, "FILE_TOO_LARGE", fmt.Sprintf("File exceeds %d bytes", SunoFileMaxBytes))
	ErrSunoFileEmpty        = kerrors.BadRequest("INVALID_REQUEST", "file is empty")
	ErrSunoFileStorage      = kerrors.ServiceUnavailable("STORAGE_UNAVAILABLE", "File storage is unavailable")
	// ErrSunoFileSourceRequired is a request with neither a file nor a link.
	ErrSunoFileSourceRequired = kerrors.BadRequest("INVALID_REQUEST", `send a file as the multipart part "file" or a file_url`)
	// ErrSunoFileUploadCut is an upload whose body stopped short.
	ErrSunoFileUploadCut = kerrors.BadRequest("INVALID_REQUEST", "the upload was cut short")
	// ErrSunoFileStillProcessing is returned by WaitForReady when a file_url
	// download is still in flight after the caller's short wait window.
	ErrSunoFileStillProcessing = errors.New("file download is still in progress")
)

// SunoFileFailedError reports that a file_url download ended in error.
type SunoFileFailedError struct {
	Code    string
	Message string
}

func (e *SunoFileFailedError) Error() string {
	code := strings.TrimSpace(e.Code)
	msg := strings.TrimSpace(e.Message)
	switch {
	case code != "" && msg != "":
		return code + ": " + msg
	case msg != "":
		return msg
	case code != "":
		return code
	default:
		return "file_failed: the file could not be downloaded"
	}
}

// SunoFile is a file kept in the gateway's object storage.
type SunoFile struct {
	ID uuid.UUID
	// CreatedByKeyID records which key created the file, for audit only:
	// it grants nothing.
	CreatedByKeyID uuid.UUID
	Status         string
	Source         string
	// Filename is a display name (the multipart file name or the link's),
	// cleaned; it is never used for anything but showing it.
	Filename string
	Size     int64
	// ObjectKey is where the bytes are once ready: SunoFileObjectKey(ID).
	ObjectKey string
	// SourceHost is the host of file_url. The link itself is not kept: it
	// may carry a signature.
	SourceHost   string
	ErrorCode    string
	ErrorMessage string
	LastUsedAt   *time.Time
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// SunoFileObjectKey is where a file's bytes are kept once ready.
func SunoFileObjectKey(id uuid.UUID) string { return "files/" + id.String() }

// SunoFileUpdate changes a file that is in a given status.
type SunoFileUpdate struct {
	Status       string
	Size         *int64
	Filename     *string
	ErrorCode    *string
	ErrorMessage *string
}

// SunoFileRepo stores files.
type SunoFileRepo interface {
	Create(ctx context.Context, f *SunoFile) error
	// Get returns ErrSunoFileNotFound for an unknown id.
	Get(ctx context.Context, id uuid.UUID) (*SunoFile, error)
	Delete(ctx context.Context, id uuid.UUID) error
	// UpdateStatus applies upd to a file still in status from. False when
	// it no longer is: another replica or a delete got there first.
	UpdateStatus(ctx context.Context, id uuid.UUID, from string, upd SunoFileUpdate) (bool, error)
	// TouchUsed records a use at at, unless one was recorded less than
	// minInterval before.
	TouchUsed(ctx context.Context, id uuid.UUID, at time.Time, minInterval time.Duration) error
	// ListPurgeable returns up to limit files to delete: uploads still
	// processing that began before uploadBefore (their replica stopped
	// mid-upload), error ones last changed before errorBefore, and, when
	// idleBefore is set, ready ones last used (or made) before it.
	ListPurgeable(ctx context.Context, uploadBefore, errorBefore time.Time, idleBefore *time.Time, limit int) ([]*SunoFile, error)
}

// SunoFileFetchPayload is the asynq payload of TaskSunoFileFetch.
type SunoFileFetchPayload struct {
	FileID     uuid.UUID `json:"file_id"`
	URL        string    `json:"url"`
	MaxBytes   int64     `json:"max_bytes,omitempty"`
	DeadlineAt time.Time `json:"deadline_at"`
}

// SunoFileQueue enqueues file tasks on SunoFileQueueName.
type SunoFileQueue interface {
	EnqueueFileFetch(ctx context.Context, p SunoFileFetchPayload) error
}

// SunoRemoteFile is what a link download stored.
type SunoRemoteFile struct {
	// Filename is the name the site gave the file, if it gave one.
	Filename string
	Size     int64
}

// SunoRemoteFetcher streams a file from a public http(s) link into dst at
// key, refusing any address that is not public.
type SunoRemoteFetcher interface {
	FetchToStore(ctx context.Context, rawURL string, maxBytes int64, dst ObjectStore, key string) (*SunoRemoteFile, error)
}

// Why a link could not be fetched.
const (
	RemoteFetchInvalidURL     = "source_invalid_url"
	RemoteFetchBlockedAddress = "source_blocked_address"
	RemoteFetchNotFound       = "source_not_found"
	RemoteFetchForbidden      = "source_forbidden"
	RemoteFetchRejected       = "source_rejected"
	RemoteFetchTooLarge       = "source_too_large"
	RemoteFetchEmpty          = "source_empty"
	RemoteFetchUnreachable    = "source_unreachable"
	RemoteFetchTimeout        = "source_timeout"
)

// SunoRemoteFetchError says why a link could not be fetched. Temporary ones
// (a timeout, the site's 5xx or 429, a dropped connection) are tried again
// until SunoFileFetchDeadline; the others fail the file at once, since a
// link that has expired will not come back.
type SunoRemoteFetchError struct {
	Code      string
	Message   string
	Temporary bool
}

func (e *SunoRemoteFetchError) Error() string {
	if e.Message == "" {
		return e.Code
	}
	return e.Code + ": " + e.Message
}

// SunoFileCreateInput is one POST /v0/files: Body for an uploaded file,
// read as it arrives, or URL for a link.
type SunoFileCreateInput struct {
	Body     io.Reader
	Filename string
	URL      string
}

// SunoFileUsecase manages files.
type SunoFileUsecase struct {
	repo             SunoFileRepo
	store            ObjectStore
	queue            SunoFileQueue
	fetcher          SunoRemoteFetcher
	keys             *SunoAPIKeyUsecase
	tuning           SunoTuningSource
	now              func() time.Time
	waitPollInterval time.Duration
}

const defaultSunoFileWaitPollInterval = 300 * time.Millisecond

// NewSunoFileUsecase creates a SunoFileUsecase.
func NewSunoFileUsecase(repo SunoFileRepo, store ObjectStore, queue SunoFileQueue, fetcher SunoRemoteFetcher, keys *SunoAPIKeyUsecase, tuning SunoTuningSource) *SunoFileUsecase {
	return &SunoFileUsecase{repo: repo, store: store, queue: queue, fetcher: fetcher, keys: keys, tuning: tuning, now: time.Now}
}

func (uc *SunoFileUsecase) authenticate(ctx context.Context, bearer string) (*SunoAPIKey, error) {
	if uc.keys == nil {
		return nil, ErrSunoFileUnauthorized
	}
	key, err := uc.keys.AuthenticateKey(ctx, bearer)
	if err != nil {
		return nil, err
	}
	if key == nil {
		return nil, ErrSunoFileUnauthorized
	}
	return key, nil
}

// Create makes a file from an upload or a link.
func (uc *SunoFileUsecase) Create(ctx context.Context, bearer string, in SunoFileCreateInput) (*SunoFile, error) {
	key, err := uc.authenticate(ctx, bearer)
	if err != nil {
		return nil, err
	}
	if in.Body != nil {
		if in.Body, err = nonEmptyUpload(in.Body); err != nil {
			return nil, err
		}
	}
	if uc.store == nil || uc.repo == nil {
		return nil, ErrSunoFileStorage
	}
	now := uc.now()
	f := &SunoFile{ID: uuid.New(), CreatedByKeyID: key.ID, CreatedAt: now, UpdatedAt: now}
	f.ObjectKey = SunoFileObjectKey(f.ID)
	switch {
	case in.Body != nil:
		return uc.createUploaded(ctx, f, in)
	case strings.TrimSpace(in.URL) != "":
		return uc.createFromURL(ctx, f, in.URL, SunoFileMaxBytes)
	default:
		return nil, ErrSunoFileSourceRequired
	}
}

// CreateFromURLForKey records a processing file for an already-authenticated
// API key and enqueues TaskSunoFileFetch on the dedicated files queue with an
// operation-specific maxBytes cap (bounded by SunoFileMaxBytes).
func (uc *SunoFileUsecase) CreateFromURLForKey(ctx context.Context, keyID uuid.UUID, rawURL string, maxBytes int64) (*SunoFile, error) {
	if uc.store == nil || uc.repo == nil {
		return nil, ErrSunoFileStorage
	}
	if maxBytes <= 0 || maxBytes > SunoFileMaxBytes {
		maxBytes = SunoFileMaxBytes
	}
	now := uc.now()
	f := &SunoFile{
		ID:             uuid.New(),
		CreatedByKeyID: keyID,
		ObjectKey:      "",
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	f.ObjectKey = SunoFileObjectKey(f.ID)
	return uc.createFromURL(ctx, f, rawURL, maxBytes)
}

// DiscardNew best-effort cancels a newly created file when the caller fails to
// enqueue the downstream operation that created it.
//
// It revokes the processing state in Postgres to error and best-effort deletes
// any bytes already written, intentionally keeping the error row for file:purge
// (24h retention). That guarantees zero orphaned S3 objects even if a racing
// ProcessFetch finishes writing late and its own cleanup hits a transient S3
// failure.
func (uc *SunoFileUsecase) DiscardNew(ctx context.Context, f *SunoFile) {
	if uc == nil || f == nil {
		return
	}
	dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	code := "discarded"
	msg := "discarded before operation was enqueued"
	if uc.repo != nil {
		if _, err := uc.repo.UpdateStatus(dctx, f.ID, SunoFileProcessing, SunoFileUpdate{
			Status:       SunoFileError,
			ErrorCode:    &code,
			ErrorMessage: &msg,
		}); err != nil {
			log.Warn("suno file discard could not revoke processing status", "file_id", f.ID, "err", err)
			return
		}
	}
	if err := uc.deleteObjectsErr(dctx, f); err != nil {
		log.Warn("suno file discard could not delete object", "file_id", f.ID, "err", err)
	}
}

// createUploaded stores an uploaded file as its bytes arrive. The file is
// recorded first, as processing, so that one a stopped replica left
// half-stored is found and purged (ListPurgeable); an upload that fails
// here leaves nothing behind.
func (uc *SunoFileUsecase) createUploaded(ctx context.Context, f *SunoFile, in SunoFileCreateInput) (*SunoFile, error) {
	f.Status, f.Source = SunoFileProcessing, SunoFileSourceUpload
	f.Filename = CleanSunoFileName(in.Filename)
	if err := uc.repo.Create(ctx, f); err != nil {
		return nil, err
	}
	body := &uploadReader{r: in.Body, max: SunoFileMaxBytes}
	_, err := uc.store.Put(ctx, f.ObjectKey, body, -1, "application/octet-stream")
	switch {
	case body.tooLarge:
		err = ErrSunoFileTooLarge
	case body.readErr != nil || (err != nil && uploadAbandoned(ctx, body)):
		log.Info("suno file upload cut short", "file_id", f.ID, "bytes", body.n, "err", errors.Join(body.readErr, err))
		err = ErrSunoFileUploadCut
	case err != nil:
		// Including a store still busy when SunoFileUploadTimeout ran out
		// after the whole body had arrived: that is the storage's doing.
		log.Error("suno file store failed", "file_id", f.ID, "err", err)
		err = ErrSunoFileStorage
	}
	if err != nil {
		uc.discard(ctx, f)
		return nil, err
	}
	size := body.n
	ok, err := uc.repo.UpdateStatus(ctx, f.ID, SunoFileProcessing, SunoFileUpdate{Status: SunoFileReady, Size: &size})
	if err != nil || !ok {
		// Not stored as ready (an error, or deleted meanwhile): its bytes
		// are not wanted.
		uc.discard(ctx, f)
		if err == nil {
			err = ErrSunoFileNotFound
		}
		return nil, err
	}
	f.Status, f.Size = SunoFileReady, size
	return f, nil
}

// ReserveTempObject records an internal temporary ObjectStore object (such as
// a rendered MIDI WAV staged for a 0-credit Suno upload) under the existing
// suno_files lifecycle. Because the row starts as processing/upload, any crash
// or transient delete failure is automatically swept by file:purge
// (PurgeExpired) across both local filesystem and cloud ObjectStore backends.
func (uc *SunoFileUsecase) ReserveTempObject(ctx context.Context, filename string) (*SunoFile, error) {
	if uc == nil || uc.store == nil || uc.repo == nil {
		return nil, ErrSunoFileStorage
	}
	now := uc.now()
	f := &SunoFile{
		ID:             uuid.New(),
		CreatedByKeyID: uuid.Nil,
		Status:         SunoFileProcessing,
		Source:         SunoFileSourceUpload,
		Filename:       CleanSunoFileName(filename),
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	f.ObjectKey = SunoFileObjectKey(f.ID)
	if err := uc.repo.Create(ctx, f); err != nil {
		return nil, err
	}
	return f, nil
}

// ReleaseTempObject deletes a temporary object reserved via ReserveTempObject
// from ObjectStore first and removes its tracking row once cleared; if object
// deletion fails transiently, the row stays for file:purge to retry.
func (uc *SunoFileUsecase) ReleaseTempObject(ctx context.Context, f *SunoFile) {
	if uc == nil || f == nil {
		return
	}
	uc.discard(ctx, f)
}

// discard drops a file that could not be stored, its bytes first: what
// cannot be cleared now is left for the purge, which retries both.
func (uc *SunoFileUsecase) discard(ctx context.Context, f *SunoFile) {
	dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := uc.deleteObjectsErr(dctx, f); err != nil {
		log.Warn("suno file upload could not be cleared", "file_id", f.ID, "err", err)
		return
	}
	if err := uc.repo.Delete(dctx, f.ID); err != nil {
		log.Warn("suno file upload could not be cleared", "file_id", f.ID, "err", err)
	}
}

// nonEmptyUpload reads an upload's first byte, so that an empty one is
// refused before anything is recorded or stored, and returns the whole
// upload again.
func nonEmptyUpload(r io.Reader) (io.Reader, error) {
	var first [1]byte
	if n, err := io.ReadFull(r, first[:]); n == 0 {
		switch {
		case errors.Is(err, io.EOF):
			return nil, ErrSunoFileEmpty
		case isUploadTooLarge(err):
			return nil, ErrSunoFileTooLarge
		default:
			return nil, ErrSunoFileUploadCut
		}
	}
	return io.MultiReader(bytes.NewReader(first[:]), r), nil
}

// uploadAbandoned tells whether a failed store was the client's doing: it
// went away (the context was cancelled, see the service), or it was still
// sending when the upload's deadline ran out.
func uploadAbandoned(ctx context.Context, body *uploadReader) bool {
	err := ctx.Err()
	return errors.Is(err, context.Canceled) || (err != nil && !body.eof)
}

// errUploadTooLarge stops a store once an upload passes SunoFileMaxBytes.
var errUploadTooLarge = errors.New("upload exceeds the file size limit")

// uploadReader counts an upload's bytes, stops it once it passes max, and
// records the client's read error, so that a failed store tells the
// client's fault from the storage's whatever the driver makes of it.
type uploadReader struct {
	r        io.Reader
	max      int64
	n        int64
	eof      bool // the whole upload has arrived
	tooLarge bool
	readErr  error
}

func (u *uploadReader) Read(p []byte) (int, error) {
	if u.tooLarge {
		return 0, errUploadTooLarge
	}
	n, err := u.r.Read(p)
	u.n += int64(n)
	if u.n > u.max || isUploadTooLarge(err) {
		u.tooLarge = true
		return 0, errUploadTooLarge
	}
	switch {
	case errors.Is(err, io.EOF):
		u.eof = true
	case err != nil:
		u.readErr = err
	}
	return n, err
}

// isUploadTooLarge reports a body cut by the HTTP server's own size limit.
func isUploadTooLarge(err error) bool {
	var maxErr *http.MaxBytesError
	return errors.As(err, &maxErr)
}

func (uc *SunoFileUsecase) createFromURL(ctx context.Context, f *SunoFile, rawURL string, maxBytes int64) (*SunoFile, error) {
	rawURL = strings.TrimSpace(rawURL)
	if msg := ValidateSunoFileURL(rawURL); msg != "" {
		return nil, kerrors.BadRequest("INVALID_REQUEST", msg)
	}
	if uc.queue == nil || uc.fetcher == nil {
		return nil, kerrors.ServiceUnavailable("FILE_FETCH_UNAVAILABLE", "Downloading a file_url needs the task queue, which is not configured")
	}
	if maxBytes <= 0 || maxBytes > SunoFileMaxBytes {
		maxBytes = SunoFileMaxBytes
	}
	u, _ := url.Parse(rawURL)
	f.Status, f.Source = SunoFileProcessing, SunoFileSourceURL
	f.SourceHost = u.Hostname()
	f.Filename = CleanSunoFileName(path.Base(u.Path))
	var created bool
	err := withJobTransaction(ctx, uc.queue, func(ctx context.Context) error {
		if err := uc.repo.Create(ctx, f); err != nil {
			return err
		}
		created = true
		return uc.queue.EnqueueFileFetch(ctx, SunoFileFetchPayload{
			FileID:     f.ID,
			URL:        rawURL,
			MaxBytes:   maxBytes,
			DeadlineAt: uc.now().Add(SunoFileFetchDeadline),
		})
	})
	if err != nil {
		if !created {
			return nil, err
		}
		log.Error("suno file fetch could not be queued", "file_id", f.ID, "host", f.SourceHost, "err", err)
		_ = uc.repo.Delete(context.WithoutCancel(ctx), f.ID)
		return nil, kerrors.ServiceUnavailable("FILE_FETCH_UNAVAILABLE", "The download could not be queued")
	}
	return f, nil
}

// Get returns a file.
func (uc *SunoFileUsecase) Get(ctx context.Context, bearer, rawID string) (*SunoFile, error) {
	if _, err := uc.authenticate(ctx, bearer); err != nil {
		return nil, err
	}
	return uc.load(ctx, rawID)
}

// Resolve returns a ready file for an operation that reads it, and records
// the use. A file still waiting is ErrSunoFileNotReady, with its error when
// it failed.
// CheckReady verifies that rawID exists and is ready without recording a use.
func (uc *SunoFileUsecase) CheckReady(ctx context.Context, rawID string) (*SunoFile, error) {
	f, err := uc.load(ctx, rawID)
	if err != nil {
		return nil, err
	}
	switch f.Status {
	case SunoFileReady:
		return f, nil
	case SunoFileError:
		return nil, kerrors.New(http.StatusConflict, "FILE_NOT_READY", "File failed: "+firstNonEmpty(f.ErrorMessage, f.ErrorCode))
	default:
		return nil, kerrors.New(http.StatusConflict, "FILE_NOT_READY", "File is "+f.Status+"; poll GET /v0/files/"+f.ID.String()+" until it is ready")
	}
}

func (uc *SunoFileUsecase) Resolve(ctx context.Context, rawID string) (*SunoFile, error) {
	f, err := uc.CheckReady(ctx, rawID)
	if err != nil {
		return nil, err
	}
	now := uc.now()
	if err := uc.repo.TouchUsed(ctx, f.ID, now, sunoFileTouchInterval); err != nil {
		log.Warn("suno file use could not be recorded", "file_id", f.ID, "err", err)
	}
	return f, nil
}

// WaitForReady inspects a file for a background task, polling briefly while it
// is still downloading from a file_url. It returns:
//   - (file, nil) when the file is ready (recording the use);
//   - (file, *SunoFileFailedError) when the download failed permanently;
//   - (file, ErrSunoFileStillProcessing) when the file is still downloading
//     after maxWait has elapsed;
//   - (nil, ErrSunoFileNotFound) when the file does not exist or was deleted.
func (uc *SunoFileUsecase) WaitForReady(ctx context.Context, rawID string, maxWait time.Duration) (*SunoFile, error) {
	if uc.repo == nil {
		return nil, ErrSunoFileStorage
	}
	id, err := uuid.Parse(strings.TrimSpace(rawID))
	if err != nil {
		return nil, ErrSunoFileNotFound
	}
	poll := uc.waitPollInterval
	if poll <= 0 {
		poll = defaultSunoFileWaitPollInterval
	}
	var (
		deadline time.Time
		qctx     = ctx
		qcancel  context.CancelFunc
	)
	if maxWait > 0 {
		deadline = time.Now().Add(maxWait)
		qctx, qcancel = context.WithDeadline(ctx, deadline)
		defer qcancel()
	}
	for {
		f, gerr := uc.repo.Get(qctx, id)
		if gerr != nil {
			if maxWait > 0 && ctx.Err() == nil && errors.Is(gerr, context.DeadlineExceeded) {
				return nil, ErrSunoFileStillProcessing
			}
			return nil, gerr
		}
		switch f.Status {
		case SunoFileReady:
			if terr := uc.repo.TouchUsed(ctx, f.ID, uc.now(), sunoFileTouchInterval); terr != nil {
				log.Warn("suno file use could not be recorded", "file_id", f.ID, "err", terr)
			}
			return f, nil
		case SunoFileError:
			return f, &SunoFileFailedError{Code: f.ErrorCode, Message: f.ErrorMessage}
		}
		if maxWait <= 0 {
			return f, ErrSunoFileStillProcessing
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return f, ErrSunoFileStillProcessing
		}
		sleep := poll
		if remaining < sleep {
			sleep = remaining
		}
		timer := time.NewTimer(sleep)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

// StatFile checks that a ready file's bytes exist in storage.
// Returns ErrSunoFileNotFound when the object was deleted.
func (uc *SunoFileUsecase) StatFile(ctx context.Context, f *SunoFile) (*ObjectInfo, error) {
	if uc.store == nil {
		return nil, ErrSunoFileStorage
	}
	info, err := uc.store.Stat(ctx, f.ObjectKey)
	if errors.Is(err, ErrObjectNotFound) {
		return nil, ErrSunoFileNotFound
	}
	return info, err
}

// OpenFile streams a ready file's bytes. ErrSunoFileNotFound when it was
// deleted since it was resolved.
func (uc *SunoFileUsecase) OpenFile(ctx context.Context, f *SunoFile) (io.ReadCloser, error) {
	if uc.store == nil {
		return nil, ErrSunoFileStorage
	}
	rc, err := uc.store.Open(ctx, f.ObjectKey)
	if errors.Is(err, ErrObjectNotFound) {
		return nil, ErrSunoFileNotFound
	}
	return rc, err
}

// ReadFile reads a ready file of at most maxBytes into memory.
func (uc *SunoFileUsecase) ReadFile(ctx context.Context, f *SunoFile, maxBytes int64) ([]byte, error) {
	if f.Size > maxBytes {
		return nil, ErrSunoFileTooLarge
	}
	rc, err := uc.OpenFile(ctx, f)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()
	data, err := io.ReadAll(io.LimitReader(rc, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, ErrSunoFileTooLarge
	}
	return data, nil
}

func (uc *SunoFileUsecase) load(ctx context.Context, rawID string) (*SunoFile, error) {
	if uc.repo == nil {
		return nil, ErrSunoFileStorage
	}
	id, err := uuid.Parse(strings.TrimSpace(rawID))
	if err != nil {
		return nil, ErrSunoFileNotFound
	}
	return uc.repo.Get(ctx, id)
}

// ProcessFetch is the file:fetch task: it downloads a file_url. The error
// it returns is for asynq to retry, so it is nil once retrying cannot help.
func (uc *SunoFileUsecase) ProcessFetch(ctx context.Context, p SunoFileFetchPayload) error {
	f, err := uc.repo.Get(ctx, p.FileID)
	if errors.Is(err, ErrSunoFileNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if f.Status != SunoFileProcessing {
		return nil
	}
	if !p.DeadlineAt.IsZero() && !uc.now().Before(p.DeadlineAt) {
		uc.fail(ctx, f, RemoteFetchTimeout, "the link could not be downloaded in time")
		return nil
	}
	maxBytes := p.MaxBytes
	if maxBytes <= 0 || maxBytes > SunoFileMaxBytes {
		maxBytes = SunoFileMaxBytes
	}
	got, ferr := uc.fetcher.FetchToStore(ctx, p.URL, maxBytes, uc.store, f.ObjectKey)
	if ferr != nil {
		var fe *SunoRemoteFetchError
		if errors.As(ferr, &fe) && !fe.Temporary {
			uc.fail(ctx, f, fe.Code, fe.Message)
			return nil
		}
		if !p.DeadlineAt.IsZero() && !uc.now().Before(p.DeadlineAt) {
			code, msg := RemoteFetchUnreachable, ferr.Error()
			if fe != nil {
				code, msg = fe.Code, fe.Message
			}
			uc.fail(ctx, f, code, msg)
			return nil
		}
		return ferr
	}
	upd := SunoFileUpdate{Status: SunoFileReady, Size: &got.Size}
	if name := CleanSunoFileName(got.Filename); name != "" {
		upd.Filename = &name
	}
	ok, err := uc.repo.UpdateStatus(ctx, f.ID, SunoFileProcessing, upd)
	if err != nil {
		return err
	}
	if !ok {
		// Deleted (or failed) meanwhile: its bytes are not wanted.
		uc.deleteObjects(ctx, f)
	}
	return nil
}

// AbandonFetch fails a file whose download asynq gave up on.
func (uc *SunoFileUsecase) AbandonFetch(ctx context.Context, p SunoFileFetchPayload, cause error) {
	f, err := uc.repo.Get(ctx, p.FileID)
	if err != nil || f.Status != SunoFileProcessing {
		return
	}
	code, msg := RemoteFetchUnreachable, "the link could not be downloaded"
	var fe *SunoRemoteFetchError
	if errors.As(cause, &fe) {
		code, msg = fe.Code, fe.Message
	}
	uc.fail(ctx, f, code, msg)
}

// fail marks a processing file failed and drops its bytes.
func (uc *SunoFileUsecase) fail(ctx context.Context, f *SunoFile, code, msg string) {
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	uc.deleteObjects(sctx, f)
	if _, err := uc.repo.UpdateStatus(sctx, f.ID, SunoFileProcessing, SunoFileUpdate{
		Status:       SunoFileError,
		ErrorCode:    &code,
		ErrorMessage: &msg,
	}); err != nil {
		log.Warn("suno file failure could not be recorded", "file_id", f.ID, "err", err)
	}
	log.Warn("suno file failed", "file_id", f.ID, "source", f.Source, "host", f.SourceHost, "code", code)
}

// PurgeExpired is the file:purge task. It returns how many files it
// deleted.
func (uc *SunoFileUsecase) PurgeExpired(ctx context.Context) (int, error) {
	if uc.repo == nil || uc.store == nil {
		return 0, nil
	}
	now := uc.now()
	var idleBefore *time.Time
	if uc.tuning != nil {
		if idle := uc.tuning.Current(ctx).FileIdleRetention; idle > 0 {
			t := now.Add(-idle)
			idleBefore = &t
		}
	}
	files, err := uc.repo.ListPurgeable(ctx, now.Add(-sunoFileUploadAbandonAfter), now.Add(-sunoFileErrorRetention), idleBefore, sunoFilePurgeBatch)
	if err != nil {
		return 0, err
	}
	deleted := 0
	for _, f := range files {
		if ctx.Err() != nil {
			return deleted, ctx.Err()
		}
		if err := uc.deleteObjectsErr(ctx, f); err != nil {
			log.Warn("suno file purge could not delete objects", "file_id", f.ID, "err", err)
			continue
		}
		if err := uc.repo.Delete(ctx, f.ID); err != nil {
			log.Warn("suno file purge could not delete the file", "file_id", f.ID, "err", err)
			continue
		}
		deleted++
	}
	if cleaner, ok := uc.store.(ObjectStoreTempCleaner); ok {
		if cleaned, cerr := cleaner.CleanupStaleTempFiles(ctx, 2*time.Hour); cerr != nil {
			log.Warn("local storage stale temp cleanup failed", "err", cerr)
		} else if cleaned > 0 {
			log.Info("cleaned stale local storage temp files", "count", cleaned)
		}
	}
	return deleted, nil
}

func (uc *SunoFileUsecase) deleteObjects(ctx context.Context, f *SunoFile) {
	if err := uc.deleteObjectsErr(ctx, f); err != nil {
		log.Warn("suno file objects could not be deleted", "file_id", f.ID, "err", err)
	}
}

func (uc *SunoFileUsecase) deleteObjectsErr(ctx context.Context, f *SunoFile) error {
	if uc.store == nil {
		return nil
	}
	return uc.store.Delete(ctx, SunoFileObjectKey(f.ID))
}

// CleanSunoFileName makes a client's file name safe to keep and show: no
// directories, no control characters, at most sunoFileNameMaxBytes bytes. It
// is only ever shown; nothing is named after it.
func CleanSunoFileName(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == utf8.RuneError {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	if name == "." || name == ".." {
		return ""
	}
	for len(name) > sunoFileNameMaxBytes {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	return name
}

// ValidateSunoFileURL returns why rawURL cannot be fetched, or "". Whether
// its address may be reached is decided when it is dialled.
func ValidateSunoFileURL(rawURL string) string {
	return ValidateSunoFileURLField("file_url", rawURL)
}

// ValidateSunoFileURLField validates a named URL field (e.g. "file_url" or
// "verification_file_url") and returns a client-facing error message or "".
func ValidateSunoFileURLField(field, rawURL string) string {
	if field == "" {
		field = "file_url"
	}
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return field + " is required"
	}
	if len(rawURL) > sunoFileURLMaxLength {
		return fmt.Sprintf("%s must be at most %d characters", field, sunoFileURLMaxLength)
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return field + " is not a valid URL"
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return field + " must use http or https"
	}
	if u.Hostname() == "" {
		return field + " must name a host"
	}
	if u.User != nil {
		return field + " must not carry a user name or password"
	}
	return ""
}

// ValidateSunoFileRef enforces that exactly one of idField or urlField is set
// and validates URL syntax when urlField is provided.
func ValidateSunoFileRef(idField, urlField, rawID, rawURL string) (fileID, fileURL, errMsg string) {
	fileID = strings.TrimSpace(rawID)
	fileURL = strings.TrimSpace(rawURL)
	switch {
	case fileID != "" && fileURL != "":
		return "", "", "provide either " + idField + " or " + urlField + ", not both"
	case fileID == "" && fileURL == "":
		return "", "", "either " + idField + " or " + urlField + " is required"
	case fileURL != "":
		if msg := ValidateSunoFileURLField(urlField, fileURL); msg != "" {
			return "", "", msg
		}
	}
	return fileID, fileURL, ""
}
