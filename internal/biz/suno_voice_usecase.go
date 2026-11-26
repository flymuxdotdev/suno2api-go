package biz

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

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
	voices     SunoVoiceRepo
	enrolments SunoVoiceEnrolmentRepo
	keys       SunoAPIKeyRepo
	accounts   SunoAccountRepo
	state      SunoAccountStateRepo
	tokens     SunoTokenProvider
	proxies    SunoProxyResolver
	store      ObjectStore
	drivers    map[string]SunoDriver
	cloner     VoiceCloner
	audio      AudioConverter
	queue      SunoVoiceQueue
	logs       SunoUsageLogRepo
	now        func() time.Time
}

// NewSunoVoiceUsecase constructs the voice usecase. cloner may be nil, which
// leaves enrolment working but disables rebuilds.
func NewSunoVoiceUsecase(
	voices SunoVoiceRepo,
	enrolments SunoVoiceEnrolmentRepo,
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
		now:        func() time.Time { return time.Now().UTC() },
	}
}

// Enabled reports whether voice enrolment is configured.
func (uc *SunoVoiceUsecase) Enabled() bool {
	return uc != nil && uc.audio != nil
}

// Rebuildable reports whether voices can be rebuilt on another account.
func (uc *SunoVoiceUsecase) Rebuildable() bool {
	return uc != nil && uc.cloner != nil && uc.queue != nil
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
	// wav is the converted recording; only kept for a source recording.
	wav          []byte
	duration     float64
	verification bool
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

// PrepareVoiceStep works out which upstream account a voice enrolment step
// belongs to and readies the request for the driver.
func (uc *SunoVoiceUsecase) PrepareVoiceStep(ctx context.Context, key *SunoAPIKey, route *SunoGatewayRoute, req *SunoGatewayRequest) (*VoiceStepState, error) {
	switch route.VoiceStep {
	case VoiceStepRecording:
		return uc.prepareRecording(ctx, key, route, req)
	case VoiceStepPhrase:
		return uc.preparePhrase(ctx, key, route)
	case VoiceStepVerify:
		return uc.prepareVerify(ctx, req)
	case VoiceStepCreate:
		return uc.prepareCreate(ctx, req)
	}
	return nil, nil
}

// openEnrolment is what is left of a client key's enrolment in progress.
type openEnrolment struct {
	// phrase is the newest phrase issued to the key that no voice has
	// consumed yet, if there is one.
	phrase *SunoVoicePhraseRecord
	// recording is the newest source recording of the key that has not
	// become a voice, if there is one.
	recording *SunoVoiceRecording
}

// openEnrolmentOf loads the key's enrolment in progress. An enrolment that
// ended in a voice leaves nothing of itself here, so the next one starts
// on whatever account has room.
func (uc *SunoVoiceUsecase) openEnrolmentOf(ctx context.Context, apiKeyID uuid.UUID) (*openEnrolment, error) {
	e := &openEnrolment{}
	var err error
	if e.phrase, err = uc.enrolments.LatestVoicePhrase(ctx, apiKeyID); err != nil &&
		!errors.Is(err, ErrVoicePhraseNotFound) {
		return nil, err
	}
	if e.recording, err = uc.enrolments.LatestOpenSourceVoiceRecording(ctx, apiKeyID); err != nil &&
		!errors.Is(err, ErrVoiceRecordingNotFound) {
		return nil, err
	}
	return e, nil
}

// voiceAnchor is one of an enrolment's records, which the steps that name
// no record of their own follow.
type voiceAnchor struct {
	recordID  string
	accountID uuid.UUID
	// phrase tells a phrase from a source recording.
	phrase bool
}

// anchors lists the enrolment's records in the order a step follows them.
// The source recording decides first for a step that works with it: a
// phrase can be fetched again, a recording cannot be moved. The phrase
// decides first for the source recording it was issued for.
func (e *openEnrolment) anchors(recordingFirst bool) []voiceAnchor {
	var phrase, recording []voiceAnchor
	if p := e.phrase; p != nil {
		phrase = []voiceAnchor{{recordID: p.ID, accountID: p.AccountID, phrase: true}}
	}
	if r := e.recording; r != nil {
		recording = []voiceAnchor{{recordID: r.ID, accountID: r.AccountID}}
	}
	if recordingFirst {
		return append(recording, phrase...)
	}
	return append(phrase, recording...)
}

// followAnchor picks the account such a step takes from the key's enrolment
// in progress, or nil for the pool to choose.
//
// An account the pool would not schedule is passed over, so an account that
// failed does not leave the key stuck until its records are pruned. So is
// one with no room for the voice: a phrase issued there is forgotten on the
// way, as no match with it could ever make a voice.
//
// needRecording marks a step that works with the source recording (the
// phrase fetch and the recording of the phrase). It can only succeed where
// that recording is, so it fails at once when that account cannot take it,
// rather than go somewhere the client would have to undo; uploading the
// recording itself just starts over elsewhere.
func (uc *SunoVoiceUsecase) followAnchor(ctx context.Context, groupID *uuid.UUID, e *openEnrolment, recordingFirst, needRecording bool) (*SunoAccount, error) {
	for _, a := range e.anchors(recordingFirst) {
		acc := uc.schedulable(ctx, a.accountID, groupID)
		if acc == nil {
			if !a.phrase && needRecording {
				return nil, ErrVoiceAccountUnavailable
			}
			continue
		}
		// A failed check is left to the step itself to report.
		if room, err := uc.hasRoomForVoice(ctx, acc); err == nil && !room {
			switch {
			case a.phrase:
				if ferr := uc.enrolments.ConsumeVoicePhrase(ctx, a.recordID); ferr != nil {
					return nil, ferr
				}
			case needRecording:
				return nil, ErrVoiceSlotsFull
			}
			continue
		}
		return acc, nil
	}
	return nil, nil
}

// schedulable returns the account when the pool would schedule it for a
// voice enrolment step of a key in groupID now, and nil otherwise.
func (uc *SunoVoiceUsecase) schedulable(ctx context.Context, id uuid.UUID, groupID *uuid.UUID) *SunoAccount {
	acc, err := uc.accounts.Get(ctx, id)
	if err != nil || acc == nil || acc.Status != SunoAccountStatusActive {
		return nil
	}
	if groupID != nil && (acc.GroupID == nil || *acc.GroupID != *groupID) {
		return nil
	}
	if acc.CooldownUntil != nil && acc.CooldownUntil.After(uc.now()) {
		return nil
	}
	if uc.voiceClient(acc) == nil {
		return nil
	}
	return acc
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
// recording: the one holding it, whatever state that account is in.
func (uc *SunoVoiceUsecase) recordingAccount(ctx context.Context, recordingID string) (*SunoVoiceRecording, *SunoAccount, error) {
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
	return rec, acc, nil
}

// prepareRecording validates and routes a voice recording upload.
// Verification recordings are converted to 44.1 kHz mono 16-bit PCM WAV
// before forwarding to Suno. Source recordings are forwarded verbatim without
// transcoding, while the requested [vocal_start_s, vocal_end_s] slice is
// extracted as a 44.1 kHz WAV in state.wav for ObjectStore / future rebuilds.
func (uc *SunoVoiceUsecase) prepareRecording(ctx context.Context, key *SunoAPIKey, route *SunoGatewayRoute, req *SunoGatewayRequest) (*VoiceStepState, error) {
	if len(req.Body) > VoiceMaxUploadBytes {
		return nil, ErrVoiceSampleTooLarge
	}
	if !uc.Enabled() {
		return nil, ErrVoiceUnavailable
	}
	params := route.VoiceRecording
	q := url.Values{}

	var state *VoiceStepState
	if params.Verification {
		wav, duration, err := uc.audio.ToWAV(ctx, req.Body, params.Ext, VoiceVocalMaxSeconds)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrVoiceSampleUnreadable, err)
		}
		start, end := 0.0, min(duration, VoiceVocalMaxSeconds)
		q.Set("recording_type", "verification")
		q.Set("extension", "wav")
		q.Set("vocal_start_s", fmt.Sprintf("%f", start))
		q.Set("vocal_end_s", fmt.Sprintf("%f", end))
		route.VoiceRecording.VocalStartS, route.VoiceRecording.VocalEndS = start, end

		state = &VoiceStepState{wav: wav, duration: duration, verification: true}
		req.Body = wav
		req.ContentType = "audio/wav"
	} else {
		sliced, err := uc.audio.ToWAVRange(ctx, req.Body, params.Ext, params.VocalStartS, params.VocalEndS, VoiceVocalMaxSeconds)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrVoiceSampleUnreadable, err)
		}
		if sliced.SliceDuration < VoiceSampleMinSeconds {
			return nil, fmt.Errorf("%w (%.1f seconds)", ErrVoiceSampleTooShort, sliced.SliceDuration)
		}
		start, end := sliced.StartSeconds, sliced.EndSeconds
		ext := firstNonEmpty(
			strings.TrimPrefix(strings.ToLower(strings.TrimSpace(sliced.DetectedExt)), "."),
			strings.TrimPrefix(strings.ToLower(strings.TrimSpace(params.Ext)), "."),
			"wav",
		)
		q.Set("extension", ext)
		q.Set("vocal_start_s", fmt.Sprintf("%f", start))
		q.Set("vocal_end_s", fmt.Sprintf("%f", end))
		route.VoiceRecording.VocalStartS, route.VoiceRecording.VocalEndS = start, end

		state = &VoiceStepState{wav: sliced.WAV, duration: sliced.SliceDuration, verification: false}
	}

	// A verification recording is matched against a source one, which Suno
	// has to hold on the same account.
	needRecording := params.Verification
	if sourceID := strings.TrimSpace(params.SourceRecordingID); sourceID != "" {
		rec, acc, rerr := uc.recordingAccount(ctx, sourceID)
		if rerr != nil {
			return nil, rerr
		}
		state.account, state.recordingID = acc, rec.ID
	} else {
		// The upload is one of the enrolment's two audio files and joins
		// the enrolment in progress.
		enrolment, perr := uc.openEnrolmentOf(ctx, key.ID)
		if perr != nil {
			return nil, perr
		}
		if state.account, perr = uc.followAnchor(ctx, key.GroupID, enrolment, needRecording, needRecording); perr != nil {
			return nil, perr
		}
	}

	req.RawQuery = q.Encode()
	return state, nil
}

// preparePhrase sends the phrase to the account of the key's open source
// recording when the key has one: the phrase has to be verified on the same
// account as that recording. Otherwise any account with room may issue it,
// and that account becomes the enrolment's.
func (uc *SunoVoiceUsecase) preparePhrase(ctx context.Context, key *SunoAPIKey, route *SunoGatewayRoute) (*VoiceStepState, error) {
	language := voiceLanguage(route.VoiceLanguage)
	if language == "" && strings.TrimSpace(route.VoiceLanguage) != "" {
		return nil, ErrVoiceInvalidLanguage
	}
	state := &VoiceStepState{language: firstNonEmpty(language, defaultVoiceLanguage)}
	if recordingID := strings.TrimSpace(route.VoiceSourceRecordingID); recordingID != "" {
		_, acc, err := uc.recordingAccount(ctx, recordingID)
		if err != nil {
			return nil, err
		}
		state.account = acc
		return state, nil
	}
	enrolment, err := uc.openEnrolmentOf(ctx, key.ID)
	if err != nil {
		return nil, err
	}
	if state.account, err = uc.followAnchor(ctx, key.GroupID, enrolment, true, true); err != nil {
		return nil, err
	}
	return state, nil
}

// prepareVerify routes the speaker match to the source recording's account
// and refuses a phrase another account issued: Suno would only answer that
// the phrase expired.
func (uc *SunoVoiceUsecase) prepareVerify(ctx context.Context, req *SunoGatewayRequest) (*VoiceStepState, error) {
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
	recording, acc, err := uc.recordingAccount(ctx, recordingID)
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
func (uc *SunoVoiceUsecase) prepareCreate(ctx context.Context, req *SunoGatewayRequest) (*VoiceStepState, error) {
	var body map[string]any
	if err := json.Unmarshal(req.Body, &body); err != nil {
		return nil, ErrVoiceRecordingNotFound
	}
	recordingID := jsonString(body["voice_recording_id"])
	if recordingID == "" {
		return nil, ErrVoiceRecordingNotFound
	}
	rec, acc, err := uc.recordingAccount(ctx, recordingID)
	if err != nil {
		return nil, err
	}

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
		errors.Is(err, ErrVoiceInvalidLanguage):
		status, code, msg = http.StatusBadRequest, "invalid_request", err.Error()
	case errors.Is(err, ErrVoiceRecordingNotFound):
		status, code, msg = http.StatusNotFound, "not_found", "Voice recording not found on this gateway"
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
	case VoiceStepRecording:
		return resp, uc.completeRecording(ctx, apiKeyID, accountID, route, st, resp)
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

// completeRecording keeps the source recording and its sample. A
// verification recording is only matched and then forgotten.
func (uc *SunoVoiceUsecase) completeRecording(ctx context.Context, apiKeyID, accountID uuid.UUID, route SunoGatewayRoute, st *VoiceStepState, resp *SunoUpstreamResponse) error {
	var body struct {
		ID               string  `json:"id"`
		VoiceRecordingID string  `json:"voice_recording_id"`
		VocalStartS      float64 `json:"vocal_start_s"`
		VocalEndS        float64 `json:"vocal_end_s"`
	}
	if err := json.Unmarshal(resp.Body, &body); err != nil || strings.TrimSpace(body.VoiceRecordingID) == "" {
		return nil
	}
	if st.verification {
		// Nothing of a verification recording is kept: it is used once,
		// and only its id is ever needed again.
		return nil
	}
	rec := &SunoVoiceRecording{
		ID:              strings.TrimSpace(body.VoiceRecordingID),
		AccountID:       accountID,
		APIKeyID:        apiKeyID,
		Kind:            VoiceRecordingSource,
		ProcessedClipID: strings.TrimSpace(body.ID),
		VocalStartS:     body.VocalStartS,
		VocalEndS:       body.VocalEndS,
	}
	if body.VocalEndS <= body.VocalStartS {
		rec.VocalStartS, rec.VocalEndS = route.VoiceRecording.VocalStartS, route.VoiceRecording.VocalEndS
	}
	// The sample is kept to rebuild the voice on another account. The
	// record goes first: a sample without one would never be cleaned up,
	// while a record whose sample is missing is pruned with the rest.
	if uc.store != nil && len(st.wav) > 0 {
		key := VoiceSampleObjectKey(rec.ID)
		if _, err := uc.store.Put(ctx, key, bytes.NewReader(st.wav), int64(len(st.wav)), "audio/wav"); err != nil {
			return fmt.Errorf("store voice sample: %w", err)
		}
		rec.SampleObjectKey = key
	}
	return uc.enrolments.CreateVoiceRecording(ctx, rec)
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
	if err := uc.voices.EnrolVoice(ctx, voice, instance, st.verificationID); err != nil {
		return nil, err
	}

	body, err := json.Marshal(map[string]any{
		"id":          voiceID.String(),
		"name":        persona.Name,
		"description": nullableString(persona.Description),
		"source":      voiceItemSource,
		"is_public":   false,
		"is_owned":    true,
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

// --- Lists answered by the gateway ---

// ListVoices answers GET /v0/voices.
func (uc *SunoVoiceUsecase) ListVoices(ctx context.Context, reqID string) *SunoGatewayResponse {
	list, err := uc.voices.ListVoices(ctx)
	if err != nil {
		return v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Internal server error")
	}
	items := make([]map[string]any, 0, len(list))
	for _, v := range list {
		items = append(items, map[string]any{
			"id":          v.ID.String(),
			"name":        v.Name,
			"description": nullableString(v.Description),
			"source":      voiceItemSource,
			"is_public":   false,
			"is_owned":    true,
			"status":      v.State,
			"language":    v.Language,
			"error":       nullableString(v.ErrorMessage),
		})
	}
	return v0JSONResponse(reqID, http.StatusOK, map[string]any{"voices": items})
}

// ListVerifications answers GET /v0/voices/verifications. Suno has no list
// endpoint, so the gateway lists what it recorded and asks Suno about the
// matches it has not decided yet.
func (uc *SunoVoiceUsecase) ListVerifications(ctx context.Context, reqID string, apiKeyID uuid.UUID) *SunoGatewayResponse {
	list, err := uc.enrolments.ListVoiceVerifications(ctx, apiKeyID, voiceEnrolmentListLimit)
	if err != nil {
		return v0ErrorResponse(reqID, http.StatusInternalServerError, "internal_error", "Internal server error")
	}
	refreshed := 0
	for _, v := range list {
		if v.Status != VoiceVerificationPending || refreshed >= voiceVerificationRefreshLimit {
			continue
		}
		result, rerr := uc.fetchVerification(ctx, v.AccountID, v.ID)
		if rerr != nil {
			continue
		}
		refreshed++
		status, reason := normalizeVerificationStatus(result.Status), result.RejectionReason
		if status == v.Status && reason == v.RejectionReason {
			continue
		}
		if uerr := uc.enrolments.RefreshVoiceVerification(ctx, v.ID, status, reason); uerr != nil {
			continue
		}
		v.Status, v.RejectionReason = status, reason
	}
	items := make([]map[string]any, 0, len(list))
	for _, v := range list {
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
		items = append(items, item)
	}
	return v0JSONResponse(reqID, http.StatusOK, map[string]any{"verifications": items})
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
// uses. When the voice's account can no longer be used it starts a rebuild.
func (uc *SunoVoiceUsecase) ResolveVoice(ctx context.Context, groupID *uuid.UUID, voiceID string) (*VoiceResolution, error) {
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
			ok, why := uc.accountUsable(ctx, acc, groupID)
			if ok {
				return &VoiceResolution{Instance: instance, Account: acc}, nil
			}
			reason = why
		} else if !errors.Is(aerr, ErrSunoAccountNotFound) {
			return nil, aerr
		}
		_ = uc.voices.MarkVoiceInstanceUnavailable(ctx, instance.ID, reason, uc.now())
	}

	if !uc.Rebuildable() {
		return &VoiceResolution{Waiting: false, Reason: reason}, nil
	}
	exclude := []uuid.UUID{}
	if instance != nil && reason != "group_mismatch" {
		exclude = append(exclude, instance.AccountID)
	}
	// Rebuilds are queued per cycle, so every request made during a cycle
	// shares one rebuild, and the deadline leaves a whole cycle from any
	// point in it.
	cycle := uc.now().Truncate(voiceBindCycle)
	if qerr := uc.queue.EnqueueVoiceBind(ctx, SunoVoiceBindPayload{
		VoiceID:    voice.ID,
		GroupID:    groupID,
		Exclude:    exclude,
		DeadlineAt: cycle.Add(2 * voiceBindCycle),
	}, 0); qerr != nil {
		return nil, qerr
	}
	return &VoiceResolution{Waiting: true, Reason: reason}, nil
}

// SubmitCandidates resolves a voice for a queued generation: the account
// that implements it and, through req, the persona to sing with. With no
// account it reports why the submission has to wait or fail, in the shape
// the submit task's candidate resolution uses.
func (uc *SunoVoiceUsecase) SubmitCandidates(ctx context.Context, groupID *uuid.UUID, voiceID string, req *SunoGatewayRequest) (candidates []*SunoAccount, errType, errMsg string, retryable bool) {
	resolution, err := uc.ResolveVoice(ctx, groupID, voiceID)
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
		if resolution.Waiting {
			return nil, UsageErrNoAccount, "the voice is being rebuilt on another account", true
		}
		return nil, UsageErrNoAccount, "voice_unavailable: " + resolution.Reason, false
	}
	req.NativePersonaID = resolution.Instance.NativePersonaID
	return []*SunoAccount{resolution.Account}, "", "", false
}

// accountUsable reports whether an account can run a generation for the
// given key group now. The reason it returns is stored on the instance.
func (uc *SunoVoiceUsecase) accountUsable(ctx context.Context, acc *SunoAccount, groupID *uuid.UUID) (bool, string) {
	if acc == nil || acc.Status != SunoAccountStatusActive {
		return false, "account_unavailable"
	}
	if groupID != nil && (acc.GroupID == nil || *acc.GroupID != *groupID) {
		return false, "group_mismatch"
	}
	if acc.CooldownUntil != nil && acc.CooldownUntil.After(uc.now()) {
		return false, "account_cooling_down"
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
