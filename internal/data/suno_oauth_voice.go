package data

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/aapeli/suno2api-go/internal/biz"

	fhttp "github.com/bogdanfinn/fhttp"
	"github.com/google/uuid"
)

// --- Voice personas ---
//
// Studio has no single "create a voice" call. A recording is uploaded and
// its vocals extracted, a recording of a verification phrase is matched
// against it, and only then can a persona be created. The typed methods
// below are those steps: the /v0/voices* branches of Forward compose them
// for clients, and biz composes them again to rebuild a voice on another
// account.
//
// Protocol reference: docs/suno-v0/android-apk-handoff.md (§5.8).

const (
	voiceRecordingUploadType = "voice_recording"
	voicePersonaType         = "vox"
	voiceSlotsFullCode       = "voice_slots_full"

	// Suno's web app waits this long between finishing an upload and
	// asking for its vocals; asked at once, the upload is not found yet.
	voiceStemDelay = 8 * time.Second
	// How long to keep retrying the stem request, and how often.
	voiceStemStartWait = 45 * time.Second
	voiceStemRetry     = 4 * time.Second
	voiceStemRateWait  = 8 * time.Second

	voicePollEvery = 3 * time.Second
)

var _ biz.SunoVoiceClient = (*sunoOAuthDriver)(nil)

// studioPersona is a persona on one account, in Suno's own field names.
type studioPersona struct {
	ID               string  `json:"id"`
	Name             string  `json:"name"`
	Description      string  `json:"description"`
	PersonaType      string  `json:"persona_type"`
	Source           string  `json:"source"`
	RootClipID       string  `json:"root_clip_id"`
	VocalClipID      string  `json:"vocal_clip_id"`
	VocalStartS      float64 `json:"vocal_start_s"`
	VocalEndS        float64 `json:"vocal_end_s"`
	ImageURL         string  `json:"image_url"`
	ImageS3ID        string  `json:"image_s3_id"`
	IsPublic         bool    `json:"is_public"`
	IsOwned          bool    `json:"is_owned"`
	IsTrashed        bool    `json:"is_trashed"`
	IsHidden         bool    `json:"is_hidden"`
	UserInputStyles  string  `json:"user_input_styles"`
	SingerSkillLevel string  `json:"singer_skill_level"`
}

// normalize drops the zero UUID Suno returns in place of "no root clip".
func (p *studioPersona) normalize() *studioPersona {
	if p.ID == "" {
		return p
	}
	if id, err := uuid.Parse(p.RootClipID); err != nil || id == uuid.Nil {
		p.RootClipID = ""
	}
	if id, err := uuid.Parse(p.VocalClipID); err != nil || id == uuid.Nil {
		p.VocalClipID = ""
	}
	return p
}

func (p *studioPersona) toBiz() *biz.SunoPersona {
	imageURL := strings.TrimSpace(p.ImageURL)
	if imageURL == "" {
		cand := strings.TrimSpace(p.ImageS3ID)
		if strings.HasPrefix(cand, "https://") || strings.HasPrefix(cand, "http://") {
			imageURL = cand
		}
	}
	return &biz.SunoPersona{
		ID:          p.ID,
		Name:        p.Name,
		Description: p.Description,
		PersonaType: p.PersonaType,
		Source:      p.Source,
		RootClipID:  p.RootClipID,
		VocalClipID: p.VocalClipID,
		VocalStartS: p.VocalStartS,
		VocalEndS:   p.VocalEndS,
		ImageURL:    imageURL,
		IsPublic:    p.IsPublic,
		IsOwned:     p.IsOwned,
		IsTrashed:   p.IsTrashed,
		IsHidden:    p.IsHidden,
	}
}

type studioPersonaList struct {
	Personas          []studioPersona `json:"personas"`
	CurrentPage       int             `json:"current_page"`
	TotalResults      int             `json:"total_results"`
	VoicePersonaCount int             `json:"voice_persona_count"`
	MaxVoicePersonas  int             `json:"max_voice_personas"`
}

type studioPhrase struct {
	PhraseID   string `json:"phrase_id"`
	PhraseText string `json:"phrase_text"`
}

type studioProcessedVoice struct {
	ID               string  `json:"id"`
	Status           string  `json:"status"`
	VoiceRecordingID string  `json:"voice_recording_id"`
	SourceClipID     string  `json:"source_clip_id"`
	VocalAudioURL    string  `json:"vocal_audio_url"`
	VocalStartS      float64 `json:"vocal_start_s"`
	VocalEndS        float64 `json:"vocal_end_s"`
}

func (c *studioProcessedVoice) toBiz() *biz.SunoProcessedVoice {
	return &biz.SunoProcessedVoice{
		ID:               c.ID,
		Status:           c.Status,
		VoiceRecordingID: c.VoiceRecordingID,
		SourceClipID:     c.SourceClipID,
		VocalAudioURL:    c.VocalAudioURL,
		VocalStartS:      c.VocalStartS,
		VocalEndS:        c.VocalEndS,
	}
}

type studioVerification struct {
	ID                      string `json:"id"`
	Status                  string `json:"status"`
	RejectionReason         string `json:"rejection_reason"`
	VoiceRecordingID        string `json:"voice_recording_id"`
	VerificationRecordingID string `json:"verification_recording_id"`
	VerificationPromptText  string `json:"verification_prompt_text"`
}

func (v *studioVerification) toBiz() *biz.SunoVoiceVerificationResult {
	return &biz.SunoVoiceVerificationResult{
		ID:                      v.ID,
		Status:                  v.Status,
		RejectionReason:         v.RejectionReason,
		VoiceRecordingID:        v.VoiceRecordingID,
		VerificationRecordingID: v.VerificationRecordingID,
		VerificationPromptText:  v.VerificationPromptText,
	}
}

// studioCreatePersonaBody is POST /api/persona/create/, in Suno's names.
// root_clip_id is left out: it belongs to personas made from a song.
type studioCreatePersonaBody struct {
	Name             string  `json:"name"`
	Description      string  `json:"description"`
	ImageS3ID        string  `json:"image_s3_id"`
	IsPublic         bool    `json:"is_public"`
	PersonaType      string  `json:"persona_type"`
	VoxAudioID       string  `json:"vox_audio_id"`
	VocalStartS      float64 `json:"vocal_start_s"`
	VocalEndS        float64 `json:"vocal_end_s"`
	UserInputStyles  string  `json:"user_input_styles"`
	Source           string  `json:"source"`
	SingerSkillLevel string  `json:"singer_skill_level"`
	IsVoiceRecording bool    `json:"is_voice_recording"`
	VoiceRecordingID string  `json:"voice_recording_id"`
	VerificationID   string  `json:"verification_id"`
}

// voiceCall makes one Studio call and turns a non-2xx answer into an error
// carrying Suno's own code and message.
func (d *sunoOAuthDriver) voiceCall(ctx context.Context, doer sunoDoer, method, path, bearer string, body, out any) error {
	status, raw, err := d.doStudioJSON(ctx, doer, method, path, bearer, body, out)
	if err != nil {
		return err
	}
	if status < 200 || status >= 300 {
		return voiceUpstreamError(status, raw)
	}
	return nil
}

// voiceCallWithRefresh performs a Studio call using refresh (when provided) to
// proactively keep the bearer fresh across long-running voice operations whose
// duration exceeds Clerk's ~60s JWT lifetime, and forces one refresh on 401.
func (d *sunoOAuthDriver) voiceCallWithRefresh(
	ctx context.Context,
	doer sunoDoer,
	method, path string,
	bearer *string,
	refresh func(ctx context.Context, force bool) (string, error),
	body, out any,
) error {
	if refresh != nil {
		if tok, err := refresh(ctx, false); err == nil && tok != "" {
			*bearer = tok
		}
	}
	err := d.voiceCall(ctx, doer, method, path, *bearer, body, out)
	if err != nil && biz.SunoUpstreamStatus(err) == http.StatusUnauthorized && refresh != nil {
		tok, rerr := refresh(ctx, true)
		if rerr != nil {
			return rerr
		}
		*bearer = tok
		return d.voiceCall(ctx, doer, method, path, *bearer, body, out)
	}
	return err
}

func isTransientVoicePollErr(err error) bool {
	st := biz.SunoUpstreamStatus(err)
	return st == http.StatusTooManyRequests || st >= 500
}

// stemDelay is how long to wait after an upload before asking for its
// vocals.
func (d *sunoOAuthDriver) stemDelay() time.Duration {
	return pace(d.voiceStemDelay, voiceStemDelay)
}

// pollEvery is how often Suno is asked about work in progress.
func (d *sunoOAuthDriver) pollEvery() time.Duration {
	return pace(d.voicePollEvery, voicePollEvery)
}

// stemRetryWait is how long to wait before a stem request is tried again.
func (d *sunoOAuthDriver) stemRetryWait(uploadNotFound bool) time.Duration {
	if d.voicePollEvery > 0 {
		return d.voicePollEvery
	}
	if uploadNotFound {
		return voiceStemRetry
	}
	return voiceStemRateWait
}

func pace(override, fallback time.Duration) time.Duration {
	if override > 0 {
		return override
	}
	return fallback
}

// voiceUpstreamError classifies a failed Studio call the same way
// passthroughStudioError does for gateway responses.
func voiceUpstreamError(status int, raw []byte) error {
	resp := passthroughStudioError(status, raw)
	var body struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	_ = json.Unmarshal(resp.Body, &body)
	return &biz.SunoUpstreamError{StatusCode: status, Code: body.Code, Message: body.Error}
}

func (d *sunoOAuthDriver) ListVoicePersonas(ctx context.Context, in biz.SunoUpstreamRequest) (*biz.SunoPersonaList, error) {
	doer, err := d.doerFor(in.ProxyURL)
	if err != nil {
		return nil, err
	}
	var out studioPersonaList
	if err := d.voiceCall(ctx, doer, fhttp.MethodGet, "/api/persona/get-personas/", in.AccessToken, nil, &out); err != nil {
		return nil, err
	}
	list := &biz.SunoPersonaList{
		VoicePersonaCount: out.VoicePersonaCount,
		MaxVoicePersonas:  out.MaxVoicePersonas,
	}
	for i := range out.Personas {
		list.Personas = append(list.Personas, *out.Personas[i].normalize().toBiz())
	}
	return list, nil
}

func (d *sunoOAuthDriver) GetVoicePersona(ctx context.Context, in biz.SunoUpstreamRequest, personaID string) (*biz.SunoPersona, error) {
	personaID = strings.TrimSpace(personaID)
	if personaID == "" {
		return nil, &biz.SunoUpstreamError{StatusCode: http.StatusBadRequest, Code: "invalid_request", Message: "persona id is required"}
	}
	doer, err := d.doerFor(in.ProxyURL)
	if err != nil {
		return nil, err
	}
	var out studioPersona
	if err := d.voiceCall(ctx, doer, fhttp.MethodGet, "/api/persona/get-persona/"+url.PathEscape(personaID)+"/", in.AccessToken, nil, &out); err != nil {
		return nil, err
	}
	return out.normalize().toBiz(), nil
}

// TrashVoicePersona moves a persona to Studio's trash, or with undo brings
// it back: PUT /api/persona/trash-persona/{id}/. Trashing frees the voice
// slot at once and the persona then reads as 404 (live-verified 2026-12-02).
// Suno answers with the persona as it now is; nil when the body is not one.
func (d *sunoOAuthDriver) TrashVoicePersona(ctx context.Context, in biz.SunoUpstreamRequest, personaID string, undo bool) (*biz.SunoPersona, error) {
	personaID = strings.TrimSpace(personaID)
	if personaID == "" {
		return nil, &biz.SunoUpstreamError{StatusCode: http.StatusBadRequest, Code: "invalid_request", Message: "persona id is required"}
	}
	doer, err := d.doerFor(in.ProxyURL)
	if err != nil {
		return nil, err
	}
	query := "?undo=false&hide=true"
	if undo {
		query = "?undo=true&hide=false"
	}
	var out json.RawMessage
	if err := d.voiceCall(ctx, doer, fhttp.MethodPut, "/api/persona/trash-persona/"+url.PathEscape(personaID)+"/"+query, in.AccessToken, nil, &out); err != nil {
		return nil, err
	}
	var persona studioPersona
	if json.Unmarshal(out, &persona) != nil || persona.ID == "" {
		return nil, nil
	}
	return persona.normalize().toBiz(), nil
}

func (d *sunoOAuthDriver) GetVoiceVerificationPhrase(ctx context.Context, in biz.SunoUpstreamRequest, language string) (*biz.SunoVoicePhrase, error) {
	language = strings.TrimSpace(language)
	if language == "" {
		language = "zh"
	}
	doer, err := d.doerFor(in.ProxyURL)
	if err != nil {
		return nil, err
	}
	var out studioPhrase
	if err := d.voiceCall(ctx, doer, fhttp.MethodGet, "/api/voice-verification/phrase/?language="+url.QueryEscape(language), in.AccessToken, nil, &out); err != nil {
		return nil, err
	}
	out.PhraseID, out.PhraseText = strings.TrimSpace(out.PhraseID), strings.TrimSpace(out.PhraseText)
	if out.PhraseID == "" || out.PhraseText == "" {
		return nil, &biz.SunoUpstreamError{StatusCode: http.StatusBadGateway, Code: "upstream_error", Message: "verification phrase is incomplete"}
	}
	return &biz.SunoVoicePhrase{PhraseID: out.PhraseID, PhraseText: out.PhraseText}, nil
}

func (d *sunoOAuthDriver) UploadVoiceRecording(ctx context.Context, in biz.SunoUpstreamRequest, req biz.SunoVoiceRecordingUpload) (*biz.SunoProcessedVoice, error) {
	ext := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(req.Extension)), ".")
	if ext == "" {
		ext = "wav"
	}
	if len(req.Audio) == 0 || (ext == "wav" && len(req.Audio) < 44) {
		return nil, &biz.SunoUpstreamError{StatusCode: http.StatusBadRequest, Code: "invalid_request", Message: "voice recording is empty"}
	}
	doer, err := d.doerFor(in.ProxyURL)
	if err != nil {
		return nil, err
	}
	filename := strings.TrimSpace(req.Filename)
	if filename == "" {
		filename = fmt.Sprintf("verification-%d.%s", time.Now().UnixMilli(), ext)
	}

	bearer := in.AccessToken
	var upload studioAudioUpload
	if err := d.voiceCallWithRefresh(ctx, doer, fhttp.MethodPost, "/api/uploads/audio/", &bearer, req.RefreshToken, map[string]string{
		"extension":   ext,
		"upload_type": voiceRecordingUploadType,
	}, &upload); err != nil {
		return nil, err
	}
	if strings.TrimSpace(upload.ID) == "" || strings.TrimSpace(upload.URL) == "" || len(upload.Fields) == 0 {
		return nil, &biz.SunoUpstreamError{StatusCode: http.StatusBadGateway, Code: "upstream_error", Message: "voice recording upload response is incomplete"}
	}

	// The S3 form carries no Suno credentials; its host is fixed by Suno.
	if err := d.uploadAudioToS3(ctx, in.ProxyURL, &upload, filename, req.Audio); err != nil {
		var s3Err *s3UploadStatusError
		if errors.As(err, &s3Err) && s3UploadRefusedFile(s3Err.StatusCode) {
			return nil, &biz.SunoUpstreamError{StatusCode: http.StatusBadRequest, Code: "upload_rejected", Message: err.Error()}
		}
		return nil, &biz.SunoUpstreamError{StatusCode: http.StatusBadGateway, Code: "upload_failed", Message: err.Error()}
	}
	if err := d.voiceCallWithRefresh(ctx, doer, fhttp.MethodPost,
		"/api/uploads/audio/"+url.PathEscape(upload.ID)+"/upload-finish/", &bearer, req.RefreshToken,
		map[string]string{
			"upload_type":     voiceRecordingUploadType,
			"upload_filename": filename,
		}, nil); err != nil {
		return nil, err
	}

	clip, err := d.startVoiceStem(ctx, doer, &bearer, req.RefreshToken, upload.ID, req)
	if err != nil {
		return nil, err
	}
	return d.waitVoiceProcessed(ctx, doer, &bearer, req.RefreshToken, clip, req.WaitForProcessing)
}

// startVoiceStem asks Suno to extract the vocals of a finished upload,
// retrying while Suno is still catching up with the upload.
func (d *sunoOAuthDriver) startVoiceStem(ctx context.Context, doer sunoDoer, bearer *string, refresh func(context.Context, bool) (string, error), uploadID string, req biz.SunoVoiceRecordingUpload) (*biz.SunoProcessedVoice, error) {
	if err := sleepContext(ctx, d.stemDelay()); err != nil {
		return nil, err
	}
	var body any
	switch {
	case req.Verification:
		body = map[string]string{"upload_id": uploadID, "recording_type": "verification"}
	default:
		body = map[string]any{"upload_id": uploadID, "vocal_start_s": req.VocalStartS, "vocal_end_s": req.VocalEndS}
	}

	deadline := time.Now().Add(voiceStemStartWait)
	for {
		var out studioProcessedVoice
		err := d.voiceCallWithRefresh(ctx, doer, fhttp.MethodPost, "/api/processed_clip/voice-vox-stem", bearer, refresh, body, &out)
		if err == nil {
			return out.toBiz(), nil
		}
		var wait time.Duration
		switch {
		case isUploadNotFound(err):
			wait = d.stemRetryWait(true)
		case biz.SunoUpstreamStatus(err) == http.StatusTooManyRequests || biz.SunoUpstreamStatus(err) >= 500:
			wait = d.stemRetryWait(false)
		default:
			return nil, err
		}
		if time.Now().Add(wait).After(deadline) {
			return nil, err
		}
		if err := sleepContext(ctx, wait); err != nil {
			return nil, err
		}
	}
}

// isUploadNotFound reports Suno's answer to a stem request for an upload
// it has not registered yet.
func isUploadNotFound(err error) bool {
	return biz.SunoUpstreamStatus(err) == http.StatusNotFound &&
		strings.Contains(strings.ToLower(biz.SunoUpstreamMessage(err)), "upload not found")
}

// waitVoiceProcessed polls a processed recording until Suno is done with
// it or max wait passes; it then returns the last state without an error.
func (d *sunoOAuthDriver) waitVoiceProcessed(ctx context.Context, doer sunoDoer, bearer *string, refresh func(context.Context, bool) (string, error), clip *biz.SunoProcessedVoice, max time.Duration) (*biz.SunoProcessedVoice, error) {
	if clip == nil || clip.ID == "" {
		return nil, &biz.SunoUpstreamError{StatusCode: http.StatusBadGateway, Code: "upstream_error", Message: "voice processing response is incomplete"}
	}
	if clip.Ready() || clip.Failed() || max <= 0 {
		return clip, nil
	}
	deadline := time.Now().Add(max)
	path := "/api/processed_clip/" + url.PathEscape(clip.ID)
	for {
		if err := sleepContext(ctx, d.pollEvery()); err != nil {
			return nil, err
		}
		if time.Now().After(deadline) {
			return clip, nil
		}
		var out studioProcessedVoice
		if err := d.voiceCallWithRefresh(ctx, doer, fhttp.MethodGet, path, bearer, refresh, nil, &out); err != nil {
			if isTransientVoicePollErr(err) && time.Now().Before(deadline) {
				continue
			}
			return nil, err
		}
		clip = out.toBiz()
		if clip.Ready() || clip.Failed() {
			return clip, nil
		}
	}
}

func (d *sunoOAuthDriver) SubmitVoiceVerification(ctx context.Context, in biz.SunoUpstreamRequest, req biz.SunoVoiceVerificationRequest) (*biz.SunoVoiceVerificationResult, error) {
	doer, err := d.doerFor(in.ProxyURL)
	if err != nil {
		return nil, err
	}
	bearer := in.AccessToken
	var out studioVerification
	if err := d.voiceCallWithRefresh(ctx, doer, fhttp.MethodPost, "/api/voice-verification/", &bearer, req.RefreshToken, map[string]string{
		"voice_recording_id":        strings.TrimSpace(req.VoiceRecordingID),
		"verification_recording_id": strings.TrimSpace(req.VerificationRecordingID),
		"phrase_id":                 strings.TrimSpace(req.PhraseID),
	}, &out); err != nil {
		return nil, err
	}
	result := out.toBiz()
	if result.ID == "" {
		return nil, &biz.SunoUpstreamError{StatusCode: http.StatusBadGateway, Code: "upstream_error", Message: "voice verification response is incomplete"}
	}
	if result.Approved() || result.Rejected() || req.WaitForResult <= 0 {
		return result, nil
	}
	deadline := time.Now().Add(req.WaitForResult)
	path := "/api/voice-verification/" + url.PathEscape(result.ID)
	for {
		if err := sleepContext(ctx, d.pollEvery()); err != nil {
			return nil, err
		}
		if time.Now().After(deadline) {
			return result, nil
		}
		var got studioVerification
		if err := d.voiceCallWithRefresh(ctx, doer, fhttp.MethodGet, path, &bearer, req.RefreshToken, nil, &got); err != nil {
			if isTransientVoicePollErr(err) && time.Now().Before(deadline) {
				continue
			}
			return nil, err
		}
		result = got.toBiz()
		if result.Approved() || result.Rejected() {
			return result, nil
		}
	}
}

func (d *sunoOAuthDriver) GetVoiceVerification(ctx context.Context, in biz.SunoUpstreamRequest, verificationID string) (*biz.SunoVoiceVerificationResult, error) {
	verificationID = strings.TrimSpace(verificationID)
	if verificationID == "" {
		return nil, &biz.SunoUpstreamError{StatusCode: http.StatusBadRequest, Code: "invalid_request", Message: "verification id is required"}
	}
	doer, err := d.doerFor(in.ProxyURL)
	if err != nil {
		return nil, err
	}
	var out studioVerification
	if err := d.voiceCall(ctx, doer, fhttp.MethodGet, "/api/voice-verification/"+url.PathEscape(verificationID), in.AccessToken, nil, &out); err != nil {
		return nil, err
	}
	return out.toBiz(), nil
}

func (d *sunoOAuthDriver) CreateVoicePersona(ctx context.Context, in biz.SunoUpstreamRequest, req biz.SunoCreatePersonaRequest) (*biz.SunoPersona, error) {
	body := studioCreatePersonaBody{
		Name:             strings.TrimSpace(req.Name),
		Description:      req.Description,
		ImageS3ID:        req.ImageS3ID,
		IsPublic:         req.IsPublic,
		PersonaType:      strings.TrimSpace(req.PersonaType),
		VoxAudioID:       strings.TrimSpace(req.VoxAudioID),
		VocalStartS:      req.VocalStartS,
		VocalEndS:        req.VocalEndS,
		UserInputStyles:  req.UserInputStyles,
		Source:           strings.TrimSpace(req.Source),
		SingerSkillLevel: req.SingerSkillLevel,
		IsVoiceRecording: req.IsVoiceRecording,
		VoiceRecordingID: strings.TrimSpace(req.VoiceRecordingID),
		VerificationID:   strings.TrimSpace(req.VerificationID),
	}
	if body.PersonaType == "" {
		body.PersonaType = voicePersonaType
	}
	// Suno's web app sends these defaults for a recording-based persona.
	if body.Source == "" {
		body.Source = "random_song"
	}
	if !body.IsVoiceRecording && body.VoiceRecordingID != "" {
		body.IsVoiceRecording = true
	}
	if body.Name == "" || body.VoxAudioID == "" || body.VoiceRecordingID == "" || body.VerificationID == "" {
		return nil, &biz.SunoUpstreamError{
			StatusCode: http.StatusBadRequest,
			Code:       "invalid_request",
			Message:    "name, vox_audio_id, voice_recording_id and verification_id are required",
		}
	}

	doer, err := d.doerFor(in.ProxyURL)
	if err != nil {
		return nil, err
	}
	var out studioPersona
	if err := d.voiceCall(ctx, doer, fhttp.MethodPost, "/api/persona/create/", in.AccessToken, body, &out); err != nil {
		return nil, err
	}
	out = *out.normalize()
	if out.ID == "" {
		return nil, &biz.SunoUpstreamError{StatusCode: http.StatusBadGateway, Code: "upstream_error", Message: "persona response is incomplete"}
	}
	return out.toBiz(), nil
}

// studioCreateClipVoiceBody is POST /api/persona/create/ for a vox persona
// extracted from a completed song (live-verified 2026-11-29).
type studioCreateClipVoiceBody struct {
	Name             string  `json:"name"`
	Description      string  `json:"description"`
	IsPublic         bool    `json:"is_public"`
	PersonaType      string  `json:"persona_type"`
	IsVoiceRecording bool    `json:"is_voice_recording"`
	Source           string  `json:"source"`
	UserInputStyles  string  `json:"user_input_styles"`
	VoxAudioID       string  `json:"vox_audio_id"`
	VocalStartS      float64 `json:"vocal_start_s"`
	VocalEndS        float64 `json:"vocal_end_s"`
	RootClipID       string  `json:"root_clip_id"`
}

func (d *sunoOAuthDriver) ExtractClipVocal(ctx context.Context, in biz.SunoUpstreamRequest, req biz.SunoClipVocalRequest) (*biz.SunoProcessedVoice, error) {
	ctx = withSunoAnonID(ctx, in.Account)
	clipID := strings.TrimSpace(req.ClipID)
	if clipID == "" {
		return nil, &biz.SunoUpstreamError{StatusCode: http.StatusBadRequest, Code: "invalid_request", Message: "clip_id is required"}
	}
	doer, err := d.doerFor(in.ProxyURL)
	if err != nil {
		return nil, err
	}
	bearer := in.AccessToken
	body := map[string]float64{
		"vocal_start_s": req.VocalStartS,
		"vocal_end_s":   req.VocalEndS,
	}
	var out studioProcessedVoice
	if err := d.voiceCallWithRefresh(ctx, doer, fhttp.MethodPost, "/api/clip/"+url.PathEscape(clipID)+"/vox-stem", &bearer, req.RefreshToken, body, &out); err != nil {
		return nil, err
	}
	result := out.toBiz()
	if result.ID == "" {
		return nil, &biz.SunoUpstreamError{StatusCode: http.StatusBadGateway, Code: "upstream_error", Message: "clip vox-stem response is incomplete"}
	}
	if req.WaitForProcessing <= 0 || result.Ready() || result.Failed() {
		return result, nil
	}
	deadline := time.Now().Add(req.WaitForProcessing)
	for {
		if time.Now().After(deadline) {
			return result, nil
		}
		if err := sleepContext(ctx, d.pollEvery()); err != nil {
			return nil, err
		}
		var got studioProcessedVoice
		if err := d.voiceCallWithRefresh(ctx, doer, fhttp.MethodGet, "/api/processed_clip/"+url.PathEscape(result.ID), &bearer, req.RefreshToken, nil, &got); err != nil {
			if isTransientVoicePollErr(err) && time.Now().Before(deadline) {
				continue
			}
			return nil, err
		}
		result = got.toBiz()
		if result.Ready() || result.Failed() {
			return result, nil
		}
	}
}

func (d *sunoOAuthDriver) CreateClipVoicePersona(ctx context.Context, in biz.SunoUpstreamRequest, req biz.SunoCreateClipVoiceRequest) (*biz.SunoPersona, error) {
	ctx = withSunoAnonID(ctx, in.Account)
	body := studioCreateClipVoiceBody{
		Name:             strings.TrimSpace(req.Name),
		Description:      req.Description,
		IsPublic:         false,
		PersonaType:      voicePersonaType,
		IsVoiceRecording: false,
		Source:           "library_song",
		UserInputStyles:  strings.TrimSpace(req.UserInputStyles),
		VoxAudioID:       strings.TrimSpace(req.VoxAudioID),
		VocalStartS:      req.VocalStartS,
		VocalEndS:        req.VocalEndS,
		RootClipID:       strings.TrimSpace(req.RootClipID),
	}
	if body.Name == "" || body.VoxAudioID == "" || body.RootClipID == "" {
		return nil, &biz.SunoUpstreamError{
			StatusCode: http.StatusBadRequest,
			Code:       "invalid_request",
			Message:    "name, vox_audio_id and root_clip_id are required",
		}
	}
	doer, err := d.doerFor(in.ProxyURL)
	if err != nil {
		return nil, err
	}
	var out studioPersona
	if err := d.voiceCall(ctx, doer, fhttp.MethodPost, "/api/persona/create/", in.AccessToken, body, &out); err != nil {
		return nil, err
	}
	out = *out.normalize()
	if out.ID == "" {
		return nil, &biz.SunoUpstreamError{StatusCode: http.StatusBadGateway, Code: "upstream_error", Message: "persona response is incomplete"}
	}
	return out.toBiz(), nil
}

// --- /v0/voices* enrolment routes ---

// isVoicePath reports whether a /v0/ path belongs to the voices API.
func isVoicePath(segs []string) bool {
	return len(segs) >= 2 && segs[0] == "v0" && segs[1] == "voices"
}

// forwardVoice serves the /v0/voices* routes that reach Suno synchronously.
// POST /v0/voices/recordings runs asynchronously in the worker via
// UploadVoiceRecording; single-resource reads are answered from local DB.
func (d *sunoOAuthDriver) forwardVoice(ctx context.Context, in biz.SunoUpstreamRequest, segs []string) (*biz.SunoUpstreamResponse, error) {
	switch {
	case in.Method == fhttp.MethodGet && len(segs) == 3 && segs[2] == "phrase":
		return d.handleVoicePhrase(ctx, in)
	case in.Method == fhttp.MethodPost && len(segs) == 3 && segs[2] == "verifications":
		return d.handleVoiceVerification(ctx, in)
	case in.Method == fhttp.MethodPost && len(segs) == 2:
		return d.handleVoiceCreate(ctx, in)
	}
	return v0DriverError(http.StatusNotImplemented, "not_implemented", fmt.Sprintf("oauth driver does not support %s %s", in.Method, in.Path)), nil
}

// voiceUpstreamResponse turns an error from the typed methods into the
// /v0/ error shape, keeping Suno's status, code and message.
func voiceUpstreamResponse(err error) *biz.SunoUpstreamResponse {
	var ue *biz.SunoUpstreamError
	if errors.As(err, &ue) {
		return v0DriverError(ue.StatusCode, ue.Code, ue.Message)
	}
	return v0DriverError(http.StatusBadGateway, "upstream_error", err.Error())
}

// voiceSlotsFull answers with an error response when the account cannot
// hold another voice persona, and nil when it can. The gateway treats the
// error as a reason to try another account, not as an account failure.
func (d *sunoOAuthDriver) voiceSlotsFull(ctx context.Context, in biz.SunoUpstreamRequest) *biz.SunoUpstreamResponse {
	list, err := d.ListVoicePersonas(ctx, in)
	if err != nil {
		return voiceUpstreamResponse(err)
	}
	if list.SlotsFull() {
		return v0DriverError(http.StatusConflict, voiceSlotsFullCode, "The upstream account's voice slots are full")
	}
	return nil
}

// handleVoicePhrase is GET /v0/voices/phrase. The phrase only counts on
// the account that issues it, so an account with no room for the voice must
// not be the one: the gateway then tries another.
func (d *sunoOAuthDriver) handleVoicePhrase(ctx context.Context, in biz.SunoUpstreamRequest) (*biz.SunoUpstreamResponse, error) {
	if full := d.voiceSlotsFull(ctx, in); full != nil {
		return full, nil
	}
	q, _ := url.ParseQuery(in.RawQuery)
	phrase, err := d.GetVoiceVerificationPhrase(ctx, in, q.Get("language"))
	if err != nil {
		return voiceUpstreamResponse(err), nil
	}
	return v0JSONResponse(http.StatusOK, map[string]string{
		"phrase_id":   phrase.PhraseID,
		"phrase_text": phrase.PhraseText,
	}), nil
}

// handleVoiceVerification is POST /v0/voices/verifications. It returns the
// match's state at once; clients follow it through
// GET /v0/voices/verifications.
func (d *sunoOAuthDriver) handleVoiceVerification(ctx context.Context, in biz.SunoUpstreamRequest) (*biz.SunoUpstreamResponse, error) {
	var req struct {
		VoiceRecordingID        string `json:"voice_recording_id"`
		VerificationRecordingID string `json:"verification_recording_id"`
		PhraseID                string `json:"phrase_id"`
	}
	if err := json.Unmarshal(in.Body, &req); err != nil {
		return v0DriverError(http.StatusBadRequest, "invalid_request", "invalid JSON body"), nil
	}
	result, err := d.SubmitVoiceVerification(ctx, in, biz.SunoVoiceVerificationRequest{
		VoiceRecordingID:        req.VoiceRecordingID,
		VerificationRecordingID: req.VerificationRecordingID,
		PhraseID:                req.PhraseID,
	})
	if err != nil {
		return voiceUpstreamResponse(err), nil
	}
	return v0JSONResponse(http.StatusOK, studioVerification{
		ID:                      result.ID,
		Status:                  result.Status,
		RejectionReason:         result.RejectionReason,
		VoiceRecordingID:        result.VoiceRecordingID,
		VerificationRecordingID: result.VerificationRecordingID,
		VerificationPromptText:  result.VerificationPromptText,
	}), nil
}

// handleVoiceCreate is POST /v0/voices. It answers with Suno's persona as
// it is; the gateway replaces the id with its own voice_id.
func (d *sunoOAuthDriver) handleVoiceCreate(ctx context.Context, in biz.SunoUpstreamRequest) (*biz.SunoUpstreamResponse, error) {
	// The request body already uses Suno's field names.
	var req studioCreatePersonaBody
	if err := json.Unmarshal(in.Body, &req); err != nil {
		return v0DriverError(http.StatusBadRequest, "invalid_request", "invalid JSON body"), nil
	}
	persona, err := d.CreateVoicePersona(ctx, in, biz.SunoCreatePersonaRequest{
		Name:             req.Name,
		Description:      req.Description,
		ImageS3ID:        req.ImageS3ID,
		IsPublic:         false,
		PersonaType:      req.PersonaType,
		VoxAudioID:       req.VoxAudioID,
		VocalStartS:      req.VocalStartS,
		VocalEndS:        req.VocalEndS,
		UserInputStyles:  req.UserInputStyles,
		Source:           req.Source,
		SingerSkillLevel: req.SingerSkillLevel,
		IsVoiceRecording: req.IsVoiceRecording,
		VoiceRecordingID: req.VoiceRecordingID,
		VerificationID:   req.VerificationID,
	})
	if err != nil {
		return voiceUpstreamResponse(err), nil
	}
	return v0JSONResponse(http.StatusOK, studioPersona{
		ID:          persona.ID,
		Name:        persona.Name,
		Description: persona.Description,
		PersonaType: persona.PersonaType,
		Source:      persona.Source,
		RootClipID:  persona.RootClipID,
		VocalClipID: persona.VocalClipID,
		VocalStartS: persona.VocalStartS,
		VocalEndS:   persona.VocalEndS,
		ImageURL:    persona.ImageURL,
		IsPublic:    persona.IsPublic,
		IsOwned:     persona.IsOwned,
		IsTrashed:   persona.IsTrashed,
		IsHidden:    persona.IsHidden,
	}), nil
}
