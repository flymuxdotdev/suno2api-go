package biz

import (
	"context"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/go-kratos/kratos/v3/log"
	"github.com/google/uuid"
)

// SunoResourceType enumerates upstream resource types tracked for account affinity.
const (
	SunoResourceClip       = "clip"
	SunoResourceMIDIUpload = "midi_upload"
	SunoResourceStemGroup  = "stem_group"
	SunoResourceVoice      = "voice"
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
	ProxyChain  ProxyChain
	AccessToken string
	Account     *SunoAccount
	// ResolvedModel is the final Studio MV computed by the scheduler via
	// ResolveAccountModel (honoring account-level model_mapping). Drivers use
	// this verbatim when non-empty so scheduling, runtime capability blocking,
	// and upstream submission always agree on the exact model sent to Suno.
	ResolvedModel string
	// PersonaID is the account's own voice persona ID a generation is to
	// sing with. The gateway resolves its voice_id to it before the call.
	PersonaID string
	// UploadObjectKey is the stored file an upload (POST /v0/audio/uploads,
	// POST /v0/midi/uploads) streams to Suno; UploadTitle is the audio
	// clip's title, which Suno takes from the uploaded file's name.
	UploadObjectKey string
	UploadTitle     string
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
	// RetryAfter is the upstream rate-limit wait duration parsed from
	// Retry-After / RateLimit-Reset headers on 429/503 responses, if present.
	RetryAfter time.Duration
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

// SunoBillingRefresher refreshes one account's billing snapshot on demand.
// SunoAccountUsecase implements this alongside SunoTokenProvider.
type SunoBillingRefresher interface {
	RefreshAccountBilling(ctx context.Context, id uuid.UUID) (*SunoAccount, error)
}

const (
	sunoBillingRefreshTimeout = 15 * time.Second
	sunoPlanHealThrottleTTL   = 5 * time.Minute
)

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
	// RequestedModel preserves the original model requested by the client
	// before global or account-level model mapping is applied.
	RequestedModel string
	// RequiredModel is the Studio model a generation is made with
	// (StudioModelFor its Model). Only accounts whose plan has it are
	// scheduled. Empty for a route that makes nothing with a model.
	RequiredModel string
	// FixedModel marks an operation Suno serves with RequiredModel only
	// (MIDI transcription, speech): the client does not choose the model,
	// so global model mapping never rewrites it.
	FixedModel bool
	EmitsType  string
	// StemMode records the validated stem split mode ("two", "twelve", "extract")
	// for credit estimation and task result metadata.
	StemMode string
	// StemName records the requested single instrument for mode="extract".
	StemName string
	// FeatureKey overrides Operation for plan-level unsupported-feature
	// tracking when several routes share one analytics Operation (for example,
	// audio_analysis vs lyrics, or mashup vs cover). Empty falls back to Operation.
	FeatureKey string
	// MaxMode says the request asked for suno.com's Max Mode, which costs
	// twice the credits of a normal clip.
	MaxMode bool
	// HasDuration says the request specified a custom target duration.
	HasDuration bool
	// RequiresPaidPlan marks operations or modifiers that Suno restricts to
	// paid subscriptions so free (including empty-tier) accounts are skipped
	// before calling upstream.
	RequiresPaidPlan bool
	// VoiceStep names the voice enrolment step this route performs, when
	// it is one; see the VoiceStep constants.
	VoiceStep string
	// VoiceCreate carries the options of POST /v0/voices.
	VoiceCreate SunoVoiceCreateParams
	// VoiceFromAudio carries the options of POST /v0/voices/from-audio.
	VoiceFromAudio SunoVoiceFromAudioParams
	// VoiceLanguage is the language asked of GET /v0/voices/phrase.
	VoiceLanguage string
}

// baseFeatureKey names the fine-grained base capability of this route,
// falling back to Operation when FeatureKey is unset.
func (r SunoGatewayRoute) baseFeatureKey() string {
	return firstNonEmpty(strings.TrimSpace(r.FeatureKey), strings.TrimSpace(r.Operation))
}

// optionalPlanFeatures lists plan-gated modifiers carried by this request that
// may trigger a 403 plan-lacks-feature refusal on accounts that otherwise
// support the base operation.
func (r SunoGatewayRoute) optionalPlanFeatures() []string {
	var feats []string
	if r.MaxMode {
		feats = append(feats, "max_mode")
	}
	if r.HasDuration {
		feats = append(feats, "custom_duration")
	}
	if r.AffinityType == SunoResourceVoice {
		feats = append(feats, "voice_generate")
	}
	if r.Operation == "stems" && (r.StemMode == "twelve" || r.StemMode == "extract") {
		feats = append(feats, "stems:"+r.StemMode)
	}
	return feats
}

// RequiredFeatures returns every capability key an account must not have
// marked unsupported in order to serve this route.
func (r SunoGatewayRoute) RequiredFeatures() []string {
	opt := r.optionalPlanFeatures()
	base := r.baseFeatureKey()
	if base == "" {
		return opt
	}
	out := make([]string, 0, 1+len(opt))
	out = append(out, base)
	return append(out, opt...)
}

// NeedsPaidPlan reports whether this route requires a paid Suno plan, either
// declared via RequiresPaidPlan or implied by paid-only modifiers/operations.
func (r SunoGatewayRoute) NeedsPaidPlan() bool {
	if r.RequiresPaidPlan || r.MaxMode || r.HasDuration {
		return true
	}
	if r.Capability == SunoCapVoiceGenerate || r.Capability == SunoCapVoiceEnroll {
		return true
	}
	if r.AffinityType == SunoResourceVoice {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(r.Operation)) {
	case "stems", "midi", "infill", VoiceOperationEnroll:
		return true
	}
	return false
}

// PlanBlockKeys returns the capability keys to record in
// suno_unsupported_op:{accountID} when Suno refuses this route with 403
// planLacksFeature. When one or more optional plan-gated modifiers are
// present, each modifier is recorded individually so the base operation (e.g.
// normal "generate") stays usable while preventing repeated 403s on any
// multi-modifier combination.
func (r SunoGatewayRoute) PlanBlockKeys() []string {
	opt := r.optionalPlanFeatures()
	if len(opt) > 0 {
		return opt
	}
	if base := r.baseFeatureKey(); base != "" {
		return []string{base}
	}
	return nil
}

// PlanBlockKey returns a deterministic primary capability key to record in
// suno_unsupported_op:{accountID} when Suno refuses this route with 403
// planLacksFeature.
func (r SunoGatewayRoute) PlanBlockKey() string {
	keys := r.PlanBlockKeys()
	if len(keys) == 0 {
		return ""
	}
	return keys[0]
}

// SunoGatewayRequest represents an incoming /v0/ HTTP request from a client.
type SunoGatewayRequest struct {
	RequestID string
	Method    string
	Path      string
	// ClientPath, when non-empty, is the external HTTP path the caller invoked
	// (e.g. "/suno/submit/MUSIC" via a compatibility adapter) and is recorded in
	// usage logs while Path continues to carry the internal /v0/ route path.
	ClientPath  string
	RawQuery    string
	ContentType string
	Body        []byte
	BearerToken string
	ClientIP    string
	UserAgent   string
	Route       *SunoGatewayRoute
	// VoicePersonas maps each account a generation with a voice_id may run
	// on to the persona of the voice there, resolved by the voice usecase.
	VoicePersonas map[uuid.UUID]string
	// UploadObjectKey / UploadTitle: see SunoUpstreamRequest.
	UploadObjectKey string
	UploadTitle     string
}

func (r SunoGatewayRequest) logEndpoint() string {
	p := strings.TrimSpace(r.ClientPath)
	if p == "" {
		p = r.Path
	}
	return r.Method + " " + p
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
	keys                     *SunoAPIKeyUsecase
	keyRepo                  SunoAPIKeyRepo
	accounts                 SunoAccountRepo
	state                    SunoAccountStateRepo
	resources                SunoResourceRepo
	logs                     SunoUsageLogRepo
	tokens                   SunoTokenProvider
	proxies                  SunoProxyResolver
	pipeline                 *SunoClipPipelineUsecase
	drivers                  map[string]SunoDriver
	voices                   *SunoVoiceUsecase
	groups                   SunoGroupRepo
	audio                    AudioConverter
	files                    *SunoFileUsecase
	fileWaitWindow           time.Duration
	wavSem                   chan struct{}
	tuning                   SunoTuning
	tuningSource             SunoTuningSource
	modelMappingSource       SunoModelMappingSource
	migrateCoverPollInterval time.Duration
	migrateCoverPollTimeout  time.Duration
	migrateLockMu            sync.Mutex
	migrateLocks             map[string]*clipMigrateLockEntry
	midiUploadFlight         sharedFlight
	now                      func() time.Time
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
		wavSem:    make(chan struct{}, sunoWAVTranscodeConcurrency),
		tuning:    DefaultSunoTuning(),
		now:       func() time.Time { return time.Now().UTC() },
	}
}

// UseVoices lets the gateway resolve voice_ids and run the voice enrolment
// steps through the voice usecase.
func (uc *SunoGatewayUsecase) UseVoices(voices *SunoVoiceUsecase) {
	uc.voices = voices
	if voices != nil {
		voices.UseClipMigrator(uc)
	}
}

// UseGroups lets the gateway enforce per-group model allowlists (group.Models)
// when selecting candidate accounts.
func (uc *SunoGatewayUsecase) UseGroups(groups SunoGroupRepo) {
	uc.groups = groups
}

// UseAudioConverter equips the gateway with a pure-Go audio converter used
// for fallback stereo WAV transcoding when lossless upstream WAV is unavailable.
func (uc *SunoGatewayUsecase) UseAudioConverter(audio AudioConverter) {
	uc.audio = audio
}

// UseTuning sets what an operator may change about the pool: how long an
// account is cooled down, how many are tried, when refusals end one.
func (uc *SunoGatewayUsecase) UseTuning(t SunoTuning) {
	if tuned, ok := t.applied(); ok {
		uc.tuning = tuned
	}
}

// UseTuningSource attaches a live SunoTuningSource read on each operation.
func (uc *SunoGatewayUsecase) UseTuningSource(src SunoTuningSource) {
	uc.tuningSource = src
}

// UseModelMappingSource attaches a live global SunoModelMappingSource applied
// before group model checks and account scheduling.
func (uc *SunoGatewayUsecase) UseModelMappingSource(src SunoModelMappingSource) {
	uc.modelMappingSource = src
}

func (uc *SunoGatewayUsecase) currentModelMapping(ctx context.Context) map[string]string {
	if uc.modelMappingSource != nil {
		return uc.modelMappingSource.Current(ctx)
	}
	return nil
}

func (uc *SunoGatewayUsecase) currentTuning(ctx context.Context) SunoTuning {
	if uc.tuningSource != nil {
		return uc.tuningSource.Current(ctx)
	}
	return uc.tuning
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
	// read never reaches an upstream account, and it is the only way to work
	// with voices.
	if route.VoiceStep != "" {
		if uc.voices == nil {
			return v0ErrorResponse(reqID, http.StatusServiceUnavailable, "voice_cloning_disabled", "Voice cloning is disabled on this gateway")
		}
		if route.VoiceStep == VoiceStepGetVoice {
			return uc.voices.GetVoice(ctx, reqID, route.AffinityID)
		}
		if !uc.voices.Enabled(ctx) {
			return v0ErrorResponse(reqID, http.StatusServiceUnavailable, "voice_cloning_disabled", "Voice cloning is disabled on this gateway")
		}
	}

	// 3. Local-read fast paths: GET /v0/tasks/{id}, POST /v0/audio/{id}/download,
	// and GET /v0/audio/{id}. Downloads serve from local storage when cached,
	// and for WAV or external clips orchestrate lossless export / playback
	// decryption and stereo WAV fallback.
	if route.LocalTaskRead {
		return uc.handleLocalTaskRead(ctx, reqID, route.AffinityID)
	}
	if route.LocalDownload {
		return uc.handleDownload(ctx, reqID, key, route, req.Body)
	}
	if route.LocalClipRead {
		if uc.pipeline != nil {
			if resp := uc.tryLocalClipRead(ctx, reqID, route); resp != nil {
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

	// 4b. A voice enrolment step: POST /v0/voices and POST /v0/voices/from-audio
	// run asynchronously via task_id; GET /v0/voices/phrase forwards to an
	// eligible account with a free voice slot.
	var voiceState *VoiceStepState
	if uc.voices != nil && route.VoiceStep != "" {
		if route.VoiceStep == VoiceStepCreate {
			resp, enqueued := uc.voices.EnqueueVoiceCreate(ctx, reqID, started, key, route, req)
			if enqueued {
				// Counted by the worker once Suno has answered.
				usageCounted = true
			}
			return resp
		}
		if route.VoiceStep == VoiceStepFromAudio {
			resp, enqueued := uc.voices.EnqueueVoiceFromAudio(ctx, reqID, started, key, route, req)
			if enqueued {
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

	// 4c. Apply global model mapping rules (pure rewrite, not a whitelist)
	// before group model checks, voice resolution, and account scheduling.
	if route.RequestedModel == "" {
		route.RequestedModel = strings.TrimSpace(route.Model)
	}
	if !route.FixedModel && (route.Model != "" || route.RequiredModel != "") {
		if mapping := uc.currentModelMapping(ctx); len(mapping) > 0 {
			route.Model, route.RequiredModel = ApplyGlobalModelMapping(mapping, route.Model, route.RequiredModel)
		}
	}
	// Keep MIDI affinity aligned with the final target model after global model
	// mapping: -wild models stay pinned to the MIDI-uploading account (native
	// user_uploaded_midi_id), while non-wild models schedule freely and flatten
	// to MIDI -> WAV -> 0-credit upload -> Cover.
	midiUploadID := ""
	if route.Operation == "generate" {
		midiUploadID = extractMIDIUploadID(req.Body)
		if midiUploadID != "" && route.AffinityType != SunoResourceVoice {
			if shouldFlattenMIDIToCover(midiUploadID, route.Model, route.RequiredModel) {
				route.AffinityMode = AffinityNone
				route.AffinityType = ""
				route.AffinityID = ""
			} else {
				route.AffinityMode = AffinityRequired
				route.AffinityType = SunoResourceMIDIUpload
				route.AffinityID = midiUploadID
			}
		}
	}
	req.Route = &route

	// 4c-bis. Enforce source-group authorization for any midi_upload_id before
	// scheduling (covers non-wild Cover flattening and voice+MIDI combinations
	// where route.AffinityType is not SunoResourceMIDIUpload).
	if midiUploadID != "" && route.AffinityType != SunoResourceMIDIUpload {
		if _, status, code, msg := uc.authorizeMIDIUploadAccess(ctx, key.GroupID, midiUploadID); status != 0 {
			return v0ErrorResponse(reqID, status, code, msg)
		}
	}

	// 4d. The key's group may limit the models it generates with. It is
	// the client's choice to change, so the refusal is final and says so.
	if err := uc.checkGroupModel(ctx, key.GroupID, route); err != nil {
		if !errors.Is(err, errModelNotAllowed) {
			log.Error("suno gateway group lookup failed", "request_id", reqID, "err", err)
			return v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Internal server error")
		}
		msg := "The API key's group does not allow model " + route.RequiredModel
		uc.recordLog(ctx, &SunoUsageLog{
			ID:             reqID,
			At:             started,
			KeyID:          key.ID,
			KeyName:        key.Name,
			Operation:      route.Operation,
			Model:          route.Model,
			RequestedModel: route.RequestedModel,
			Endpoint:       req.logEndpoint(),
			Status:         UsageStatusFailed,
			ErrorType:      UsageErrBadRequest,
			ErrorMessage:   msg,
			RequestParams:  reqParams,
			DurationMs:     uc.now().Sub(started).Milliseconds(),
			ClientIP:       req.ClientIP,
			UserAgent:      req.UserAgent,
		})
		return v0ErrorResponse(reqID, http.StatusForbidden, "model_not_allowed", msg)
	}

	// 4e. For uploads with a client-supplied file_id, validate existence,
	// readiness, and size read-only before account scheduling so pool
	// cooldowns or empty pools never mask 404/409/413 with 503.
	if route.Operation == SunoOperationUpload || route.Operation == SunoOperationMIDIUpload {
		maxBytes := int64(SunoFileMaxBytes)
		if route.Operation == SunoOperationMIDIUpload {
			maxBytes = SunoMIDIUploadMaxBytes
		}
		if errResp := uc.precheckUploadFile(ctx, reqID, req.Body, maxBytes); errResp != nil {
			return errResp
		}
	}

	// 5. Resolve candidate accounts (three-tier affinity vs capability-scheduled pool).
	var (
		candidates      []*SunoAccount
		needsMigration  bool
		excludedOwnerID uuid.UUID
	)
	switch {
	case voiceState != nil && len(voiceState.candidates) > 0:
		// A voice enrolment step whose candidate order the voice usecase
		// settled (preferring accounts that serve the default model).
		candidates = voiceState.candidates
	case route.AffinityType == SunoResourceVoice:
		// A voice_id names a gateway voice, not an upstream resource: the
		// voice usecase knows which account implements it now. Resolving an
		// existing copy does not require an audio converter or external cloner.
		if uc.voices == nil {
			return v0ErrorResponse(reqID, http.StatusServiceUnavailable, "voice_cloning_disabled", "Voice cloning is disabled on this gateway")
		}
		resolution, verr := uc.voices.ResolveVoice(ctx, key.GroupID, route.AffinityID, route.RequiredModel, route.Model)
		// A voice with no usable copy does not hold up an async generation when
		// it can cool down or be rebuilt: the submit task waits for one, up to
		// the voice wait timeout. When rebuilding is disabled and no copy is
		// cooling down, fail immediately with 409 voice_unavailable.
		if verr == nil && len(resolution.Candidates) == 0 &&
			resolution.Reason != voiceReasonNotRebuildable &&
			route.TracksAsyncClip && uc.pipeline.CanSubmitAsync() {
			break
		}
		if verr != nil || len(resolution.Candidates) == 0 {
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
			case resolution != nil && resolution.Reason == voiceReasonNotRebuildable:
				status, code, msg = http.StatusConflict, "voice_unavailable", voiceNotRebuildableClientMsg
			default:
				// Only without the async pipeline: the client retries.
				status, code = http.StatusServiceUnavailable, SunoCodePoolUnavailable
				msg = voiceWaitMessage(resolution.Reason, firstNonEmpty(route.Model, route.RequiredModel)) + "; retry shortly"
			}
			uc.recordLog(ctx, &SunoUsageLog{
				ID:             reqID,
				At:             started,
				KeyID:          key.ID,
				KeyName:        key.Name,
				Operation:      route.Operation,
				Model:          route.Model,
				RequestedModel: route.RequestedModel,
				Endpoint:       req.logEndpoint(),
				Status:         UsageStatusFailed,
				ErrorType:      UsageErrNoAccount,
				ErrorMessage:   msg,
				RequestParams:  reqParams,
				DurationMs:     uc.now().Sub(started).Milliseconds(),
				ClientIP:       req.ClientIP,
				UserAgent:      req.UserAgent,
			})
			return v0ErrorResponse(reqID, status, code, msg)
		}
		req.VoicePersonas = resolution.Personas()
		candidates = make([]*SunoAccount, len(resolution.Candidates))
		for i, c := range resolution.Candidates {
			candidates[i] = c.Account
		}
	default:
		res := uc.resolveRouteCandidates(ctx, key.GroupID, route, uc.queuesRoute(route))
		if res.NeedsMigration {
			needsMigration = true
			excludedOwnerID = res.ExcludedOwnerID
		} else if len(res.Candidates) == 0 {
			if res.Code == SunoCodePoolUnavailable {
				uc.recordLog(ctx, &SunoUsageLog{
					ID:             reqID,
					At:             started,
					KeyID:          key.ID,
					KeyName:        key.Name,
					Operation:      route.Operation,
					Model:          route.Model,
					RequestedModel: route.RequestedModel,
					Endpoint:       req.logEndpoint(),
					Status:         UsageStatusFailed,
					ErrorType:      UsageErrNoAccount,
					ErrorMessage:   res.ErrMsg,
					RequestParams:  reqParams,
					DurationMs:     uc.now().Sub(started).Milliseconds(),
					ClientIP:       req.ClientIP,
					UserAgent:      req.UserAgent,
				})
			}
			msg := res.ErrMsg
			if res.StatusCode == http.StatusInternalServerError {
				msg = "Internal server error"
			}
			return v0ErrorResponse(reqID, res.StatusCode, res.Code, msg)
		} else {
			candidates = res.Candidates
		}
	}

	// 5b. Async task fast-paths: allocate a task_id, persist suno_tasks +
	// initial usage log, enqueue the background worker, and return immediately (< 50ms).
	if route.Operation == SunoOperationUpload || route.Operation == SunoOperationMIDIUpload {
		if !uc.pipeline.CanSubmitAsync() {
			// An upload only runs in the background, where its file is read.
			return v0ErrorResponse(reqID, http.StatusServiceUnavailable, "upload_unavailable", "Uploads need the task queue, which is not configured")
		}
		maxBytes := int64(SunoFileMaxBytes)
		if route.Operation == SunoOperationMIDIUpload {
			maxBytes = SunoMIDIUploadMaxBytes
		}
		file, createdFromURL, title, errResp := uc.resolveOrCreateUploadFile(ctx, reqID, key.ID, req.Body, maxBytes)
		if errResp != nil {
			return errResp
		}
		if route.Operation == SunoOperationMIDIUpload {
			resp, enqueued := uc.enqueueMIDIUpload(ctx, reqID, started, key, route, file)
			if enqueued {
				usageCounted = true
			} else if createdFromURL {
				uc.files.DiscardNew(ctx, file)
			}
			return resp
		}
		// Replace any file_url with the server-generated file_id before the
		// task payload or usage log sees req.Body.
		req.Body, _ = json.Marshal(sunoUploadBody{FileID: file.ID.String(), Title: title})
		resp, enqueued := uc.enqueueAsyncGeneration(ctx, reqID, started, key, route, req)
		if enqueued {
			usageCounted = true
		} else if createdFromURL {
			uc.files.DiscardNew(ctx, file)
		}
		return resp
	}
	if route.TracksAsyncClip && uc.pipeline.CanSubmitAsync() {
		resp, enqueued := uc.enqueueAsyncGeneration(ctx, reqID, started, key, route, req)
		if enqueued {
			usageCounted = true
		}
		return resp
	}
	if route.TracksAsyncMIDI && uc.pipeline.CanSubmitAsync() {
		var midiOwner *SunoAccount
		if !needsMigration && len(candidates) > 0 {
			midiOwner = candidates[0]
		}
		resp, enqueued := uc.enqueueAsyncMIDI(ctx, reqID, started, key, midiOwner, route, req)
		if enqueued {
			usageCounted = true
		}
		return resp
	}

	// 6. Execute upstream calls with unified error classification & failover.
	var run failoverResult[*SunoUpstreamResponse]
	if needsMigration {
		run = uc.executeMigratedSyncRequest(ctx, key, route, req, excludedOwnerID, nil)
	} else {
		run = runWithFailover(ctx, uc, candidates, route, nil, nil, func(ctx context.Context, acc *SunoAccount) (*SunoUpstreamResponse, int, *SunoFailoverError) {
			drv := uc.drivers[acc.AuthType]
			return uc.executeAttempt(ctx, drv, acc, req)
		})
		// If an owner-bound migratable route (stems/midi) hit 403 planLacksFeature
		// on the original owner, transparently migrate to an eligible paid account.
		if !run.Succeeded && isMigratableClipRoute(route) && run.LastErr != nil && run.LastErr.Effect == EffectBlockOperation {
			excludeID := uuid.Nil
			if run.Account != nil {
				excludeID = run.Account.ID
			}
			if uc.HasPaidMigrationCandidate(ctx, key.GroupID, route, excludeID) {
				run = uc.executeMigratedSyncRequest(ctx, key, route, req, excludeID, run.Attempts)
			}
		}
	}

	if run.Succeeded && run.Value != nil {
		acc := run.Account
		resp := run.Value
		if voiceState != nil {
			completed, cerr := uc.voices.CompleteVoiceStep(ctx, key.ID, acc.ID, route, voiceState, resp)
			if cerr != nil {
				log.Error("suno gateway voice bookkeeping failed", "request_id", reqID, "err", cerr)
				return v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Internal server error")
			}
			resp = completed
		}
		uc.recordSuccess(ctx, acc.ID)
		if route.AffinityType == SunoResourceVoice && uc.voices != nil {
			uc.voices.TouchVoice(ctx, route.AffinityID)
		}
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
		effectiveModel := EffectiveAccountDisplayModel(acc, route.Model, route.RequiredModel)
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
					Model:          effectiveModel,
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
			ID:             reqID,
			At:             started,
			KeyID:          key.ID,
			KeyName:        key.Name,
			Operation:      route.Operation,
			Model:          effectiveModel,
			RequestedModel: route.RequestedModel,
			Endpoint:       req.logEndpoint(),
			Status:         UsageStatusSuccess,
			AccountID:      &accID,
			AccountName:    acc.Name,
			Attempts:       run.Attempts,
			Clips:          clips,
			RequestParams:  reqParams,
			Credits:        credits,
			DurationMs:     uc.now().Sub(started).Milliseconds(),
			ClientIP:       req.ClientIP,
			UserAgent:      req.UserAgent,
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

	// All attempts failed (or non-failover client error): the deferred count records a failed call.
	var (
		lastResp    *SunoUpstreamResponse
		lastErrType string
		lastErrMsg  string
		lastAccID   *uuid.UUID
		lastAccName string
	)
	if run.LastErr != nil {
		lastResp = run.LastErr.Response
		lastErrType = run.LastErr.ErrType
		lastErrMsg = run.LastErr.Message
	}
	if run.Account != nil {
		id := run.Account.ID
		lastAccID = &id
		lastAccName = run.Account.Name
	}
	uc.recordLog(ctx, &SunoUsageLog{
		ID:             reqID,
		At:             started,
		KeyID:          key.ID,
		KeyName:        key.Name,
		Operation:      route.Operation,
		Model:          EffectiveAccountDisplayModel(run.Account, route.Model, route.RequiredModel),
		RequestedModel: route.RequestedModel,
		Endpoint:       req.logEndpoint(),
		Status:         UsageStatusFailed,
		ErrorType:      lastErrType,
		ErrorMessage:   trimErr(lastErrMsg),
		AccountID:      lastAccID,
		AccountName:    lastAccName,
		Attempts:       run.Attempts,
		RequestParams:  reqParams,
		DurationMs:     uc.now().Sub(started).Milliseconds(),
		ClientIP:       req.ClientIP,
		UserAgent:      req.UserAgent,
	})

	// 1. Charged / ambiguous failures: Suno may have already accepted and
	// billed the request. Never collapse these into pool_unavailable so
	// callers do not fail over to another provider and double-charge.
	if run.SawSubmitUnknown {
		return v0ErrorResponse(reqID, http.StatusBadGateway, SunoCodeSubmitUnknown, "Suno accepted the generation, but its answer could not be used")
	}
	if run.SawChargedFailure {
		return v0ErrorResponse(reqID, http.StatusBadGateway, SunoCodePreviewUnresolved, "Suno returned ambiguous preview clips; generation outcome is unresolved")
	}

	// 2. Client/request-owned errors (e.g. 400/422 validation or moderation,
	// 404 not_found, 403 preview clip): pass through verbatim.
	if run.LastErr != nil && run.LastErr.Scope == ScopeRequest {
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
		status := run.LastErr.StatusCode
		if status < 400 || status >= 500 {
			status = http.StatusBadRequest
		}
		code := firstNonEmpty(strings.TrimSpace(run.LastErr.UpstreamCode), defaultV0ErrorCodeForStatus(status))
		msg := firstNonEmpty(trimErr(run.LastErr.Message), http.StatusText(status))
		return v0ErrorResponse(reqID, status, code, msg)
	}

	// 3. Explicit gateway-owned errors (e.g. 504 upstream_timeout,
	// storage_unavailable, not_implemented). CAPTCHA failures happen before
	// upstream submission (never charged) and converge to 503 pool_unavailable.
	if run.LastErr != nil && run.LastErr.UpstreamCode == "upstream_timeout" {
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
		return v0ErrorResponse(reqID, http.StatusGatewayTimeout, "upstream_timeout", firstNonEmpty(trimErr(run.LastErr.Message), "Upstream Suno request timed out"))
	}
	if run.LastErr != nil && run.LastErr.Scope == ScopeGateway && gatewayErrorCodes[run.LastErr.UpstreamCode] {
		if run.LastErr.UpstreamCode == "captcha_required" || run.LastErr.UpstreamCode == "captcha_solve_failed" {
			return v0ErrorResponse(reqID, http.StatusServiceUnavailable, SunoCodePoolUnavailable, "No eligible upstream Suno account available")
		}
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
		status := run.LastErr.StatusCode
		if status < 400 || status > 599 {
			status = http.StatusServiceUnavailable
		}
		return v0ErrorResponse(reqID, status, run.LastErr.UpstreamCode, firstNonEmpty(trimErr(run.LastErr.Message), http.StatusText(status)))
	}

	// 4. Gateway-bound resource limits.
	if run.LastErr != nil && run.LastErr.UpstreamCode == voiceSlotsFullCode {
		return v0ErrorResponse(reqID, http.StatusConflict, voiceSlotsFullCode, "No upstream account has a free voice slot available")
	}

	// 5. All remaining exhausted failures are confirmed uncharged pool/account/
	// upstream/transport faults (401, 402, 429, 403 plan/model, 5xx, WAF,
	// network/proxy/token refresh) and are safe for provider failover.
	return v0ErrorResponse(reqID, http.StatusServiceUnavailable, SunoCodePoolUnavailable, "No eligible upstream Suno account available")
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
	resp, _, fe := uc.executeAttempt(ctx, drv, acc, SunoGatewayRequest{
		Method: http.MethodGet,
		Path:   "/v0/audio/" + url.PathEscape(clipID),
	})
	latencyMs := uc.now().Sub(started).Milliseconds()
	if fe != nil || resp == nil {
		errMsg := ""
		if fe != nil {
			errMsg = fe.Message
		}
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
// it returns a classified *SunoFailoverError describing who owns the fault and
// what the retry engine should do next.
func (uc *SunoGatewayUsecase) executeAttempt(
	ctx context.Context,
	drv SunoDriver,
	acc *SunoAccount,
	req SunoGatewayRequest,
) (*SunoUpstreamResponse, int, *SunoFailoverError) {
	var resolvedModel string
	if req.Route != nil {
		resolvedModel, _ = ResolveAccountModel(acc, req.Route.Model, req.Route.RequiredModel)
	}
	// Non-wild model MIDI compatibility flattening & native -wild owner check:
	// Suno's native user_uploaded_midi_id only takes effect on -wild models
	// (v6-wild / v6.1-wild) and only on the account that uploaded the MIDI.
	// Decide from the final resolved model so account-level model_mapping and
	// voice+MIDI combinations can never send a native -wild MIDI request to a
	// non-owning account.
	if req.Method == http.MethodPost && req.Path == "/v0/audio" && req.Route != nil && req.Route.Operation == "generate" {
		if midiID := extractMIDIUploadID(req.Body); midiID != "" {
			effectiveMV := firstNonEmpty(resolvedModel, req.Route.RequiredModel)
			if shouldFlattenMIDIToCover(midiID, req.Route.Model, effectiveMV) {
				return uc.executeMIDICoverAttempt(ctx, drv, acc, req, midiID)
			}
			if fe := uc.verifyNativeMIDIOwner(ctx, acc, midiID); fe != nil {
				return nil, fe.StatusCode, fe
			}
		}
	}

	token, refreshedAcc, err := uc.tokens.AccessToken(ctx, acc.ID)
	if err != nil {
		return nil, 0, classifyTokenFailure(err)
	}
	if refreshedAcc != nil {
		acc = refreshedAcc
	}
	var proxyChain ProxyChain
	if acc.ProxyID != nil && uc.proxies != nil {
		proxyChain, err = uc.proxies.ResolveProxyChain(ctx, acc.ProxyID)
		if err != nil {
			return nil, 0, classifyTokenFailure(err)
		}
	}

	upReq := SunoUpstreamRequest{
		Method:          req.Method,
		Path:            req.Path,
		RawQuery:        req.RawQuery,
		ContentType:     req.ContentType,
		Body:            req.Body,
		ProxyChain:      proxyChain,
		AccessToken:     token,
		Account:         acc,
		ResolvedModel:   resolvedModel,
		PersonaID:       req.VoicePersonas[acc.ID],
		UploadObjectKey: req.UploadObjectKey,
		UploadTitle:     req.UploadTitle,
		FreshToken:      freshTokenFor(uc.tokens, acc.ID),
	}

	if req.Route == nil || !req.Route.FreeCredits {
		if !beginAttemptSubmissionFence(ctx) {
			return nil, 0, nil
		}
	}

	resp, err := drv.Forward(ctx, upReq)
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
		return resp, resp.StatusCode, nil
	}
	fe := classifyUpstreamFailure(resp.StatusCode, resp.Body)
	fe.Response = resp
	fe.RetryAfter = resp.RetryAfter
	uc.reconcileVoicePersonaFailure(ctx, acc, req, upReq.PersonaID, resp.StatusCode, fe)
	return resp, resp.StatusCode, fe
}

// reconcileVoicePersonaFailure turns a missing upstream persona during voice
// generation into a non-penalizing capability failover and marks the stale
// copy persona_missing so the voice heals itself across accounts:
//   - Paid accounts answer 404 ("We couldn't find that persona." /
//     "vox_persona not found", live-verified 2026-12-03).
//   - Free accounts answer 403 ("This feature isn't available on your current
//     plan.", live-verified 2026-12-03); we verify via 0-credit GetVoicePersona
//     so a missing persona never permanently blocks generate on the account.
func (uc *SunoGatewayUsecase) reconcileVoicePersonaFailure(
	ctx context.Context,
	acc *SunoAccount,
	req SunoGatewayRequest,
	personaID string,
	status int,
	fe *SunoFailoverError,
) {
	if uc.voices == nil || personaID == "" || req.Route == nil || req.Route.AffinityType != SunoResourceVoice || fe == nil {
		return
	}
	markMissingAndFailover := func() {
		uc.voices.MarkCopyPersonaMissing(ctx, req.Route.AffinityID, acc.ID, personaID)
		fe.Scope = ScopeAccountCapability
		fe.Action = ActionFailover
		fe.Effect = EffectNone
		fe.UpstreamCode = SunoCodePersonaMissing
		fe.ErrType = UsageErrNoAccount
		fe.RetryableLater = true
	}
	switch {
	case status == http.StatusNotFound && isPersonaNotFoundMessage(fe.Message):
		markMissingAndFailover()
	case status == http.StatusForbidden && strings.Contains(strings.ToLower(fe.Message), planLacksFeature):
		present, definite := uc.voices.VerifyPersonaPresent(ctx, acc, personaID)
		switch {
		case !present && definite:
			markMissingAndFailover()
		case !definite:
			// Verification was inconclusive; fail over without blocking the
			// operation on this account.
			fe.Effect = EffectNone
			fe.RetryableLater = true
		}
	}
}

// recordSuccess notes that the account worked, which also forgets the
// tokens Studio refused before: the strikes are consecutive ones.
func (uc *SunoGatewayUsecase) recordSuccess(ctx context.Context, accID uuid.UUID) {
	_ = uc.accounts.RecordCallResult(ctx, accID, true, uc.now())
	_ = uc.state.ClearAuthFailure(ctx, accID)
}

func (uc *SunoGatewayUsecase) markError(ctx context.Context, accID uuid.UUID, message string) {
	if applied, err := uc.accounts.MarkError(ctx, accID, trimErr(message)); err != nil {
		log.Warn("suno account could not be set to error", "account_id", accID, "err", err)
	} else if applied {
		log.Warn("suno account set to error", "account_id", accID, "message", trimErr(message))
	}
}

// coolOutOfCredits calibrates one account's billing on demand after upstream
// reported insufficient credits (402). Paid monthly accounts with 0 credits
// cool straight to next_billing_at; free/yearly/past-due accounts or accounts
// that still have positive credits (not enough for the requested operation) or
// failed calibration fall back to CooldownOutOfCredits.
func (uc *SunoGatewayUsecase) coolOutOfCredits(ctx context.Context, accID uuid.UUID, fallback time.Duration) {
	if refresher, ok := uc.tokens.(SunoBillingRefresher); ok {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sunoBillingRefreshTimeout)
		defer cancel()
		refreshed, err := refresher.RefreshAccountBilling(rctx, accID)
		if err == nil && refreshed != nil && refreshed.Billing != nil &&
			(refreshed.Billing.Credits <= 0 || refreshed.Billing.IsPastDue) {
			if refreshed.CooldownUntil == nil || !refreshed.CooldownUntil.After(uc.now()) {
				until, reason := outOfCreditsCooldownUntil(uc.now(), refreshed.Billing, fallback)
				_ = uc.accounts.SetCooldown(rctx, accID, until, reason)
			}
			return
		}
		if err != nil {
			log.Warn("suno out_of_credits billing calibration failed; using fallback cooldown", "account_id", accID, "err", err)
		}
	}
	_ = uc.accounts.SetCooldown(ctx, accID, uc.now().Add(fallback), cooldownOutOfCredits)
}

// triggerPlanBillingHeal asynchronously refreshes billing (throttled per
// account in Redis) when an account currently recorded as paid hits 403
// planLacksFeature, so expired subscriptions downgrade to "free" promptly.
func (uc *SunoGatewayUsecase) triggerPlanBillingHeal(ctx context.Context, acc *SunoAccount) {
	if acc == nil || !isPaidTier(acc.Tier) {
		return
	}
	refresher, ok := uc.tokens.(SunoBillingRefresher)
	if !ok || refresher == nil {
		return
	}
	if uc.state != nil {
		acquired, err := uc.state.TryAcquireBillingHealThrottle(ctx, acc.ID, sunoPlanHealThrottleTTL)
		if err != nil || !acquired {
			return
		}
	}
	accID := acc.ID
	go func() {
		rctx, cancel := context.WithTimeout(context.Background(), sunoBillingRefreshTimeout)
		defer cancel()
		if _, err := refresher.RefreshAccountBilling(rctx, accID); err != nil {
			log.Warn("suno plan-mismatch async billing refresh failed", "account_id", accID, "err", err)
		}
	}()
}

// selectCandidates returns the accounts that may take a request now, best
// first. An account is left out when it is cooling down, when its plan does
// not offer the operation or the model the route is made with. Credit cache
// is intentionally NOT consulted here: accounts are scheduled optimistically
// and cooled/failed over on an actual upstream 402 response.
func (uc *SunoGatewayUsecase) selectCandidates(ctx context.Context, all []*SunoAccount, groupID *uuid.UUID, route SunoGatewayRoute, now time.Time) []*SunoAccount {
	cap := route.Capability
	requiredFeatures := route.RequiredFeatures()
	requiresPaid := route.NeedsPaidPlan()
	grp := loadGroup(ctx, uc.groups, groupID)

	// Pre-filter purely in memory before making any Redis calls so inactive,
	// cooling, wrong-group, wrong-tier, model-lacking, or driver-incompatible
	// accounts do not incur N+1 Redis lookups.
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
		if !accountMatchesPlanAndGroup(a, grp, requiresPaid) {
			continue
		}
		if a.CooldownUntil != nil && a.CooldownUntil.After(now) {
			// Credit-only cooldowns (out_of_credits / past_due) only block
			// credit-consuming operations; zero-credit routes (lyrics, style
			// upsampling, uploads, full-song, external playback decrypt) can
			// still use the account while it is otherwise healthy.
			if !route.FreeCredits || !isCreditsOnlyCooldown(a) {
				continue
			}
		}
		drv := uc.drivers[a.AuthType]
		if drv == nil || !drv.Supports(cap) {
			continue
		}
		if _, allowed := ResolveAccountModel(a, route.Model, route.RequiredModel); !allowed {
			continue
		}
		pre = append(pre, a)
	}
	if len(pre) == 0 {
		return nil
	}

	eligible := make([]*SunoAccount, 0, len(pre))
	for _, a := range pre {
		if ops, err := uc.state.UnsupportedOperations(ctx, a.ID); err == nil && hasAnyUnsupportedFeature(ops, requiredFeatures) {
			continue
		}
		actualMV, _ := ResolveAccountModel(a, route.Model, route.RequiredModel)
		if modelBlockedAtRuntime(ctx, uc.state, a.ID, actualMV) {
			continue
		}
		eligible = append(eligible, a)
	}
	return orderAccountsByGroup(ctx, uc.groups, groupID, eligible)
}

func hasAnyUnsupportedFeature(blocked, required []string) bool {
	if len(blocked) == 0 || len(required) == 0 {
		return false
	}
	for _, feat := range required {
		if slices.Contains(blocked, feat) {
			return true
		}
	}
	return false
}

// orderAccountsByGroup orders already-eligible accounts according to the
// group's dispatch policy (balanced by weight, or priority tiers with
// weighted shuffle within each tier). Shared by gateway scheduling and voice
// candidate selection.
func orderAccountsByGroup(ctx context.Context, groups SunoGroupRepo, groupID *uuid.UUID, eligible []*SunoAccount) []*SunoAccount {
	if len(eligible) <= 1 {
		return eligible
	}

	dispatch, order := groupDispatchPolicy(ctx, groups, groupID)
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
	if uc.resources == nil {
		return nil, nil
	}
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
	return (route.TracksAsyncClip || route.TracksAsyncMIDI) && uc.pipeline.CanSubmitAsync()
}

// groupDispatchPolicy reads the dispatch policy of the key's group. A key with
// no group, a group set to inherit, or one that cannot be read is dispatched by
// priority, higher first: the gateway's own policy.
func groupDispatchPolicy(ctx context.Context, groups SunoGroupRepo, groupID *uuid.UUID) (dispatch, order string) {
	dispatch, order = SunoGroupDispatchPriority, SunoGroupPriorityHigh
	if groups == nil || groupID == nil {
		return dispatch, order
	}
	g, err := groups.Get(ctx, *groupID)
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
	unknownV0 := reqV0 != "" && !isKnownModelOrStudioMV(reqV0)
	for _, m := range allowed {
		entry := strings.ToLower(strings.TrimSpace(m))
		if entry == "" {
			continue
		}
		if reqV0 != "" && entry == reqV0 {
			return true
		}
		if unknownV0 {
			// Unknown custom model names must be explicitly listed in the
			// group's allowlist; never admit them via StudioModelFor's v6
			// fallback only to route them to a different MV on the account.
			continue
		}
		if entry == reqStudio {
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
	case "v6", "v6.1", "v6.1-wild", "v6-mini", "v6-wild":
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
func (uc *SunoGatewayUsecase) ownerState(ctx context.Context, acc *SunoAccount, groupID *uuid.UUID, route SunoGatewayRoute) (usable bool, permanent string) {
	if groupID != nil && (acc.GroupID == nil || *acc.GroupID != *groupID) {
		return false, "The resource belongs to an upstream account outside this API key's group"
	}
	grp := loadGroup(ctx, uc.groups, groupID)
	if grp != nil && len(grp.AllowedTiers) > 0 && !groupAllowsTier(grp.AllowedTiers, acc.Tier) {
		return false, "The owning upstream account's plan tier is not allowed by this API key's group"
	}
	if route.NeedsPaidPlan() && !isPaidTier(acc.Tier) {
		return false, "The owning upstream account does not have a paid plan for this operation"
	}
	if drv := uc.drivers[acc.AuthType]; drv == nil || !drv.Supports(route.Capability) {
		return false, "No upstream driver supports this operation"
	}
	actualMV, allowed := ResolveAccountModel(acc, route.Model, route.RequiredModel)
	if !allowed {
		return false, "The owning upstream account does not have access to model " + route.RequiredModel
	}
	if uc.state != nil {
		if ops, err := uc.state.UnsupportedOperations(ctx, acc.ID); err == nil && hasAnyUnsupportedFeature(ops, route.RequiredFeatures()) {
			return false, ""
		}
	}
	if modelBlockedAtRuntime(ctx, uc.state, acc.ID, actualMV) {
		return false, ""
	}
	if acc.Status != SunoAccountStatusActive {
		return false, ""
	}
	// Paid operations respect active rate-limit cooldowns even on required
	// owners so a burst of stems/MIDI/extend calls cannot keep hammering a 429
	// account; out-of-credits cooldowns still allow required-owner attempts
	// (e.g. operations whose upstream cost differs from song credits).
	if !route.FreeCredits && acc.CooldownUntil != nil && acc.CooldownUntil.After(uc.now()) && acc.CooldownReason == cooldownRateLimited {
		return false, ""
	}
	return true, ""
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
		cut := 512
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		s = s[:cut]
	}
	return strings.ToValidUTF8(s, "")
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
	out, err := uc.pipeline.BuildClientTaskResponse(ctx, task, clips)
	if err != nil {
		log.Error("suno gateway build task response failed", "request_id", reqID, "task_id", taskID, "err", err)
		return v0ErrorResponse(reqID, http.StatusServiceUnavailable, "storage_unavailable", "Failed to load task artifact")
	}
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

func (uc *SunoGatewayUsecase) tryLocalClipRead(ctx context.Context, reqID string, route SunoGatewayRoute) *SunoGatewayResponse {
	clip, err := uc.pipeline.GetClip(ctx, route.AffinityID)
	if errors.Is(err, ErrSunoClipNotFound) || (err == nil && clip == nil) {
		return nil
	}
	if err != nil {
		log.Error("suno gateway local clip lookup failed", "request_id", reqID, "clip_id", route.AffinityID, "err", err)
		return v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Internal server error")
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
	seenClips := make(map[string]struct{})
	parseClipObj := func(obj map[string]any) {
		id, _ := obj["id"].(string)
		if id == "" {
			id, _ = obj["clip_id"].(string)
		}
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		addRes(SunoResourceClip, id)
		if _, dup := seenClips[id]; dup {
			return
		}
		seenClips[id] = struct{}{}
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
		if arr, ok := v["clips"].([]any); ok {
			for _, elem := range arr {
				if obj, ok := elem.(map[string]any); ok {
					parseClipObj(obj)
				}
			}
		}
		if arr, ok := v["clip_ids"].([]any); ok {
			for _, elem := range arr {
				if id, ok := elem.(string); ok && strings.TrimSpace(id) != "" {
					trimmedID := strings.TrimSpace(id)
					addRes(SunoResourceClip, trimmedID)
					if _, dup := seenClips[trimmedID]; dup {
						continue
					}
					seenClips[trimmedID] = struct{}{}
					clips = append(clips, SunoUsageClip{
						ID:     trimmedID,
						Status: "streaming",
					})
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
			for _, field := range []string{"id", "clip_id", "midi_upload_id", "stem_group_id", "voice_id"} {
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
