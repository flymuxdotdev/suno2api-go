package biz

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	sunov1 "github.com/flymuxdotdev/suno2api-go/api/suno/v1"
	"github.com/flymuxdotdev/suno2api-go/internal/conf"
	"github.com/flymuxdotdev/suno2api-go/internal/pkg/secure"

	kerrors "github.com/go-kratos/kratos/v3/errors"
	"github.com/go-kratos/kratos/v3/log"
	"github.com/google/uuid"
	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/singleflight"
)

const (
	SunoAuthTypeOAuth = "oauth"
	SunoAuthTypeV0    = "v0"

	SunoAccountStatusActive   = "active"
	SunoAccountStatusDisabled = "disabled"
	SunoAccountStatusError    = "error"

	SunoTierFree     = "free"
	SunoTierPro      = "pro"
	SunoTierPremier  = "premier"
	SunoTierPlatinum = "platinum"
	// SunoTierPaid is a subscription the gateway does not know by name yet:
	// a plan Suno added since. It is never taken for free.
	SunoTierPaid = "paid"

	sunoOAuthSafetyWin = 15 * time.Second

	// How often a refresh waiting for the right to it looks again. How long
	// the right lasts, and how long it is waited for, is the tuning's.
	sunoRefreshLockStep      = 250 * time.Millisecond
	sunoBillingCacheTTL      = 30 * time.Minute
	sunoBillingErrorCacheTTL = time.Minute
	sunoBillingBatchMaxIDs   = 100
	sunoBillingBatchLimit    = 6
	sunoBillingRefreshBudget = 20 * time.Second
	sunoCredBoxPurpose       = "suno-account-credentials"

	// DefaultSunoAccountMaxConcurrency is the default per-account active
	// generation concurrency cap assigned to newly imported accounts (0 means
	// unlimited).
	DefaultSunoAccountMaxConcurrency = 5

	// PoolWaitKeyDefault identifies the pool-level waiting queue for requests
	// whose API key is not bound to any account group.
	PoolWaitKeyDefault = "default"
)

// PoolWaitKey returns the Redis pool wait key segment for groupID.
func PoolWaitKey(groupID *uuid.UUID) string {
	if groupID == nil || *groupID == uuid.Nil {
		return PoolWaitKeyDefault
	}
	return groupID.String()
}

// AccountSlotTTL returns the expiry duration for an account's active generation
// slot in Redis, covering captcha + upstream submit + upstream generation poll
// plus a small safety margin.
func AccountSlotTTL(t SunoTuning) time.Duration {
	d := DefaultSunoTuning()
	submit := t.SubmitAttemptTimeout
	if submit <= 0 {
		submit = d.SubmitAttemptTimeout
	}
	poll := t.PollTimeout
	if poll <= 0 {
		poll = d.PollTimeout
	}
	return submit + poll + 2*time.Minute
}

var (
	ErrSunoAccountNotFound = kerrors.NotFound(sunov1.SunoErrorReason_SUNO_ACCOUNT_NOT_FOUND.String(), "Suno account not found")
	// ErrSunoTokenRefreshFailed is a refresh that did not work just now and
	// may work later: Clerk or the network failed.
	ErrSunoTokenRefreshFailed = kerrors.New(502, sunov1.SunoErrorReason_SUNO_TOKEN_REFRESH_FAILED.String(), "Failed to refresh Suno token")
	// ErrSunoTokenRevoked is a refresh Clerk refused for good. A Kratos
	// error is the same as another when code and reason are, so it has a
	// code of its own to tell it from a refresh that merely failed.
	ErrSunoTokenRevoked       = kerrors.New(401, sunov1.SunoErrorReason_SUNO_TOKEN_REFRESH_FAILED.String(), "Suno session is no longer valid")
	ErrSunoUpstreamFailed     = kerrors.New(502, sunov1.SunoErrorReason_SUNO_UPSTREAM_FAILED.String(), "Suno upstream request failed")
	ErrSunoInvalidCredentials = kerrors.BadRequest(sunov1.SunoErrorReason_SUNO_INVALID_CREDENTIALS.String(), "Invalid Suno credentials")
	// ErrSunoCredentialUnsealFailed means this replica's auth.secret_key could
	// not decrypt stored credentials. It uses HTTP 500 so kerrors.Is keeps it
	// distinct from ErrSunoInvalidCredentials (400), preventing a single
	// misconfigured replica from marking shared DB accounts as error.
	ErrSunoCredentialUnsealFailed = kerrors.InternalServer(sunov1.SunoErrorReason_SUNO_INVALID_CREDENTIALS.String(), "Failed to decrypt Suno credentials")
	// ErrSunoRefreshLockTimeout means another replica held the refresh lock
	// past RefreshLockWait; callers should fail over or retry rather than
	// bypassing the lock.
	ErrSunoRefreshLockTimeout  = kerrors.ServiceUnavailable(sunov1.SunoErrorReason_SUNO_TOKEN_REFRESH_FAILED.String(), "Suno token refresh lock wait timed out")
	ErrSunoUnsupportedAuthType = kerrors.BadRequest(sunov1.SunoErrorReason_SUNO_UNSUPPORTED_AUTH_TYPE.String(), "Unsupported Suno auth type")
	ErrSunoAccountConflict     = kerrors.Conflict("CONFLICT", "Suno account changed concurrently; reload and try again")
)

// SunoUpstreamError represents a classified error returned by Suno OAuth or v0 APIs.
type SunoUpstreamError struct {
	StatusCode int
	Code       string
	Message    string
	Revoked    bool
	RetryAfter time.Duration
}

func (e *SunoUpstreamError) Error() string {
	if e.Code != "" && e.Message != "" {
		return fmt.Sprintf("suno upstream (%d %s): %s", e.StatusCode, e.Code, e.Message)
	}
	if e.Message != "" {
		return fmt.Sprintf("suno upstream (%d): %s", e.StatusCode, e.Message)
	}
	return fmt.Sprintf("suno upstream (%d)", e.StatusCode)
}

// SunoAccountCredentials is the plaintext secret payload sealed at rest.
// For oauth accounts, only long-lived Clerk credentials (RefreshToken,
// SessionID, ClerkVersion) are stored in DB; short-lived JWTs live in cache.
// For v0 accounts, APIKey stores the upstream Bearer API key.
type SunoAccountCredentials struct {
	RefreshToken string `json:"refresh_token,omitempty"`
	SessionID    string `json:"session_id,omitempty"`
	ClerkVersion string `json:"clerk_version,omitempty"`
	APIKey       string `json:"api_key,omitempty"`
}

// SunoAccountBillingReplenish describes periodic credit replenishment.
type SunoAccountBillingReplenish struct {
	Credits      int32 `json:"credits"`
	IntervalSecs int32 `json:"interval_secs"`
}

// SunoAccountBilling is cached live usage/billing info from Suno.
type SunoAccountBilling struct {
	PlanID  string `json:"plan_id,omitempty"`
	Credits int32  `json:"credits"`
	// CreditsMissing is true when the upstream billing payload omitted both
	// total_credits_left and credits, so Credits == 0 is unknown rather than
	// an actual zero balance (and must never trigger out_of_credits cooldown).
	CreditsMissing     bool                         `json:"credits_missing,omitempty"`
	MonthlyUsage       int32                        `json:"monthly_usage"`
	MonthlyLimit       int32                        `json:"monthly_limit"`
	VisualCredits      int32                        `json:"visual_credits"`
	DownloadsRemaining int32                        `json:"downloads_remaining"`
	BillingPeriod      string                       `json:"billing_period,omitempty"`
	NextBillingAt      *time.Time                   `json:"next_billing_at,omitempty"`
	IsPastDue          bool                         `json:"is_past_due"`
	Replenish          *SunoAccountBillingReplenish `json:"replenish,omitempty"`
	FetchedAt          time.Time                    `json:"fetched_at"`
}

// SunoAccountModel describes one model allowed on an account.
type SunoAccountModel struct {
	Name        string `json:"name"`
	MV          string `json:"mv"`
	Label       string `json:"label"`
	Description string `json:"description"`
	IsDefault   bool   `json:"is_default"`
}

// SunoAccountCachedBilling bundles billing and last fetch error in Redis.
type SunoAccountCachedBilling struct {
	Tier    string              `json:"tier,omitempty"`
	Billing *SunoAccountBilling `json:"billing,omitempty"`
	Error   string              `json:"error,omitempty"`
}

// SunoAccountHealthBucket is one 10-minute health bucket.
type SunoAccountHealthBucket struct {
	HasData bool
	Rate    float64
}

// SunoAccount is the domain object for an upstream Suno account.
type SunoAccount struct {
	ID                   uuid.UUID
	Name                 string
	Note                 string
	AuthType             string
	BaseURL              string
	Status               string
	StatusMessage        string
	CooldownUntil        *time.Time
	CooldownReason       string
	Tier                 string
	PlanID               string
	CredentialsEncrypted string
	Billing              *SunoAccountBilling
	BillingError         string
	Priority             int
	Weight               int
	MaxConcurrency       int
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
	Health               []SunoAccountHealthBucket
	Models               []SunoAccountModel
	ModelMapping         map[string]string
	TodayTasks           int
	RPM                  int
	ActiveTasks          int
	WaitingTasks         int
}

// SunoAccountListResult bundles the account list with real-time pool-level
// waiting task counts (tasks not yet assigned to any specific account).
type SunoAccountListResult struct {
	Accounts          []*SunoAccount
	PoolWaitingTasks  int
	GroupWaitingTasks map[string]int
}

// SunoCredentialsInput carries credentials submitted by an operator.
type SunoCredentialsInput struct {
	AuthType          string
	OAuthRefreshToken string
	OAuthSessionID    string
	V0BaseURL         string
	V0APIKey          string
}

// SunoAccountImportInput is the input to import a new account.
type SunoAccountImportInput struct {
	Credentials    SunoCredentialsInput
	Name           string
	Note           string
	Priority       *int
	GroupID        *uuid.UUID
	Weight         int
	MaxConcurrency *int
	ProxyID        *uuid.UUID
	Models         []SunoAccountModel
	ModelMapping   map[string]string
}

// SunoAccountUpdateInput edits metadata, scheduling fields, and user-managed
// model restrictions / mappings of an account.
type SunoAccountUpdateInput struct {
	Name                 string
	Note                 string
	Priority             int
	Weight               int
	MaxConcurrency       *int
	GroupID              *uuid.UUID
	ProxyID              *uuid.UUID
	Models               []SunoAccountModel
	ModelMapping         map[string]string
	Tier                 string
	BaseURL              string
	APIKey               string
	CredentialsEncrypted *string
	// ExpectedBaseURL, when set, guards Update so a concurrent base_url change
	// cannot pair a newly verified API key with a different host.
	ExpectedBaseURL *string
}

// SunoV0ConnectivityResult reports the result of probing a /v0 upstream account.
type SunoV0ConnectivityResult struct {
	OK         bool
	StatusCode int
	LatencyMs  int64
	Message    string
}

// SunoV0Client performs lightweight connectivity, API key verification, and
// live /models discovery against a /v0- or OpenAI-compatible upstream gateway
// without touching OAuth/Studio.
type SunoV0Client interface {
	CheckConnectivity(ctx context.Context, proxyChain ProxyChain, baseURL, apiKey string) (*SunoV0ConnectivityResult, error)
	FetchModels(ctx context.Context, proxyChain ProxyChain, baseURL, apiKey string) ([]SunoAccountModel, error)
}

// NormalizeV0BaseURL validates and normalizes an http/https base URL for a v0
// upstream account, stripping trailing slashes and gently stripping a single
// redundant trailing /v0 path segment.
func NormalizeV0BaseURL(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", Invalid("base_url is required")
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", Invalid("base_url must be a valid http or https URL")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", Invalid("base_url scheme must be http or https")
	}
	if strings.TrimSpace(u.Host) == "" {
		return "", Invalid("base_url must include a host")
	}
	if u.User != nil {
		return "", Invalid("base_url must not include embedded credentials")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", Invalid("base_url must not include query parameters or fragments")
	}
	u.Scheme = scheme
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	lowerPath := strings.ToLower(u.Path)
	if lowerPath == "/v0" {
		u.Path = ""
	} else if strings.HasSuffix(lowerPath, "/v0") {
		u.Path = strings.TrimRight(u.Path[:len(u.Path)-3], "/")
	}
	return strings.TrimRight(u.String(), "/"), nil
}

// SunoAccountTokenUpdate persists refreshed or reimported tokens.
type SunoAccountTokenUpdate struct {
	CredentialsEncrypted string
	BaseURL              *string
	ExpectedBaseURL      *string
	TokenExpiresAt       *time.Time
	Tier                 *string
	PlanID               *string
	Status               *string
	StatusMessage        *string
	RefreshFailureCount  *int
}

// SunoAccountBillingSnapshot summarizes one account's billing state returned
// by BatchGetBilling.
type SunoAccountBillingSnapshot struct {
	Tier           string
	Billing        *SunoAccountBilling
	BillingError   string
	CooldownUntil  *time.Time
	CooldownReason string
}

// SunoAccountModelProbeResult returns live upstream model info without mutating
// stored account configuration.
type SunoAccountModelProbeResult struct {
	Name   string
	Tier   string
	Models []SunoAccountModel
}

// SunoAccountBillingBatchResult holds per-account billing snapshots and errors.
type SunoAccountBillingBatchResult struct {
	Items  map[uuid.UUID]*SunoAccountBillingSnapshot
	Errors map[uuid.UUID]string
}

// SunoAccountBatchResult summarizes a batch import or bulk action.
type SunoAccountBatchResult struct {
	Succeeded int
	Failed    int
	Errors    []string
}

// SunoOAuthTokenSet is returned by Clerk's two-step session refresh flow.
type SunoOAuthTokenSet struct {
	AccessToken  string
	SessionID    string
	ExpiresAt    time.Time
	Email        string
	Username     string
	ClerkVersion string
}

// SunoOAuthBilling is returned by Studio's GET /api/billing/info/.
type SunoOAuthBilling struct {
	Tier    string
	Billing SunoAccountBilling
	Models  []SunoAccountModel
}

// SunoAccountRepo persists upstream Suno accounts in Postgres.
//
// `disabled` is the administrator's and only theirs: no method below writes
// it, and the ones automation uses leave a disabled account as it is.
type SunoAccountRepo interface {
	List(ctx context.Context) ([]*SunoAccount, error)
	Get(ctx context.Context, id uuid.UUID) (*SunoAccount, error)
	Create(ctx context.Context, a *SunoAccount) (*SunoAccount, error)
	Update(ctx context.Context, id uuid.UUID, in SunoAccountUpdateInput) (*SunoAccount, error)
	// UpdateTokens writes credentials and status as given. The
	// administrator's re-import and enable; automation uses MarkError and
	// RecoverTokens.
	UpdateTokens(ctx context.Context, id uuid.UUID, upd SunoAccountTokenUpdate) (*SunoAccount, error)
	UpdateProfile(ctx context.Context, id uuid.UUID, tier, planID string) (*SunoAccount, error)
	UpdateModels(ctx context.Context, id uuid.UUID, models []SunoAccountModel) (*SunoAccount, error)
	// SetStatus writes any status. For the administrator's enable and
	// disable.
	SetStatus(ctx context.Context, id uuid.UUID, status, message string) error
	// MarkError sets an active account to error and says whether it did. A
	// disabled account is left alone, and one already in error keeps its
	// first message.
	MarkError(ctx context.Context, id uuid.UUID, message string) (bool, error)
	// SetCooldown leaves the account alone until the given time, unless it
	// is already left alone for longer: a cooldown is extended, never
	// shortened.
	SetCooldown(ctx context.Context, id uuid.UUID, until time.Time, reason string) error
	ClearCooldown(ctx context.Context, id uuid.UUID) error
	// ClearCooldownIfReason clears an active cooldown only when its reason is
	// one of reasons, returning true when a cooldown was actually cleared.
	ClearCooldownIfReason(ctx context.Context, id uuid.UUID, reasons ...string) (bool, error)
	RecordCallResult(ctx context.Context, id uuid.UUID, success bool, at time.Time) error
	ResetSuccess(ctx context.Context, id uuid.UUID) error
	ResetFailures(ctx context.Context, id uuid.UUID) error
	// RecordRefreshFailure counts a failed refresh and, when markError is
	// set, sets an active account to error.
	RecordRefreshFailure(ctx context.Context, id uuid.UUID, markError bool, message string) error
	// RecoverTokens takes back an account that is in error once its session
	// works again, and writes the given update. It guards the write on the
	// account still holding expectedSealed credentials and not being disabled,
	// so concurrent call-result or cooldown updates never cause false
	// supersession while admin re-imports or disables win.
	RecoverTokens(ctx context.Context, id uuid.UUID, upd SunoAccountTokenUpdate, expectedSealed string) (applied bool, account *SunoAccount, err error)
	Reorder(ctx context.Context, ids []uuid.UUID) error
	Delete(ctx context.Context, id uuid.UUID) error
}

// SunoAccountStateRepo stores short-lived OAuth JWTs and billing caches in Redis.
type SunoAccountStateRepo interface {
	GetOAuthJWT(ctx context.Context, accountID uuid.UUID) (jwt string, expiresAt time.Time, err error)
	SetOAuthJWT(ctx context.Context, accountID uuid.UUID, jwt string, expiresAt time.Time, ttl time.Duration) error
	DeleteOAuthJWT(ctx context.Context, accountID uuid.UUID) error
	GetBillingCache(ctx context.Context, accountID uuid.UUID) (*SunoAccountCachedBilling, error)
	// GetBillingCaches reads many billing caches at once. An account without
	// one is left out of the map.
	GetBillingCaches(ctx context.Context, accountIDs []uuid.UUID) (map[uuid.UUID]*SunoAccountCachedBilling, error)
	SetBillingCache(ctx context.Context, accountID uuid.UUID, b *SunoAccountCachedBilling, ttl time.Duration) error
	DeleteBillingCache(ctx context.Context, accountID uuid.UUID) error
	// CountAuthFailure counts a refused token against the account for the
	// window given, and returns how many that makes in it. ClearAuthFailure
	// forgets them.
	CountAuthFailure(ctx context.Context, accountID uuid.UUID, window time.Duration) (int, error)
	ClearAuthFailure(ctx context.Context, accountID uuid.UUID) error
	// MarkOperationUnsupported remembers, for a day, that the account's plan
	// does not offer the operation; UnsupportedOperations lists them and
	// ClearUnsupportedOperations forgets them.
	MarkOperationUnsupported(ctx context.Context, accountID uuid.UUID, operation string) error
	UnsupportedOperations(ctx context.Context, accountID uuid.UUID) ([]string, error)
	ClearUnsupportedOperations(ctx context.Context, accountID uuid.UUID) error
	// MarkModelUnsupported remembers, temporarily, that the account refused a
	// Studio model at runtime without overwriting the admin's configured models.
	MarkModelUnsupported(ctx context.Context, accountID uuid.UUID, studioModel string) error
	UnsupportedModels(ctx context.Context, accountID uuid.UUID) ([]string, error)
	ClearUnsupportedModels(ctx context.Context, accountID uuid.UUID) error
	// TryAcquireBillingHealThrottle atomically acquires a per-account throttle
	// window (cluster-safe single-key SET NX EX) so repeated 403 planLacksFeature
	// responses do not trigger an upstream billing refresh storm.
	TryAcquireBillingHealThrottle(ctx context.Context, accountID uuid.UUID, ttl time.Duration) (bool, error)
	// AcquireClipMigrateLock takes a per-source-clip distributed lock across
	// replicas so concurrent stems/midi/voice requests for the same clip do not
	// run duplicate Uploads or paid Covers.
	AcquireClipMigrateLock(ctx context.Context, sourceClipID string, ttl time.Duration) (string, error)
	// ReleaseClipMigrateLock releases the distributed clip migration lock only
	// when token still matches the holder.
	ReleaseClipMigrateLock(ctx context.Context, sourceClipID, token string) error
	// AcquireRefreshLock takes, across every replica, the right to refresh
	// an account's session for ttl. It returns the right's token, or an
	// empty one when another replica holds it.
	AcquireRefreshLock(ctx context.Context, accountID uuid.UUID, ttl time.Duration) (string, error)
	// ReleaseRefreshLock gives the right back, when token is the one it was
	// taken with: a holder whose right ran out does not take the next one's.
	ReleaseRefreshLock(ctx context.Context, accountID uuid.UUID, token string) error
	// SetWAVDownloadCooldown marks an account as temporarily unable to export
	// lossless WAV from Suno (e.g. plan lacks WAV or monthly download quota
	// exhausted) without affecting its generation credits or main cooldown.
	SetWAVDownloadCooldown(ctx context.Context, accountID uuid.UUID, ttl time.Duration, reason string) error
	// IsWAVDownloadCooledDown reports whether upstream WAV download is
	// currently cooled down for accountID.
	IsWAVDownloadCooledDown(ctx context.Context, accountID uuid.UUID) (bool, string, error)
	// MarkWAVLosslessUnavailable remembers for ttl that the owner's lossless
	// export of clipID failed definitively, so polling callers are served the
	// transcoded fallback instead of waiting on an export that cannot succeed.
	MarkWAVLosslessUnavailable(ctx context.Context, clipID string, ttl time.Duration) error
	// IsWAVLosslessUnavailable reports whether clipID carries that mark.
	IsWAVLosslessUnavailable(ctx context.Context, clipID string) (bool, error)
	// SetWAVExportError stores a short-lived terminal error for an asynchronous
	// WAV export task so the polling client receives the exact HTTP error code.
	SetWAVExportError(ctx context.Context, key string, state *SunoWAVExportError, ttl time.Duration) error
	// TakeWAVExportError atomically reads and deletes any recorded terminal WAV
	// export error so it is surfaced once and a subsequent retry starts fresh.
	TakeWAVExportError(ctx context.Context, key string) (*SunoWAVExportError, error)
	// SetMP3ExportError stores a short-lived terminal error for an asynchronous
	// MP3 transcode task so the polling client receives the exact HTTP error code.
	SetMP3ExportError(ctx context.Context, key string, state *SunoWAVExportError, ttl time.Duration) error
	// TakeMP3ExportError atomically reads and deletes any recorded terminal MP3
	// transcode error so it is surfaced once and a subsequent retry starts fresh.
	TakeMP3ExportError(ctx context.Context, key string) (*SunoWAVExportError, error)

	// AcquireAccountSlot atomically prunes expired leases using the owning Redis
	// primary's clock and reserves one active generation slot for slotID on
	// accountID until now + ttl. Returns false if slotID already holds a live
	// lease on this account (preventing overlapping duplicate deliveries from
	// sharing one member) or if the account is at maxConcurrency. When
	// maxConcurrency <= 0, the slot is recorded for live observability without
	// enforcing a cap.
	AcquireAccountSlot(ctx context.Context, accountID uuid.UUID, maxConcurrency int, slotID string, ttl time.Duration) (bool, error)
	// AcquireOrResumeAccountSlot reserves a slot for slotID if it does not yet
	// hold one (subject to maxConcurrency), or refreshes and resumes slotID's
	// own live lease when called under a task-level submit claim (used by MIDI
	// poll redeliveries after an error/crash).
	AcquireOrResumeAccountSlot(ctx context.Context, accountID uuid.UUID, maxConcurrency int, slotID string, ttl time.Duration) (bool, error)
	// ReleaseAccountSlot frees slotID on accountID.
	ReleaseAccountSlot(ctx context.Context, accountID uuid.UUID, slotID string) error
	// GetAccountSlotCounts returns non-expired active generation slot counts per
	// account using read-only range counts (never destructively pruning across
	// Cluster shards).
	GetAccountSlotCounts(ctx context.Context, accountIDs []uuid.UUID) (map[uuid.UUID]int, error)
	// ListAccountSlotMembers returns up to limit non-expired active slot IDs per
	// account, used by sweep reconciliation to release orphaned leases.
	ListAccountSlotMembers(ctx context.Context, accountIDs []uuid.UUID, limit int) (map[uuid.UUID][]string, error)
	// EnterAccountWait records taskID as waiting for a slot on accountID for ttl.
	EnterAccountWait(ctx context.Context, accountID uuid.UUID, taskID string, ttl time.Duration) error
	// LeaveAccountWait removes taskID from accountID's wait set.
	LeaveAccountWait(ctx context.Context, accountID uuid.UUID, taskID string) error
	// GetAccountWaitCounts returns account-affinity waiting counts per account.
	GetAccountWaitCounts(ctx context.Context, accountIDs []uuid.UUID) (map[uuid.UUID]int, error)
	// EnterPoolWait records taskID as waiting in the group/ungrouped pool wait set.
	EnterPoolWait(ctx context.Context, groupKey, taskID string, ttl time.Duration) error
	// LeavePoolWait removes taskID from the group/ungrouped pool wait set.
	LeavePoolWait(ctx context.Context, groupKey, taskID string) error
	// GetPoolWaitCounts returns pool-level waiting counts for each groupKey.
	GetPoolWaitCounts(ctx context.Context, groupKeys []string) (map[string]int, error)
	// AcquireTaskSubmitClaim fences overlapping deliveries of the same taskID
	// across workers/replicas with an owner token until ttl expires.
	AcquireTaskSubmitClaim(ctx context.Context, taskID uuid.UUID, ownerToken string, ttl time.Duration) (bool, error)
	// RefreshTaskSubmitClaim extends an active task submit claim if and only if
	// ownerToken still owns it, returning false if ownership was lost.
	RefreshTaskSubmitClaim(ctx context.Context, taskID uuid.UUID, ownerToken string, ttl time.Duration) (bool, error)
	// ReleaseTaskSubmitClaim releases a task submit claim if and only if
	// ownerToken still owns it.
	ReleaseTaskSubmitClaim(ctx context.Context, taskID uuid.UUID, ownerToken string) error
}

// SunoWAVExportError records a terminal failure produced by a background
// suno:export_wav Asynq worker for handoff to the polling download request.
type SunoWAVExportError struct {
	StatusCode int    `json:"status_code"`
	Code       string `json:"code"`
	Message    string `json:"message"`
}

// SunoOAuthClient talks to Suno's Clerk auth host (auth.suno.com) and Studio
// billing endpoint (studio-api-prod.suno.com/api/billing/info/).
type SunoOAuthClient interface {
	RefreshSession(ctx context.Context, proxyChain ProxyChain, refreshToken, sessionID, clerkVersion string) (*SunoOAuthTokenSet, error)
	GetBilling(ctx context.Context, proxyChain ProxyChain, accessToken string, accountID uuid.UUID) (*SunoOAuthBilling, error)
}

// SunoAccountUsecase manages upstream Suno accounts.
type SunoAccountUsecase struct {
	repo                SunoAccountRepo
	state               SunoAccountStateRepo
	oauth               SunoOAuthClient
	v0                  SunoV0Client
	proxies             SunoProxyResolver
	box                 *secure.Box
	oauthRefreshGroup   singleflight.Group
	billingRefreshGroup singleflight.Group
	tuning              SunoTuning
	tuningSource        SunoTuningSource
	usageLogs           SunoUsageLogRepo
	groups              SunoGroupRepo
	now                 func() time.Time
}

// NewSunoAccountUsecase wires the usecase with a dedicated credential sealing box.
func NewSunoAccountUsecase(repo SunoAccountRepo, state SunoAccountStateRepo, oauth SunoOAuthClient, proxies SunoProxyResolver, c *conf.Auth) (*SunoAccountUsecase, error) {
	box, err := secure.NewBox(c.GetSecretKey(), sunoCredBoxPurpose)
	if err != nil {
		return nil, fmt.Errorf("suno account box: %w", err)
	}
	return &SunoAccountUsecase{
		repo:    repo,
		state:   state,
		oauth:   oauth,
		proxies: proxies,
		box:     box,
		tuning:  DefaultSunoTuning(),
		now:     func() time.Time { return time.Now().UTC() },
	}, nil
}

// NewSunoAccountUsecaseWithBox is a constructor for tests supplying a box directly.
func NewSunoAccountUsecaseWithBox(repo SunoAccountRepo, state SunoAccountStateRepo, oauth SunoOAuthClient, proxies SunoProxyResolver, box *secure.Box) *SunoAccountUsecase {
	return &SunoAccountUsecase{
		repo:    repo,
		state:   state,
		oauth:   oauth,
		proxies: proxies,
		box:     box,
		tuning:  DefaultSunoTuning(),
		now:     func() time.Time { return time.Now().UTC() },
	}
}

func (uc *SunoAccountUsecase) currentTime() time.Time {
	if uc.now != nil {
		return uc.now()
	}
	return time.Now().UTC()
}

// UseTuning sets what an operator may change about refreshing an account's
// session: how long the right to is held, and how long it is waited for.
func (uc *SunoAccountUsecase) UseTuning(t SunoTuning) {
	if tuned, ok := t.applied(); ok {
		uc.tuning = tuned
	}
}

// UseTuningSource attaches a live SunoTuningSource read on each operation.
func (uc *SunoAccountUsecase) UseTuningSource(src SunoTuningSource) {
	uc.tuningSource = src
}

// UseUsageLogs attaches the usage log repository used to populate account
// health strips (last 20 ten-minute buckets), today's task counts, and live RPM.
func (uc *SunoAccountUsecase) UseUsageLogs(repo SunoUsageLogRepo) {
	uc.usageLogs = repo
}

// UseGroups attaches the group repository so ListAccountsWithQueue includes
// pool waiting counts even for groups that currently have zero accounts.
func (uc *SunoAccountUsecase) UseGroups(repo SunoGroupRepo) {
	uc.groups = repo
}

// UseV0Client attaches the /v0 upstream connectivity probe client.
func (uc *SunoAccountUsecase) UseV0Client(c SunoV0Client) {
	uc.v0 = c
}

func (uc *SunoAccountUsecase) currentTuning(ctx context.Context) SunoTuning {
	if uc.tuningSource != nil {
		return uc.tuningSource.Current(ctx)
	}
	return uc.tuning
}

func (uc *SunoAccountUsecase) resolveProxy(ctx context.Context, proxyID *uuid.UUID) (ProxyChain, error) {
	if proxyID == nil {
		return nil, nil
	}
	if uc.proxies == nil {
		return nil, ErrSunoProxyInvalid
	}
	return uc.proxies.ResolveProxyChain(ctx, proxyID)
}

// ListAccounts returns all upstream accounts enriched with cached billing info,
// recent activity (health strip, today's tasks, live RPM), and live concurrency.
func (uc *SunoAccountUsecase) ListAccounts(ctx context.Context) ([]*SunoAccount, error) {
	res, err := uc.ListAccountsWithQueue(ctx)
	if err != nil {
		return nil, err
	}
	return res.Accounts, nil
}

// ListAccountsWithQueue returns all upstream accounts enriched with billing,
// activity, per-account active/waiting counts, and pool/group waiting counts.
func (uc *SunoAccountUsecase) ListAccountsWithQueue(ctx context.Context) (*SunoAccountListResult, error) {
	return uc.ListAccountsWithQueueFilter(ctx, "")
}

// ListAccountsWithQueueFilter returns upstream accounts optionally filtered by
// auth_type ("oauth" or "v0").
func (uc *SunoAccountUsecase) ListAccountsWithQueueFilter(ctx context.Context, authType string) (*SunoAccountListResult, error) {
	if _, err := Require(ctx, PermAccountRead); err != nil {
		return nil, err
	}
	authType = strings.ToLower(strings.TrimSpace(authType))
	if authType != "" && authType != SunoAuthTypeOAuth && authType != SunoAuthTypeV0 {
		return nil, Invalid("auth_type must be oauth or v0")
	}
	accounts, err := uc.repo.List(ctx)
	if err != nil {
		return nil, err
	}
	if authType != "" {
		filtered := make([]*SunoAccount, 0, len(accounts))
		for _, a := range accounts {
			if a != nil && a.AuthType == authType {
				filtered = append(filtered, a)
			}
		}
		accounts = filtered
	}
	for _, a := range accounts {
		uc.attachCachedBilling(ctx, a)
	}
	uc.attachAccountActivity(ctx, accounts)
	poolWaiting, groupWaiting := uc.attachAccountConcurrency(ctx, accounts)
	return &SunoAccountListResult{
		Accounts:          accounts,
		PoolWaitingTasks:  poolWaiting,
		GroupWaitingTasks: groupWaiting,
	}, nil
}

func (uc *SunoAccountUsecase) attachAccountConcurrency(ctx context.Context, accounts []*SunoAccount) (int, map[string]int) {
	groupWaiting := map[string]int{}
	if uc.state == nil {
		return 0, groupWaiting
	}
	ids := make([]uuid.UUID, 0, len(accounts))
	groupKeySet := map[string]struct{}{PoolWaitKeyDefault: {}}
	for _, a := range accounts {
		if a == nil {
			continue
		}
		ids = append(ids, a.ID)
		if a.GroupID != nil && *a.GroupID != uuid.Nil {
			groupKeySet[a.GroupID.String()] = struct{}{}
		}
	}
	if uc.groups != nil {
		if allGroups, err := uc.groups.List(ctx); err == nil {
			for _, g := range allGroups {
				if g != nil && g.ID != uuid.Nil {
					groupKeySet[g.ID.String()] = struct{}{}
				}
			}
		} else {
			log.Warn("suno list accounts read group catalog failed", "err", err)
		}
	}
	if len(ids) > 0 {
		if slots, err := uc.state.GetAccountSlotCounts(ctx, ids); err == nil {
			for _, a := range accounts {
				if a != nil {
					a.ActiveTasks = slots[a.ID]
				}
			}
		} else {
			log.Warn("suno list accounts read active slot counts failed", "err", err)
		}
		if waits, err := uc.state.GetAccountWaitCounts(ctx, ids); err == nil {
			for _, a := range accounts {
				if a != nil {
					a.WaitingTasks = waits[a.ID]
				}
			}
		} else {
			log.Warn("suno list accounts read account wait counts failed", "err", err)
		}
	}
	groupKeys := make([]string, 0, len(groupKeySet))
	for k := range groupKeySet {
		groupKeys = append(groupKeys, k)
	}
	poolTotal := 0
	if counts, err := uc.state.GetPoolWaitCounts(ctx, groupKeys); err == nil {
		for k, n := range counts {
			if n > 0 {
				groupWaiting[k] = n
				poolTotal += n
			}
		}
	} else {
		log.Warn("suno list accounts read pool wait counts failed", "err", err)
	}
	return poolTotal, groupWaiting
}

// ImportAccount validates credentials with Suno and persists a new account.
func (uc *SunoAccountUsecase) ImportAccount(ctx context.Context, in SunoAccountImportInput) (*SunoAccount, error) {
	if _, err := Require(ctx, PermAccountCreate); err != nil {
		return nil, err
	}
	return uc.importOne(ctx, in)
}

// BatchImportAccounts imports multiple accounts with shared group/weight/max_concurrency/proxy/models/mapping.
func (uc *SunoAccountUsecase) BatchImportAccounts(ctx context.Context, items []SunoCredentialsInput, groupID *uuid.UUID, weight int, maxConcurrency *int, proxyID *uuid.UUID, models []SunoAccountModel, modelMapping map[string]string) (*SunoAccountBatchResult, error) {
	if _, err := Require(ctx, PermAccountCreate); err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, Invalid("accounts must not be empty")
	}
	if maxConcurrency != nil && *maxConcurrency < 0 {
		return nil, Invalid("max_concurrency must be at least 0")
	}
	normalizedMapping, err := ValidateAndNormalizeModelMapping(modelMapping)
	if err != nil {
		return nil, err
	}
	res := &SunoAccountBatchResult{}
	for i, cred := range items {
		_, err := uc.importOne(ctx, SunoAccountImportInput{
			Credentials:    cred,
			GroupID:        groupID,
			Weight:         weight,
			MaxConcurrency: maxConcurrency,
			ProxyID:        proxyID,
			Models:         models,
			ModelMapping:   normalizedMapping,
		})
		if err != nil {
			res.Failed++
			res.Errors = append(res.Errors, fmt.Sprintf("#%d: %s", i+1, err.Error()))
		} else {
			res.Succeeded++
		}
	}
	return res, nil
}

func (uc *SunoAccountUsecase) importOne(ctx context.Context, in SunoAccountImportInput) (*SunoAccount, error) {
	switch strings.ToLower(strings.TrimSpace(in.Credentials.AuthType)) {
	case SunoAuthTypeOAuth:
		in.Credentials.AuthType = SunoAuthTypeOAuth
	case SunoAuthTypeV0:
		in.Credentials.AuthType = SunoAuthTypeV0
		return uc.importV0One(ctx, in)
	default:
		return nil, Invalid("auth_type must be oauth or v0")
	}
	if uc.oauth == nil {
		return nil, ErrSunoUnsupportedAuthType
	}
	refreshToken := strings.TrimSpace(in.Credentials.OAuthRefreshToken)
	if refreshToken == "" || strings.ContainsAny(refreshToken, "\r\n\t ") {
		return nil, ErrSunoInvalidCredentials
	}
	modelMapping, err := ValidateAndNormalizeModelMapping(in.ModelMapping)
	if err != nil {
		return nil, err
	}

	weight := in.Weight
	if weight <= 0 {
		weight = 1
	}
	priority := 0
	if in.Priority != nil {
		if *in.Priority < 0 {
			return nil, Invalid("priority must be at least 0")
		}
		priority = *in.Priority
	}
	maxConcurrency := DefaultSunoAccountMaxConcurrency
	if in.MaxConcurrency != nil {
		if *in.MaxConcurrency < 0 {
			return nil, Invalid("max_concurrency must be at least 0")
		}
		maxConcurrency = *in.MaxConcurrency
	}

	proxyURL, err := uc.resolveProxy(ctx, in.ProxyID)
	if err != nil {
		return nil, err
	}

	// Always discover the active session_id and email via /v1/client once on import.
	tok, err := uc.oauth.RefreshSession(ctx, proxyURL, refreshToken, "", "")
	if err != nil {
		log.Warn("suno oauth session verification failed on import", "err", err)
		var uerr *SunoUpstreamError
		if errors.As(err, &uerr) && uerr.Revoked {
			return nil, ErrSunoInvalidCredentials
		}
		return nil, ErrSunoUpstreamFailed
	}

	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = strings.TrimSpace(tok.Email)
	}
	if name == "" {
		name = strings.TrimSpace(tok.Username)
	}
	if name == "" {
		name = "suno-" + shortID(tok.SessionID)
	}

	tier := SunoTierFree
	var planID string
	models := normalizeAccountModels(in.Models)
	var cached *SunoAccountCachedBilling
	cacheTTL := sunoBillingCacheTTL
	if b, berr := uc.oauth.GetBilling(ctx, proxyURL, tok.AccessToken, uuid.Nil); berr == nil && b != nil {
		tier = normalizeTier(b.Tier)
		planID = strings.TrimSpace(b.Billing.PlanID)
		cached = &SunoAccountCachedBilling{
			Tier:    tier,
			Billing: &b.Billing,
		}
	} else if berr != nil {
		log.Warn("suno studio billing failed on import", "err", berr)
		cached = &SunoAccountCachedBilling{Error: berr.Error()}
		cacheTTL = sunoBillingErrorCacheTTL
	}

	// Store only long-lived Clerk credentials in Postgres; short-lived JWT lives in Redis.
	sealed, err := uc.sealCredentials(SunoAccountCredentials{
		RefreshToken: refreshToken,
		SessionID:    tok.SessionID,
		ClerkVersion: tok.ClerkVersion,
	})
	if err != nil {
		return nil, err
	}

	account, err := uc.repo.Create(ctx, &SunoAccount{
		Name:                 name,
		Note:                 strings.TrimSpace(in.Note),
		AuthType:             SunoAuthTypeOAuth,
		Status:               SunoAccountStatusActive,
		Tier:                 tier,
		PlanID:               planID,
		Models:               models,
		ModelMapping:         modelMapping,
		CredentialsEncrypted: sealed,
		Priority:             priority,
		Weight:               weight,
		MaxConcurrency:       maxConcurrency,
		GroupID:              in.GroupID,
		ProxyID:              in.ProxyID,
	})
	if err != nil {
		return nil, err
	}

	if ttl := oauthJWTCacheTTL(tok.ExpiresAt); ttl > 0 {
		_ = uc.state.SetOAuthJWT(ctx, account.ID, tok.AccessToken, tok.ExpiresAt, ttl)
		exp := tok.ExpiresAt
		account.TokenExpiresAt = &exp
	}
	if cached != nil {
		if cached.Billing != nil && cached.Billing.FetchedAt.IsZero() {
			cached.Billing.FetchedAt = uc.currentTime()
		}
		_ = uc.state.SetBillingCache(ctx, account.ID, cached, cacheTTL)
		applyCachedBilling(account, cached)
		uc.syncBillingCooldown(ctx, account, cached.Billing)
	}
	return account, nil
}

func (uc *SunoAccountUsecase) importV0One(ctx context.Context, in SunoAccountImportInput) (*SunoAccount, error) {
	baseURL, err := NormalizeV0BaseURL(in.Credentials.V0BaseURL)
	if err != nil {
		return nil, err
	}
	apiKey := strings.TrimSpace(in.Credentials.V0APIKey)
	if apiKey == "" || strings.ContainsAny(apiKey, "\r\n\t ") {
		return nil, ErrSunoInvalidCredentials
	}
	modelMapping, err := ValidateAndNormalizeModelMapping(in.ModelMapping)
	if err != nil {
		return nil, err
	}

	weight := in.Weight
	if weight <= 0 {
		weight = 1
	}
	priority := 0
	if in.Priority != nil {
		if *in.Priority < 0 {
			return nil, Invalid("priority must be at least 0")
		}
		priority = *in.Priority
	}
	maxConcurrency := DefaultSunoAccountMaxConcurrency
	if in.MaxConcurrency != nil {
		if *in.MaxConcurrency < 0 {
			return nil, Invalid("max_concurrency must be at least 0")
		}
		maxConcurrency = *in.MaxConcurrency
	}

	proxyChain, err := uc.resolveProxy(ctx, in.ProxyID)
	if err != nil {
		return nil, err
	}
	if err := uc.verifyV0Connectivity(ctx, proxyChain, baseURL, apiKey); err != nil {
		return nil, err
	}

	name := strings.TrimSpace(in.Name)
	if name == "" {
		if u, uerr := url.Parse(baseURL); uerr == nil && u.Host != "" {
			name = u.Host
		} else {
			name = "v0-upstream"
		}
	}

	sealed, err := uc.sealCredentials(SunoAccountCredentials{APIKey: apiKey})
	if err != nil {
		return nil, err
	}

	return uc.repo.Create(ctx, &SunoAccount{
		Name:                 name,
		Note:                 strings.TrimSpace(in.Note),
		AuthType:             SunoAuthTypeV0,
		BaseURL:              baseURL,
		Status:               SunoAccountStatusActive,
		Tier:                 SunoTierFree,
		Models:               normalizeAccountModels(in.Models),
		ModelMapping:         modelMapping,
		CredentialsEncrypted: sealed,
		Priority:             priority,
		Weight:               weight,
		MaxConcurrency:       maxConcurrency,
		GroupID:              in.GroupID,
		ProxyID:              in.ProxyID,
	})
}

func (uc *SunoAccountUsecase) verifyV0Connectivity(ctx context.Context, proxyChain ProxyChain, baseURL, apiKey string) error {
	if uc.v0 == nil {
		return nil
	}
	res, err := uc.v0.CheckConnectivity(ctx, proxyChain, baseURL, apiKey)
	if err != nil {
		safeErr := redactSecretFromText(err.Error(), apiKey)
		log.Warn("suno v0 upstream connectivity check failed", "base_url", baseURL, "err", safeErr)
		return kerrors.New(502, sunov1.SunoErrorReason_SUNO_UPSTREAM_FAILED.String(), safeErr)
	}
	if res == nil || !res.OK {
		msg := "v0 upstream rejected the request"
		status := 502
		if res != nil {
			if cleaned := strings.TrimSpace(redactSecretFromText(res.Message, apiKey)); cleaned != "" {
				msg = cleaned
			}
			if res.StatusCode == 401 || res.StatusCode == 403 {
				return kerrors.BadRequest(sunov1.SunoErrorReason_SUNO_INVALID_CREDENTIALS.String(), msg)
			}
			if res.StatusCode >= 400 && res.StatusCode < 500 {
				status = 400
			}
		}
		if status == 400 {
			return kerrors.BadRequest(sunov1.SunoErrorReason_SUNO_UPSTREAM_FAILED.String(), msg)
		}
		return kerrors.New(502, sunov1.SunoErrorReason_SUNO_UPSTREAM_FAILED.String(), msg)
	}
	return nil
}

func redactSecretFromText(text, secret string) string {
	if text == "" {
		return ""
	}
	if secret = strings.TrimSpace(secret); secret != "" {
		text = strings.ReplaceAll(text, secret, "[REDACTED]")
	}
	return text
}

// CheckConnectivity runs a lightweight connectivity & API key check against a
// v0 upstream account without touching Clerk/OAuth or Studio billing endpoints.
func (uc *SunoAccountUsecase) CheckConnectivity(ctx context.Context, id uuid.UUID) (*SunoV0ConnectivityResult, error) {
	if _, err := Require(ctx, PermAccountUpdate); err != nil {
		return nil, err
	}
	return uc.checkV0ConnectivityByID(ctx, id)
}

func (uc *SunoAccountUsecase) checkV0ConnectivityByID(ctx context.Context, id uuid.UUID) (*SunoV0ConnectivityResult, error) {
	acc, err := uc.repo.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if acc.AuthType != SunoAuthTypeV0 {
		return nil, ErrSunoUnsupportedAuthType
	}
	if uc.v0 == nil {
		return nil, ErrSunoUnsupportedAuthType
	}
	creds, err := uc.unsealCredentials(acc.CredentialsEncrypted)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(creds.APIKey) == "" {
		return nil, ErrSunoInvalidCredentials
	}
	proxyChain, err := uc.resolveProxy(ctx, acc.ProxyID)
	if err != nil {
		return nil, err
	}
	return uc.v0.CheckConnectivity(ctx, proxyChain, acc.BaseURL, creds.APIKey)
}

// ReimportToken validates new credentials with Suno and replaces the stored tokens.
func (uc *SunoAccountUsecase) ReimportToken(ctx context.Context, id uuid.UUID, cred SunoCredentialsInput) (*SunoAccount, error) {
	if _, err := Require(ctx, PermAccountUpdate); err != nil {
		return nil, err
	}
	existing, err := uc.repo.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	authType := strings.ToLower(strings.TrimSpace(cred.AuthType))
	if authType == "" {
		authType = existing.AuthType
	}
	if authType != existing.AuthType {
		return nil, Invalid("auth_type does not match existing account")
	}
	if existing.AuthType == SunoAuthTypeV0 {
		return uc.reimportV0Token(ctx, existing, cred)
	}
	if existing.AuthType != SunoAuthTypeOAuth || uc.oauth == nil {
		return nil, ErrSunoUnsupportedAuthType
	}

	refreshToken := strings.TrimSpace(cred.OAuthRefreshToken)
	if refreshToken == "" || strings.ContainsAny(refreshToken, "\r\n\t ") {
		return nil, ErrSunoInvalidCredentials
	}

	proxyURL, err := uc.resolveProxy(ctx, existing.ProxyID)
	if err != nil {
		return nil, err
	}

	// Always discover the active session_id for the newly imported refresh token.
	tok, err := uc.oauth.RefreshSession(ctx, proxyURL, refreshToken, "", "")
	if err != nil {
		log.Warn("suno oauth session verification failed on reimport", "account_id", id, "err", err)
		var uerr *SunoUpstreamError
		if errors.As(err, &uerr) && uerr.Revoked {
			return nil, ErrSunoInvalidCredentials
		}
		return nil, ErrSunoUpstreamFailed
	}

	sealed, err := uc.sealCredentials(SunoAccountCredentials{
		RefreshToken: refreshToken,
		SessionID:    tok.SessionID,
		ClerkVersion: tok.ClerkVersion,
	})
	if err != nil {
		return nil, err
	}

	zero := 0
	empty := ""
	upd := SunoAccountTokenUpdate{
		CredentialsEncrypted: sealed,
		StatusMessage:        &empty,
		RefreshFailureCount:  &zero,
	}
	var cached *SunoAccountCachedBilling
	if b, berr := uc.oauth.GetBilling(ctx, proxyURL, tok.AccessToken, id); berr == nil && b != nil {
		t := normalizeTier(b.Tier)
		upd.Tier = &t
		if pid := strings.TrimSpace(b.Billing.PlanID); pid != "" {
			upd.PlanID = &pid
		}
		cached = &SunoAccountCachedBilling{
			Tier:    t,
			Billing: &b.Billing,
		}
	}

	// Acquire the per-account refresh lock before mutating Postgres credentials
	// and Redis JWT cache so an in-flight refresh on another replica cannot
	// finish afterward and poison Redis with a JWT minted from old credentials.
	lockToken, lerr := uc.acquireAccountLock(ctx, id)
	if lerr != nil {
		return nil, lerr
	}
	if lockToken != "" {
		defer uc.giveRefreshRightBack(id, lockToken)
	}

	// Read the status again under the lock: a refresh of the old
	// credentials may have put the account in error while this waited for
	// it, and the new credentials are what take it out.
	current, err := uc.repo.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if current.Status == SunoAccountStatusError {
		active := SunoAccountStatusActive
		upd.Status = &active
	}

	updated, err := uc.repo.UpdateTokens(ctx, id, upd)
	if err != nil {
		return nil, err
	}
	uc.clearAccountRecoveryState(ctx, id)
	updated.CooldownUntil = nil
	updated.CooldownReason = ""

	_ = uc.state.DeleteOAuthJWT(ctx, id)
	if ttl := oauthJWTCacheTTL(tok.ExpiresAt); ttl > 0 {
		_ = uc.state.SetOAuthJWT(ctx, id, tok.AccessToken, tok.ExpiresAt, ttl)
		exp := tok.ExpiresAt
		updated.TokenExpiresAt = &exp
	}
	if cached != nil {
		if cached.Billing != nil && cached.Billing.FetchedAt.IsZero() {
			cached.Billing.FetchedAt = uc.currentTime()
		}
		_ = uc.state.SetBillingCache(ctx, id, cached, sunoBillingCacheTTL)
		applyCachedBilling(updated, cached)
		uc.syncBillingCooldown(ctx, updated, cached.Billing)
	} else {
		uc.attachCachedBilling(ctx, updated)
	}
	return updated, nil
}

func (uc *SunoAccountUsecase) reimportV0Token(ctx context.Context, existing *SunoAccount, cred SunoCredentialsInput) (*SunoAccount, error) {
	baseURL := existing.BaseURL
	var baseURLPtr *string
	if strings.TrimSpace(cred.V0BaseURL) != "" {
		normalized, err := NormalizeV0BaseURL(cred.V0BaseURL)
		if err != nil {
			return nil, err
		}
		baseURL = normalized
		baseURLPtr = &normalized
	}
	apiKey := strings.TrimSpace(cred.V0APIKey)
	if apiKey == "" || strings.ContainsAny(apiKey, "\r\n\t ") {
		return nil, ErrSunoInvalidCredentials
	}
	proxyChain, err := uc.resolveProxy(ctx, existing.ProxyID)
	if err != nil {
		return nil, err
	}
	if err := uc.verifyV0Connectivity(ctx, proxyChain, baseURL, apiKey); err != nil {
		return nil, err
	}
	sealed, err := uc.sealCredentials(SunoAccountCredentials{APIKey: apiKey})
	if err != nil {
		return nil, err
	}
	zero := 0
	empty := ""
	expectedBase := existing.BaseURL
	upd := SunoAccountTokenUpdate{
		CredentialsEncrypted: sealed,
		BaseURL:              baseURLPtr,
		ExpectedBaseURL:      &expectedBase,
		StatusMessage:        &empty,
		RefreshFailureCount:  &zero,
	}
	if existing.Status == SunoAccountStatusError {
		active := SunoAccountStatusActive
		upd.Status = &active
	}
	updated, err := uc.repo.UpdateTokens(ctx, existing.ID, upd)
	if err != nil {
		return nil, err
	}
	uc.clearAccountRecoveryState(ctx, existing.ID)
	updated.CooldownUntil = nil
	updated.CooldownReason = ""
	return updated, nil
}

// UpdateAccount updates editable metadata, scheduling fields, and user-managed
// model restrictions.
func (uc *SunoAccountUsecase) UpdateAccount(ctx context.Context, id uuid.UUID, in SunoAccountUpdateInput) (*SunoAccount, error) {
	if _, err := Require(ctx, PermAccountUpdate); err != nil {
		return nil, err
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return nil, Invalid("name is required")
	}
	if in.Weight < 1 {
		return nil, Invalid("weight must be at least 1")
	}
	if in.MaxConcurrency != nil && *in.MaxConcurrency < 0 {
		return nil, Invalid("max_concurrency must be at least 0")
	}
	in.Models = normalizeAccountModels(in.Models)
	normalizedMapping, err := ValidateAndNormalizeModelMapping(in.ModelMapping)
	if err != nil {
		return nil, err
	}
	in.ModelMapping = normalizedMapping
	if rawTier := strings.ToLower(strings.TrimSpace(in.Tier)); rawTier != "" {
		switch rawTier {
		case SunoTierFree, SunoTierPro, SunoTierPremier, SunoTierPlatinum, SunoTierPaid:
			in.Tier = rawTier
		default:
			return nil, Invalid("tier must be one of free, pro, premier, platinum, or paid")
		}
	} else {
		in.Tier = ""
	}
	in.BaseURL = strings.TrimSpace(in.BaseURL)
	in.APIKey = strings.TrimSpace(in.APIKey)
	if in.BaseURL != "" || in.APIKey != "" {
		existing, gerr := uc.repo.Get(ctx, id)
		if gerr != nil {
			return nil, gerr
		}
		if existing.AuthType != SunoAuthTypeV0 {
			return nil, Invalid("base_url and api_key are only editable for v0 accounts")
		}
		expectedBase := existing.BaseURL
		in.ExpectedBaseURL = &expectedBase
		effectiveBaseURL := existing.BaseURL
		baseURLChanged := false
		if in.BaseURL != "" {
			normalized, nerr := NormalizeV0BaseURL(in.BaseURL)
			if nerr != nil {
				return nil, nerr
			}
			in.BaseURL = normalized
			effectiveBaseURL = normalized
			baseURLChanged = normalized != existing.BaseURL
		}
		if baseURLChanged && in.APIKey == "" {
			return nil, Invalid("api_key is required when changing base_url")
		}
		if in.APIKey != "" {
			if strings.ContainsAny(in.APIKey, "\r\n\t ") {
				return nil, ErrSunoInvalidCredentials
			}
			proxyChain, perr := uc.resolveProxy(ctx, in.ProxyID)
			if perr != nil {
				return nil, perr
			}
			if verr := uc.verifyV0Connectivity(ctx, proxyChain, effectiveBaseURL, in.APIKey); verr != nil {
				return nil, verr
			}
			sealed, serr := uc.sealCredentials(SunoAccountCredentials{APIKey: in.APIKey})
			if serr != nil {
				return nil, serr
			}
			in.CredentialsEncrypted = &sealed
		}
	}
	updated, err := uc.repo.Update(ctx, id, in)
	if err != nil {
		return nil, err
	}
	if uc.state != nil {
		_ = uc.state.ClearUnsupportedModels(ctx, id)
		if in.Tier != "" {
			_ = uc.state.ClearUnsupportedOperations(ctx, id)
			if cached, cerr := uc.state.GetBillingCache(ctx, id); cerr == nil && cached != nil && cached.Tier != in.Tier {
				cached.Tier = in.Tier
				_ = uc.state.SetBillingCache(ctx, id, cached, sunoBillingCacheTTL)
			}
		}
	}
	uc.attachCachedBilling(ctx, updated)
	return updated, nil
}

func (uc *SunoAccountUsecase) fetchV0Models(ctx context.Context, proxyChain ProxyChain, baseURL, apiKey string) ([]SunoAccountModel, error) {
	if uc.v0 == nil {
		return nil, ErrSunoUnsupportedAuthType
	}
	models, err := uc.v0.FetchModels(ctx, proxyChain, baseURL, apiKey)
	if err != nil {
		return nil, mapV0ModelsError(err, apiKey)
	}
	if len(models) == 0 {
		return nil, kerrors.BadRequest(sunov1.SunoErrorReason_SUNO_UPSTREAM_FAILED.String(), "Upstream returned 0 models; configure models or model mapping manually")
	}
	return models, nil
}

// mapV0ModelsError maps explicit upstream discovery errors into 400 BadRequest
// responses so the control-plane error encoder preserves actionable messages
// (auth rejection, unsupported /models endpoints, 0 models, upstream failures)
// instead of masking 502 responses as generic 500 internal_error.
func mapV0ModelsError(err error, apiKey string) error {
	if err == nil {
		return nil
	}
	var uerr *SunoUpstreamError
	if errors.As(err, &uerr) {
		msg := strings.TrimSpace(redactSecretFromText(uerr.Message, apiKey))
		if uerr.StatusCode == 401 || uerr.StatusCode == 403 {
			if msg == "" {
				msg = "Invalid Suno credentials"
			}
			return kerrors.BadRequest(sunov1.SunoErrorReason_SUNO_INVALID_CREDENTIALS.String(), msg)
		}
		if msg == "" {
			msg = "Failed to fetch models from upstream"
		}
		return kerrors.BadRequest(sunov1.SunoErrorReason_SUNO_UPSTREAM_FAILED.String(), msg)
	}
	if kerrors.IsBadRequest(err) {
		return err
	}
	msg := strings.TrimSpace(redactSecretFromText(err.Error(), apiKey))
	if msg == "" {
		msg = "Failed to fetch models from upstream"
	}
	return kerrors.BadRequest(sunov1.SunoErrorReason_SUNO_UPSTREAM_FAILED.String(), msg)
}

// ProbeAccountModels validates unimported credentials against Suno (or a /v0
// upstream's /models endpoint) and returns the live upstream models available
// to that account without saving it.
func (uc *SunoAccountUsecase) ProbeAccountModels(ctx context.Context, cred SunoCredentialsInput, proxyID *uuid.UUID) (*SunoAccountModelProbeResult, error) {
	if _, err := Require(ctx, PermAccountCreate); err != nil {
		return nil, err
	}
	if strings.EqualFold(strings.TrimSpace(cred.AuthType), SunoAuthTypeV0) {
		baseURL, err := NormalizeV0BaseURL(cred.V0BaseURL)
		if err != nil {
			return nil, err
		}
		apiKey := strings.TrimSpace(cred.V0APIKey)
		if apiKey == "" || strings.ContainsAny(apiKey, "\r\n\t ") {
			return nil, ErrSunoInvalidCredentials
		}
		proxyChain, err := uc.resolveProxy(ctx, proxyID)
		if err != nil {
			return nil, err
		}
		models, err := uc.fetchV0Models(ctx, proxyChain, baseURL, apiKey)
		if err != nil {
			return nil, err
		}
		name := baseURL
		if u, uerr := url.Parse(baseURL); uerr == nil && u.Host != "" {
			name = u.Host
		}
		return &SunoAccountModelProbeResult{
			Name:   name,
			Tier:   "",
			Models: models,
		}, nil
	}
	if cred.AuthType != SunoAuthTypeOAuth {
		return nil, Invalid("auth_type must be oauth or v0")
	}
	if uc.oauth == nil {
		return nil, ErrSunoUnsupportedAuthType
	}
	refreshToken := strings.TrimSpace(cred.OAuthRefreshToken)
	if refreshToken == "" || strings.ContainsAny(refreshToken, "\r\n\t ") {
		return nil, ErrSunoInvalidCredentials
	}
	proxyURL, err := uc.resolveProxy(ctx, proxyID)
	if err != nil {
		return nil, err
	}
	tok, err := uc.oauth.RefreshSession(ctx, proxyURL, refreshToken, "", "")
	if err != nil {
		var uerr *SunoUpstreamError
		if errors.As(err, &uerr) && uerr.Revoked {
			return nil, ErrSunoInvalidCredentials
		}
		return nil, ErrSunoUpstreamFailed
	}
	b, err := uc.oauth.GetBilling(ctx, proxyURL, tok.AccessToken, uuid.Nil)
	if err != nil {
		return nil, ErrSunoUpstreamFailed
	}
	name := strings.TrimSpace(tok.Email)
	if name == "" {
		name = strings.TrimSpace(tok.Username)
	}
	return &SunoAccountModelProbeResult{
		Name:   name,
		Tier:   normalizeTier(b.Tier),
		Models: normalizeAccountModels(b.Models),
	}, nil
}

// FetchAccountModels fetches the live upstream models available to an existing
// account without overwriting its stored model configuration. It forces a fresh
// Clerk JWT first because Suno embeds subscription/plan entitlements in the JWT
// and a cached pre-upgrade token would still return free-tier models.
func (uc *SunoAccountUsecase) FetchAccountModels(ctx context.Context, id uuid.UUID) (*SunoAccountModelProbeResult, error) {
	if _, err := Require(ctx, PermAccountUpdate); err != nil {
		return nil, err
	}
	existing, err := uc.repo.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if existing.AuthType == SunoAuthTypeV0 {
		creds, uerr := uc.unsealCredentials(existing.CredentialsEncrypted)
		if uerr != nil {
			return nil, uerr
		}
		if strings.TrimSpace(creds.APIKey) == "" {
			return nil, ErrSunoInvalidCredentials
		}
		proxyChain, perr := uc.resolveProxy(ctx, existing.ProxyID)
		if perr != nil {
			return nil, perr
		}
		models, ferr := uc.fetchV0Models(ctx, proxyChain, existing.BaseURL, creds.APIKey)
		if ferr != nil {
			return nil, ferr
		}
		return &SunoAccountModelProbeResult{
			Name:   existing.Name,
			Tier:   "",
			Models: models,
		}, nil
	}
	if uc.oauth == nil {
		return nil, ErrSunoUnsupportedAuthType
	}
	accessToken, account, err := uc.ForceRefreshAccessToken(ctx, id)
	if err != nil {
		return nil, err
	}
	proxyURL, err := uc.resolveProxy(ctx, account.ProxyID)
	if err != nil {
		return nil, err
	}
	b, err := uc.oauth.GetBilling(ctx, proxyURL, accessToken, id)
	if err != nil {
		return nil, ErrSunoUpstreamFailed
	}
	return &SunoAccountModelProbeResult{
		Name:   account.Name,
		Tier:   normalizeTier(b.Tier),
		Models: normalizeAccountModels(b.Models),
	}, nil
}

// ReorderAccounts updates manual display positions for the given IDs.
func (uc *SunoAccountUsecase) ReorderAccounts(ctx context.Context, ids []uuid.UUID) error {
	if _, err := Require(ctx, PermAccountUpdate); err != nil {
		return err
	}
	if len(ids) == 0 {
		return Invalid("ids must not be empty")
	}
	return uc.repo.Reorder(ctx, ids)
}

// RefreshBilling fetches live usage and credits from Suno, forcing a fresh
// Clerk JWT first so recent plan upgrades (e.g. Free -> Pro/Premier) are
// reflected immediately in tier, credits, and available models.
func (uc *SunoAccountUsecase) RefreshBilling(ctx context.Context, id uuid.UUID) (*SunoAccount, error) {
	if _, err := Require(ctx, PermAccountUpdate); err != nil {
		return nil, err
	}
	return uc.refreshBilling(ctx, id, true)
}

// RefreshAccountBilling fetches live usage and credits from Suno without an
// interactive IAM permission check, for internal on-demand calibration from
// the gateway (after upstream 402 out-of-credits).
func (uc *SunoAccountUsecase) RefreshAccountBilling(ctx context.Context, id uuid.UUID) (*SunoAccount, error) {
	return uc.refreshBilling(ctx, id, false)
}

// BatchGetBilling returns billing snapshots for the requested account IDs.
// Callers with only PermAccountRead receive cached snapshots without
// contacting Suno or writing account cooldowns/profiles. Callers with
// PermAccountUpdate may also fetch uncached active accounts (or force refresh).
func (uc *SunoAccountUsecase) BatchGetBilling(ctx context.Context, ids []uuid.UUID, force bool) (*SunoAccountBillingBatchResult, error) {
	perm := PermAccountRead
	if force {
		perm = PermAccountUpdate
	}
	p, err := Require(ctx, perm)
	if err != nil {
		return nil, err
	}
	canRefreshUpstream := p != nil && p.Access != nil && p.Access.Has(PermAccountUpdate)

	unique := make([]uuid.UUID, 0, len(ids))
	seen := make(map[uuid.UUID]struct{}, len(ids))
	for _, id := range ids {
		if id == uuid.Nil {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}
	res := &SunoAccountBillingBatchResult{
		Items:  make(map[uuid.UUID]*SunoAccountBillingSnapshot, len(unique)),
		Errors: make(map[uuid.UUID]string),
	}
	if len(unique) == 0 {
		return res, nil
	}
	if len(unique) > sunoBillingBatchMaxIDs {
		return nil, Invalid(fmt.Sprintf("at most %d accounts per batch", sunoBillingBatchMaxIDs))
	}

	var caches map[uuid.UUID]*SunoAccountCachedBilling
	if !force && uc.state != nil {
		caches, _ = uc.state.GetBillingCaches(ctx, unique)
	}

	toFetch := make([]*SunoAccount, 0, len(unique))
	for _, id := range unique {
		acc, err := uc.repo.Get(ctx, id)
		if err != nil {
			res.Errors[id] = err.Error()
			continue
		}
		if acc.AuthType == SunoAuthTypeV0 {
			res.Items[id] = billingSnapshotOf(acc)
			continue
		}
		if !force {
			if cached := caches[id]; cached != nil {
				cachedPlanID := ""
				if cached.Billing != nil {
					cachedPlanID = strings.TrimSpace(cached.Billing.PlanID)
				}
				if canRefreshUpstream && acc.PlanID == "" && cachedPlanID != "" {
					tier := acc.Tier
					if cached.Tier != "" {
						tier = cached.Tier
					}
					if updated, uerr := uc.repo.UpdateProfile(ctx, id, tier, cachedPlanID); uerr == nil {
						acc = updated
					}
				}
				applyCachedBilling(acc, cached)
				res.Items[id] = billingSnapshotOf(acc)
				if cached.Error != "" {
					res.Errors[id] = cached.Error
				}
				continue
			}
			if !canRefreshUpstream || acc.Status != SunoAccountStatusActive {
				res.Items[id] = billingSnapshotOf(acc)
				continue
			}
		}
		toFetch = append(toFetch, acc)
	}

	if len(toFetch) == 0 {
		return res, nil
	}

	var mu sync.Mutex
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(sunoBillingBatchLimit)

	for _, acc := range toFetch {
		acc := acc
		g.Go(func() error {
			refreshed, rerr := uc.refreshBilling(gctx, acc.ID, force)
			mu.Lock()
			defer mu.Unlock()
			if rerr != nil {
				acc.BillingError = rerr.Error()
				res.Items[acc.ID] = billingSnapshotOf(acc)
				res.Errors[acc.ID] = rerr.Error()
				return nil
			}
			res.Items[acc.ID] = billingSnapshotOf(refreshed)
			return nil
		})
	}
	_ = g.Wait()
	return res, nil
}

func billingSnapshotOf(a *SunoAccount) *SunoAccountBillingSnapshot {
	if a == nil {
		return nil
	}
	snap := &SunoAccountBillingSnapshot{
		Tier:           a.Tier,
		Billing:        a.Billing,
		BillingError:   a.BillingError,
		CooldownReason: a.CooldownReason,
	}
	if a.CooldownUntil != nil {
		u := *a.CooldownUntil
		snap.CooldownUntil = &u
	}
	return snap
}

// RunAction executes a bulk action across one or more accounts, continuing on
// per-account errors and returning succeeded/failed counts.
func (uc *SunoAccountUsecase) RunAction(ctx context.Context, action string, ids []uuid.UUID) (*SunoAccountBatchResult, error) {
	if len(ids) == 0 {
		return nil, Invalid("ids must not be empty")
	}
	perm := PermAccountUpdate
	if action == "delete" {
		perm = PermAccountDelete
	}
	if _, err := Require(ctx, perm); err != nil {
		return nil, err
	}

	switch action {
	case "enable", "disable", "delete", "clearCooldown", "refreshBilling", "refreshToken", "resetSuccess", "resetFailures":
	default:
		return nil, Invalid("unknown action")
	}

	res := &SunoAccountBatchResult{}
	for _, id := range ids {
		var err error
		switch action {
		case "enable":
			err = uc.repo.SetStatus(ctx, id, SunoAccountStatusActive, "")
			if err == nil {
				uc.clearAccountRecoveryState(ctx, id)
			}
		case "disable":
			err = uc.repo.SetStatus(ctx, id, SunoAccountStatusDisabled, "")
		case "delete":
			err = uc.repo.Delete(ctx, id)
			if err == nil && uc.state != nil {
				_ = uc.state.DeleteBillingCache(ctx, id)
				_ = uc.state.DeleteOAuthJWT(ctx, id)
				_ = uc.state.ClearAuthFailure(ctx, id)
				_ = uc.state.ClearUnsupportedOperations(ctx, id)
			}
		case "clearCooldown":
			err = uc.repo.ClearCooldown(ctx, id)
		case "resetSuccess":
			err = uc.repo.ResetSuccess(ctx, id)
		case "resetFailures":
			err = uc.repo.ResetFailures(ctx, id)
			if err == nil {
				uc.clearAccountRecoveryState(ctx, id)
			}
		case "refreshToken":
			_, err = uc.RefreshAccountToken(ctx, id, true)
		case "refreshBilling":
			_, err = uc.refreshBilling(ctx, id, true)
		}
		if err != nil {
			res.Failed++
			res.Errors = append(res.Errors, fmt.Sprintf("%s: %s", id, err.Error()))
		} else {
			res.Succeeded++
		}
	}
	return res, nil
}

// RefreshAccountToken refreshes an oauth account's short-lived Clerk JWT,
// caching it exclusively in Redis (never written to Postgres on routine refreshes).
// For v0 API Key accounts, it runs a lightweight upstream connectivity check
// instead of calling Clerk and recovers error status if reachable.
func (uc *SunoAccountUsecase) RefreshAccountToken(ctx context.Context, id uuid.UUID, force bool) (*SunoAccount, error) {
	account, err := uc.repo.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if account.AuthType == SunoAuthTypeV0 {
		res, cerr := uc.checkV0ConnectivityByID(ctx, id)
		if cerr != nil {
			return nil, kerrors.New(502, sunov1.SunoErrorReason_SUNO_UPSTREAM_FAILED.String(), cerr.Error())
		}
		if res == nil || !res.OK {
			msg := "v0 upstream connectivity check failed"
			if res != nil && strings.TrimSpace(res.Message) != "" {
				msg = res.Message
			}
			if res != nil && (res.StatusCode == 401 || res.StatusCode == 403) {
				return nil, kerrors.BadRequest(sunov1.SunoErrorReason_SUNO_INVALID_CREDENTIALS.String(), msg)
			}
			return nil, kerrors.New(502, sunov1.SunoErrorReason_SUNO_UPSTREAM_FAILED.String(), msg)
		}
		if account.Status == SunoAccountStatusError {
			if serr := uc.repo.SetStatus(ctx, id, SunoAccountStatusActive, ""); serr == nil {
				uc.clearAccountRecoveryState(ctx, id)
				account.Status = SunoAccountStatusActive
				account.StatusMessage = ""
				account.CooldownUntil = nil
				account.CooldownReason = ""
			}
		}
		return account, nil
	}
	if account.AuthType != SunoAuthTypeOAuth {
		return nil, ErrSunoUnsupportedAuthType
	}
	_, updated, err := uc.getOAuthAccessToken(ctx, account, force)
	if err != nil {
		return nil, err
	}
	if force && uc.state != nil {
		// Invalidate cached billing so a newly minted JWT (e.g. after a plan
		// upgrade) is picked up on the next billing read rather than waiting
		// for the 30-minute cache TTL.
		_ = uc.state.DeleteBillingCache(ctx, id)
	} else {
		uc.attachCachedBilling(ctx, updated)
	}
	return updated, nil
}

type oauthRefreshResult struct {
	token   string
	account *SunoAccount
}

// getOAuthAccessToken returns a valid Clerk JWT for an oauth account. The
// JWT is cached in Redis for every replica; calls in this process are
// coalesced by singleflight, and one refresh at a time is made across the
// replicas, under a lock in Redis: what a refresh is asked with is rotated
// by the answer, so two at once would each wear out what the other was
// about to keep.
func (uc *SunoAccountUsecase) getOAuthAccessToken(ctx context.Context, account *SunoAccount, force bool) (string, *SunoAccount, error) {
	if uc.oauth == nil {
		return "", nil, ErrSunoUnsupportedAuthType
	}
	id := account.ID
	if !force {
		if jwt, exp, err := uc.state.GetOAuthJWT(ctx, id); err == nil && jwt != "" && oauthJWTFresh(exp) {
			expCopy := exp
			account.TokenExpiresAt = &expCopy
			return jwt, account, nil
		}
	}

	sfKey := id.String()
	if force {
		sfKey += ":force"
	}

	ch := uc.oauthRefreshGroup.DoChan(sfKey, func() (any, error) {
		bgCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sunoOAuthRefreshBudget)
		defer cancel()

		// Re-check Redis in case another replica just populated a fresh JWT.
		if !force {
			if jwt, exp, err := uc.state.GetOAuthJWT(bgCtx, id); err == nil && jwt != "" && oauthJWTFresh(exp) {
				accCopy := *account
				expCopy := exp
				accCopy.TokenExpiresAt = &expCopy
				return oauthRefreshResult{token: jwt, account: &accCopy}, nil
			}
		}

		lockToken, shared, err := uc.takeRefreshRight(bgCtx, account, force)
		if err != nil {
			return nil, err
		}
		if shared != nil {
			return *shared, nil
		}
		if lockToken != "" {
			defer uc.giveRefreshRightBack(id, lockToken)
		}

		freshAcc, err := uc.repo.Get(bgCtx, id)
		if err != nil {
			return nil, err
		}
		proxyURL, err := uc.resolveProxy(bgCtx, freshAcc.ProxyID)
		if err != nil {
			return nil, err
		}
		creds, err := uc.unsealCredentials(freshAcc.CredentialsEncrypted)
		if err != nil {
			if errors.Is(err, ErrSunoCredentialUnsealFailed) {
				log.Error("suno oauth credentials failed to decrypt; check auth.secret_key on this replica", "account_id", id, "err", err)
				return nil, err
			}
			return nil, ErrSunoInvalidCredentials
		}
		if strings.TrimSpace(creds.RefreshToken) == "" {
			return nil, ErrSunoInvalidCredentials
		}

		tok, err := uc.oauth.RefreshSession(bgCtx, proxyURL, creds.RefreshToken, creds.SessionID, creds.ClerkVersion)
		if err != nil {
			var uerr *SunoUpstreamError
			revoked := errors.As(err, &uerr) && uerr.Revoked
			_ = uc.repo.RecordRefreshFailure(bgCtx, id, revoked, err.Error())
			log.Warn("suno oauth token refresh failed", "account_id", id, "revoked", revoked, "err", err)
			// Which of the two it was decides what the gateway does with the
			// account: a revoked session is an error, a failed refresh a
			// cooldown. A revoked one is returned as both, so that what
			// moves on from a failed refresh moves on from it too.
			if revoked {
				return nil, fmt.Errorf("%w: %w: %w", ErrSunoTokenRevoked, ErrSunoTokenRefreshFailed, err)
			}
			return nil, fmt.Errorf("%w: %w", ErrSunoTokenRefreshFailed, err)
		}

		// Only write Postgres when long-lived session metadata was newly discovered
		// or changed, or when recovering from a previous refresh failure / error state.
		needDBUpdate := (tok.SessionID != "" && tok.SessionID != creds.SessionID) ||
			(tok.ClerkVersion != "" && tok.ClerkVersion != creds.ClerkVersion) ||
			freshAcc.Status == SunoAccountStatusError ||
			freshAcc.RefreshFailureCount > 0
		superseded := false
		if needDBUpdate {
			newSessionID := creds.SessionID
			if tok.SessionID != "" {
				newSessionID = tok.SessionID
			}
			newClerkVer := creds.ClerkVersion
			if tok.ClerkVersion != "" {
				newClerkVer = tok.ClerkVersion
			}
			sealed, serr := uc.sealCredentials(SunoAccountCredentials{
				RefreshToken: creds.RefreshToken,
				SessionID:    newSessionID,
				ClerkVersion: newClerkVer,
			})
			if serr == nil {
				wasError := freshAcc.Status == SunoAccountStatusError
				zero := 0
				empty := ""
				applied, updated, uerr := uc.repo.RecoverTokens(bgCtx, id, SunoAccountTokenUpdate{
					CredentialsEncrypted: sealed,
					StatusMessage:        &empty,
					RefreshFailureCount:  &zero,
				}, freshAcc.CredentialsEncrypted)
				switch {
				case uerr != nil:
					log.Warn("suno oauth token write-back failed", "account_id", id, "err", uerr)
				case !applied:
					superseded = true
				default:
					freshAcc = updated
					if wasError && uc.state != nil {
						_ = uc.state.ClearAuthFailure(bgCtx, id)
					}
				}
			}
		}
		if superseded {
			// The account changed while it was being refreshed: the
			// administrator re-imported it or disabled it. Never return the
			// JWT minted from the old credentials.
			log.Warn("suno oauth refresh superseded by a change to the account", "account_id", id)
			again, gerr := uc.repo.Get(bgCtx, id)
			if gerr != nil {
				return nil, gerr
			}
			if again.Status == SunoAccountStatusDisabled {
				return nil, fmt.Errorf("%w: account disabled during refresh", ErrSunoTokenRefreshFailed)
			}
			// If ReimportToken already populated a fresh JWT in Redis, use it.
			if jwt, exp, cerr := uc.state.GetOAuthJWT(bgCtx, id); cerr == nil && jwt != "" && oauthJWTFresh(exp) {
				expCopy := exp
				again.TokenExpiresAt = &expCopy
				return oauthRefreshResult{token: jwt, account: again}, nil
			}
			// Otherwise re-mint once from the fresh credentials.
			freshProxy, perr := uc.resolveProxy(bgCtx, again.ProxyID)
			if perr != nil {
				return nil, perr
			}
			freshCreds, uerr := uc.unsealCredentials(again.CredentialsEncrypted)
			if uerr != nil {
				if errors.Is(uerr, ErrSunoCredentialUnsealFailed) {
					log.Error("suno oauth credentials failed to decrypt after supersession", "account_id", id, "err", uerr)
					return nil, uerr
				}
				return nil, ErrSunoInvalidCredentials
			}
			if strings.TrimSpace(freshCreds.RefreshToken) == "" {
				return nil, ErrSunoInvalidCredentials
			}
			freshTok, rerr := uc.oauth.RefreshSession(bgCtx, freshProxy, freshCreds.RefreshToken, freshCreds.SessionID, freshCreds.ClerkVersion)
			if rerr != nil {
				return nil, fmt.Errorf("%w: %w", ErrSunoTokenRefreshFailed, rerr)
			}
			if ttl := oauthJWTCacheTTL(freshTok.ExpiresAt); ttl > 0 {
				_ = uc.state.SetOAuthJWT(bgCtx, id, freshTok.AccessToken, freshTok.ExpiresAt, ttl)
			}
			expCopy := freshTok.ExpiresAt
			again.TokenExpiresAt = &expCopy
			return oauthRefreshResult{token: freshTok.AccessToken, account: again}, nil
		}

		if ttl := oauthJWTCacheTTL(tok.ExpiresAt); ttl > 0 {
			_ = uc.state.SetOAuthJWT(bgCtx, id, tok.AccessToken, tok.ExpiresAt, ttl)
		}

		expCopy := tok.ExpiresAt
		freshAcc.TokenExpiresAt = &expCopy
		return oauthRefreshResult{token: tok.AccessToken, account: freshAcc}, nil
	})

	select {
	case <-ctx.Done():
		return "", nil, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return "", nil, res.Err
		}
		out := res.Val.(oauthRefreshResult)
		accCopy := *out.account
		return out.token, &accCopy, nil
	}
}

// takeRefreshRight waits for the right to refresh an account's session,
// which one replica holds at a time. What the holder mints is put in the
// cache for the others, so a JWT that arrived there meanwhile is returned in
// place of the right, before it as well as once it is taken: a holder may
// finish between the cache being read and the right being got. A holder
// that takes too long, or has failed, is not waited for past
// RefreshLockWait; and a cache that cannot be reached costs no refresh:
// the right is done without.
func (uc *SunoAccountUsecase) takeRefreshRight(ctx context.Context, account *SunoAccount, force bool) (lockToken string, shared *oauthRefreshResult, err error) {
	id := account.ID
	before, _, _ := uc.state.GetOAuthJWT(ctx, id)
	// mintedMeanwhile reports a JWT put in the cache since this began, and
	// still worth using. A forced refresh has no use for the one it was
	// refused, which may be what is cached.
	mintedMeanwhile := func() *oauthRefreshResult {
		jwt, exp, cerr := uc.state.GetOAuthJWT(ctx, id)
		if cerr != nil || jwt == "" || !oauthJWTFresh(exp) || (force && jwt == before) {
			return nil
		}
		accCopy := *account
		expCopy := exp
		accCopy.TokenExpiresAt = &expCopy
		return &oauthRefreshResult{token: jwt, account: &accCopy}
	}
	t := uc.currentTuning(ctx)
	deadline := time.Now().Add(t.RefreshLockWait)
	for {
		lockToken, err := uc.state.AcquireRefreshLock(ctx, id, t.RefreshLockTTL)
		if err != nil {
			log.Warn("suno oauth refresh lock could not be taken", "account_id", id, "err", err)
			return "", nil, nil
		}
		if lockToken != "" {
			if result := mintedMeanwhile(); result != nil {
				uc.giveRefreshRightBack(id, lockToken)
				return "", result, nil
			}
			return lockToken, nil, nil
		}
		if result := mintedMeanwhile(); result != nil {
			return "", result, nil
		}
		if !time.Now().Before(deadline) {
			if result := mintedMeanwhile(); result != nil {
				return "", result, nil
			}
			log.Warn("suno oauth refresh lock waited out", "account_id", id)
			return "", nil, fmt.Errorf("%w: %w", ErrSunoRefreshLockTimeout, ErrSunoTokenRefreshFailed)
		}
		select {
		case <-ctx.Done():
			return "", nil, ctx.Err()
		case <-time.After(sunoRefreshLockStep):
		}
	}
}

// acquireAccountLock acquires the per-account refresh lock for administrative
// credential mutations (e.g. ReimportToken), waiting up to RefreshLockWait for
// any in-flight refresh to finish and release the lock.
func (uc *SunoAccountUsecase) acquireAccountLock(ctx context.Context, id uuid.UUID) (string, error) {
	if uc.state == nil {
		return "", nil
	}
	t := uc.currentTuning(ctx)
	deadline := time.Now().Add(t.RefreshLockWait)
	for {
		token, err := uc.state.AcquireRefreshLock(ctx, id, t.RefreshLockTTL)
		if err != nil {
			log.Warn("suno account lock could not be taken", "account_id", id, "err", err)
			return "", nil
		}
		if token != "" {
			return token, nil
		}
		if !time.Now().Before(deadline) {
			return "", fmt.Errorf("%w: account refresh in progress", ErrSunoRefreshLockTimeout)
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(sunoRefreshLockStep):
		}
	}
}

func (uc *SunoAccountUsecase) clearAccountRecoveryState(ctx context.Context, id uuid.UUID) {
	_ = uc.repo.ClearCooldown(ctx, id)
	if uc.state != nil {
		_ = uc.state.ClearAuthFailure(ctx, id)
		_ = uc.state.ClearUnsupportedOperations(ctx, id)
		_ = uc.state.ClearUnsupportedModels(ctx, id)
	}
}

// giveRefreshRightBack releases the right to refresh, on a context of its
// own: the refresh's may be spent by then.
func (uc *SunoAccountUsecase) giveRefreshRightBack(id uuid.UUID, lockToken string) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := uc.state.ReleaseRefreshLock(ctx, id, lockToken); err != nil {
		log.Warn("suno oauth refresh lock could not be released", "account_id", id, "err", err)
	}
}

// AccessToken returns a valid upstream credential for an account: a Clerk
// access JWT for oauth accounts, or the unsealed static Bearer API key for v0
// accounts (skipping Clerk/OAuth refresh and Redis JWT caching completely).
func (uc *SunoAccountUsecase) AccessToken(ctx context.Context, id uuid.UUID) (string, *SunoAccount, error) {
	account, err := uc.repo.Get(ctx, id)
	if err != nil {
		return "", nil, err
	}
	if account.AuthType == SunoAuthTypeV0 {
		return uc.getV0APIKey(account)
	}
	if account.AuthType != SunoAuthTypeOAuth {
		return "", nil, ErrSunoUnsupportedAuthType
	}
	return uc.tokenWithBilling(ctx, account, false)
}

// ForceRefreshAccessToken forces a Clerk JWT refresh for oauth accounts.
// Static v0 API keys cannot be refreshed via Clerk and return an empty token.
func (uc *SunoAccountUsecase) ForceRefreshAccessToken(ctx context.Context, id uuid.UUID) (string, *SunoAccount, error) {
	account, err := uc.repo.Get(ctx, id)
	if err != nil {
		return "", nil, err
	}
	if account.AuthType == SunoAuthTypeV0 {
		return "", account, nil
	}
	if account.AuthType != SunoAuthTypeOAuth {
		return "", nil, ErrSunoUnsupportedAuthType
	}
	return uc.tokenWithBilling(ctx, account, true)
}

func (uc *SunoAccountUsecase) getV0APIKey(account *SunoAccount) (string, *SunoAccount, error) {
	creds, err := uc.unsealCredentials(account.CredentialsEncrypted)
	if err != nil {
		if errors.Is(err, ErrSunoCredentialUnsealFailed) {
			log.Error("suno v0 api key failed to decrypt; check auth.secret_key on this replica", "account_id", account.ID, "err", err)
			return "", nil, err
		}
		return "", nil, ErrSunoInvalidCredentials
	}
	key := strings.TrimSpace(creds.APIKey)
	if key == "" {
		return "", nil, ErrSunoInvalidCredentials
	}
	return key, account, nil
}

// tokenWithBilling returns the JWT and the account as getOAuthAccessToken
// gives them, with the cached billing attached. A generation sends the
// account's plan as metadata.user_tier, as the Android app does, and the
// plan is only known from the billing cache.
func (uc *SunoAccountUsecase) tokenWithBilling(ctx context.Context, account *SunoAccount, force bool) (string, *SunoAccount, error) {
	token, withSession, err := uc.getOAuthAccessToken(ctx, account, force)
	if withSession != nil {
		uc.attachCachedBilling(ctx, withSession)
	}
	return token, withSession, err
}

func (uc *SunoAccountUsecase) recordBillingError(ctx context.Context, id uuid.UUID, err error) {
	if uc.state == nil || err == nil {
		return
	}
	prev, _ := uc.state.GetBillingCache(ctx, id)
	cached := &SunoAccountCachedBilling{Error: err.Error()}
	if prev != nil && prev.Billing != nil {
		cached.Tier = prev.Tier
		cached.Billing = prev.Billing
	}
	_ = uc.state.SetBillingCache(ctx, id, cached, sunoBillingErrorCacheTTL)
}

func (uc *SunoAccountUsecase) refreshBilling(ctx context.Context, id uuid.UUID, forceToken bool) (*SunoAccount, error) {
	existing, gerr := uc.repo.Get(ctx, id)
	if gerr != nil {
		return nil, gerr
	}
	if existing != nil && existing.AuthType == SunoAuthTypeV0 {
		// v0 accounts have no Suno Studio billing endpoint; verify connectivity
		// instead so batch verification works cleanly on mixed pools.
		updated, err := uc.RefreshAccountToken(ctx, id, forceToken)
		if err != nil {
			return nil, err
		}
		uc.attachAccountActivity(ctx, []*SunoAccount{updated})
		uc.attachSingleAccountConcurrency(ctx, updated)
		return updated, nil
	}
	if uc.oauth == nil {
		return nil, ErrSunoUnsupportedAuthType
	}
	sfKey := id.String()
	if forceToken {
		sfKey += ":force"
	}
	ch := uc.billingRefreshGroup.DoChan(sfKey, func() (any, error) {
		bgCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sunoBillingRefreshBudget)
		defer cancel()
		return uc.refreshBillingOnce(bgCtx, id, forceToken)
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return nil, res.Err
		}
		acc := res.Val.(*SunoAccount)
		cp := *acc
		return &cp, nil
	}
}

func (uc *SunoAccountUsecase) refreshBillingOnce(ctx context.Context, id uuid.UUID, forceToken bool) (*SunoAccount, error) {
	var (
		accessToken string
		account     *SunoAccount
		err         error
	)
	if forceToken {
		accessToken, account, err = uc.ForceRefreshAccessToken(ctx, id)
	} else {
		accessToken, account, err = uc.AccessToken(ctx, id)
	}
	if err != nil {
		return nil, err
	}
	proxyURL, err := uc.resolveProxy(ctx, account.ProxyID)
	if err != nil {
		return nil, err
	}

	b, err := uc.oauth.GetBilling(ctx, proxyURL, accessToken, id)
	if err != nil && !forceToken {
		var uerr *SunoUpstreamError
		if errors.As(err, &uerr) && uerr.StatusCode == 401 {
			if freshToken, refreshed, rerr := uc.ForceRefreshAccessToken(ctx, id); rerr == nil && freshToken != "" {
				account = refreshed
				b, err = uc.oauth.GetBilling(ctx, proxyURL, freshToken, id)
			}
		}
	}
	if err != nil {
		uc.recordBillingError(ctx, id, err)
		log.Warn("suno studio /api/billing/info/ failed", "account_id", id, "err", err)
		return nil, ErrSunoUpstreamFailed
	}

	tier := normalizeTier(b.Tier)
	billing := b.Billing
	if billing.FetchedAt.IsZero() {
		billing.FetchedAt = uc.currentTime()
	}
	planID := strings.TrimSpace(billing.PlanID)
	if planID == "" {
		planID = account.PlanID
	}
	tierChanged := tier != account.Tier
	if tierChanged || planID != account.PlanID {
		if updated, uerr := uc.repo.UpdateProfile(ctx, id, tier, planID); uerr == nil {
			account = updated
		}
		if tierChanged && uc.state != nil {
			_ = uc.state.ClearUnsupportedOperations(ctx, id)
			_ = uc.state.ClearUnsupportedModels(ctx, id)
		}
	}
	cached := &SunoAccountCachedBilling{
		Tier:    tier,
		Billing: &billing,
	}
	_ = uc.state.SetBillingCache(ctx, id, cached, sunoBillingCacheTTL)
	applyCachedBilling(account, cached)
	uc.syncBillingCooldown(ctx, account, cached.Billing)
	uc.attachAccountActivity(ctx, []*SunoAccount{account})
	uc.attachSingleAccountConcurrency(ctx, account)
	return account, nil
}

func (uc *SunoAccountUsecase) attachSingleAccountConcurrency(ctx context.Context, account *SunoAccount) {
	if uc.state == nil || account == nil {
		return
	}
	ids := []uuid.UUID{account.ID}
	if slots, err := uc.state.GetAccountSlotCounts(ctx, ids); err == nil {
		account.ActiveTasks = slots[account.ID]
	}
	if waits, err := uc.state.GetAccountWaitCounts(ctx, ids); err == nil {
		account.WaitingTasks = waits[account.ID]
	}
}

const (
	sunoAccountHealthBuckets     = 20
	sunoAccountHealthBucketWidth = 10 * time.Minute
)

func (uc *SunoAccountUsecase) attachAccountActivity(ctx context.Context, accounts []*SunoAccount) {
	if uc.usageLogs == nil || len(accounts) == 0 {
		return
	}
	now := uc.currentTime().UTC()
	dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	windowEnd := now.Truncate(sunoAccountHealthBucketWidth).Add(sunoAccountHealthBucketWidth)
	windowStart := windowEnd.Add(-sunoAccountHealthBuckets * sunoAccountHealthBucketWidth)
	since := dayStart
	if windowStart.Before(since) {
		since = windowStart
	}
	logs, err := uc.usageLogs.ListSince(ctx, since)
	if err != nil {
		log.Warn("suno account activity query failed", "err", err)
		return
	}
	computeAccountActivity(accounts, logs, now)
}

func computeAccountActivity(accounts []*SunoAccount, logs []*SunoUsageLog, now time.Time) {
	now = now.UTC()
	dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	rpmStart := now.Add(-time.Minute)
	windowEnd := now.Truncate(sunoAccountHealthBucketWidth).Add(sunoAccountHealthBucketWidth)
	windowStart := windowEnd.Add(-sunoAccountHealthBuckets * sunoAccountHealthBucketWidth)

	type accStats struct {
		today int
		rpm   int
		total [sunoAccountHealthBuckets]int
		ok    [sunoAccountHealthBuckets]int
	}
	byID := make(map[uuid.UUID]*accStats, len(accounts))
	for _, a := range accounts {
		if a == nil {
			continue
		}
		byID[a.ID] = &accStats{}
	}

	isClientOnlyError := func(errType string) bool {
		return errType == UsageErrBadRequest || errType == UsageErrContentRejected
	}

	for _, entry := range logs {
		if entry == nil {
			continue
		}
		at := entry.At.UTC()
		isToday := !at.Before(dayStart)
		isLastMin := !at.Before(rpmStart)
		inWindow := !at.Before(windowStart) && at.Before(windowEnd)
		bucketIdx := -1
		if inWindow {
			bucketIdx = int(at.Sub(windowStart) / sunoAccountHealthBucketWidth)
		}

		// Attribute TodayTasks once per gateway request to the handling account.
		if isToday {
			var ownerID uuid.UUID
			if entry.AccountID != nil {
				ownerID = *entry.AccountID
			} else if len(entry.Attempts) > 0 {
				ownerID, _ = uuid.Parse(entry.Attempts[len(entry.Attempts)-1].AccountID)
			}
			if st := byID[ownerID]; st != nil {
				st.today++
			}
		}

		if len(entry.Attempts) > 0 {
			lastIdx := len(entry.Attempts) - 1
			for i, att := range entry.Attempts {
				aid, err := uuid.Parse(att.AccountID)
				if err != nil {
					continue
				}
				st := byID[aid]
				if st == nil {
					continue
				}
				if isLastMin {
					st.rpm++
				}
				if bucketIdx < 0 || isClientOnlyError(att.Outcome) {
					continue
				}
				succeeded := att.Outcome == UsageStatusSuccess
				if succeeded && i == lastIdx && entry.Status == UsageStatusFailed && entry.ErrorType == UsageErrGenerationFailed {
					succeeded = false
				}
				st.total[bucketIdx]++
				if succeeded {
					st.ok[bucketIdx]++
				}
			}
			continue
		}

		if entry.AccountID == nil {
			continue
		}
		st := byID[*entry.AccountID]
		if st == nil {
			continue
		}
		if isLastMin {
			st.rpm++
		}
		if bucketIdx < 0 || entry.Status == UsageStatusRunning || isClientOnlyError(entry.ErrorType) {
			continue
		}
		st.total[bucketIdx]++
		if entry.Status == UsageStatusSuccess {
			st.ok[bucketIdx]++
		}
	}

	for _, a := range accounts {
		if a == nil {
			continue
		}
		st := byID[a.ID]
		a.TodayTasks = st.today
		a.RPM = st.rpm
		health := make([]SunoAccountHealthBucket, sunoAccountHealthBuckets)
		for i := 0; i < sunoAccountHealthBuckets; i++ {
			if st.total[i] > 0 {
				health[i] = SunoAccountHealthBucket{
					HasData: true,
					Rate:    float64(st.ok[i]) / float64(st.total[i]),
				}
			}
		}
		a.Health = health
	}
}

// outOfCreditsCooldownUntil decides when an exhausted or past-due account
// should next be retried. Paid monthly plans renew credits at NextBillingAt,
// so a 0-credit monthly account cools straight to its next billing cycle
// instead of retrying every few minutes. Yearly plans (where NextBillingAt is
// annual renewal rather than monthly credit reset), free accounts, past-due
// accounts, and accounts without a valid future NextBillingAt fall back to
// fallback (CooldownOutOfCredits).
func outOfCreditsCooldownUntil(now time.Time, b *SunoAccountBilling, fallback time.Duration) (time.Time, string) {
	if b != nil && b.IsPastDue {
		return now.Add(fallback), cooldownPastDue
	}
	if b != nil && b.Credits <= 0 &&
		strings.EqualFold(strings.TrimSpace(b.BillingPeriod), "month") &&
		b.NextBillingAt != nil && b.NextBillingAt.After(now) {
		return *b.NextBillingAt, cooldownOutOfCredits
	}
	return now.Add(fallback), cooldownOutOfCredits
}

// syncBillingCooldown reconciles an account's credit/past-due cooldown with a
// freshly fetched billing snapshot. It never clears unrelated cooldowns such
// as rate_limited, proxy_invalid, or upstream_error.
func (uc *SunoAccountUsecase) syncBillingCooldown(ctx context.Context, account *SunoAccount, b *SunoAccountBilling) {
	if account == nil || b == nil {
		return
	}
	if b.IsPastDue || (!b.CreditsMissing && b.Credits <= 0) {
		until, reason := outOfCreditsCooldownUntil(uc.currentTime(), b, uc.currentTuning(ctx).CooldownOutOfCredits)
		if err := uc.repo.SetCooldown(ctx, account.ID, until, reason); err == nil {
			if account.CooldownUntil == nil || account.CooldownUntil.Before(until) {
				u := until
				account.CooldownUntil = &u
				account.CooldownReason = reason
			}
		}
		return
	}
	if b.CreditsMissing {
		return
	}
	if cleared, err := uc.repo.ClearCooldownIfReason(ctx, account.ID, cooldownOutOfCredits, cooldownPastDue); err == nil && cleared {
		account.CooldownUntil = nil
		account.CooldownReason = ""
	}
}

func (uc *SunoAccountUsecase) sealCredentials(creds SunoAccountCredentials) (string, error) {
	raw, err := json.Marshal(creds)
	if err != nil {
		return "", err
	}
	return uc.box.Seal(string(raw)), nil
}

func (uc *SunoAccountUsecase) unsealCredentials(sealed string) (SunoAccountCredentials, error) {
	plain, err := uc.box.Open(sealed)
	if err != nil {
		return SunoAccountCredentials{}, fmt.Errorf("%w: %w", ErrSunoCredentialUnsealFailed, err)
	}
	var creds SunoAccountCredentials
	if err := json.Unmarshal([]byte(plain), &creds); err != nil {
		return SunoAccountCredentials{}, fmt.Errorf("%w: %w", ErrSunoInvalidCredentials, err)
	}
	return creds, nil
}

func (uc *SunoAccountUsecase) attachCachedBilling(ctx context.Context, a *SunoAccount) {
	if a == nil || a.AuthType == SunoAuthTypeV0 {
		return
	}
	if a.AuthType == SunoAuthTypeOAuth && a.TokenExpiresAt == nil {
		if _, exp, err := uc.state.GetOAuthJWT(ctx, a.ID); err == nil && !exp.IsZero() {
			expCopy := exp
			a.TokenExpiresAt = &expCopy
		}
	}
	cached, err := uc.state.GetBillingCache(ctx, a.ID)
	if err != nil || cached == nil {
		return
	}
	applyCachedBilling(a, cached)
}

func applyCachedBilling(a *SunoAccount, cached *SunoAccountCachedBilling) {
	if cached == nil {
		return
	}
	a.Billing = cached.Billing
	a.BillingError = cached.Error
	if a.PlanID == "" && cached.Billing != nil && strings.TrimSpace(cached.Billing.PlanID) != "" {
		a.PlanID = strings.TrimSpace(cached.Billing.PlanID)
	}
}

func oauthJWTFresh(expiresAt time.Time) bool {
	if expiresAt.IsZero() {
		return false
	}
	return time.Until(expiresAt) > sunoOAuthSafetyWin
}

func oauthJWTCacheTTL(expiresAt time.Time) time.Duration {
	if expiresAt.IsZero() {
		return 0
	}
	rem := time.Until(expiresAt)
	if rem <= 5*time.Second {
		return 0
	}
	return rem
}

// normalizeTier names the plan from what billing says: the subscription
// type, or the plan's key or name. Platinum's plan key is "artist"
// (GET /api/billing/usage-plans/, 2026-12-02), so it is matched before the
// others. No subscription at all is free; one not known by name is paid.
func normalizeTier(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case s == "" || strings.Contains(s, "free"):
		return SunoTierFree
	case strings.Contains(s, "platinum") || strings.Contains(s, "artist"):
		return SunoTierPlatinum
	case strings.Contains(s, "premier"):
		return SunoTierPremier
	case strings.Contains(s, "pro"):
		return SunoTierPro
	default:
		return SunoTierPaid
	}
}

func shortID(s string) string {
	if len(s) <= 8 {
		return s
	}
	return s[:8]
}
