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
// A file belongs to no API key: any valid key that knows its id may use or
// delete it, so the id is the credential. Its storage key is made of its id
// alone: nothing a client sends (a file name, an extension, a link) ever
// reaches a storage path.
const (
	// TaskSunoFileFetch downloads a file_url into storage.
	TaskSunoFileFetch = "file:fetch"
	// TaskSunoFilePromote copies an upload_url upload into place.
	TaskSunoFilePromote = "file:promote"
	// TaskSunoFilePurge deletes failed, abandoned and (when configured)
	// idle files.
	TaskSunoFilePurge = "file:purge"

	// SunoFileQueueName is the asynq queue file tasks run on, served by
	// workers of their own so a link is fetched at once, never behind
	// long Suno submissions.
	SunoFileQueueName = "files"

	// SunoFileMaxBytes caps a file, as Suno caps an audio upload.
	SunoFileMaxBytes = 80 << 20

	// SunoFileUploadURLTTL is how long an upload_url accepts the file.
	SunoFileUploadURLTTL = time.Hour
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
	SunoFileAwaitingUpload = "awaiting_upload"
	SunoFileProcessing     = "processing"
	SunoFileReady          = "ready"
	SunoFileError          = "error"
)

// File sources: how the bytes arrive.
const (
	SunoFileSourceUpload    = "upload"    // multipart, stored in the request
	SunoFileSourceURL       = "url"       // downloaded from file_url
	SunoFileSourcePresigned = "presigned" // PUT to upload_url, then promoted
)

// Why a file failed, as its error_code.
const (
	SunoFileErrUploadMissing = "upload_missing"
	SunoFileErrTooLarge      = "file_too_large"
	SunoFileErrEmpty         = "file_empty"
	SunoFileErrStorage       = "storage_error"
)

var (
	ErrSunoFileUnauthorized = kerrors.Unauthorized("UNAUTHORIZED", "Missing or invalid API key")
	ErrSunoFileNotFound     = kerrors.NotFound("FILE_NOT_FOUND", "File not found")
	ErrSunoFileNotReady     = kerrors.New(http.StatusConflict, "FILE_NOT_READY", "File is not ready")
	ErrSunoFileTooLarge     = kerrors.New(http.StatusRequestEntityTooLarge, "FILE_TOO_LARGE", fmt.Sprintf("File exceeds %d bytes", SunoFileMaxBytes))
	ErrSunoFileEmpty        = kerrors.BadRequest("INVALID_REQUEST", "file is empty")
	ErrSunoFileStorage      = kerrors.ServiceUnavailable("STORAGE_UNAVAILABLE", "File storage is unavailable")
)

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
	SourceHost      string
	ErrorCode       string
	ErrorMessage    string
	LastUsedAt      *time.Time
	UploadExpiresAt *time.Time
	CreatedAt       time.Time
	UpdatedAt       time.Time

	// UploadURL is the PUT URL of a presigned file, set only in the reply
	// that creates it.
	UploadURL string
}

// SunoFileObjectKey is where a file's bytes are kept once ready.
func SunoFileObjectKey(id uuid.UUID) string { return "files/" + id.String() }

// SunoFileIncomingKey is where an upload_url writes. A file is copied out of
// it when promoted, so a later PUT cannot change a ready file.
func SunoFileIncomingKey(id uuid.UUID) string { return "files/incoming/" + id.String() }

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
	// ListPurgeable returns up to limit files to delete: awaiting_upload
	// ones whose upload_url ran out before now, error ones last changed
	// before errorBefore, and, when idleBefore is set, ready ones last used
	// (or made) before it.
	ListPurgeable(ctx context.Context, now, errorBefore time.Time, idleBefore *time.Time, limit int) ([]*SunoFile, error)
	// ListExpiredUploads returns up to limit presigned files whose
	// upload_url ran out between since and now: their incoming object may
	// have been written again after they were promoted.
	ListExpiredUploads(ctx context.Context, since, now time.Time, limit int) ([]*SunoFile, error)
}

// SunoFileFetchPayload is the asynq payload of TaskSunoFileFetch.
type SunoFileFetchPayload struct {
	FileID     uuid.UUID `json:"file_id"`
	URL        string    `json:"url"`
	DeadlineAt time.Time `json:"deadline_at"`
}

// SunoFilePromotePayload is the asynq payload of TaskSunoFilePromote.
type SunoFilePromotePayload struct {
	FileID uuid.UUID `json:"file_id"`
}

// SunoFileQueue enqueues file tasks on SunoFileQueueName.
type SunoFileQueue interface {
	EnqueueFileFetch(ctx context.Context, p SunoFileFetchPayload) error
	EnqueueFilePromote(ctx context.Context, p SunoFilePromotePayload) error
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

// SunoFileCreateInput is one POST /v0/files: Data for a multipart file, URL
// for a link, neither for an upload_url.
type SunoFileCreateInput struct {
	Data     []byte
	Filename string
	URL      string
}

// SunoFileUsecase manages files.
type SunoFileUsecase struct {
	repo    SunoFileRepo
	store   ObjectStore
	queue   SunoFileQueue
	fetcher SunoRemoteFetcher
	keys    *SunoAPIKeyUsecase
	tuning  SunoTuningSource
	now     func() time.Time
}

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

// Create makes a file from a multipart upload, a link or nothing (an
// upload_url).
func (uc *SunoFileUsecase) Create(ctx context.Context, bearer string, in SunoFileCreateInput) (*SunoFile, error) {
	key, err := uc.authenticate(ctx, bearer)
	if err != nil {
		return nil, err
	}
	if uc.store == nil || uc.repo == nil {
		return nil, ErrSunoFileStorage
	}
	now := uc.now()
	f := &SunoFile{ID: uuid.New(), CreatedByKeyID: key.ID, CreatedAt: now, UpdatedAt: now}
	f.ObjectKey = SunoFileObjectKey(f.ID)
	switch {
	case in.Data != nil:
		return uc.createUploaded(ctx, f, in)
	case strings.TrimSpace(in.URL) != "":
		return uc.createFromURL(ctx, f, in.URL)
	default:
		return uc.createPresigned(ctx, f)
	}
}

func (uc *SunoFileUsecase) createUploaded(ctx context.Context, f *SunoFile, in SunoFileCreateInput) (*SunoFile, error) {
	if len(in.Data) == 0 {
		return nil, ErrSunoFileEmpty
	}
	if len(in.Data) > SunoFileMaxBytes {
		return nil, ErrSunoFileTooLarge
	}
	if _, err := uc.store.Put(ctx, f.ObjectKey, bytes.NewReader(in.Data), int64(len(in.Data)), "application/octet-stream"); err != nil {
		log.Error("suno file store failed", "file_id", f.ID, "err", err)
		return nil, ErrSunoFileStorage
	}
	f.Status, f.Source = SunoFileReady, SunoFileSourceUpload
	f.Filename = CleanSunoFileName(in.Filename)
	f.Size = int64(len(in.Data))
	if err := uc.repo.Create(ctx, f); err != nil {
		uc.deleteObjects(ctx, f)
		return nil, err
	}
	return f, nil
}

func (uc *SunoFileUsecase) createFromURL(ctx context.Context, f *SunoFile, rawURL string) (*SunoFile, error) {
	rawURL = strings.TrimSpace(rawURL)
	if msg := ValidateSunoFileURL(rawURL); msg != "" {
		return nil, kerrors.BadRequest("INVALID_REQUEST", msg)
	}
	if uc.queue == nil || uc.fetcher == nil {
		return nil, kerrors.ServiceUnavailable("FILE_FETCH_UNAVAILABLE", "Downloading a file_url needs the task queue, which is not configured")
	}
	u, _ := url.Parse(rawURL)
	f.Status, f.Source = SunoFileProcessing, SunoFileSourceURL
	f.SourceHost = u.Hostname()
	f.Filename = CleanSunoFileName(path.Base(u.Path))
	if err := uc.repo.Create(ctx, f); err != nil {
		return nil, err
	}
	// Fetched at once: a link may be short-lived.
	if err := uc.queue.EnqueueFileFetch(ctx, SunoFileFetchPayload{FileID: f.ID, URL: rawURL, DeadlineAt: uc.now().Add(SunoFileFetchDeadline)}); err != nil {
		log.Error("suno file fetch could not be queued", "file_id", f.ID, "host", f.SourceHost, "err", err)
		_ = uc.repo.Delete(context.WithoutCancel(ctx), f.ID)
		return nil, kerrors.ServiceUnavailable("FILE_FETCH_UNAVAILABLE", "The download could not be queued")
	}
	return f, nil
}

func (uc *SunoFileUsecase) createPresigned(ctx context.Context, f *SunoFile) (*SunoFile, error) {
	if uc.queue == nil {
		return nil, kerrors.ServiceUnavailable("FILE_UPLOAD_UNAVAILABLE", "An upload_url needs the task queue, which is not configured")
	}
	putURL, err := uc.store.PresignPut(ctx, SunoFileIncomingKey(f.ID), SunoFileUploadURLTTL)
	if err != nil {
		log.Error("suno file presign failed", "file_id", f.ID, "err", err)
		return nil, ErrSunoFileStorage
	}
	expires := uc.now().Add(SunoFileUploadURLTTL)
	f.Status, f.Source = SunoFileAwaitingUpload, SunoFileSourcePresigned
	f.UploadExpiresAt = &expires
	if err := uc.repo.Create(ctx, f); err != nil {
		return nil, err
	}
	f.UploadURL = putURL
	return f, nil
}

// Get returns a file. One waiting for its upload is checked for it first.
func (uc *SunoFileUsecase) Get(ctx context.Context, bearer, rawID string) (*SunoFile, error) {
	if _, err := uc.authenticate(ctx, bearer); err != nil {
		return nil, err
	}
	f, err := uc.load(ctx, rawID)
	if err != nil {
		return nil, err
	}
	return uc.checkArrival(ctx, f), nil
}

// Delete removes a file and its bytes. Any valid key may delete any file.
func (uc *SunoFileUsecase) Delete(ctx context.Context, bearer, rawID string) error {
	if _, err := uc.authenticate(ctx, bearer); err != nil {
		return err
	}
	f, err := uc.load(ctx, rawID)
	if err != nil {
		return err
	}
	if err := uc.deleteObjectsErr(ctx, f); err != nil {
		log.Error("suno file objects could not be deleted", "file_id", f.ID, "err", err)
		return ErrSunoFileStorage
	}
	return uc.repo.Delete(ctx, f.ID)
}

// Resolve returns a ready file for an operation that reads it, and records
// the use. A file still waiting is ErrSunoFileNotReady, with its error when
// it failed.
func (uc *SunoFileUsecase) Resolve(ctx context.Context, rawID string) (*SunoFile, error) {
	f, err := uc.load(ctx, rawID)
	if err != nil {
		return nil, err
	}
	f = uc.checkArrival(ctx, f)
	switch f.Status {
	case SunoFileReady:
	case SunoFileError:
		return nil, kerrors.New(http.StatusConflict, "FILE_NOT_READY", "File failed: "+firstNonEmpty(f.ErrorMessage, f.ErrorCode))
	default:
		return nil, kerrors.New(http.StatusConflict, "FILE_NOT_READY", "File is "+f.Status+"; poll GET /v0/files/"+f.ID.String()+" until it is ready")
	}
	now := uc.now()
	if err := uc.repo.TouchUsed(ctx, f.ID, now, sunoFileTouchInterval); err != nil {
		log.Warn("suno file use could not be recorded", "file_id", f.ID, "err", err)
	}
	return f, nil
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

// checkArrival turns a file whose upload_url was written into a processing
// one, and queues its promotion. Anything that goes wrong leaves it as it
// was, for the next look.
func (uc *SunoFileUsecase) checkArrival(ctx context.Context, f *SunoFile) *SunoFile {
	if f.Status != SunoFileAwaitingUpload || uc.store == nil || uc.queue == nil {
		return f
	}
	if _, err := uc.store.Stat(ctx, SunoFileIncomingKey(f.ID)); err != nil {
		return f
	}
	ok, err := uc.repo.UpdateStatus(ctx, f.ID, SunoFileAwaitingUpload, SunoFileUpdate{Status: SunoFileProcessing})
	if err != nil || !ok {
		if fresh, gerr := uc.repo.Get(ctx, f.ID); gerr == nil {
			return fresh
		}
		return f
	}
	if err := uc.queue.EnqueueFilePromote(ctx, SunoFilePromotePayload{FileID: f.ID}); err != nil {
		log.Error("suno file promotion could not be queued", "file_id", f.ID, "err", err)
		// Back to waiting, so the next look queues it again.
		_, _ = uc.repo.UpdateStatus(context.WithoutCancel(ctx), f.ID, SunoFileProcessing, SunoFileUpdate{Status: SunoFileAwaitingUpload})
		return f
	}
	f.Status = SunoFileProcessing
	return f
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
	got, ferr := uc.fetcher.FetchToStore(ctx, p.URL, SunoFileMaxBytes, uc.store, f.ObjectKey)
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

// ProcessPromote is the file:promote task: it copies an upload_url upload
// to the file's own key, so writing the upload_url again changes nothing.
func (uc *SunoFileUsecase) ProcessPromote(ctx context.Context, p SunoFilePromotePayload) error {
	f, err := uc.repo.Get(ctx, p.FileID)
	if errors.Is(err, ErrSunoFileNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if f.Status != SunoFileProcessing || f.Source != SunoFileSourcePresigned {
		return nil
	}
	incoming := SunoFileIncomingKey(f.ID)
	info, err := uc.store.Stat(ctx, incoming)
	if errors.Is(err, ErrObjectNotFound) {
		// A redelivery after the copy: the file is in place already.
		if done, serr := uc.store.Stat(ctx, f.ObjectKey); serr == nil {
			return uc.markReady(ctx, f, done.Size)
		}
		uc.fail(ctx, f, SunoFileErrUploadMissing, "the uploaded file is gone")
		return nil
	}
	if err != nil {
		return err
	}
	switch {
	case info.Size <= 0:
		uc.fail(ctx, f, SunoFileErrEmpty, "the uploaded file is empty")
		return nil
	case info.Size > SunoFileMaxBytes:
		uc.fail(ctx, f, SunoFileErrTooLarge, fmt.Sprintf("the uploaded file is %d bytes, more than the %d allowed", info.Size, SunoFileMaxBytes))
		return nil
	}
	rc, err := uc.store.Open(ctx, incoming)
	if err != nil {
		return err
	}
	stored, err := uc.store.Put(ctx, f.ObjectKey, io.LimitReader(rc, info.Size), info.Size, "application/octet-stream")
	_ = rc.Close()
	if err != nil {
		return err
	}
	size := info.Size
	if stored != nil && stored.Size > 0 {
		size = stored.Size
	}
	if err := uc.store.Delete(ctx, incoming); err != nil {
		log.Warn("suno file upload could not be cleared", "file_id", f.ID, "err", err)
	}
	return uc.markReady(ctx, f, size)
}

// AbandonPromote fails a file whose promotion asynq gave up on.
func (uc *SunoFileUsecase) AbandonPromote(ctx context.Context, p SunoFilePromotePayload, cause error) {
	f, err := uc.repo.Get(ctx, p.FileID)
	if err != nil || f.Status != SunoFileProcessing {
		return
	}
	log.Warn("suno file promotion abandoned", "file_id", f.ID, "err", cause)
	uc.fail(ctx, f, SunoFileErrStorage, "the uploaded file could not be stored")
}

func (uc *SunoFileUsecase) markReady(ctx context.Context, f *SunoFile, size int64) error {
	ok, err := uc.repo.UpdateStatus(ctx, f.ID, SunoFileProcessing, SunoFileUpdate{Status: SunoFileReady, Size: &size})
	if err != nil {
		return err
	}
	if !ok {
		uc.deleteObjects(ctx, f)
	}
	return nil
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
	files, err := uc.repo.ListPurgeable(ctx, now, now.Add(-sunoFileErrorRetention), idleBefore, sunoFilePurgeBatch)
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
	// An upload_url still works until it runs out: clear what was written
	// to it after the file was promoted. Deleting a missing object is fine,
	// so a day of expired uploads is cleared on every run.
	expired, err := uc.repo.ListExpiredUploads(ctx, now.Add(-24*time.Hour), now, sunoFilePurgeBatch)
	if err != nil {
		return deleted, err
	}
	for _, f := range expired {
		if err := uc.store.Delete(ctx, SunoFileIncomingKey(f.ID)); err != nil {
			log.Warn("suno file purge could not clear an upload", "file_id", f.ID, "err", err)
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
	if err := uc.store.Delete(ctx, SunoFileObjectKey(f.ID)); err != nil {
		return err
	}
	if f.Source == SunoFileSourcePresigned {
		return uc.store.Delete(ctx, SunoFileIncomingKey(f.ID))
	}
	return nil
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
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return "file_url is required"
	}
	if len(rawURL) > sunoFileURLMaxLength {
		return fmt.Sprintf("file_url must be at most %d characters", sunoFileURLMaxLength)
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return "file_url is not a valid URL"
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "file_url must use http or https"
	}
	if u.Hostname() == "" {
		return "file_url must name a host"
	}
	if u.User != nil {
		return "file_url must not carry a user name or password"
	}
	return ""
}
