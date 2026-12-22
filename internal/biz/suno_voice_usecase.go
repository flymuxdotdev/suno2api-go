package biz

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-kratos/kratos/v3/log"
	"github.com/google/uuid"
)

// SunoVoiceUsecase keeps the records the voice enrolment flow needs and
// rebuilds voices on other accounts once theirs can no longer be used.
//
// It does not handle HTTP itself. The gateway's Handle calls into it at two
// points of each enrolment request: PrepareVoiceStep, before the request
// reaches an upstream account, and CompleteVoiceStep, after Suno has
// answered. The /v0/voices list and the verification list are answered from
// the gateway's own records and never reach Suno.
//
// The enrolment records say which account each of their IDs counts on, so
// the gateway routes the enrolment steps by them, not by the resource table
// the other /v0/ resources use.
type SunoVoiceUsecase struct {
	voices         SunoVoiceRepo
	enrolments     SunoVoiceEnrolmentRepo
	tasks          SunoTaskRepo
	keys           SunoAPIKeyRepo
	accounts       SunoAccountRepo
	state          SunoAccountStateRepo
	tokens         SunoTokenProvider
	proxies        SunoProxyResolver
	store          ObjectStore
	drivers        map[string]SunoDriver
	cloner         VoiceCloner
	audio          AudioConverter
	queue          SunoVoiceQueue
	logs           SunoUsageLogRepo
	groups         SunoGroupRepo
	resources      SunoResourceRepo
	clips          SunoClipRepo
	migrator       SunoClipMigrator
	files          *SunoFileUsecase
	fileWaitWindow time.Duration
	tuning         SunoTuning
	tuningSource   SunoTuningSource
	now            func() time.Time
}

// UseClipMigrator wires cross-account clip migration (shadow cache + Upload ->
// Cover) for POST /v0/voices/from-audio when a clip's owner is unavailable.
func (uc *SunoVoiceUsecase) UseClipMigrator(m SunoClipMigrator) {
	uc.migrator = m
}

// NewSunoVoiceUsecase constructs the voice usecase. cloner may be nil, which
// leaves enrolment working but disables rebuilds.
func NewSunoVoiceUsecase(
	voices SunoVoiceRepo,
	enrolments SunoVoiceEnrolmentRepo,
	tasks SunoTaskRepo,
	keys SunoAPIKeyRepo,
	accounts SunoAccountRepo,
	state SunoAccountStateRepo,
	tokens SunoTokenProvider,
	proxies SunoProxyResolver,
	store ObjectStore,
	drivers []SunoDriver,
	cloner VoiceCloner,
	audio AudioConverter,
	queue SunoVoiceQueue,
	logs SunoUsageLogRepo,
) *SunoVoiceUsecase {
	dm := make(map[string]SunoDriver, len(drivers))
	for _, d := range drivers {
		if d != nil {
			dm[d.AuthType()] = d
		}
	}
	return &SunoVoiceUsecase{
		voices:     voices,
		enrolments: enrolments,
		tasks:      tasks,
		keys:       keys,
		accounts:   accounts,
		state:      state,
		tokens:     tokens,
		proxies:    proxies,
		store:      store,
		drivers:    dm,
		cloner:     cloner,
		audio:      audio,
		queue:      queue,
		logs:       logs,
		tuning:     DefaultSunoTuning(),
		now:        func() time.Time { return time.Now().UTC() },
	}
}

type dynamicVoiceCloner interface {
	Enabled(ctx context.Context) (bool, error)
}

// UseTuning applies operator-configured timeouts and retry intervals.
func (uc *SunoVoiceUsecase) UseTuning(t SunoTuning) {
	if tuned, ok := t.applied(); ok {
		uc.tuning = tuned
	}
}

// UseTuningSource attaches a live SunoTuningSource read on each operation.
func (uc *SunoVoiceUsecase) UseTuningSource(src SunoTuningSource) {
	uc.tuningSource = src
}

// UseClipSources equips the voice usecase with resource/clip lookup repos so
// POST /v0/voices/from-audio can locate the owning upstream account of a clip.
func (uc *SunoVoiceUsecase) UseClipSources(resources SunoResourceRepo, clips SunoClipRepo) {
	uc.resources = resources
	uc.clips = clips
}

// UseGroups lets voice candidate selection honour each group's dispatch policy
// (balanced vs priority_order and account weights), matching the main gateway.
func (uc *SunoVoiceUsecase) UseGroups(groups SunoGroupRepo) {
	uc.groups = groups
}

// UseFiles attaches the file usecase so POST /v0/voices can resolve file_id
// entries and asynchronously fetch file_url entries into ObjectStore.
func (uc *SunoVoiceUsecase) UseFiles(files *SunoFileUsecase) {
	uc.files = files
}

func (uc *SunoVoiceUsecase) currentTuning(ctx context.Context) SunoTuning {
	if uc.tuningSource != nil {
		return uc.tuningSource.Current(ctx)
	}
	return uc.tuning
}

// Enabled reports whether basic voice enrolment and local voice operations
// are available on this gateway. Cross-account automatic rebuilding is
// governed separately by Rebuildable.
func (uc *SunoVoiceUsecase) Enabled(_ context.Context) bool {
	return uc != nil && uc.audio != nil
}

func (uc *SunoVoiceUsecase) rebuildableState(ctx context.Context) (bool, error) {
	if uc == nil || uc.cloner == nil || uc.queue == nil {
		return false, nil
	}
	if dc, ok := uc.cloner.(dynamicVoiceCloner); ok {
		enabled, err := dc.Enabled(ctx)
		if err != nil {
			log.Warn("voice settings lookup failed; pausing automatic voice rebuilds", "err", err)
			return false, err
		}
		return enabled, nil
	}
	return true, nil
}

// Rebuildable reports whether voices can be rebuilt on another account.
func (uc *SunoVoiceUsecase) Rebuildable(ctx context.Context) bool {
	ok, _ := uc.rebuildableState(ctx)
	return ok
}

// --- Enrolment ---
//
// Voice enrolment is a 2-step flow anchored on Suno's short-lived verification
// phrase:
//
//   1. GET /v0/voices/phrase picks an eligible account with a free voice slot
//      and records phrase_id -> account_id.
//   2. POST /v0/voices queues a single background task on that account that
//      uploads both the source sample and verification reading in parallel,
//      runs Suno's speaker verification, archives the sample, and creates the
//      gateway voice.

// VoiceStepState is what CompleteVoiceStep has to know about a synchronous
// voice enrolment step (GET /v0/voices/phrase).
type VoiceStepState struct {
	language string
	// candidates is the ordered list of upstream accounts to try for this
	// step (preferring accounts that serve the default model); nil falls
	// back to the gateway's pool resolution.
	candidates []*SunoAccount
}

// PrepareVoiceStep validates a synchronous voice enrolment step (GET /v0/voices/phrase).
// Asynchronous voice creation goes through EnqueueVoiceCreate / EnqueueVoiceFromAudio.
func (uc *SunoVoiceUsecase) PrepareVoiceStep(ctx context.Context, key *SunoAPIKey, route *SunoGatewayRoute, _ *SunoGatewayRequest) (*VoiceStepState, error) {
	if route.VoiceStep == VoiceStepPhrase {
		return uc.preparePhrase(ctx, key, route)
	}
	return nil, nil
}

// hasRoomForVoice asks Suno whether the account can still hold a voice.
func (uc *SunoVoiceUsecase) hasRoomForVoice(ctx context.Context, acc *SunoAccount) (bool, error) {
	client := uc.voiceClient(acc)
	if client == nil {
		return false, nil
	}
	var list *SunoPersonaList
	err := uc.voiceCall(ctx, acc, func(in SunoUpstreamRequest) error {
		var cerr error
		list, cerr = client.ListVoicePersonas(ctx, in)
		return cerr
	})
	if err != nil {
		return false, err
	}
	return !list.SlotsFull(), nil
}

// phraseAccount settles the account of POST /v0/voices from its phrase_id:
// the upstream account that issued the phrase, enforcing group isolation when
// the client key is scoped.
func (uc *SunoVoiceUsecase) phraseAccount(ctx context.Context, phraseID string, groupID *uuid.UUID) (*SunoVoicePhraseRecord, *SunoAccount, error) {
	phrase, err := uc.enrolments.GetVoicePhrase(ctx, phraseID)
	if err != nil {
		return nil, nil, err
	}
	acc, err := uc.accounts.Get(ctx, phrase.AccountID)
	if err != nil && !errors.Is(err, ErrSunoAccountNotFound) {
		return nil, nil, err
	}
	if acc == nil || acc.Status != SunoAccountStatusActive || uc.voiceClient(acc) == nil {
		return nil, nil, ErrVoiceAccountUnavailable
	}
	if groupID != nil && (acc.GroupID == nil || *acc.GroupID != *groupID) {
		return nil, nil, ErrVoiceAccountUnavailable
	}
	return phrase, acc, nil
}

// preparePhrase validates the requested phrase language and orders eligible
// accounts (preferring those serving the default model before free accounts)
// so the gateway's failover loop skips full-slot accounts (409 voice_slots_full)
// and settles on the first account that issues a phrase.
func (uc *SunoVoiceUsecase) preparePhrase(ctx context.Context, key *SunoAPIKey, route *SunoGatewayRoute) (*VoiceStepState, error) {
	if uc.enrolments == nil || uc.accounts == nil {
		return nil, ErrVoiceUnavailable
	}
	language := voiceLanguage(route.VoiceLanguage)
	if language == "" && strings.TrimSpace(route.VoiceLanguage) != "" {
		return nil, ErrVoiceInvalidLanguage
	}
	var groupID *uuid.UUID
	if key != nil {
		groupID = key.GroupID
	}
	return &VoiceStepState{
		language:   firstNonEmpty(language, defaultVoiceLanguage),
		candidates: uc.selectVoiceCandidates(ctx, groupID, nil),
	}, nil
}

// VoiceStepErrorResponse turns an error of PrepareVoiceStep / EnqueueVoiceCreate
// into the /v0/ error shape.
func VoiceStepErrorResponse(reqID string, err error) *SunoGatewayResponse {
	var status int
	var code, msg string
	switch {
	case errors.Is(err, ErrVoiceSampleTooShort),
		errors.Is(err, ErrVoiceSampleTooLarge),
		errors.Is(err, ErrVoiceSampleUnreadable),
		errors.Is(err, ErrVoiceInvalidLanguage):
		status, code, msg = http.StatusBadRequest, "invalid_request", err.Error()
	case errors.Is(err, ErrVoicePhraseNotFound):
		status, code, msg = http.StatusNotFound, "not_found", "Verification phrase not found; fetch a new phrase from GET /v0/voices/phrase"
	case errors.Is(err, ErrVoicePhraseExpired):
		status, code, msg = http.StatusUnprocessableEntity, "phrase_expired", err.Error()
	case errors.Is(err, ErrVoiceSlotsFull):
		status, code = http.StatusConflict, "voice_slots_full"
		msg = "The upstream account that issued the phrase has no room for another voice. " +
			"Fetch a new phrase from GET /v0/voices/phrase and try again."
	case errors.Is(err, ErrVoiceAccountUnavailable):
		status, code, msg = http.StatusServiceUnavailable, SunoCodePoolUnavailable,
			"The upstream account that issued the verification phrase can no longer be used; fetch a new phrase from GET /v0/voices/phrase"
	case errors.Is(err, ErrVoiceUnavailable):
		status, code, msg = http.StatusServiceUnavailable, "voice_cloning_disabled", err.Error()
	default:
		return v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Internal server error")
	}
	return v0ErrorResponse(reqID, status, code, msg)
}

// --- Enrolment: after Suno has answered ---

// CompleteVoiceStep records what a synchronous enrolment step produced on
// accountID.
func (uc *SunoVoiceUsecase) CompleteVoiceStep(ctx context.Context, apiKeyID, accountID uuid.UUID, route SunoGatewayRoute, st *VoiceStepState, resp *SunoUpstreamResponse) (*SunoUpstreamResponse, error) {
	if st == nil || resp == nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp, nil
	}
	if route.VoiceStep == VoiceStepPhrase {
		return resp, uc.completePhrase(ctx, apiKeyID, accountID, st, resp)
	}
	return resp, nil
}

// completePhrase remembers which account issued the phrase: POST /v0/voices
// routes both recordings, verification, and persona creation to that account.
func (uc *SunoVoiceUsecase) completePhrase(ctx context.Context, apiKeyID, accountID uuid.UUID, st *VoiceStepState, resp *SunoUpstreamResponse) error {
	var body struct {
		PhraseID   string `json:"phrase_id"`
		PhraseText string `json:"phrase_text"`
	}
	if err := json.Unmarshal(resp.Body, &body); err != nil || strings.TrimSpace(body.PhraseID) == "" {
		return nil
	}
	return uc.enrolments.CreateVoicePhrase(ctx, &SunoVoicePhraseRecord{
		ID:         strings.TrimSpace(body.PhraseID),
		AccountID:  accountID,
		APIKeyID:   apiKeyID,
		Language:   st.language,
		PhraseText: body.PhraseText,
	})
}

// --- Single-resource reads answered by the gateway ---

// GetVoice answers GET /v0/voices/{id}.
func (uc *SunoVoiceUsecase) GetVoice(ctx context.Context, reqID, voiceID string) *SunoGatewayResponse {
	if uc == nil || uc.voices == nil {
		return v0ErrorResponse(reqID, http.StatusServiceUnavailable, "voice_cloning_disabled", "Voice cloning is disabled on this gateway")
	}
	id, err := uuid.Parse(strings.TrimSpace(voiceID))
	if err != nil {
		return v0ErrorResponse(reqID, http.StatusNotFound, "not_found", "Voice not found")
	}
	v, err := uc.voices.GetVoice(ctx, id)
	if errors.Is(err, ErrSunoVoiceNotFound) {
		return v0ErrorResponse(reqID, http.StatusNotFound, "not_found", "Voice not found")
	}
	if err != nil {
		return v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Internal server error")
	}
	source := strings.TrimSpace(v.Source)
	if source == "" {
		source = VoiceSourceRecording
	}
	payload := map[string]any{
		"id":          v.ID.String(),
		"name":        v.Name,
		"description": nullableString(v.Description),
		"source":      source,
		"status":      v.State,
		"language":    v.Language,
		"error":       nullableString(v.ErrorMessage),
	}
	if strings.TrimSpace(v.RootClipID) != "" {
		payload["root_clip_id"] = v.RootClipID
	}
	if strings.TrimSpace(v.ImageURL) != "" {
		payload["image_url"] = v.ImageURL
	}
	return v0JSONResponse(reqID, http.StatusOK, payload)
}

// tokenRefresher returns a callback that keeps an account's short-lived Clerk
// JWT fresh during long-running voice upload/verification polling loops.
func (uc *SunoVoiceUsecase) tokenRefresher(accID uuid.UUID) func(ctx context.Context, force bool) (string, error) {
	return func(ctx context.Context, force bool) (string, error) {
		if uc.tokens == nil {
			return "", ErrSunoTokenRefreshFailed
		}
		if force {
			tok, _, err := uc.tokens.ForceRefreshAccessToken(ctx, accID)
			return tok, err
		}
		tok, _, err := uc.tokens.AccessToken(ctx, accID)
		return tok, err
	}
}

// --- Upstream access ---

// voiceClient returns the account's driver when it can enrol voices.
func (uc *SunoVoiceUsecase) voiceClient(acc *SunoAccount) SunoVoiceClient {
	if acc == nil {
		return nil
	}
	drv := uc.drivers[acc.AuthType]
	if drv == nil || !drv.Supports(SunoCapVoiceEnroll) {
		return nil
	}
	client, _ := drv.(SunoVoiceClient)
	return client
}

// voiceCall runs fn against one account with a valid token, refreshing the
// token once when Suno rejects it.
func (uc *SunoVoiceUsecase) voiceCall(ctx context.Context, acc *SunoAccount, fn func(in SunoUpstreamRequest) error) error {
	in, err := uc.upstreamRequest(ctx, acc, false)
	if err != nil {
		return err
	}
	err = fn(in)
	if SunoUpstreamStatus(err) != http.StatusUnauthorized {
		return err
	}
	in, rerr := uc.upstreamRequest(ctx, acc, true)
	if rerr != nil {
		return rerr
	}
	return fn(in)
}

// upstreamRequest builds what a driver needs to call Suno for one account.
func (uc *SunoVoiceUsecase) upstreamRequest(ctx context.Context, acc *SunoAccount, forceRefresh bool) (SunoUpstreamRequest, error) {
	var (
		token string
		fresh *SunoAccount
		err   error
	)
	if forceRefresh {
		token, fresh, err = uc.tokens.ForceRefreshAccessToken(ctx, acc.ID)
	} else {
		token, fresh, err = uc.tokens.AccessToken(ctx, acc.ID)
	}
	if err != nil {
		return SunoUpstreamRequest{}, err
	}
	if fresh != nil {
		acc = fresh
	}
	var proxyChain ProxyChain
	if acc.ProxyID != nil && uc.proxies != nil {
		proxyChain, err = uc.proxies.ResolveProxyChain(ctx, acc.ProxyID)
		if err != nil {
			return SunoUpstreamRequest{}, err
		}
	}
	return SunoUpstreamRequest{AccessToken: token, ProxyChain: proxyChain, Account: acc}, nil
}

// --- Helpers ---

// VoiceSampleObjectKey is where a source recording's sample is kept.
func VoiceSampleObjectKey(recordingID string) string {
	return "voices/recordings/" + recordingID + "/sample.wav"
}

// normalizeVerificationStatus maps Suno's match status onto the gateway's.
func normalizeVerificationStatus(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "approved", "verified", "success":
		return VoiceVerificationApproved
	case "rejected":
		return VoiceVerificationRejected
	case "failed", "error":
		return VoiceVerificationError
	default:
		return VoiceVerificationPending
	}
}

func v0JSONResponse(reqID string, status int, payload any) *SunoGatewayResponse {
	body, err := json.Marshal(payload)
	if err != nil {
		return v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Internal server error")
	}
	return &SunoGatewayResponse{
		StatusCode:  status,
		ContentType: "application/json",
		Body:        body,
		RequestID:   reqID,
	}
}

func nullableString(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
