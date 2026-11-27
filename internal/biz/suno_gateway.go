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
	// PersonaID is the account's own voice persona ID a generation is to
	// sing with. The gateway resolves its voice_id to it before the call.
	PersonaID string
	// FreshToken, when set, gives the account's access token as it is now.
	// A driver that spent a while before submitting (solving a captcha
	// takes up to two minutes; AccessToken is only good for 15 seconds
	// more) asks for it again rather than send a token that has expired.
	FreshToken func(ctx context.Context) (string, error)
}

// freshTokenFor reads the account's token again when a driver asks: the
// provider answers from its cache while the token has 15 seconds left and
// refreshes it otherwise.
func freshTokenFor(tokens SunoTokenProvider, id uuid.UUID) func(ctx context.Context) (string, error) {
	if tokens == nil {
		return nil
	}
	return func(ctx context.Context) (string, error) {
		tok, _, err := tokens.AccessToken(ctx, id)
		return tok, err
	}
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
	LocalTaskRead   bool
	LocalClipRead   bool
	LocalDownload   bool
	TracksAsyncClip bool
	TracksAsyncMIDI bool
	FreeCredits     bool
	Model           string
	// RequiredModel is the Studio model a generation is made with
	// (StudioModelFor its Model). Only accounts whose plan has it are
	// scheduled. Empty for a route that makes nothing with a model.
	RequiredModel string
	EmitsType     string
	// StemMode records the validated stem split mode ("two", "twelve", "extract")
	// for credit estimation and task result metadata.
	StemMode string
	// StemName records the requested single instrument for mode="extract".
	StemName string
	// MaxMode says the request asked for suno.com's Max Mode, which costs
	// twice the credits of a normal clip.
	MaxMode bool
	// VoiceStep names the voice enrolment step this route performs, when
	// it is one; see the VoiceStep constants.
	VoiceStep string
	// VoiceRecording carries the options of POST /v0/voices/recordings.
	VoiceRecording SunoVoiceRecordingParams
	// VoiceLanguage is the language asked of GET /v0/voices/phrase.
	VoiceLanguage string
	// VoiceSourceRecordingID is the source recording GET /v0/voices/phrase
	// names through voice_recording_id, when it does.
	VoiceSourceRecordingID string
	// NativePersonaID is filled in for a generation with a voice_id: the
	// account's own persona ID that implements the voice.
	NativePersonaID string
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
	// NativePersonaID is the upstream persona a generation with a voice_id
	// sings with, resolved by the voice usecase.
	NativePersonaID string
}

// SunoGatewayResponse is written directly to the /v0/ HTTP client.
type SunoGatewayResponse struct {
	StatusCode  int
	ContentType string
	Body        []byte
	RequestID   string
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
	voices    *SunoVoiceUsecase
	groups    SunoGroupRepo
	tuning    SunoTuning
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
		tuning:    DefaultSunoTuning(),
		now:       func() time.Time { return time.Now().UTC() },
	}
}

// UseVoices lets the gateway resolve voice_ids and run the voice enrolment
// steps through the voice usecase.
func (uc *SunoGatewayUsecase) UseVoices(voices *SunoVoiceUsecase) {
	uc.voices = voices
}

// UseGroups lets the gateway enforce per-group model allowlists (group.Models)
// when selecting candidate accounts.
func (uc *SunoGatewayUsecase) UseGroups(groups SunoGroupRepo) {
	uc.groups = groups
}

// UseTuning sets what an operator may change about the pool: how long an
// account is cooled down, how many are tried, when refusals end one.
func (uc *SunoGatewayUsecase) UseTuning(t SunoTuning) {
	if tuned, ok := t.applied(); ok {
		uc.tuning = tuned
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

	// 2b. The voice routes all go through the voice usecase: its single-item
	// reads never reach an upstream account (except refreshing a pending
	// verification), and it is the only way to work with voices.
	if route.VoiceStep != "" {
		if uc.voices == nil || !uc.voices.Enabled() {
			return v0ErrorResponse(reqID, http.StatusServiceUnavailable, "voice_cloning_disabled", "Voice cloning is disabled on this gateway")
		}
		switch route.VoiceStep {
		case VoiceStepGetVoice:
			return uc.voices.GetVoice(ctx, reqID, route.AffinityID)
		case VoiceStepGetVerification:
			return uc.voices.GetVerification(ctx, reqID, route.AffinityID)
		}
	}

	// 3. Local-read fast paths: GET /v0/tasks/{id}, GET /v0/audio/{id}, and
	// POST /v0/audio/{id}/download read strictly from local DB + ObjectStore
	// without ever touching upstream accounts or exposing upstream CDN URLs.
	if route.LocalTaskRead {
		return uc.handleLocalTaskRead(ctx, reqID, route.AffinityID)
	}
	if route.LocalClipRead {
		if uc.pipeline != nil {
			if resp := uc.tryLocalClipRead(ctx, reqID, route, req.Body); resp != nil {
				return resp
			}
		}
		return v0ErrorResponse(reqID, http.StatusNotFound, "not_found", "Audio clip not found")
	}

	// 4. The call is counted on the key once it ends. The gateway charges
	// nobody, so nothing is reserved or refused here; a queued generation
	// is counted by the worker that submits it.
	reqParams := extractUsageRequestParams(req.Body)
	usageCounted := false
	defer func() {
		if !usageCounted {
			uc.recordKeyUsage(ctx, key.ID, false, 0)
		}
	}()

	// 4b. A voice enrolment step: recording uploads run asynchronously via
	// task_id; phrase/verify/create settle their owning account and forward.
	var voiceState *VoiceStepState
	if uc.voices != nil && route.VoiceStep != "" {
		if route.VoiceStep == VoiceStepRecording {
			resp, enqueued := uc.voices.EnqueueRecording(ctx, reqID, started, key, route, req)
			if enqueued {
				// Counted by the worker once Suno has answered.
				usageCounted = true
			}
			return resp
		}
		state, verr := uc.voices.PrepareVoiceStep(ctx, key, &route, &req)
		if verr != nil {
			return VoiceStepErrorResponse(reqID, verr)
		}
		voiceState = state
	}

	// 4c. The key's group may limit the models it generates with. It is
	// the client's choice to change, so the refusal is final and says so.
	if err := uc.checkGroupModel(ctx, key.GroupID, route); err != nil {
		if !errors.Is(err, errModelNotAllowed) {
			log.Error("suno gateway group lookup failed", "request_id", reqID, "err", err)
			return v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Internal server error")
		}
		msg := "The API key's group does not allow model " + route.RequiredModel
		uc.recordLog(ctx, &SunoUsageLog{
			ID:            reqID,
			At:            started,
			KeyID:         key.ID,
			KeyName:       key.Name,
			Operation:     route.Operation,
			Model:         route.Model,
			Endpoint:      req.Method + " " + req.Path,
			Status:        UsageStatusFailed,
			ErrorType:     UsageErrBadRequest,
			ErrorMessage:  msg,
			RequestParams: reqParams,
			DurationMs:    uc.now().Sub(started).Milliseconds(),
			ClientIP:      req.ClientIP,
			UserAgent:     req.UserAgent,
		})
		return v0ErrorResponse(reqID, http.StatusForbidden, "model_not_allowed", msg)
	}

	// 5. Resolve candidate accounts (three-tier affinity vs capability-scheduled pool).
	var candidates []*SunoAccount
	// A queued generation whose voice's account is cooling down is left to
	// the worker, which waits for it; nothing is scheduled here.
	voiceDeferred := false
	// The owner of what the request works from, for a route that only
	// prefers it. It is held back until the pool has said who may be
	// scheduled at all.
	var owner *SunoAccount
	switch {
	case voiceState != nil && voiceState.account != nil:
		// A voice enrolment step whose account the voice usecase settled:
		// the one holding a record the step is tied to.
		candidates = []*SunoAccount{voiceState.account}
	case route.AffinityType == SunoResourceVoice:
		// A voice_id names a gateway voice, not an upstream resource: the
		// voice usecase knows which account implements it now.
		if uc.voices == nil || !uc.voices.Enabled() {
			return v0ErrorResponse(reqID, http.StatusServiceUnavailable, "voice_cloning_disabled", "Voice cloning is disabled on this gateway")
		}
		resolution, verr := uc.voices.ResolveVoice(ctx, key.GroupID, route.AffinityID, route.RequiredModel)
		if verr == nil && resolution.Instance == nil && resolution.Reason == voiceReasonCoolingDown &&
			route.TracksAsyncClip && uc.pipeline != nil && uc.pipeline.CanSubmitAsync() {
			voiceDeferred = true
			break
		}
		if verr != nil || resolution.Instance == nil {
			status, code, msg := http.StatusConflict, "voice_unavailable", "Voice is not available on this gateway"
			switch {
			case errors.Is(verr, ErrSunoVoiceNotFound):
				status, code, msg = http.StatusNotFound, "not_found", "Voice not found"
			case verr != nil:
				var failed *VoiceFailedError
				if !errors.As(verr, &failed) {
					log.Error("suno gateway voice lookup failed", "request_id", reqID, "err", verr)
					return v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Internal server error")
				}
				msg = failed.Error()
			case resolution.Reason == voiceReasonCoolingDown:
				status, code, msg = http.StatusServiceUnavailable, "account_unavailable", "The voice's upstream account is cooling down; retry shortly"
			case resolution.Waiting:
				msg = "The voice is being rebuilt on another account; retry shortly"
			}
			uc.recordLog(ctx, &SunoUsageLog{
				ID:            reqID,
				At:            started,
				KeyID:         key.ID,
				KeyName:       key.Name,
				Operation:     route.Operation,
				Model:         route.Model,
				Endpoint:      req.Method + " " + req.Path,
				Status:        UsageStatusFailed,
				ErrorType:     UsageErrNoAccount,
				ErrorMessage:  msg,
				RequestParams: reqParams,
				DurationMs:    uc.now().Sub(started).Milliseconds(),
				ClientIP:      req.ClientIP,
				UserAgent:     req.UserAgent,
			})
			return v0ErrorResponse(reqID, status, code, msg)
		}
		route.NativePersonaID = resolution.Instance.NativePersonaID
		req.NativePersonaID = route.NativePersonaID
		candidates = []*SunoAccount{resolution.Account}
	case route.AffinityMode != AffinityNone && route.AffinityType != "":
		res, rerr := uc.resourceOwner(ctx, route.AffinityType, route.AffinityID)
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
			switch {
			case route.AffinityMode != AffinityRequired:
				// Preferred: the owner goes first only if the pool would
				// schedule it at all (ownerFirst).
				if acc != nil && acc.Status == SunoAccountStatusActive {
					owner = acc
				}
			case acc == nil:
				return v0ErrorResponse(reqID, http.StatusServiceUnavailable, "account_unavailable", "Owning upstream account is unavailable")
			default:
				// Only the owner can do it: it is held to what the pool
				// asks of any account, and waited for, never replaced.
				usable, permanent := uc.ownerState(acc, key.GroupID, route)
				switch {
				case permanent != "":
					return v0ErrorResponse(reqID, http.StatusForbidden, "account_unavailable", permanent)
				case !usable && !uc.queuesRoute(route):
					return v0ErrorResponse(reqID, http.StatusServiceUnavailable, "account_unavailable", "The owning upstream account cannot be used right now; retry shortly")
				}
				// A queued request waits for an unusable owner in the
				// worker; the owner stands as the candidate meanwhile.
				candidates = []*SunoAccount{acc}
			}
		} else if route.AffinityMode == AffinityRequired {
			return v0ErrorResponse(reqID, http.StatusNotFound, "not_found", "Resource not found")
		}
	}

	if !voiceDeferred && (len(candidates) == 0 || route.AffinityMode == AffinityPreferred) {
		all, lerr := uc.accounts.List(ctx)
		if lerr != nil {
			log.Error("suno gateway list accounts failed", "request_id", reqID, "err", lerr)
			return v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Internal server error")
		}
		pool := uc.selectCandidates(ctx, all, key.GroupID, route, uc.now())
		if len(candidates) == 0 {
			candidates = ownerFirst(pool, owner)
		} else {
			candidates = append(candidates, pool...)
		}
		if len(candidates) == 0 {
			uc.recordLog(ctx, &SunoUsageLog{
				ID:            reqID,
				At:            started,
				KeyID:         key.ID,
				KeyName:       key.Name,
				Operation:     route.Operation,
				Model:         route.Model,
				Endpoint:      req.Method + " " + req.Path,
				Status:        UsageStatusFailed,
				ErrorType:     UsageErrNoAccount,
				ErrorMessage:  "No eligible upstream Suno account available",
				RequestParams: reqParams,
				DurationMs:    uc.now().Sub(started).Milliseconds(),
				ClientIP:      req.ClientIP,
				UserAgent:     req.UserAgent,
			})
			return v0ErrorResponse(reqID, http.StatusServiceUnavailable, "no_eligible_account", "No eligible upstream Suno account available")
		}
		if len(candidates) > uc.tuning.FailoverAttempts {
			candidates = candidates[:uc.tuning.FailoverAttempts]
		}
	}

	// 5b. Async task fast-paths: allocate a task_id, persist suno_tasks +
	// initial usage log, enqueue the background worker, and return immediately (< 50ms).
	if route.TracksAsyncClip && uc.pipeline != nil && uc.pipeline.CanSubmitAsync() {
		resp, enqueued := uc.enqueueAsyncGeneration(ctx, reqID, started, key, route, req)
		if enqueued {
			usageCounted = true
		}
		return resp
	}
	if route.TracksAsyncMIDI && uc.pipeline != nil && uc.pipeline.CanSubmitAsync() {
		resp, enqueued := uc.enqueueAsyncMIDI(ctx, reqID, started, key, candidates[0], route, req)
		if enqueued {
			usageCounted = true
		}
		return resp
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

		resp, statusCode, verdict := uc.executeAttempt(ctx, drv, acc, req)
		errType, errMsg, failover := verdict.errType, verdict.msg, verdict.failover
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
			if voiceState != nil {
				completed, cerr := uc.voices.CompleteVoiceStep(ctx, key.ID, acc.ID, route, voiceState, resp)
				if cerr != nil {
					log.Error("suno gateway voice bookkeeping failed", "request_id", reqID, "err", cerr)
					return v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Internal server error")
				}
				resp = completed
			}
			uc.recordSuccess(ctx, acc.ID)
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
			trackUploadedClip := route.Operation == "export" && route.EmitsType == SunoResourceClip
			if uc.pipeline != nil && (route.TracksAsyncClip || route.EmitsType == SunoResourceStemGroup || trackUploadedClip) && len(clips) > 0 {
				op := route.Operation
				if trackUploadedClip {
					op = "upload"
				}
				baseCredits := credits / len(clips)
				remCredits := credits % len(clips)
				for idx, c := range clips {
					clipCredits := baseCredits
					if idx < remCredits {
						clipCredits++
					}
					if terr := uc.pipeline.TrackSubmitted(ctx, &SunoClip{
						ClipID:         c.ID,
						AccountID:      acc.ID,
						APIKeyID:       key.ID,
						RequestID:      reqID,
						Operation:      op,
						UpstreamStatus: ClipUpstreamSubmitted,
						MediaStatus:    ClipMediaPending,
						Title:          c.Title,
						Model:          route.Model,
						CreditsUsed:    clipCredits,
					}); terr != nil {
						log.Warn("suno gateway track submitted clip failed", "clip_id", c.ID, "err", terr)
					}
				}
			}
			usageCounted = true
			uc.recordKeyUsage(ctx, key.ID, true, int64(len(clips)))

			accID := acc.ID
			uc.recordLog(ctx, &SunoUsageLog{
				ID:            reqID,
				At:            started,
				KeyID:         key.ID,
				KeyName:       key.Name,
				Operation:     route.Operation,
				Model:         route.Model,
				Endpoint:      req.Method + " " + req.Path,
				Status:        UsageStatusSuccess,
				AccountID:     &accID,
				AccountName:   acc.Name,
				Attempts:      attempts,
				Clips:         clips,
				RequestParams: reqParams,
				Credits:       credits,
				DurationMs:    uc.now().Sub(started).Milliseconds(),
				ClientIP:      req.ClientIP,
				UserAgent:     req.UserAgent,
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
			}
		}

		// A client that hung up cancelled the call. That is nobody's fault
		// here: no account is held against it, and none other is tried.
		if ctx.Err() != nil {
			break
		}

		// Only a fault that moves the request to another account is held
		// against the one that made it: the asynchronous path does the same.
		if failover {
			_ = uc.accounts.RecordCallResult(ctx, acc.ID, false, uc.now())
			uc.applyFailure(ctx, acc.ID, route.Operation, verdict)
		}
		lastResp = resp
		lastErrType = errType
		lastErrMsg = errMsg

		if !failover {
			break
		}
	}

	// All attempts failed (or non-failover client error): the deferred count records a failed call.
	var lastAccID *uuid.UUID
	var lastAccName string
	if lastAcc != nil {
		id := lastAcc.ID
		lastAccID = &id
		lastAccName = lastAcc.Name
	}
	uc.recordLog(ctx, &SunoUsageLog{
		ID:            reqID,
		At:            started,
		KeyID:         key.ID,
		KeyName:       key.Name,
		Operation:     route.Operation,
		Model:         route.Model,
		Endpoint:      req.Method + " " + req.Path,
		Status:        UsageStatusFailed,
		ErrorType:     lastErrType,
		ErrorMessage:  trimErr(lastErrMsg),
		AccountID:     lastAccID,
		AccountName:   lastAccName,
		Attempts:      attempts,
		RequestParams: reqParams,
		DurationMs:    uc.now().Sub(started).Milliseconds(),
		ClientIP:      req.ClientIP,
		UserAgent:     req.UserAgent,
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

// ownerFirst puts the account that owns what a request works from at the
// head of a pool, when the pool has it at all. The owner is preferred, never
// forced: one that is cooling down, out of credits, on a plan without the
// operation, or not the key's to use is left out with the rest that may not
// be scheduled, and the request is made elsewhere. Suno makes a cover, an
// extension, a mashup or a rework from any account's clip (2026-11-26); only
// splitting a clip into stems or transcribing it needs its owner, and those
// routes ask for it outright.
func ownerFirst(pool []*SunoAccount, owner *SunoAccount) []*SunoAccount {
	if owner == nil {
		return pool
	}
	for i, a := range pool {
		if a.ID != owner.ID {
			continue
		}
		ordered := make([]*SunoAccount, 0, len(pool))
		ordered = append(ordered, a)
		ordered = append(ordered, pool[:i]...)
		ordered = append(ordered, pool[i+1:]...)
		return ordered
	}
	return pool
}

// SunoAccountTestGenerateInput carries operator-entered parameters for a live
// connectivity/generation test against a specific upstream Suno account.
type SunoAccountTestGenerateInput struct {
	Model         string
	Description   string
	Title         string
	Style         string
	NegativeStyle string
	Lyrics        string
	Instrumental  bool
	VocalGender   string
	Weirdness     *float64
	StyleWeight   *float64
}

// SunoAccountTestClipResult is returned when polling a live test clip.
type SunoAccountTestClipResult struct {
	ID               string
	Title            string
	Status           string
	CreatedAt        string
	SongURL          string
	AudioURL         string
	UpstreamAudioURL string
	CoverImageURL    string
	Error            string
	Model            string
	Style            string
	Lyrics           string
	Duration         *float64
	LatencyMs        int64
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
	resp, _, verdict := uc.executeAttempt(ctx, drv, acc, SunoGatewayRequest{
		Method: http.MethodGet,
		Path:   "/v0/audio/" + url.PathEscape(clipID),
	})
	errType, errMsg := verdict.errType, verdict.msg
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
	if polled, perr := parsePolledClip(resp.Body); perr == nil && polled != nil {
		out.SongURL = polled.SongURL
		out.UpstreamAudioURL = polled.AudioURL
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

// executeAttempt makes one request to Suno as the given account. On failure
// it returns what it was told, and what that does to the account; the caller
// decides whether another account may do better.
func (uc *SunoGatewayUsecase) executeAttempt(
	ctx context.Context,
	drv SunoDriver,
	acc *SunoAccount,
	req SunoGatewayRequest,
) (resp *SunoUpstreamResponse, statusCode int, verdict failureVerdict) {
	token, refreshedAcc, err := uc.tokens.AccessToken(ctx, acc.ID)
	if err != nil {
		return nil, 0, classifyTokenFailure(err)
	}
	if refreshedAcc != nil {
		acc = refreshedAcc
	}
	var proxyURL *url.URL
	if acc.ProxyID != nil && uc.proxies != nil {
		proxyURL, err = uc.proxies.ResolveProxyURL(ctx, acc.ProxyID)
		if err != nil {
			return nil, 0, classifyTokenFailure(err)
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
		PersonaID:   req.NativePersonaID,
		FreshToken:  freshTokenFor(uc.tokens, acc.ID),
	}

	resp, err = drv.Forward(ctx, upReq)
	if err != nil {
		return nil, 0, classifyTransportFailure(err)
	}

	// One forced refresh on a 401: the token may only have aged out.
	if resp.StatusCode == http.StatusUnauthorized {
		newToken, newAcc, rerr := uc.tokens.ForceRefreshAccessToken(ctx, acc.ID)
		if rerr != nil {
			return nil, 0, classifyTokenFailure(rerr)
		}
		if newToken != "" {
			upReq.AccessToken = newToken
			if newAcc != nil {
				upReq.Account = newAcc
			}
			resp, err = drv.Forward(ctx, upReq)
			if err != nil {
				return nil, 0, classifyTransportFailure(err)
			}
		}
	}

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return resp, resp.StatusCode, failureVerdict{}
	}
	return resp, resp.StatusCode, classifyUpstreamFailure(resp.StatusCode, resp.Body)
}

// recordSuccess notes that the account worked, which also forgets the
// tokens Studio refused before: the strikes are consecutive ones.
func (uc *SunoGatewayUsecase) recordSuccess(ctx context.Context, accID uuid.UUID) {
	_ = uc.accounts.RecordCallResult(ctx, accID, true, uc.now())
	if uc.state != nil {
		_ = uc.state.ClearAuthFailure(ctx, accID)
	}
}

// applyFailure does to the account what the verdict says. Nothing is done
// when the fault was not the account's.
func (uc *SunoGatewayUsecase) applyFailure(ctx context.Context, accID uuid.UUID, operation string, v failureVerdict) {
	switch v.penalty {
	case penaltyCooldown:
		_ = uc.accounts.SetCooldown(ctx, accID, uc.now().Add(uc.tuning.cooldownFor(v.reason)), v.reason)
	case penaltyAuthStrike:
		if uc.state != nil {
			if n, err := uc.state.CountAuthFailure(ctx, accID, uc.tuning.TokenRefusalWindow); err == nil && n >= uc.tuning.TokenRefusalThreshold {
				uc.markError(ctx, accID, fmt.Sprintf("Studio rejected %d freshly signed tokens in a row", n))
			}
		}
	case penaltyMarkError:
		uc.markError(ctx, accID, v.msg)
	case penaltyOpUnsupported:
		if uc.state != nil {
			_ = uc.state.MarkOperationUnsupported(ctx, accID, operation)
		}
	}
}

func (uc *SunoGatewayUsecase) markError(ctx context.Context, accID uuid.UUID, message string) {
	if applied, err := uc.accounts.MarkError(ctx, accID, trimErr(message)); err != nil {
		log.Warn("suno account could not be set to error", "account_id", accID, "err", err)
	} else if applied {
		log.Warn("suno account set to error", "account_id", accID, "message", trimErr(message))
	}
}

// selectCandidates returns the accounts that may take a request now, best
// first. An account is left out when it is cooling down, when its plan does
// not offer the operation or the model the route is made with, or when its
// last known balance cannot pay for it.
func (uc *SunoGatewayUsecase) selectCandidates(ctx context.Context, all []*SunoAccount, groupID *uuid.UUID, route SunoGatewayRoute, now time.Time) []*SunoAccount {
	cap, operation := route.Capability, route.Operation

	// Pre-filter purely in memory before making any Redis calls so inactive,
	// cooling, wrong-group, or driver-incompatible accounts do not incur N+1
	// Redis lookups.
	pre := make([]*SunoAccount, 0, len(all))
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
		pre = append(pre, a)
	}
	if len(pre) == 0 {
		return nil
	}

	exhausted := uc.billingExcluded(ctx, pre, route.RequiredModel)
	eligible := make([]*SunoAccount, 0, len(pre))
	for _, a := range pre {
		if exhausted[a.ID] {
			continue
		}
		if uc.state != nil {
			if ops, err := uc.state.UnsupportedOperations(ctx, a.ID); err == nil && slices.Contains(ops, operation) {
				continue
			}
		}
		eligible = append(eligible, a)
	}
	if len(eligible) <= 1 {
		return eligible
	}

	dispatch, order := uc.groupDispatch(ctx, groupID)
	if dispatch == SunoGroupDispatchBalanced {
		// Work is shared by weight alone, whatever the priorities.
		slices.SortFunc(eligible, func(a, b *SunoAccount) int { return a.Position - b.Position })
		return weightedOrder(eligible)
	}

	// Group by priority (lower number = higher priority), weighted shuffle
	// within each tier. A group set to "lower first" takes the tiers in the
	// other order.
	slices.SortFunc(eligible, func(a, b *SunoAccount) int {
		if a.Priority != b.Priority {
			if order == SunoGroupPriorityLow {
				return b.Priority - a.Priority
			}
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

// resourceOwner finds which account owns an upstream resource. A clip the
// gateway made is also found by its own record: the affinity row is written
// once, after the clip, and a failure between the two must not leave the
// clip without an owner.
func (uc *SunoGatewayUsecase) resourceOwner(ctx context.Context, resType, resID string) (*SunoResource, error) {
	res, err := uc.resources.Get(ctx, resType, resID)
	if err != nil || res != nil || resType != SunoResourceClip || uc.pipeline == nil {
		return res, err
	}
	clip, cerr := uc.pipeline.GetClip(ctx, resID)
	if cerr != nil {
		if errors.Is(cerr, ErrSunoClipNotFound) {
			return nil, nil
		}
		return nil, cerr
	}
	if clip == nil || clip.AccountID == uuid.Nil {
		return nil, nil
	}
	return &SunoResource{ResourceType: SunoResourceClip, ResourceID: resID, AccountID: clip.AccountID, APIKeyID: clip.APIKeyID}, nil
}

// queuesRoute says whether a route is answered with a task and made by a
// worker, which can wait for an account where a request cannot.
func (uc *SunoGatewayUsecase) queuesRoute(route SunoGatewayRoute) bool {
	return (route.TracksAsyncClip || route.TracksAsyncMIDI) && uc.pipeline != nil && uc.pipeline.CanSubmitAsync()
}

// groupDispatch reads the dispatch policy of the key's group. A key with no
// group, a group set to inherit, or one that cannot be read is dispatched by
// priority, higher first: the gateway's own policy.
func (uc *SunoGatewayUsecase) groupDispatch(ctx context.Context, groupID *uuid.UUID) (dispatch, order string) {
	dispatch, order = SunoGroupDispatchPriority, SunoGroupPriorityHigh
	if uc.groups == nil || groupID == nil {
		return dispatch, order
	}
	g, err := uc.groups.Get(ctx, *groupID)
	if err != nil || g == nil {
		return dispatch, order
	}
	if g.Dispatch == SunoGroupDispatchBalanced {
		dispatch = SunoGroupDispatchBalanced
	}
	if g.PriorityOrder == SunoGroupPriorityLow {
		order = SunoGroupPriorityLow
	}
	return dispatch, order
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

// billingExcluded returns the accounts their cached billing rules out: no
// credits left, past due, or no use of the Studio model a route needs. It
// goes by what the billing cache said last, so an account with no cache is
// not judged, and neither is anything when the cache cannot be read.
func (uc *SunoGatewayUsecase) billingExcluded(ctx context.Context, accounts []*SunoAccount, studioModel string) map[uuid.UUID]bool {
	out := map[uuid.UUID]bool{}
	if uc.state == nil {
		return out
	}
	ids := make([]uuid.UUID, 0, len(accounts))
	for _, a := range accounts {
		ids = append(ids, a.ID)
	}
	caches, err := uc.state.GetBillingCaches(ctx, ids)
	if err != nil {
		return out
	}
	for id, cached := range caches {
		if cached == nil {
			continue
		}
		if cached.Billing != nil && (cached.Billing.Credits <= 0 || cached.Billing.IsPastDue) {
			out[id] = true
		}
		if accountLacksModel(cached, studioModel) {
			out[id] = true
		}
	}
	return out
}

func (uc *SunoGatewayUsecase) recordLog(ctx context.Context, entry *SunoUsageLog) {
	if uc.logs == nil {
		return
	}
	// What happened is worth keeping whatever the caller does by now.
	ctx, cancel := settleCtx(ctx)
	defer cancel()
	if err := uc.logs.Create(ctx, entry); err != nil {
		log.Warn("suno gateway write usage log failed", "request_id", entry.ID, "err", err)
	}
}

// groupAllowsModel checks whether a group's non-empty model allowlist permits
// the requested v0 or Studio model name. An entry is matched as written, and
// a v0 name the gateway knows also by the Studio model it stands for; an
// entry it does not know is never read as v6 (StudioModelFor's fallback),
// which would let a list of custom names admit v6.
func groupAllowsModel(allowed []string, v0Model, requiredStudioModel string) bool {
	reqStudio := strings.ToLower(strings.TrimSpace(requiredStudioModel))
	reqV0 := strings.ToLower(strings.TrimSpace(v0Model))
	for _, m := range allowed {
		entry := strings.ToLower(strings.TrimSpace(m))
		if entry == "" {
			continue
		}
		if (reqV0 != "" && entry == reqV0) || entry == reqStudio {
			return true
		}
		if knownV0Model(entry) && StudioModelFor(entry) == reqStudio {
			return true
		}
	}
	return false
}

func knownV0Model(m string) bool {
	switch m {
	case "v6", "v6-mini", "v6-wild":
		return true
	}
	return false
}

// errModelNotAllowed is the key's group refusing the model a request needs:
// the client's to change, so it is neither retried nor failed over.
var errModelNotAllowed = errors.New("the API key's group does not allow this model")

// checkGroupModel says whether the key's group lets a route use the model it
// needs. A group that cannot be read refuses nothing silently: its error is
// returned, for the caller to treat as a fault of the gateway's own.
func (uc *SunoGatewayUsecase) checkGroupModel(ctx context.Context, groupID *uuid.UUID, route SunoGatewayRoute) error {
	if uc.groups == nil || groupID == nil || route.RequiredModel == "" {
		return nil
	}
	g, err := uc.groups.Get(ctx, *groupID)
	if err != nil {
		if errors.Is(err, ErrSunoGroupNotFound) {
			return nil
		}
		return err
	}
	if g == nil || len(g.Models) == 0 || groupAllowsModel(g.Models, route.Model, route.RequiredModel) {
		return nil
	}
	return errModelNotAllowed
}

// ownerState says whether the account that owns what a route must work from
// can take the request. permanent names why it never will for this key
// (another group's account, or no driver for the operation); otherwise a
// false usable is an account out of service (error, disabled), which is
// waited for, never replaced. A cooldown does not stop the owner being
// asked: nothing else can do the work, and what the account cools down for
// may cost this operation nothing.
func (uc *SunoGatewayUsecase) ownerState(acc *SunoAccount, groupID *uuid.UUID, route SunoGatewayRoute) (usable bool, permanent string) {
	if groupID != nil && (acc.GroupID == nil || *acc.GroupID != *groupID) {
		return false, "The resource belongs to an upstream account outside this API key's group"
	}
	if drv := uc.drivers[acc.AuthType]; drv == nil || !drv.Supports(route.Capability) {
		return false, "No upstream driver supports this operation"
	}
	return acc.Status == SunoAccountStatusActive, ""
}

// settleCtx gives a settlement a few seconds of its own. A caller is free to
// hang up as soon as it has its answer, and what it owes must not depend on
// its staying.
func settleCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
}

// recordKeyUsage counts a call on its key: a statistic, never a limit.
func (uc *SunoGatewayUsecase) recordKeyUsage(ctx context.Context, keyID uuid.UUID, success bool, songs int64) {
	if uc.keyRepo == nil || keyID == uuid.Nil {
		return
	}
	ctx, cancel := settleCtx(ctx)
	defer cancel()
	if err := uc.keyRepo.RecordUsage(ctx, keyID, success, songs, uc.now()); err != nil {
		log.Warn("suno gateway could not count a call on its key", "api_key_id", keyID, "err", err)
	}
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

// --- Local task/clip fast-path & resource extraction ---

func (uc *SunoGatewayUsecase) handleLocalTaskRead(ctx context.Context, reqID, rawID string) *SunoGatewayResponse {
	if uc.pipeline == nil {
		return v0ErrorResponse(reqID, http.StatusNotFound, "not_found", "Task not found")
	}
	taskID, err := uuid.Parse(strings.TrimSpace(rawID))
	if err != nil {
		return v0ErrorResponse(reqID, http.StatusNotFound, "not_found", "Task not found")
	}
	task, clips, err := uc.pipeline.GetTaskWithClips(ctx, taskID)
	if errors.Is(err, ErrSunoTaskNotFound) {
		return v0ErrorResponse(reqID, http.StatusNotFound, "not_found", "Task not found")
	}
	if err != nil {
		log.Error("suno gateway get task failed", "request_id", reqID, "task_id", taskID, "err", err)
		return v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Internal server error")
	}
	out := uc.pipeline.BuildClientTaskResponse(ctx, task, clips)
	raw, err := json.Marshal(out)
	if err != nil {
		return v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Internal server error")
	}
	return &SunoGatewayResponse{
		StatusCode:  http.StatusOK,
		ContentType: "application/json",
		Body:        raw,
		RequestID:   reqID,
	}
}

func (uc *SunoGatewayUsecase) tryLocalClipRead(ctx context.Context, reqID string, route SunoGatewayRoute, body []byte) *SunoGatewayResponse {
	clip, err := uc.pipeline.GetClip(ctx, route.AffinityID)
	if errors.Is(err, ErrSunoClipNotFound) || (err == nil && clip == nil) {
		return nil
	}
	if err != nil {
		log.Error("suno gateway local clip lookup failed", "request_id", reqID, "clip_id", route.AffinityID, "err", err)
		return v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Internal server error")
	}
	if route.LocalDownload {
		var req V0DownloadAudioRequest
		_ = json.Unmarshal(body, &req)
		format := strings.ToLower(strings.TrimSpace(req.Format))
		storedFmt := audioExtFromObjectKey(clip.AudioObjectKey)
		if format == "wav" && storedFmt != "wav" {
			return v0ErrorResponse(reqID, http.StatusBadRequest, "invalid_request", `wav format is not supported by this gateway; use "mp3"`)
		}
		if format == "" {
			format = storedFmt
		}
		if req.Confirm == nil || !*req.Confirm {
			msg := "Call again with confirm: true to mint a download URL."
			preview := V0AudioDownloadResponse{
				Status:  "requires_credit",
				Format:  format,
				Message: &msg,
			}
			raw, _ := json.Marshal(preview)
			return &SunoGatewayResponse{
				StatusCode:  http.StatusOK,
				ContentType: "application/json",
				Body:        raw,
				RequestID:   reqID,
			}
		}
		if clip.AudioObjectKey == "" {
			if clip.UpstreamStatus == ClipUpstreamError || clip.UpstreamStatus == ClipUpstreamUnknown || clip.MediaStatus == ClipMediaFailed {
				return v0ErrorResponse(reqID, http.StatusUnprocessableEntity, "not_ready", "Audio clip failed to generate or ingest")
			}
			msg := "the file is being prepared; call again in a few seconds"
			pending := V0AudioDownloadResponse{
				Status:  "processing",
				Format:  format,
				Message: &msg,
			}
			raw, _ := json.Marshal(pending)
			return &SunoGatewayResponse{
				StatusCode:  http.StatusOK,
				ContentType: "application/json",
				Body:        raw,
				RequestID:   reqID,
			}
		}
		dl, ok, derr := uc.pipeline.BuildLocalDownloadResponse(ctx, clip, format)
		if errors.Is(derr, ErrSunoUnsupportedFormat) {
			return v0ErrorResponse(reqID, http.StatusBadRequest, "invalid_request", `wav format is not supported by this gateway; use "mp3"`)
		}
		if derr != nil {
			log.Error("suno gateway presign clip download failed", "request_id", reqID, "clip_id", clip.ClipID, "err", derr)
			return v0ErrorResponse(reqID, http.StatusServiceUnavailable, "storage_unavailable", "Failed to generate download URL")
		}
		if !ok {
			return v0ErrorResponse(reqID, http.StatusServiceUnavailable, "storage_unavailable", "Media storage is unavailable")
		}
		raw, _ := json.Marshal(dl)
		return &SunoGatewayResponse{
			StatusCode:  http.StatusOK,
			ContentType: "application/json",
			Body:        raw,
			RequestID:   reqID,
		}
	}

	out := uc.pipeline.BuildClientClipResponse(ctx, clip)
	raw, _ := json.Marshal(out)
	return &SunoGatewayResponse{
		StatusCode:  http.StatusOK,
		ContentType: "application/json",
		Body:        raw,
		RequestID:   reqID,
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
		if arr, ok := v["stems"].([]any); ok {
			for _, elem := range arr {
				if obj, ok := elem.(map[string]any); ok {
					if audioID, ok := obj["audio_id"].(string); ok && strings.TrimSpace(audioID) != "" {
						id := strings.TrimSpace(audioID)
						addRes(SunoResourceClip, id)
						if route.EmitsType == SunoResourceStemGroup {
							name, _ := obj["name"].(string)
							st, _ := obj["status"].(string)
							if st == "" {
								st = ClipUpstreamSubmitted
							}
							clips = append(clips, SunoUsageClip{
								ID:     id,
								Title:  name,
								Status: st,
							})
						}
					}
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

// maxModeCreditMultiplier is what a Max Mode clip costs next to a normal one
// of the same operation: 10 credits against 5, measured on 2026-11-26. Every
// Max request is answered with two clips, at twice the credits each.
const maxModeCreditMultiplier = 2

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
	if !route.TracksAsyncClip && !route.TracksAsyncMIDI {
		return 0
	}
	switch strings.ToLower(strings.TrimSpace(route.Operation)) {
	case "stems":
		if strings.EqualFold(strings.TrimSpace(route.StemMode), "twelve") {
			return 50
		}
		return 10
	case "midi":
		return 10
	}
	perClip := EstimateClipCredits(route.Operation, route.Model)
	if route.MaxMode {
		perClip *= maxModeCreditMultiplier
	}
	if clipCount <= 0 {
		clipCount = 1
	}
	return perClip * clipCount
}
