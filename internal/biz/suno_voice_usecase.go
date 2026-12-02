package biz

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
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
	voices       SunoVoiceRepo
	enrolments   SunoVoiceEnrolmentRepo
	tasks        SunoTaskRepo
	keys         SunoAPIKeyRepo
	accounts     SunoAccountRepo
	state        SunoAccountStateRepo
	tokens       SunoTokenProvider
	proxies      SunoProxyResolver
	store        ObjectStore
	drivers      map[string]SunoDriver
	cloner       VoiceCloner
	audio        AudioConverter
	queue        SunoVoiceQueue
	logs         SunoUsageLogRepo
	groups       SunoGroupRepo
	resources    SunoResourceRepo
	clips        SunoClipRepo
	tuning       SunoTuning
	tuningSource SunoTuningSource
	now          func() time.Time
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

func (uc *SunoVoiceUsecase) currentTuning(ctx context.Context) SunoTuning {
	if uc.tuningSource != nil {
		return uc.tuningSource.Current(ctx)
	}
	return uc.tuning
}

// Enabled reports whether voice enrolment is configured and enabled.
func (uc *SunoVoiceUsecase) Enabled(ctx context.Context) bool {
	if uc == nil || uc.audio == nil {
		return false
	}
	if dc, ok := uc.cloner.(dynamicVoiceCloner); ok {
		enabled, err := dc.Enabled(ctx)
		if err != nil {
			log.Warn("voice settings lookup failed", "err", err)
			return false
		}
		return enabled
	}
	return true
}

// Rebuildable reports whether voices can be rebuilt on another account.
func (uc *SunoVoiceUsecase) Rebuildable(ctx context.Context) bool {
	if uc == nil || uc.cloner == nil || uc.queue == nil {
		return false
	}
	if dc, ok := uc.cloner.(dynamicVoiceCloner); ok {
		enabled, err := dc.Enabled(ctx)
		if err != nil {
			log.Warn("voice settings lookup failed", "err", err)
			return false
		}
		return enabled
	}
	return true
}

// --- Enrolment ---
//
// The client may call the steps in any order: fetching the phrase before
// uploading anything is as valid as after. Suno's phrase only counts on the
// account that issued it, so behind one client key the whole enrolment has
// to stay on one account.
//
// Two things settle that account. A step that names a source recording
// (voice_recording_id, or the recording a persona is created from) goes to
// the account holding it, and fails when that account cannot take the step.
// Any other step follows the key's enrolment in progress, and starts a new
// one on whatever account has room when there is nothing left to follow.

// VoiceStepState is what CompleteVoiceStep has to know about a request that
// PrepareVoiceStep has prepared.
type VoiceStepState struct {
	// recordingID is the source voice_recording_id the step works with.
	recordingID string
	// verificationID is the verification a persona is created with.
	verificationID string
	// phraseID and phraseText complete a verification's record when Suno's
	// answer leaves them out.
	phraseID   string
	phraseText string
	language   string
	// account is the upstream account the step has to run on; nil leaves
	// the choice to the pool.
	account *SunoAccount
}

// PrepareVoiceStep works out which upstream account a synchronous voice
// enrolment step (phrase, verify, create) belongs to and readies the request
// for the driver. Recording uploads go through EnqueueRecording instead.
func (uc *SunoVoiceUsecase) PrepareVoiceStep(ctx context.Context, key *SunoAPIKey, route *SunoGatewayRoute, req *SunoGatewayRequest) (*VoiceStepState, error) {
	var groupID *uuid.UUID
	if key != nil {
		groupID = key.GroupID
	}
	switch route.VoiceStep {
	case VoiceStepPhrase:
		return uc.preparePhrase(ctx, groupID, route)
	case VoiceStepVerify:
		return uc.prepareVerify(ctx, groupID, req)
	case VoiceStepCreate:
		return uc.prepareCreate(ctx, groupID, req)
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

// recordingAccount settles the account of a step that names a source
// recording: the one holding it, enforcing group isolation when key is scoped.
func (uc *SunoVoiceUsecase) recordingAccount(ctx context.Context, recordingID string, groupID *uuid.UUID) (*SunoVoiceRecording, *SunoAccount, error) {
	rec, err := uc.enrolments.GetVoiceRecording(ctx, recordingID)
	if err != nil {
		return nil, nil, err
	}
	if rec.Kind != VoiceRecordingSource {
		return nil, nil, ErrVoiceNotSourceRecording
	}
	acc, err := uc.accounts.Get(ctx, rec.AccountID)
	if err != nil && !errors.Is(err, ErrSunoAccountNotFound) {
		return nil, nil, err
	}
	if acc == nil || acc.Status != SunoAccountStatusActive || uc.voiceClient(acc) == nil {
		return nil, nil, ErrVoiceAccountUnavailable
	}
	if groupID != nil && (acc.GroupID == nil || *acc.GroupID != *groupID) {
		return nil, nil, ErrVoiceAccountUnavailable
	}
	return rec, acc, nil
}

// preparePhrase sends the phrase to the account holding the required source
// recording: Suno only honours a phrase on the account that issued it, and
// explicit routing avoids cross-user collisions when callers share an API key.
func (uc *SunoVoiceUsecase) preparePhrase(ctx context.Context, groupID *uuid.UUID, route *SunoGatewayRoute) (*VoiceStepState, error) {
	language := voiceLanguage(route.VoiceLanguage)
	if language == "" && strings.TrimSpace(route.VoiceLanguage) != "" {
		return nil, ErrVoiceInvalidLanguage
	}
	recordingID := strings.TrimSpace(route.VoiceSourceRecordingID)
	if recordingID == "" {
		return nil, ErrVoiceRecordingIDRequired
	}
	_, acc, err := uc.recordingAccount(ctx, recordingID, groupID)
	if err != nil {
		return nil, err
	}
	if room, rerr := uc.hasRoomForVoice(ctx, acc); rerr == nil && !room {
		return nil, ErrVoiceSlotsFull
	}
	return &VoiceStepState{
		language:    firstNonEmpty(language, defaultVoiceLanguage),
		recordingID: recordingID,
		account:     acc,
	}, nil
}

// prepareVerify routes the speaker match to the source recording's account
// and refuses a phrase another account issued: Suno would only answer that
// the phrase expired.
func (uc *SunoVoiceUsecase) prepareVerify(ctx context.Context, groupID *uuid.UUID, req *SunoGatewayRequest) (*VoiceStepState, error) {
	var body struct {
		VoiceRecordingID        string `json:"voice_recording_id"`
		VerificationRecordingID string `json:"verification_recording_id"`
		PhraseID                string `json:"phrase_id"`
	}
	if err := json.Unmarshal(req.Body, &body); err != nil {
		return nil, ErrVoiceRecordingNotFound
	}
	recordingID := strings.TrimSpace(body.VoiceRecordingID)
	if recordingID == "" {
		return nil, ErrVoiceRecordingNotFound
	}
	recording, acc, err := uc.recordingAccount(ctx, recordingID, groupID)
	if err != nil {
		return nil, err
	}

	state := &VoiceStepState{recordingID: recording.ID, account: acc}
	if phraseID := strings.TrimSpace(body.PhraseID); phraseID != "" {
		state.phraseID = phraseID
		phrase, perr := uc.enrolments.GetVoicePhrase(ctx, phraseID)
		switch {
		case perr == nil && phrase.AccountID != recording.AccountID:
			return nil, ErrVoicePhraseMismatch
		case perr == nil:
			state.phraseText = phrase.PhraseText
		case !errors.Is(perr, ErrVoicePhraseNotFound):
			return nil, perr
		}
	}
	return state, nil
}

// prepareCreate routes the persona to the source recording's account and
// completes the request from the gateway's record of that recording.
func (uc *SunoVoiceUsecase) prepareCreate(ctx context.Context, groupID *uuid.UUID, req *SunoGatewayRequest) (*VoiceStepState, error) {
	var body map[string]any
	if err := json.Unmarshal(req.Body, &body); err != nil {
		return nil, ErrVoiceRecordingNotFound
	}
	recordingID := jsonString(body["voice_recording_id"])
	if recordingID == "" {
		return nil, ErrVoiceRecordingNotFound
	}
	rec, acc, err := uc.recordingAccount(ctx, recordingID, groupID)
	if err != nil {
		return nil, err
	}

	// Gateway-managed voices are never published publicly on suno.com.
	body["is_public"] = false
	// Always bind the persona to the gateway's processed clip for this source
	// recording so a caller cannot substitute an arbitrary clip ID.
	if rec.ProcessedClipID != "" {
		body["vox_audio_id"] = rec.ProcessedClipID
	}
	if jsonNumber(body["vocal_end_s"]) <= 0 {
		body["vocal_start_s"] = rec.VocalStartS
		body["vocal_end_s"] = rec.VocalEndS
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req.Body = encoded

	verificationID := jsonString(body["verification_id"])
	if verificationID == "" {
		return nil, ErrVoiceVerificationNotFound
	}
	verification, verr := uc.enrolments.GetVoiceVerification(ctx, verificationID)
	if verr != nil {
		return nil, verr
	}
	if verification.VoiceRecordingID != rec.ID || verification.AccountID != rec.AccountID {
		return nil, ErrVoiceVerificationNotFound
	}
	// A voice speaks the language its phrase was fetched in, and a rebuild
	// asks for its phrase in that language again: the gateway's record of
	// the phrase decides, and the client's language only stands in when
	// there is none.
	language := voiceLanguage(jsonString(body["language"]))
	if verification.PhraseID != "" {
		if phrase, perr := uc.enrolments.GetVoicePhrase(ctx, verification.PhraseID); perr == nil {
			language = voiceLanguage(phrase.Language)
		}
	}
	if language == "" {
		if strings.TrimSpace(jsonString(body["language"])) != "" {
			return nil, ErrVoiceInvalidLanguage
		}
		language = defaultVoiceLanguage
	}
	return &VoiceStepState{
		recordingID:    rec.ID,
		verificationID: verificationID,
		language:       language,
		account:        acc,
	}, nil
}

// VoiceStepErrorResponse turns an error of PrepareVoiceStep into the /v0/
// error shape.
func VoiceStepErrorResponse(reqID string, err error) *SunoGatewayResponse {
	var status int
	var code, msg string
	switch {
	case errors.Is(err, ErrVoiceSampleTooShort),
		errors.Is(err, ErrVoiceSampleTooLarge),
		errors.Is(err, ErrVoiceSampleUnreadable),
		errors.Is(err, ErrVoiceNotSourceRecording),
		errors.Is(err, ErrVoiceRecordingIDRequired),
		errors.Is(err, ErrVoiceInvalidLanguage):
		status, code, msg = http.StatusBadRequest, "invalid_request", err.Error()
	case errors.Is(err, ErrVoiceRecordingNotFound):
		status, code, msg = http.StatusNotFound, "not_found", "Voice recording not found on this gateway"
	case errors.Is(err, ErrVoiceVerificationNotFound):
		status, code, msg = http.StatusNotFound, "not_found", "Voice verification not found on this gateway"
	case errors.Is(err, ErrVoicePhraseMismatch):
		status, code = http.StatusConflict, "phrase_account_mismatch"
		msg = "The verification phrase was issued for another upstream account than the source recording. " +
			"Fetch a new phrase with the source recording's voice_recording_id, read it and submit again."
	case errors.Is(err, ErrVoiceSlotsFull):
		status, code = http.StatusConflict, "voice_slots_full"
		msg = "The upstream account holding the source recording has no room for another voice. " +
			"Upload the source recording again and restart from GET /v0/voices/phrase."
	case errors.Is(err, ErrVoiceAccountUnavailable):
		status, code, msg = http.StatusServiceUnavailable, "account_unavailable",
			"The upstream account holding the source recording can no longer be used; upload the recording again"
	case errors.Is(err, ErrVoiceUnavailable):
		status, code, msg = http.StatusServiceUnavailable, "voice_cloning_disabled", err.Error()
	default:
		return v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Internal server error")
	}
	return v0ErrorResponse(reqID, status, code, msg)
}

// --- Enrolment: after Suno has answered ---
//
// Each step is recorded with one write once Suno has answered it. Nothing
// here may leave a step half recorded: the client is told the step failed
// after Suno has already done its part otherwise.

// CompleteVoiceStep records what an enrolment step produced on accountID
// and returns the upstream response to pass on, which may be resp with the
// ids replaced by the gateway's.
func (uc *SunoVoiceUsecase) CompleteVoiceStep(ctx context.Context, apiKeyID, accountID uuid.UUID, route SunoGatewayRoute, st *VoiceStepState, resp *SunoUpstreamResponse) (*SunoUpstreamResponse, error) {
	if st == nil || resp == nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp, nil
	}
	switch route.VoiceStep {
	case VoiceStepPhrase:
		return resp, uc.completePhrase(ctx, apiKeyID, accountID, st, resp)
	case VoiceStepVerify:
		return resp, uc.completeVerification(ctx, apiKeyID, accountID, st, resp)
	case VoiceStepCreate:
		return uc.completeCreate(ctx, apiKeyID, accountID, st, resp)
	}
	return resp, nil
}

// completePhrase remembers which account issued the phrase: it is the
// account the rest of this enrolment has to go to.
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

// completeVerification records the speaker match, so the client can follow
// it without Suno offering a list of its own.
func (uc *SunoVoiceUsecase) completeVerification(ctx context.Context, apiKeyID, accountID uuid.UUID, st *VoiceStepState, resp *SunoUpstreamResponse) error {
	var body struct {
		ID                      string `json:"id"`
		Status                  string `json:"status"`
		RejectionReason         string `json:"rejection_reason"`
		VoiceRecordingID        string `json:"voice_recording_id"`
		VerificationRecordingID string `json:"verification_recording_id"`
		VerificationPromptText  string `json:"verification_prompt_text"`
	}
	if err := json.Unmarshal(resp.Body, &body); err != nil || strings.TrimSpace(body.ID) == "" {
		return nil
	}
	if body.VoiceRecordingID == "" {
		body.VoiceRecordingID = st.recordingID
	}
	promptText := body.VerificationPromptText
	if promptText == "" {
		promptText = st.phraseText
	}
	return uc.enrolments.CreateVoiceVerification(ctx, &SunoVoiceVerification{
		ID:                      strings.TrimSpace(body.ID),
		AccountID:               accountID,
		APIKeyID:                apiKeyID,
		VoiceRecordingID:        strings.TrimSpace(body.VoiceRecordingID),
		VerificationRecordingID: strings.TrimSpace(body.VerificationRecordingID),
		PhraseID:                st.phraseID,
		PhraseText:              promptText,
		Status:                  normalizeVerificationStatus(body.Status),
		RejectionReason:         body.RejectionReason,
	})
}

// completeCreate gives the persona the gateway's own voice ID, which stays
// the same across accounts, and binds the voice to the account.
func (uc *SunoVoiceUsecase) completeCreate(ctx context.Context, apiKeyID, accountID uuid.UUID, st *VoiceStepState, resp *SunoUpstreamResponse) (*SunoUpstreamResponse, error) {
	var persona struct {
		ID          string `json:"id"`
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	if err := json.Unmarshal(resp.Body, &persona); err != nil || strings.TrimSpace(persona.ID) == "" {
		return nil, fmt.Errorf("persona response is incomplete")
	}
	voiceID := uuid.New()
	voice := &SunoVoice{
		ID:                voiceID,
		APIKeyID:          apiKeyID,
		SourceRecordingID: st.recordingID,
		Name:              persona.Name,
		Description:       persona.Description,
		Language:          st.language,
		State:             VoiceStateReady,
	}
	instance := &SunoVoiceInstance{
		ID:                uuid.New(),
		VoiceID:           voiceID,
		AccountID:         accountID,
		NativePersonaID:   strings.TrimSpace(persona.ID),
		SourceRecordingID: st.recordingID,
		Status:            VoiceInstanceReady,
		Generation:        1,
	}
	// With this the enrolment is over: its recording and verification
	// belong to the voice, and its phrase no longer pins the key's next one.
	// Detach from client cancellation because Suno has already created the persona.
	ectx, ecancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer ecancel()
	if err := uc.voices.EnrolVoice(ectx, voice, instance, st.verificationID); err != nil {
		return nil, err
	}

	body, err := json.Marshal(map[string]any{
		"id":          voiceID.String(),
		"name":        persona.Name,
		"description": nullableString(persona.Description),
		"source":      voiceItemSource,
		"status":      VoiceStateReady,
		"language":    st.language,
		"error":       nil,
	})
	if err != nil {
		return nil, err
	}
	return &SunoUpstreamResponse{
		StatusCode:  resp.StatusCode,
		ContentType: "application/json",
		Body:        body,
	}, nil
}

// --- Single-resource reads answered by the gateway ---

// GetVoice answers GET /v0/voices/{id}.
func (uc *SunoVoiceUsecase) GetVoice(ctx context.Context, reqID, voiceID string) *SunoGatewayResponse {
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

// GetVerification answers GET /v0/voices/verifications/{id}. If the match has
// not reached a terminal status yet, the gateway asks Suno on the owning
// account and persists any update.
func (uc *SunoVoiceUsecase) GetVerification(ctx context.Context, reqID, verificationID string) *SunoGatewayResponse {
	id := strings.TrimSpace(verificationID)
	if id == "" {
		return v0ErrorResponse(reqID, http.StatusNotFound, "not_found", "Voice verification not found")
	}
	v, err := uc.enrolments.GetVoiceVerification(ctx, id)
	if errors.Is(err, ErrVoiceVerificationNotFound) {
		return v0ErrorResponse(reqID, http.StatusNotFound, "not_found", "Voice verification not found")
	}
	if err != nil {
		return v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Internal server error")
	}
	if v.Status == VoiceVerificationPending {
		if result, rerr := uc.fetchVerification(ctx, v.AccountID, v.ID); rerr == nil {
			status, reason := normalizeVerificationStatus(result.Status), result.RejectionReason
			if status != v.Status || reason != v.RejectionReason {
				if uerr := uc.enrolments.RefreshVoiceVerification(ctx, v.ID, status, reason); uerr == nil {
					v.Status, v.RejectionReason = status, reason
				}
			}
		}
	}
	item := map[string]any{
		"id":                        v.ID,
		"status":                    v.Status,
		"voice_recording_id":        v.VoiceRecordingID,
		"verification_recording_id": v.VerificationRecordingID,
		"verification_prompt_text":  v.PhraseText,
	}
	if v.RejectionReason != "" {
		item["rejection_reason"] = v.RejectionReason
	}
	return v0JSONResponse(reqID, http.StatusOK, item)
}

// fetchVerification asks the account that ran a match for its result.
func (uc *SunoVoiceUsecase) fetchVerification(ctx context.Context, accountID uuid.UUID, verificationID string) (*SunoVoiceVerificationResult, error) {
	acc, err := uc.accounts.Get(ctx, accountID)
	if err != nil {
		return nil, err
	}
	client := uc.voiceClient(acc)
	if client == nil {
		return nil, ErrVoiceDriverUnsupported
	}
	var out *SunoVoiceVerificationResult
	err = uc.voiceCall(ctx, acc, func(in SunoUpstreamRequest) error {
		var cerr error
		out, cerr = client.GetVoiceVerification(ctx, in, verificationID)
		return cerr
	})
	return out, err
}

// --- Generation ---

// voiceReasonCoolingDown is why a voice cannot be used while its account
// cools down: nothing is rebuilt, the generation waits.
const voiceReasonCoolingDown = "account_cooling_down"

// voiceReasonModelUnsupported is why a voice cannot sing with the model a
// generation asks for on its account: the voice moves to an account that
// serves the model, and its instance stays for the models its account serves.
const voiceReasonModelUnsupported = "model_unsupported"

// VoiceResolution is the outcome of resolving a voice_id for a generation.
type VoiceResolution struct {
	Instance *SunoVoiceInstance
	Account  *SunoAccount
	// Waiting means a rebuild has been queued and the generation has to be
	// tried again later.
	Waiting bool
	// Reason explains Waiting when no rebuild is possible.
	Reason string
}

// ResolveVoice finds the account and persona a generation with voice_id
// uses. When the voice's account has permanently failed (disabled, error,
// deleted) or exhausted credits, it marks the instance unavailable and starts
// a rebuild. When the account does not serve the model asked for, it starts a
// rebuild on an account that does, if the pool has one. Transient cooldowns,
// group mismatches, and model mismatches leave the healthy ready instance
// intact.
func (uc *SunoVoiceUsecase) ResolveVoice(ctx context.Context, groupID *uuid.UUID, voiceID string, requiredModel ...string) (*VoiceResolution, error) {
	id, err := uuid.Parse(strings.TrimSpace(voiceID))
	if err != nil {
		return nil, ErrSunoVoiceNotFound
	}
	voice, err := uc.voices.GetVoice(ctx, id)
	if err != nil {
		return nil, err
	}
	if voice.State == VoiceStateError {
		return nil, &VoiceFailedError{Message: voice.ErrorMessage}
	}

	instance, err := uc.voices.ReadyVoiceInstance(ctx, voice.ID)
	if err != nil {
		return nil, err
	}
	reason := "no_instance"
	if instance != nil {
		acc, aerr := uc.accounts.Get(ctx, instance.AccountID)
		if aerr == nil {
			ok, why := uc.accountUsable(ctx, acc, groupID, requiredModel...)
			if ok {
				return &VoiceResolution{Instance: instance, Account: acc}, nil
			}
			reason = why
		} else if !errors.Is(aerr, ErrSunoAccountNotFound) {
			return nil, aerr
		} else {
			reason = "account_unavailable"
		}
		// Never destroy a healthy ready instance for transient cooldowns or
		// caller-specific constraints (group or model mismatch).
		switch reason {
		case voiceReasonCoolingDown:
			return &VoiceResolution{Waiting: true, Reason: reason}, nil
		case "group_mismatch":
			return &VoiceResolution{Waiting: false, Reason: reason}, nil
		case voiceReasonModelUnsupported:
			// The instance keeps serving the models its account has until
			// a rebuild publishes one that supersedes it.
		default:
			_ = uc.voices.MarkVoiceInstanceUnavailable(ctx, instance.ID, reason, uc.now())
		}
	}

	if !uc.Rebuildable(ctx) {
		return &VoiceResolution{Waiting: false, Reason: reason}, nil
	}
	exclude := []uuid.UUID{}
	if instance != nil {
		exclude = append(exclude, instance.AccountID)
	}
	// A rebuild goes where the generation's model is served, so it does not
	// have to move again. When nothing else serves the model, a voice that
	// only lacks the model is refused for good, and one that lost its
	// account is rebuilt wherever it can be. This comes before the lease:
	// a rebuild already running picks from the same accounts, so it cannot
	// bring the voice to the model either.
	var bindModels []string
	if studio, model := voiceModelHint(requiredModel); studio != "" || model != "" {
		served, serr := uc.modelServedElsewhere(ctx, groupID, exclude, requiredModel...)
		if serr != nil {
			return nil, serr
		}
		switch {
		case served:
			bindModels = []string{studio, model}
		case reason == voiceReasonModelUnsupported:
			return &VoiceResolution{Waiting: false, Reason: reason}, nil
		}
	}
	// If another replica already holds an active rebuild lease, wait without
	// enqueuing a duplicate task.
	if voice.BindLeaseUntil != nil && voice.BindLeaseUntil.After(uc.now()) {
		return &VoiceResolution{Waiting: true, Reason: reason}, nil
	}
	// Deduplicate burst requests over a short window (and offset by instance
	// generation) so an archived or completed task ID cannot black out the
	// entire 15-minute rebuild cycle.
	bucket := uc.now().Truncate(voiceBindDedupeWindow)
	deadline := bucket.Add(voiceBindCycle)
	if instance != nil && instance.Generation > 0 {
		deadline = deadline.Add(time.Duration(instance.Generation%int(voiceBindDedupeWindow/time.Second)) * time.Second)
	}
	payload := SunoVoiceBindPayload{
		VoiceID:    voice.ID,
		GroupID:    groupID,
		Exclude:    exclude,
		DeadlineAt: deadline,
	}
	if len(bindModels) == 2 {
		payload.RequiredModel, payload.Model = bindModels[0], bindModels[1]
	}
	if qerr := uc.queue.EnqueueVoiceBind(ctx, payload, 0); qerr != nil {
		return nil, qerr
	}
	return &VoiceResolution{Waiting: true, Reason: reason}, nil
}

// SubmitCandidates resolves a voice for a queued generation: the account
// that implements it and, through req, the persona to sing with. With no
// account it reports why the submission has to wait or fail, in the shape
// the submit task's candidate resolution uses.
func (uc *SunoVoiceUsecase) SubmitCandidates(ctx context.Context, groupID *uuid.UUID, voiceID string, req *SunoGatewayRequest) (candidates []*SunoAccount, errType, errMsg string, retryable bool) {
	var requiredModel, requestedModel string
	if req != nil {
		if req.Route != nil {
			requiredModel = req.Route.RequiredModel
			requestedModel = req.Route.Model
		}
		if requiredModel == "" && len(req.Body) > 0 {
			var body struct {
				Model string `json:"model"`
			}
			if json.Unmarshal(req.Body, &body) == nil && strings.TrimSpace(body.Model) != "" {
				requestedModel = strings.TrimSpace(body.Model)
				requiredModel = StudioModelFor(requestedModel)
			}
		}
	}
	resolution, err := uc.ResolveVoice(ctx, groupID, voiceID, requiredModel, requestedModel)
	switch {
	case err != nil:
		var failed *VoiceFailedError
		switch {
		case errors.As(err, &failed):
			return nil, UsageErrGenerationFailed, failed.Error(), false
		case errors.Is(err, ErrSunoVoiceNotFound):
			return nil, UsageErrBadRequest, "voice_id does not name a voice on this gateway", false
		default:
			return nil, UsageErrUpstreamError, trimErr(err.Error()), true
		}
	case resolution.Instance == nil:
		model := firstNonEmpty(requestedModel, requiredModel)
		switch {
		case resolution.Waiting && resolution.Reason == voiceReasonCoolingDown:
			return nil, UsageErrNoAccount, "the voice account is cooling down", true
		case resolution.Waiting && resolution.Reason == voiceReasonModelUnsupported:
			return nil, UsageErrNoAccount, "the voice is being moved to an account that supports model " + model, true
		case resolution.Waiting:
			return nil, UsageErrNoAccount, "the voice is being rebuilt on another account", true
		case resolution.Reason == voiceReasonModelUnsupported:
			return nil, UsageErrNoAccount, "voice_unavailable: model_unsupported: no account that can hold this voice supports model " + model, false
		}
		return nil, UsageErrNoAccount, "voice_unavailable: " + resolution.Reason, false
	}
	req.NativePersonaID = resolution.Instance.NativePersonaID
	return []*SunoAccount{resolution.Account}, "", "", false
}

// accountUsable reports whether an account can run a generation for the
// given key group (and optional required Studio model) now.
func (uc *SunoVoiceUsecase) accountUsable(ctx context.Context, acc *SunoAccount, groupID *uuid.UUID, modelHint ...string) (bool, string) {
	if acc == nil || acc.Status != SunoAccountStatusActive {
		return false, "account_unavailable"
	}
	if groupID != nil && (acc.GroupID == nil || *acc.GroupID != *groupID) {
		return false, "group_mismatch"
	}
	if acc.CooldownUntil != nil && acc.CooldownUntil.After(uc.now()) {
		if acc.CooldownReason == cooldownOutOfCredits || acc.CooldownReason == cooldownPastDue {
			return false, "account_exhausted"
		}
		return false, voiceReasonCoolingDown
	}
	if !uc.accountServesModel(ctx, acc, modelHint...) {
		return false, voiceReasonModelUnsupported
	}
	return true, "active"
}

// accountServesModel reports whether acc serves the model named by modelHint
// (Studio MV, then the /v0/ alias); no hint is served by every account. A
// model Suno lately refused on the account (a lapsed plan whose configured
// models still list it) is as unserved as an unlisted one.
func (uc *SunoVoiceUsecase) accountServesModel(ctx context.Context, acc *SunoAccount, modelHint ...string) bool {
	reqStudio, reqModel := voiceModelHint(modelHint)
	if reqStudio == "" && reqModel == "" {
		return true
	}
	actualMV, allowed := ResolveAccountModel(acc, reqModel, reqStudio)
	return allowed && !modelBlockedAtRuntime(ctx, uc.state, acc.ID, actualMV)
}

// voiceModelHint splits a model hint into the Studio MV and the /v0/ alias.
func voiceModelHint(modelHint []string) (studio, model string) {
	if len(modelHint) > 0 {
		studio = strings.TrimSpace(modelHint[0])
	}
	if len(modelHint) > 1 {
		model = strings.TrimSpace(modelHint[1])
	}
	return studio, model
}

// modelServedElsewhere reports whether an account outside exclude could take
// the voice with the model asked for: active, in the key's group, able to
// enrol voices, and serving the model. A fault cooldown does not count
// against it, since it passes soon; a rebuild waits for it. An account
// cooling down for want of credits (out_of_credits, past_due) does count:
// it is out until its next billing cycle, far past any generation's wait.
func (uc *SunoVoiceUsecase) modelServedElsewhere(ctx context.Context, groupID *uuid.UUID, exclude []uuid.UUID, modelHint ...string) (bool, error) {
	all, err := uc.accounts.List(ctx)
	if err != nil {
		return false, err
	}
	now := uc.now()
	for _, acc := range all {
		if voiceExcluded(exclude, acc.ID) || acc.Status != SunoAccountStatusActive {
			continue
		}
		if acc.CooldownUntil != nil && acc.CooldownUntil.After(now) &&
			(acc.CooldownReason == cooldownOutOfCredits || acc.CooldownReason == cooldownPastDue) {
			continue
		}
		if groupID != nil && (acc.GroupID == nil || *acc.GroupID != *groupID) {
			continue
		}
		if uc.voiceClient(acc) != nil && uc.accountServesModel(ctx, acc, modelHint...) {
			return true, nil
		}
	}
	return false, nil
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
	var proxyURL *url.URL
	if acc.ProxyID != nil && uc.proxies != nil {
		proxyURL, err = uc.proxies.ResolveProxyURL(ctx, acc.ProxyID)
		if err != nil {
			return SunoUpstreamRequest{}, err
		}
	}
	return SunoUpstreamRequest{AccessToken: token, ProxyURL: proxyURL, Account: acc}, nil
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

func jsonString(v any) string {
	s, _ := v.(string)
	return strings.TrimSpace(s)
}

func jsonNumber(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case string:
		f, _ := strconv.ParseFloat(strings.TrimSpace(n), 64)
		return f
	}
	return 0
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
