package biz

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

// --- fakes ---

type memVoiceRepo struct {
	// enrol is the enrolment repo an enrolment is closed in.
	enrol     *memVoiceEnrolmentRepo
	mu        sync.Mutex
	voices    map[uuid.UUID]*SunoVoice
	order     []uuid.UUID
	instances []*SunoVoiceInstance
	leases    map[uuid.UUID]time.Time
}

func newMemVoiceRepo() *memVoiceRepo {
	return &memVoiceRepo{voices: map[uuid.UUID]*SunoVoice{}, leases: map[uuid.UUID]time.Time{}}
}

func (r *memVoiceRepo) EnrolVoice(_ context.Context, v *SunoVoice, inst *SunoVoiceInstance, verificationID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	voice := *v
	voice.State = VoiceStateReady
	if voice.CreatedAt.IsZero() {
		voice.CreatedAt = time.Now()
	}
	r.voices[voice.ID] = &voice
	r.order = append(r.order, voice.ID)
	created := *inst
	created.VoiceID = voice.ID
	if created.ID == uuid.Nil {
		created.ID = uuid.New()
	}
	created.Status = VoiceInstanceReady
	r.instances = append(r.instances, &created)
	// The enrolment is over: its recording and verification belong to the
	// voice, and its phrase is consumed.
	for _, rec := range r.enrol.recordings {
		if rec.ID == v.SourceRecordingID {
			id := voice.ID
			rec.VoiceID = &id
		}
	}
	if verification, ok := r.enrol.verifications[verificationID]; ok {
		id := voice.ID
		verification.VoiceID = &id
		delete(r.enrol.phrases, verification.PhraseID)
	}
	return nil
}

func (r *memVoiceRepo) GetVoice(_ context.Context, id uuid.UUID) (*SunoVoice, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	v, ok := r.voices[id]
	if !ok {
		return nil, ErrSunoVoiceNotFound
	}
	cp := *v
	if v.BindLeaseUntil != nil {
		until := *v.BindLeaseUntil
		cp.BindLeaseUntil = &until
	}
	return &cp, nil
}

func (r *memVoiceRepo) ListVoices(_ context.Context) ([]*SunoVoice, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*SunoVoice, 0, len(r.order))
	for i := len(r.order) - 1; i >= 0; i-- {
		cp := *r.voices[r.order[i]]
		out = append(out, &cp)
	}
	return out, nil
}

func (r *memVoiceRepo) SetVoiceError(_ context.Context, id uuid.UUID, message string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	v, ok := r.voices[id]
	if !ok {
		return ErrSunoVoiceNotFound
	}
	v.State, v.ErrorMessage = VoiceStateError, message
	delete(r.leases, id)
	return nil
}

func (r *memVoiceRepo) AcquireBindLease(_ context.Context, id uuid.UUID, now, until time.Time) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if held, ok := r.leases[id]; ok && held.After(now) {
		return false, nil
	}
	r.leases[id] = until
	return true, nil
}

func (r *memVoiceRepo) ReleaseBindLease(_ context.Context, id uuid.UUID, until time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if held, ok := r.leases[id]; ok && held.Equal(until) {
		delete(r.leases, id)
	}
	return nil
}

func (r *memVoiceRepo) ReadyVoiceInstance(_ context.Context, voiceID uuid.UUID) (*SunoVoiceInstance, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := len(r.instances) - 1; i >= 0; i-- {
		if inst := r.instances[i]; inst.VoiceID == voiceID && inst.Status == VoiceInstanceReady {
			return r.copy(inst), nil
		}
	}
	return nil, nil
}

func (r *memVoiceRepo) VoiceInstanceOnAccount(_ context.Context, voiceID, accountID uuid.UUID) (*SunoVoiceInstance, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var best *SunoVoiceInstance
	for _, inst := range r.instances {
		if inst.VoiceID == voiceID && inst.AccountID == accountID && (best == nil || inst.Generation > best.Generation) {
			best = inst
		}
	}
	return r.copy(best), nil
}

func (r *memVoiceRepo) MarkVoiceInstanceUnavailable(_ context.Context, instanceID uuid.UUID, reason string, at time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, inst := range r.instances {
		if inst.ID == instanceID && inst.Status == VoiceInstanceReady {
			inst.Status, inst.UnavailableReason = VoiceInstanceUnavailable, reason
			checked := at
			inst.LastCheckedAt = &checked
		}
	}
	return nil
}

func (r *memVoiceRepo) PublishVoiceInstance(_ context.Context, voiceID, accountID uuid.UUID, nativePersonaID, sourceRecordingID string, at time.Time) (*SunoVoiceInstance, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if v, ok := r.voices[voiceID]; ok {
		v.State, v.ErrorMessage = VoiceStateReady, ""
	}
	generation := 1
	for _, inst := range r.instances {
		if inst.VoiceID == voiceID {
			if inst.Status == VoiceInstanceReady {
				inst.Status, inst.UnavailableReason = VoiceInstanceUnavailable, "superseded"
			}
			if inst.Generation >= generation {
				generation = inst.Generation + 1
			}
		}
	}
	var published *SunoVoiceInstance
	for _, inst := range r.instances {
		if inst.AccountID == accountID && inst.NativePersonaID == nativePersonaID {
			published = inst
		}
	}
	if published == nil {
		published = &SunoVoiceInstance{ID: uuid.New(), AccountID: accountID, NativePersonaID: nativePersonaID}
		r.instances = append(r.instances, published)
	}
	published.VoiceID, published.SourceRecordingID = voiceID, sourceRecordingID
	published.Status, published.UnavailableReason, published.Generation = VoiceInstanceReady, "", generation
	checked := at
	published.LastCheckedAt = &checked
	return r.copy(published), nil
}

func (r *memVoiceRepo) copy(inst *SunoVoiceInstance) *SunoVoiceInstance {
	if inst == nil {
		return nil
	}
	cp := *inst
	if inst.LastCheckedAt != nil {
		at := *inst.LastCheckedAt
		cp.LastCheckedAt = &at
	}
	return &cp
}

// hold simulates another replica holding the voice's rebuild lease.
func (r *memVoiceRepo) hold(id uuid.UUID, for_ time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.leases[id] = time.Now().Add(for_)
}

// instance returns the voice's newest instance on the account.
func (r *memVoiceRepo) instance(voiceID, accountID uuid.UUID) *SunoVoiceInstance {
	inst, _ := r.VoiceInstanceOnAccount(context.Background(), voiceID, accountID)
	return inst
}

type memVoiceEnrolmentRepo struct {
	mu            sync.Mutex
	recordings    map[string]*SunoVoiceRecording
	recordOrder   []string
	phrases       map[string]*SunoVoicePhraseRecord
	phraseOrder   []string
	verifications map[string]*SunoVoiceVerification
}

func newMemVoiceEnrolmentRepo() *memVoiceEnrolmentRepo {
	return &memVoiceEnrolmentRepo{
		recordings:    map[string]*SunoVoiceRecording{},
		phrases:       map[string]*SunoVoicePhraseRecord{},
		verifications: map[string]*SunoVoiceVerification{},
	}
}

func (r *memVoiceEnrolmentRepo) CreateVoiceRecording(_ context.Context, rec *SunoVoiceRecording) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := *rec
	if cp.CreatedAt.IsZero() {
		cp.CreatedAt = time.Now()
	}
	if cp.VoiceID != nil {
		id := *cp.VoiceID
		cp.VoiceID = &id
	}
	if _, ok := r.recordings[cp.ID]; !ok {
		r.recordOrder = append(r.recordOrder, cp.ID)
	}
	r.recordings[cp.ID] = &cp
	return nil
}

func (r *memVoiceEnrolmentRepo) GetVoiceRecording(_ context.Context, id string) (*SunoVoiceRecording, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if rec, ok := r.recordings[id]; ok {
		return rec, nil
	}
	return nil, ErrVoiceRecordingNotFound
}

func (r *memVoiceEnrolmentRepo) LatestOpenSourceVoiceRecording(_ context.Context, apiKeyID uuid.UUID) (*SunoVoiceRecording, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var newest *SunoVoiceRecording
	for _, rec := range r.recordings {
		if rec.APIKeyID == apiKeyID && rec.Kind == VoiceRecordingSource && rec.VoiceID == nil &&
			(newest == nil || rec.CreatedAt.After(newest.CreatedAt)) {
			newest = rec
		}
	}
	if newest == nil {
		return nil, ErrVoiceRecordingNotFound
	}
	return newest, nil
}

func (r *memVoiceEnrolmentRepo) OrphanVoiceRecordings(_ context.Context, before time.Time, limit int) ([]*SunoVoiceRecording, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*SunoVoiceRecording
	for _, id := range r.recordOrder {
		if rec := r.recordings[id]; rec.Kind == VoiceRecordingSource && rec.VoiceID == nil && rec.CreatedAt.Before(before) {
			out = append(out, rec)
		}
	}
	return out, nil
}

func (r *memVoiceEnrolmentRepo) DeleteVoiceRecording(_ context.Context, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.recordings, id)
	return nil
}

func (r *memVoiceEnrolmentRepo) CreateVoicePhrase(_ context.Context, p *SunoVoicePhraseRecord) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := *p
	if cp.CreatedAt.IsZero() {
		cp.CreatedAt = time.Now()
	}
	if _, ok := r.phrases[cp.ID]; !ok {
		r.phraseOrder = append(r.phraseOrder, cp.ID)
	}
	r.phrases[cp.ID] = &cp
	return nil
}

func (r *memVoiceEnrolmentRepo) GetVoicePhrase(_ context.Context, id string) (*SunoVoicePhraseRecord, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if p, ok := r.phrases[id]; ok {
		return p, nil
	}
	return nil, ErrVoicePhraseNotFound
}

func (r *memVoiceEnrolmentRepo) LatestVoicePhrase(_ context.Context, apiKeyID uuid.UUID) (*SunoVoicePhraseRecord, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var newest *SunoVoicePhraseRecord
	for _, p := range r.phrases {
		if p.APIKeyID == apiKeyID && (newest == nil || p.CreatedAt.After(newest.CreatedAt)) {
			newest = p
		}
	}
	return newest, nil
}

func (r *memVoiceEnrolmentRepo) ConsumeVoicePhrase(_ context.Context, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.phrases, id)
	return nil
}

func (r *memVoiceEnrolmentRepo) DeleteVoicePhrasesOlderThan(_ context.Context, cutOff time.Time, limit int) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for id, p := range r.phrases {
		if p.CreatedAt.Before(cutOff) {
			delete(r.phrases, id)
			n++
		}
	}
	return n, nil
}

func (r *memVoiceEnrolmentRepo) CreateVoiceVerification(_ context.Context, v *SunoVoiceVerification) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := *v
	if cp.VoiceID != nil {
		id := *cp.VoiceID
		cp.VoiceID = &id
	}
	r.verifications[cp.ID] = &cp
	return nil
}

func (r *memVoiceEnrolmentRepo) GetVoiceVerification(_ context.Context, id string) (*SunoVoiceVerification, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if v, ok := r.verifications[id]; ok {
		return v, nil
	}
	return nil, ErrVoiceVerificationNotFound
}

func (r *memVoiceEnrolmentRepo) ListVoiceVerifications(_ context.Context, apiKeyID uuid.UUID, limit int) ([]*SunoVoiceVerification, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*SunoVoiceVerification
	for _, v := range r.verifications {
		if v.APIKeyID == apiKeyID {
			out = append(out, v)
		}
	}
	return out, nil
}

func (r *memVoiceEnrolmentRepo) RefreshVoiceVerification(_ context.Context, id, status, rejectionReason string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if v, ok := r.verifications[id]; ok {
		v.Status, v.RejectionReason = status, rejectionReason
	}
	return nil
}

type memVoiceQueue struct {
	mu    sync.Mutex
	binds []SunoVoiceBindPayload
}

func (q *memVoiceQueue) EnqueueVoiceBind(_ context.Context, p SunoVoiceBindPayload, _ time.Duration) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.binds = append(q.binds, p)
	return nil
}

type fakeVoiceCloner struct {
	mu    sync.Mutex
	calls []VoiceSpeechInput
	wav   []byte
	// err is returned once per entry of errs, then on every call.
	errs []error
	err  error
}

func (c *fakeVoiceCloner) Speak(_ context.Context, in VoiceSpeechInput) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	in.Sample = bytes.Clone(in.Sample)
	c.calls = append(c.calls, in)
	if len(c.errs) > 0 {
		err := c.errs[0]
		c.errs = c.errs[1:]
		return nil, err
	}
	if c.err != nil {
		return nil, c.err
	}
	return c.wav, nil
}

func (c *fakeVoiceCloner) Ping(context.Context) error { return nil }

func (c *fakeVoiceCloner) callCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.calls)
}

type fakeAudioConverter struct {
	mu          sync.Mutex
	calls       int
	rangeCalls  int
	wav         []byte
	duration    float64
	detectedExt string
	err         error
	maxSeconds  []float64
	exts        []string
}

func (c *fakeAudioConverter) ToWAV(_ context.Context, _ []byte, ext string, maxSeconds float64) ([]byte, float64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	c.exts = append(c.exts, ext)
	c.maxSeconds = append(c.maxSeconds, maxSeconds)
	if c.err != nil {
		return nil, 0, c.err
	}
	return c.wav, c.duration, nil
}

func (c *fakeAudioConverter) ToWAVRange(_ context.Context, _ []byte, ext string, startSeconds, endSeconds, maxSpanSeconds float64) (*AudioRangeResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	c.rangeCalls++
	c.exts = append(c.exts, ext)
	c.maxSeconds = append(c.maxSeconds, maxSpanSeconds)
	if c.err != nil {
		return nil, c.err
	}
	start := startSeconds
	if start < 0 {
		start = 0
	}
	dur := c.duration
	if endSeconds > start {
		span := min(endSeconds-start, maxSpanSeconds)
		if span < dur {
			dur = span
		}
	}
	if maxSpanSeconds > 0 && dur > maxSpanSeconds {
		dur = maxSpanSeconds
	}
	detected := c.detectedExt
	if detected == "" {
		detected = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(ext)), ".")
	}
	if detected == "" {
		detected = "wav"
	}
	return &AudioRangeResult{
		WAV:           c.wav,
		StartSeconds:  start,
		EndSeconds:    start + dur,
		SliceDuration: dur,
		DetectedExt:   detected,
	}, nil
}

type voiceObjectStore struct {
	mu      sync.Mutex
	objects map[string][]byte
}

func (s *voiceObjectStore) Put(_ context.Context, key string, r io.Reader, _ int64, _ string) (*ObjectInfo, error) {
	b, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.objects[key] = b
	return &ObjectInfo{Key: key, Size: int64(len(b))}, nil
}

func (s *voiceObjectStore) Open(_ context.Context, key string) (io.ReadCloser, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.objects[key]
	if !ok {
		return nil, ErrObjectNotFound
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}

func (s *voiceObjectStore) Stat(_ context.Context, key string) (*ObjectInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if b, ok := s.objects[key]; ok {
		return &ObjectInfo{Key: key, Size: int64(len(b))}, nil
	}
	return nil, ErrObjectNotFound
}

func (s *voiceObjectStore) Delete(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.objects, key)
	return nil
}

func (s *voiceObjectStore) PresignGet(context.Context, string, time.Duration, string) (string, error) {
	return "", errors.New("not supported")
}

func (s *voiceObjectStore) PresignPut(context.Context, string, time.Duration) (string, error) {
	return "", errors.New("not supported")
}

// fakeVoiceDriver is a driver with voice support whose Suno answers are
// scripted. Accounts are told apart by their access token.
type fakeVoiceDriver struct {
	caps map[SunoCapability]bool

	personas     *SunoPersonaList
	fullSlots    map[string]bool // token -> no room for another voice
	persona      *SunoPersona
	phrase       *SunoVoicePhrase
	match        func(token string, attempt int) *SunoVoiceVerificationResult
	stemFailures map[string]error // token -> error for the first stem request

	mu            sync.Mutex
	calls         []string
	tokens        []string
	languages     []string // the language of each phrase request
	uploads       []SunoVoiceRecordingUpload
	verifications []SunoVoiceVerificationRequest
	creates       []SunoCreatePersonaRequest
	forwarded     []SunoUpstreamRequest
}

func newFakeVoiceDriver() *fakeVoiceDriver {
	return &fakeVoiceDriver{
		caps: map[SunoCapability]bool{
			SunoCapAudio: true, SunoCapVoiceRead: true, SunoCapVoiceEnroll: true, SunoCapVoiceGenerate: true,
		},
		fullSlots: map[string]bool{},
		phrase:    &SunoVoicePhrase{PhraseID: "phrase-1", PhraseText: "read this phrase aloud"},
		match:     func(string, int) *SunoVoiceVerificationResult { return approvedMatch("ver-1") },
	}
}

func approvedMatch(id string) *SunoVoiceVerificationResult {
	return &SunoVoiceVerificationResult{ID: id, Status: "approved", VerificationPromptText: "read this phrase aloud"}
}

func (d *fakeVoiceDriver) record(name string, in SunoUpstreamRequest) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls = append(d.calls, name)
	d.tokens = append(d.tokens, in.AccessToken)
}

func (d *fakeVoiceDriver) tokensFor(name string) []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []string
	for i, call := range d.calls {
		if call == name {
			out = append(out, d.tokens[i])
		}
	}
	return out
}

func (d *fakeVoiceDriver) callCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.calls)
}

func (d *fakeVoiceDriver) AuthType() string               { return SunoAuthTypeOAuth }
func (d *fakeVoiceDriver) Supports(c SunoCapability) bool { return d.caps[c] }

// Forward serves /v0/voices* from the typed voice calls, as the oauth driver
// does; any other path answers like a submitted clip.
func (d *fakeVoiceDriver) Forward(ctx context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
	d.mu.Lock()
	d.forwarded = append(d.forwarded, req)
	d.mu.Unlock()

	segs := strings.Split(strings.Trim(req.Path, "/"), "/")
	if len(segs) < 2 || segs[0] != "v0" || segs[1] != "voices" {
		return &SunoUpstreamResponse{StatusCode: http.StatusOK, ContentType: "application/json", Body: []byte(`{"id":"clip-1","status":"submitted"}`)}, nil
	}
	q, _ := url.ParseQuery(req.RawQuery)
	switch {
	case req.Method == http.MethodPost && segs[len(segs)-1] == "recordings":
		return d.forwardRecording(ctx, req, q)
	case req.Method == http.MethodGet && segs[len(segs)-1] == "phrase":
		if full := d.slotsFull(req); full != nil {
			return full, nil
		}
		phrase, err := d.GetVoiceVerificationPhrase(ctx, req, q.Get("language"))
		if err != nil {
			return fakeVoiceError(err), nil
		}
		return fakeVoiceJSON(http.StatusOK, map[string]string{"phrase_id": phrase.PhraseID, "phrase_text": phrase.PhraseText}), nil
	case req.Method == http.MethodPost && segs[len(segs)-1] == "verifications":
		return d.forwardVerification(ctx, req)
	case req.Method == http.MethodPost && len(segs) == 2:
		return d.forwardCreate(ctx, req)
	}
	return fakeVoiceJSON(http.StatusNotImplemented, map[string]string{"code": "not_implemented", "error": "not supported"}), nil
}

func fakeVoiceJSON(status int, payload any) *SunoUpstreamResponse {
	body, _ := json.Marshal(payload)
	return &SunoUpstreamResponse{StatusCode: status, ContentType: "application/json", Body: body}
}

// fakeVoiceError turns a typed call's error into the /v0/ error shape.
func fakeVoiceError(err error) *SunoUpstreamResponse {
	var ue *SunoUpstreamError
	if errors.As(err, &ue) {
		return fakeVoiceJSON(ue.StatusCode, map[string]string{"error": ue.Message, "code": ue.Code})
	}
	return fakeVoiceJSON(http.StatusBadGateway, map[string]string{"error": err.Error(), "code": "upstream_error"})
}

// slotsFull answers for an account that cannot hold another voice.
func (d *fakeVoiceDriver) slotsFull(in SunoUpstreamRequest) *SunoUpstreamResponse {
	list, err := d.ListVoicePersonas(context.Background(), in)
	if err != nil {
		return fakeVoiceError(err)
	}
	if list.SlotsFull() {
		return fakeVoiceJSON(http.StatusConflict, map[string]string{"error": "The upstream account's voice slots are full", "code": voiceSlotsFullCode})
	}
	return nil
}

func (d *fakeVoiceDriver) forwardRecording(_ context.Context, in SunoUpstreamRequest, q url.Values) (*SunoUpstreamResponse, error) {
	verification := q.Get("recording_type") == "verification"
	if !verification {
		if full := d.slotsFull(in); full != nil {
			return full, nil
		}
	}
	start, _ := strconv.ParseFloat(q.Get("vocal_start_s"), 64)
	end, _ := strconv.ParseFloat(q.Get("vocal_end_s"), 64)
	ext := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(q.Get("extension"))), ".")
	if ext == "" {
		ext = "wav"
	}
	prefix := "persona-preview"
	if verification {
		prefix = "verification"
	}
	clip, err := d.UploadVoiceRecording(context.Background(), in, SunoVoiceRecordingUpload{
		Audio: in.Body, Extension: ext, Filename: prefix + "-" + strconv.FormatInt(time.Now().UnixMilli(), 10) + "." + ext,
		VocalStartS: start, VocalEndS: end, Verification: verification,
	})
	if err != nil {
		return fakeVoiceError(err), nil
	}
	if clip.Failed() {
		return fakeVoiceJSON(http.StatusUnprocessableEntity, map[string]string{"code": "voice_recording_failed", "error": "Suno could not process the recording"}), nil
	}
	status := "processing"
	if clip.Ready() {
		status = "complete"
	} else if clip.Failed() {
		status = "error"
	}
	return fakeVoiceJSON(http.StatusOK, map[string]any{
		"id": clip.ID, "status": status, "source_clip_id": clip.SourceClipID,
		"voice_recording_id": clip.VoiceRecordingID, "vocal_start_s": clip.VocalStartS,
		"vocal_end_s": clip.VocalEndS, "vocal_audio_url": clip.VocalAudioURL,
	}), nil
}

func (d *fakeVoiceDriver) forwardVerification(_ context.Context, in SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
	var body struct {
		VoiceRecordingID        string `json:"voice_recording_id"`
		VerificationRecordingID string `json:"verification_recording_id"`
		PhraseID                string `json:"phrase_id"`
	}
	_ = json.Unmarshal(in.Body, &body)
	result, err := d.SubmitVoiceVerification(context.Background(), in, SunoVoiceVerificationRequest{
		VoiceRecordingID: body.VoiceRecordingID, VerificationRecordingID: body.VerificationRecordingID, PhraseID: body.PhraseID,
	})
	if err != nil {
		return fakeVoiceError(err), nil
	}
	return fakeVoiceJSON(http.StatusOK, map[string]string{
		"id": result.ID, "status": result.Status, "rejection_reason": result.RejectionReason,
		"voice_recording_id": result.VoiceRecordingID, "verification_recording_id": result.VerificationRecordingID,
		"verification_prompt_text": result.VerificationPromptText,
	}), nil
}

func (d *fakeVoiceDriver) forwardCreate(_ context.Context, in SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
	// The body is the client's, completed by the gateway, in Suno's names.
	var body struct {
		Name             string  `json:"name"`
		Description      string  `json:"description"`
		PersonaType      string  `json:"persona_type"`
		VoxAudioID       string  `json:"vox_audio_id"`
		VocalStartS      float64 `json:"vocal_start_s"`
		VocalEndS        float64 `json:"vocal_end_s"`
		Source           string  `json:"source"`
		IsVoiceRecording bool    `json:"is_voice_recording"`
		VoiceRecordingID string  `json:"voice_recording_id"`
		VerificationID   string  `json:"verification_id"`
	}
	if err := json.Unmarshal(in.Body, &body); err != nil {
		return fakeVoiceJSON(http.StatusBadRequest, map[string]string{"code": "invalid_request", "error": "invalid JSON body"}), nil
	}
	create := SunoCreatePersonaRequest{
		Name: body.Name, Description: body.Description, PersonaType: body.PersonaType, VoxAudioID: body.VoxAudioID,
		VocalStartS: body.VocalStartS, VocalEndS: body.VocalEndS, Source: body.Source,
		IsVoiceRecording: body.IsVoiceRecording, VoiceRecordingID: body.VoiceRecordingID, VerificationID: body.VerificationID,
	}
	if create.PersonaType == "" {
		create.PersonaType = "vox"
	}
	if create.Source == "" {
		create.Source = "random_song"
	}
	if !create.IsVoiceRecording && create.VoiceRecordingID != "" {
		create.IsVoiceRecording = true
	}
	persona, err := d.CreateVoicePersona(context.Background(), in, create)
	if err != nil {
		return fakeVoiceError(err), nil
	}
	return fakeVoiceJSON(http.StatusOK, map[string]any{
		"id": persona.ID, "name": persona.Name, "description": persona.Description,
		"persona_type": persona.PersonaType, "source": persona.Source, "is_owned": true, "is_public": false,
	}), nil
}

func (d *fakeVoiceDriver) ListVoicePersonas(_ context.Context, in SunoUpstreamRequest) (*SunoPersonaList, error) {
	d.record("personas", in)
	if d.fullSlots[in.AccessToken] {
		return &SunoPersonaList{VoicePersonaCount: 5, MaxVoicePersonas: 5}, nil
	}
	if d.personas != nil {
		return d.personas, nil
	}
	return &SunoPersonaList{}, nil
}

func (d *fakeVoiceDriver) GetVoicePersona(_ context.Context, in SunoUpstreamRequest, personaID string) (*SunoPersona, error) {
	d.record("get-persona", in)
	if d.persona != nil && d.persona.ID == personaID {
		return d.persona, nil
	}
	return nil, &SunoUpstreamError{StatusCode: http.StatusNotFound, Code: "not_found", Message: "persona not found"}
}

func (d *fakeVoiceDriver) GetVoiceVerificationPhrase(_ context.Context, in SunoUpstreamRequest, language string) (*SunoVoicePhrase, error) {
	d.record("phrase", in)
	d.mu.Lock()
	d.languages = append(d.languages, language)
	d.mu.Unlock()
	return d.phrase, nil
}

func (d *fakeVoiceDriver) UploadVoiceRecording(_ context.Context, in SunoUpstreamRequest, req SunoVoiceRecordingUpload) (*SunoProcessedVoice, error) {
	d.record("upload", in)
	d.mu.Lock()
	d.uploads = append(d.uploads, req)
	n := len(d.uploads)
	stemErr := d.stemFailures[in.AccessToken]
	delete(d.stemFailures, in.AccessToken)
	d.mu.Unlock()
	if stemErr != nil {
		return nil, stemErr
	}
	return &SunoProcessedVoice{
		ID:               fmt.Sprintf("clip-%d", n),
		Status:           "complete",
		VoiceRecordingID: fmt.Sprintf("rec-%d", n),
		VocalStartS:      req.VocalStartS,
		VocalEndS:        req.VocalEndS,
	}, nil
}

func (d *fakeVoiceDriver) SubmitVoiceVerification(_ context.Context, in SunoUpstreamRequest, req SunoVoiceVerificationRequest) (*SunoVoiceVerificationResult, error) {
	d.record("verify", in)
	d.mu.Lock()
	d.verifications = append(d.verifications, req)
	n := len(d.verifications)
	d.mu.Unlock()
	return d.match(in.AccessToken, n), nil
}

func (d *fakeVoiceDriver) GetVoiceVerification(_ context.Context, in SunoUpstreamRequest, _ string) (*SunoVoiceVerificationResult, error) {
	d.record("get-verification", in)
	return d.match(in.AccessToken, 1), nil
}

func (d *fakeVoiceDriver) CreateVoicePersona(_ context.Context, in SunoUpstreamRequest, req SunoCreatePersonaRequest) (*SunoPersona, error) {
	d.record("create-persona", in)
	d.mu.Lock()
	d.creates = append(d.creates, req)
	n := len(d.creates)
	d.mu.Unlock()
	return &SunoPersona{ID: fmt.Sprintf("persona-%d", n), Name: req.Name, Source: req.Source}, nil
}

// --- fixture ---

type voiceFixture struct {
	*gatewayFixture
	voices     *memVoiceRepo
	enrolments *memVoiceEnrolmentRepo
	queue      *memVoiceQueue
	cloner     *fakeVoiceCloner
	audio      *fakeAudioConverter
	store      *voiceObjectStore
	driver     *fakeVoiceDriver
	voiceUC    *SunoVoiceUsecase
}

// newVoiceFixture wires the gateway to a voice usecase backed by fakes.
func newVoiceFixture(t *testing.T) *voiceFixture {
	t.Helper()
	g := newGatewayFixture()
	driver := newFakeVoiceDriver()
	voices := newMemVoiceRepo()
	enrol := newMemVoiceEnrolmentRepo()
	voices.enrol = enrol
	queue := &memVoiceQueue{}
	cloner := &fakeVoiceCloner{wav: []byte("synthesized phrase wav")}
	audio := &fakeAudioConverter{wav: []byte("converted sample wav"), duration: 12}
	store := &voiceObjectStore{objects: map[string][]byte{}}
	uc := NewSunoGatewayUsecase(g.keyUC, g.keyRepo, g.accRepo, g.stateRepo, g.resRepo, g.logRepo, g.tokens, nil, nil, []SunoDriver{driver})
	voiceUC := NewSunoVoiceUsecase(voices, enrol, g.keyRepo, g.accRepo, g.stateRepo, g.tokens, nil, store, []SunoDriver{driver}, cloner, audio, queue, g.logRepo)
	uc.UseVoices(voiceUC)
	return &voiceFixture{
		gatewayFixture: &gatewayFixture{
			keyRepo: g.keyRepo, keyUC: g.keyUC, accRepo: g.accRepo, stateRepo: g.stateRepo,
			resRepo: g.resRepo, logRepo: g.logRepo, tokens: g.tokens, uc: uc,
		},
		voices: voices, enrolments: enrol, queue: queue, cloner: cloner, audio: audio, store: store,
		driver: driver, voiceUC: voiceUC,
	}
}

func (f *voiceFixture) call(t *testing.T, rawKey string, route *SunoGatewayRoute, method, path string, body []byte) *SunoGatewayResponse {
	t.Helper()
	return f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method:      method,
		Path:        path,
		Body:        body,
		ContentType: "application/octet-stream",
		BearerToken: rawKey,
		Route:       route,
	})
}

func voiceRoute(step string, capability SunoCapability) *SunoGatewayRoute {
	return &SunoGatewayRoute{Operation: VoiceOperationEnroll, VoiceStep: step, Capability: capability, AffinityMode: AffinityNone}
}

func voicePhraseRoute(language, recordingID string) *SunoGatewayRoute {
	route := voiceRoute(VoiceStepPhrase, SunoCapVoiceEnroll)
	route.VoiceLanguage = language
	route.VoiceSourceRecordingID = recordingID
	return route
}

func voiceRecordingRoute(params SunoVoiceRecordingParams) *SunoGatewayRoute {
	route := voiceRoute(VoiceStepRecording, SunoCapVoiceEnroll)
	route.VoiceRecording = params
	return route
}

func generateWithVoiceRoute(voiceID string) *SunoGatewayRoute {
	return &SunoGatewayRoute{
		Operation:       "generate",
		Capability:      SunoCapVoiceGenerate,
		AffinityMode:    AffinityRequired,
		AffinityType:    SunoResourceVoice,
		AffinityID:      voiceID,
		EmitsType:       SunoResourceClip,
		TracksAsyncClip: true,
	}
}

func decodeVoiceBody(t *testing.T, resp *SunoGatewayResponse) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(resp.Body, &out); err != nil {
		t.Fatalf("response is not a JSON object: %v (%s)", err, resp.Body)
	}
	return out
}

func (f *voiceFixture) usageOperations() []string {
	var out []string
	for _, l := range f.logRepo.logs {
		out = append(out, l.Operation)
	}
	return out
}

// enrol walks the whole flow with the phrase fetched first, and returns the
// voice it created and the key's raw token.
func (f *voiceFixture) enrol(t *testing.T, rawKey string, language string) (*SunoVoice, string) {
	t.Helper()
	steps := []struct {
		route  *SunoGatewayRoute
		method string
		path   string
		body   []byte
	}{
		{voicePhraseRoute(language, ""), http.MethodGet, "/v0/voices/phrase", nil},
		{voiceRecordingRoute(SunoVoiceRecordingParams{Ext: ".mp3"}), http.MethodPost, "/v0/voices/recordings", []byte("mp3 bytes")},
		{voiceRecordingRoute(SunoVoiceRecordingParams{Verification: true, Ext: ".m4a"}), http.MethodPost, "/v0/voices/recordings", []byte("m4a bytes")},
	}
	for _, step := range steps {
		if resp := f.call(t, rawKey, step.route, step.method, step.path, step.body); resp.StatusCode != http.StatusOK {
			t.Fatalf("%s %s: %d %s", step.method, step.path, resp.StatusCode, resp.Body)
		}
	}
	resp := f.call(t, rawKey, voiceRoute(VoiceStepVerify, SunoCapVoiceEnroll), http.MethodPost, "/v0/voices/verifications",
		[]byte(`{"voice_recording_id":"rec-1","verification_recording_id":"rec-2","phrase_id":"phrase-1"}`))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("verify: %d %s", resp.StatusCode, resp.Body)
	}
	resp = f.call(t, rawKey, voiceRoute(VoiceStepCreate, SunoCapVoiceEnroll), http.MethodPost, "/v0/voices",
		[]byte(`{"voice_recording_id":"rec-1","verification_id":"ver-1","name":"My voice","language":"`+language+`"}`))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create: %d %s", resp.StatusCode, resp.Body)
	}
	voiceID, _ := decodeVoiceBody(t, resp)["id"].(string)
	id := uuid.MustParse(voiceID)
	voice, err := f.voices.GetVoice(context.Background(), id)
	if err != nil {
		t.Fatalf("voice %s was not stored: %v", voiceID, err)
	}
	return voice, voiceID
}

// --- enrolment ---

// The phrase may be fetched before anything is uploaded. The account that
// issues it is then the enrolment's: every later step goes there.
func TestVoiceEnrolmentPhraseFirstKeepsOneAccount(t *testing.T) {
	f := newVoiceFixture(t)
	rawKey, key := f.addKey(t, "keyA", SunoKeyBillingCalls, nil)
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	f.addAccount(t, "acc2", 2, "tok2")

	resp := f.call(t, rawKey, voicePhraseRoute("en", ""), http.MethodGet, "/v0/voices/phrase", nil)
	if body := decodeVoiceBody(t, resp); resp.StatusCode != http.StatusOK || body["phrase_id"] != "phrase-1" {
		t.Fatalf("phrase: %d %s", resp.StatusCode, resp.Body)
	}
	// Nothing is uploaded yet, so the pool picked the account, and the
	// gateway remembers it issued the phrase.
	if tokens := f.driver.tokensFor("personas"); len(tokens) != 1 || tokens[0] != "tok1" {
		t.Fatalf("phrase was asked for with tokens %v, want the first account's", tokens)
	}
	phrase, err := f.enrolments.GetVoicePhrase(context.Background(), "phrase-1")
	if err != nil || phrase.AccountID != a1.ID || phrase.Language != "en" || phrase.PhraseText != "read this phrase aloud" {
		t.Fatalf("phrase record = %+v, %v; want the text and account a1 in English", phrase, err)
	}

	// The source recording follows the phrase.
	resp = f.call(t, rawKey, voiceRecordingRoute(SunoVoiceRecordingParams{Ext: ".mp3"}), http.MethodPost, "/v0/voices/recordings", []byte("mp3 bytes"))
	if body := decodeVoiceBody(t, resp); resp.StatusCode != http.StatusOK || body["voice_recording_id"] != "rec-1" {
		t.Fatalf("source recording: %d %s", resp.StatusCode, resp.Body)
	}
	if f.audio.calls != 1 || f.audio.exts[0] != ".mp3" || f.audio.maxSeconds[0] != VoiceVocalMaxSeconds {
		t.Fatalf("converter calls = %+v; want one conversion of the .mp3, capped at 30 s", f.audio)
	}
	upload := f.driver.uploads[0]
	if string(upload.Audio) != "mp3 bytes" || upload.Extension != "mp3" || upload.Verification || upload.VocalStartS != 0 || upload.VocalEndS != 12 ||
		!strings.HasPrefix(upload.Filename, "persona-preview-") || !strings.HasSuffix(upload.Filename, ".mp3") {
		t.Fatalf("source upload = %+v; want the original mp3 bytes forwarded verbatim, vocals 0..12 s", upload)
	}
	rec, err := f.enrolments.GetVoiceRecording(context.Background(), "rec-1")
	if err != nil || rec.Kind != VoiceRecordingSource || rec.AccountID != a1.ID || rec.APIKeyID != key.ID ||
		rec.ProcessedClipID != "clip-1" || rec.SampleObjectKey != VoiceSampleObjectKey("rec-1") {
		t.Fatalf("recording record = %+v, %v", rec, err)
	}
	if sample, err := f.store.Open(context.Background(), VoiceSampleObjectKey("rec-1")); err != nil {
		t.Fatalf("the sample was not kept: %v", err)
	} else if b, _ := io.ReadAll(sample); string(b) != "converted sample wav" {
		t.Fatalf("kept sample = %q", b)
	}

	// The recording of the phrase joins the enrolment and is not kept.
	resp = f.call(t, rawKey, voiceRecordingRoute(SunoVoiceRecordingParams{Verification: true, Ext: ".m4a"}), http.MethodPost, "/v0/voices/recordings", []byte("m4a bytes"))
	if body := decodeVoiceBody(t, resp); resp.StatusCode != http.StatusOK || body["voice_recording_id"] != "rec-2" {
		t.Fatalf("verification recording: %d %s", resp.StatusCode, resp.Body)
	}
	if upload := f.driver.uploads[1]; !upload.Verification || !strings.HasPrefix(upload.Filename, "verification-") {
		t.Fatalf("verification upload = %+v", upload)
	}
	if _, err := f.enrolments.GetVoiceRecording(context.Background(), "rec-2"); !errors.Is(err, ErrVoiceRecordingNotFound) {
		t.Fatalf("a verification recording must not be kept, got err=%v", err)
	}

	// The match names both recordings and the phrase.
	resp = f.call(t, rawKey, voiceRoute(VoiceStepVerify, SunoCapVoiceEnroll), http.MethodPost, "/v0/voices/verifications",
		[]byte(`{"voice_recording_id":"rec-1","verification_recording_id":"rec-2","phrase_id":"phrase-1"}`))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("verify: %d %s", resp.StatusCode, resp.Body)
	}
	if match := f.driver.verifications[0]; match.VoiceRecordingID != "rec-1" || match.VerificationRecordingID != "rec-2" || match.PhraseID != "phrase-1" {
		t.Fatalf("submitted match = %+v", match)
	}
	verification, err := f.enrolments.GetVoiceVerification(context.Background(), "ver-1")
	if err != nil || verification.AccountID != a1.ID || verification.Status != VoiceVerificationApproved ||
		verification.PhraseID != "phrase-1" || verification.PhraseText != "read this phrase aloud" {
		t.Fatalf("verification record = %+v, %v", verification, err)
	}

	// The voice gets the gateway's own ID, which outlives the account.
	resp = f.call(t, rawKey, voiceRoute(VoiceStepCreate, SunoCapVoiceEnroll), http.MethodPost, "/v0/voices",
		[]byte(`{"voice_recording_id":"rec-1","verification_id":"ver-1","name":"My voice","language":"en"}`))
	body := decodeVoiceBody(t, resp)
	if resp.StatusCode != http.StatusOK || body["id"] == "persona-1" || body["id"] == "" {
		t.Fatalf("create: %d %s", resp.StatusCode, resp.Body)
	}
	for key_, want := range map[string]any{"status": "ready", "language": "en", "is_owned": true, "is_public": false, "source": "recording"} {
		if body[key_] != want {
			t.Errorf("created voice %s = %v, want %v", key_, body[key_], want)
		}
	}
	created := f.driver.creates[0]
	if created.Name != "My voice" || created.VoxAudioID != "clip-1" || created.VocalStartS != 0 || created.VocalEndS != 12 ||
		created.VoiceRecordingID != "rec-1" || created.VerificationID != "ver-1" || !created.IsVoiceRecording {
		t.Errorf("persona request = %+v; want the recording's details filled in", created)
	}
	voiceID := uuid.MustParse(body["id"].(string))
	voice, err := f.voices.GetVoice(context.Background(), voiceID)
	if err != nil || voice.Name != "My voice" || voice.Language != "en" || voice.SourceRecordingID != "rec-1" || voice.APIKeyID != key.ID {
		t.Fatalf("voice record = %+v, %v", voice, err)
	}
	instance := f.voices.instance(voiceID, a1.ID)
	if instance == nil || instance.NativePersonaID != "persona-1" || instance.Generation != 1 || instance.SourceRecordingID != "rec-1" {
		t.Fatalf("instance = %+v; want the persona ready on a1", instance)
	}
	if rec, _ := f.enrolments.GetVoiceRecording(context.Background(), "rec-1"); rec.VoiceID == nil || *rec.VoiceID != voiceID {
		t.Errorf("the source recording does not know its voice")
	}
	if v, _ := f.enrolments.GetVoiceVerification(context.Background(), "ver-1"); v.VoiceID == nil || *v.VoiceID != voiceID {
		t.Errorf("the verification does not know its voice")
	}
	if _, err := f.enrolments.GetVoicePhrase(context.Background(), "phrase-1"); !errors.Is(err, ErrVoicePhraseNotFound) {
		t.Errorf("the phrase must be forgotten once the voice exists: %v", err)
	}
	// Every step reached Suno on the one account.
	for i, name := range f.driver.calls {
		if f.driver.tokens[i] != "tok1" {
			t.Errorf("call %d (%s) used token %q", i, name, f.driver.tokens[i])
		}
	}
	for _, op := range f.usageOperations() {
		if op != VoiceOperationEnroll {
			t.Errorf("usage log operation = %q, want %q", op, VoiceOperationEnroll)
		}
	}
}

// The source recording may come first; the phrase then follows it.
func TestVoiceEnrolmentSourceFirstKeepsOneAccount(t *testing.T) {
	f := newVoiceFixture(t)
	rawKey, _ := f.addKey(t, "keyA", SunoKeyBillingCalls, nil)
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	f.addAccount(t, "acc2", 2, "tok2")

	resp := f.call(t, rawKey, voiceRecordingRoute(SunoVoiceRecordingParams{Ext: ".mp3"}), http.MethodPost, "/v0/voices/recordings", []byte("mp3 bytes"))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("source recording: %d %s", resp.StatusCode, resp.Body)
	}
	if tokens := f.driver.tokensFor("upload"); len(tokens) != 1 || tokens[0] != "tok1" {
		t.Fatalf("the pool did not take the first account: %v", tokens)
	}
	resp = f.call(t, rawKey, voicePhraseRoute("", ""), http.MethodGet, "/v0/voices/phrase", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("phrase: %d %s", resp.StatusCode, resp.Body)
	}
	phrase, _ := f.enrolments.GetVoicePhrase(context.Background(), "phrase-1")
	if phrase == nil || phrase.AccountID != a1.ID || phrase.Language != "zh" {
		t.Fatalf("phrase record = %+v; want it issued by the source recording's account, in the default language", phrase)
	}
	for i, name := range f.driver.calls {
		if f.driver.tokens[i] != "tok1" {
			t.Errorf("call %d (%s) used token %q", i, name, f.driver.tokens[i])
		}
	}
}

// A named source recording settles the account of the phrase, and of a
// verification recording, whatever else the key has done.
func TestVoiceEnrolmentNamedRecordingWins(t *testing.T) {
	f := newVoiceFixture(t)
	rawKey, key := f.addKey(t, "keyA", SunoKeyBillingCalls, nil)
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	a2 := f.addAccount(t, "acc2", 2, "tok2")

	// An older phrase of the same key, issued by the first account.
	_ = f.enrolments.CreateVoicePhrase(context.Background(), &SunoVoicePhraseRecord{ID: "phrase-old", AccountID: a1.ID, APIKeyID: key.ID, PhraseText: "old"})
	_ = f.enrolments.CreateVoiceRecording(context.Background(), &SunoVoiceRecording{ID: "rec-a2", AccountID: a2.ID, APIKeyID: key.ID, Kind: VoiceRecordingSource, CreatedAt: time.Now().Add(-time.Second)})

	resp := f.call(t, rawKey, voicePhraseRoute("", "rec-a2"), http.MethodGet, "/v0/voices/phrase", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("phrase: %d %s", resp.StatusCode, resp.Body)
	}
	if tokens := f.driver.tokensFor("phrase"); len(tokens) != 1 || tokens[0] != "tok2" {
		t.Fatalf("phrase tokens = %v, want the named recording's account", tokens)
	}
	resp = f.call(t, rawKey, voiceRecordingRoute(SunoVoiceRecordingParams{Verification: true, SourceRecordingID: "rec-a2"}), http.MethodPost, "/v0/voices/recordings", []byte("m4a bytes"))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("verification recording: %d %s", resp.StatusCode, resp.Body)
	}
	if tokens := f.driver.tokensFor("upload"); len(tokens) != 1 || tokens[0] != "tok2" {
		t.Fatalf("upload tokens = %v, want the named recording's account", tokens)
	}
}

// A phrase issued for another account than the source recording could never
// be verified: Suno would only call it expired. The gateway says why.
func TestVoiceVerifyRefusesForeignPhrase(t *testing.T) {
	f := newVoiceFixture(t)
	rawKey, key := f.addKey(t, "keyA", SunoKeyBillingCalls, nil)
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	a2 := f.addAccount(t, "acc2", 2, "tok2")
	_ = f.enrolments.CreateVoiceRecording(context.Background(), &SunoVoiceRecording{ID: "rec-a2", AccountID: a2.ID, APIKeyID: key.ID, Kind: VoiceRecordingSource})
	_ = f.enrolments.CreateVoicePhrase(context.Background(), &SunoVoicePhraseRecord{ID: "phrase-a1", AccountID: a1.ID, APIKeyID: key.ID, PhraseText: "x"})

	resp := f.call(t, rawKey, voiceRoute(VoiceStepVerify, SunoCapVoiceEnroll), http.MethodPost, "/v0/voices/verifications",
		[]byte(`{"voice_recording_id":"rec-a2","verification_recording_id":"rec-9","phrase_id":"phrase-a1"}`))
	body := decodeVoiceBody(t, resp)
	if resp.StatusCode != http.StatusConflict || body["code"] != "phrase_account_mismatch" {
		t.Fatalf("verify: %d %s; want 409 phrase_account_mismatch", resp.StatusCode, resp.Body)
	}
	if !strings.Contains(body["error"].(string), "voice_recording_id") {
		t.Errorf("the error does not tell the client how to recover: %v", body["error"])
	}
	if len(f.driver.verifications) != 0 {
		t.Fatalf("the mismatched match reached Suno: %+v", f.driver.verifications)
	}
}

// A phrase or recording the client names but the gateway never saw is a
// 404, not a Suno call.
func TestVoiceEnrolmentUnknownRecording(t *testing.T) {
	f := newVoiceFixture(t)
	rawKey, _ := f.addKey(t, "keyA", SunoKeyBillingCalls, nil)
	f.addAccount(t, "acc1", 1, "tok1")

	resp := f.call(t, rawKey, voicePhraseRoute("", "rec-nope"), http.MethodGet, "/v0/voices/phrase", nil)
	if body := decodeVoiceBody(t, resp); resp.StatusCode != http.StatusNotFound || body["code"] != "not_found" {
		t.Fatalf("phrase: %d %s; want 404", resp.StatusCode, resp.Body)
	}
	resp = f.call(t, rawKey, voiceRoute(VoiceStepCreate, SunoCapVoiceEnroll), http.MethodPost, "/v0/voices",
		[]byte(`{"voice_recording_id":"rec-nope","verification_id":"ver-1","name":"x"}`))
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("create: %d %s; want 404", resp.StatusCode, resp.Body)
	}
	if f.driver.callCount() != 0 {
		t.Fatalf("unknown records reached Suno: %v", f.driver.calls)
	}
}

// An account with no room for another voice is skipped, for the phrase as
// for the source recording, without being held against it.
func TestVoiceEnrolmentFullSlotsTryNextAccount(t *testing.T) {
	f := newVoiceFixture(t)
	rawKey, _ := f.addKey(t, "keyA", SunoKeyBillingCalls, nil)
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	a2 := f.addAccount(t, "acc2", 2, "tok2")
	f.driver.fullSlots["tok1"] = true

	resp := f.call(t, rawKey, voicePhraseRoute("", ""), http.MethodGet, "/v0/voices/phrase", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("phrase: %d %s", resp.StatusCode, resp.Body)
	}
	if tokens := f.driver.tokensFor("phrase"); len(tokens) != 1 || tokens[0] != "tok2" {
		t.Fatalf("phrase tokens = %v, want the second account's", tokens)
	}
	if phrase, _ := f.enrolments.GetVoicePhrase(context.Background(), "phrase-1"); phrase == nil || phrase.AccountID != a2.ID {
		t.Fatalf("phrase record = %+v; want the second account", phrase)
	}

	resp = f.call(t, rawKey, voiceRecordingRoute(SunoVoiceRecordingParams{Ext: ".mp3"}), http.MethodPost, "/v0/voices/recordings", []byte("mp3 bytes"))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("source recording: %d %s", resp.StatusCode, resp.Body)
	}
	// The phrase pinned the enrolment to the second account, so the first
	// was not even asked.
	if tokens := f.driver.tokensFor("upload"); len(tokens) != 1 || tokens[0] != "tok2" {
		t.Fatalf("upload tokens = %v, want the second account's", tokens)
	}
	if acc, _ := f.accRepo.Get(context.Background(), a1.ID); acc.CooldownUntil != nil {
		t.Fatalf("the full account was cooled down until %v", acc.CooldownUntil)
	}

	// With every account full the client learns that.
	f.driver.fullSlots["tok2"] = true
	resp = f.call(t, rawKey, voiceRecordingRoute(SunoVoiceRecordingParams{Ext: ".mp3"}), http.MethodPost, "/v0/voices/recordings", []byte("mp3 bytes"))
	if body := decodeVoiceBody(t, resp); resp.StatusCode != http.StatusConflict || body["code"] != "voice_slots_full" {
		t.Fatalf("recording: %d %s; want 409 voice_slots_full", resp.StatusCode, resp.Body)
	}
}

// A finished enrolment does not hold the key to its account: the next one
// may go wherever there is room.
func TestVoiceEnrolmentStartsFreshAfterAVoice(t *testing.T) {
	f := newVoiceFixture(t)
	rawKey, _ := f.addKey(t, "keyA", SunoKeyBillingCalls, nil)
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	a2 := f.addAccount(t, "acc2", 2, "tok2")
	f.enrol(t, rawKey, "en")

	f.driver.fullSlots["tok1"] = true
	resp := f.call(t, rawKey, voicePhraseRoute("en", ""), http.MethodGet, "/v0/voices/phrase", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("phrase: %d %s", resp.StatusCode, resp.Body)
	}
	if phrase, _ := f.enrolments.GetVoicePhrase(context.Background(), "phrase-1"); phrase == nil || phrase.AccountID != a2.ID {
		t.Fatalf("phrase record = %+v; want the account with room, not %s", phrase, a1.ID)
	}
	resp = f.call(t, rawKey, voiceRecordingRoute(SunoVoiceRecordingParams{Ext: ".mp3"}), http.MethodPost, "/v0/voices/recordings", []byte("mp3 bytes"))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("source recording: %d %s", resp.StatusCode, resp.Body)
	}
	if tokens := f.driver.tokensFor("upload"); tokens[len(tokens)-1] != "tok2" {
		t.Fatalf("the new enrolment's recording went to %q", tokens[len(tokens)-1])
	}
}

// uploadSource, uploadVerification, fetchPhrase and verify run the four
// enrolment steps that reach Suno, naming no record unless told to.
func (f *voiceFixture) uploadSource(t *testing.T, rawKey string) *SunoGatewayResponse {
	t.Helper()
	return f.call(t, rawKey, voiceRecordingRoute(SunoVoiceRecordingParams{Ext: ".mp3"}), http.MethodPost, "/v0/voices/recordings", []byte("mp3 bytes"))
}

func (f *voiceFixture) uploadVerification(t *testing.T, rawKey string) *SunoGatewayResponse {
	t.Helper()
	return f.call(t, rawKey, voiceRecordingRoute(SunoVoiceRecordingParams{Verification: true, Ext: ".m4a"}), http.MethodPost, "/v0/voices/recordings", []byte("m4a bytes"))
}

func (f *voiceFixture) fetchPhrase(t *testing.T, rawKey, recordingID string) *SunoGatewayResponse {
	t.Helper()
	return f.fetchPhraseWith(t, rawKey, "en", recordingID)
}

func (f *voiceFixture) fetchPhraseWith(t *testing.T, rawKey, language, recordingID string) *SunoGatewayResponse {
	t.Helper()
	return f.call(t, rawKey, voicePhraseRoute(language, recordingID), http.MethodGet, "/v0/voices/phrase", nil)
}

func (f *voiceFixture) verify(t *testing.T, rawKey, recordingID, phraseID string) *SunoGatewayResponse {
	t.Helper()
	return f.call(t, rawKey, voiceRoute(VoiceStepVerify, SunoCapVoiceEnroll), http.MethodPost, "/v0/voices/verifications",
		[]byte(fmt.Sprintf(`{"voice_recording_id":%q,"verification_recording_id":"rec-9","phrase_id":%q}`, recordingID, phraseID)))
}

func (f *voiceFixture) createVoice(t *testing.T, rawKey, recordingID string) *SunoGatewayResponse {
	t.Helper()
	return f.call(t, rawKey, voiceRoute(VoiceStepCreate, SunoCapVoiceEnroll), http.MethodPost, "/v0/voices",
		[]byte(fmt.Sprintf(`{"voice_recording_id":%q,"verification_id":"ver-1","name":"My voice","language":"en"}`, recordingID)))
}

// wantVoiceError fails unless the response is the /v0/ error it names.
func wantVoiceError(t *testing.T, resp *SunoGatewayResponse, status int, code string, mentions ...string) {
	t.Helper()
	body := decodeVoiceBody(t, resp)
	if resp.StatusCode != status || body["code"] != code {
		t.Fatalf("response = %d %s; want %d %s", resp.StatusCode, resp.Body, status, code)
	}
	for _, m := range mentions {
		if !strings.Contains(body["error"].(string), m) {
			t.Errorf("error %q does not mention %q", body["error"], m)
		}
	}
}

// An account that fails after issuing the phrase does not take the
// enrolment with it: nothing is on the account yet, so the source recording
// starts the enrolment elsewhere, and the rest follows it there.
func TestVoiceEnrolmentSurvivesAFailedPhraseAccount(t *testing.T) {
	for _, tc := range []struct {
		name string
		fail func(ctx context.Context, r *memSunoAccountRepo, id uuid.UUID)
	}{
		{"disabled", func(ctx context.Context, r *memSunoAccountRepo, id uuid.UUID) {
			_ = r.SetStatus(ctx, id, SunoAccountStatusError, "session revoked")
		}},
		{"cooling down", func(ctx context.Context, r *memSunoAccountRepo, id uuid.UUID) {
			_ = r.SetCooldown(ctx, id, time.Now().Add(10*time.Minute), "rate_limited")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newVoiceFixture(t)
			rawKey, _ := f.addKey(t, "keyA", SunoKeyBillingCalls, nil)
			a1 := f.addAccount(t, "acc1", 1, "tok1")
			a2 := f.addAccount(t, "acc2", 2, "tok2")
			ctx := context.Background()
			if resp := f.fetchPhrase(t, rawKey, ""); resp.StatusCode != http.StatusOK {
				t.Fatalf("phrase: %d %s", resp.StatusCode, resp.Body)
			}
			tc.fail(ctx, f.accRepo, a1.ID)

			if resp := f.uploadSource(t, rawKey); resp.StatusCode != http.StatusOK {
				t.Fatalf("source recording: %d %s", resp.StatusCode, resp.Body)
			}
			if rec, err := f.enrolments.GetVoiceRecording(ctx, "rec-1"); err != nil || rec.AccountID != a2.ID {
				t.Fatalf("recording = %+v, %v; want the other account's", rec, err)
			}
			if resp := f.uploadVerification(t, rawKey); resp.StatusCode != http.StatusOK {
				t.Fatalf("verification recording: %d %s", resp.StatusCode, resp.Body)
			}
			for i, name := range f.driver.calls {
				if i > 1 && f.driver.tokens[i] == "tok1" {
					t.Errorf("call %d (%s) still went to the failed account", i, name)
				}
			}
		})
	}
}

// A source recording cannot move. Once its account fails, the steps that
// need it say so and how to recover, while uploading a recording again
// quietly starts the enrolment on another account.
func TestVoiceEnrolmentRecordingAccountFails(t *testing.T) {
	f := newVoiceFixture(t)
	rawKey, _ := f.addKey(t, "keyA", SunoKeyBillingCalls, nil)
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	a2 := f.addAccount(t, "acc2", 2, "tok2")
	ctx := context.Background()
	if resp := f.uploadSource(t, rawKey); resp.StatusCode != http.StatusOK {
		t.Fatalf("source recording: %d %s", resp.StatusCode, resp.Body)
	}
	_ = f.accRepo.SetStatus(ctx, a1.ID, SunoAccountStatusError, "session revoked")
	calls := f.driver.callCount()

	wantVoiceError(t, f.fetchPhrase(t, rawKey, ""), http.StatusServiceUnavailable, "account_unavailable", "upload")
	wantVoiceError(t, f.fetchPhrase(t, rawKey, "rec-1"), http.StatusServiceUnavailable, "account_unavailable", "upload")
	wantVoiceError(t, f.uploadVerification(t, rawKey), http.StatusServiceUnavailable, "account_unavailable", "upload")
	wantVoiceError(t, f.verify(t, rawKey, "rec-1", "phrase-1"), http.StatusServiceUnavailable, "account_unavailable")
	wantVoiceError(t, f.createVoice(t, rawKey, "rec-1"), http.StatusServiceUnavailable, "account_unavailable")
	if f.driver.callCount() != calls {
		t.Fatalf("a step that cannot succeed reached Suno: %v", f.driver.calls[calls:])
	}

	// Uploading the recording again is the way out, and everything after
	// it joins the new recording.
	if resp := f.uploadSource(t, rawKey); resp.StatusCode != http.StatusOK {
		t.Fatalf("source recording again: %d %s", resp.StatusCode, resp.Body)
	}
	if rec, _ := f.enrolments.GetVoiceRecording(ctx, "rec-2"); rec.AccountID != a2.ID {
		t.Fatalf("the new recording went to %+v; want the other account", rec)
	}
	if resp := f.fetchPhrase(t, rawKey, ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("phrase: %d %s", resp.StatusCode, resp.Body)
	}
	if resp := f.uploadVerification(t, rawKey); resp.StatusCode != http.StatusOK {
		t.Fatalf("verification recording: %d %s", resp.StatusCode, resp.Body)
	}
	if resp := f.verify(t, rawKey, "rec-2", "phrase-2"); resp.StatusCode != http.StatusOK {
		t.Fatalf("verify: %d %s", resp.StatusCode, resp.Body)
	}
	for i := calls; i < len(f.driver.tokens); i++ {
		if f.driver.tokens[i] != "tok2" {
			t.Errorf("call %d (%s) used token %q", i, f.driver.calls[i], f.driver.tokens[i])
		}
	}
}

// The account fills up between the phrase and the source recording: the
// phrase could never make a voice there, so it is dropped and the recording
// goes wherever there is room.
func TestVoiceEnrolmentSurvivesFullSlotsAfterPhrase(t *testing.T) {
	f := newVoiceFixture(t)
	rawKey, _ := f.addKey(t, "keyA", SunoKeyBillingCalls, nil)
	f.addAccount(t, "acc1", 1, "tok1")
	a2 := f.addAccount(t, "acc2", 2, "tok2")
	ctx := context.Background()
	if resp := f.fetchPhrase(t, rawKey, ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("phrase: %d %s", resp.StatusCode, resp.Body)
	}
	f.driver.fullSlots["tok1"] = true

	if resp := f.uploadSource(t, rawKey); resp.StatusCode != http.StatusOK {
		t.Fatalf("source recording: %d %s", resp.StatusCode, resp.Body)
	}
	if rec, _ := f.enrolments.GetVoiceRecording(ctx, "rec-1"); rec.AccountID != a2.ID {
		t.Fatalf("recording = %+v; want the account with room", rec)
	}
	if _, err := f.enrolments.GetVoicePhrase(ctx, "phrase-1"); !errors.Is(err, ErrVoicePhraseNotFound) {
		t.Errorf("the phrase of the full account is still there: %v", err)
	}
	// The recording of the phrase follows the recording; Suno then judges
	// the stale phrase itself.
	if resp := f.uploadVerification(t, rawKey); resp.StatusCode != http.StatusOK {
		t.Fatalf("verification recording: %d %s", resp.StatusCode, resp.Body)
	}
	if tokens := f.driver.tokensFor("upload"); len(tokens) != 2 || tokens[0] != "tok2" || tokens[1] != "tok2" {
		t.Errorf("uploads = %v; want both on the account with room", tokens)
	}
}

// The account fills up after the source recording: the phrase cannot be
// verified into a voice there, so the client is told to upload again
// instead of being led through steps that cannot succeed.
func TestVoiceEnrolmentSurvivesFullSlotsAfterRecording(t *testing.T) {
	f := newVoiceFixture(t)
	rawKey, _ := f.addKey(t, "keyA", SunoKeyBillingCalls, nil)
	f.addAccount(t, "acc1", 1, "tok1")
	f.addAccount(t, "acc2", 2, "tok2")
	if resp := f.uploadSource(t, rawKey); resp.StatusCode != http.StatusOK {
		t.Fatalf("source recording: %d %s", resp.StatusCode, resp.Body)
	}
	f.driver.fullSlots["tok1"] = true

	wantVoiceError(t, f.fetchPhrase(t, rawKey, ""), http.StatusConflict, "voice_slots_full", "Upload the source recording again")
	wantVoiceError(t, f.uploadVerification(t, rawKey), http.StatusConflict, "voice_slots_full", "Upload the source recording again")
	if tokens := f.driver.tokensFor("phrase"); len(tokens) != 0 {
		t.Errorf("phrases were fetched on a full account: %v", tokens)
	}

	// A recording uploaded again goes where there is room, and the phrase
	// follows it.
	if resp := f.uploadSource(t, rawKey); resp.StatusCode != http.StatusOK {
		t.Fatalf("source recording again: %d %s", resp.StatusCode, resp.Body)
	}
	if resp := f.fetchPhrase(t, rawKey, ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("phrase: %d %s", resp.StatusCode, resp.Body)
	}
	if tokens := f.driver.tokensFor("phrase"); tokens[len(tokens)-1] != "tok2" {
		t.Errorf("the phrase was issued with token %q; want the account with room", tokens[len(tokens)-1])
	}
}

// A voice speaks the language its phrase was fetched in, and a rebuild asks
// for its phrase in that language again. The gateway takes it from its
// record of the phrase: what the client says when creating the voice only
// stands in when there is no record.
func TestVoiceTakesTheLanguageOfItsPhrase(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
	}{
		{"left out", `{"voice_recording_id":"rec-1","verification_id":"ver-1","name":"My voice"}`},
		{"said differently", `{"voice_recording_id":"rec-1","verification_id":"ver-1","name":"My voice","language":"zh"}`},
		{"not even a code", `{"voice_recording_id":"rec-1","verification_id":"ver-1","name":"My voice","language":"English"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newVoiceFixture(t)
			rawKey, _ := f.addKey(t, "keyA", SunoKeyBillingCalls, nil)
			f.addAccount(t, "acc1", 1, "tok1")
			ctx := context.Background()
			if resp := f.fetchPhrase(t, rawKey, ""); resp.StatusCode != http.StatusOK {
				t.Fatalf("phrase: %d %s", resp.StatusCode, resp.Body)
			}
			// The phrase was fetched in English.
			if resp := f.uploadSource(t, rawKey); resp.StatusCode != http.StatusOK {
				t.Fatalf("source recording: %d %s", resp.StatusCode, resp.Body)
			}
			if resp := f.uploadVerification(t, rawKey); resp.StatusCode != http.StatusOK {
				t.Fatalf("verification recording: %d %s", resp.StatusCode, resp.Body)
			}
			if resp := f.verify(t, rawKey, "rec-1", "phrase-1"); resp.StatusCode != http.StatusOK {
				t.Fatalf("verify: %d %s", resp.StatusCode, resp.Body)
			}
			resp := f.call(t, rawKey, voiceRoute(VoiceStepCreate, SunoCapVoiceEnroll), http.MethodPost, "/v0/voices", []byte(tc.body))
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("create: %d %s", resp.StatusCode, resp.Body)
			}
			if voice, _ := f.voices.GetVoice(ctx, uuid.MustParse(decodeVoiceBody(t, resp)["id"].(string))); voice.Language != "en" {
				t.Errorf("the voice speaks %q; want English, the language of its phrase", voice.Language)
			}
		})
	}
}

// A language is a short code. Which languages have a phrase is Suno's to
// say when asked, so the gateway only refuses what cannot be a code.
func TestVoiceLanguageIsACode(t *testing.T) {
	f := newVoiceFixture(t)
	rawKey, _ := f.addKey(t, "keyA", SunoKeyBillingCalls, nil)
	f.addAccount(t, "acc1", 1, "tok1")
	ctx := context.Background()

	for _, language := range []string{"e", "english", "en-US", "zh_CN", "123", "粤语"} {
		wantVoiceError(t, f.fetchPhraseWith(t, rawKey, language, ""), http.StatusBadRequest, "invalid_request")
	}
	if f.driver.callCount() != 0 {
		t.Fatalf("a language that cannot be one reached Suno: %v", f.driver.calls)
	}
	for _, language := range []string{"id", "VI", "yue"} {
		resp := f.uc.Handle(ctx, SunoGatewayRequest{
			Method: http.MethodGet, Path: "/v0/voices/phrase", BearerToken: rawKey,
			RawQuery: url.Values{"language": {language}}.Encode(), Route: voicePhraseRoute(language, ""),
		})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("phrase in %q: %d %s", language, resp.StatusCode, resp.Body)
		}
	}
	// Suno is asked in the client's own spelling; the gateway's record is a code.
	if languages := f.driver.languages; !reflect.DeepEqual(languages, []string{"id", "VI", "yue"}) {
		t.Errorf("Suno was asked in %v; the client's spelling is its own", languages)
	}
	if phrase, _ := f.enrolments.GetVoicePhrase(ctx, "phrase-1"); phrase == nil || phrase.Language != "yue" {
		t.Errorf("phrase record = %+v; want the last language, as a code", phrase)
	}
}

func TestVoiceRecordingRejectsUnusableSamples(t *testing.T) {
	f := newVoiceFixture(t)
	rawKey, _ := f.addKey(t, "keyA", SunoKeyBillingCalls, nil)
	f.addAccount(t, "acc1", 1, "tok1")

	f.audio.duration = 9
	resp := f.call(t, rawKey, voiceRecordingRoute(SunoVoiceRecordingParams{}), http.MethodPost, "/v0/voices/recordings", []byte("short"))
	if body := decodeVoiceBody(t, resp); resp.StatusCode != http.StatusBadRequest || body["code"] != "invalid_request" || !strings.Contains(body["error"].(string), "10 seconds") {
		t.Fatalf("short sample: %d %s", resp.StatusCode, resp.Body)
	}

	f.audio.duration, f.audio.err = 12, errors.New("the converter could not read the audio")
	resp = f.call(t, rawKey, voiceRecordingRoute(SunoVoiceRecordingParams{}), http.MethodPost, "/v0/voices/recordings", []byte("garbage"))
	if body := decodeVoiceBody(t, resp); resp.StatusCode != http.StatusBadRequest || body["code"] != "invalid_request" {
		t.Fatalf("undecodable sample: %d %s", resp.StatusCode, resp.Body)
	}

	resp = f.call(t, rawKey, voiceRecordingRoute(SunoVoiceRecordingParams{}), http.MethodPost, "/v0/voices/recordings", bytes.Repeat([]byte("a"), VoiceMaxUploadBytes+1))
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("oversized sample: %d %s", resp.StatusCode, resp.Body)
	}
	if f.driver.callCount() != 0 {
		t.Fatalf("rejected samples reached Suno: %v", f.driver.calls)
	}
}

// Without a converter no voice route works: enrolment needs it, so the
// gateway says so instead of half-working.
func TestVoiceRoutesRefusedWhenDisabled(t *testing.T) {
	g := newGatewayFixture()
	rawKey, _ := g.addKey(t, "keyA", SunoKeyBillingCalls, nil)
	g.addAccount(t, "acc1", 1, "tok1")

	refuse := func(route *SunoGatewayRoute, method, path string, body []byte) {
		t.Helper()
		resp := g.uc.Handle(context.Background(), SunoGatewayRequest{Method: method, Path: path, Body: body, BearerToken: rawKey, Route: route})
		if body := decodeVoiceBody(t, resp); resp.StatusCode != http.StatusServiceUnavailable || body["code"] != "voice_cloning_disabled" {
			t.Errorf("%s %s: %d %s; want 503 voice_cloning_disabled", method, path, resp.StatusCode, resp.Body)
		}
	}
	refuse(voiceRoute(VoiceStepListVoices, SunoCapVoiceRead), http.MethodGet, "/v0/voices", nil)
	refuse(voicePhraseRoute("", ""), http.MethodGet, "/v0/voices/phrase", nil)
	refuse(generateWithVoiceRoute("some-voice"), http.MethodPost, "/v0/audio", []byte(`{"lyrics":"la"}`))

	// Enabled for enrolment but without a cloner, a generation whose voice
	// has no usable account fails for that reason, not with a bare 503.
	f := newVoiceFixture(t)
	f.voiceUC.cloner = nil
	rawKey2, key := f.addKey(t, "keyB", SunoKeyBillingCalls, nil)
	a1 := f.addAccount(t, "acc3", 3, "tok3")
	voice := f.seedVoice(t, key, a1, "en")
	_ = f.stateRepo.SetBillingCache(context.Background(), a1.ID, &SunoAccountCachedBilling{Billing: &SunoAccountBilling{Credits: 0}}, time.Minute)
	resp := f.call(t, rawKey2, generateWithVoiceRoute(voice.ID.String()), http.MethodPost, "/v0/audio", []byte(`{"lyrics":"la"}`))
	if body := decodeVoiceBody(t, resp); resp.StatusCode != http.StatusConflict || body["code"] != "voice_unavailable" {
		t.Fatalf("generation: %d %s; want 409 voice_unavailable", resp.StatusCode, resp.Body)
	}
}

// --- voices at generation time ---

// seedVoice stores a ready voice on account, with a sample to rebuild from.
func (f *voiceFixture) seedVoice(t *testing.T, key *SunoAPIKey, account *SunoAccount, language string) *SunoVoice {
	t.Helper()
	ctx := context.Background()
	sampleKey := VoiceSampleObjectKey("rec-seed")
	if _, err := f.store.Put(ctx, sampleKey, bytes.NewReader([]byte("kept sample wav")), 17, "audio/wav"); err != nil {
		t.Fatal(err)
	}
	if err := f.enrolments.CreateVoiceRecording(ctx, &SunoVoiceRecording{
		ID: "rec-seed", AccountID: account.ID, APIKeyID: key.ID, Kind: VoiceRecordingSource,
		SampleObjectKey: sampleKey, VocalEndS: 20, CreatedAt: time.Now().Add(-time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	voice := &SunoVoice{ID: uuid.New(), APIKeyID: key.ID, SourceRecordingID: "rec-seed", Name: "Seeded", Language: language}
	instance := &SunoVoiceInstance{AccountID: account.ID, NativePersonaID: "persona-seed", SourceRecordingID: "rec-seed", Generation: 1}
	if err := f.voices.EnrolVoice(ctx, voice, instance, ""); err != nil {
		t.Fatal(err)
	}
	return voice
}

// lose marks the voice's instance on the account unavailable, as resolving
// the voice does once the account can no longer be used.
func (f *voiceFixture) lose(t *testing.T, voice *SunoVoice, accountID uuid.UUID) {
	t.Helper()
	inst := f.voices.instance(voice.ID, accountID)
	if inst == nil {
		t.Fatalf("the voice has no instance on %s", accountID)
	}
	_ = f.voices.MarkVoiceInstanceUnavailable(context.Background(), inst.ID, "account_unavailable", time.Now())
}

func TestResolveVoice(t *testing.T) {
	f := newVoiceFixture(t)
	_, key := f.addKey(t, "keyA", SunoKeyBillingCalls, nil)
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	ctx := context.Background()

	if _, err := f.voiceUC.ResolveVoice(ctx, nil, "not-a-uuid"); !errors.Is(err, ErrSunoVoiceNotFound) {
		t.Errorf("unknown voice: %v", err)
	}

	voice := f.seedVoice(t, key, a1, "en")
	resolution, err := f.voiceUC.ResolveVoice(ctx, nil, voice.ID.String())
	if err != nil || resolution.Instance == nil || resolution.Account.ID != a1.ID || resolution.Waiting {
		t.Fatalf("usable voice: %+v, %v", resolution, err)
	}
	// Nothing was queued for a voice that needs nothing.
	if len(f.queue.binds) != 0 {
		t.Fatalf("queued rebuilds = %+v", f.queue.binds)
	}
}

// A generation with a voice goes to the account implementing it, naming the
// account's own persona. Once that account cannot be used, the voice is
// queued for a rebuild and the generation is told to wait.
func TestVoiceGenerationFollowsTheVoice(t *testing.T) {
	f := newVoiceFixture(t)
	rawKey, key := f.addKey(t, "keyA", SunoKeyBillingCalls, nil)
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	f.addAccount(t, "acc2", 2, "tok2")
	ctx := context.Background()
	voice := f.seedVoice(t, key, a1, "en")
	voiceID := voice.ID.String()

	resp := f.call(t, rawKey, generateWithVoiceRoute(voiceID), http.MethodPost, "/v0/audio", []byte(`{"lyrics":"la"}`))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("generation: %d %s", resp.StatusCode, resp.Body)
	}
	forwarded := f.driver.forwarded[len(f.driver.forwarded)-1]
	if forwarded.AccessToken != "tok1" || forwarded.PersonaID != "persona-seed" {
		t.Fatalf("forwarded request = token %q persona %q; want the voice's account and persona", forwarded.AccessToken, forwarded.PersonaID)
	}

	// The account runs out of credits.
	_ = f.stateRepo.SetBillingCache(ctx, a1.ID, &SunoAccountCachedBilling{Billing: &SunoAccountBilling{Credits: 0}}, time.Minute)
	resolution, err := f.voiceUC.ResolveVoice(ctx, nil, voiceID)
	if err != nil || !resolution.Waiting || resolution.Reason != "account_exhausted" || resolution.Instance != nil {
		t.Fatalf("exhausted: %+v, %v", resolution, err)
	}
	if inst := f.voices.instance(voice.ID, a1.ID); inst == nil || inst.Status != VoiceInstanceUnavailable || inst.UnavailableReason != "account_exhausted" {
		t.Fatalf("instance = %+v; want it unavailable", inst)
	}
	if len(f.queue.binds) != 1 || f.queue.binds[0].VoiceID != voice.ID ||
		len(f.queue.binds[0].Exclude) != 1 || f.queue.binds[0].Exclude[0] != a1.ID {
		t.Fatalf("queued rebuilds = %+v; want one rebuild away from the exhausted account", f.queue.binds)
	}
	if !f.queue.binds[0].DeadlineAt.After(time.Now()) {
		t.Errorf("rebuild deadline %v is in the past", f.queue.binds[0].DeadlineAt)
	}
	// The queued submit task waits for it instead of failing.
	var waiting SunoGatewayRequest
	candidates, _, errMsg, retryable := f.voiceUC.SubmitCandidates(ctx, nil, voiceID, &waiting)
	if len(candidates) != 0 || !retryable || !strings.Contains(errMsg, "rebuilt") {
		t.Fatalf("waiting: %+v, %q, retryable=%v", candidates, errMsg, retryable)
	}
	// A synchronous caller is told the voice is unavailable for now.
	resp = f.call(t, rawKey, generateWithVoiceRoute(voiceID), http.MethodPost, "/v0/audio", []byte(`{"lyrics":"la"}`))
	if body := decodeVoiceBody(t, resp); resp.StatusCode != http.StatusConflict || body["code"] != "voice_unavailable" {
		t.Fatalf("generation while rebuilding: %d %s; want 409 voice_unavailable", resp.StatusCode, resp.Body)
	}
	for _, l := range f.logRepo.logs {
		if l.Operation != "generate" {
			t.Errorf("usage log operation = %q, want generate", l.Operation)
		}
	}
}

func TestResolveVoiceReasons(t *testing.T) {
	ctx := context.Background()

	t.Run("cooling down", func(t *testing.T) {
		f := newVoiceFixture(t)
		_, key := f.addKey(t, "keyA", SunoKeyBillingCalls, nil)
		a1 := f.addAccount(t, "acc1", 1, "tok1")
		voice := f.seedVoice(t, key, a1, "en")
		_ = f.accRepo.SetCooldown(ctx, a1.ID, time.Now().Add(time.Minute), "rate_limited")
		resolution, err := f.voiceUC.ResolveVoice(ctx, nil, voice.ID.String())
		if err != nil || !resolution.Waiting || resolution.Reason != "account_cooling_down" {
			t.Fatalf("cooling: %+v, %v", resolution, err)
		}
	})

	t.Run("another group", func(t *testing.T) {
		f := newVoiceFixture(t)
		_, key := f.addKey(t, "keyA", SunoKeyBillingCalls, nil)
		a1 := f.addAccount(t, "acc1", 1, "tok1")
		voice := f.seedVoice(t, key, a1, "en")
		other := uuid.New()
		resolution, err := f.voiceUC.ResolveVoice(ctx, &other, voice.ID.String())
		if err != nil || !resolution.Waiting || resolution.Reason != "group_mismatch" {
			t.Fatalf("group: %+v, %v", resolution, err)
		}
		// The rebuild is queued for the key's group, and may return to the
		// same account if the account is in it.
		bind := f.queue.binds[0]
		if bind.GroupID == nil || *bind.GroupID != other || len(bind.Exclude) != 0 {
			t.Fatalf("queued rebuild = %+v", bind)
		}
	})

	t.Run("no cloner", func(t *testing.T) {
		f := newVoiceFixture(t)
		_, key := f.addKey(t, "keyA", SunoKeyBillingCalls, nil)
		a1 := f.addAccount(t, "acc1", 1, "tok1")
		voice := f.seedVoice(t, key, a1, "en")
		f.voiceUC.cloner = nil
		_ = f.accRepo.SetStatus(ctx, a1.ID, SunoAccountStatusDisabled, "")
		resolution, err := f.voiceUC.ResolveVoice(ctx, nil, voice.ID.String())
		if err != nil || resolution.Waiting || resolution.Instance != nil || resolution.Reason != "account_unavailable" {
			t.Fatalf("no cloner: %+v, %v", resolution, err)
		}
		if len(f.queue.binds) != 0 {
			t.Fatalf("queued rebuilds = %+v; voice cloning is off", f.queue.binds)
		}
		_, _, errMsg, retryable := f.voiceUC.SubmitCandidates(ctx, nil, voice.ID.String(), &SunoGatewayRequest{})
		if retryable || !strings.Contains(errMsg, "voice_unavailable") {
			t.Fatalf("submit candidates report %q retryable=%v; want a final failure", errMsg, retryable)
		}
	})

	t.Run("voice in error", func(t *testing.T) {
		f := newVoiceFixture(t)
		_, key := f.addKey(t, "keyA", SunoKeyBillingCalls, nil)
		a1 := f.addAccount(t, "acc1", 1, "tok1")
		voice := f.seedVoice(t, key, a1, "en")
		_ = f.voices.SetVoiceError(ctx, voice.ID, "voiceprint check failed")
		_, err := f.voiceUC.ResolveVoice(ctx, nil, voice.ID.String())
		var failed *VoiceFailedError
		if !errors.As(err, &failed) {
			t.Fatalf("error = %v; want a VoiceFailedError", err)
		}
		_, _, errMsg, retryable := f.voiceUC.SubmitCandidates(ctx, nil, voice.ID.String(), &SunoGatewayRequest{})
		if retryable || !strings.Contains(errMsg, "voiceprint") {
			t.Fatalf("submit candidates report %q retryable=%v", errMsg, retryable)
		}
		if len(f.queue.binds) != 0 {
			t.Fatalf("queued rebuilds = %+v; a failed voice is not retried", f.queue.binds)
		}
	})
}

// --- rebuilding ---

func TestRebuildVoice(t *testing.T) {
	f := newVoiceFixture(t)
	_, key := f.addKey(t, "keyA", SunoKeyBillingCalls, nil)
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	a2 := f.addAccount(t, "acc2", 2, "tok2")
	ctx := context.Background()
	voice := f.seedVoice(t, key, a1, "en")
	logsBefore := len(f.logRepo.logs)

	err := f.voiceUC.Rebuild(ctx, SunoVoiceBindPayload{VoiceID: voice.ID, Exclude: []uuid.UUID{a1.ID}, DeadlineAt: time.Now().Add(10 * time.Minute)})
	if err != nil {
		t.Fatalf("rebuild: %v", err)
	}

	// The whole enrolment ran again, on the new account only.
	if want := []string{"personas", "upload", "phrase", "upload", "verify", "create-persona"}; !reflect.DeepEqual(f.driver.calls, want) {
		t.Errorf("calls = %v, want %v", f.driver.calls, want)
	}
	for i, name := range f.driver.calls {
		if f.driver.tokens[i] != "tok2" {
			t.Errorf("call %d (%s) used token %q, want the new account's", i, name, f.driver.tokens[i])
		}
	}
	// The kept sample is what was uploaded and what the phrase was read in.
	source, verification := f.driver.uploads[0], f.driver.uploads[1]
	if string(source.Audio) != "kept sample wav" || source.Verification || source.VocalStartS != 0 || source.VocalEndS != 20 ||
		!strings.HasPrefix(source.Filename, "persona-preview-") || !strings.HasSuffix(source.Filename, ".wav") {
		t.Errorf("source upload = %+v", source)
	}
	if string(verification.Audio) != "synthesized phrase wav" || !verification.Verification || !strings.HasPrefix(verification.Filename, "verification-") {
		t.Errorf("verification upload = %+v", verification)
	}
	if len(f.cloner.calls) != 1 {
		t.Fatalf("cloner calls = %d, want 1", len(f.cloner.calls))
	}
	if call := f.cloner.calls[0]; string(call.Sample) != "kept sample wav" || call.Language != "en" || call.Text != "read this phrase aloud" {
		t.Errorf("cloner input = sample %q language %q text %q", call.Sample, call.Language, call.Text)
	}
	// The phrase is asked for in the voice's language again.
	if len(f.driver.languages) != 1 || f.driver.languages[0] != "en" {
		t.Errorf("phrase languages = %v; want the voice's", f.driver.languages)
	}
	if match := f.driver.verifications[0]; match.VoiceRecordingID != "rec-1" || match.VerificationRecordingID != "rec-2" || match.PhraseID != "phrase-1" {
		t.Errorf("submitted match = %+v", match)
	}
	if created := f.driver.creates[0]; created.Name != "Seeded" || created.VoxAudioID != "clip-1" || created.VocalEndS != 20 ||
		created.VoiceRecordingID != "rec-1" || created.VerificationID != "ver-1" || !created.IsVoiceRecording {
		t.Errorf("persona request = %+v", created)
	}

	// The voice now lives on the new account; the old instance is history.
	inst := f.voices.instance(voice.ID, a2.ID)
	if inst == nil || inst.Status != VoiceInstanceReady || inst.Generation != 2 || inst.NativePersonaID != "persona-1" || inst.SourceRecordingID != "rec-1" {
		t.Fatalf("new instance = %+v; want persona-1 ready on the second account, generation 2", inst)
	}
	if old := f.voices.instance(voice.ID, a1.ID); old.Status != VoiceInstanceUnavailable || old.UnavailableReason != "superseded" || old.Generation != 1 {
		t.Fatalf("old instance = %+v; want it superseded", old)
	}
	if ready, _ := f.voices.ReadyVoiceInstance(ctx, voice.ID); ready == nil || ready.AccountID != a2.ID {
		t.Fatalf("ready instance = %+v", ready)
	}
	if stored, _ := f.voices.GetVoice(ctx, voice.ID); stored.State != VoiceStateReady || stored.BindLeaseUntil != nil {
		t.Fatalf("voice = %+v; want it ready with no lease left", stored)
	}

	// The rebuild is in the key's usage log.
	logs := f.logRepo.logs
	if len(logs) != logsBefore+1 {
		t.Fatalf("usage log entries = %d, want %d", len(logs), logsBefore+1)
	}
	entry := logs[len(logs)-1]
	if entry.Operation != VoiceOperationRebind || entry.Status != UsageStatusSuccess || entry.KeyID != key.ID ||
		entry.KeyName != key.Name || entry.AccountID == nil || *entry.AccountID != a2.ID ||
		len(entry.Attempts) != 1 || entry.Attempts[0].Outcome != UsageStatusSuccess || entry.Credits != 0 {
		t.Errorf("usage log = %+v", entry)
	}

	// The voice resolves to the new account, and a second rebuild has
	// nothing left to do.
	resolution, err := f.voiceUC.ResolveVoice(ctx, nil, voice.ID.String())
	if err != nil || resolution.Instance == nil || resolution.Account == nil || resolution.Account.ID != a2.ID {
		t.Fatalf("resolved = %+v, %v", resolution, err)
	}
	calls := f.driver.callCount()
	if err := f.voiceUC.Rebuild(ctx, SunoVoiceBindPayload{VoiceID: voice.ID, Exclude: []uuid.UUID{a1.ID}, DeadlineAt: time.Now().Add(10 * time.Minute)}); err != nil {
		t.Fatalf("second rebuild: %v", err)
	}
	if f.driver.callCount() != calls {
		t.Errorf("the second rebuild called Suno again: %v", f.driver.calls[calls:])
	}
}

// A phrase Suno rejects is read again, and an account that keeps rejecting
// gives way to the next one.
func TestRebuildVoiceReadsThePhraseAgain(t *testing.T) {
	f := newVoiceFixture(t)
	_, key := f.addKey(t, "keyA", SunoKeyBillingCalls, nil)
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	a2 := f.addAccount(t, "acc2", 2, "tok2")
	a3 := f.addAccount(t, "acc3", 3, "tok3")
	ctx := context.Background()
	voice := f.seedVoice(t, key, a1, "en")
	f.driver.match = func(token string, n int) *SunoVoiceVerificationResult {
		if token == "tok2" {
			return &SunoVoiceVerificationResult{ID: fmt.Sprintf("ver-r%d", n), Status: "rejected", RejectionReason: "voices_sound_different"}
		}
		return approvedMatch("ver-ok")
	}

	err := f.voiceUC.Rebuild(ctx, SunoVoiceBindPayload{VoiceID: voice.ID, Exclude: []uuid.UUID{a1.ID}, DeadlineAt: time.Now().Add(10 * time.Minute)})
	if err != nil {
		t.Fatalf("rebuild: %v", err)
	}
	if want := []string{"personas", "upload", "phrase", "upload", "verify", "phrase", "upload", "verify", "personas", "upload", "phrase", "upload", "verify", "create-persona"}; !reflect.DeepEqual(f.driver.calls, want) {
		t.Errorf("calls = %v, want %v", f.driver.calls, want)
	}
	if len(f.cloner.calls) != 3 {
		t.Errorf("cloner calls = %d, want 3", len(f.cloner.calls))
	}
	inst := f.voices.instance(voice.ID, a3.ID)
	if inst == nil || inst.Status != VoiceInstanceReady {
		t.Fatalf("instance on the third account = %+v", inst)
	}
	if f.voices.instance(voice.ID, a2.ID) != nil {
		t.Errorf("the account that rejected the phrase got an instance")
	}
	if acc, _ := f.accRepo.Get(ctx, a2.ID); acc.CooldownUntil != nil || acc.Status != SunoAccountStatusActive {
		t.Errorf("the account that rejected the phrase was penalised: %+v", acc)
	}
	logs := f.logRepo.logs
	attempts := logs[len(logs)-1].Attempts
	if len(attempts) != 2 || attempts[0].Outcome != UsageErrContentRejected || attempts[0].AccountID != a2.ID.String() ||
		attempts[1].Outcome != UsageStatusSuccess || attempts[1].AccountID != a3.ID.String() {
		t.Errorf("attempts = %+v", attempts)
	}
}

func TestRebuildVoiceSkipsFullAccounts(t *testing.T) {
	f := newVoiceFixture(t)
	_, key := f.addKey(t, "keyA", SunoKeyBillingCalls, nil)
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	a2 := f.addAccount(t, "acc2", 2, "tok2")
	a3 := f.addAccount(t, "acc3", 3, "tok3")
	ctx := context.Background()
	voice := f.seedVoice(t, key, a1, "en")
	f.driver.fullSlots["tok2"] = true

	if err := f.voiceUC.Rebuild(ctx, SunoVoiceBindPayload{VoiceID: voice.ID, Exclude: []uuid.UUID{a1.ID}, DeadlineAt: time.Now().Add(10 * time.Minute)}); err != nil {
		t.Fatalf("rebuild: %v", err)
	}
	if tokens := f.driver.tokensFor("upload"); len(tokens) != 2 || tokens[0] != "tok3" || tokens[1] != "tok3" {
		t.Errorf("uploads = %v; want nothing uploaded to the full account", tokens)
	}
	if inst := f.voices.instance(voice.ID, a3.ID); inst == nil || inst.Status != VoiceInstanceReady {
		t.Fatalf("instance on the third account = %+v", inst)
	}
	if acc, _ := f.accRepo.Get(ctx, a2.ID); acc.CooldownUntil != nil {
		t.Errorf("the full account was cooled down: %+v", acc)
	}
	attempts := f.logRepo.logs[len(f.logRepo.logs)-1].Attempts
	if len(attempts) != 2 || attempts[0].Outcome != UsageErrNoAccount {
		t.Errorf("attempts = %+v; want the full account logged as no_account", attempts)
	}
}

// Only a failure another rebuild would hit unchanged takes the voice out of
// service. Anything else leaves it for a later attempt.
func TestRebuildVoicePermanentFailures(t *testing.T) {
	ctx := context.Background()

	t.Run("sample refused", func(t *testing.T) {
		f := newVoiceFixture(t)
		_, key := f.addKey(t, "keyA", SunoKeyBillingCalls, nil)
		a1 := f.addAccount(t, "acc1", 1, "tok1")
		f.addAccount(t, "acc2", 2, "tok2")
		voice := f.seedVoice(t, key, a1, "en")
		f.lose(t, voice, a1.ID)
		f.cloner.err = fmt.Errorf("%w: voiceprint check not passed", ErrVoiceClonerRejected)

		if err := f.voiceUC.Rebuild(ctx, SunoVoiceBindPayload{VoiceID: voice.ID, DeadlineAt: time.Now().Add(time.Minute)}); err != nil {
			t.Fatalf("a permanent failure must not be retried, got %v", err)
		}
		stored, _ := f.voices.GetVoice(ctx, voice.ID)
		if stored.State != VoiceStateError || !strings.Contains(stored.ErrorMessage, "voiceprint") {
			t.Fatalf("voice = %+v; want it in error with the provider's reason", stored)
		}
		if ready, _ := f.voices.ReadyVoiceInstance(ctx, voice.ID); ready != nil {
			t.Errorf("instance = %+v; want none", ready)
		}
		entry := f.logRepo.logs[len(f.logRepo.logs)-1]
		if entry.Status != UsageStatusFailed || entry.ErrorType != UsageErrBadRequest {
			t.Errorf("usage log = %+v", entry)
		}
	})

	t.Run("sample missing", func(t *testing.T) {
		f := newVoiceFixture(t)
		_, key := f.addKey(t, "keyA", SunoKeyBillingCalls, nil)
		a1 := f.addAccount(t, "acc1", 1, "tok1")
		f.addAccount(t, "acc2", 2, "tok2")
		voice := f.seedVoice(t, key, a1, "en")
		f.lose(t, voice, a1.ID)
		_ = f.store.Delete(ctx, VoiceSampleObjectKey("rec-seed"))

		if err := f.voiceUC.Rebuild(ctx, SunoVoiceBindPayload{VoiceID: voice.ID}); err != nil {
			t.Fatalf("rebuild: %v", err)
		}
		if stored, _ := f.voices.GetVoice(ctx, voice.ID); stored.State != VoiceStateError {
			t.Fatalf("voice = %+v; want it in error", stored)
		}
		if f.driver.callCount() != 0 {
			t.Errorf("Suno was called without a sample: %v", f.driver.calls)
		}
	})

	for _, tc := range []struct {
		name string
		err  error
	}{
		{"the provider rejects the gateway's key", errors.New("volcengine http 401: Authentication failed")},
		{"the provider is out of order", errors.New("volcengine code 55001307: 音色克隆失败")},
		{"the provider does not speak the language", errors.New(`volcengine does not clone voices in language "ru"`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newVoiceFixture(t)
			_, key := f.addKey(t, "keyA", SunoKeyBillingCalls, nil)
			a1 := f.addAccount(t, "acc1", 1, "tok1")
			f.addAccount(t, "acc2", 2, "tok2")
			ctx := context.Background()
			voice := f.seedVoice(t, key, a1, "en")
			f.lose(t, voice, a1.ID)
			f.cloner.err = tc.err

			// Another attempt may pass once the provider is itself again.
			if err := f.voiceUC.Rebuild(ctx, SunoVoiceBindPayload{VoiceID: voice.ID, Exclude: []uuid.UUID{a1.ID}}); err == nil {
				t.Fatal("the rebuild was given up on")
			}
			if stored, _ := f.voices.GetVoice(ctx, voice.ID); stored.State != VoiceStateReady || stored.ErrorMessage != "" {
				t.Errorf("voice = %+v; the provider's trouble must not count against the sample", stored)
			}
		})
	}

	t.Run("driver without voices", func(t *testing.T) {
		f := newVoiceFixture(t)
		_, key := f.addKey(t, "keyA", SunoKeyBillingCalls, nil)
		a1 := f.addAccount(t, "acc1", 1, "tok1")
		voice := f.seedVoice(t, key, a1, "en")
		f.driver.caps[SunoCapVoiceEnroll] = false
		// With no account able to take it the rebuild is retried later.
		if err := f.voiceUC.Rebuild(ctx, SunoVoiceBindPayload{VoiceID: voice.ID, Exclude: []uuid.UUID{a1.ID}}); !errors.Is(err, ErrVoiceNoAccount) {
			t.Fatalf("rebuild: %v; want ErrVoiceNoAccount", err)
		}
	})
}

func TestRebuildVoiceTransientFailureIsRetried(t *testing.T) {
	f := newVoiceFixture(t)
	_, key := f.addKey(t, "keyA", SunoKeyBillingCalls, nil)
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	a2 := f.addAccount(t, "acc2", 2, "tok2")
	ctx := context.Background()
	voice := f.seedVoice(t, key, a1, "en")
	payload := SunoVoiceBindPayload{VoiceID: voice.ID, Exclude: []uuid.UUID{a1.ID}, DeadlineAt: time.Now().Add(10 * time.Minute)}

	f.cloner.errs = []error{errors.New("volcengine code 55001307: try again")}
	if err := f.voiceUC.Rebuild(ctx, payload); err == nil {
		t.Fatal("a transient failure must be retried")
	}
	if stored, _ := f.voices.GetVoice(ctx, voice.ID); stored.State != VoiceStateReady {
		t.Fatalf("voice = %+v; a transient failure must not take it out of service", stored)
	}
	if stored, _ := f.voices.GetVoice(ctx, voice.ID); stored.BindLeaseUntil != nil {
		t.Errorf("the rebuild lease outlived the run")
	}
	entry := f.logRepo.logs[len(f.logRepo.logs)-1]
	if entry.Status != UsageStatusFailed || entry.ErrorType != UsageErrUpstreamError {
		t.Errorf("usage log = %+v", entry)
	}

	// The next attempt succeeds.
	if err := f.voiceUC.Rebuild(ctx, payload); err != nil {
		t.Fatalf("second rebuild: %v", err)
	}
	if ready, _ := f.voices.ReadyVoiceInstance(ctx, voice.ID); ready == nil || ready.AccountID != a2.ID {
		t.Fatalf("ready instance = %+v", ready)
	}
}

// Only one replica rebuilds a voice at a time: the lease in Postgres decides.
func TestRebuildVoiceLeaseHeldElsewhere(t *testing.T) {
	f := newVoiceFixture(t)
	_, key := f.addKey(t, "keyA", SunoKeyBillingCalls, nil)
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	f.addAccount(t, "acc2", 2, "tok2")
	voice := f.seedVoice(t, key, a1, "en")
	f.lose(t, voice, a1.ID)
	f.voices.hold(voice.ID, 5*time.Minute)

	err := f.voiceUC.Rebuild(context.Background(), SunoVoiceBindPayload{VoiceID: voice.ID, DeadlineAt: time.Now().Add(10 * time.Minute)})
	if !errors.Is(err, ErrVoiceBinding) {
		t.Fatalf("rebuild: %v; want ErrVoiceBinding", err)
	}
	if f.driver.callCount() != 0 {
		t.Fatalf("a rebuild without the lease called Suno: %v", f.driver.calls)
	}
}

// A persona an earlier rebuild created on the account is reused, instead of
// enrolling again.
func TestRebuildVoiceReusesPersonaOnAccount(t *testing.T) {
	f := newVoiceFixture(t)
	_, key := f.addKey(t, "keyA", SunoKeyBillingCalls, nil)
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	a2 := f.addAccount(t, "acc2", 2, "tok2")
	ctx := context.Background()
	voice := f.seedVoice(t, key, a1, "en")
	// An earlier rebuild reached a2 and recorded its persona, then a2 was
	// disabled for a while.
	earlier, err := f.voices.PublishVoiceInstance(ctx, voice.ID, a2.ID, "persona-earlier", "rec-earlier", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	_ = f.voices.MarkVoiceInstanceUnavailable(ctx, earlier.ID, "account_unavailable", time.Now())
	_ = f.voices.MarkVoiceInstanceUnavailable(ctx, f.voices.instance(voice.ID, a1.ID).ID, "account_unavailable", time.Now())
	f.driver.persona = &SunoPersona{ID: "persona-earlier"}

	// The rebuild is asked for by a key that can no longer use a1.
	if err := f.voiceUC.Rebuild(ctx, SunoVoiceBindPayload{VoiceID: voice.ID, Exclude: []uuid.UUID{a1.ID}, DeadlineAt: time.Now().Add(time.Minute)}); err != nil {
		t.Fatalf("rebuild: %v", err)
	}
	if want := []string{"personas", "get-persona"}; !reflect.DeepEqual(f.driver.calls, want) {
		t.Errorf("calls = %v, want %v", f.driver.calls, want)
	}
	if f.cloner.callCount() != 0 {
		t.Errorf("the cloner ran %d times; the persona already existed", f.cloner.callCount())
	}
	ready, _ := f.voices.ReadyVoiceInstance(ctx, voice.ID)
	if ready == nil || ready.AccountID != a2.ID || ready.NativePersonaID != "persona-earlier" || ready.Generation != 3 {
		t.Fatalf("ready instance = %+v; want the earlier persona ready again, generation 3", ready)
	}
	instances := 0
	for _, inst := range f.voices.instances {
		if inst.VoiceID == voice.ID {
			instances++
		}
	}
	if instances != 2 {
		t.Errorf("the voice has %d instances; reusing a persona must not add one", instances)
	}
}

// A rebuild whose time is up does nothing: the next generation with the
// voice queues a fresh one.
func TestRebuildVoiceAfterDeadline(t *testing.T) {
	f := newVoiceFixture(t)
	_, key := f.addKey(t, "keyA", SunoKeyBillingCalls, nil)
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	f.addAccount(t, "acc2", 2, "tok2")
	voice := f.seedVoice(t, key, a1, "en")

	if err := f.voiceUC.Rebuild(context.Background(), SunoVoiceBindPayload{VoiceID: voice.ID, DeadlineAt: time.Now().Add(-time.Second)}); err != nil {
		t.Fatalf("rebuild after the deadline: %v", err)
	}
	if f.driver.callCount() != 0 {
		t.Fatalf("a rebuild after the deadline called Suno: %v", f.driver.calls)
	}
	if stored, _ := f.voices.GetVoice(context.Background(), voice.ID); stored.State != VoiceStateReady {
		t.Errorf("voice = %+v; giving up must leave it as it was", stored)
	}
}

// Retries exhausted on a failure that may pass next time leave the voice
// alone; only a failure that cannot pass does damage.
func TestMarkBindFailed(t *testing.T) {
	f := newVoiceFixture(t)
	voice := &SunoVoice{ID: uuid.New()}
	_ = f.voices.EnrolVoice(context.Background(), voice, &SunoVoiceInstance{AccountID: uuid.New(), NativePersonaID: "p"}, "")

	if err := f.voiceUC.MarkBindFailed(context.Background(), voice, errors.New("volcengine http 503")); err != nil {
		t.Fatal(err)
	}
	if stored, _ := f.voices.GetVoice(context.Background(), voice.ID); stored.State != VoiceStateReady {
		t.Errorf("voice = %+v; a transient failure must not change it", stored)
	}
	if err := f.voiceUC.MarkBindFailed(context.Background(), voice, ErrVoiceSampleMissing); err != nil {
		t.Fatal(err)
	}
	if stored, _ := f.voices.GetVoice(context.Background(), voice.ID); stored.State != VoiceStateError {
		t.Errorf("voice = %+v; want it in error", stored)
	}
}

// --- housekeeping ---

func TestPruneVoiceEnrolment(t *testing.T) {
	f := newVoiceFixture(t)
	_, key := f.addKey(t, "keyA", SunoKeyBillingCalls, nil)
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	ctx := context.Background()
	old := time.Now().Add(-2 * VoiceOrphanAge)

	// An abandoned source recording, with its sample, and an old phrase.
	_ = f.enrolments.CreateVoiceRecording(ctx, &SunoVoiceRecording{ID: "rec-old", AccountID: a1.ID, APIKeyID: key.ID, Kind: VoiceRecordingSource, SampleObjectKey: "voices/recordings/rec-old/sample.wav", CreatedAt: old})
	_, _ = f.store.Put(ctx, "voices/recordings/rec-old/sample.wav", bytes.NewReader([]byte("x")), 1, "audio/wav")
	_ = f.enrolments.CreateVoicePhrase(ctx, &SunoVoicePhraseRecord{ID: "phrase-old", AccountID: a1.ID, APIKeyID: key.ID, CreatedAt: old})
	// A voice's recording, and a recent recording still being enrolled.
	f.seedVoice(t, key, a1, "en")
	_ = f.enrolments.CreateVoiceRecording(ctx, &SunoVoiceRecording{ID: "rec-new", AccountID: a1.ID, APIKeyID: key.ID, Kind: VoiceRecordingSource, CreatedAt: time.Now()})

	recordings, phrases, err := f.voiceUC.PruneVoiceEnrolment(ctx, time.Now().Add(-VoiceOrphanAge))
	if err != nil || recordings != 1 || phrases != 1 {
		t.Fatalf("pruned %d recordings, %d phrases, %v; want 1 and 1", recordings, phrases, err)
	}
	if _, err := f.enrolments.GetVoiceRecording(ctx, "rec-old"); !errors.Is(err, ErrVoiceRecordingNotFound) {
		t.Errorf("the abandoned recording is still there: %v", err)
	}
	if _, err := f.store.Stat(ctx, "voices/recordings/rec-old/sample.wav"); !errors.Is(err, ErrObjectNotFound) {
		t.Errorf("the abandoned sample is still there: %v", err)
	}
	for _, id := range []string{"rec-seed", "rec-new"} {
		if _, err := f.enrolments.GetVoiceRecording(ctx, id); err != nil {
			t.Errorf("recording %s was pruned: %v", id, err)
		}
	}
}

// A long source recording with vocal_start_s=60, vocal_end_s=90 is forwarded
// verbatim to Suno while the sliced 30s WAV is stored for rebuilds; when the
// voice is later rebuilt on another account, the stored slice is uploaded with
// 0..30 (not 60..90).
func TestVoiceSourcePassthroughAndOffsetRebuild(t *testing.T) {
	f := newVoiceFixture(t)
	rawKey, key := f.addKey(t, "keyA", SunoKeyBillingCalls, nil)
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	f.addAccount(t, "acc2", 2, "tok2")

	f.audio.wav = []byte("sliced-30s-wav")
	f.audio.duration = 30
	f.audio.detectedExt = "flac"

	rawSource := []byte("raw-long-flac-audio")
	resp := f.call(t, rawKey, voiceRecordingRoute(SunoVoiceRecordingParams{
		VocalStartS: 60,
		VocalEndS:   90,
		Ext:         ".flac",
	}), http.MethodPost, "/v0/voices/recordings", rawSource)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("source upload: %d %s", resp.StatusCode, resp.Body)
	}
	if len(f.driver.uploads) != 1 {
		t.Fatalf("uploads = %d, want 1", len(f.driver.uploads))
	}
	srcUpload := f.driver.uploads[0]
	if string(srcUpload.Audio) != string(rawSource) || srcUpload.Extension != "flac" ||
		srcUpload.VocalStartS != 60 || srcUpload.VocalEndS != 90 {
		t.Fatalf("source upload = %+v; want verbatim raw flac with range 60..90", srcUpload)
	}

	// Enrol voice using the source recording so we can test Rebuild.
	ctx := context.Background()
	voice := &SunoVoice{
		ID:                uuid.New(),
		APIKeyID:          key.ID,
		SourceRecordingID: "rec-1",
		Name:              "OffsetVoice",
		Language:          "zh",
	}
	if err := f.voices.EnrolVoice(ctx, voice, &SunoVoiceInstance{
		AccountID:         a1.ID,
		NativePersonaID:   "persona-old",
		SourceRecordingID: "rec-1",
	}, ""); err != nil {
		t.Fatalf("enrol voice: %v", err)
	}

	// Rebuild on acc2 should upload the stored sliced WAV with range 0..30.
	f.driver.uploads = nil
	if err := f.voiceUC.Rebuild(ctx, SunoVoiceBindPayload{
		VoiceID:    voice.ID,
		Exclude:    []uuid.UUID{a1.ID},
		DeadlineAt: time.Now().Add(10 * time.Minute),
	}); err != nil {
		t.Fatalf("rebuild: %v", err)
	}
	if len(f.driver.uploads) < 1 {
		t.Fatalf("rebuild uploads = 0")
	}
	rebuiltSrc := f.driver.uploads[0]
	if string(rebuiltSrc.Audio) != "sliced-30s-wav" || rebuiltSrc.Extension != "wav" ||
		rebuiltSrc.VocalStartS != 0 || rebuiltSrc.VocalEndS != 30 {
		t.Fatalf("rebuilt source upload = %+v; want sliced-30s-wav with range 0..30", rebuiltSrc)
	}
}

// --- listing ---

func TestVoiceLists(t *testing.T) {
	f := newVoiceFixture(t)
	rawKey, key := f.addKey(t, "keyA", SunoKeyBillingCalls, nil)
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	ctx := context.Background()
	ready := f.seedVoice(t, key, a1, "en")
	failed := f.seedVoice(t, key, a1, "zh")
	_ = f.voices.SetVoiceError(ctx, failed.ID, "sample refused")

	resp := f.call(t, rawKey, voiceRoute(VoiceStepListVoices, SunoCapVoiceRead), http.MethodGet, "/v0/voices", nil)
	body := decodeVoiceBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list: %d %s", resp.StatusCode, resp.Body)
	}
	voices := body["voices"].([]any)
	if len(voices) != 2 {
		t.Fatalf("voices = %v; want both, whatever their state", body)
	}
	first := voices[0].(map[string]any)
	last := voices[1].(map[string]any)
	// Newest first: the failed voice was seeded last.
	if first["id"] != failed.ID.String() || first["status"] != VoiceStateError || first["error"] != "sample refused" {
		t.Errorf("first voice = %v", first)
	}
	if last["id"] != ready.ID.String() || last["status"] != VoiceStateReady || last["error"] != nil || last["language"] != "en" {
		t.Errorf("second voice = %v", last)
	}

	// A pending verification is followed up with Suno.
	_ = f.enrolments.CreateVoiceVerification(ctx, &SunoVoiceVerification{ID: "ver-pending", AccountID: a1.ID, APIKeyID: key.ID, Status: VoiceVerificationPending})
	f.driver.match = func(string, int) *SunoVoiceVerificationResult {
		return &SunoVoiceVerificationResult{ID: "ver-pending", Status: "approved"}
	}
	resp = f.call(t, rawKey, voiceRoute(VoiceStepListVerifications, SunoCapVoiceEnroll), http.MethodGet, "/v0/voices/verifications", nil)
	body = decodeVoiceBody(t, resp)
	if resp.StatusCode != http.StatusOK || body["verifications"].([]any)[0].(map[string]any)["status"] != VoiceVerificationApproved {
		t.Fatalf("verifications: %d %s", resp.StatusCode, resp.Body)
	}
	if verification, _ := f.enrolments.GetVoiceVerification(ctx, "ver-pending"); verification.Status != VoiceVerificationApproved {
		t.Errorf("verification = %+v; want the refreshed status stored", verification)
	}
}
