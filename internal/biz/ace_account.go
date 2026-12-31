package biz

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	acev1 "github.com/flymuxdotdev/suno2api-go/api/ace/v1"
	"github.com/flymuxdotdev/suno2api-go/internal/conf"
	"github.com/flymuxdotdev/suno2api-go/internal/pkg/secure"

	kerrors "github.com/go-kratos/kratos/v3/errors"
	"github.com/go-kratos/kratos/v3/log"
	"github.com/google/uuid"
	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/singleflight"
)

const (
	AceAccountStatusActive   = "active"
	AceAccountStatusDisabled = "disabled"
	AceAccountStatusError    = "error"

	AceTierFree    = "free"
	AceTierCreator = "creator"
	AceTierArtist  = "artist"
	AceTierPaid    = "paid"

	AceDefaultModel = "acemusic-v1"
	AceReadsModel   = "acemusic-v1.1"

	aceCredBoxPurpose       = "ace-account-credentials"
	aceAccessSafetyWin      = 2 * time.Minute
	aceRefreshLockTTL       = 30 * time.Second
	aceRefreshLockWait      = 20 * time.Second
	aceRefreshLockStep      = 250 * time.Millisecond
	aceBillingCacheTTL      = 15 * time.Minute
	aceBillingErrorCacheTTL = time.Minute
	aceBillingBatchMaxIDs   = 100
	aceBillingBatchLimit    = 6
	aceBillingRefreshBudget = 20 * time.Second
	aceKeepaliveInterval    = 7 * 24 * time.Hour
)

var (
	ErrAceAccountNotFound        = kerrors.NotFound(acev1.AceErrorReason_ACE_ACCOUNT_NOT_FOUND.String(), "ACE Music account not found")
	ErrAceTokenRefreshFailed     = kerrors.New(502, acev1.AceErrorReason_ACE_TOKEN_REFRESH_FAILED.String(), "Failed to refresh ACE Music token")
	ErrAceTokenRevoked           = kerrors.New(401, acev1.AceErrorReason_ACE_TOKEN_REFRESH_FAILED.String(), "ACE Music session is no longer valid")
	ErrAceUpstreamFailed         = kerrors.New(502, acev1.AceErrorReason_ACE_UPSTREAM_FAILED.String(), "ACE Music upstream request failed")
	ErrAceInvalidCredentials     = kerrors.BadRequest(acev1.AceErrorReason_ACE_INVALID_CREDENTIALS.String(), "Invalid ACE Music credentials")
	ErrAceCredentialUnsealFailed = kerrors.InternalServer(acev1.AceErrorReason_ACE_INVALID_CREDENTIALS.String(), "Failed to decrypt ACE Music credentials")
	ErrAceRefreshLockTimeout     = kerrors.ServiceUnavailable(acev1.AceErrorReason_ACE_TOKEN_REFRESH_FAILED.String(), "ACE Music token refresh lock wait timed out")
	ErrAceUploadNotFound         = kerrors.NotFound(acev1.AceErrorReason_ACE_UPLOAD_NOT_FOUND.String(), "ACE Music upload not found")
	ErrAcePlanRequired           = kerrors.New(402, acev1.AceErrorReason_ACE_PLAN_REQUIRED.String(), "This operation requires a paid ACE Music plan on the owning account")
)

// AceUpstreamError represents a classified error returned by acemusic.ai.
type AceUpstreamError struct {
	StatusCode int
	Code       string
	Message    string
	Revoked    bool
}

func (e *AceUpstreamError) Error() string {
	if e.Code != "" && e.Message != "" {
		return fmt.Sprintf("ace upstream (%d %s): %s", e.StatusCode, e.Code, e.Message)
	}
	if e.Message != "" {
		return fmt.Sprintf("ace upstream (%d): %s", e.StatusCode, e.Message)
	}
	return fmt.Sprintf("ace upstream (%d)", e.StatusCode)
}

// AceAccountCredentials is the plaintext secret payload sealed at rest.
// Only long-lived ace_rt (30-day rolling refresh token) is stored in Postgres;
// short-lived 2h ace_at JWTs live exclusively in Redis.
type AceAccountCredentials struct {
	RefreshToken string `json:"refresh_token"`
	UserID       string `json:"user_id,omitempty"`
	Email        string `json:"email,omitempty"`
}

// AceAccountBilling is cached live billing/quota info from GET /api/status.
type AceAccountBilling struct {
	Credits         int32      `json:"credits"`
	RefillCredits   int32      `json:"refill_credits"`
	RefillAt        *time.Time `json:"refill_at,omitempty"`
	PlanName        string     `json:"plan_name,omitempty"`
	Cycle           string     `json:"cycle,omitempty"`
	SongCost        int32      `json:"song_cost"`
	UploadsUsedSec  int32      `json:"uploads_used_sec"`
	UploadsLimitSec int32      `json:"uploads_limit_sec"`
	FetchedAt       time.Time  `json:"fetched_at"`
}

// AceAccountModel describes one upstream ACE Music model.
type AceAccountModel struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Free      bool   `json:"free,omitempty"`
	Reads     bool   `json:"reads,omitempty"`
	Lossy     bool   `json:"lossy,omitempty"`
	IsDefault bool   `json:"is_default,omitempty"`
}

// AceAccountCachedBilling bundles billing and last fetch error in Redis.
type AceAccountCachedBilling struct {
	Tier    string             `json:"tier,omitempty"`
	Billing *AceAccountBilling `json:"billing,omitempty"`
	Error   string             `json:"error,omitempty"`
}

// AceAccount is the domain object for an upstream ACE Music account.
type AceAccount struct {
	ID                   uuid.UUID
	Name                 string
	Note                 string
	Status               string
	StatusMessage        string
	CooldownUntil        *time.Time
	CooldownReason       string
	Tier                 string
	PlanID               string
	CredentialsEncrypted string
	Billing              *AceAccountBilling
	BillingError         string
	Priority             int
	Weight               int
	GroupID              *uuid.UUID
	GroupName            string
	ProxyID              *uuid.UUID
	ProxyName            string
	ProxyDisplay         string
	TokenExpiresAt       *time.Time
	LastUsedAt           *time.Time
	CreatedAt            time.Time
	UpdatedAt            time.Time
	SuccessCount         int64
	FailureCount         int64
	RefreshFailureCount  int
	Position             int
	Models               []AceAccountModel
	ModelMapping         map[string]string
}

// AceCredentialsInput carries operator-submitted ace_rt / optional ace_at cookies.
type AceCredentialsInput struct {
	RefreshToken string
	AccessToken  string
}

// AceAccountImportInput is the input to import a new ACE Music account.
type AceAccountImportInput struct {
	Credentials  AceCredentialsInput
	GroupID      *uuid.UUID
	Weight       int
	ProxyID      *uuid.UUID
	Models       []AceAccountModel
	ModelMapping map[string]string
	Note         string
}

// AceAccountUpdateInput edits metadata, scheduling fields, and model config.
type AceAccountUpdateInput struct {
	Name         string
	Note         string
	Priority     int
	Weight       int
	GroupID      *uuid.UUID
	ProxyID      *uuid.UUID
	Models       []AceAccountModel
	ModelMapping map[string]string
}

// AceAccountTokenUpdate persists rotated ace_rt and account status updates.
type AceAccountTokenUpdate struct {
	CredentialsEncrypted string
	TokenExpiresAt       *time.Time
	Tier                 *string
	PlanID               *string
	Status               *string
	StatusMessage        *string
	RefreshFailureCount  *int
}

// AceAccountBillingSnapshot summarizes one account's billing state.
type AceAccountBillingSnapshot struct {
	Tier           string
	Billing        *AceAccountBilling
	BillingError   string
	CooldownUntil  *time.Time
	CooldownReason string
}

// AceAccountBillingBatchResult holds per-account billing snapshots and errors.
type AceAccountBillingBatchResult struct {
	Items  map[uuid.UUID]*AceAccountBillingSnapshot
	Errors map[uuid.UUID]string
}

// AceAccountModelProbeResult returns live upstream model info without saving.
type AceAccountModelProbeResult struct {
	Name   string
	Tier   string
	Models []AceAccountModel
}

// AceSessionResult is returned by AceUpstreamClient.RefreshSession.
type AceSessionResult struct {
	AccessToken  string
	RefreshToken string // Rotated ace_rt returned by Set-Cookie (empty if unchanged)
	ExpiresAt    time.Time
	UserID       string
	Name         string
	Email        string
	Tier         string
	PlanID       string
}

// AceStatusResult is returned by AceUpstreamClient.GetStatus (/api/status).
type AceStatusResult struct {
	UserID  string
	Name    string
	Email   string
	Tier    string
	PlanID  string
	Billing AceAccountBilling
	Models  []AceAccountModel
}

// AceReferencePayload represents one reference item passed to /api/custom,
// /api/idea, or /api/lyrics.
type AceReferencePayload struct {
	Name      string `json:"name,omitempty"`
	Ref       string `json:"ref,omitempty"`
	LibID     string `json:"libId,omitempty"`
	StemID    string `json:"stemId,omitempty"`
	StemOf    string `json:"stemOf,omitempty"`
	ContextID string `json:"contextId,omitempty"`
	SongSlug  string `json:"songSlug,omitempty"`
}

// AceMediaPayload represents one visual media attachment passed to /api/idea.
type AceMediaPayload struct {
	Kind string `json:"kind"`           // "file" or "link"
	ID   string `json:"id,omitempty"`   // when kind == "file"
	Name string `json:"name,omitempty"` // when kind == "file"
	URL  string `json:"url,omitempty"`  // when kind == "link"
}

// AceCreateAudioInput is the upstream request payload for /api/idea or /api/custom.
type AceCreateAudioInput struct {
	Description    string                `json:"description,omitempty"`
	Style          string                `json:"style,omitempty"`
	Lyrics         string                `json:"lyrics,omitempty"`
	Title          string                `json:"title,omitempty"`
	Model          string                `json:"model,omitempty"`
	Instrumental   bool                  `json:"instrumental,omitempty"`
	Duration       *int32                `json:"duration,omitempty"`
	StyleInfluence *int32                `json:"style_influence,omitempty"`
	AudioInfluence *int32                `json:"audio_influence,omitempty"`
	BPM            *int32                `json:"bpm,omitempty"`
	Key            string                `json:"key,omitempty"`
	TimeSignature  string                `json:"time_signature,omitempty"`
	NegativeStyle  string                `json:"negative_style,omitempty"`
	Think          *bool                 `json:"think,omitempty"`
	Mode           string                `json:"mode,omitempty"`        // "song", "cover", "mashup"
	LyricsMode     string                `json:"lyrics_mode,omitempty"` // "own", "mashup"
	References     []AceReferencePayload `json:"references,omitempty"`
	Media          []AceMediaPayload     `json:"media,omitempty"`
	StepRefURL     string                `json:"step_ref_url,omitempty"`
	StepRefSong    string                `json:"step_ref_song,omitempty"`
	StepRefSongOf  string                `json:"step_ref_song_of,omitempty"`
}

// AceUpstreamStemTrack represents one track inside song.stems[mode].tracks.
type AceUpstreamStemTrack struct {
	ID         string
	Type       string
	LocalAudio string
	Duration   *float64
	Empty      bool
}

// AceUpstreamStemGroup represents song.stems[mode] ("0" or "2").
type AceUpstreamStemGroup struct {
	Status string // "running", "done", "failed"
	Error  string
	Tracks []AceUpstreamStemTrack
}

// AceUpstreamSong represents a song object returned by acemusic.ai.
type AceUpstreamSong struct {
	TaskID      string
	Capability  string // "music_generate" or "music_transcribe"
	Status      string // planning, scoring, queued, running, succeeded, failed
	CoverStatus string
	ScoreStatus string // "", "pending", "failed", "done"
	HasScore    bool
	ABC         string
	Model       string
	Title       string
	Style       string
	Lyrics      string
	Description string
	Duration    *float64
	LocalAudio  string // e.g. /data/so_xxx.mp3
	LocalCover  string // e.g. /data/so_xxx-cover.jpg?...
	Slug        string
	CreatedAt   int64
	Error       string
	Stems       map[string]AceUpstreamStemGroup
}

// AceUploadResult is returned by upstream upload endpoints.
type AceUploadResult struct {
	ID         string
	Ext        string
	TaskID     string
	URL        string
	LocalAudio string
	Seconds    *float64
}

// AceContextResult is returned by GET /api/contexts?id={id}.
type AceContextResult struct {
	ID     string
	Status string // "pending", "succeeded", "failed"
	Title  string
	Lyrics string
	ABC    string
	Error  string
}

// AceMelodyResult is returned by GET /api/melody?id={id}.
type AceMelodyResult struct {
	BPM       *float64
	Seconds   *float64
	Offset    *float64
	ScoreJSON string
}

// AceDownloadFileResult is returned by POST/GET /api/songs/{id}/download.
type AceDownloadFileResult struct {
	Ready bool
	URL   string
}

// AceLyricsInput is the upstream request payload for POST /api/lyrics.
type AceLyricsInput struct {
	Request   string
	Style     string
	Lyrics    string
	Title     string
	Model     string
	Reference *AceReferencePayload
	History   []string
}

// AceLyricsResult is returned by POST /api/lyrics after consuming its NDJSON stream.
type AceLyricsResult struct {
	Lyrics string
	Title  string
}

// AceStyleTagsResult is returned by POST /api/style-tags.
type AceStyleTagsResult struct {
	Tags    []string
	Starter int32
}

// AceFileParts represents the response from GET /api/songs/{id}/file?kind=wav&as=parts.
type AceFileParts struct {
	AudioURL string
	CoverURL string
	From     string // "flac" or "mp3" or ""
	Kind     string // "wav" or "mp3"
}

// AceUpstreamClient talks to https://acemusic.ai (implemented in data).
type AceUpstreamClient interface {
	// RefreshSession sends Cookie: ace_rt=<refreshToken> to /api/me and extracts
	// the newly issued ace_at JWT and rotated ace_rt from Set-Cookie headers.
	RefreshSession(ctx context.Context, proxyChain ProxyChain, refreshToken string) (*AceSessionResult, error)
	// GetStatus fetches /api/status using ace_at (with optional ace_rt fallback).
	GetStatus(ctx context.Context, proxyChain ProxyChain, accessToken string) (*AceStatusResult, error)
	// CreateAudio calls POST /api/idea (Simple) or POST /api/custom (Custom).
	CreateAudio(ctx context.Context, proxyChain ProxyChain, accessToken string, in AceCreateAudioInput) ([]AceUpstreamSong, error)
	// GetSong fetches GET /api/songs/{clipID}.
	GetSong(ctx context.Context, proxyChain ProxyChain, accessToken, clipID string) (*AceUpstreamSong, error)
	// GetFileParts fetches GET /api/songs/{clipID}/file?kind=<kind>&as=parts.
	GetFileParts(ctx context.Context, proxyChain ProxyChain, accessToken, clipID, kind string) (*AceFileParts, error)
	// FetchMedia downloads audio/cover/midi from acemusic.ai (/data/...) or Cloudflare R2.
	FetchMedia(ctx context.Context, proxyChain ProxyChain, accessToken, rawURL string) ([]byte, string, error)
	// UpsampleStyle calls POST /api/style.
	UpsampleStyle(ctx context.Context, proxyChain ProxyChain, accessToken, style, model, lyrics string) (string, error)
	// UploadCheck calls POST /api/upload-check to verify audio upload duration quota.
	UploadCheck(ctx context.Context, proxyChain ProxyChain, accessToken string, seconds, longest float64) error
	// UploadAudio performs two-stage R2 upload to /api/upload-raw then /api/import-raw.
	UploadAudio(ctx context.Context, proxyChain ProxyChain, accessToken, filename, contentType, title string, data []byte) (*AceUploadResult, error)
	// UploadSheet performs two-stage R2 upload to /api/import-sheet.
	UploadSheet(ctx context.Context, proxyChain ProxyChain, accessToken, filename string, data []byte) (*AceUploadResult, error)
	// UploadMedia performs two-stage R2 upload to /api/upload-media.
	UploadMedia(ctx context.Context, proxyChain ProxyChain, accessToken, filename, contentType string, data []byte) (*AceUploadResult, error)
	// UploadStepRefAudio performs two-stage R2 upload to /api/step/ref-audio.
	UploadStepRefAudio(ctx context.Context, proxyChain ProxyChain, accessToken, filename, contentType string, data []byte) (*AceUploadResult, error)
	// GetContext polls GET /api/contexts?id={contextID}.
	GetContext(ctx context.Context, proxyChain ProxyChain, accessToken, contextID string) (*AceContextResult, error)
	// StartStems calls POST /api/songs/{clipID}/stems with {"mode": mode}.
	StartStems(ctx context.Context, proxyChain ProxyChain, accessToken, clipID, mode string) (map[string]AceUpstreamStemGroup, error)
	// StartTranscribe calls POST /api/songs/{clipID}/transcribe.
	StartTranscribe(ctx context.Context, proxyChain ProxyChain, accessToken, clipID string) (*AceUpstreamSong, error)
	// GetScore calls GET /api/songs/{clipID}/score.
	GetScore(ctx context.Context, proxyChain ProxyChain, accessToken, clipID string) (string, error)
	// GetMelody calls GET /api/melody?id={clipID}.
	GetMelody(ctx context.Context, proxyChain ProxyChain, accessToken, clipID string) (*AceMelodyResult, error)
	// GetMusicXML downloads GET /api/score.musicxml?id={clipID}.
	GetMusicXML(ctx context.Context, proxyChain ProxyChain, accessToken, clipID string) ([]byte, error)
	// RequestSongDownload initiates (POST) or polls (GET) /api/songs/{clipID}/download for kind ("full").
	RequestSongDownload(ctx context.Context, proxyChain ProxyChain, accessToken, clipID, kind string, poll bool) (*AceDownloadFileResult, error)
	// GenerateLyrics calls POST /api/lyrics and consumes the NDJSON stream to completion.
	GenerateLyrics(ctx context.Context, proxyChain ProxyChain, accessToken string, in AceLyricsInput) (*AceLyricsResult, error)
	// SuggestStyleTags calls POST /api/style-tags.
	SuggestStyleTags(ctx context.Context, proxyChain ProxyChain, accessToken, style string, row []string) (*AceStyleTagsResult, error)
}

// AceAccountRepo persists ACE Music accounts in Postgres.
type AceAccountRepo interface {
	List(ctx context.Context) ([]*AceAccount, error)
	Get(ctx context.Context, id uuid.UUID) (*AceAccount, error)
	Create(ctx context.Context, a *AceAccount) (*AceAccount, error)
	Update(ctx context.Context, id uuid.UUID, in AceAccountUpdateInput) (*AceAccount, error)
	UpdateToken(ctx context.Context, id uuid.UUID, upd AceAccountTokenUpdate) (*AceAccount, error)
	SetStatus(ctx context.Context, ids []uuid.UUID, status, statusMessage string) (int, error)
	SetCooldown(ctx context.Context, id uuid.UUID, until *time.Time, reason string) error
	ClearCooldown(ctx context.Context, ids []uuid.UUID) (int, error)
	Reorder(ctx context.Context, ids []uuid.UUID) error
	RecordUsage(ctx context.Context, id uuid.UUID, success bool, at time.Time) error
	ResetCounters(ctx context.Context, ids []uuid.UUID, resetSuccess, resetFailure bool) (int, error)
	Delete(ctx context.Context, ids []uuid.UUID) (int, error)
}

// AceAccountStateRepo stores transient per-account state in Redis (cluster-safe).
type AceAccountStateRepo interface {
	GetAccessToken(ctx context.Context, accountID uuid.UUID) (jwt string, expiresAt time.Time, err error)
	SetAccessToken(ctx context.Context, accountID uuid.UUID, jwt string, expiresAt time.Time, ttl time.Duration) error
	DeleteAccessToken(ctx context.Context, accountID uuid.UUID) error
	GetBillingCache(ctx context.Context, accountID uuid.UUID) (*AceAccountCachedBilling, error)
	GetBillingCaches(ctx context.Context, accountIDs []uuid.UUID) (map[uuid.UUID]*AceAccountCachedBilling, error)
	SetBillingCache(ctx context.Context, accountID uuid.UUID, b *AceAccountCachedBilling, ttl time.Duration) error
	DeleteBillingCache(ctx context.Context, accountID uuid.UUID) error
	AcquireRefreshLock(ctx context.Context, accountID uuid.UUID, token string, ttl time.Duration) (bool, error)
	ReleaseRefreshLock(ctx context.Context, accountID uuid.UUID, token string) error
}

// AceAccountUsecase manages the upstream ACE Music account pool.
type AceAccountUsecase struct {
	repo    AceAccountRepo
	state   AceAccountStateRepo
	client  AceUpstreamClient
	proxies *SunoProxyUsecase
	box     *secure.Box

	refreshGroup singleflight.Group
}

// NewAceAccountUsecase creates an AceAccountUsecase.
func NewAceAccountUsecase(
	repo AceAccountRepo,
	state AceAccountStateRepo,
	client AceUpstreamClient,
	proxies *SunoProxyUsecase,
	authCfg *conf.Auth,
) (*AceAccountUsecase, error) {
	box, err := secure.NewBox(authCfg.GetSecretKey(), aceCredBoxPurpose)
	if err != nil {
		return nil, err
	}
	return &AceAccountUsecase{
		repo:    repo,
		state:   state,
		client:  client,
		proxies: proxies,
		box:     box,
	}, nil
}

func (uc *AceAccountUsecase) List(ctx context.Context) ([]*AceAccount, error) {
	if _, err := Require(ctx, PermAccountRead); err != nil {
		return nil, err
	}
	accounts, err := uc.repo.List(ctx)
	if err != nil {
		return nil, err
	}
	uc.hydrateBillingCache(ctx, accounts)
	return accounts, nil
}

func (uc *AceAccountUsecase) hydrateBillingCache(ctx context.Context, accounts []*AceAccount) {
	if uc.state == nil || len(accounts) == 0 {
		return
	}
	ids := make([]uuid.UUID, len(accounts))
	for i, a := range accounts {
		ids[i] = a.ID
	}
	caches, err := uc.state.GetBillingCaches(ctx, ids)
	if err != nil {
		return
	}
	for _, a := range accounts {
		if c, ok := caches[a.ID]; ok && c != nil {
			a.Billing = c.Billing
			a.BillingError = c.Error
			if c.Tier != "" {
				a.Tier = c.Tier
			}
		}
	}
}

func (uc *AceAccountUsecase) Import(ctx context.Context, in AceAccountImportInput) (*AceAccount, error) {
	if _, err := Require(ctx, PermAccountCreate); err != nil {
		return nil, err
	}
	return uc.importOne(ctx, in)
}

func (uc *AceAccountUsecase) BatchImport(ctx context.Context, creds []AceCredentialsInput, groupID *uuid.UUID, weight int, proxyID *uuid.UUID, models []AceAccountModel, modelMapping map[string]string) (imported, failed int, errs []string, err error) {
	if _, err := Require(ctx, PermAccountCreate); err != nil {
		return 0, 0, nil, err
	}
	if len(creds) == 0 {
		return 0, 0, nil, Invalid("accounts must not be empty")
	}
	for i, c := range creds {
		_, ierr := uc.importOne(ctx, AceAccountImportInput{
			Credentials:  c,
			GroupID:      groupID,
			Weight:       weight,
			ProxyID:      proxyID,
			Models:       models,
			ModelMapping: modelMapping,
		})
		if ierr != nil {
			failed++
			errs = append(errs, fmt.Sprintf("#%d: %v", i+1, ierr))
			continue
		}
		imported++
	}
	return imported, failed, errs, nil
}

func (uc *AceAccountUsecase) importOne(ctx context.Context, in AceAccountImportInput) (*AceAccount, error) {
	rt := strings.TrimSpace(in.Credentials.RefreshToken)
	if rt == "" {
		return nil, ErrAceInvalidCredentials
	}
	normalizedMapping, err := ValidateAndNormalizeModelMapping(in.ModelMapping)
	if err != nil {
		return nil, err
	}
	proxyURL, err := uc.resolveProxy(ctx, in.ProxyID)
	if err != nil {
		return nil, err
	}

	// Validate and rotate ace_rt via /api/me to obtain a fresh 2h ace_at and rotated 30d ace_rt.
	sess, err := uc.client.RefreshSession(ctx, proxyURL, rt)
	if err != nil {
		return nil, classifyAceImportError(err)
	}
	finalRT := rt
	if strings.TrimSpace(sess.RefreshToken) != "" {
		finalRT = strings.TrimSpace(sess.RefreshToken)
	}

	// Fetch live status, credits, and models.
	statusRes, serr := uc.client.GetStatus(ctx, proxyURL, sess.AccessToken)
	tier := normalizeAceTier(sess.Tier)
	planID := sess.PlanID
	name := defaultAceAccountName(sess.Email, sess.Name, sess.UserID)
	var billing *AceAccountBilling
	models := sanitizeAceAccountModels(in.Models)
	if serr == nil && statusRes != nil {
		if statusRes.Tier != "" {
			tier = normalizeAceTier(statusRes.Tier)
		}
		if statusRes.PlanID != "" {
			planID = statusRes.PlanID
		}
		if name == "" || strings.HasPrefix(name, "ace-") {
			if n := defaultAceAccountName(statusRes.Email, statusRes.Name, statusRes.UserID); n != "" {
				name = n
			}
		}
		b := statusRes.Billing
		billing = &b
		if len(models) == 0 && len(statusRes.Models) > 0 {
			models = statusRes.Models
		}
	}

	sealed, err := uc.sealCredentials(AceAccountCredentials{
		RefreshToken: finalRT,
		UserID:       sess.UserID,
		Email:        sess.Email,
	})
	if err != nil {
		return nil, err
	}
	weight := in.Weight
	if weight < 1 {
		weight = 1
	}
	exp := sess.ExpiresAt.UTC()
	created, err := uc.repo.Create(ctx, &AceAccount{
		Name:                 name,
		Note:                 strings.TrimSpace(in.Note),
		Status:               AceAccountStatusActive,
		Tier:                 tier,
		PlanID:               planID,
		CredentialsEncrypted: sealed,
		TokenExpiresAt:       &exp,
		Priority:             0,
		Weight:               weight,
		GroupID:              in.GroupID,
		ProxyID:              in.ProxyID,
		Models:               models,
		ModelMapping:         normalizedMapping,
	})
	if err != nil {
		return nil, err
	}

	// Cache fresh ace_at JWT and billing snapshot in Redis.
	uc.cacheAccessToken(ctx, created.ID, sess.AccessToken, exp)
	if billing != nil && uc.state != nil {
		_ = uc.state.SetBillingCache(ctx, created.ID, &AceAccountCachedBilling{
			Tier:    tier,
			Billing: billing,
		}, aceBillingCacheTTL)
		created.Billing = billing
	}
	return created, nil
}

func (uc *AceAccountUsecase) ReimportToken(ctx context.Context, id uuid.UUID, creds AceCredentialsInput) (*AceAccount, error) {
	if _, err := Require(ctx, PermAccountUpdate); err != nil {
		return nil, err
	}
	rt := strings.TrimSpace(creds.RefreshToken)
	if rt == "" {
		return nil, ErrAceInvalidCredentials
	}
	acc, err := uc.repo.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	proxyURL, err := uc.resolveProxy(ctx, acc.ProxyID)
	if err != nil {
		return nil, err
	}
	sess, err := uc.client.RefreshSession(ctx, proxyURL, rt)
	if err != nil {
		return nil, classifyAceImportError(err)
	}
	finalRT := rt
	if strings.TrimSpace(sess.RefreshToken) != "" {
		finalRT = strings.TrimSpace(sess.RefreshToken)
	}
	sealed, err := uc.sealCredentials(AceAccountCredentials{
		RefreshToken: finalRT,
		UserID:       sess.UserID,
		Email:        sess.Email,
	})
	if err != nil {
		return nil, err
	}
	exp := sess.ExpiresAt.UTC()
	active := AceAccountStatusActive
	empty := ""
	zero := 0
	tier := normalizeAceTier(sess.Tier)
	updated, err := uc.repo.UpdateToken(ctx, id, AceAccountTokenUpdate{
		CredentialsEncrypted: sealed,
		TokenExpiresAt:       &exp,
		Tier:                 &tier,
		PlanID:               &sess.PlanID,
		Status:               &active,
		StatusMessage:        &empty,
		RefreshFailureCount:  &zero,
	})
	if err != nil {
		return nil, err
	}
	uc.cacheAccessToken(ctx, id, sess.AccessToken, exp)
	_, _ = uc.repo.ClearCooldown(ctx, []uuid.UUID{id})
	if uc.state != nil {
		_ = uc.state.DeleteBillingCache(ctx, id)
	}
	return updated, nil
}

func (uc *AceAccountUsecase) Update(ctx context.Context, id uuid.UUID, in AceAccountUpdateInput) (*AceAccount, error) {
	if _, err := Require(ctx, PermAccountUpdate); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, Invalid("name is required")
	}
	if len(name) > 100 {
		return nil, Invalid("name is too long")
	}
	weight := in.Weight
	if weight < 1 {
		weight = 1
	}
	mapping, err := ValidateAndNormalizeModelMapping(in.ModelMapping)
	if err != nil {
		return nil, err
	}
	updated, err := uc.repo.Update(ctx, id, AceAccountUpdateInput{
		Name:         name,
		Note:         strings.TrimSpace(in.Note),
		Priority:     in.Priority,
		Weight:       weight,
		GroupID:      in.GroupID,
		ProxyID:      in.ProxyID,
		Models:       sanitizeAceAccountModels(in.Models),
		ModelMapping: mapping,
	})
	if err != nil {
		return nil, err
	}
	uc.hydrateBillingCache(ctx, []*AceAccount{updated})
	return updated, nil
}

func (uc *AceAccountUsecase) Reorder(ctx context.Context, ids []uuid.UUID) error {
	if _, err := Require(ctx, PermAccountUpdate); err != nil {
		return err
	}
	if len(ids) == 0 {
		return Invalid("ids must not be empty")
	}
	return uc.repo.Reorder(ctx, ids)
}

func (uc *AceAccountUsecase) RunAction(ctx context.Context, action string, ids []uuid.UUID) (succeeded, failed int, errs []string, err error) {
	if len(ids) == 0 {
		return 0, 0, nil, Invalid("ids must not be empty")
	}
	perm := PermAccountUpdate
	if action == "delete" {
		perm = PermAccountDelete
	}
	if _, err := Require(ctx, perm); err != nil {
		return 0, 0, nil, err
	}
	switch action {
	case "enable":
		n, err := uc.repo.SetStatus(ctx, ids, AceAccountStatusActive, "")
		return n, len(ids) - n, nil, err
	case "disable":
		n, err := uc.repo.SetStatus(ctx, ids, AceAccountStatusDisabled, "")
		return n, len(ids) - n, nil, err
	case "clearCooldown":
		n, err := uc.repo.ClearCooldown(ctx, ids)
		return n, len(ids) - n, nil, err
	case "resetSuccess":
		n, err := uc.repo.ResetCounters(ctx, ids, true, false)
		return n, len(ids) - n, nil, err
	case "resetFailures":
		n, err := uc.repo.ResetCounters(ctx, ids, false, true)
		return n, len(ids) - n, nil, err
	case "delete":
		n, err := uc.repo.Delete(ctx, ids)
		if err == nil && uc.state != nil {
			for _, id := range ids {
				_ = uc.state.DeleteAccessToken(ctx, id)
				_ = uc.state.DeleteBillingCache(ctx, id)
			}
		}
		return n, len(ids) - n, nil, err
	case "refreshToken":
		for _, id := range ids {
			if _, _, rerr := uc.ForceRefreshAccessToken(ctx, id); rerr != nil {
				failed++
				errs = append(errs, fmt.Sprintf("%s: %v", id.String(), rerr))
			} else {
				succeeded++
			}
		}
		return succeeded, failed, errs, nil
	case "refreshBilling":
		for _, id := range ids {
			if _, rerr := uc.RefreshAccountBilling(ctx, id); rerr != nil {
				failed++
				errs = append(errs, fmt.Sprintf("%s: %v", id.String(), rerr))
			} else {
				succeeded++
			}
		}
		return succeeded, failed, errs, nil
	default:
		return 0, 0, nil, Invalid("unknown action")
	}
}

func (uc *AceAccountUsecase) RefreshBilling(ctx context.Context, id uuid.UUID) (*AceAccount, error) {
	if _, err := Require(ctx, PermAccountRead); err != nil {
		return nil, err
	}
	return uc.RefreshAccountBilling(ctx, id)
}

// RefreshAccountBilling refreshes one account's live status and credits without RBAC checks (internal/worker use).
func (uc *AceAccountUsecase) RefreshAccountBilling(ctx context.Context, id uuid.UUID) (*AceAccount, error) {
	tok, acc, err := uc.AccessToken(ctx, id)
	if err != nil {
		return nil, err
	}
	proxyURL, err := uc.resolveProxy(ctx, acc.ProxyID)
	if err != nil {
		return nil, err
	}
	res, err := uc.client.GetStatus(ctx, proxyURL, tok)
	if err != nil {
		var uerr *AceUpstreamError
		if errors.As(err, &uerr) && uerr.StatusCode == 401 {
			tok, acc, err = uc.ForceRefreshAccessToken(ctx, id)
			if err != nil {
				return nil, err
			}
			res, err = uc.client.GetStatus(ctx, proxyURL, tok)
		}
	}
	if err != nil {
		if uc.state != nil {
			_ = uc.state.SetBillingCache(ctx, id, &AceAccountCachedBilling{
				Tier:  acc.Tier,
				Error: err.Error(),
			}, aceBillingErrorCacheTTL)
		}
		return nil, ErrAceUpstreamFailed.WithCause(err)
	}
	tier := normalizeAceTier(res.Tier)
	b := res.Billing
	if tier != "" && (tier != acc.Tier || res.PlanID != acc.PlanID) {
		if updated, uerr := uc.repo.UpdateToken(ctx, id, AceAccountTokenUpdate{
			Tier:   &tier,
			PlanID: &res.PlanID,
		}); uerr == nil {
			acc = updated
		}
	}
	if uc.state != nil {
		_ = uc.state.SetBillingCache(ctx, id, &AceAccountCachedBilling{
			Tier:    tier,
			Billing: &b,
		}, aceBillingCacheTTL)
	}
	acc.Tier = tier
	acc.Billing = &b
	acc.BillingError = ""
	return acc, nil
}

func (uc *AceAccountUsecase) BatchGetBilling(ctx context.Context, ids []uuid.UUID, force bool) (*AceAccountBillingBatchResult, error) {
	if _, err := Require(ctx, PermAccountRead); err != nil {
		return nil, err
	}
	if len(ids) > aceBillingBatchMaxIDs {
		ids = ids[:aceBillingBatchMaxIDs]
	}
	res := &AceAccountBillingBatchResult{
		Items:  make(map[uuid.UUID]*AceAccountBillingSnapshot, len(ids)),
		Errors: make(map[uuid.UUID]string),
	}
	if len(ids) == 0 {
		return res, nil
	}

	var toFetch []uuid.UUID
	if !force && uc.state != nil {
		cached, _ := uc.state.GetBillingCaches(ctx, ids)
		for _, id := range ids {
			if c, ok := cached[id]; ok && c != nil {
				res.Items[id] = &AceAccountBillingSnapshot{
					Tier:         c.Tier,
					Billing:      c.Billing,
					BillingError: c.Error,
				}
			} else {
				toFetch = append(toFetch, id)
			}
		}
	} else {
		toFetch = ids
	}

	if len(toFetch) == 0 {
		return res, nil
	}

	bctx, cancel := context.WithTimeout(ctx, aceBillingRefreshBudget)
	defer cancel()
	var mu sync.Mutex
	g, gctx := errgroup.WithContext(bctx)
	g.SetLimit(aceBillingBatchLimit)
	for _, id := range toFetch {
		g.Go(func() error {
			acc, err := uc.RefreshAccountBilling(gctx, id)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				res.Errors[id] = err.Error()
				return nil
			}
			res.Items[id] = &AceAccountBillingSnapshot{
				Tier:           acc.Tier,
				Billing:        acc.Billing,
				BillingError:   acc.BillingError,
				CooldownUntil:  acc.CooldownUntil,
				CooldownReason: acc.CooldownReason,
			}
			return nil
		})
	}
	_ = g.Wait()
	return res, nil
}

func (uc *AceAccountUsecase) ProbeModels(ctx context.Context, creds AceCredentialsInput, proxyID *uuid.UUID) (*AceAccountModelProbeResult, error) {
	if _, err := Require(ctx, PermAccountCreate); err != nil {
		return nil, err
	}
	rt := strings.TrimSpace(creds.RefreshToken)
	if rt == "" {
		return nil, ErrAceInvalidCredentials
	}
	proxyURL, err := uc.resolveProxy(ctx, proxyID)
	if err != nil {
		return nil, err
	}
	// If the caller supplied a live ace_at, probe /api/status directly without rotating ace_rt.
	tok := strings.TrimSpace(creds.AccessToken)
	var name, tier string
	if tok == "" {
		sess, err := uc.client.RefreshSession(ctx, proxyURL, rt)
		if err != nil {
			return nil, classifyAceImportError(err)
		}
		tok = sess.AccessToken
		name = defaultAceAccountName(sess.Email, sess.Name, sess.UserID)
		tier = normalizeAceTier(sess.Tier)
	}
	st, err := uc.client.GetStatus(ctx, proxyURL, tok)
	if err != nil {
		return nil, classifyAceImportError(err)
	}
	if n := defaultAceAccountName(st.Email, st.Name, st.UserID); n != "" {
		name = n
	}
	if st.Tier != "" {
		tier = normalizeAceTier(st.Tier)
	}
	return &AceAccountModelProbeResult{
		Name:   name,
		Tier:   tier,
		Models: st.Models,
	}, nil
}

func (uc *AceAccountUsecase) FetchModels(ctx context.Context, id uuid.UUID) (string, []AceAccountModel, error) {
	if _, err := Require(ctx, PermAccountRead); err != nil {
		return "", nil, err
	}
	tok, acc, err := uc.AccessToken(ctx, id)
	if err != nil {
		return "", nil, err
	}
	proxyURL, err := uc.resolveProxy(ctx, acc.ProxyID)
	if err != nil {
		return "", nil, err
	}
	st, err := uc.client.GetStatus(ctx, proxyURL, tok)
	if err != nil {
		return "", nil, ErrAceUpstreamFailed.WithCause(err)
	}
	return normalizeAceTier(st.Tier), st.Models, nil
}

// AccessToken returns a valid ace_at JWT for account id, serving from Redis
// cache when fresh and refreshing (with distributed lock + ace_rt rotation
// persistence) when missing or close to expiry.
func (uc *AceAccountUsecase) AccessToken(ctx context.Context, id uuid.UUID) (string, *AceAccount, error) {
	acc, err := uc.repo.Get(ctx, id)
	if err != nil {
		return "", nil, err
	}
	if uc.state != nil {
		if tok, exp, gerr := uc.state.GetAccessToken(ctx, id); gerr == nil && tok != "" && exp.After(time.Now().UTC().Add(aceAccessSafetyWin)) {
			return tok, acc, nil
		}
	}
	return uc.refreshWithLock(ctx, id, false)
}

// ForceRefreshAccessToken bypasses the cached ace_at and rotates via ace_rt.
func (uc *AceAccountUsecase) ForceRefreshAccessToken(ctx context.Context, id uuid.UUID) (string, *AceAccount, error) {
	return uc.refreshWithLock(ctx, id, true)
}

type aceRefreshResult struct {
	token string
	acc   *AceAccount
}

func (uc *AceAccountUsecase) refreshWithLock(ctx context.Context, id uuid.UUID, force bool) (string, *AceAccount, error) {
	key := id.String()
	if force {
		key += ":force"
	}
	val, err, _ := uc.refreshGroup.Do(key, func() (any, error) {
		tok, acc, rerr := uc.refreshDistributed(ctx, id, force)
		if rerr != nil {
			return nil, rerr
		}
		return aceRefreshResult{token: tok, acc: acc}, nil
	})
	if err != nil {
		return "", nil, err
	}
	res := val.(aceRefreshResult)
	return res.token, res.acc, nil
}

func (uc *AceAccountUsecase) refreshDistributed(ctx context.Context, id uuid.UUID, force bool) (string, *AceAccount, error) {
	lockToken := uuid.NewString()
	acquired := false
	if uc.state != nil {
		deadline := time.Now().Add(aceRefreshLockWait)
		for {
			ok, err := uc.state.AcquireRefreshLock(ctx, id, lockToken, aceRefreshLockTTL)
			if err != nil {
				return "", nil, err
			}
			if ok {
				acquired = true
				break
			}
			if !force {
				if tok, exp, gerr := uc.state.GetAccessToken(ctx, id); gerr == nil && tok != "" && exp.After(time.Now().UTC().Add(aceAccessSafetyWin)) {
					acc, aerr := uc.repo.Get(ctx, id)
					if aerr != nil {
						return "", nil, aerr
					}
					return tok, acc, nil
				}
			}
			if time.Now().After(deadline) {
				return "", nil, ErrAceRefreshLockTimeout
			}
			select {
			case <-ctx.Done():
				return "", nil, ctx.Err()
			case <-time.After(aceRefreshLockStep):
			}
		}
		defer func() {
			if acquired {
				_ = uc.state.ReleaseRefreshLock(context.Background(), id, lockToken)
			}
		}()
	}

	// Re-check cache after acquiring lock in case another replica just refreshed.
	if !force && uc.state != nil {
		if tok, exp, gerr := uc.state.GetAccessToken(ctx, id); gerr == nil && tok != "" && exp.After(time.Now().UTC().Add(aceAccessSafetyWin)) {
			acc, aerr := uc.repo.Get(ctx, id)
			if aerr != nil {
				return "", nil, aerr
			}
			return tok, acc, nil
		}
	}

	acc, err := uc.repo.Get(ctx, id)
	if err != nil {
		return "", nil, err
	}
	creds, err := uc.unsealCredentials(acc.CredentialsEncrypted)
	if err != nil {
		return "", nil, err
	}
	proxyURL, err := uc.resolveProxy(ctx, acc.ProxyID)
	if err != nil {
		return "", nil, err
	}

	sess, err := uc.client.RefreshSession(ctx, proxyURL, creds.RefreshToken)
	if err != nil {
		var uerr *AceUpstreamError
		if errors.As(err, &uerr) && uerr.Revoked {
			errStatus := AceAccountStatusError
			msg := uerr.Message
			if msg == "" {
				msg = "session revoked"
			}
			fails := acc.RefreshFailureCount + 1
			_, _ = uc.repo.UpdateToken(ctx, id, AceAccountTokenUpdate{
				Status:              &errStatus,
				StatusMessage:       &msg,
				RefreshFailureCount: &fails,
			})
			if uc.state != nil {
				_ = uc.state.DeleteAccessToken(ctx, id)
			}
			return "", nil, ErrAceTokenRevoked.WithCause(err)
		}
		fails := acc.RefreshFailureCount + 1
		_, _ = uc.repo.UpdateToken(ctx, id, AceAccountTokenUpdate{
			RefreshFailureCount: &fails,
		})
		return "", nil, ErrAceTokenRefreshFailed.WithCause(err)
	}

	// Persist rotated ace_rt immediately while holding the distributed refresh lock!
	newCreds := creds
	if rt := strings.TrimSpace(sess.RefreshToken); rt != "" {
		newCreds.RefreshToken = rt
	}
	if sess.UserID != "" {
		newCreds.UserID = sess.UserID
	}
	if sess.Email != "" {
		newCreds.Email = sess.Email
	}
	sealed, err := uc.sealCredentials(newCreds)
	if err != nil {
		return "", nil, err
	}
	exp := sess.ExpiresAt.UTC()
	zero := 0
	tier := normalizeAceTier(sess.Tier)
	upd := AceAccountTokenUpdate{
		CredentialsEncrypted: sealed,
		TokenExpiresAt:       &exp,
		RefreshFailureCount:  &zero,
	}
	if tier != "" {
		upd.Tier = &tier
	}
	if sess.PlanID != "" {
		upd.PlanID = &sess.PlanID
	}
	updated, err := uc.repo.UpdateToken(ctx, id, upd)
	if err != nil {
		log.Error("ace account rotated refresh token failed to persist", "account_id", id, "err", err)
		return "", nil, err
	}
	uc.cacheAccessToken(ctx, id, sess.AccessToken, exp)
	return sess.AccessToken, updated, nil
}

// KeepaliveAccounts periodically rotates active ACE accounts that have not been
// refreshed in aceKeepaliveInterval (7d) so their 30-day rolling ace_rt stays valid.
func (uc *AceAccountUsecase) KeepaliveAccounts(ctx context.Context) (int, error) {
	accounts, err := uc.repo.List(ctx)
	if err != nil {
		return 0, err
	}
	cutoff := time.Now().UTC().Add(-aceKeepaliveInterval)
	refreshed := 0
	for _, acc := range accounts {
		if acc.Status != AceAccountStatusActive {
			continue
		}
		if acc.TokenExpiresAt != nil && acc.TokenExpiresAt.After(cutoff) {
			continue
		}
		if _, _, rerr := uc.ForceRefreshAccessToken(ctx, acc.ID); rerr != nil {
			log.Warn("ace account keepalive refresh failed", "account_id", acc.ID, "name", acc.Name, "err", rerr)
			continue
		}
		refreshed++
	}
	return refreshed, nil
}

func (uc *AceAccountUsecase) cacheAccessToken(ctx context.Context, id uuid.UUID, jwt string, exp time.Time) {
	if uc.state == nil || strings.TrimSpace(jwt) == "" {
		return
	}
	ttl := time.Until(exp)
	if ttl <= 0 {
		ttl = 30 * time.Minute
	}
	_ = uc.state.SetAccessToken(ctx, id, jwt, exp, ttl)
}

func (uc *AceAccountUsecase) sealCredentials(creds AceAccountCredentials) (string, error) {
	raw, err := json.Marshal(creds)
	if err != nil {
		return "", err
	}
	return uc.box.Seal(string(raw)), nil
}

func (uc *AceAccountUsecase) unsealCredentials(ciphertext string) (AceAccountCredentials, error) {
	plain, err := uc.box.Open(ciphertext)
	if err != nil {
		return AceAccountCredentials{}, ErrAceCredentialUnsealFailed.WithCause(err)
	}
	var creds AceAccountCredentials
	if err := json.Unmarshal([]byte(plain), &creds); err != nil || strings.TrimSpace(creds.RefreshToken) == "" {
		return AceAccountCredentials{}, ErrAceInvalidCredentials
	}
	return creds, nil
}

func (uc *AceAccountUsecase) resolveProxy(ctx context.Context, proxyID *uuid.UUID) (ProxyChain, error) {
	if proxyID == nil || uc.proxies == nil {
		return nil, nil
	}
	return uc.proxies.ResolveProxyChain(ctx, proxyID)
}

func normalizeAceTier(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "free":
		return AceTierFree
	case "creator":
		return AceTierCreator
	case "artist":
		return AceTierArtist
	default:
		return AceTierPaid
	}
}

func defaultAceAccountName(email, name, userID string) string {
	if e := strings.TrimSpace(email); e != "" {
		return "ace-" + e
	}
	if n := strings.TrimSpace(name); n != "" {
		return "ace-" + n
	}
	if id := strings.TrimSpace(userID); id != "" {
		return "ace-" + id
	}
	return fmt.Sprintf("ace-%d", time.Now().Unix())
}

func classifyAceImportError(err error) error {
	var uerr *AceUpstreamError
	if errors.As(err, &uerr) {
		if uerr.Revoked || uerr.StatusCode == 400 || uerr.StatusCode == 401 || uerr.StatusCode == 403 {
			return ErrAceInvalidCredentials.WithCause(err)
		}
		return ErrAceUpstreamFailed.WithCause(err)
	}
	return ErrAceUpstreamFailed.WithCause(err)
}

func sanitizeAceAccountModels(in []AceAccountModel) []AceAccountModel {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]AceAccountModel, 0, len(in))
	for _, m := range in {
		id := strings.TrimSpace(m.ID)
		if id == "" {
			continue
		}
		lower := strings.ToLower(id)
		if _, dup := seen[lower]; dup {
			continue
		}
		seen[lower] = struct{}{}
		name := strings.TrimSpace(m.Name)
		if name == "" {
			name = id
		}
		out = append(out, AceAccountModel{
			ID:        id,
			Name:      name,
			Free:      m.Free,
			Reads:     m.Reads,
			Lossy:     m.Lossy,
			IsDefault: m.IsDefault,
		})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ResolveAceAccountModel determines whether acc can serve requestedModel and
// returns the actual upstream model ID to submit to acemusic.ai.
func ResolveAceAccountModel(acc *AceAccount, requestedModel string) (string, bool) {
	req := strings.TrimSpace(requestedModel)
	if req == "" || strings.EqualFold(req, "auto") {
		req = AceDefaultModel
	}
	if acc == nil || (len(acc.Models) == 0 && len(acc.ModelMapping) == 0) {
		return req, true
	}
	if len(acc.ModelMapping) > 0 {
		if target, ok := matchModelMapping(acc.ModelMapping, req); ok {
			return strings.TrimSpace(target), true
		}
	}
	if len(acc.Models) > 0 {
		if slices.ContainsFunc(acc.Models, func(m AceAccountModel) bool {
			return strings.EqualFold(strings.TrimSpace(m.ID), req) || strings.EqualFold(strings.TrimSpace(m.Name), req)
		}) {
			for _, m := range acc.Models {
				if strings.EqualFold(strings.TrimSpace(m.ID), req) || strings.EqualFold(strings.TrimSpace(m.Name), req) {
					return strings.TrimSpace(m.ID), true
				}
			}
		}
		return "", false
	}
	return req, true
}

// ResolveAceReadsModel resolves a model for requests carrying audio/sheet/stem
// references (Cover / Mashup / Idea with references). When readsRequired is
// true and the requested model does not support reading references (e.g.
// default "acemusic-v1" or empty), it automatically selects a `reads: true`
// model (defaulting to "acemusic-v1.1").
func ResolveAceReadsModel(acc *AceAccount, requestedModel string, readsRequired bool) (string, bool) {
	req := strings.TrimSpace(requestedModel)
	if !readsRequired {
		return ResolveAceAccountModel(acc, req)
	}
	// If the caller explicitly chose ace-step, allow it if supported by the account.
	if strings.HasPrefix(strings.ToLower(req), "ace-step") {
		return ResolveAceAccountModel(acc, req)
	}
	if req == "" || strings.EqualFold(req, "auto") || strings.EqualFold(req, AceDefaultModel) {
		if acc != nil && len(acc.Models) > 0 {
			for _, m := range acc.Models {
				if m.Reads && strings.TrimSpace(m.ID) != "" {
					return strings.TrimSpace(m.ID), true
				}
			}
		}
		return ResolveAceAccountModel(acc, AceReadsModel)
	}
	resolved, ok := ResolveAceAccountModel(acc, req)
	if !ok {
		return "", false
	}
	if acc != nil && len(acc.Models) > 0 {
		for _, m := range acc.Models {
			if strings.EqualFold(strings.TrimSpace(m.ID), resolved) {
				if m.Reads {
					return resolved, true
				}
				// Upgrade to a reads-capable model on this account if available.
				for _, rm := range acc.Models {
					if rm.Reads && strings.TrimSpace(rm.ID) != "" {
						return strings.TrimSpace(rm.ID), true
					}
				}
				return "", false
			}
		}
	}
	return resolved, true
}
