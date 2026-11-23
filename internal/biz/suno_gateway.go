package biz

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/go-kratos/kratos/v3/log"
	"github.com/google/uuid"
)

// SunoResourceType enumerates upstream resource types tracked for account affinity.
const (
	SunoResourceClip          = "clip"
	SunoResourceUploadSession = "upload_session"
	SunoResourceMIDIUpload    = "midi_upload"
	SunoResourceStemGroup     = "stem_group"
	SunoResourceVoice         = "voice"
)

// SunoCapability identifies a capability required by a /v0/ gateway operation.
type SunoCapability string

const (
	SunoCapAudio         SunoCapability = "audio"
	SunoCapUpload        SunoCapability = "upload"
	SunoCapSounds        SunoCapability = "sounds"
	SunoCapSpeech        SunoCapability = "speech"
	SunoCapVoiceRead     SunoCapability = "voice_read"
	SunoCapVoiceEnroll   SunoCapability = "voice_enroll"
	SunoCapVoiceGenerate SunoCapability = "voice_generate"
)

const (
	sunoMaxFailoverAttempts = 3
	sunoCooldownRateLimit   = 2 * time.Minute
	sunoCooldownCredits     = 15 * time.Minute
	sunoCooldownUpstream    = 1 * time.Minute
)

// SunoResource links an upstream resource ID to the owning account and API key.
type SunoResource struct {
	ID           uuid.UUID
	ResourceType string
	ResourceID   string
	AccountID    uuid.UUID
	APIKeyID     uuid.UUID
	CreatedAt    time.Time
}

// SunoResourceRepo persists resource affinity mappings.
type SunoResourceRepo interface {
	UpsertMany(ctx context.Context, items []SunoResource) error
	Get(ctx context.Context, resourceType, resourceID string) (*SunoResource, error)
}

// SunoUpstreamRequest is a driver-agnostic /v0/ request sent to an upstream driver.
type SunoUpstreamRequest struct {
	Method      string
	Path        string
	RawQuery    string
	ContentType string
	Body        []byte
	ProxyURL    *url.URL
	AccessToken string
	Account     *SunoAccount
}

// SunoUpstreamResponse is the normalized /v0/ HTTP response returned by a driver.
type SunoUpstreamResponse struct {
	StatusCode  int
	ContentType string
	Body        []byte
}

// SunoDriver is implemented by each upstream driver ("mcp", and later "oauth").
type SunoDriver interface {
	AuthType() string
	Supports(cap SunoCapability) bool
	Forward(ctx context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error)
}

// SunoTokenProvider supplies valid access tokens for upstream accounts.
type SunoTokenProvider interface {
	AccessToken(ctx context.Context, id uuid.UUID) (string, *SunoAccount, error)
	ForceRefreshAccessToken(ctx context.Context, id uuid.UUID) (string, *SunoAccount, error)
}

// SunoGatewayRoute carries the route metadata resolved by the Kratos PB
// transport layer (operation, required capability, resource affinity, and
// local clip pipeline hints).
type SunoGatewayRoute struct {
	Operation       string
	Capability      SunoCapability
	AffinityMode    AffinityMode
	AffinityType    string
	AffinityID      string
	IsVoiceStatus   bool
	LocalClipRead   bool
	LocalDownload   bool
	TracksAsyncClip bool
	FreeCredits     bool
	Model           string
	EmitsType       string
}

// SunoGatewayRequest represents an incoming /v0/ HTTP request from a client.
type SunoGatewayRequest struct {
	RequestID   string
	Method      string
	Path        string
	RawQuery    string
	ContentType string
	Body        []byte
	BearerToken string
	ClientIP    string
	UserAgent   string
	Route       *SunoGatewayRoute
}

// SunoGatewayResponse is written directly to the /v0/ HTTP client.
type SunoGatewayResponse struct {
	StatusCode  int
	ContentType string
	Body        []byte
	RequestID   string
	CreditsUsed int
}

// AffinityMode controls how strictly a route sticks to the owning upstream account.
type AffinityMode int

const (
	AffinityNone AffinityMode = iota
	AffinityPreferred
	AffinityRequired
)

// SunoGatewayUsecase authenticates client API keys, schedules upstream accounts
// by capability and resource affinity, handles failover, and logs usage.
type SunoGatewayUsecase struct {
	keys      *SunoAPIKeyUsecase
	keyRepo   SunoAPIKeyRepo
	accounts  SunoAccountRepo
	state     SunoAccountStateRepo
	resources SunoResourceRepo
	logs      SunoUsageLogRepo
	tokens    SunoTokenProvider
	proxies   SunoProxyResolver
	pipeline  *SunoClipPipelineUsecase
	drivers   map[string]SunoDriver
	now       func() time.Time
}

// NewSunoGatewayUsecase constructs the /v0/ data-plane usecase.
func NewSunoGatewayUsecase(
	keys *SunoAPIKeyUsecase,
	keyRepo SunoAPIKeyRepo,
	accounts SunoAccountRepo,
	state SunoAccountStateRepo,
	resources SunoResourceRepo,
	logs SunoUsageLogRepo,
	tokens SunoTokenProvider,
	proxies SunoProxyResolver,
	pipeline *SunoClipPipelineUsecase,
	drivers []SunoDriver,
) *SunoGatewayUsecase {
	dm := make(map[string]SunoDriver, len(drivers))
	for _, d := range drivers {
		if d != nil {
			dm[d.AuthType()] = d
		}
	}
	return &SunoGatewayUsecase{
		keys:      keys,
		keyRepo:   keyRepo,
		accounts:  accounts,
		state:     state,
		resources: resources,
		logs:      logs,
		tokens:    tokens,
		proxies:   proxies,
		pipeline:  pipeline,
		drivers:   dm,
		now:       func() time.Time { return time.Now().UTC() },
	}
}

// Handle processes one /v0/ gateway request end-to-end.
func (uc *SunoGatewayUsecase) Handle(ctx context.Context, req SunoGatewayRequest) *SunoGatewayResponse {
	started := uc.now()
	reqID := req.RequestID
	if reqID == "" {
		reqID = uuid.NewString()
	}

	// 1. Authenticate Bearer API key.
	key, err := uc.keys.AuthenticateKey(ctx, req.BearerToken)
	if err != nil {
		log.Error("suno gateway auth lookup failed", "request_id", reqID, "err", err)
		return v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Internal server error")
	}
	if key == nil {
		return v0ErrorResponse(reqID, http.StatusUnauthorized, "unauthorized", "Invalid or disabled API key")
	}

	// 2. Require resolved route metadata from the transport layer.
	if req.Route == nil {
		return v0ErrorResponse(reqID, http.StatusNotFound, "not_found", "Endpoint not found")
	}
	route := *req.Route

	// 3. Gateway-specific read-only voice status check.
	if route.IsVoiceStatus {
		return uc.handleVoiceStatus(ctx, reqID, key, route.AffinityID)
	}

	// 3b. Local-read fast path for tracked clips (GET /v0/audio/{id} and
	// POST /v0/audio/{id}/download) so reads never block on upstream or S3 download.
	if uc.pipeline != nil && route.LocalClipRead {
		if resp := uc.tryLocalClipRead(ctx, reqID, route, req.Body); resp != nil {
			return resp
		}
	}

	// 4. Enforce API key quota before touching any upstream account.
	if keyQuotaExceeded(key) {
		uc.recordLog(ctx, &SunoUsageLog{
			ID:           reqID,
			At:           started,
			KeyID:        key.ID,
			KeyName:      key.Name,
			Operation:    route.Operation,
			Model:        route.Model,
			Endpoint:     req.Method + " " + req.Path,
			Status:       UsageStatusFailed,
			ErrorType:    UsageErrKeyQuota,
			ErrorMessage: "API key quota exceeded",
			DurationMs:   uc.now().Sub(started).Milliseconds(),
			ClientIP:     req.ClientIP,
			UserAgent:    req.UserAgent,
		})
		return v0ErrorResponse(reqID, http.StatusTooManyRequests, "key_quota_exceeded", "API key quota exceeded")
	}

	// 5. Resolve candidate accounts (three-tier affinity vs capability-scheduled pool).
	var candidates []*SunoAccount
	if route.AffinityMode != AffinityNone && route.AffinityType != "" {
		res, rerr := uc.resources.Get(ctx, route.AffinityType, route.AffinityID)
		if rerr != nil {
			log.Error("suno gateway resource lookup failed", "request_id", reqID, "err", rerr)
			return v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Internal server error")
		}
		if res != nil {
			acc, aerr := uc.accounts.Get(ctx, res.AccountID)
			if aerr != nil && !errors.Is(aerr, ErrSunoAccountNotFound) {
				log.Error("suno gateway account lookup failed", "request_id", reqID, "err", aerr)
				return v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Internal server error")
			}
			if route.AffinityType == SunoResourceVoice {
				if valid, reason := uc.voiceAccountHealth(ctx, acc); !valid {
					msg := "Voice is no longer available (" + reason + "); please re-enroll via /v0/voices"
					uc.recordLog(ctx, &SunoUsageLog{
						ID:           reqID,
						At:           started,
						KeyID:        key.ID,
						KeyName:      key.Name,
						Operation:    route.Operation,
						Model:        route.Model,
						Endpoint:     req.Method + " " + req.Path,
						Status:       UsageStatusFailed,
						ErrorType:    UsageErrNoAccount,
						ErrorMessage: msg,
						DurationMs:   uc.now().Sub(started).Milliseconds(),
						ClientIP:     req.ClientIP,
						UserAgent:    req.UserAgent,
					})
					return v0ErrorResponse(reqID, http.StatusConflict, "voice_unavailable", msg)
				}
			}
			if acc != nil && acc.Status == SunoAccountStatusActive {
				drv := uc.drivers[acc.AuthType]
				if drv != nil && drv.Supports(route.Capability) {
					candidates = []*SunoAccount{acc}
				} else if route.AffinityMode == AffinityRequired {
					return v0ErrorResponse(reqID, http.StatusServiceUnavailable, "no_eligible_account", "No upstream driver supports this operation")
				}
			} else if route.AffinityMode == AffinityRequired {
				return v0ErrorResponse(reqID, http.StatusServiceUnavailable, "account_unavailable", "Owning upstream account is unavailable")
			}
		} else if route.AffinityMode == AffinityRequired {
			return v0ErrorResponse(reqID, http.StatusNotFound, "not_found", "Resource not found")
		}
	}

	if len(candidates) == 0 || route.AffinityMode == AffinityPreferred {
		all, lerr := uc.accounts.List(ctx)
		if lerr != nil {
			log.Error("suno gateway list accounts failed", "request_id", reqID, "err", lerr)
			return v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Internal server error")
		}
		pool := uc.selectCandidates(all, key.GroupID, route.Capability, uc.now())
		for _, a := range pool {
			if len(candidates) > 0 && candidates[0].ID == a.ID {
				continue
			}
			candidates = append(candidates, a)
		}
		if len(candidates) == 0 {
			uc.recordLog(ctx, &SunoUsageLog{
				ID:           reqID,
				At:           started,
				KeyID:        key.ID,
				KeyName:      key.Name,
				Operation:    route.Operation,
				Model:        route.Model,
				Endpoint:     req.Method + " " + req.Path,
				Status:       UsageStatusFailed,
				ErrorType:    UsageErrNoAccount,
				ErrorMessage: "No eligible upstream Suno account available",
				DurationMs:   uc.now().Sub(started).Milliseconds(),
				ClientIP:     req.ClientIP,
				UserAgent:    req.UserAgent,
			})
			return v0ErrorResponse(reqID, http.StatusServiceUnavailable, "no_eligible_account", "No eligible upstream Suno account available")
		}
		if len(candidates) > sunoMaxFailoverAttempts {
			candidates = candidates[:sunoMaxFailoverAttempts]
		}
	}

	// 5b. Async generation fast-path: allocate local clip_id(s), persist
	// initial usage log, enqueue suno:submit_clip (account selection, CAPTCHA
	// solving, upstream submit, failover), and return immediately (< 50ms).
	if route.TracksAsyncClip && uc.pipeline != nil && uc.pipeline.CanSubmitAsync() {
		return uc.enqueueAsyncGeneration(ctx, reqID, started, key, route, req)
	}

	// Translate local gateway clip_id to upstream Suno clip_id for synchronous
	// clip-affinity operations (e.g. stems, midi).
	if rewrittenPath, notReady := uc.rewriteClipAffinityPath(ctx, route, req.Path); notReady {
		return v0ErrorResponse(reqID, http.StatusConflict, "clip_not_ready", "Source clip is still being submitted; please retry shortly")
	} else {
		req.Path = rewrittenPath
	}

	// 6. Execute upstream calls with error classification & failover.
	attempts := make([]SunoUsageAttempt, 0, len(candidates))
	var (
		lastResp    *SunoUpstreamResponse
		lastErrType string
		lastErrMsg  string
		lastAcc     *SunoAccount
	)

	for i, acc := range candidates {
		lastAcc = acc
		attemptStart := uc.now()
		drv := uc.drivers[acc.AuthType]

		resp, statusCode, errType, errMsg, failover := uc.executeAttempt(ctx, drv, acc, req)
		durMs := uc.now().Sub(attemptStart).Milliseconds()

		var httpStatusPtr *int
		if statusCode > 0 {
			sc := statusCode
			httpStatusPtr = &sc
		}

		outcome := UsageStatusSuccess
		if errType != "" {
			outcome = errType
		}
		attempts = append(attempts, SunoUsageAttempt{
			N:           i + 1,
			AccountID:   acc.ID.String(),
			AccountName: acc.Name,
			Outcome:     outcome,
			HTTPStatus:  httpStatusPtr,
			DurationMs:  durMs,
			Error:       trimErr(errMsg),
		})

		if errType == "" && resp != nil {
			_ = uc.accounts.RecordCallResult(ctx, acc.ID, true, uc.now())
			extracted, clips := extractV0ResourcesAndClips(route, resp.Body)
			if len(extracted) > 0 {
				items := make([]SunoResource, 0, len(extracted))
				for _, r := range extracted {
					items = append(items, SunoResource{
						ResourceType: r.resourceType,
						ResourceID:   r.resourceID,
						AccountID:    acc.ID,
						APIKeyID:     key.ID,
					})
				}
				if uerr := uc.resources.UpsertMany(ctx, items); uerr != nil {
					log.Warn("suno gateway persist resources failed", "request_id", reqID, "err", uerr)
				}
			}
			credits := estimateCredits(route, resp.Body, len(clips))
			if uc.pipeline != nil && route.TracksAsyncClip && len(clips) > 0 {
				perClipCredits := 0
				if len(clips) > 0 && credits > 0 {
					perClipCredits = credits / len(clips)
					if perClipCredits == 0 {
						perClipCredits = credits
					}
				}
				for _, c := range clips {
					if terr := uc.pipeline.TrackSubmitted(ctx, &SunoClip{
						ClipID:         c.ID,
						AccountID:      acc.ID,
						APIKeyID:       key.ID,
						RequestID:      reqID,
						Operation:      route.Operation,
						UpstreamStatus: ClipUpstreamSubmitted,
						MediaStatus:    ClipMediaPending,
						Title:          c.Title,
						Model:          route.Model,
						CreditsUsed:    perClipCredits,
					}); terr != nil {
						log.Warn("suno gateway track submitted clip failed", "clip_id", c.ID, "err", terr)
					}
				}
			}
			_ = uc.keyRepo.RecordUsage(ctx, key.ID, true, int64(len(clips)), int64(credits), uc.now())

			accID := acc.ID
			uc.recordLog(ctx, &SunoUsageLog{
				ID:          reqID,
				At:          started,
				KeyID:       key.ID,
				KeyName:     key.Name,
				Operation:   route.Operation,
				Model:       route.Model,
				Endpoint:    req.Method + " " + req.Path,
				Status:      UsageStatusSuccess,
				AccountID:   &accID,
				AccountName: acc.Name,
				Attempts:    attempts,
				Clips:       clips,
				Credits:     credits,
				DurationMs:  uc.now().Sub(started).Milliseconds(),
				ClientIP:    req.ClientIP,
				UserAgent:   req.UserAgent,
			})
			ct := resp.ContentType
			if ct == "" {
				ct = "application/json"
			}
			return &SunoGatewayResponse{
				StatusCode:  resp.StatusCode,
				ContentType: ct,
				Body:        resp.Body,
				RequestID:   reqID,
				CreditsUsed: credits,
			}
		}

		// Record failure on the account & apply cooldown if account-side fault.
		_ = uc.accounts.RecordCallResult(ctx, acc.ID, false, uc.now())
		uc.applyFailurePolicy(ctx, acc.ID, errType, errMsg)
		lastResp = resp
		lastErrType = errType
		lastErrMsg = errMsg

		if !failover {
			break
		}
	}

	// All attempts failed (or non-failover client error).
	_ = uc.keyRepo.RecordUsage(ctx, key.ID, false, 0, 0, uc.now())
	var lastAccID *uuid.UUID
	var lastAccName string
	if lastAcc != nil {
		id := lastAcc.ID
		lastAccID = &id
		lastAccName = lastAcc.Name
	}
	uc.recordLog(ctx, &SunoUsageLog{
		ID:           reqID,
		At:           started,
		KeyID:        key.ID,
		KeyName:      key.Name,
		Operation:    route.Operation,
		Model:        route.Model,
		Endpoint:     req.Method + " " + req.Path,
		Status:       UsageStatusFailed,
		ErrorType:    lastErrType,
		ErrorMessage: trimErr(lastErrMsg),
		AccountID:    lastAccID,
		AccountName:  lastAccName,
		Attempts:     attempts,
		DurationMs:   uc.now().Sub(started).Milliseconds(),
		ClientIP:     req.ClientIP,
		UserAgent:    req.UserAgent,
	})

	if lastResp != nil && lastResp.StatusCode > 0 {
		ct := lastResp.ContentType
		if ct == "" {
			ct = "application/json"
		}
		return &SunoGatewayResponse{
			StatusCode:  lastResp.StatusCode,
			ContentType: ct,
			Body:        lastResp.Body,
			RequestID:   reqID,
		}
	}
	return v0ErrorResponse(reqID, http.StatusBadGateway, "upstream_error", "Upstream Suno request failed")
}

func (uc *SunoGatewayUsecase) handleVoiceStatus(ctx context.Context, reqID string, _ *SunoAPIKey, voiceID string) *SunoGatewayResponse {
	res, err := uc.resources.Get(ctx, SunoResourceVoice, voiceID)
	if err != nil {
		log.Error("suno voice status lookup failed", "request_id", reqID, "err", err)
		return v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Internal server error")
	}
	if res == nil {
		return v0ErrorResponse(reqID, http.StatusNotFound, "not_found", "Voice not found")
	}
	acc, err := uc.accounts.Get(ctx, res.AccountID)
	if err != nil && !errors.Is(err, ErrSunoAccountNotFound) {
		log.Error("suno voice status account lookup failed", "request_id", reqID, "err", err)
		return v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Internal server error")
	}
	valid, reason := uc.voiceAccountHealth(ctx, acc)
	body, _ := json.Marshal(V0VoiceStatusResponse{
		VoiceID:              voiceID,
		Valid:                valid,
		Reason:               reason,
		RequiresReEnrollment: !valid,
	})
	return &SunoGatewayResponse{
		StatusCode:  http.StatusOK,
		ContentType: "application/json",
		Body:        body,
		RequestID:   reqID,
	}
}

// SunoAccountTestGenerateInput carries operator-entered parameters for a live
// connectivity/generation test against a specific upstream Suno account.
type SunoAccountTestGenerateInput struct {
	Model        string
	Description  string
	Title        string
	Style        string
	Lyrics       string
	Instrumental bool
}

// SunoAccountTestGenerateResult is returned by TestAccountGenerate.
type SunoAccountTestGenerateResult struct {
	ClipID    string
	Status    string
	CreatedAt string
	LatencyMs int64
}

// SunoAccountTestClipResult is returned by GetAccountTestClip.
type SunoAccountTestClipResult struct {
	ID            string
	Title         string
	Status        string
	CreatedAt     string
	SongURL       string
	CoverImageURL string
	Error         string
	Model         string
	Style         string
	Lyrics        string
	Duration      *float64
	LatencyMs     int64
}

// TestAccountGenerate submits a live POST /v0/audio generation against one
// specific account so an operator can verify end-to-end connectivity, proxy
// routing, token health and model availability.
func (uc *SunoGatewayUsecase) TestAccountGenerate(ctx context.Context, accountID uuid.UUID, in SunoAccountTestGenerateInput) (*SunoAccountTestGenerateResult, error) {
	if _, err := Require(ctx, PermAccountUpdate); err != nil {
		return nil, err
	}
	acc, err := uc.accounts.Get(ctx, accountID)
	if err != nil {
		return nil, err
	}
	drv := uc.drivers[acc.AuthType]
	if drv == nil || !drv.Supports(SunoCapAudio) {
		return nil, ErrSunoUnsupportedAuthType
	}

	payload := V0CreateAudioRequest{}
	if s := strings.TrimSpace(in.Description); s != "" {
		payload.Description = &s
	}
	if s := strings.TrimSpace(in.Model); s != "" {
		payload.Model = &s
	}
	if s := strings.TrimSpace(in.Title); s != "" {
		payload.Title = &s
	}
	if s := strings.TrimSpace(in.Style); s != "" {
		payload.Style = &s
	}
	if s := strings.TrimSpace(in.Lyrics); s != "" {
		payload.Lyrics = &s
	}
	if in.Instrumental {
		t := true
		payload.Instrumental = &t
	}
	if payload.Description == nil && payload.Style == nil && payload.Lyrics == nil {
		return nil, Invalid("description, style, or lyrics is required")
	}

	rawBody, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	started := uc.now()
	resp, _, errType, errMsg, _ := uc.executeAttempt(ctx, drv, acc, SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		ContentType: "application/json",
		Body:        rawBody,
	})
	latencyMs := uc.now().Sub(started).Milliseconds()
	if errType != "" || resp == nil {
		if errMsg == "" {
			errMsg = "upstream generation failed"
		}
		return nil, Invalid(trimErr(errMsg))
	}

	var parsed V0SubmissionResponse
	if err := json.Unmarshal(resp.Body, &parsed); err != nil || parsed.ID == "" {
		return nil, ErrSunoUpstreamFailed
	}
	return &SunoAccountTestGenerateResult{
		ClipID:    parsed.ID,
		Status:    parsed.Status,
		CreatedAt: parsed.CreatedAt,
		LatencyMs: latencyMs,
	}, nil
}

// GetAccountTestClip polls GET /v0/audio/{clipID} against one specific account.
func (uc *SunoGatewayUsecase) GetAccountTestClip(ctx context.Context, accountID uuid.UUID, clipID string) (*SunoAccountTestClipResult, error) {
	if _, err := Require(ctx, PermAccountRead); err != nil {
		return nil, err
	}
	clipID = strings.TrimSpace(clipID)
	if clipID == "" {
		return nil, Invalid("clip_id is required")
	}
	acc, err := uc.accounts.Get(ctx, accountID)
	if err != nil {
		return nil, err
	}
	drv := uc.drivers[acc.AuthType]
	if drv == nil || !drv.Supports(SunoCapAudio) {
		return nil, ErrSunoUnsupportedAuthType
	}

	started := uc.now()
	resp, _, errType, errMsg, _ := uc.executeAttempt(ctx, drv, acc, SunoGatewayRequest{
		Method: http.MethodGet,
		Path:   "/v0/audio/" + url.PathEscape(clipID),
	})
	latencyMs := uc.now().Sub(started).Milliseconds()
	if errType != "" || resp == nil {
		if errMsg == "" {
			errMsg = "upstream clip lookup failed"
		}
		return nil, Invalid(trimErr(errMsg))
	}

	var parsed V0AudioClipResponse
	if err := json.Unmarshal(resp.Body, &parsed); err != nil || parsed.ID == "" {
		return nil, ErrSunoUpstreamFailed
	}
	out := &SunoAccountTestClipResult{
		ID:        parsed.ID,
		Title:     parsed.Title,
		Status:    parsed.Status,
		CreatedAt: parsed.CreatedAt,
		LatencyMs: latencyMs,
	}
	if parsed.SongURL != nil {
		out.SongURL = *parsed.SongURL
	}
	if parsed.CoverImageURL != nil {
		out.CoverImageURL = *parsed.CoverImageURL
	}
	if parsed.Error != nil {
		out.Error = *parsed.Error
	}
	if parsed.Metadata != nil {
		if parsed.Metadata.Model != nil {
			out.Model = *parsed.Metadata.Model
		}
		if parsed.Metadata.Style != nil {
			out.Style = *parsed.Metadata.Style
		}
		if parsed.Metadata.Lyrics != nil {
			out.Lyrics = *parsed.Metadata.Lyrics
		}
		out.Duration = parsed.Metadata.Duration
	}
	return out, nil
}

func (uc *SunoGatewayUsecase) voiceAccountHealth(ctx context.Context, acc *SunoAccount) (valid bool, reason string) {
	if acc == nil || acc.Status != SunoAccountStatusActive {
		return false, "account_unavailable"
	}
	if uc.state != nil {
		if cached, err := uc.state.GetBillingCache(ctx, acc.ID); err == nil && cached != nil && cached.Billing != nil {
			if cached.Billing.Credits <= 0 || cached.Billing.IsPastDue {
				return false, "account_exhausted"
			}
		}
	}
	return true, "active"
}

func (uc *SunoGatewayUsecase) executeAttempt(
	ctx context.Context,
	drv SunoDriver,
	acc *SunoAccount,
	req SunoGatewayRequest,
) (resp *SunoUpstreamResponse, statusCode int, errType string, errMsg string, failover bool) {
	token, refreshedAcc, err := uc.tokens.AccessToken(ctx, acc.ID)
	if err != nil {
		return nil, 0, UsageErrAuthFailed, err.Error(), true
	}
	if refreshedAcc != nil {
		acc = refreshedAcc
	}
	var proxyURL *url.URL
	if acc.ProxyID != nil && uc.proxies != nil {
		proxyURL, err = uc.proxies.ResolveProxyURL(ctx, acc.ProxyID)
		if err != nil {
			return nil, 0, UsageErrNetwork, err.Error(), true
		}
	}

	upReq := SunoUpstreamRequest{
		Method:      req.Method,
		Path:        req.Path,
		RawQuery:    req.RawQuery,
		ContentType: req.ContentType,
		Body:        req.Body,
		ProxyURL:    proxyURL,
		AccessToken: token,
		Account:     acc,
	}

	resp, err = drv.Forward(ctx, upReq)
	if err != nil {
		return nil, 0, UsageErrNetwork, err.Error(), true
	}

	// Single forced refresh retry on 401.
	if resp.StatusCode == http.StatusUnauthorized {
		if newToken, newAcc, rerr := uc.tokens.ForceRefreshAccessToken(ctx, acc.ID); rerr == nil && newToken != "" {
			upReq.AccessToken = newToken
			if newAcc != nil {
				upReq.Account = newAcc
			}
			resp, err = drv.Forward(ctx, upReq)
			if err != nil {
				return nil, 0, UsageErrNetwork, err.Error(), true
			}
		}
	}

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return resp, resp.StatusCode, "", "", false
	}

	et, em, fo := classifyUpstreamFailure(resp.StatusCode, resp.Body)
	return resp, resp.StatusCode, et, em, fo
}

func (uc *SunoGatewayUsecase) applyFailurePolicy(ctx context.Context, accID uuid.UUID, errType, errMsg string) {
	now := uc.now()
	switch errType {
	case UsageErrRateLimited:
		_ = uc.accounts.SetCooldown(ctx, accID, now.Add(sunoCooldownRateLimit), "rate_limited")
	case UsageErrOutOfCredits:
		_ = uc.accounts.SetCooldown(ctx, accID, now.Add(sunoCooldownCredits), "out_of_credits")
	case UsageErrUpstreamError, UsageErrNetwork:
		_ = uc.accounts.SetCooldown(ctx, accID, now.Add(sunoCooldownUpstream), errType)
	case UsageErrAuthFailed:
		_ = uc.accounts.SetStatus(ctx, accID, SunoAccountStatusError, trimErr(errMsg))
	}
}

func (uc *SunoGatewayUsecase) selectCandidates(all []*SunoAccount, groupID *uuid.UUID, cap SunoCapability, now time.Time) []*SunoAccount {
	eligible := make([]*SunoAccount, 0, len(all))
	for _, a := range all {
		if a.Status != SunoAccountStatusActive {
			continue
		}
		if groupID != nil {
			if a.GroupID == nil || *a.GroupID != *groupID {
				continue
			}
		}
		if a.CooldownUntil != nil && a.CooldownUntil.After(now) {
			continue
		}
		drv := uc.drivers[a.AuthType]
		if drv == nil || !drv.Supports(cap) {
			continue
		}
		eligible = append(eligible, a)
	}
	if len(eligible) <= 1 {
		return eligible
	}

	// Group by priority (lower number = higher priority), weighted shuffle within each tier.
	slices.SortFunc(eligible, func(a, b *SunoAccount) int {
		if a.Priority != b.Priority {
			return a.Priority - b.Priority
		}
		return a.Position - b.Position
	})

	ordered := make([]*SunoAccount, 0, len(eligible))
	for i := 0; i < len(eligible); {
		j := i + 1
		for j < len(eligible) && eligible[j].Priority == eligible[i].Priority {
			j++
		}
		tier := weightedOrder(eligible[i:j])
		ordered = append(ordered, tier...)
		i = j
	}
	return ordered
}

// weightedOrder returns a permutation of accounts sampled without replacement
// proportional to each account's Weight (>= 1).
func weightedOrder(tier []*SunoAccount) []*SunoAccount {
	if len(tier) <= 1 {
		return tier
	}
	pool := slices.Clone(tier)
	out := make([]*SunoAccount, 0, len(pool))
	for len(pool) > 0 {
		total := 0
		for _, a := range pool {
			w := a.Weight
			if w < 1 {
				w = 1
			}
			total += w
		}
		r := rand.IntN(total)
		acc := 0
		pick := 0
		for idx, a := range pool {
			w := a.Weight
			if w < 1 {
				w = 1
			}
			acc += w
			if r < acc {
				pick = idx
				break
			}
		}
		out = append(out, pool[pick])
		pool = slices.Delete(pool, pick, pick+1)
	}
	return out
}

func (uc *SunoGatewayUsecase) recordLog(ctx context.Context, entry *SunoUsageLog) {
	if uc.logs == nil {
		return
	}
	if err := uc.logs.Create(ctx, entry); err != nil {
		log.Warn("suno gateway write usage log failed", "request_id", entry.ID, "err", err)
	}
}

func keyQuotaExceeded(k *SunoAPIKey) bool {
	if k.BillingMode == SunoKeyBillingCalls {
		return k.CallLimit != nil && k.SuccessfulCalls >= *k.CallLimit
	}
	return k.CreditLimit != nil && k.Credits >= *k.CreditLimit
}

func classifyUpstreamFailure(status int, body []byte) (errType, msg string, failover bool) {
	msg = extractUpstreamMessage(status, body)
	lower := strings.ToLower(msg)
	switch {
	case status == http.StatusUnauthorized:
		return UsageErrAuthFailed, msg, true
	case status == http.StatusPaymentRequired || strings.Contains(lower, "credit") || strings.Contains(lower, "insufficient"):
		return UsageErrOutOfCredits, msg, true
	case status == http.StatusTooManyRequests:
		return UsageErrRateLimited, msg, true
	case status >= 500:
		return UsageErrUpstreamError, msg, true
	case status == http.StatusUnprocessableEntity || strings.Contains(lower, "moderation") || strings.Contains(lower, "flagged") || strings.Contains(lower, "artist"):
		return UsageErrContentRejected, msg, false
	default:
		// 400, 403, 404, 409 etc.: client error, never fail over.
		return UsageErrBadRequest, msg, false
	}
}

func extractUpstreamMessage(status int, body []byte) string {
	var parsed struct {
		Error   string `json:"error"`
		Message string `json:"message"`
		Detail  string `json:"detail"`
	}
	if json.Unmarshal(body, &parsed) == nil {
		for _, s := range []string{parsed.Message, parsed.Detail, parsed.Error} {
			if s = strings.TrimSpace(s); s != "" {
				return s
			}
		}
	}
	if len(body) > 0 {
		return trimErr(string(body))
	}
	return fmt.Sprintf("upstream HTTP %d", status)
}

func v0ErrorResponse(reqID string, status int, code, message string) *SunoGatewayResponse {
	body, _ := json.Marshal(map[string]string{
		"error": message,
		"code":  code,
	})
	return &SunoGatewayResponse{
		StatusCode:  status,
		ContentType: "application/json",
		Body:        body,
		RequestID:   reqID,
	}
}

func trimErr(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 512 {
		return s[:512]
	}
	return s
}

// --- Local clip fast-path & resource extraction ---

func (uc *SunoGatewayUsecase) tryLocalClipRead(ctx context.Context, reqID string, route SunoGatewayRoute, body []byte) *SunoGatewayResponse {
	clip, err := uc.pipeline.GetClip(ctx, route.AffinityID)
	if err != nil || clip == nil {
		return nil
	}
	if route.LocalDownload {
		var req V0DownloadAudioRequest
		_ = json.Unmarshal(body, &req)
		format := req.Format
		if format == "" {
			format = "mp3"
		}
		if req.Confirm != nil && !*req.Confirm {
			msg := "Audio is stored locally; call with confirm: true to mint a download URL."
			preview := V0AudioDownloadResponse{
				Status:  "ready",
				Format:  format,
				Message: &msg,
			}
			raw, _ := json.Marshal(preview)
			return &SunoGatewayResponse{
				StatusCode:  http.StatusOK,
				ContentType: "application/json",
				Body:        raw,
				RequestID:   reqID,
				CreditsUsed: 0,
			}
		}
		dl, ok, derr := uc.pipeline.BuildLocalDownloadResponse(ctx, clip, format)
		if derr != nil || !ok {
			return nil
		}
		raw, _ := json.Marshal(dl)
		return &SunoGatewayResponse{
			StatusCode:  http.StatusOK,
			ContentType: "application/json",
			Body:        raw,
			RequestID:   reqID,
			CreditsUsed: 0,
		}
	}

	out := uc.pipeline.BuildClientClipResponse(ctx, clip)
	raw, _ := json.Marshal(out)
	credits := 0
	if clip.UpstreamStatus == ClipUpstreamComplete {
		credits = clip.CreditsUsed
	}
	return &SunoGatewayResponse{
		StatusCode:  http.StatusOK,
		ContentType: "application/json",
		Body:        raw,
		RequestID:   reqID,
		CreditsUsed: credits,
	}
}

type extractedResource struct {
	resourceType string
	resourceID   string
}

func extractV0ResourcesAndClips(route SunoGatewayRoute, body []byte) ([]extractedResource, []SunoUsageClip) {
	if len(body) == 0 {
		return nil, nil
	}
	var raw any
	if json.Unmarshal(body, &raw) != nil {
		return nil, nil
	}
	var resources []extractedResource
	var clips []SunoUsageClip
	seen := make(map[string]struct{})
	addRes := func(rt, id string) {
		id = strings.TrimSpace(id)
		if rt == "" || id == "" {
			return
		}
		key := rt + ":" + id
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		resources = append(resources, extractedResource{resourceType: rt, resourceID: id})
	}
	parseClipObj := func(obj map[string]any) {
		id, _ := obj["id"].(string)
		if id == "" {
			id, _ = obj["clip_id"].(string)
		}
		if id == "" {
			return
		}
		addRes(SunoResourceClip, id)
		title, _ := obj["title"].(string)
		status, _ := obj["status"].(string)
		if status == "" {
			status = "streaming"
		}
		var durPtr *int
		if d, ok := obj["duration"].(float64); ok && d > 0 {
			sec := int(d)
			durPtr = &sec
		}
		clips = append(clips, SunoUsageClip{
			ID:          id,
			Title:       title,
			DurationSec: durPtr,
			Status:      status,
		})
	}

	switch v := raw.(type) {
	case map[string]any:
		if arr, ok := v["clip_ids"].([]any); ok {
			for _, elem := range arr {
				if id, ok := elem.(string); ok && strings.TrimSpace(id) != "" {
					addRes(SunoResourceClip, id)
					clips = append(clips, SunoUsageClip{
						ID:     strings.TrimSpace(id),
						Status: "streaming",
					})
				}
			}
		}
		if arr, ok := v["clips"].([]any); ok {
			for _, elem := range arr {
				if obj, ok := elem.(map[string]any); ok {
					parseClipObj(obj)
				}
			}
		}
		if arr, ok := v["items"].([]any); ok && route.EmitsType == SunoResourceClip {
			for _, elem := range arr {
				if obj, ok := elem.(map[string]any); ok {
					parseClipObj(obj)
				}
			}
		}
		if route.EmitsType != "" {
			for _, field := range []string{"id", "clip_id", "upload_session_id", "midi_upload_id", "stem_group_id", "voice_id"} {
				if id, ok := v[field].(string); ok && id != "" {
					if route.EmitsType == SunoResourceClip && len(clips) == 0 {
						parseClipObj(v)
					} else {
						addRes(route.EmitsType, id)
					}
					break
				}
			}
		}
	case []any:
		if route.EmitsType == SunoResourceClip {
			for _, elem := range v {
				if obj, ok := elem.(map[string]any); ok {
					parseClipObj(obj)
				}
			}
		}
	}
	return resources, clips
}

func estimateCredits(route SunoGatewayRoute, body []byte, clipCount int) int {
	if len(body) > 0 {
		var m map[string]any
		if json.Unmarshal(body, &m) == nil {
			for _, k := range []string{"credits_spent", "credits_used", "credit_cost"} {
				if v, ok := m[k].(float64); ok && v > 0 {
					return int(v)
				}
			}
		}
	}
	if route.Operation == "lyrics" || route.Operation == "export" || route.FreeCredits {
		return 0
	}
	if !route.TracksAsyncClip {
		return 0
	}
	perClip := EstimateClipCredits(route.Operation, route.Model)
	if clipCount <= 0 {
		clipCount = 1
	}
	return perClip * clipCount
}
