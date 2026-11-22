package biz

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	sunov1 "github.com/aapeli/suno2api-go/api/suno/v1"
	"github.com/aapeli/suno2api-go/internal/conf"
	"github.com/aapeli/suno2api-go/internal/pkg/secure"

	kerrors "github.com/go-kratos/kratos/v3/errors"
	"github.com/go-kratos/kratos/v3/log"
	"github.com/google/uuid"
)

const (
	SunoAuthTypeMCP   = "mcp"
	SunoAuthTypeOAuth = "oauth"

	SunoAccountStatusActive   = "active"
	SunoAccountStatusDisabled = "disabled"
	SunoAccountStatusError    = "error"

	SunoTierFree    = "free"
	SunoTierPro     = "pro"
	SunoTierPremier = "premier"

	// Suno MCP OAuth defaults (see docs/suno-v0/suno_mcp_oauth.py).
	SunoMCPDefaultRedirectURI = "http://localhost:8941/callback"
	SunoMCPDefaultScope       = "api:v0 credits:spend download library:read library:search library:write offline_access profile:read"
	SunoMCPDefaultClientName  = "suno2api"
	SunoMCPAuthorizeURL       = "https://studio-api-prod.suno.com/api/v2/external/oauth/authorize/"

	sunoMCPFlowTTL       = 15 * time.Minute
	sunoRefreshLockTTL   = 30 * time.Second
	sunoRefreshSafetyWin = 2 * time.Minute
	sunoOAuthSafetyWin   = 15 * time.Second
	sunoBillingCacheTTL  = 5 * time.Minute
	sunoCredBoxPurpose   = "suno-account-credentials"

	// TaskSunoSyncAccounts is the periodic Asynq job that refreshes active oauth
	// accounts' Clerk sessions and Studio /api/billing/info/ into Redis.
	TaskSunoSyncAccounts = "suno:sync_accounts"
)

var (
	ErrSunoAccountNotFound     = kerrors.NotFound(sunov1.SunoErrorReason_SUNO_ACCOUNT_NOT_FOUND.String(), "Suno account not found")
	ErrSunoMCPFlowExpired      = kerrors.BadRequest(sunov1.SunoErrorReason_SUNO_MCP_FLOW_EXPIRED.String(), "MCP authorization link has expired or was already used")
	ErrSunoMCPRegisterFailed   = kerrors.New(502, sunov1.SunoErrorReason_SUNO_MCP_REGISTER_FAILED.String(), "Failed to register OAuth client with Suno")
	ErrSunoMCPExchangeFailed   = kerrors.BadRequest(sunov1.SunoErrorReason_SUNO_MCP_EXCHANGE_FAILED.String(), "Failed to exchange authorization code with Suno")
	ErrSunoTokenRefreshFailed  = kerrors.New(502, sunov1.SunoErrorReason_SUNO_TOKEN_REFRESH_FAILED.String(), "Failed to refresh Suno token")
	ErrSunoUpstreamFailed      = kerrors.New(502, sunov1.SunoErrorReason_SUNO_UPSTREAM_FAILED.String(), "Suno upstream request failed")
	ErrSunoInvalidCredentials  = kerrors.BadRequest(sunov1.SunoErrorReason_SUNO_INVALID_CREDENTIALS.String(), "Invalid Suno credentials")
	ErrSunoUnsupportedAuthType = kerrors.BadRequest(sunov1.SunoErrorReason_SUNO_UNSUPPORTED_AUTH_TYPE.String(), "Unsupported Suno auth type")
)

// SunoUpstreamError represents a classified error returned by Suno OAuth or v0 APIs.
type SunoUpstreamError struct {
	StatusCode int
	Code       string
	Message    string
	Revoked    bool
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

// SunoMCPGrant holds the non-secret metadata of an MCP OAuth grant.
type SunoMCPGrant struct {
	ClientID string
	Scopes   []string
}

// SunoMCPAuthFlow is returned when starting an MCP OAuth authorization.
type SunoMCPAuthFlow struct {
	FlowID  string
	AuthURL string
	State   string
}

// PendingMCPFlow is the short-lived authorization state stored in Redis.
type PendingMCPFlow struct {
	ClientID    string `json:"client_id"`
	Verifier    string `json:"verifier"`
	State       string `json:"state"`
	RedirectURI string `json:"redirect_uri"`
	Scope       string `json:"scope"`
}

// SunoAccountCredentials is the plaintext secret payload sealed at rest.
// For oauth accounts, only long-lived Clerk credentials (RefreshToken,
// SessionID, ClerkVersion) are stored in Postgres; short-lived JWTs live
// exclusively in Redis.
type SunoAccountCredentials struct {
	RefreshToken string `json:"refresh_token"`
	AccessToken  string `json:"access_token,omitempty"`
	SessionID    string `json:"session_id,omitempty"`
	ClerkVersion string `json:"clerk_version,omitempty"`
}

// SunoAccountBillingReplenish describes periodic credit replenishment.
type SunoAccountBillingReplenish struct {
	Credits      int32 `json:"credits"`
	IntervalSecs int32 `json:"interval_secs"`
}

// SunoAccountBilling is cached live usage/billing info from Suno.
type SunoAccountBilling struct {
	Credits            int32                        `json:"credits"`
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

// SunoAccountCachedBilling bundles billing, models and last fetch error in Redis.
type SunoAccountCachedBilling struct {
	Tier    string              `json:"tier,omitempty"`
	Billing *SunoAccountBilling `json:"billing,omitempty"`
	Models  []SunoAccountModel  `json:"models,omitempty"`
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
	MCP                  *SunoMCPGrant
	Status               string
	StatusMessage        string
	CooldownUntil        *time.Time
	CooldownReason       string
	Tier                 string
	CredentialsEncrypted string
	Billing              *SunoAccountBilling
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
	Health               []SunoAccountHealthBucket
	Models               []SunoAccountModel
	TodayTasks           int
	RPM                  int
}

// SunoCredentialsInput carries credentials submitted by an operator.
type SunoCredentialsInput struct {
	AuthType          string
	MCPFlowID         string
	MCPCode           string
	MCPClientID       string
	MCPRefreshToken   string
	OAuthRefreshToken string
	OAuthSessionID    string
}

// SunoAccountImportInput is the input to import a new account.
type SunoAccountImportInput struct {
	Credentials SunoCredentialsInput
	GroupID     *uuid.UUID
	Weight      int
	ProxyID     *uuid.UUID
}

// SunoAccountUpdateInput edits metadata and scheduling fields of an account.
type SunoAccountUpdateInput struct {
	Name     string
	Note     string
	Priority int
	Weight   int
	GroupID  *uuid.UUID
	ProxyID  *uuid.UUID
}

// SunoAccountTokenUpdate persists refreshed or reimported tokens.
type SunoAccountTokenUpdate struct {
	CredentialsEncrypted string
	MCPClientID          *string
	MCPScopes            []string
	TokenExpiresAt       *time.Time
	Tier                 *string
	Status               *string
	StatusMessage        *string
	RefreshFailureCount  *int
}

// SunoAccountBatchResult summarizes a batch import or bulk action.
type SunoAccountBatchResult struct {
	Succeeded int
	Failed    int
	Errors    []string
}

// SunoMCPTokenSet is returned by Suno's OAuth token endpoint.
type SunoMCPTokenSet struct {
	AccessToken  string
	RefreshToken string
	ExpiresIn    int
	Scope        string
}

// SunoProfile is returned by GET /v0/me.
type SunoProfile struct {
	Handle      string
	DisplayName string
	AvatarURL   string
	ProfileURL  string
}

// SunoUsage is returned by GET /v0/account/usage.
type SunoUsage struct {
	Tier          string
	AllowedModels []string
	Features      []string
	Billing       SunoAccountBilling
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
type SunoAccountRepo interface {
	List(ctx context.Context) ([]*SunoAccount, error)
	Get(ctx context.Context, id uuid.UUID) (*SunoAccount, error)
	Create(ctx context.Context, a *SunoAccount) (*SunoAccount, error)
	Update(ctx context.Context, id uuid.UUID, in SunoAccountUpdateInput) (*SunoAccount, error)
	UpdateTokens(ctx context.Context, id uuid.UUID, upd SunoAccountTokenUpdate) (*SunoAccount, error)
	UpdateTier(ctx context.Context, id uuid.UUID, tier string) (*SunoAccount, error)
	SetStatus(ctx context.Context, id uuid.UUID, status, message string) error
	SetCooldown(ctx context.Context, id uuid.UUID, until time.Time, reason string) error
	ClearCooldown(ctx context.Context, id uuid.UUID) error
	RecordCallResult(ctx context.Context, id uuid.UUID, success bool, at time.Time) error
	ResetSuccess(ctx context.Context, id uuid.UUID) error
	ResetFailures(ctx context.Context, id uuid.UUID) error
	RecordRefreshFailure(ctx context.Context, id uuid.UUID, markError bool, message string) error
	Reorder(ctx context.Context, ids []uuid.UUID) error
	Delete(ctx context.Context, id uuid.UUID) error
}

// SunoAccountStateRepo stores short-lived OAuth JWTs, distributed refresh
// locks, live billing caches, and legacy MCP OAuth flows in Redis.
type SunoAccountStateRepo interface {
	SaveMCPFlow(ctx context.Context, flowID string, flow *PendingMCPFlow, ttl time.Duration) error
	TakeMCPFlow(ctx context.Context, flowID string) (*PendingMCPFlow, error)
	// AcquireRefreshLock acquires a single-key distributed lock for accountID.
	// Release must be called when unlock != nil.
	AcquireRefreshLock(ctx context.Context, accountID uuid.UUID, ttl time.Duration) (unlock func(context.Context), ok bool, err error)
	GetOAuthJWT(ctx context.Context, accountID uuid.UUID) (jwt string, expiresAt time.Time, err error)
	SetOAuthJWT(ctx context.Context, accountID uuid.UUID, jwt string, expiresAt time.Time, ttl time.Duration) error
	DeleteOAuthJWT(ctx context.Context, accountID uuid.UUID) error
	GetBillingCache(ctx context.Context, accountID uuid.UUID) (*SunoAccountCachedBilling, error)
	SetBillingCache(ctx context.Context, accountID uuid.UUID, b *SunoAccountCachedBilling, ttl time.Duration) error
	DeleteBillingCache(ctx context.Context, accountID uuid.UUID) error
}

// SunoOAuthClient talks to Suno's Clerk auth host (auth.suno.com) and Studio
// billing endpoint (studio-api-prod.suno.com/api/billing/info/).
type SunoOAuthClient interface {
	RefreshSession(ctx context.Context, proxyURL *url.URL, refreshToken, sessionID, clerkVersion string) (*SunoOAuthTokenSet, error)
	GetBilling(ctx context.Context, proxyURL *url.URL, accessToken string) (*SunoOAuthBilling, error)
}

// SunoMCPClient talks to Suno's OAuth 2.1 endpoints and /v0 account endpoints.
// Transitional only — new account enrollment uses SunoOAuthClient.
type SunoMCPClient interface {
	RegisterClient(ctx context.Context, proxyURL *url.URL, clientName, redirectURI string) (clientID string, err error)
	ExchangeCode(ctx context.Context, proxyURL *url.URL, clientID, code, redirectURI, verifier string) (*SunoMCPTokenSet, error)
	RefreshToken(ctx context.Context, proxyURL *url.URL, clientID, refreshToken string) (*SunoMCPTokenSet, error)
	GetMe(ctx context.Context, proxyURL *url.URL, accessToken string) (*SunoProfile, error)
	GetUsage(ctx context.Context, proxyURL *url.URL, accessToken string) (*SunoUsage, error)
}

// SunoAccountUsecase manages upstream Suno accounts.
type SunoAccountUsecase struct {
	repo    SunoAccountRepo
	state   SunoAccountStateRepo
	oauth   SunoOAuthClient
	mcp     SunoMCPClient
	proxies SunoProxyResolver
	box     *secure.Box
}

// NewSunoAccountUsecase wires the usecase with a dedicated credential sealing box.
func NewSunoAccountUsecase(repo SunoAccountRepo, state SunoAccountStateRepo, oauth SunoOAuthClient, mcp SunoMCPClient, proxies SunoProxyResolver, c *conf.Auth) (*SunoAccountUsecase, error) {
	box, err := secure.NewBox(c.GetSecretKey(), sunoCredBoxPurpose)
	if err != nil {
		return nil, fmt.Errorf("suno account box: %w", err)
	}
	return &SunoAccountUsecase{
		repo:    repo,
		state:   state,
		oauth:   oauth,
		mcp:     mcp,
		proxies: proxies,
		box:     box,
	}, nil
}

// NewSunoAccountUsecaseWithBox is a constructor for tests supplying a box directly.
func NewSunoAccountUsecaseWithBox(repo SunoAccountRepo, state SunoAccountStateRepo, oauth SunoOAuthClient, mcp SunoMCPClient, proxies SunoProxyResolver, box *secure.Box) *SunoAccountUsecase {
	return &SunoAccountUsecase{repo: repo, state: state, oauth: oauth, mcp: mcp, proxies: proxies, box: box}
}

func (uc *SunoAccountUsecase) resolveProxy(ctx context.Context, proxyID *uuid.UUID) (*url.URL, error) {
	if proxyID == nil || uc.proxies == nil {
		return nil, nil
	}
	return uc.proxies.ResolveProxyURL(ctx, proxyID)
}

// StartMcpAuth registers a dynamic OAuth client with Suno and stores the PKCE
// flow in Redis for single-use completion.
func (uc *SunoAccountUsecase) StartMcpAuth(ctx context.Context) (*SunoMCPAuthFlow, error) {
	if _, err := Require(ctx, PermAccountCreate); err != nil {
		return nil, err
	}
	clientID, err := uc.mcp.RegisterClient(ctx, nil, SunoMCPDefaultClientName, SunoMCPDefaultRedirectURI)
	if err != nil {
		log.Warn("suno mcp register failed", "err", err)
		return nil, ErrSunoMCPRegisterFailed
	}

	flowID := secure.NewToken()
	state := randomURLToken(16)
	verifier := randomURLToken(48)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	pending := &PendingMCPFlow{
		ClientID:    clientID,
		Verifier:    verifier,
		State:       state,
		RedirectURI: SunoMCPDefaultRedirectURI,
		Scope:       SunoMCPDefaultScope,
	}
	if err := uc.state.SaveMCPFlow(ctx, flowID, pending, sunoMCPFlowTTL); err != nil {
		return nil, err
	}

	params := url.Values{
		"client_id":             {clientID},
		"response_type":         {"code"},
		"redirect_uri":          {SunoMCPDefaultRedirectURI},
		"scope":                 {SunoMCPDefaultScope},
		"state":                 {state},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
	}
	return &SunoMCPAuthFlow{
		FlowID:  flowID,
		AuthURL: SunoMCPAuthorizeURL + "?" + params.Encode(),
		State:   state,
	}, nil
}

// ListAccounts returns all upstream accounts enriched with cached billing info.
func (uc *SunoAccountUsecase) ListAccounts(ctx context.Context) ([]*SunoAccount, error) {
	if _, err := Require(ctx, PermAccountRead); err != nil {
		return nil, err
	}
	accounts, err := uc.repo.List(ctx)
	if err != nil {
		return nil, err
	}
	for _, a := range accounts {
		uc.attachCachedBilling(ctx, a)
	}
	return accounts, nil
}

// ImportAccount validates credentials with Suno and persists a new account.
func (uc *SunoAccountUsecase) ImportAccount(ctx context.Context, in SunoAccountImportInput) (*SunoAccount, error) {
	if _, err := Require(ctx, PermAccountCreate); err != nil {
		return nil, err
	}
	return uc.importOne(ctx, in)
}

// BatchImportAccounts imports multiple accounts with shared group/weight/proxy.
func (uc *SunoAccountUsecase) BatchImportAccounts(ctx context.Context, items []SunoCredentialsInput, groupID *uuid.UUID, weight int, proxyID *uuid.UUID) (*SunoAccountBatchResult, error) {
	if _, err := Require(ctx, PermAccountCreate); err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, Invalid("accounts must not be empty")
	}
	res := &SunoAccountBatchResult{}
	for i, cred := range items {
		_, err := uc.importOne(ctx, SunoAccountImportInput{
			Credentials: cred,
			GroupID:     groupID,
			Weight:      weight,
			ProxyID:     proxyID,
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
	if in.Credentials.AuthType != SunoAuthTypeOAuth {
		if in.Credentials.AuthType == SunoAuthTypeMCP {
			return nil, ErrSunoUnsupportedAuthType
		}
		return nil, Invalid("auth_type must be oauth")
	}
	if uc.oauth == nil {
		return nil, ErrSunoUnsupportedAuthType
	}
	refreshToken := strings.TrimSpace(in.Credentials.OAuthRefreshToken)
	if refreshToken == "" || strings.ContainsAny(refreshToken, "\r\n\t ") {
		return nil, ErrSunoInvalidCredentials
	}

	weight := in.Weight
	if weight <= 0 {
		weight = 1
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

	name := strings.TrimSpace(tok.Email)
	if name == "" {
		name = strings.TrimSpace(tok.Username)
	}
	if name == "" {
		name = "suno-" + shortID(tok.SessionID)
	}

	tier := SunoTierFree
	var cached *SunoAccountCachedBilling
	if b, berr := uc.oauth.GetBilling(ctx, proxyURL, tok.AccessToken); berr == nil && b != nil {
		tier = normalizeTier(b.Tier)
		cached = &SunoAccountCachedBilling{
			Tier:    tier,
			Billing: &b.Billing,
			Models:  b.Models,
		}
	} else if berr != nil {
		log.Warn("suno studio billing failed on import", "err", berr)
		cached = &SunoAccountCachedBilling{Error: berr.Error()}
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
		AuthType:             SunoAuthTypeOAuth,
		Status:               SunoAccountStatusActive,
		Tier:                 tier,
		CredentialsEncrypted: sealed,
		Weight:               weight,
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
		_ = uc.state.SetBillingCache(ctx, account.ID, cached, sunoBillingCacheTTL)
		applyCachedBilling(account, cached)
	}
	return account, nil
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
	if cred.AuthType != SunoAuthTypeOAuth {
		if cred.AuthType == SunoAuthTypeMCP {
			return nil, ErrSunoUnsupportedAuthType
		}
		return nil, Invalid("auth_type must be oauth")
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
	if existing.Status == SunoAccountStatusError {
		active := SunoAccountStatusActive
		upd.Status = &active
	}

	var cached *SunoAccountCachedBilling
	if b, berr := uc.oauth.GetBilling(ctx, proxyURL, tok.AccessToken); berr == nil && b != nil {
		t := normalizeTier(b.Tier)
		upd.Tier = &t
		cached = &SunoAccountCachedBilling{
			Tier:    t,
			Billing: &b.Billing,
			Models:  b.Models,
		}
	}

	updated, err := uc.repo.UpdateTokens(ctx, id, upd)
	if err != nil {
		return nil, err
	}
	_ = uc.state.DeleteOAuthJWT(ctx, id)
	if ttl := oauthJWTCacheTTL(tok.ExpiresAt); ttl > 0 {
		_ = uc.state.SetOAuthJWT(ctx, id, tok.AccessToken, tok.ExpiresAt, ttl)
		exp := tok.ExpiresAt
		updated.TokenExpiresAt = &exp
	}
	if cached != nil {
		_ = uc.state.SetBillingCache(ctx, id, cached, sunoBillingCacheTTL)
		applyCachedBilling(updated, cached)
	} else {
		uc.attachCachedBilling(ctx, updated)
	}
	return updated, nil
}

// UpdateAccount updates editable metadata and scheduling fields.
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
	updated, err := uc.repo.Update(ctx, id, in)
	if err != nil {
		return nil, err
	}
	uc.attachCachedBilling(ctx, updated)
	return updated, nil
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

// RefreshBilling fetches live usage and credits from Suno, refreshing the
// access token first if it is expired or near expiry.
func (uc *SunoAccountUsecase) RefreshBilling(ctx context.Context, id uuid.UUID) (*SunoAccount, error) {
	if _, err := Require(ctx, PermAccountUpdate); err != nil {
		return nil, err
	}
	return uc.refreshBilling(ctx, id)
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
		case "disable":
			err = uc.repo.SetStatus(ctx, id, SunoAccountStatusDisabled, "")
		case "delete":
			err = uc.repo.Delete(ctx, id)
			if err == nil {
				_ = uc.state.DeleteBillingCache(ctx, id)
				_ = uc.state.DeleteOAuthJWT(ctx, id)
			}
		case "clearCooldown":
			err = uc.repo.ClearCooldown(ctx, id)
		case "resetSuccess":
			err = uc.repo.ResetSuccess(ctx, id)
		case "resetFailures":
			err = uc.repo.ResetFailures(ctx, id)
		case "refreshToken":
			_, err = uc.RefreshAccountToken(ctx, id, true)
		case "refreshBilling":
			_, err = uc.refreshBilling(ctx, id)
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

// RefreshAccountToken refreshes an account's access token under a cluster-safe
// single-key Redis lock. For oauth accounts, short-lived Clerk JWTs are cached
// exclusively in Redis (never written to Postgres on routine refreshes).
func (uc *SunoAccountUsecase) RefreshAccountToken(ctx context.Context, id uuid.UUID, force bool) (*SunoAccount, error) {
	account, err := uc.repo.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if account.AuthType == SunoAuthTypeOAuth {
		_, updated, err := uc.getOAuthAccessToken(ctx, account, force)
		if err != nil {
			return nil, err
		}
		uc.attachCachedBilling(ctx, updated)
		return updated, nil
	}
	if account.AuthType != SunoAuthTypeMCP {
		return nil, ErrSunoUnsupportedAuthType
	}
	if !force && tokenFresh(account.TokenExpiresAt) {
		return account, nil
	}

	unlock, err := uc.acquireRefreshLockWithRetry(ctx, id)
	if err != nil {
		return nil, err
	}
	defer unlock(ctx)

	// Re-read after acquiring the lock in case another replica just refreshed.
	account, err = uc.repo.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if !force && tokenFresh(account.TokenExpiresAt) {
		return account, nil
	}
	if account.MCP == nil || account.MCP.ClientID == "" {
		return nil, ErrSunoInvalidCredentials
	}

	proxyURL, err := uc.resolveProxy(ctx, account.ProxyID)
	if err != nil {
		return nil, err
	}

	creds, err := uc.unsealCredentials(account.CredentialsEncrypted)
	if err != nil || strings.TrimSpace(creds.RefreshToken) == "" {
		return nil, ErrSunoInvalidCredentials
	}

	tok, err := uc.mcp.RefreshToken(ctx, proxyURL, account.MCP.ClientID, creds.RefreshToken)
	if err != nil {
		var uerr *SunoUpstreamError
		revoked := errors.As(err, &uerr) && uerr.Revoked
		_ = uc.repo.RecordRefreshFailure(ctx, id, revoked, err.Error())
		log.Warn("suno mcp token refresh failed", "account_id", id, "revoked", revoked, "err", err)
		return nil, ErrSunoTokenRefreshFailed
	}

	newRefresh := tok.RefreshToken
	if newRefresh == "" {
		newRefresh = creds.RefreshToken
	}
	sealed, err := uc.sealCredentials(SunoAccountCredentials{
		RefreshToken: newRefresh,
		AccessToken:  tok.AccessToken,
	})
	if err != nil {
		return nil, err
	}

	expiresAt := tokenExpiry(tok.ExpiresIn)
	zero := 0
	empty := ""
	upd := SunoAccountTokenUpdate{
		CredentialsEncrypted: sealed,
		TokenExpiresAt:       &expiresAt,
		StatusMessage:        &empty,
		RefreshFailureCount:  &zero,
	}
	if tok.Scope != "" {
		upd.MCPScopes = splitScopes(tok.Scope)
	}
	if account.Status == SunoAccountStatusError {
		active := SunoAccountStatusActive
		upd.Status = &active
	}

	updated, err := uc.repo.UpdateTokens(ctx, id, upd)
	if err != nil {
		return nil, err
	}
	uc.attachCachedBilling(ctx, updated)
	return updated, nil
}

// getOAuthAccessToken returns a valid Clerk JWT for an oauth account, caching
// it exclusively in Redis and refreshing under a single-key distributed lock.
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

	unlock, err := uc.acquireRefreshLockWithRetry(ctx, id)
	if err != nil {
		return "", nil, err
	}
	defer unlock(ctx)

	// Re-check Redis under lock in case another replica just refreshed.
	if !force {
		if jwt, exp, err := uc.state.GetOAuthJWT(ctx, id); err == nil && jwt != "" && oauthJWTFresh(exp) {
			expCopy := exp
			account.TokenExpiresAt = &expCopy
			return jwt, account, nil
		}
	}

	account, err = uc.repo.Get(ctx, id)
	if err != nil {
		return "", nil, err
	}
	proxyURL, err := uc.resolveProxy(ctx, account.ProxyID)
	if err != nil {
		return "", nil, err
	}
	creds, err := uc.unsealCredentials(account.CredentialsEncrypted)
	if err != nil || strings.TrimSpace(creds.RefreshToken) == "" {
		return "", nil, ErrSunoInvalidCredentials
	}

	tok, err := uc.oauth.RefreshSession(ctx, proxyURL, creds.RefreshToken, creds.SessionID, creds.ClerkVersion)
	if err != nil {
		var uerr *SunoUpstreamError
		revoked := errors.As(err, &uerr) && uerr.Revoked
		_ = uc.repo.RecordRefreshFailure(ctx, id, revoked, err.Error())
		log.Warn("suno oauth token refresh failed", "account_id", id, "revoked", revoked, "err", err)
		return "", nil, ErrSunoTokenRefreshFailed
	}

	if ttl := oauthJWTCacheTTL(tok.ExpiresAt); ttl > 0 {
		_ = uc.state.SetOAuthJWT(ctx, id, tok.AccessToken, tok.ExpiresAt, ttl)
	}

	// Only write Postgres when long-lived session metadata was newly discovered
	// or when recovering from a previous refresh failure / error state.
	needDBUpdate := (creds.SessionID == "" && tok.SessionID != "") ||
		account.Status == SunoAccountStatusError ||
		account.RefreshFailureCount > 0
	if needDBUpdate {
		newSessionID := creds.SessionID
		if newSessionID == "" {
			newSessionID = tok.SessionID
		}
		newClerkVer := creds.ClerkVersion
		if newClerkVer == "" {
			newClerkVer = tok.ClerkVersion
		}
		sealed, serr := uc.sealCredentials(SunoAccountCredentials{
			RefreshToken: creds.RefreshToken,
			SessionID:    newSessionID,
			ClerkVersion: newClerkVer,
		})
		if serr == nil {
			zero := 0
			empty := ""
			upd := SunoAccountTokenUpdate{
				CredentialsEncrypted: sealed,
				StatusMessage:        &empty,
				RefreshFailureCount:  &zero,
			}
			if account.Status == SunoAccountStatusError {
				active := SunoAccountStatusActive
				upd.Status = &active
			}
			if updated, uerr := uc.repo.UpdateTokens(ctx, id, upd); uerr == nil {
				account = updated
			}
		}
	}

	expCopy := tok.ExpiresAt
	account.TokenExpiresAt = &expCopy
	return tok.AccessToken, account, nil
}

// AccessToken returns a valid access token for an upstream account, refreshing
// it under the distributed lock if needed.
func (uc *SunoAccountUsecase) AccessToken(ctx context.Context, id uuid.UUID) (string, *SunoAccount, error) {
	account, err := uc.repo.Get(ctx, id)
	if err != nil {
		return "", nil, err
	}
	if account.AuthType == SunoAuthTypeOAuth {
		return uc.getOAuthAccessToken(ctx, account, false)
	}
	account, err = uc.RefreshAccountToken(ctx, id, false)
	if err != nil {
		return "", nil, err
	}
	creds, err := uc.unsealCredentials(account.CredentialsEncrypted)
	if err != nil {
		return "", nil, ErrSunoInvalidCredentials
	}
	if creds.AccessToken == "" {
		account, err = uc.RefreshAccountToken(ctx, id, true)
		if err != nil {
			return "", nil, err
		}
		creds, err = uc.unsealCredentials(account.CredentialsEncrypted)
		if err != nil || creds.AccessToken == "" {
			return "", nil, ErrSunoInvalidCredentials
		}
	}
	return creds.AccessToken, account, nil
}

// ForceRefreshAccessToken forces a single distributed-locked token refresh and
// returns the newly minted access token.
func (uc *SunoAccountUsecase) ForceRefreshAccessToken(ctx context.Context, id uuid.UUID) (string, *SunoAccount, error) {
	account, err := uc.repo.Get(ctx, id)
	if err != nil {
		return "", nil, err
	}
	if account.AuthType == SunoAuthTypeOAuth {
		return uc.getOAuthAccessToken(ctx, account, true)
	}
	account, err = uc.RefreshAccountToken(ctx, id, true)
	if err != nil {
		return "", nil, err
	}
	creds, err := uc.unsealCredentials(account.CredentialsEncrypted)
	if err != nil || creds.AccessToken == "" {
		return "", nil, ErrSunoInvalidCredentials
	}
	return creds.AccessToken, account, nil
}

// SyncActiveAccounts is called by the periodic worker job (TaskSunoSyncAccounts)
// to keep active oauth accounts' Clerk sessions warm, refresh /api/billing/info/
// into Redis, cool down zero-credit accounts, and mark revoked sessions as error.
func (uc *SunoAccountUsecase) SyncActiveAccounts(ctx context.Context) (synced, cooled, failed int, err error) {
	items, err := uc.repo.List(ctx)
	if err != nil {
		return 0, 0, 0, err
	}
	now := time.Now().UTC()
	for _, acc := range items {
		if acc.AuthType != SunoAuthTypeOAuth || acc.Status != SunoAccountStatusActive {
			continue
		}
		updated, rerr := uc.refreshBilling(ctx, acc.ID)
		if rerr != nil {
			failed++
			continue
		}
		synced++
		if updated != nil && updated.Billing != nil && updated.Billing.Credits <= 0 {
			if cerr := uc.repo.SetCooldown(ctx, acc.ID, now.Add(sunoCooldownCredits), "credits exhausted"); cerr == nil {
				cooled++
			}
		}
	}
	return synced, cooled, failed, nil
}

func (uc *SunoAccountUsecase) refreshBilling(ctx context.Context, id uuid.UUID) (*SunoAccount, error) {
	accessToken, account, err := uc.AccessToken(ctx, id)
	if err != nil {
		return nil, err
	}
	proxyURL, err := uc.resolveProxy(ctx, account.ProxyID)
	if err != nil {
		return nil, err
	}

	if account.AuthType == SunoAuthTypeOAuth {
		if uc.oauth == nil {
			return nil, ErrSunoUnsupportedAuthType
		}
		b, err := uc.oauth.GetBilling(ctx, proxyURL, accessToken)
		if err != nil {
			var uerr *SunoUpstreamError
			if errors.As(err, &uerr) && uerr.StatusCode == 401 {
				if freshToken, refreshed, rerr := uc.ForceRefreshAccessToken(ctx, id); rerr == nil && freshToken != "" {
					account = refreshed
					b, err = uc.oauth.GetBilling(ctx, proxyURL, freshToken)
				}
			}
		}
		if err != nil {
			cached := &SunoAccountCachedBilling{Error: err.Error()}
			_ = uc.state.SetBillingCache(ctx, id, cached, time.Minute)
			log.Warn("suno studio /api/billing/info/ failed", "account_id", id, "err", err)
			return nil, ErrSunoUpstreamFailed
		}

		tier := normalizeTier(b.Tier)
		if tier != account.Tier {
			if updated, uerr := uc.repo.UpdateTier(ctx, id, tier); uerr == nil {
				account = updated
			}
		}
		cached := &SunoAccountCachedBilling{
			Tier:    tier,
			Billing: &b.Billing,
			Models:  b.Models,
		}
		_ = uc.state.SetBillingCache(ctx, id, cached, sunoBillingCacheTTL)
		applyCachedBilling(account, cached)
		return account, nil
	}

	usage, err := uc.mcp.GetUsage(ctx, proxyURL, accessToken)
	if err != nil {
		var uerr *SunoUpstreamError
		if errors.As(err, &uerr) && uerr.StatusCode == 401 {
			// Access token rejected early; force a single refresh and retry.
			if refreshed, rerr := uc.RefreshAccountToken(ctx, id, true); rerr == nil {
				if creds, cerr := uc.unsealCredentials(refreshed.CredentialsEncrypted); cerr == nil && creds.AccessToken != "" {
					account = refreshed
					usage, err = uc.mcp.GetUsage(ctx, proxyURL, creds.AccessToken)
				}
			}
		}
	}
	if err != nil {
		cached := &SunoAccountCachedBilling{Error: err.Error()}
		_ = uc.state.SetBillingCache(ctx, id, cached, time.Minute)
		log.Warn("suno /v0/account/usage failed", "account_id", id, "err", err)
		return nil, ErrSunoUpstreamFailed
	}

	tier := normalizeTier(usage.Tier)
	if tier != account.Tier {
		if updated, uerr := uc.repo.UpdateTier(ctx, id, tier); uerr == nil {
			account = updated
		}
	}
	cached := &SunoAccountCachedBilling{
		Tier:    tier,
		Billing: &usage.Billing,
		Models:  buildAccountModels(usage.AllowedModels),
	}
	_ = uc.state.SetBillingCache(ctx, id, cached, sunoBillingCacheTTL)
	applyCachedBilling(account, cached)
	return account, nil
}

func (uc *SunoAccountUsecase) acquireRefreshLockWithRetry(ctx context.Context, id uuid.UUID) (func(context.Context), error) {
	deadline := time.Now().Add(5 * time.Second)
	for {
		unlock, ok, err := uc.state.AcquireRefreshLock(ctx, id, sunoRefreshLockTTL)
		if err != nil {
			return nil, err
		}
		if ok {
			return unlock, nil
		}
		if time.Now().After(deadline) {
			return nil, ErrSunoTokenRefreshFailed
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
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
		return SunoAccountCredentials{}, err
	}
	var creds SunoAccountCredentials
	if err := json.Unmarshal([]byte(plain), &creds); err != nil {
		return SunoAccountCredentials{}, err
	}
	return creds, nil
}

func (uc *SunoAccountUsecase) attachCachedBilling(ctx context.Context, a *SunoAccount) {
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
	a.Models = cached.Models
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

func tokenFresh(expiresAt *time.Time) bool {
	if expiresAt == nil {
		return false
	}
	return time.Until(*expiresAt) > sunoRefreshSafetyWin
}

func tokenExpiry(expiresIn int) time.Time {
	if expiresIn <= 0 {
		expiresIn = 900
	}
	return time.Now().Add(time.Duration(expiresIn) * time.Second)
}

func normalizeTier(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case strings.Contains(s, "premier"):
		return SunoTierPremier
	case strings.Contains(s, "pro"):
		return SunoTierPro
	default:
		return SunoTierFree
	}
}

func splitScopes(scope string) []string {
	parts := strings.Fields(scope)
	if parts == nil {
		return []string{}
	}
	return parts
}

func buildAccountModels(allowed []string) []SunoAccountModel {
	if len(allowed) == 0 {
		return nil
	}
	out := make([]SunoAccountModel, 0, len(allowed))
	for i, m := range allowed {
		m = strings.TrimSpace(m)
		if m == "" {
			continue
		}
		out = append(out, SunoAccountModel{
			Name:      m,
			MV:        m,
			Label:     "Suno " + m,
			IsDefault: i == 0,
		})
	}
	return out
}

func shortID(s string) string {
	if len(s) <= 8 {
		return s
	}
	return s[:8]
}

func randomURLToken(numBytes int) string {
	b := make([]byte, numBytes)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}
