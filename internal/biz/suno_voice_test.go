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
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/pkg/secure"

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
	used := time.Now()
	voice.LastUsedAt = &used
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

func (r *memVoiceRepo) EnrolClipVoice(_ context.Context, v *SunoVoice, inst *SunoVoiceInstance) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.voices[v.ID]; exists {
		return errors.New("duplicate key value violates unique constraint suno_voices_pkey")
	}
	voice := *v
	if voice.Source == "" {
		voice.Source = VoiceSourceGeneratedClip
	}
	if voice.State == "" {
		voice.State = VoiceStateReady
	}
	if voice.CreatedAt.IsZero() {
		voice.CreatedAt = time.Now()
	}
	used := time.Now()
	voice.LastUsedAt = &used
	r.voices[voice.ID] = &voice
	r.order = append(r.order, voice.ID)
	if inst != nil {
		created := *inst
		created.VoiceID = voice.ID
		if created.ID == uuid.Nil {
			created.ID = uuid.New()
		}
		created.Status = VoiceInstanceReady
		r.instances = append(r.instances, &created)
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
	if held, ok := r.leases[id]; ok {
		cp.BindLeaseUntil = &held
	} else if v.BindLeaseUntil != nil {
		until := *v.BindLeaseUntil
		cp.BindLeaseUntil = &until
	}
	if v.LastUsedAt != nil {
		used := *v.LastUsedAt
		cp.LastUsedAt = &used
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

func (r *memVoiceRepo) DeferBindLease(_ context.Context, id uuid.UUID, held, retryAt time.Time) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if cur, ok := r.leases[id]; !ok || !cur.Equal(held) {
		return false, nil
	}
	r.leases[id] = retryAt
	if v, ok := r.voices[id]; ok {
		v.BindFailureCount++
	}
	return true, nil
}

func (r *memVoiceRepo) HoldBindLease(_ context.Context, id uuid.UUID, held, until time.Time) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if cur, ok := r.leases[id]; !ok || !cur.Equal(held) {
		return false, nil
	}
	r.leases[id] = until
	return true, nil
}

func (r *memVoiceRepo) ResetBindFailures(_ context.Context, id uuid.UUID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if v, ok := r.voices[id]; ok {
		v.BindFailureCount = 0
	}
	return nil
}

func (r *memVoiceRepo) ReadyVoiceInstances(_ context.Context, voiceID uuid.UUID) ([]*SunoVoiceInstance, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*SunoVoiceInstance
	for _, inst := range r.instances {
		if inst.VoiceID == voiceID && inst.Status == VoiceInstanceReady {
			out = append(out, r.copy(inst))
		}
	}
	return out, nil
}

func (r *memVoiceRepo) ReadyVoiceInstancesOnAccount(_ context.Context, accountID uuid.UUID) ([]*SunoVoiceInstance, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*SunoVoiceInstance
	for _, inst := range r.instances {
		if inst.AccountID == accountID && inst.Status == VoiceInstanceReady {
			out = append(out, r.copy(inst))
		}
	}
	return out, nil
}

func (r *memVoiceRepo) VoiceInstances(_ context.Context, voiceID uuid.UUID) ([]*SunoVoiceInstance, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*SunoVoiceInstance
	for i := len(r.instances) - 1; i >= 0; i-- {
		if inst := r.instances[i]; inst.VoiceID == voiceID {
			out = append(out, r.copy(inst))
		}
	}
	slices.SortStableFunc(out, func(a, b *SunoVoiceInstance) int { return b.Generation - a.Generation })
	return out, nil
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

func (r *memVoiceRepo) MarkVoiceInstanceUnavailable(_ context.Context, instanceID uuid.UUID, reason string, at time.Time) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, inst := range r.instances {
		if inst.ID == instanceID && inst.Status == VoiceInstanceReady {
			inst.Status, inst.UnavailableReason = VoiceInstanceUnavailable, reason
			checked := at
			inst.LastCheckedAt = &checked
			return true, nil
		}
	}
	return false, nil
}

func (r *memVoiceRepo) RestoreVoiceInstance(_ context.Context, instanceID uuid.UUID, from string, at time.Time) (*SunoVoiceInstance, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var target *SunoVoiceInstance
	for _, inst := range r.instances {
		if inst.ID == instanceID && inst.Status == VoiceInstanceUnavailable && inst.UnavailableReason == from {
			target = inst
		}
	}
	if target == nil {
		return nil, nil
	}
	for _, inst := range r.instances {
		if inst.VoiceID == target.VoiceID && inst.AccountID == target.AccountID && inst.Status == VoiceInstanceReady {
			return nil, nil
		}
	}
	target.Status, target.UnavailableReason = VoiceInstanceReady, ""
	checked := at
	target.LastCheckedAt = &checked
	return r.copy(target), nil
}

func (r *memVoiceRepo) RetagVoiceInstance(_ context.Context, instanceID uuid.UUID, from, to string, at time.Time) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, inst := range r.instances {
		if inst.ID == instanceID && inst.Status == VoiceInstanceUnavailable && inst.UnavailableReason == from {
			inst.UnavailableReason = to
			checked := at
			inst.LastCheckedAt = &checked
			return true, nil
		}
	}
	return false, nil
}

func (r *memVoiceRepo) ClaimStaleEviction(_ context.Context, instanceID uuid.UUID, before, at time.Time) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, inst := range r.instances {
		if inst.ID == instanceID && inst.Status == VoiceInstanceUnavailable && inst.UnavailableReason == VoiceInstanceEvicting &&
			inst.LastCheckedAt != nil && inst.LastCheckedAt.Before(before) {
			inst.UnavailableReason = VoiceInstanceEvicted
			checked := at
			inst.LastCheckedAt = &checked
			return true, nil
		}
	}
	return false, nil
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
			if inst.Status == VoiceInstanceReady && inst.AccountID == accountID && inst.NativePersonaID != nativePersonaID {
				inst.Status, inst.UnavailableReason = VoiceInstanceUnavailable, VoiceInstanceSuperseded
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

func (r *memVoiceRepo) TouchVoiceUsed(_ context.Context, voiceID uuid.UUID, at time.Time, minInterval time.Duration) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if v, ok := r.voices[voiceID]; ok && (v.LastUsedAt == nil || v.LastUsedAt.Before(at.Add(-minInterval))) {
		used := at
		v.LastUsedAt = &used
	}
	return nil
}

// leastRecentlyUsed returns the ready instances (on the account, when one is
// named) of voices last used before before, least recently used first.
func (r *memVoiceRepo) leastRecentlyUsed(before time.Time, accountID *uuid.UUID, limit int) []*SunoVoiceInstance {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*SunoVoiceInstance
	for _, inst := range r.instances {
		if inst.Status != VoiceInstanceReady || (accountID != nil && inst.AccountID != *accountID) {
			continue
		}
		v := r.voices[inst.VoiceID]
		if v == nil || (v.LastUsedAt != nil && !v.LastUsedAt.Before(before)) {
			continue
		}
		out = append(out, r.copy(inst))
	}
	used := func(inst *SunoVoiceInstance) time.Time {
		if v := r.voices[inst.VoiceID]; v.LastUsedAt != nil {
			return *v.LastUsedAt
		}
		return time.Time{}
	}
	slices.SortStableFunc(out, func(a, b *SunoVoiceInstance) int { return used(a).Compare(used(b)) })
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

func (r *memVoiceRepo) EvictionCandidatesOnAccount(_ context.Context, accountID uuid.UUID, idleBefore time.Time, limit int) ([]*SunoVoiceInstance, error) {
	return r.leastRecentlyUsed(idleBefore, &accountID, limit), nil
}

// DormantVoiceInstances does not filter by account here: the account
// filter is SQL, covered by the data tests.
func (r *memVoiceRepo) DormantVoiceInstances(_ context.Context, dormantBefore, _ time.Time, limit int) ([]*SunoVoiceInstance, error) {
	return r.leastRecentlyUsed(dormantBefore, nil, limit), nil
}

// lastUsed backdates when the voice was last used (and made, when that was
// later).
func (r *memVoiceRepo) lastUsed(id uuid.UUID, at time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.voices[id].LastUsedAt = &at
	if r.voices[id].CreatedAt.After(at) {
		r.voices[id].CreatedAt = at
	}
}

// readyOn returns the voice's ready instances' accounts.
func (r *memVoiceRepo) readyAccounts(voiceID uuid.UUID) []uuid.UUID {
	instances, _ := r.ReadyVoiceInstances(context.Background(), voiceID)
	out := make([]uuid.UUID, len(instances))
	for i, inst := range instances {
		out[i] = inst.AccountID
	}
	return out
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

// backdateChecked moves when an instance last changed state back to at.
func (r *memVoiceRepo) backdateChecked(instanceID uuid.UUID, at time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, inst := range r.instances {
		if inst.ID == instanceID {
			inst.LastCheckedAt = &at
		}
	}
}

// endBackoff lets the back-off a failed rebuild left on the voice run out.
func (r *memVoiceRepo) endBackoff(id uuid.UUID) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.leases, id)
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

func (r *memVoiceEnrolmentRepo) DeleteVoiceRecording(_ context.Context, id string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, ok := r.recordings[id]
	if !ok || rec.VoiceID != nil {
		return false, nil
	}
	delete(r.recordings, id)
	return true, nil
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
	mu            sync.Mutex
	binds         []SunoVoiceBindPayload
	creates       []SunoVoiceCreatePayload
	fromAudio     []SunoVoiceFromAudioPayload
	accountChecks []SunoVoiceAccountCheckPayload
	createErr     error
}

func (q *memVoiceQueue) EnqueueVoiceAccountCheck(_ context.Context, p SunoVoiceAccountCheckPayload) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.accountChecks = append(q.accountChecks, p)
	return nil
}

// popBinds returns the rebuilds queued so far and forgets them.
func (q *memVoiceQueue) popBinds() []SunoVoiceBindPayload {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := q.binds
	q.binds = nil
	return out
}

func (q *memVoiceQueue) EnqueueVoiceBind(_ context.Context, p SunoVoiceBindPayload, _ time.Duration) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.binds = append(q.binds, p)
	return nil
}

func (q *memVoiceQueue) EnqueueVoiceCreate(_ context.Context, p SunoVoiceCreatePayload, _ time.Duration) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.createErr != nil {
		return q.createErr
	}
	q.creates = append(q.creates, p)
	return nil
}

func (q *memVoiceQueue) EnqueueVoiceFromAudio(_ context.Context, p SunoVoiceFromAudioPayload, _ time.Duration) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.fromAudio = append(q.fromAudio, p)
	return nil
}

func (q *memVoiceQueue) popFromAudio() (SunoVoiceFromAudioPayload, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.fromAudio) == 0 {
		return SunoVoiceFromAudioPayload{}, false
	}
	p := q.fromAudio[0]
	q.fromAudio = q.fromAudio[1:]
	return p, true
}

func (q *memVoiceQueue) popCreate() (SunoVoiceCreatePayload, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.creates) == 0 {
		return SunoVoiceCreatePayload{}, false
	}
	p := q.creates[0]
	q.creates = q.creates[1:]
	return p, true
}

type fakeVoiceCloner struct {
	mu    sync.Mutex
	calls []VoiceSpeechInput
	wav   []byte
	// err is returned once per entry of errs, then on every call.
	errs []error
	err  error
	// unsupported lists languages the fake provider cannot clone; a
	// rebuild of such a voice ends before anything is asked of Suno.
	unsupported map[string]bool
}

// Supports is what a rebuild asks the cloner before it enrolls a voice.
func (c *fakeVoiceCloner) Supports(_ context.Context, language string) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.unsupported[strings.ToLower(language)], nil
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
	mp3         []byte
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

func (c *fakeAudioConverter) ToStereoWAV(_ context.Context, _ []byte, ext string) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	c.exts = append(c.exts, ext)
	if c.err != nil {
		return nil, c.err
	}
	return c.wav, nil
}

func (c *fakeAudioConverter) ToMP3(_ context.Context, _ []byte, ext string) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	c.exts = append(c.exts, ext)
	if c.err != nil {
		return nil, c.err
	}
	if len(c.mp3) > 0 {
		return c.mp3, nil
	}
	return []byte("ID3-fake-mp3-bytes"), nil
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

// fakeVoiceDriver is a driver with voice support whose Suno answers are
// scripted. Accounts are told apart by their access token.
type fakeVoiceDriver struct {
	caps map[SunoCapability]bool

	personas     *SunoPersonaList
	fullSlots    map[string]bool  // token -> no room for another voice
	listErr      map[string]error // token -> error from ListVoicePersonas
	persona      *SunoPersona
	phrase       *SunoVoicePhrase
	match        func(token string, attempt int) *SunoVoiceVerificationResult
	verifyErr    error            // error returned by SubmitVoiceVerification
	stemFailures map[string]error // token -> error for the first stem request
	clipVocal    *SunoProcessedVoice
	clipVocalErr error
	clipMedia    []byte
	clipMediaErr error
	clipPersona  *SunoPersona
	clipCreateFn func(in SunoUpstreamRequest, req SunoCreateClipVoiceRequest) (*SunoPersona, error)
	uploadStatus string                // status returned by UploadVoiceRecording (defaults to "complete")
	trashErr     error                 // error from moving a persona to the trash
	undoErr      error                 // error from bringing a persona back from the trash
	stillTrashed bool                  // an undo answers 200 with the persona still trashed
	trashHook    func()                // runs as a persona is moved to the trash
	trashed      map[string]bool       // persona -> in the trash
	generateResp *SunoUpstreamResponse // Suno's answer to a forwarded generation (any non-voice path)
	// generateFor answers a forwarded generation on one account (by token).
	generateFor map[string]*SunoUpstreamResponse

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
		listErr:   map[string]error{},
		trashed:   map[string]bool{},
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
		if resp := d.generateFor[req.AccessToken]; resp != nil {
			return resp, nil
		}
		if d.generateResp != nil {
			return d.generateResp, nil
		}
		return &SunoUpstreamResponse{StatusCode: http.StatusOK, ContentType: "application/json", Body: []byte(`{"id":"clip-1","status":"submitted"}`)}, nil
	}
	q, _ := url.ParseQuery(req.RawQuery)
	switch {
	case req.Method == http.MethodGet && segs[len(segs)-1] == "phrase":
		if full := d.slotsFull(req); full != nil {
			return full, nil
		}
		phrase, err := d.GetVoiceVerificationPhrase(ctx, req, q.Get("language"))
		if err != nil {
			return fakeVoiceError(err), nil
		}
		return fakeVoiceJSON(http.StatusOK, map[string]string{"phrase_id": phrase.PhraseID, "phrase_text": phrase.PhraseText}), nil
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

func (d *fakeVoiceDriver) ListVoicePersonas(_ context.Context, in SunoUpstreamRequest) (*SunoPersonaList, error) {
	d.record("personas", in)
	if err := d.listErr[in.AccessToken]; err != nil {
		return nil, err
	}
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

func (d *fakeVoiceDriver) TrashVoicePersona(_ context.Context, in SunoUpstreamRequest, personaID string, undo bool) (*SunoPersona, error) {
	if undo {
		d.record("undo-trash", in)
		if d.undoErr != nil {
			return nil, d.undoErr
		}
	} else {
		d.record("trash", in)
		if d.trashHook != nil {
			d.trashHook()
		}
		if d.trashErr != nil {
			return nil, d.trashErr
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	trashed := !undo
	if undo && d.stillTrashed {
		trashed = true
	}
	d.trashed[personaID] = trashed
	return &SunoPersona{ID: personaID, IsTrashed: trashed}, nil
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
	status := d.uploadStatus
	if status == "" {
		status = "complete"
	}
	return &SunoProcessedVoice{
		ID:               fmt.Sprintf("clip-%d", n),
		Status:           status,
		VoiceRecordingID: fmt.Sprintf("rec-%d", n),
		VocalStartS:      req.VocalStartS,
		VocalEndS:        req.VocalEndS,
	}, nil
}

func (d *fakeVoiceDriver) ExtractClipVocal(_ context.Context, in SunoUpstreamRequest, req SunoClipVocalRequest) (*SunoProcessedVoice, error) {
	d.record("clip-vox-stem", in)
	if d.clipVocalErr != nil {
		return nil, d.clipVocalErr
	}
	if d.clipVocal != nil {
		cp := *d.clipVocal
		return &cp, nil
	}
	return &SunoProcessedVoice{
		ID:            "proc-clip-vocal-1",
		Status:        "complete",
		SourceClipID:  req.ClipID,
		VocalAudioURL: "https://suno-data-uploads.s3.amazonaws.com/studio/uploads/processed_1_vocals.m4a",
		VocalStartS:   req.VocalStartS,
		VocalEndS:     req.VocalEndS,
	}, nil
}

func (d *fakeVoiceDriver) CreateClipVoicePersona(_ context.Context, in SunoUpstreamRequest, req SunoCreateClipVoiceRequest) (*SunoPersona, error) {
	d.record("create-clip-voice", in)
	if d.clipCreateFn != nil {
		return d.clipCreateFn(in, req)
	}
	if d.clipPersona != nil {
		cp := *d.clipPersona
		return &cp, nil
	}
	return &SunoPersona{
		ID:          "native-clip-voice-1",
		Name:        req.Name,
		Description: req.Description,
		PersonaType: "vox",
		Source:      "generated_clip",
		RootClipID:  req.RootClipID,
		ImageURL:    "https://cdn2.suno.ai/image_clip_voice.jpeg",
		VocalStartS: req.VocalStartS,
		VocalEndS:   req.VocalEndS,
	}, nil
}

func (d *fakeVoiceDriver) FetchClipAudio(_ context.Context, _ SunoUpstreamRequest, _, _ string) ([]byte, string, error) {
	return d.clipMedia, "audio/mp4", d.clipMediaErr
}

func (d *fakeVoiceDriver) FetchMedia(_ context.Context, _ SunoUpstreamRequest, _ string) ([]byte, string, error) {
	if d.clipMediaErr != nil {
		return nil, "", d.clipMediaErr
	}
	if len(d.clipMedia) > 0 {
		return d.clipMedia, "audio/m4a", nil
	}
	return []byte("fake-m4a-vocals"), "audio/m4a", nil
}

func (d *fakeVoiceDriver) SubmitVoiceVerification(_ context.Context, in SunoUpstreamRequest, req SunoVoiceVerificationRequest) (*SunoVoiceVerificationResult, error) {
	d.record("verify", in)
	d.mu.Lock()
	d.verifications = append(d.verifications, req)
	n := len(d.verifications)
	verr := d.verifyErr
	d.mu.Unlock()
	if verr != nil {
		return nil, verr
	}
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
	voices      *memVoiceRepo
	enrolments  *memVoiceEnrolmentRepo
	tasks       *memSunoTaskRepo
	clipQueue   *memSunoClipQueue
	queue       *memVoiceQueue
	cloner      *fakeVoiceCloner
	audio       *fakeAudioConverter
	store       *voiceObjectStore
	driver      *fakeVoiceDriver
	voiceUC     *SunoVoiceUsecase
	fileRepo    *memSunoFileRepo
	fileQueue   *memSunoFileQueue
	fileFetcher *fakeRemoteFetcher
	fileUC      *SunoFileUsecase
}

// newVoiceFixture wires the gateway to a voice usecase backed by fakes.
func newVoiceFixture(t *testing.T) *voiceFixture {
	t.Helper()
	g := newGatewayFixture()
	driver := newFakeVoiceDriver()
	voices := newMemVoiceRepo()
	enrol := newMemVoiceEnrolmentRepo()
	voices.enrol = enrol
	tasks := newMemSunoTaskRepo()
	clipQueue := &memSunoClipQueue{}
	queue := &memVoiceQueue{}
	cloner := &fakeVoiceCloner{wav: []byte("synthesized phrase wav")}
	audio := &fakeAudioConverter{wav: []byte("converted sample wav"), duration: 12}
	store := &voiceObjectStore{objects: map[string][]byte{}}
	pipeline := NewSunoClipPipelineUsecase(newMemSunoClipRepo(), tasks, clipQueue, store, g.accRepo, g.tokens, nil, []SunoDriver{driver})
	uc := NewSunoGatewayUsecase(g.keyUC, g.keyRepo, g.accRepo, g.stateRepo, g.resRepo, g.logRepo, g.tokens, nil, pipeline, []SunoDriver{driver})
	voiceUC := NewSunoVoiceUsecase(voices, enrol, tasks, g.keyRepo, g.accRepo, g.stateRepo, g.tokens, nil, store, []SunoDriver{driver}, cloner, audio, queue, g.logRepo)
	voiceUC.UseClipSources(g.resRepo, pipeline.clips)
	// One copy a group unless a test asks for more.
	tuning := DefaultSunoTuning()
	tuning.VoiceInstancesPerGroup = 1
	voiceUC.UseTuning(tuning)
	uc.UseTuning(tuning)
	uc.UseVoices(voiceUC)
	fileRepo := newMemSunoFileRepo()
	fileQueue := &memSunoFileQueue{}
	fileFetcher := &fakeRemoteFetcher{}
	fileUC := NewSunoFileUsecase(fileRepo, store, fileQueue, fileFetcher, g.keyUC, nil)
	fileUC.waitPollInterval = time.Millisecond
	voiceUC.fileWaitWindow = 5 * time.Millisecond
	uc.fileWaitWindow = 5 * time.Millisecond
	uc.UseFiles(fileUC)
	voiceUC.UseFiles(fileUC)
	return &voiceFixture{
		gatewayFixture: &gatewayFixture{
			keyRepo: g.keyRepo, keyUC: g.keyUC, accRepo: g.accRepo, stateRepo: g.stateRepo,
			resRepo: g.resRepo, logRepo: g.logRepo, tokens: g.tokens, uc: uc,
		},
		voices: voices, enrolments: enrol, tasks: tasks, clipQueue: clipQueue, queue: queue, cloner: cloner, audio: audio, store: store,
		driver: driver, voiceUC: voiceUC,
		fileRepo: fileRepo, fileQueue: fileQueue, fileFetcher: fileFetcher, fileUC: fileUC,
	}
}

func (f *voiceFixture) getTask(t *testing.T, rawKey, taskID string) *SunoGatewayResponse {
	t.Helper()
	return f.call(t, rawKey, &SunoGatewayRoute{
		Operation:     "generate",
		Capability:    SunoCapAudio,
		AffinityID:    taskID,
		LocalTaskRead: true,
	}, http.MethodGet, "/v0/tasks/"+taskID, nil)
}

// storeFile stores raw audio as a /v0/files object and returns its file_id.
func (f *voiceFixture) storeFile(t *testing.T, rawKey string, data []byte) string {
	t.Helper()
	file, err := f.uc.files.Create(context.Background(), rawKey, SunoFileCreateInput{Body: bytes.NewReader(data)})
	if err != nil {
		t.Fatalf("store file: %v", err)
	}
	return file.ID.String()
}

// submitVoiceCreate stores source & verification audio files (when FileID /
// VerificationFileID are empty) and calls POST /v0/voices.
func (f *voiceFixture) submitVoiceCreate(t *testing.T, rawKey string, params SunoVoiceCreateParams, srcAudio, verAudio []byte) *SunoGatewayResponse {
	t.Helper()
	if params.FileID == "" && srcAudio != nil {
		params.FileID = f.storeFile(t, rawKey, srcAudio)
	}
	if params.VerificationFileID == "" && verAudio != nil {
		params.VerificationFileID = f.storeFile(t, rawKey, verAudio)
	}
	return f.call(t, rawKey, voiceCreateRoute(params), http.MethodPost, "/v0/voices", nil)
}

// runVoiceCreate submits POST /v0/voices, runs one worker pass of
// ProcessVoiceCreate, and reads GET /v0/tasks/{task_id}.
func (f *voiceFixture) runVoiceCreate(t *testing.T, rawKey string, params SunoVoiceCreateParams, srcAudio, verAudio []byte) (string, map[string]any) {
	t.Helper()
	resp := f.submitVoiceCreate(t, rawKey, params, srcAudio, verAudio)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /v0/voices: %d %s", resp.StatusCode, resp.Body)
	}
	sub := decodeVoiceBody(t, resp)
	taskID, _ := sub["task_id"].(string)
	if taskID == "" || sub["status"] != ClipUpstreamSubmitted {
		t.Fatalf("submission receipt = %v; want task_id and status=submitted", sub)
	}
	payload, ok := f.queue.popCreate()
	if !ok {
		t.Fatalf("no voice create task enqueued for task_id=%s", taskID)
	}
	if err := f.voiceUC.ProcessVoiceCreate(context.Background(), payload); err != nil {
		t.Fatalf("ProcessVoiceCreate(%s): %v", taskID, err)
	}
	taskResp := f.getTask(t, rawKey, taskID)
	if taskResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v0/tasks/%s: %d %s", taskID, taskResp.StatusCode, taskResp.Body)
	}
	return taskID, decodeVoiceBody(t, taskResp)
}

func (f *voiceFixture) call(t *testing.T, rawKey string, route *SunoGatewayRoute, method, path string, body []byte) *SunoGatewayResponse {
	t.Helper()
	return f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method:      method,
		Path:        path,
		Body:        body,
		ContentType: "application/json",
		BearerToken: rawKey,
		Route:       route,
	})
}

func voiceRoute(step string, capability SunoCapability) *SunoGatewayRoute {
	return &SunoGatewayRoute{Operation: VoiceOperationEnroll, VoiceStep: step, Capability: capability, AffinityMode: AffinityNone}
}

func voicePhraseRoute(language string) *SunoGatewayRoute {
	route := voiceRoute(VoiceStepPhrase, SunoCapVoiceEnroll)
	route.VoiceLanguage = language
	return route
}

func voiceCreateRoute(params SunoVoiceCreateParams) *SunoGatewayRoute {
	route := voiceRoute(VoiceStepCreate, SunoCapVoiceEnroll)
	route.VoiceCreate = params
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

// enrol walks the 2-step flow (GET /v0/voices/phrase -> POST /v0/voices)
// and returns the voice it created.
func (f *voiceFixture) enrol(t *testing.T, rawKey string, language string) (*SunoVoice, string) {
	t.Helper()
	resp := f.call(t, rawKey, voicePhraseRoute(language), http.MethodGet, "/v0/voices/phrase", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v0/voices/phrase: %d %s", resp.StatusCode, resp.Body)
	}
	phraseID, _ := decodeVoiceBody(t, resp)["phrase_id"].(string)
	_, taskBody := f.runVoiceCreate(t, rawKey, SunoVoiceCreateParams{
		PhraseID: phraseID,
		Name:     "My voice",
	}, []byte("mp3 bytes"), []byte("m4a bytes"))
	if taskBody["status"] != ClipUpstreamComplete {
		t.Fatalf("voice create task = %v; want complete", taskBody)
	}
	v, _ := taskBody["voice"].(map[string]any)
	voiceID, _ := v["id"].(string)
	if voiceID == "" {
		t.Fatalf("voice create task missing voice.id: %v", taskBody)
	}
	id := uuid.MustParse(voiceID)
	voice, err := f.voices.GetVoice(context.Background(), id)
	if err != nil {
		t.Fatalf("voice %s was not stored: %v", voiceID, err)
	}
	return voice, voiceID
}

// --- enrolment ---

// Voice enrolment is a 2-step flow: GET /v0/voices/phrase picks an eligible
// account and binds phrase_id -> account_id; POST /v0/voices queues a single
// async task that uploads source + verification recordings in parallel,
// verifies the speaker, archives the sample, and creates the gateway voice
// on that same upstream account.
func TestVoiceEnrolmentAsyncFlowKeepsOneAccount(t *testing.T) {
	f := newVoiceFixture(t)
	rawKey, key := f.addKey(t, "keyA")
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	f.addAccount(t, "acc2", 2, "tok2")
	ctx := context.Background()
	f.audio.detectedExt = "mp3"

	// 1. Fetch verification phrase: gateway picks a1 and persists phrase_id -> a1.
	resp := f.fetchPhraseWith(t, rawKey, "en")
	if body := decodeVoiceBody(t, resp); resp.StatusCode != http.StatusOK || body["phrase_id"] != "phrase-1" {
		t.Fatalf("phrase: %d %s", resp.StatusCode, resp.Body)
	}
	phrase, err := f.enrolments.GetVoicePhrase(ctx, "phrase-1")
	if err != nil || phrase.AccountID != a1.ID || phrase.Language != "en" || phrase.PhraseText != "read this phrase aloud" {
		t.Fatalf("phrase record = %+v, %v; want the text and account a1 in English", phrase, err)
	}
	callsAfterPhrase := f.driver.callCount()

	// 2. POST /v0/voices returns task_id synchronously without contacting Suno.
	resp = f.submitVoiceCreate(t, rawKey, SunoVoiceCreateParams{
		PhraseID:         "phrase-1",
		Name:             "My voice",
		Description:      "Warm vocal",
		UserInputStyles:  "indie pop",
		SingerSkillLevel: "pro",
	}, []byte("mp3 bytes"), []byte("m4a bytes"))
	sub := decodeVoiceBody(t, resp)
	if resp.StatusCode != http.StatusOK || sub["status"] != ClipUpstreamSubmitted || sub["task_id"] == "" {
		t.Fatalf("voice create receipt: %d %s", resp.StatusCode, resp.Body)
	}
	if f.driver.callCount() != callsAfterPhrase {
		t.Fatalf("POST /v0/voices must not contact Suno synchronously, got %v", f.driver.calls[callsAfterPhrase:])
	}
	if f.audio.calls != 0 {
		t.Fatalf("POST /v0/voices must not decode audio synchronously, got %d converter calls", f.audio.calls)
	}
	taskID := sub["task_id"].(string)

	// Worker decodes both files, uploads in parallel, verifies, and creates the voice.
	payload, ok := f.queue.popCreate()
	if !ok {
		t.Fatal("expected enqueued voice create task")
	}
	if err := f.voiceUC.ProcessVoiceCreate(ctx, payload); err != nil {
		t.Fatalf("ProcessVoiceCreate: %v", err)
	}
	// Source slice (ToWAVRange) + verification conversion (ToWAV) both ran with empty extension hint.
	if f.audio.calls != 2 || f.audio.rangeCalls != 1 || f.audio.exts[0] != "" || f.audio.maxSeconds[0] != VoiceVocalMaxSeconds {
		t.Fatalf("converter calls = %+v; want 2 conversions (1 range + 1 verification), no extension hint, capped at 30 s", f.audio)
	}

	// Polling GET /v0/tasks/{id} returns status=complete with the created voice.
	taskResp := f.getTask(t, rawKey, taskID)
	taskBody := decodeVoiceBody(t, taskResp)
	if taskResp.StatusCode != http.StatusOK || taskBody["status"] != ClipUpstreamComplete {
		t.Fatalf("GET /v0/tasks/%s: %d %s", taskID, taskResp.StatusCode, taskResp.Body)
	}
	vBody, _ := taskBody["voice"].(map[string]any)
	if vBody == nil || vBody["id"] == "" || vBody["id"] == "persona-1" {
		t.Fatalf("task.voice = %v; want gateway voice ID", vBody)
	}
	for k, want := range map[string]any{"name": "My voice", "status": "ready", "language": "en", "source": "recording"} {
		if vBody[k] != want {
			t.Errorf("created voice %s = %v, want %v", k, vBody[k], want)
		}
	}
	for _, forbidden := range []string{"is_owned", "is_public"} {
		if _, exists := vBody[forbidden]; exists {
			t.Errorf("created voice unexpectedly contains %s: %v", forbidden, vBody)
		}
	}

	// Both source and verification recordings were uploaded in parallel on a1.
	if len(f.driver.uploads) != 2 {
		t.Fatalf("uploads = %d, want 2", len(f.driver.uploads))
	}
	var srcUpload, verUpload *SunoVoiceRecordingUpload
	for i := range f.driver.uploads {
		u := &f.driver.uploads[i]
		if u.Verification {
			verUpload = u
		} else {
			srcUpload = u
		}
	}
	if srcUpload == nil || string(srcUpload.Audio) != "mp3 bytes" || srcUpload.Extension != "mp3" ||
		srcUpload.VocalStartS != 0 || srcUpload.VocalEndS != 12 ||
		!strings.HasPrefix(srcUpload.Filename, "persona-preview-") || !strings.HasSuffix(srcUpload.Filename, ".mp3") {
		t.Fatalf("source upload = %+v; want verbatim mp3 0..12s", srcUpload)
	}
	if verUpload == nil || string(verUpload.Audio) != "converted sample wav" || verUpload.Extension != "wav" ||
		!strings.HasPrefix(verUpload.Filename, "verification-") {
		t.Fatalf("verification upload = %+v; want converted wav", verUpload)
	}

	// Verification and persona creation both referenced the matching recording IDs.
	if len(f.driver.verifications) != 1 || len(f.driver.creates) != 1 {
		t.Fatalf("verifications=%d creates=%d; want 1, 1", len(f.driver.verifications), len(f.driver.creates))
	}
	match := f.driver.verifications[0]
	created := f.driver.creates[0]
	srcRecID := match.VoiceRecordingID
	if srcRecID == "" || match.VerificationRecordingID == "" || srcRecID == match.VerificationRecordingID || match.PhraseID != "phrase-1" {
		t.Fatalf("submitted match = %+v", match)
	}
	if created.Name != "My voice" || created.VocalStartS != 0 || created.VocalEndS != 12 ||
		created.VoiceRecordingID != srcRecID || created.VerificationID != "ver-1" || !created.IsVoiceRecording || created.IsPublic {
		t.Errorf("persona request = %+v", created)
	}

	voiceID := uuid.MustParse(vBody["id"].(string))
	voice, err := f.voices.GetVoice(ctx, voiceID)
	if err != nil || voice.Name != "My voice" || voice.Language != "en" || voice.SourceRecordingID != srcRecID || voice.APIKeyID != key.ID {
		t.Fatalf("voice record = %+v, %v", voice, err)
	}
	instance := f.voices.instance(voiceID, a1.ID)
	if instance == nil || instance.NativePersonaID != "persona-1" || instance.Generation != 1 || instance.SourceRecordingID != srcRecID {
		t.Fatalf("instance = %+v; want persona ready on a1", instance)
	}
	if rec, _ := f.enrolments.GetVoiceRecording(ctx, srcRecID); rec == nil || rec.VoiceID == nil || *rec.VoiceID != voiceID || rec.SampleObjectKey != VoiceSampleObjectKey(srcRecID) {
		t.Errorf("source recording = %+v; want linked to voice %s", rec, voiceID)
	}
	if sample, err := f.store.Open(ctx, VoiceSampleObjectKey(srcRecID)); err != nil {
		t.Fatalf("the archived sample was not kept: %v", err)
	} else if b, _ := io.ReadAll(sample); string(b) != "converted sample wav" {
		t.Fatalf("kept sample = %q", b)
	}
	if v, _ := f.enrolments.GetVoiceVerification(ctx, "ver-1"); v == nil || v.VoiceID == nil || *v.VoiceID != voiceID {
		t.Errorf("verification = %+v; want linked to voice %s", v, voiceID)
	}
	if _, err := f.enrolments.GetVoicePhrase(ctx, "phrase-1"); !errors.Is(err, ErrVoicePhraseNotFound) {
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

// POST /v0/voices validates phrase_id ownership, account group isolation, and
// required fields before contacting Suno.
func TestVoiceCreateValidatesPhraseAndGroupIsolation(t *testing.T) {
	f := newVoiceFixture(t)
	ctx := context.Background()
	grpA := uuid.New()
	grpB := uuid.New()
	a1 := f.addAccount(t, "acc-grpA", 1, "tok1")
	_, _ = f.accRepo.Update(ctx, a1.ID, SunoAccountUpdateInput{Name: a1.Name, Priority: a1.Priority, Weight: a1.Weight, GroupID: &grpA})
	rawKeyA, keyA := f.addKey(t, "keyA")
	keyA.GroupID = &grpA
	f.keyRepo.keys[keyA.ID] = keyA
	rawKeyB, keyB := f.addKey(t, "keyB")
	keyB.GroupID = &grpB
	f.keyRepo.keys[keyB.ID] = keyB

	// Unknown phrase_id -> 404 not_found.
	wantVoiceError(t, f.submitVoiceCreate(t, rawKeyA, SunoVoiceCreateParams{
		PhraseID: "phrase-missing", Name: "My voice",
	}, []byte("mp3"), []byte("m4a")), http.StatusNotFound, "not_found")

	// Cross-group phrase_id -> 503 pool_unavailable.
	_ = f.enrolments.CreateVoicePhrase(ctx, &SunoVoicePhraseRecord{
		ID: "phrase-grpA", AccountID: a1.ID, APIKeyID: keyA.ID, Language: "en", PhraseText: "hello",
	})
	wantVoiceError(t, f.submitVoiceCreate(t, rawKeyB, SunoVoiceCreateParams{
		PhraseID: "phrase-grpA", Name: "My voice",
	}, []byte("mp3"), []byte("m4a")), http.StatusServiceUnavailable, SunoCodePoolUnavailable)

	// Missing name -> 400 invalid_request.
	wantVoiceError(t, f.submitVoiceCreate(t, rawKeyA, SunoVoiceCreateParams{
		PhraseID: "phrase-grpA",
	}, []byte("mp3"), []byte("m4a")), http.StatusBadRequest, "invalid_request")

	if f.driver.callCount() != 0 {
		t.Fatalf("invalid create requests reached Suno: %v", f.driver.calls)
	}
}

// Speaker verification rejection and 422 expired phrase both fail the task fast
// without retrying or cooling down the upstream account.
func TestVoiceCreateFailsFastOnRejectedOrExpiredPhrase(t *testing.T) {
	t.Run("verification rejected", func(t *testing.T) {
		f := newVoiceFixture(t)
		rawKey, _ := f.addKey(t, "keyA")
		a1 := f.addAccount(t, "acc1", 1, "tok1")
		ctx := context.Background()
		f.driver.match = func(string, int) *SunoVoiceVerificationResult {
			return &SunoVoiceVerificationResult{ID: "ver-rej", Status: "rejected", RejectionReason: "voices_sound_different"}
		}

		if resp := f.fetchPhrase(t, rawKey); resp.StatusCode != http.StatusOK {
			t.Fatalf("phrase: %d %s", resp.StatusCode, resp.Body)
		}
		resp := f.submitVoiceCreate(t, rawKey, SunoVoiceCreateParams{PhraseID: "phrase-1", Name: "V"}, []byte("mp3"), []byte("m4a"))
		taskID := decodeVoiceBody(t, resp)["task_id"].(string)
		p, ok := f.queue.popCreate()
		if !ok {
			t.Fatal("expected queued task")
		}
		if err := f.voiceUC.ProcessVoiceCreate(ctx, p); err != nil {
			t.Fatalf("ProcessVoiceCreate: %v", err)
		}
		if _, requeued := f.queue.popCreate(); requeued {
			t.Fatal("rejected verification must NOT requeue")
		}
		body := decodeVoiceBody(t, f.getTask(t, rawKey, taskID))
		if body["status"] != ClipUpstreamError || !strings.Contains(fmt.Sprint(body["error"]), "voices_sound_different") {
			t.Fatalf("task = %v; want error mentioning voices_sound_different", body)
		}
		if acc, _ := f.accRepo.Get(ctx, a1.ID); acc.CooldownUntil != nil {
			t.Fatalf("account must not be cooled down on verification rejection: %v", acc.CooldownUntil)
		}
	})

	t.Run("422 expired phrase consumes phrase and fails fast", func(t *testing.T) {
		f := newVoiceFixture(t)
		rawKey, _ := f.addKey(t, "keyA")
		a1 := f.addAccount(t, "acc1", 1, "tok1")
		ctx := context.Background()
		f.driver.verifyErr = &SunoUpstreamError{
			StatusCode: http.StatusUnprocessableEntity,
			Code:       "invalid_request",
			Message:    "Verification phrase expired or not found.",
		}

		if resp := f.fetchPhrase(t, rawKey); resp.StatusCode != http.StatusOK {
			t.Fatalf("phrase: %d %s", resp.StatusCode, resp.Body)
		}
		resp := f.submitVoiceCreate(t, rawKey, SunoVoiceCreateParams{PhraseID: "phrase-1", Name: "V"}, []byte("mp3"), []byte("m4a"))
		taskID := decodeVoiceBody(t, resp)["task_id"].(string)
		p, ok := f.queue.popCreate()
		if !ok {
			t.Fatal("expected queued task")
		}
		if err := f.voiceUC.ProcessVoiceCreate(ctx, p); err != nil {
			t.Fatalf("ProcessVoiceCreate: %v", err)
		}
		if _, requeued := f.queue.popCreate(); requeued {
			t.Fatal("422 expired phrase must NOT requeue")
		}
		body := decodeVoiceBody(t, f.getTask(t, rawKey, taskID))
		if body["status"] != ClipUpstreamError || !strings.Contains(fmt.Sprint(body["error"]), "expired") {
			t.Fatalf("task = %v; want error mentioning expired", body)
		}
		if _, err := f.enrolments.GetVoicePhrase(ctx, "phrase-1"); !errors.Is(err, ErrVoicePhraseNotFound) {
			t.Errorf("expired phrase was not consumed: %v", err)
		}
		if acc, _ := f.accRepo.Get(ctx, a1.ID); acc.CooldownUntil != nil {
			t.Fatalf("account must not be cooled down on 422 expired phrase: %v", acc.CooldownUntil)
		}
	})
}

// An account with no room for another voice is skipped on GET /v0/voices/phrase
// without being cooled down; when every account is full, the gateway answers
// 409 voice_slots_full.
func TestVoiceEnrolmentFullSlotsTryNextAccount(t *testing.T) {
	f := newVoiceFixture(t)
	rawKey, _ := f.addKey(t, "keyA")
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	a2 := f.addAccount(t, "acc2", 2, "tok2")
	f.driver.fullSlots["tok1"] = true
	ctx := context.Background()

	resp := f.fetchPhrase(t, rawKey)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v0/voices/phrase: %d %s", resp.StatusCode, resp.Body)
	}
	if tokens := f.driver.tokensFor("phrase"); len(tokens) != 1 || tokens[0] != "tok2" {
		t.Fatalf("phrase tokens = %v, want the second account's", tokens)
	}
	if phrase, _ := f.enrolments.GetVoicePhrase(ctx, "phrase-1"); phrase == nil || phrase.AccountID != a2.ID {
		t.Fatalf("phrase = %+v; want a2", phrase)
	}
	if acc, _ := f.accRepo.Get(ctx, a1.ID); acc.CooldownUntil != nil {
		t.Fatalf("the full account was cooled down until %v", acc.CooldownUntil)
	}

	// Follow-up POST /v0/voices runs on a2.
	_, taskBody := f.runVoiceCreate(t, rawKey, SunoVoiceCreateParams{PhraseID: "phrase-1", Name: "V"}, []byte("mp3"), []byte("m4a"))
	if taskBody["status"] != ClipUpstreamComplete {
		t.Fatalf("task = %v; want complete on acc2", taskBody)
	}
	for _, tok := range f.driver.tokensFor("upload") {
		if tok != "tok2" {
			t.Fatalf("upload used token %q; want tok2", tok)
		}
	}

	// With every account full, GET /v0/voices/phrase returns 409 voice_slots_full.
	f.driver.fullSlots["tok2"] = true
	wantVoiceError(t, f.fetchPhrase(t, rawKey), http.StatusConflict, "voice_slots_full")
	if acc, _ := f.accRepo.Get(ctx, a2.ID); acc.CooldownUntil != nil {
		t.Fatalf("the second full account was cooled down until %v", acc.CooldownUntil)
	}
}

// A new voice goes to an account that serves the default model before a
// free one, whatever their priorities, and to a free one only when the
// others have no room.
func TestVoiceEnrolmentPrefersAccountsWithTheDefaultModel(t *testing.T) {
	f := newVoiceFixture(t)
	rawKey, _ := f.addKey(t, "keyA")
	free := f.addAccount(t, "acc-free", 1, "tok1")
	f.addAccount(t, "acc-paid", 2, "tok2")
	f.serveOnly(t, free, StudioModelV6Mini)

	if resp := f.fetchPhrase(t, rawKey); resp.StatusCode != http.StatusOK {
		t.Fatalf("phrase: %d %s", resp.StatusCode, resp.Body)
	}
	if tokens := f.driver.tokensFor("phrase"); len(tokens) != 1 || tokens[0] != "tok2" {
		t.Fatalf("phrase tokens = %v; want the paid account's", tokens)
	}

	f.driver.fullSlots["tok2"] = true
	if resp := f.fetchPhrase(t, rawKey); resp.StatusCode != http.StatusOK {
		t.Fatalf("phrase fallback: %d %s", resp.StatusCode, resp.Body)
	}
	if tokens := f.driver.tokensFor("phrase"); len(tokens) != 2 || tokens[1] != "tok1" {
		t.Fatalf("phrase tokens = %v; want the free account's once the paid one is full", tokens)
	}
}

// A finished enrolment does not hold the key to its account: the next one
// may go wherever there is room.
func TestVoiceEnrolmentStartsFreshAfterAVoice(t *testing.T) {
	f := newVoiceFixture(t)
	rawKey, _ := f.addKey(t, "keyA")
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	a2 := f.addAccount(t, "acc2", 2, "tok2")
	f.enrol(t, rawKey, "en")

	f.driver.fullSlots["tok1"] = true
	resp := f.fetchPhraseWith(t, rawKey, "en")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("phrase: %d %s", resp.StatusCode, resp.Body)
	}
	if phrase, _ := f.enrolments.GetVoicePhrase(context.Background(), "phrase-1"); phrase == nil || phrase.AccountID != a2.ID {
		t.Fatalf("phrase record = %+v; want the account with room, not %s", phrase, a1.ID)
	}
}

func (f *voiceFixture) fetchPhrase(t *testing.T, rawKey string) *SunoGatewayResponse {
	t.Helper()
	return f.fetchPhraseWith(t, rawKey, "en")
}

func (f *voiceFixture) fetchPhraseWith(t *testing.T, rawKey, language string) *SunoGatewayResponse {
	t.Helper()
	return f.call(t, rawKey, voicePhraseRoute(language), http.MethodGet, "/v0/voices/phrase", nil)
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

// A phrase is bound to its issuing account. Once that account fails, POST
// /v0/voices says so without calling Suno; fetching a fresh phrase moves to
// another healthy account.
func TestVoiceEnrolmentPhraseAccountFails(t *testing.T) {
	f := newVoiceFixture(t)
	rawKey, _ := f.addKey(t, "keyA")
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	f.addAccount(t, "acc2", 2, "tok2")
	ctx := context.Background()

	if resp := f.fetchPhrase(t, rawKey); resp.StatusCode != http.StatusOK {
		t.Fatalf("phrase: %d %s", resp.StatusCode, resp.Body)
	}
	_ = f.accRepo.SetStatus(ctx, a1.ID, SunoAccountStatusError, "session revoked")
	calls := f.driver.callCount()

	wantVoiceError(t, f.submitVoiceCreate(t, rawKey, SunoVoiceCreateParams{
		PhraseID: "phrase-1", Name: "My voice",
	}, []byte("mp3"), []byte("m4a")), http.StatusServiceUnavailable, SunoCodePoolUnavailable)
	if f.driver.callCount() != calls {
		t.Fatalf("create with disabled phrase account reached Suno: %v", f.driver.calls[calls:])
	}

	// Fetching a new phrase automatically moves to a2, and POST /v0/voices runs on a2.
	f.driver.phrase = &SunoVoicePhrase{PhraseID: "phrase-2", PhraseText: "new phrase"}
	if resp := f.fetchPhrase(t, rawKey); resp.StatusCode != http.StatusOK {
		t.Fatalf("new phrase: %d %s", resp.StatusCode, resp.Body)
	}
	_, taskBody := f.runVoiceCreate(t, rawKey, SunoVoiceCreateParams{PhraseID: "phrase-2", Name: "My voice"}, []byte("mp3"), []byte("m4a"))
	if taskBody["status"] != ClipUpstreamComplete {
		t.Fatalf("create on a2 = %v; want complete", taskBody)
	}
	for i := calls; i < len(f.driver.tokens); i++ {
		if f.driver.tokens[i] != "tok2" {
			t.Errorf("call %d (%s) used token %q", i, f.driver.calls[i], f.driver.tokens[i])
		}
	}
}

// A voice speaks the language its phrase was fetched in, and a rebuild asks
// for its phrase in that language again.
func TestVoiceTakesTheLanguageOfItsPhrase(t *testing.T) {
	for _, lang := range []string{"en", "zh"} {
		t.Run(lang, func(t *testing.T) {
			f := newVoiceFixture(t)
			rawKey, _ := f.addKey(t, "keyA")
			f.addAccount(t, "acc1", 1, "tok1")
			voice, _ := f.enrol(t, rawKey, lang)
			if voice.Language != lang {
				t.Errorf("the voice speaks %q; want %q, the language of its phrase", voice.Language, lang)
			}
		})
	}
}

// A language is a short code. Which languages have a phrase is Suno's to
// say when asked, so the gateway only refuses what cannot be a code.
func TestVoiceLanguageIsACode(t *testing.T) {
	f := newVoiceFixture(t)
	rawKey, _ := f.addKey(t, "keyA")
	f.addAccount(t, "acc1", 1, "tok1")
	ctx := context.Background()

	for _, language := range []string{"e", "english", "en-US", "zh_CN", "123", "粤语"} {
		wantVoiceError(t, f.fetchPhraseWith(t, rawKey, language), http.StatusBadRequest, "invalid_request")
	}
	if f.driver.callCount() != 0 {
		t.Fatalf("a language that cannot be one reached Suno: %v", f.driver.calls)
	}
	for _, language := range []string{"id", "VI", "yue"} {
		resp := f.uc.Handle(ctx, SunoGatewayRequest{
			Method: http.MethodGet, Path: "/v0/voices/phrase", BearerToken: rawKey,
			RawQuery: url.Values{"language": {language}}.Encode(), Route: voicePhraseRoute(language),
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

// A voice create task that passes its deadline or exhausts retries ends
// cleanly as unknown/submit_timeout and deletes its temporary ObjectStore blobs.
func TestVoiceCreateAsyncTimeoutAndAbandon(t *testing.T) {
	f := newVoiceFixture(t)
	rawKey, _ := f.addKey(t, "keyA")
	f.addAccount(t, "acc1", 1, "tok1")
	ctx := context.Background()

	if resp := f.fetchPhrase(t, rawKey); resp.StatusCode != http.StatusOK {
		t.Fatalf("phrase: %d %s", resp.StatusCode, resp.Body)
	}

	// Past deadline -> unknown / submit_timeout.
	resp := f.submitVoiceCreate(t, rawKey, SunoVoiceCreateParams{PhraseID: "phrase-1", Name: "V"}, []byte("mp3 bytes"), []byte("m4a bytes"))
	taskID := decodeVoiceBody(t, resp)["task_id"].(string)
	p, ok := f.queue.popCreate()
	if !ok {
		t.Fatal("expected queued task")
	}
	p.DeadlineAt = time.Now().Add(-time.Second)
	if err := f.voiceUC.ProcessVoiceCreate(ctx, p); err != nil {
		t.Fatalf("ProcessVoiceCreate after deadline: %v", err)
	}
	body := decodeVoiceBody(t, f.getTask(t, rawKey, taskID))
	if body["status"] != ClipUpstreamError || body["error"] == nil {
		t.Fatalf("timed-out task response = %v; want status=error with message", body)
	}
	stored, err := f.tasks.Get(ctx, uuid.MustParse(taskID))
	if err != nil || stored.Status != ClipUpstreamUnknown || stored.ErrorStage != ClipErrStageSubmitTimeout {
		t.Fatalf("timed-out stored task = %+v, %v; want status=unknown error_stage=submit_timeout", stored, err)
	}

	// AbandonVoiceCreate on retry exhaustion -> unknown / submit_timeout.
	resp2 := f.submitVoiceCreate(t, rawKey, SunoVoiceCreateParams{PhraseID: "phrase-1", Name: "V2"}, []byte("mp3 bytes"), []byte("m4a bytes"))
	taskID2 := decodeVoiceBody(t, resp2)["task_id"].(string)
	p2, ok := f.queue.popCreate()
	if !ok {
		t.Fatal("expected second queued task")
	}
	f.voiceUC.AbandonVoiceCreate(ctx, p2, errors.New("storage read timeout"))
	body2 := decodeVoiceBody(t, f.getTask(t, rawKey, taskID2))
	if body2["status"] != ClipUpstreamError || body2["error"] == nil {
		t.Fatalf("abandoned task response = %v; want status=error with message", body2)
	}
	stored2, err := f.tasks.Get(ctx, uuid.MustParse(taskID2))
	if err != nil || stored2.Status != ClipUpstreamUnknown || stored2.ErrorStage != ClipErrStageSubmitTimeout {
		t.Fatalf("abandoned stored task = %+v, %v; want status=unknown error_stage=submit_timeout", stored2, err)
	}
}

func TestVoiceCreateRejectsUnusableSamples(t *testing.T) {
	f := newVoiceFixture(t)
	ctx := context.Background()
	rawKey, key := f.addKey(t, "keyA")
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	_ = f.enrolments.CreateVoicePhrase(ctx, &SunoVoicePhraseRecord{
		ID: "phrase-1", AccountID: a1.ID, APIKeyID: key.ID, Language: "en", PhraseText: "hello",
	})

	// Short sample fails asynchronously at file stage without touching Suno.
	f.audio.duration = 9
	taskID, body := f.runVoiceCreate(t, rawKey, SunoVoiceCreateParams{PhraseID: "phrase-1", Name: "V"}, []byte("short"), []byte("m4a"))
	if body["status"] != ClipUpstreamError || !strings.Contains(fmt.Sprint(body["error"]), "10 seconds") {
		t.Fatalf("short sample task %s: %v", taskID, body)
	}
	if stored, _ := f.tasks.Get(ctx, uuid.MustParse(taskID)); stored.ErrorStage != ClipErrStageFile {
		t.Fatalf("short sample error_stage = %q; want %q", stored.ErrorStage, ClipErrStageFile)
	}

	// Undecodable sample fails asynchronously at file stage without touching Suno.
	f.audio.duration, f.audio.err = 12, errors.New("the converter could not read the audio")
	taskID2, body2 := f.runVoiceCreate(t, rawKey, SunoVoiceCreateParams{PhraseID: "phrase-1", Name: "V"}, []byte("garbage"), []byte("m4a"))
	if body2["status"] != ClipUpstreamError || body2["error"] == nil {
		t.Fatalf("undecodable sample task %s: %v", taskID2, body2)
	}
	if stored, _ := f.tasks.Get(ctx, uuid.MustParse(taskID2)); stored.ErrorStage != ClipErrStageFile {
		t.Fatalf("undecodable sample error_stage = %q; want %q", stored.ErrorStage, ClipErrStageFile)
	}

	// Oversized ready file_id is still rejected synchronously with 400.
	f.audio.err = nil
	resp := f.submitVoiceCreate(t, rawKey, SunoVoiceCreateParams{PhraseID: "phrase-1", Name: "V"}, bytes.Repeat([]byte("a"), VoiceMaxUploadBytes+1), []byte("m4a"))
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
	rawKey, _ := g.addKey(t, "keyA")
	g.addAccount(t, "acc1", 1, "tok1")

	refuse := func(route *SunoGatewayRoute, method, path string, body []byte) {
		t.Helper()
		resp := g.uc.Handle(context.Background(), SunoGatewayRequest{Method: method, Path: path, Body: body, BearerToken: rawKey, Route: route})
		if body := decodeVoiceBody(t, resp); resp.StatusCode != http.StatusServiceUnavailable || body["code"] != "voice_cloning_disabled" {
			t.Errorf("%s %s: %d %s; want 503 voice_cloning_disabled", method, path, resp.StatusCode, resp.Body)
		}
	}
	refuse(&SunoGatewayRoute{Operation: VoiceOperationEnroll, VoiceStep: VoiceStepGetVoice, Capability: SunoCapVoiceRead, AffinityID: "some-voice"}, http.MethodGet, "/v0/voices/some-voice", nil)
	refuse(voicePhraseRoute(""), http.MethodGet, "/v0/voices/phrase", nil)
	refuse(generateWithVoiceRoute("some-voice"), http.MethodPost, "/v0/audio", []byte(`{"lyrics":"la"}`))

	// Enabled for enrolment but without a cloner, a generation whose voice
	// has no usable account (and is not merely cooling down) fails at once
	// with 409 voice_unavailable instead of queueing a task that can never rebuild.
	f := newVoiceFixture(t)
	f.voiceUC.cloner = nil
	rawKey2, key := f.addKey(t, "keyB")
	a1 := f.addAccount(t, "acc3", 3, "tok3")
	voice := f.seedVoice(t, key, a1, "en")
	_ = f.accRepo.SetCooldown(context.Background(), a1.ID, time.Now().Add(time.Hour), cooldownOutOfCredits)
	resp := f.call(t, rawKey2, generateWithVoiceRoute(voice.ID.String()), http.MethodPost, "/v0/audio", []byte(`{"lyrics":"la"}`))
	if body := decodeVoiceBody(t, resp); resp.StatusCode != http.StatusConflict || body["code"] != "voice_unavailable" || len(f.clipQueue.submits) != 0 {
		t.Fatalf("generation: %d %s (submits=%d); want 409 voice_unavailable without queueing", resp.StatusCode, resp.Body, len(f.clipQueue.submits))
	}
	if body := decodeVoiceBody(t, resp); body["error"] != voiceNotRebuildableClientMsg {
		t.Fatalf("error = %q; want %q", body["error"], voiceNotRebuildableClientMsg)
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
// serveOnly limits the models an account serves, as a free account's are.
func (f *voiceFixture) serveOnly(t *testing.T, acc *SunoAccount, mvs ...string) {
	t.Helper()
	models := make([]SunoAccountModel, 0, len(mvs))
	for _, mv := range mvs {
		models = append(models, SunoAccountModel{MV: mv})
	}
	if _, err := f.accRepo.Update(context.Background(), acc.ID, SunoAccountUpdateInput{Name: acc.Name, Priority: acc.Priority, Weight: acc.Weight, Models: models}); err != nil {
		t.Fatalf("limit models of %s: %v", acc.Name, err)
	}
}

func (f *voiceFixture) lose(t *testing.T, voice *SunoVoice, accountID uuid.UUID) {
	t.Helper()
	inst := f.voices.instance(voice.ID, accountID)
	if inst == nil {
		t.Fatalf("the voice has no instance on %s", accountID)
	}
	// A copy is out of service with its account: the account is disabled.
	if err := f.accRepo.SetStatus(context.Background(), accountID, SunoAccountStatusDisabled, ""); err != nil {
		t.Fatal(err)
	}
}

// newestReady returns the voice's most recently published ready instance.
func (r *memVoiceRepo) newestReady(voiceID uuid.UUID) (*SunoVoiceInstance, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var best *SunoVoiceInstance
	for _, inst := range r.instances {
		if inst.VoiceID == voiceID && inst.Status == VoiceInstanceReady && (best == nil || inst.Generation >= best.Generation) {
			best = inst
		}
	}
	return r.copy(best), nil
}

// instance and account name the first copy a resolution offers, if any.
func (r *VoiceResolution) instance() *SunoVoiceInstance {
	if r == nil || len(r.Candidates) == 0 {
		return nil
	}
	return r.Candidates[0].Instance
}

func (r *VoiceResolution) account() *SunoAccount {
	if r == nil || len(r.Candidates) == 0 {
		return nil
	}
	return r.Candidates[0].Account
}

func TestResolveVoice(t *testing.T) {
	f := newVoiceFixture(t)
	_, key := f.addKey(t, "keyA")
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	ctx := context.Background()

	if _, err := f.voiceUC.ResolveVoice(ctx, nil, "not-a-uuid"); !errors.Is(err, ErrSunoVoiceNotFound) {
		t.Errorf("unknown voice: %v", err)
	}

	voice := f.seedVoice(t, key, a1, "en")
	resolution, err := f.voiceUC.ResolveVoice(ctx, nil, voice.ID.String())
	if err != nil || resolution.instance() == nil || resolution.account().ID != a1.ID || resolution.Waiting {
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
	rawKey, key := f.addKey(t, "keyA")
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	f.addAccount(t, "acc2", 2, "tok2")
	ctx := context.Background()
	voice := f.seedVoice(t, key, a1, "en")
	voiceID := voice.ID.String()

	resp := f.call(t, rawKey, generateWithVoiceRoute(voiceID), http.MethodPost, "/v0/audio", []byte(`{"lyrics":"la"}`))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("generation: %d %s", resp.StatusCode, resp.Body)
	}
	if len(f.clipQueue.submits) != 1 {
		t.Fatalf("queued submits = %d, want 1", len(f.clipQueue.submits))
	}
	if err := f.uc.SubmitClip(ctx, f.clipQueue.submits[0]); err != nil {
		t.Fatalf("SubmitClip: %v", err)
	}
	forwarded := f.driver.forwarded[len(f.driver.forwarded)-1]
	if forwarded.AccessToken != "tok1" || forwarded.PersonaID != "persona-seed" {
		t.Fatalf("forwarded request = token %q persona %q; want the voice's account and persona", forwarded.AccessToken, forwarded.PersonaID)
	}

	// The account runs out of credits and enters out_of_credits cooldown.
	_ = f.accRepo.SetCooldown(ctx, a1.ID, time.Now().Add(time.Hour), cooldownOutOfCredits)
	resolution, err := f.voiceUC.ResolveVoice(ctx, nil, voiceID)
	if err != nil || !resolution.Waiting || resolution.Reason != voiceReasonNoCopy || resolution.instance() != nil {
		t.Fatalf("exhausted: %+v, %v", resolution, err)
	}
	// The copy is kept: it counts again once the account has credits.
	if inst := f.voices.instance(voice.ID, a1.ID); inst == nil || inst.Status != VoiceInstanceReady {
		t.Fatalf("instance = %+v; want it kept ready", inst)
	}
	if len(f.queue.binds) != 1 || f.queue.binds[0].VoiceID != voice.ID || f.queue.binds[0].Kind != VoiceBindNeed {
		t.Fatalf("queued rebuilds = %+v; want one rebuild for the waiting generation", f.queue.binds)
	}
	if !f.queue.binds[0].DeadlineAt.After(time.Now()) {
		t.Errorf("rebuild deadline %v is in the past", f.queue.binds[0].DeadlineAt)
	}
	// The queued submit task waits for it instead of failing.
	var waiting SunoGatewayRequest
	candidates, _, errMsg, retryable := f.voiceUC.SubmitCandidates(ctx, nil, voiceID, &waiting)
	if len(candidates) != 0 || !retryable || !strings.Contains(errMsg, "restored") {
		t.Fatalf("waiting: %+v, %q, retryable=%v", candidates, errMsg, retryable)
	}
	// An async generation is taken while the voice is rebuilt: its submit
	// task waits for the voice within its deadline.
	resp = f.call(t, rawKey, generateWithVoiceRoute(voiceID), http.MethodPost, "/v0/audio", []byte(`{"lyrics":"la"}`))
	if resp.StatusCode != http.StatusOK || len(f.clipQueue.submits) != 2 {
		t.Fatalf("generation while rebuilding: %d %s, queued submits = %d; want it queued", resp.StatusCode, resp.Body, len(f.clipQueue.submits))
	}
	for _, l := range f.logRepo.logs {
		if l.Operation != "generate" {
			t.Errorf("usage log operation = %q, want generate", l.Operation)
		}
	}
}

// Suno refusing the model on the voice's account (a lapsed plan) leaves the
// queued generation waiting, and the next try moves the voice.
func TestVoiceGenerationWaitsWhenSunoRefusesTheModel(t *testing.T) {
	f := newVoiceFixture(t)
	rawKey, key := f.addKey(t, "keyA")
	lapsed := f.addAccount(t, "acc-lapsed", 1, "tok1")
	f.addAccount(t, "acc-paid", 2, "tok2")
	ctx := context.Background()
	voice := f.seedVoice(t, key, lapsed, "en")

	route := generateWithVoiceRoute(voice.ID.String())
	route.Model, route.RequestedModel, route.RequiredModel = "v6", "v6", StudioModelV6
	resp := f.call(t, rawKey, route, http.MethodPost, "/v0/audio", []byte(`{"lyrics":"la","model":"v6"}`))
	if resp.StatusCode != http.StatusOK || len(f.clipQueue.submits) != 1 {
		t.Fatalf("generation: %d %s", resp.StatusCode, resp.Body)
	}
	f.driver.generateResp = &SunoUpstreamResponse{
		StatusCode:  http.StatusForbidden,
		ContentType: "application/json",
		Body:        []byte(`{"error":"You don't have access to this model. Upgrade your plan to use it.","code":"forbidden"}`),
	}
	if err := f.uc.SubmitClip(ctx, f.clipQueue.submits[0]); err != nil {
		t.Fatalf("SubmitClip: %v", err)
	}
	if len(f.clipQueue.submits) != 2 {
		t.Fatalf("queued submits = %d; want the refused one queued again", len(f.clipQueue.submits))
	}
	if task, err := f.tasks.Get(ctx, f.clipQueue.submits[0].TaskID); err != nil || task.IsTerminal() {
		t.Fatalf("task = %+v, %v; want it still waiting", task, err)
	}

	f.driver.generateResp = nil
	if err := f.uc.SubmitClip(ctx, f.clipQueue.submits[1]); err != nil {
		t.Fatalf("second SubmitClip: %v", err)
	}
	if len(f.queue.binds) != 1 || f.queue.binds[0].RequiredModel != StudioModelV6 || f.queue.binds[0].Kind != VoiceBindNeed {
		t.Fatalf("queued rebuilds = %+v; want a copy for v6 off the lapsed account", f.queue.binds)
	}
	// The lapsed account holds the voice already, so the rebuild goes elsewhere.
	if err := f.voiceUC.Rebuild(ctx, f.queue.binds[0]); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	if ready := f.voices.readyAccounts(voice.ID); len(ready) != 2 {
		t.Fatalf("ready copies on %v; want the lapsed one kept and a new one", ready)
	}
}

func TestResolveVoiceReasons(t *testing.T) {
	ctx := context.Background()

	t.Run("cooling down", func(t *testing.T) {
		f := newVoiceFixture(t)
		_, key := f.addKey(t, "keyA")
		a1 := f.addAccount(t, "acc1", 1, "tok1")
		voice := f.seedVoice(t, key, a1, "en")
		_ = f.accRepo.SetCooldown(ctx, a1.ID, time.Now().Add(time.Minute), "rate_limited")
		resolution, err := f.voiceUC.ResolveVoice(ctx, nil, voice.ID.String())
		if err != nil || !resolution.Waiting || resolution.Reason != "account_cooling_down" || resolution.instance() != nil {
			t.Fatalf("cooling: %+v, %v", resolution, err)
		}
		// Transient cooldown must NOT destroy the healthy ready instance or queue a rebuild.
		if inst := f.voices.instance(voice.ID, a1.ID); inst == nil || inst.Status != VoiceInstanceReady {
			t.Fatalf("instance after cooldown = %+v; want ready instance preserved", inst)
		}
		if len(f.queue.binds) != 0 {
			t.Fatalf("queued rebuilds = %+v; transient cooldown must not queue rebuild", f.queue.binds)
		}
		candidates, _, _, retryable := f.voiceUC.SubmitCandidates(ctx, nil, voice.ID.String(), &SunoGatewayRequest{})
		if len(candidates) != 0 || !retryable {
			t.Fatalf("SubmitCandidates on cooldown: candidates=%d retryable=%v; want retryable", len(candidates), retryable)
		}
	})

	t.Run("another group gets a copy of its own", func(t *testing.T) {
		f := newVoiceFixture(t)
		_, key := f.addKey(t, "keyA")
		a1 := f.addAccount(t, "acc1", 1, "tok1")
		voice := f.seedVoice(t, key, a1, "en")
		other := uuid.New()
		resolution, err := f.voiceUC.ResolveVoice(ctx, &other, voice.ID.String())
		if err != nil || !resolution.Waiting || resolution.Reason != voiceReasonNoCopy || resolution.instance() != nil {
			t.Fatalf("group: %+v, %v", resolution, err)
		}
		// The first group's copy stays; the other group gets one.
		if inst := f.voices.instance(voice.ID, a1.ID); inst == nil || inst.Status != VoiceInstanceReady {
			t.Fatalf("instance after group mismatch = %+v; want ready instance preserved", inst)
		}
		if len(f.queue.binds) != 1 || f.queue.binds[0].GroupID == nil || *f.queue.binds[0].GroupID != other {
			t.Fatalf("queued rebuilds = %+v; want one for the other group", f.queue.binds)
		}
	})

	t.Run("no cloner", func(t *testing.T) {
		f := newVoiceFixture(t)
		_, key := f.addKey(t, "keyA")
		a1 := f.addAccount(t, "acc1", 1, "tok1")
		voice := f.seedVoice(t, key, a1, "en")
		f.voiceUC.cloner = nil
		_ = f.accRepo.SetStatus(ctx, a1.ID, SunoAccountStatusDisabled, "")
		resolution, err := f.voiceUC.ResolveVoice(ctx, nil, voice.ID.String())
		if err != nil || !resolution.Waiting || resolution.instance() != nil || resolution.Reason != voiceReasonNotRebuildable {
			t.Fatalf("no cloner: %+v, %v", resolution, err)
		}
		if len(f.queue.binds) != 0 {
			t.Fatalf("queued rebuilds = %+v; voice cloning is off", f.queue.binds)
		}
		// Without a cloner and with no usable/cooling copy, queued submissions
		// fail immediately rather than retrying forever.
		_, errType, errMsg, retryable := f.voiceUC.SubmitCandidates(ctx, nil, voice.ID.String(), &SunoGatewayRequest{})
		if errType != UsageErrNoAccount || retryable || errMsg != voiceNotRebuildableClientMsg {
			t.Fatalf("submit candidates report errType=%q errMsg=%q retryable=%v; want UsageErrNoAccount non-retryable", errType, errMsg, retryable)
		}
	})

	t.Run("model unsupported moves the voice", func(t *testing.T) {
		f := newVoiceFixture(t)
		_, key := f.addKey(t, "keyA")
		free := f.addAccount(t, "acc-free", 1, "tok1")
		otherFree := f.addAccount(t, "acc-free-2", 1, "tok3")
		paid := f.addAccount(t, "acc-paid", 2, "tok2")
		f.serveOnly(t, free, StudioModelV6Mini)
		f.serveOnly(t, otherFree, StudioModelV6Mini)
		voice := f.seedVoice(t, key, free, "en")

		cands, _, errMsg, retryable := f.voiceUC.SubmitCandidates(ctx, nil, voice.ID.String(), &SunoGatewayRequest{
			Route: &SunoGatewayRoute{RequiredModel: StudioModelV6, Model: "v6"},
		})
		if len(cands) != 0 || !retryable || !strings.Contains(errMsg, "moved") {
			t.Fatalf("SubmitCandidates(v6) = cands=%d retryable=%v err=%q; want a wait for the move", len(cands), retryable, errMsg)
		}
		if len(f.queue.binds) != 1 {
			t.Fatalf("queued rebuilds = %+v; want one", f.queue.binds)
		}
		bind := f.queue.binds[0]
		if bind.RequiredModel != StudioModelV6 || bind.Model != "v6" || bind.Kind != VoiceBindNeed {
			t.Fatalf("rebuild = %+v; want a copy for v6", bind)
		}
		// Until the move, the voice still sings with the models its account serves.
		if inst := f.voices.instance(voice.ID, free.ID); inst == nil || inst.Status != VoiceInstanceReady {
			t.Fatalf("instance = %+v; want it ready", inst)
		}
		cands, _, _, _ = f.voiceUC.SubmitCandidates(ctx, nil, voice.ID.String(), &SunoGatewayRequest{Body: []byte(`{"model":"v6-mini"}`)})
		if len(cands) != 1 || cands[0].ID != free.ID {
			t.Fatalf("SubmitCandidates(v6-mini) = %+v; want the free account", cands)
		}

		// The rebuild passes over the other free account for the paid one.
		if err := f.voiceUC.Rebuild(ctx, bind); err != nil {
			t.Fatalf("rebuild: %v", err)
		}
		for i, name := range f.driver.calls {
			if f.driver.tokens[i] != "tok2" {
				t.Fatalf("call %d (%s) used token %q; want the paid account's", i, name, f.driver.tokens[i])
			}
		}
		// The free account's copy stays for v6-mini: nothing moves back.
		if old := f.voices.instance(voice.ID, free.ID); old.Status != VoiceInstanceReady {
			t.Fatalf("old instance = %+v; want it kept", old)
		}
		resolution, err := f.voiceUC.ResolveVoice(ctx, nil, voice.ID.String(), StudioModelV6, "v6")
		if err != nil || resolution.account() == nil || resolution.account().ID != paid.ID {
			t.Fatalf("resolved = %+v, %v; want the paid account", resolution, err)
		}
	})

	t.Run("model unsupported anywhere waits", func(t *testing.T) {
		f := newVoiceFixture(t)
		_, key := f.addKey(t, "keyA")
		free := f.addAccount(t, "acc-free", 1, "tok1")
		otherFree := f.addAccount(t, "acc-free-2", 2, "tok2")
		f.serveOnly(t, free, StudioModelV6Mini)
		f.serveOnly(t, otherFree, StudioModelV6Mini)
		voice := f.seedVoice(t, key, free, "en")
		resolution, err := f.voiceUC.ResolveVoice(ctx, nil, voice.ID.String(), StudioModelV6, "v6")
		if err != nil || !resolution.Waiting || resolution.Reason != "model_unsupported" || resolution.instance() != nil {
			t.Fatalf("resolution = %+v, %v; want a wait: an operator may add an account", resolution, err)
		}
		if len(f.queue.binds) != 1 {
			t.Fatalf("queued rebuilds = %+v; want one, tried until the wait ends", f.queue.binds)
		}
		// Without an account to take it, the rebuild fails fast, asking Suno nothing.
		if err := f.voiceUC.Rebuild(ctx, f.queue.binds[0]); !errors.Is(err, ErrVoiceNoAccount) {
			t.Fatalf("Rebuild = %v; want ErrVoiceNoAccount", err)
		}
		if f.driver.callCount() != 0 {
			t.Fatalf("driver calls = %v; want none", f.driver.calls)
		}
	})

	t.Run("model served only by a cooling account waits", func(t *testing.T) {
		f := newVoiceFixture(t)
		_, key := f.addKey(t, "keyA")
		free := f.addAccount(t, "acc-free", 1, "tok1")
		paid := f.addAccount(t, "acc-paid", 2, "tok2")
		f.serveOnly(t, free, StudioModelV6Mini)
		voice := f.seedVoice(t, key, free, "en")
		_ = f.accRepo.SetCooldown(ctx, paid.ID, time.Now().Add(time.Minute), "rate_limited")
		resolution, err := f.voiceUC.ResolveVoice(ctx, nil, voice.ID.String(), StudioModelV6, "v6")
		if err != nil || !resolution.Waiting || resolution.Reason != "model_unsupported" {
			t.Fatalf("resolution = %+v, %v; want a wait, not a final refusal", resolution, err)
		}
		if len(f.queue.binds) != 1 || f.queue.binds[0].RequiredModel != StudioModelV6 {
			t.Fatalf("queued rebuilds = %+v; want one for v6", f.queue.binds)
		}
	})

	t.Run("model served only by an account out of credits waits", func(t *testing.T) {
		for _, reason := range []string{cooldownOutOfCredits, cooldownPastDue} {
			f := newVoiceFixture(t)
			_, key := f.addKey(t, "keyA")
			free := f.addAccount(t, "acc-free", 1, "tok1")
			paid := f.addAccount(t, "acc-paid", 2, "tok2")
			f.serveOnly(t, free, StudioModelV6Mini)
			voice := f.seedVoice(t, key, free, "en")
			_ = f.accRepo.SetCooldown(ctx, paid.ID, time.Now().Add(time.Hour), reason)
			resolution, err := f.voiceUC.ResolveVoice(ctx, nil, voice.ID.String(), StudioModelV6, "v6")
			if err != nil || !resolution.Waiting || resolution.Reason != "model_unsupported" {
				t.Fatalf("%s: resolution = %+v, %v; want a wait", reason, resolution, err)
			}
		}
	})

	t.Run("a running rebuild is waited for when nothing serves the model", func(t *testing.T) {
		f := newVoiceFixture(t)
		_, key := f.addKey(t, "keyA")
		free := f.addAccount(t, "acc-free", 1, "tok1")
		f.serveOnly(t, free, StudioModelV6Mini)
		voice := f.seedVoice(t, key, free, "en")
		// Another replica holds the voice's rebuild lease. It picks from
		// the same accounts, none of which serves v6.
		until := time.Now().Add(time.Minute)
		f.voices.mu.Lock()
		f.voices.voices[voice.ID].BindLeaseUntil = &until
		f.voices.mu.Unlock()
		resolution, err := f.voiceUC.ResolveVoice(ctx, nil, voice.ID.String(), StudioModelV6, "v6")
		if err != nil || !resolution.Waiting || resolution.Reason != "model_unsupported" {
			t.Fatalf("resolution = %+v, %v; want a wait", resolution, err)
		}
		if len(f.queue.binds) != 0 {
			t.Fatalf("queued rebuilds = %+v; want none while the lease is held", f.queue.binds)
		}
	})

	t.Run("a running rebuild is waited for when the model is served elsewhere", func(t *testing.T) {
		f := newVoiceFixture(t)
		_, key := f.addKey(t, "keyA")
		free := f.addAccount(t, "acc-free", 1, "tok1")
		f.addAccount(t, "acc-paid", 2, "tok2")
		f.serveOnly(t, free, StudioModelV6Mini)
		voice := f.seedVoice(t, key, free, "en")
		until := time.Now().Add(time.Minute)
		f.voices.mu.Lock()
		f.voices.voices[voice.ID].BindLeaseUntil = &until
		f.voices.mu.Unlock()
		resolution, err := f.voiceUC.ResolveVoice(ctx, nil, voice.ID.String(), StudioModelV6, "v6")
		if err != nil || !resolution.Waiting || resolution.Reason != "model_unsupported" {
			t.Fatalf("resolution = %+v, %v; want a wait for the running rebuild", resolution, err)
		}
		if len(f.queue.binds) != 0 {
			t.Fatalf("queued rebuilds = %+v; want none while the lease is held", f.queue.binds)
		}
	})

	t.Run("an unreadable pool is an error, not a refusal", func(t *testing.T) {
		f := newVoiceFixture(t)
		_, key := f.addKey(t, "keyA")
		free := f.addAccount(t, "acc-free", 1, "tok1")
		f.addAccount(t, "acc-paid", 2, "tok2")
		f.serveOnly(t, free, StudioModelV6Mini)
		voice := f.seedVoice(t, key, free, "en")
		f.accRepo.listErr = errors.New("db down")
		_, _, errMsg, retryable := f.voiceUC.SubmitCandidates(ctx, nil, voice.ID.String(), &SunoGatewayRequest{
			Route: &SunoGatewayRoute{RequiredModel: StudioModelV6, Model: "v6"},
		})
		if !retryable || !strings.Contains(errMsg, "db down") {
			t.Fatalf("SubmitCandidates = %q retryable=%v; want a retryable error", errMsg, retryable)
		}
	})

	t.Run("a lost account is rebuilt where the model is served", func(t *testing.T) {
		f := newVoiceFixture(t)
		_, key := f.addKey(t, "keyA")
		gone := f.addAccount(t, "acc-gone", 1, "tok1")
		v6Only := f.addAccount(t, "acc-v6", 2, "tok2")
		f.addAccount(t, "acc-wild", 3, "tok3")
		voice := f.seedVoice(t, key, gone, "en")
		f.serveOnly(t, v6Only, StudioModelV6)
		_ = f.accRepo.SetCooldown(ctx, gone.ID, time.Now().Add(time.Hour), cooldownOutOfCredits)
		resolution, err := f.voiceUC.ResolveVoice(ctx, nil, voice.ID.String(), StudioModelV6Wild, "v6-wild")
		if err != nil || !resolution.Waiting || resolution.Reason != voiceReasonNoCopy {
			t.Fatalf("resolution = %+v, %v", resolution, err)
		}
		if len(f.queue.binds) != 1 || f.queue.binds[0].RequiredModel != StudioModelV6Wild {
			t.Fatalf("queued rebuilds = %+v; want one limited to v6-wild", f.queue.binds)
		}
	})

	t.Run("model refused at runtime moves the voice", func(t *testing.T) {
		f := newVoiceFixture(t)
		_, key := f.addKey(t, "keyA")
		lapsed := f.addAccount(t, "acc-lapsed", 1, "tok1")
		f.addAccount(t, "acc-paid", 2, "tok2")
		voice := f.seedVoice(t, key, lapsed, "en")
		// The plan lapsed: the configured models still allow v6, Suno does not.
		_ = f.stateRepo.MarkModelUnsupported(ctx, lapsed.ID, StudioModelV6)
		resolution, err := f.voiceUC.ResolveVoice(ctx, nil, voice.ID.String(), StudioModelV6, "v6")
		if err != nil || !resolution.Waiting || resolution.Reason != "model_unsupported" {
			t.Fatalf("resolution = %+v, %v; want a wait for the move", resolution, err)
		}
		if len(f.queue.binds) != 1 || f.queue.binds[0].RequiredModel != StudioModelV6 {
			t.Fatalf("queued rebuilds = %+v; want one for v6", f.queue.binds)
		}
	})

	t.Run("voice in error", func(t *testing.T) {
		f := newVoiceFixture(t)
		_, key := f.addKey(t, "keyA")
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
	_, key := f.addKey(t, "keyA")
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	a2 := f.addAccount(t, "acc2", 2, "tok2")
	ctx := context.Background()
	voice := f.seedVoice(t, key, a1, "en")
	f.lose(t, voice, a1.ID)
	logsBefore := len(f.logRepo.logs)

	err := f.voiceUC.Rebuild(ctx, SunoVoiceBindPayload{VoiceID: voice.ID, Kind: VoiceBindNeed, DeadlineAt: time.Now().Add(10 * time.Minute)})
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

	// The voice has a copy on the new account; the old one stays, for when
	// its account is back.
	inst := f.voices.instance(voice.ID, a2.ID)
	if inst == nil || inst.Status != VoiceInstanceReady || inst.Generation != 2 || inst.NativePersonaID != "persona-1" || inst.SourceRecordingID != "rec-1" {
		t.Fatalf("new instance = %+v; want persona-1 ready on the second account, generation 2", inst)
	}
	if old := f.voices.instance(voice.ID, a1.ID); old.Status != VoiceInstanceReady || old.Generation != 1 {
		t.Fatalf("old instance = %+v; want it kept", old)
	}
	if ready, _ := f.voices.newestReady(voice.ID); ready == nil || ready.AccountID != a2.ID {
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
	if err != nil || resolution.instance() == nil || resolution.account() == nil || resolution.account().ID != a2.ID {
		t.Fatalf("resolved = %+v, %v", resolution, err)
	}
	calls := f.driver.callCount()
	if err := f.voiceUC.Rebuild(ctx, SunoVoiceBindPayload{VoiceID: voice.ID, Kind: VoiceBindNeed, DeadlineAt: time.Now().Add(10 * time.Minute)}); err != nil {
		t.Fatalf("second rebuild: %v", err)
	}
	if f.driver.callCount() != calls {
		t.Errorf("the second rebuild called Suno again: %v", f.driver.calls[calls:])
	}
}

// A move for a model is not done by an instance another rebuild left on an
// account that does not serve the model.
func TestRebuildVoiceForAModelIgnoresAnInstanceWithoutIt(t *testing.T) {
	f := newVoiceFixture(t)
	_, key := f.addKey(t, "keyA")
	first := f.addAccount(t, "acc-first", 1, "tok1")
	free := f.addAccount(t, "acc-free", 2, "tok3")
	paid := f.addAccount(t, "acc-paid", 3, "tok2")
	ctx := context.Background()
	f.serveOnly(t, free, StudioModelV6Mini)
	voice := f.seedVoice(t, key, first, "en")
	f.lose(t, voice, first.ID)
	// Another rebuild moved the voice to the free account meanwhile.
	if _, err := f.voices.PublishVoiceInstance(ctx, voice.ID, free.ID, "persona-free", "rec-free", time.Now()); err != nil {
		t.Fatal(err)
	}

	err := f.voiceUC.Rebuild(ctx, SunoVoiceBindPayload{
		VoiceID: voice.ID, Kind: VoiceBindNeed, DeadlineAt: time.Now().Add(10 * time.Minute),
		RequiredModel: StudioModelV6, Model: "v6",
	})
	if err != nil {
		t.Fatalf("rebuild: %v", err)
	}
	if ready, _ := f.voices.newestReady(voice.ID); ready == nil || ready.AccountID != paid.ID {
		t.Fatalf("ready instance = %+v; want it on the paid account", ready)
	}

	// Once the voice is where the model is served, another move is a no-op.
	calls := f.driver.callCount()
	if err := f.voiceUC.Rebuild(ctx, SunoVoiceBindPayload{
		VoiceID: voice.ID, Kind: VoiceBindNeed, DeadlineAt: time.Now().Add(10 * time.Minute),
		RequiredModel: StudioModelV6, Model: "v6",
	}); err != nil {
		t.Fatalf("second rebuild: %v", err)
	}
	if f.driver.callCount() != calls {
		t.Errorf("the second rebuild called Suno again: %v", f.driver.calls[calls:])
	}
}

// An instance another rebuild left on an account that has since been
// disabled does not satisfy a rebuild.
func TestRebuildVoiceIgnoresAnInstanceOnAnInactiveAccount(t *testing.T) {
	f := newVoiceFixture(t)
	_, key := f.addKey(t, "keyA")
	first := f.addAccount(t, "acc-first", 1, "tok1")
	moved := f.addAccount(t, "acc-moved", 2, "tok3")
	spare := f.addAccount(t, "acc-spare", 3, "tok2")
	ctx := context.Background()
	voice := f.seedVoice(t, key, first, "en")
	f.lose(t, voice, first.ID)
	if _, err := f.voices.PublishVoiceInstance(ctx, voice.ID, moved.ID, "persona-moved", "rec-moved", time.Now()); err != nil {
		t.Fatal(err)
	}
	_ = f.accRepo.SetStatus(ctx, moved.ID, SunoAccountStatusDisabled, "")

	err := f.voiceUC.Rebuild(ctx, SunoVoiceBindPayload{
		VoiceID: voice.ID, Kind: VoiceBindNeed, DeadlineAt: time.Now().Add(10 * time.Minute),
	})
	if err != nil {
		t.Fatalf("rebuild: %v", err)
	}
	if ready, _ := f.voices.newestReady(voice.ID); ready == nil || ready.AccountID != spare.ID {
		t.Fatalf("ready instance = %+v; want it on the spare account", ready)
	}
}

// A phrase Suno rejects is read again, and an account that keeps rejecting
// gives way to the next one.
func TestRebuildVoiceReadsThePhraseAgain(t *testing.T) {
	f := newVoiceFixture(t)
	_, key := f.addKey(t, "keyA")
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	a2 := f.addAccount(t, "acc2", 2, "tok2")
	a3 := f.addAccount(t, "acc3", 3, "tok3")
	ctx := context.Background()
	voice := f.seedVoice(t, key, a1, "en")
	f.lose(t, voice, a1.ID)
	f.driver.match = func(token string, n int) *SunoVoiceVerificationResult {
		if token == "tok2" {
			return &SunoVoiceVerificationResult{ID: fmt.Sprintf("ver-r%d", n), Status: "rejected", RejectionReason: "voices_sound_different"}
		}
		return approvedMatch("ver-ok")
	}

	err := f.voiceUC.Rebuild(ctx, SunoVoiceBindPayload{VoiceID: voice.ID, Kind: VoiceBindNeed, DeadlineAt: time.Now().Add(10 * time.Minute)})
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
	_, key := f.addKey(t, "keyA")
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	a2 := f.addAccount(t, "acc2", 2, "tok2")
	a3 := f.addAccount(t, "acc3", 3, "tok3")
	ctx := context.Background()
	voice := f.seedVoice(t, key, a1, "en")
	f.lose(t, voice, a1.ID)
	f.driver.fullSlots["tok2"] = true

	if err := f.voiceUC.Rebuild(ctx, SunoVoiceBindPayload{VoiceID: voice.ID, Kind: VoiceBindNeed, DeadlineAt: time.Now().Add(10 * time.Minute)}); err != nil {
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

// Full accounts cost nothing and are passed over without limit, but every
// account whose speaker match refuses the voice has cost phrases read by the
// cloning provider: the run stops after FailoverAttempts of those.
func TestRebuildVoiceCapsSpeakerRefusalsButNotFullAccounts(t *testing.T) {
	f := newVoiceFixture(t)
	_, key := f.addKey(t, "keyA")
	origin := f.addAccount(t, "origin", 0, "tok-origin")
	ctx := context.Background()
	voice := f.seedVoice(t, key, origin, "en")
	f.lose(t, voice, origin.ID)
	tuning := DefaultSunoTuning()
	tuning.FailoverAttempts = 2
	f.voiceUC.UseTuning(tuning)

	// Priority order: four full accounts, then four that refuse the match.
	var refusing []*SunoAccount
	for i := 1; i <= 8; i++ {
		tok := fmt.Sprintf("tok-%d", i)
		acc := f.addAccount(t, fmt.Sprintf("acc-%d", i), i, tok)
		if i <= 4 {
			f.driver.fullSlots[tok] = true
		} else {
			refusing = append(refusing, acc)
		}
	}
	f.driver.match = func(_ string, n int) *SunoVoiceVerificationResult {
		return &SunoVoiceVerificationResult{ID: fmt.Sprintf("ver-r%d", n), Status: "rejected", RejectionReason: "voices_sound_different"}
	}

	err := f.voiceUC.Rebuild(ctx, SunoVoiceBindPayload{VoiceID: voice.ID, Kind: VoiceBindNeed, DeadlineAt: time.Now().Add(10 * time.Minute)})
	if err == nil || !errors.Is(err, ErrVoiceVerificationRejected) {
		t.Fatalf("rebuild = %v; want the speaker refusal", err)
	}
	attempts := f.logRepo.logs[len(f.logRepo.logs)-1].Attempts
	if len(attempts) != 6 {
		t.Fatalf("attempts = %d %+v; want 4 full accounts passed over, then 2 refusals", len(attempts), attempts)
	}
	for i, a := range attempts[:4] {
		if a.Outcome != UsageErrNoAccount {
			t.Errorf("attempt %d = %+v; want a full account logged as no_account", i, a)
		}
	}
	for i, a := range attempts[4:] {
		if a.Outcome != UsageErrContentRejected || a.AccountID != refusing[i].ID.String() {
			t.Errorf("attempt %d = %+v; want a refusal on %s", i+4, a, refusing[i].Name)
		}
	}
	if want := 2 * voiceBindPhraseAttempts; len(f.cloner.calls) != want {
		t.Errorf("cloner calls = %d; want %d (two refusing accounts, %d phrases each)", len(f.cloner.calls), want, voiceBindPhraseAttempts)
	}
	for _, tok := range f.driver.tokensFor("phrase") {
		if tok == "tok-7" || tok == "tok-8" {
			t.Errorf("phrase read with %s after the refusal limit", tok)
		}
	}
}

// Only a failure another rebuild would hit unchanged takes the voice out of
// service. Anything else leaves it for a later attempt.
func TestRebuildVoicePermanentFailures(t *testing.T) {
	ctx := context.Background()

	t.Run("sample refused", func(t *testing.T) {
		f := newVoiceFixture(t)
		_, key := f.addKey(t, "keyA")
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
		if ready := f.voices.readyAccounts(voice.ID); len(ready) != 1 || ready[0] != a1.ID {
			t.Errorf("ready copies on %v; want only the lost account's", ready)
		}
		entry := f.logRepo.logs[len(f.logRepo.logs)-1]
		if entry.Status != UsageStatusFailed || entry.ErrorType != UsageErrBadRequest {
			t.Errorf("usage log = %+v", entry)
		}
	})

	t.Run("sample key empty in DB is permanent", func(t *testing.T) {
		f := newVoiceFixture(t)
		_, key := f.addKey(t, "keyA")
		a1 := f.addAccount(t, "acc1", 1, "tok1")
		f.addAccount(t, "acc2", 2, "tok2")
		voice := f.seedVoice(t, key, a1, "en")
		f.lose(t, voice, a1.ID)
		f.enrolments.mu.Lock()
		f.enrolments.recordings["rec-seed"].SampleObjectKey = ""
		f.enrolments.mu.Unlock()

		if err := f.voiceUC.Rebuild(ctx, SunoVoiceBindPayload{VoiceID: voice.ID}); err != nil {
			t.Fatalf("rebuild: %v", err)
		}
		if stored, _ := f.voices.GetVoice(ctx, voice.ID); stored.State != VoiceStateError {
			t.Fatalf("voice = %+v; want it in error when DB sample key is empty", stored)
		}
		if f.driver.callCount() != 0 {
			t.Errorf("Suno was called without a sample: %v", f.driver.calls)
		}
	})

	t.Run("S3 ErrObjectNotFound is retryable and does not brick voice", func(t *testing.T) {
		f := newVoiceFixture(t)
		_, key := f.addKey(t, "keyA")
		a1 := f.addAccount(t, "acc1", 1, "tok1")
		f.addAccount(t, "acc2", 2, "tok2")
		voice := f.seedVoice(t, key, a1, "en")
		f.lose(t, voice, a1.ID)
		_ = f.store.Delete(ctx, VoiceSampleObjectKey("rec-seed"))

		err := f.voiceUC.Rebuild(ctx, SunoVoiceBindPayload{VoiceID: voice.ID})
		if !errors.Is(err, ErrObjectNotFound) {
			t.Fatalf("rebuild err = %v; want retryable ErrObjectNotFound", err)
		}
		if stored, _ := f.voices.GetVoice(ctx, voice.ID); stored.State != VoiceStateReady {
			t.Fatalf("voice = %+v; S3 ErrObjectNotFound must not permanently mark VoiceStateError", stored)
		}
	})

	t.Run("nil ObjectStore is retryable and does not brick voice", func(t *testing.T) {
		f := newVoiceFixture(t)
		_, key := f.addKey(t, "keyA")
		a1 := f.addAccount(t, "acc1", 1, "tok1")
		f.addAccount(t, "acc2", 2, "tok2")
		voice := f.seedVoice(t, key, a1, "en")
		f.lose(t, voice, a1.ID)
		f.voiceUC.store = nil

		err := f.voiceUC.Rebuild(ctx, SunoVoiceBindPayload{VoiceID: voice.ID})
		if err == nil || errors.Is(err, ErrVoiceSampleMissing) {
			t.Fatalf("rebuild err = %v; want retryable non-ErrVoiceSampleMissing error", err)
		}
		if stored, _ := f.voices.GetVoice(ctx, voice.ID); stored.State != VoiceStateReady {
			t.Fatalf("voice = %+v; nil store must not permanently mark VoiceStateError", stored)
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
			_, key := f.addKey(t, "keyA")
			a1 := f.addAccount(t, "acc1", 1, "tok1")
			f.addAccount(t, "acc2", 2, "tok2")
			ctx := context.Background()
			voice := f.seedVoice(t, key, a1, "en")
			f.lose(t, voice, a1.ID)
			f.cloner.err = tc.err

			// Another attempt may pass once the provider is itself again.
			if err := f.voiceUC.Rebuild(ctx, SunoVoiceBindPayload{VoiceID: voice.ID, Kind: VoiceBindNeed}); err == nil {
				t.Fatal("the rebuild was given up on")
			}
			if stored, _ := f.voices.GetVoice(ctx, voice.ID); stored.State != VoiceStateReady || stored.ErrorMessage != "" {
				t.Errorf("voice = %+v; the provider's trouble must not count against the sample", stored)
			}
		})
	}

	t.Run("driver without voices", func(t *testing.T) {
		f := newVoiceFixture(t)
		_, key := f.addKey(t, "keyA")
		a1 := f.addAccount(t, "acc1", 1, "tok1")
		voice := f.seedVoice(t, key, a1, "en")
		f.lose(t, voice, a1.ID)
		f.driver.caps[SunoCapVoiceEnroll] = false
		// With no account able to take it the rebuild is retried later.
		if err := f.voiceUC.Rebuild(ctx, SunoVoiceBindPayload{VoiceID: voice.ID, Kind: VoiceBindNeed}); !errors.Is(err, ErrVoiceNoAccount) {
			t.Fatalf("rebuild: %v; want ErrVoiceNoAccount", err)
		}
	})
}

func TestRebuildVoiceTransientFailureIsRetried(t *testing.T) {
	f := newVoiceFixture(t)
	_, key := f.addKey(t, "keyA")
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	a2 := f.addAccount(t, "acc2", 2, "tok2")
	ctx := context.Background()
	voice := f.seedVoice(t, key, a1, "en")
	f.lose(t, voice, a1.ID)
	payload := SunoVoiceBindPayload{VoiceID: voice.ID, Kind: VoiceBindNeed, DeadlineAt: time.Now().Add(10 * time.Minute)}

	f.cloner.errs = []error{errors.New("volcengine code 55001307: try again")}
	before := time.Now()
	if err := f.voiceUC.Rebuild(ctx, payload); !errors.Is(err, ErrVoiceBindBackingOff) {
		t.Fatalf("rebuild = %v; a transient failure must back off", err)
	}
	stored, _ := f.voices.GetVoice(ctx, voice.ID)
	if stored.State != VoiceStateReady {
		t.Fatalf("voice = %+v; a transient failure must not take it out of service", stored)
	}
	// The lease is held on as the back-off, and the failure is counted.
	if stored.BindLeaseUntil == nil || stored.BindLeaseUntil.Before(before.Add(voiceBindBackoffBase)) ||
		stored.BindLeaseUntil.After(time.Now().Add(voiceBindBackoffBase)) || stored.BindFailureCount != 1 {
		t.Fatalf("lease = %v, failures = %d; want it held %v as the back-off", stored.BindLeaseUntil, stored.BindFailureCount, voiceBindBackoffBase)
	}
	entry := f.logRepo.logs[len(f.logRepo.logs)-1]
	if entry.Status != UsageStatusFailed || entry.ErrorType != UsageErrUpstreamError {
		t.Errorf("usage log = %+v", entry)
	}

	// During the back-off no rebuild runs, and waiting generations queue none.
	clones := f.cloner.callCount()
	if err := f.voiceUC.Rebuild(ctx, payload); !errors.Is(err, ErrVoiceBinding) {
		t.Fatalf("rebuild during the back-off = %v; want ErrVoiceBinding", err)
	}
	queued := len(f.queue.binds)
	for range 3 {
		if res, err := f.voiceUC.ResolveVoice(ctx, nil, voice.ID.String()); err != nil || !res.Waiting {
			t.Fatalf("resolution during the back-off = %+v, %v; want a wait", res, err)
		}
	}
	if len(f.queue.binds) != queued || f.cloner.callCount() != clones {
		t.Fatalf("queued = %d (was %d), clones = %d (was %d); want nothing started during the back-off",
			len(f.queue.binds), queued, f.cloner.callCount(), clones)
	}

	// Once it has run out the next attempt succeeds and the count is reset.
	f.voices.endBackoff(voice.ID)
	if err := f.voiceUC.Rebuild(ctx, payload); err != nil {
		t.Fatalf("second rebuild: %v", err)
	}
	if stored, _ := f.voices.GetVoice(ctx, voice.ID); stored.BindFailureCount != 0 || stored.BindLeaseUntil != nil {
		t.Errorf("voice = %+v; want the failures forgotten and the lease released", stored)
	}
	if ready, _ := f.voices.newestReady(voice.ID); ready == nil || ready.AccountID != a2.ID {
		t.Fatalf("ready instance = %+v", ready)
	}
}

func TestVoiceBindBackoffDoublesUpToTheCap(t *testing.T) {
	for failures, want := range map[int]time.Duration{
		0: 30 * time.Second, 1: time.Minute, 2: 2 * time.Minute, 3: 4 * time.Minute, 4: 5 * time.Minute, 50: 5 * time.Minute, -1: 30 * time.Second,
	} {
		if got := voiceBindBackoff(failures); got != want {
			t.Errorf("backoff(%d) = %v; want %v", failures, got, want)
		}
	}
}

// Consecutive transient failures wait longer each time.
func TestRebuildVoiceBackoffGrows(t *testing.T) {
	f := newVoiceFixture(t)
	_, key := f.addKey(t, "keyA")
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	f.addAccount(t, "acc2", 2, "tok2")
	ctx := context.Background()
	voice := f.seedVoice(t, key, a1, "en")
	f.lose(t, voice, a1.ID)
	payload := SunoVoiceBindPayload{VoiceID: voice.ID, Kind: VoiceBindNeed, DeadlineAt: time.Now().Add(10 * time.Minute)}
	f.cloner.err = errors.New("volcengine code 55001307: try again")

	for i, want := range []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute} {
		start := time.Now()
		if err := f.voiceUC.Rebuild(ctx, payload); !errors.Is(err, ErrVoiceBindBackingOff) {
			t.Fatalf("rebuild %d = %v; want a back-off", i, err)
		}
		stored, _ := f.voices.GetVoice(ctx, voice.ID)
		if got := stored.BindLeaseUntil.Sub(start); got < want || got > want+5*time.Second || stored.BindFailureCount != i+1 {
			t.Fatalf("rebuild %d: back-off %v, failures %d; want %v, %d", i, got, stored.BindFailureCount, want, i+1)
		}
		f.voices.endBackoff(voice.ID)
	}
}

// Only one replica rebuilds a voice at a time: the lease in Postgres decides.
func TestRebuildVoiceLeaseHeldElsewhere(t *testing.T) {
	f := newVoiceFixture(t)
	_, key := f.addKey(t, "keyA")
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
	_, key := f.addKey(t, "keyA")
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
	_, _ = f.voices.MarkVoiceInstanceUnavailable(ctx, earlier.ID, VoiceInstanceSuperseded, time.Now())
	f.lose(t, voice, a1.ID)
	f.driver.persona = &SunoPersona{ID: "persona-earlier"}

	// The rebuild is asked for by a key that can no longer use a1.
	if err := f.voiceUC.Rebuild(ctx, SunoVoiceBindPayload{VoiceID: voice.ID, Kind: VoiceBindNeed, DeadlineAt: time.Now().Add(time.Minute)}); err != nil {
		t.Fatalf("rebuild: %v", err)
	}
	if want := []string{"personas", "get-persona"}; !reflect.DeepEqual(f.driver.calls, want) {
		t.Errorf("calls = %v, want %v", f.driver.calls, want)
	}
	if f.cloner.callCount() != 0 {
		t.Errorf("the cloner ran %d times; the persona already existed", f.cloner.callCount())
	}
	ready, _ := f.voices.newestReady(voice.ID)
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
	_, key := f.addKey(t, "keyA")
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
	_, key := f.addKey(t, "keyA")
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
	rawKey, _ := f.addKey(t, "keyA")
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	f.addAccount(t, "acc2", 2, "tok2")

	f.audio.wav = []byte("sliced-30s-wav")
	f.audio.duration = 30
	f.audio.detectedExt = "flac"

	if resp := f.fetchPhraseWith(t, rawKey, "zh"); resp.StatusCode != http.StatusOK {
		t.Fatalf("phrase: %d %s", resp.StatusCode, resp.Body)
	}

	rawSource := []byte("raw-long-flac-audio")
	_, taskBody := f.runVoiceCreate(t, rawKey, SunoVoiceCreateParams{
		PhraseID:    "phrase-1",
		Name:        "OffsetVoice",
		VocalStartS: 60,
		VocalEndS:   90,
	}, rawSource, []byte("ver-wav"))
	if taskBody["status"] != ClipUpstreamComplete {
		t.Fatalf("voice create task: %v", taskBody)
	}
	var srcUpload *SunoVoiceRecordingUpload
	for i := range f.driver.uploads {
		if !f.driver.uploads[i].Verification {
			srcUpload = &f.driver.uploads[i]
			break
		}
	}
	if srcUpload == nil || string(srcUpload.Audio) != string(rawSource) || srcUpload.Extension != "flac" ||
		srcUpload.VocalStartS != 60 || srcUpload.VocalEndS != 90 {
		t.Fatalf("source upload = %+v; want verbatim raw flac with range 60..90", srcUpload)
	}

	ctx := context.Background()
	vBody, _ := taskBody["voice"].(map[string]any)
	voice, err := f.voices.GetVoice(ctx, uuid.MustParse(vBody["id"].(string)))
	if err != nil {
		t.Fatalf("get voice: %v", err)
	}

	// Rebuild on acc2 should upload the stored sliced WAV with range 0..30.
	f.lose(t, voice, a1.ID)
	f.driver.uploads = nil
	if err := f.voiceUC.Rebuild(ctx, SunoVoiceBindPayload{
		VoiceID:    voice.ID,
		Kind:       VoiceBindNeed,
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

func TestVoiceSingleReads(t *testing.T) {
	f := newVoiceFixture(t)
	rawKey, key := f.addKey(t, "keyA")
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	ctx := context.Background()
	ready := f.seedVoice(t, key, a1, "en")
	failed := f.seedVoice(t, key, a1, "zh")
	_ = f.voices.SetVoiceError(ctx, failed.ID, "sample refused")

	getVoiceRoute := func(id string) *SunoGatewayRoute {
		return &SunoGatewayRoute{Operation: VoiceOperationEnroll, VoiceStep: VoiceStepGetVoice, Capability: SunoCapVoiceRead, AffinityID: id}
	}

	resp := f.call(t, rawKey, getVoiceRoute(failed.ID.String()), http.MethodGet, "/v0/voices/"+failed.ID.String(), nil)
	body := decodeVoiceBody(t, resp)
	if resp.StatusCode != http.StatusOK || body["id"] != failed.ID.String() || body["status"] != VoiceStateError || body["error"] != "sample refused" {
		t.Fatalf("failed voice: %d %s", resp.StatusCode, resp.Body)
	}
	for _, forbidden := range []string{"is_owned", "is_public"} {
		if _, exists := body[forbidden]; exists {
			t.Errorf("voice response unexpectedly contains %s: %v", forbidden, body)
		}
	}

	resp = f.call(t, rawKey, getVoiceRoute(ready.ID.String()), http.MethodGet, "/v0/voices/"+ready.ID.String(), nil)
	body = decodeVoiceBody(t, resp)
	if resp.StatusCode != http.StatusOK || body["id"] != ready.ID.String() || body["status"] != VoiceStateReady || body["error"] != nil || body["language"] != "en" {
		t.Fatalf("ready voice: %d %s", resp.StatusCode, resp.Body)
	}

	// Unknown or invalid voice IDs return 404.
	resp = f.call(t, rawKey, getVoiceRoute("not-a-uuid"), http.MethodGet, "/v0/voices/not-a-uuid", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("invalid voice id: %d %s; want 404", resp.StatusCode, resp.Body)
	}
	missingID := uuid.NewString()
	resp = f.call(t, rawKey, getVoiceRoute(missingID), http.MethodGet, "/v0/voices/"+missingID, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing voice id: %d %s; want 404", resp.StatusCode, resp.Body)
	}
}

type failCreateRecordingEnrolmentRepo struct {
	SunoVoiceEnrolmentRepo
	err error
}

func (r *failCreateRecordingEnrolmentRepo) CreateVoiceRecording(context.Context, *SunoVoiceRecording) error {
	return r.err
}

func TestProcessVoiceCreateLocalPersistFailureDoesNotReupload(t *testing.T) {
	f := newVoiceFixture(t)
	rawKey, _ := f.addKey(t, "keyA")
	f.addAccount(t, "acc1", 1, "tok1")
	ctx := context.Background()

	if resp := f.fetchPhrase(t, rawKey); resp.StatusCode != http.StatusOK {
		t.Fatalf("phrase: %d %s", resp.StatusCode, resp.Body)
	}
	f.voiceUC.enrolments = &failCreateRecordingEnrolmentRepo{
		SunoVoiceEnrolmentRepo: f.enrolments,
		err:                    errors.New("postgres write failed"),
	}

	resp := f.submitVoiceCreate(t, rawKey, SunoVoiceCreateParams{PhraseID: "phrase-1", Name: "V"}, []byte("mp3 bytes"), []byte("m4a bytes"))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("enqueue status=%d body=%s", resp.StatusCode, resp.Body)
	}
	payload, ok := f.queue.popCreate()
	if !ok {
		t.Fatal("expected queued voice create task")
	}

	// ProcessVoiceCreate must NOT return an error after Suno created the persona
	// (which would trigger Asynq retry & duplicate upstream uploads/persona).
	if err := f.voiceUC.ProcessVoiceCreate(ctx, payload); err != nil {
		t.Fatalf("ProcessVoiceCreate returned error %v; want nil to prevent duplicate Suno persona", err)
	}
	if len(f.driver.creates) != 1 {
		t.Fatalf("CreateVoicePersona calls = %d; want 1", len(f.driver.creates))
	}
	task, err := f.tasks.Get(ctx, payload.TaskID)
	if err != nil || task.Status != ClipUpstreamUnknown || task.ErrorStage != ClipErrStageSubmitUnknown {
		t.Fatalf("task = %+v, err=%v; want unknown/submit_unknown", task, err)
	}
	// Archived sample must also be deleted when CreateVoiceRecording fails.
	srcRecID := f.driver.creates[0].VoiceRecordingID
	if _, err := f.store.Stat(ctx, VoiceSampleObjectKey(srcRecID)); !errors.Is(err, ErrObjectNotFound) {
		t.Errorf("archived sample blob was leaked after CreateVoiceRecording failure: %v", err)
	}
}

func TestVoiceAuditRegressions(t *testing.T) {
	ctx := context.Background()

	t.Run("VoiceStepErrorResponse maps phrase errors", func(t *testing.T) {
		resp := VoiceStepErrorResponse("req-1", ErrVoicePhraseNotFound)
		body := decodeVoiceBody(t, resp)
		if resp.StatusCode != http.StatusNotFound || body["code"] != "not_found" {
			t.Fatalf("got %d %s; want 404 not_found", resp.StatusCode, resp.Body)
		}
		resp = VoiceStepErrorResponse("req-2", ErrVoicePhraseExpired)
		body = decodeVoiceBody(t, resp)
		if resp.StatusCode != http.StatusUnprocessableEntity || body["code"] != "phrase_expired" {
			t.Fatalf("got %d %s; want 422 phrase_expired", resp.StatusCode, resp.Body)
		}
	})

	t.Run("phraseAccount enforces key GroupID and ProcessVoiceCreate forces is_public false", func(t *testing.T) {
		f := newVoiceFixture(t)
		grpA := uuid.New()
		grpB := uuid.New()
		a1 := f.addAccount(t, "acc-grpA", 1, "tok1")
		_, _ = f.accRepo.Update(ctx, a1.ID, SunoAccountUpdateInput{Name: a1.Name, Priority: a1.Priority, Weight: a1.Weight, GroupID: &grpA})
		rawKeyA, keyA := f.addKey(t, "keyA")
		keyA.GroupID = &grpA
		f.keyRepo.keys[keyA.ID] = keyA
		_, keyB := f.addKey(t, "keyB")
		keyB.GroupID = &grpB
		f.keyRepo.keys[keyB.ID] = keyB

		_ = f.enrolments.CreateVoicePhrase(ctx, &SunoVoicePhraseRecord{
			ID: "phrase-grpA", AccountID: a1.ID, APIKeyID: keyA.ID, Language: "en", PhraseText: "hello",
		})

		// Key from group B is rejected on group A's phrase.
		if _, _, err := f.voiceUC.phraseAccount(ctx, "phrase-grpA", keyB.GroupID); !errors.Is(err, ErrVoiceAccountUnavailable) {
			t.Fatalf("cross-group phraseAccount err = %v; want ErrVoiceAccountUnavailable", err)
		}

		// Key from group A succeeds and CreateVoicePersona always sends IsPublic=false.
		_, taskBody := f.runVoiceCreate(t, rawKeyA, SunoVoiceCreateParams{PhraseID: "phrase-grpA", Name: "My Voice"}, []byte("mp3"), []byte("m4a"))
		if taskBody["status"] != ClipUpstreamComplete {
			t.Fatalf("runVoiceCreate = %v; want complete", taskBody)
		}
		if len(f.driver.creates) != 1 || f.driver.creates[0].IsPublic {
			t.Fatalf("creates = %+v; want IsPublic=false", f.driver.creates)
		}
	})

	t.Run("accountUsable and SubmitCandidates check accountLacksModel without destroying instance", func(t *testing.T) {
		f := newVoiceFixture(t)
		_, key := f.addKey(t, "keyA")
		a1 := f.addAccount(t, "acc-free", 1, "tok1")
		voice := f.seedVoice(t, key, a1, "en")
		_, _ = f.accRepo.Update(ctx, a1.ID, SunoAccountUpdateInput{Name: a1.Name, Priority: a1.Priority, Weight: a1.Weight, Models: []SunoAccountModel{{MV: StudioModelV6Mini}}})

		// Requesting v6 on a v6-mini-only account waits for a copy that
		// serves it, without destroying the ready instance.
		cands, _, errMsg, retryable := f.voiceUC.SubmitCandidates(ctx, nil, voice.ID.String(), &SunoGatewayRequest{
			Route: &SunoGatewayRoute{RequiredModel: StudioModelV6},
		})
		if len(cands) != 0 || !retryable || !strings.Contains(errMsg, "moved") {
			t.Fatalf("SubmitCandidates(v6) = cands=%d retryable=%v err=%q; want a wait for a v6 copy", len(cands), retryable, errMsg)
		}
		if inst := f.voices.instance(voice.ID, a1.ID); inst == nil || inst.Status != VoiceInstanceReady {
			t.Fatalf("instance after model mismatch = %+v; want ready instance preserved", inst)
		}

		// Requesting v6-mini succeeds on the same intact instance.
		cands, _, _, _ = f.voiceUC.SubmitCandidates(ctx, nil, voice.ID.String(), &SunoGatewayRequest{
			Body: []byte(`{"model":"v6-mini","lyrics":"hi"}`),
		})
		if len(cands) != 1 || cands[0].ID != a1.ID {
			t.Fatalf("SubmitCandidates(v6-mini) = %+v; want acc-free", cands)
		}
	})

	t.Run("PruneVoiceEnrolment TOCTOU protects sample if recording attached concurrently", func(t *testing.T) {
		f := newVoiceFixture(t)
		_, key := f.addKey(t, "keyA")
		a1 := f.addAccount(t, "acc1", 1, "tok1")
		recKey := VoiceSampleObjectKey("rec-race")
		_, _ = f.store.Put(ctx, recKey, bytes.NewReader([]byte("wav")), 3, "audio/wav")
		_ = f.enrolments.CreateVoiceRecording(ctx, &SunoVoiceRecording{
			ID: "rec-race", AccountID: a1.ID, APIKeyID: key.ID, Kind: VoiceRecordingSource,
			SampleObjectKey: recKey, CreatedAt: time.Now().Add(-48 * time.Hour),
		})
		// Simulate concurrent EnrolVoice attaching voice_id between OrphanVoiceRecordings and DeleteVoiceRecording.
		origEnrol := f.enrolments
		f.voiceUC.enrolments = &toctouEnrolmentRepo{
			SunoVoiceEnrolmentRepo: origEnrol,
			onOrphans: func() {
				vid := uuid.New()
				origEnrol.mu.Lock()
				origEnrol.recordings["rec-race"].VoiceID = &vid
				origEnrol.mu.Unlock()
			},
		}
		pruned, _, err := f.voiceUC.PruneVoiceEnrolment(ctx, time.Now().Add(-VoiceOrphanAge))
		if err != nil || pruned != 0 {
			t.Fatalf("pruned = %d, err = %v; want 0", pruned, err)
		}
		if _, err := f.store.Stat(ctx, recKey); err != nil {
			t.Fatalf("S3 sample was deleted despite concurrent EnrolVoice: %v", err)
		}
	})

	t.Run("voiceBindLease exceeds 6m attemptTimeout and ResolveVoice avoids 15m blackout", func(t *testing.T) {
		if voiceBindLease <= 6*time.Minute {
			t.Fatalf("voiceBindLease = %v; must exceed 6m attemptTimeout", voiceBindLease)
		}
		f := newVoiceFixture(t)
		_, key := f.addKey(t, "keyA")
		a1 := f.addAccount(t, "acc1", 1, "tok1")
		voice := f.seedVoice(t, key, a1, "en")
		_ = f.accRepo.SetStatus(ctx, a1.ID, SunoAccountStatusDisabled, "revoked")

		t0 := time.Date(2026, 11, 27, 12, 0, 5, 0, time.UTC)
		f.voiceUC.now = func() time.Time { return t0 }
		if _, err := f.voiceUC.ResolveVoice(ctx, nil, voice.ID.String()); err != nil {
			t.Fatal(err)
		}
		// Advance 35s (well inside 15m) -> must get a fresh DeadlineAt so an archived task does not black out 15m.
		f.voiceUC.now = func() time.Time { return t0.Add(35 * time.Second) }
		if _, err := f.voiceUC.ResolveVoice(ctx, nil, voice.ID.String()); err != nil {
			t.Fatal(err)
		}
		if len(f.queue.binds) != 2 || f.queue.binds[0].DeadlineAt.Equal(f.queue.binds[1].DeadlineAt) {
			t.Fatalf("binds = %+v; want distinct DeadlineAt after dedupe window", f.queue.binds)
		}
	})

	t.Run("finishVoiceCreateSuccess survives canceled context", func(t *testing.T) {
		f := newVoiceFixture(t)
		_, key := f.addKey(t, "keyA")
		a1 := f.addAccount(t, "acc1", 1, "tok1")
		taskID := uuid.New()
		_ = f.tasks.Create(ctx, &SunoTask{ID: taskID, APIKeyID: key.ID, Operation: VoiceOperationCreate, Status: ClipUpstreamSubmitted})
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		f.voiceUC.finishVoiceCreateSuccess(
			canceled,
			SunoVoiceCreatePayload{TaskID: taskID, APIKeyID: key.ID, PhraseID: "p-ctx", Name: "V"},
			nil,
			a1,
			&SunoVoicePhraseRecord{ID: "p-ctx", AccountID: a1.ID, APIKeyID: key.ID, Language: "en"},
			&SunoProcessedVoice{ID: "clip-ctx", Status: "complete", VoiceRecordingID: "rec-ctx", VocalEndS: 12},
			"rec-ctx",
			&SunoVoiceVerificationResult{ID: "ver-ctx", Status: "approved"},
			&SunoPersona{ID: "p-1", Name: "V"},
			[]byte("sample wav"),
			0, 12,
		)
		task, err := f.tasks.Get(ctx, taskID)
		if err != nil || task.Status != ClipUpstreamComplete || task.Result == nil || task.Result.Voice == nil {
			t.Fatalf("finishVoiceCreateSuccess under canceled ctx: task=%+v err=%v", task, err)
		}
	})

	t.Run("ProcessVoiceCreate rejects missing file and does not retry clip.Failed()", func(t *testing.T) {
		f := newVoiceFixture(t)
		rawKey, key := f.addKey(t, "keyA")
		a1 := f.addAccount(t, "acc1", 1, "tok1")
		_ = f.enrolments.CreateVoicePhrase(ctx, &SunoVoicePhraseRecord{ID: "p-fail", AccountID: a1.ID, APIKeyID: key.ID, Language: "en"})

		// 1. clip.Failed() is permanent (must not requeue).
		f.driver.uploadStatus = "failed"
		srcFileID := uuid.MustParse(f.storeFile(t, rawKey, []byte("wav")))
		verFileID := uuid.MustParse(f.storeFile(t, rawKey, []byte("wav")))
		taskID := uuid.New()
		_ = f.tasks.Create(ctx, &SunoTask{ID: taskID, APIKeyID: key.ID, Operation: VoiceOperationCreate, Status: ClipUpstreamSubmitted})
		err := f.voiceUC.ProcessVoiceCreate(ctx, SunoVoiceCreatePayload{
			TaskID: taskID, APIKeyID: key.ID, PhraseID: "p-fail", Name: "V",
			SourceFileID: srcFileID, VerificationFileID: verFileID,
			StartedAt: time.Now(), Attempt: 1, DeadlineAt: time.Now().Add(time.Minute),
		})
		if err != nil {
			t.Fatalf("ProcessVoiceCreate: %v", err)
		}
		if len(f.queue.creates) != 0 {
			t.Fatalf("clip.Failed() requeued %d tasks; want 0", len(f.queue.creates))
		}
		storedTask, _ := f.tasks.Get(ctx, taskID)
		if storedTask.Status != ClipUpstreamError {
			t.Fatalf("task status = %q; want error", storedTask.Status)
		}

		// 2. Missing VerificationFileID fails at file stage without creating persona.
		f.driver.uploadStatus = "complete"
		taskID2 := uuid.New()
		_ = f.tasks.Create(ctx, &SunoTask{ID: taskID2, APIKeyID: key.ID, Operation: VoiceOperationCreate, Status: ClipUpstreamSubmitted})
		err = f.voiceUC.ProcessVoiceCreate(ctx, SunoVoiceCreatePayload{
			TaskID: taskID2, APIKeyID: key.ID, PhraseID: "p-fail", Name: "V",
			SourceFileID: srcFileID, VerificationFileID: uuid.Nil,
			StartedAt: time.Now(), Attempt: 1, DeadlineAt: time.Now().Add(time.Minute),
		})
		if err != nil {
			t.Fatalf("ProcessVoiceCreate(missing file): %v", err)
		}
		storedTask2, _ := f.tasks.Get(ctx, taskID2)
		if storedTask2.Status != ClipUpstreamError || storedTask2.ErrorStage != ClipErrStageFile {
			t.Fatalf("task2 = %+v; want error/file when VerificationFileID missing", storedTask2)
		}
		if len(f.driver.creates) != 0 {
			t.Fatalf("missing file must not create persona, got %d", len(f.driver.creates))
		}
	})

	t.Run("ObjectStorage trailing slash normalization, bucket validation, and error sanitization", func(t *testing.T) {
		repo := newMemSettingRepo()
		box, err := secure.NewBox(strings.Repeat("q", 32), "test-settings")
		if err != nil {
			t.Fatal(err)
		}
		tester := &fakeStorageTester{exists: true}
		uc := NewSettingUsecase(repo, nil, box, nil, nil, tester, nil, nil, nil)
		sctx := superCtx()

		if _, err := uc.SaveObjectStorage(sctx, ObjectStorageSettingsInput{
			Provider: ObjectStorageProviderS3, Endpoint: "https://s3.example.com", Bucket: "my-bucket",
			AccessKey: "ak", SecretKey: "sk-secret", BucketLookup: "path",
		}); err != nil {
			t.Fatalf("initial SaveObjectStorage: %v", err)
		}
		// Trailing slash on Endpoint must NOT trigger targetChanged or clear secret.
		res, err := uc.TestObjectStorage(sctx, ObjectStorageSettingsInput{
			Provider: ObjectStorageProviderS3, Endpoint: "https://s3.example.com/", Bucket: "my-bucket",
			AccessKey: "ak", BucketLookup: "path",
		})
		if err != nil || !res.OK || tester.lastSecret != "sk-secret" {
			t.Fatalf("TestObjectStorage with trailing slash = %+v secret=%q err=%v", res, tester.lastSecret, err)
		}

		// Invalid bucket name and endpoint with path/userinfo/query are rejected.
		for _, bad := range []ObjectStorageSettingsInput{
			{Provider: ObjectStorageProviderS3, Endpoint: "https://s3.example.com", Bucket: "INVALID_BUCKET", AccessKey: "ak", SecretKey: "sk"},
			{Provider: ObjectStorageProviderS3, Endpoint: "https://s3.example.com", Bucket: "192.168.1.1", AccessKey: "ak", SecretKey: "sk"},
			{Provider: ObjectStorageProviderS3, Endpoint: "https://user:pass@s3.example.com", Bucket: "valid-bucket", AccessKey: "ak", SecretKey: "sk"},
			{Provider: ObjectStorageProviderS3, Endpoint: "https://s3.example.com/subpath", Bucket: "valid-bucket", AccessKey: "ak", SecretKey: "sk"},
			{Provider: ObjectStorageProviderS3, Endpoint: "https://s3.example.com?q=1", Bucket: "valid-bucket", AccessKey: "ak", SecretKey: "sk"},
		} {
			if _, err := uc.SaveObjectStorage(sctx, bad); err == nil {
				t.Errorf("SaveObjectStorage accepted invalid input %+v", bad)
			}
		}

		// Raw driver error is never leaked to admin response.
		errTester := &errStorageTester{err: errors.New("dial tcp 10.0.0.5:9000: raw internal minio xml secret")}
		ucErr := NewSettingUsecase(repo, nil, box, nil, nil, errTester, nil, nil, nil)
		res, err = ucErr.TestObjectStorage(sctx, ObjectStorageSettingsInput{
			Provider: ObjectStorageProviderS3, Endpoint: "https://s3.example.com", Bucket: "my-bucket", AccessKey: "ak",
		})
		if err != nil || res.OK {
			t.Fatalf("expected failed test result, got %+v err=%v", res, err)
		}
		if strings.Contains(res.Error, "10.0.0.5") || strings.Contains(res.Error, "minio") {
			t.Fatalf("raw storage error leaked in TestObjectStorage: %q", res.Error)
		}
		errTester.err = fmt.Errorf("%w: raw internal signature detail", ErrObjectStorageAuthFailed)
		res, err = ucErr.TestObjectStorage(sctx, ObjectStorageSettingsInput{
			Provider: ObjectStorageProviderS3, Endpoint: "https://s3.example.com", Bucket: "my-bucket", AccessKey: "ak",
		})
		if err != nil || res.Error != ErrObjectStorageAuthFailed.Error() {
			t.Fatalf("categorized auth error = %q, want %q", res.Error, ErrObjectStorageAuthFailed.Error())
		}
	})

	t.Run("finishVoiceCreateSuccess respects applied=false from tasks.UpdateStatus", func(t *testing.T) {
		f := newVoiceFixture(t)
		_, key := f.addKey(t, "keyA")
		a1 := f.addAccount(t, "acc1", 1, "tok1")
		taskID := uuid.New()
		reqID := "req-applied-false"
		_ = f.tasks.Create(ctx, &SunoTask{ID: taskID, RequestID: reqID, APIKeyID: key.ID, Operation: VoiceOperationCreate, Status: ClipUpstreamError})
		_ = f.logRepo.Create(ctx, &SunoUsageLog{ID: reqID, KeyID: key.ID, Status: UsageStatusFailed})

		f.voiceUC.finishVoiceCreateSuccess(
			ctx,
			SunoVoiceCreatePayload{TaskID: taskID, RequestID: reqID, APIKeyID: key.ID, PhraseID: "p-x", Name: "V", StartedAt: time.Now()},
			nil,
			a1,
			&SunoVoicePhraseRecord{ID: "p-x", AccountID: a1.ID, APIKeyID: key.ID, Language: "en"},
			&SunoProcessedVoice{ID: "clip-x", Status: "complete", VoiceRecordingID: "rec-x", VocalEndS: 12},
			"rec-x",
			&SunoVoiceVerificationResult{ID: "ver-x", Status: "approved"},
			&SunoPersona{ID: "persona-x", Name: "V"},
			[]byte("wav"),
			0, 12,
		)
		// Because task was already terminal (applied=false), usage log must NOT be overwritten to success.
		if logEntry, _ := f.logRepo.GetByRequestID(ctx, reqID); logEntry.Status != UsageStatusFailed {
			t.Fatalf("usage log status = %q; want failed preserved when applied=false", logEntry.Status)
		}
	})
}

func TestRebuildVoiceFailsOverAndCoolsDownOn429And502(t *testing.T) {
	for _, tc := range []struct {
		name           string
		status         int
		wantOutcome    string
		wantCooldownBy string
	}{
		{"429 rate limited", http.StatusTooManyRequests, UsageErrRateLimited, cooldownRateLimited},
		{"502 upstream error", http.StatusBadGateway, UsageErrUpstreamError, cooldownUpstream},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newVoiceFixture(t)
			_, key := f.addKey(t, "keyA")
			a1 := f.addAccount(t, "acc1", 1, "tok1")
			a2 := f.addAccount(t, "acc2", 2, "tok2")
			a3 := f.addAccount(t, "acc3", 3, "tok3")
			ctx := context.Background()
			voice := f.seedVoice(t, key, a1, "en")
			f.lose(t, voice, a1.ID)
			f.driver.listErr["tok2"] = &SunoUpstreamError{StatusCode: tc.status, Message: "upstream transient fault"}

			if err := f.voiceUC.Rebuild(ctx, SunoVoiceBindPayload{
				VoiceID:    voice.ID,
				Kind:       VoiceBindNeed,
				DeadlineAt: time.Now().Add(10 * time.Minute),
			}); err != nil {
				t.Fatalf("Rebuild failed instead of switching to healthy acc3: %v", err)
			}
			if inst := f.voices.instance(voice.ID, a3.ID); inst == nil || inst.Status != VoiceInstanceReady {
				t.Fatalf("expected voice rebuilt on acc3, got %+v", inst)
			}
			acc2, _ := f.accRepo.Get(ctx, a2.ID)
			if acc2.CooldownUntil == nil || acc2.CooldownReason != tc.wantCooldownBy {
				t.Fatalf("acc2 cooldown = (%v, %q); want active cooldown reason=%q", acc2.CooldownUntil, acc2.CooldownReason, tc.wantCooldownBy)
			}
			attempts := f.logRepo.logs[len(f.logRepo.logs)-1].Attempts
			if len(attempts) != 2 || attempts[0].AccountID != a2.ID.String() || attempts[0].Outcome != tc.wantOutcome ||
				attempts[0].HTTPStatus == nil || *attempts[0].HTTPStatus != tc.status ||
				attempts[1].AccountID != a3.ID.String() || attempts[1].Outcome != UsageStatusSuccess {
				t.Fatalf("unexpected rebuild attempts: %+v", attempts)
			}
		})
	}
}

func TestRebuildVoiceClonerTransientErrorDoesNotSwitchOrCoolAccount(t *testing.T) {
	f := newVoiceFixture(t)
	_, key := f.addKey(t, "keyA")
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	a2 := f.addAccount(t, "acc2", 2, "tok2")
	a3 := f.addAccount(t, "acc3", 3, "tok3")
	ctx := context.Background()
	voice := f.seedVoice(t, key, a1, "en")
	f.lose(t, voice, a1.ID)
	f.cloner.errs = []error{errors.New("volcengine temporary 503")}

	if err := f.voiceUC.Rebuild(ctx, SunoVoiceBindPayload{
		VoiceID:    voice.ID,
		Kind:       VoiceBindNeed,
		DeadlineAt: time.Now().Add(10 * time.Minute),
	}); err == nil {
		t.Fatal("expected transient cloner error to be returned for retry")
	}
	// Must not switch to acc3 or cool down healthy acc2.
	if inst := f.voices.instance(voice.ID, a3.ID); inst != nil {
		t.Fatalf("unexpected rebuild on acc3 after cloner fault: %+v", inst)
	}
	if acc2, _ := f.accRepo.Get(ctx, a2.ID); acc2.CooldownUntil != nil {
		t.Fatalf("healthy acc2 must not be cooled down on cloner fault: %+v", acc2)
	}
	attempts := f.logRepo.logs[len(f.logRepo.logs)-1].Attempts
	if len(attempts) != 1 || attempts[0].AccountID != a2.ID.String() {
		t.Fatalf("expected 1 attempt on acc2 without failing over to acc3, got %+v", attempts)
	}
}

func TestVoicePhraseFailsOverWhenAccountReturns429(t *testing.T) {
	f := newVoiceFixture(t)
	rawKey, _ := f.addKey(t, "keyA")
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	a2 := f.addAccount(t, "acc2", 2, "tok2")
	ctx := context.Background()

	f.driver.listErr["tok1"] = &SunoUpstreamError{StatusCode: http.StatusTooManyRequests, Message: "too many requests"}
	resp := f.fetchPhrase(t, rawKey)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v0/voices/phrase: %d %s", resp.StatusCode, resp.Body)
	}
	if tokens := f.driver.tokensFor("phrase"); len(tokens) != 1 || tokens[0] != "tok2" {
		t.Fatalf("phrase tokens = %v; want only [tok2] (skip 429 acc1)", tokens)
	}
	if acc1, _ := f.accRepo.Get(ctx, a1.ID); acc1.CooldownUntil == nil || acc1.CooldownReason != cooldownRateLimited {
		t.Fatalf("acc1 cooldown = (%v, %q); want rate_limited cooldown", acc1.CooldownUntil, acc1.CooldownReason)
	}
	if phrase, _ := f.enrolments.GetVoicePhrase(ctx, "phrase-1"); phrase == nil || phrase.AccountID != a2.ID {
		t.Fatalf("phrase = %+v; want a2", phrase)
	}
}

func TestRebuildVoiceUsesTuningFailoverAttemptsAndGroupDispatch(t *testing.T) {
	f := newVoiceFixture(t)
	groups := newMemSunoGroupRepo()
	groupID := uuid.New()
	groups.groups[groupID] = &SunoGroup{
		ID:            groupID,
		Name:          "low-prio-first",
		Dispatch:      SunoGroupDispatchPriority,
		PriorityOrder: SunoGroupPriorityLow,
	}
	f.voiceUC.UseGroups(groups)
	tuning := DefaultSunoTuning()
	tuning.FailoverAttempts = 5
	f.voiceUC.UseTuning(tuning)

	_, key := f.addKey(t, "keyG")
	ctx := context.Background()
	aOrigin := f.addAccount(t, "acc-origin", 1, "tok-origin")
	// Add 5 accounts in groupID with distinct priorities so priority_order=low visits
	// prio=50 -> 40 -> 30 -> 20 -> 10. With FailoverAttempts=5 (exceeding old hardcoded 3),
	// 4 failures with 429 must still reach the 5th account and succeed.
	prios := []int{10, 20, 30, 40, 50}
	var accs []*SunoAccount
	for i, pr := range prios {
		tok := fmt.Sprintf("tok-g-%d", pr)
		acc := f.addAccount(t, fmt.Sprintf("acc-g-%d", pr), pr, tok)
		f.accRepo.accounts[acc.ID].GroupID = &groupID
		accs = append(accs, acc)
		if i > 0 { // prio 20, 30, 40, 50 all return 429; only prio 10 (5th tried) succeeds!
			f.driver.listErr[tok] = &SunoUpstreamError{StatusCode: http.StatusTooManyRequests, Message: "rate limited"}
		}
	}
	voice := f.seedVoice(t, key, aOrigin, "en")
	f.lose(t, voice, aOrigin.ID)

	if err := f.voiceUC.Rebuild(ctx, SunoVoiceBindPayload{
		VoiceID:    voice.ID,
		GroupID:    &groupID,
		Kind:       VoiceBindNeed,
		DeadlineAt: time.Now().Add(10 * time.Minute),
	}); err != nil {
		t.Fatalf("Rebuild with FailoverAttempts=5 failed: %v", err)
	}
	inst := f.voices.instance(voice.ID, accs[0].ID) // prio=10, tried 5th under priority_order=low
	if inst == nil {
		t.Fatalf("expected rebuild to succeed on 5th account (prio=10) under priority_order=low")
	}
	attempts := f.logRepo.logs[len(f.logRepo.logs)-1].Attempts
	if len(attempts) != 5 {
		t.Fatalf("expected 5 attempts (4x 429 + 1 success), got %d: %+v", len(attempts), attempts)
	}
	if attempts[0].AccountID != accs[4].ID.String() {
		t.Fatalf("first attempt went to %s; want %s (prio=50 under priority_order=low)", attempts[0].AccountID, accs[4].ID)
	}

	// Unknown 403 must stop immediately (ActionStop) without switching accounts or cooling down.
	voice2 := f.seedVoice(t, key, aOrigin, "en")
	b1 := f.addAccount(t, "acc-403-1", 1, "tok-403-1")
	b2 := f.addAccount(t, "acc-403-2", 2, "tok-403-2")
	f.driver.listErr["tok-403-1"] = &SunoUpstreamError{StatusCode: http.StatusForbidden, Message: "generic forbidden"}
	err := f.voiceUC.Rebuild(ctx, SunoVoiceBindPayload{
		VoiceID:    voice2.ID,
		Kind:       VoiceBindNeed,
		DeadlineAt: time.Now().Add(10 * time.Minute),
	})
	if err == nil {
		t.Fatal("expected Rebuild to fail on unknown 403")
	}
	if inst2 := f.voices.instance(voice2.ID, b2.ID); inst2 != nil {
		t.Fatalf("Rebuild must NOT switch to b2 on unknown 403, got %+v", inst2)
	}
	if storedB1, _ := f.accRepo.Get(ctx, b1.ID); storedB1.CooldownUntil != nil {
		t.Fatalf("b1 must NOT be cooled down on unknown 403, got %v", storedB1.CooldownUntil)
	}
}

func TestProcessVoiceCreateRetryableVsFatalErrors(t *testing.T) {
	f := newVoiceFixture(t)
	rawKey, key := f.addKey(t, "keyA")
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	f.addAccount(t, "acc2", 2, "tok2")
	ctx := context.Background()
	_ = f.enrolments.CreateVoicePhrase(ctx, &SunoVoicePhraseRecord{ID: "p-retry", AccountID: a1.ID, APIKeyID: key.ID, Language: "en"})

	// 1. Still-processing recording (ErrVoiceRecordingNotReady) requeues without cooling down acc1 or switching accounts.
	f.driver.uploadStatus = "processing"
	srcFileID := uuid.MustParse(f.storeFile(t, rawKey, []byte("wav-data")))
	verFileID := uuid.MustParse(f.storeFile(t, rawKey, []byte("wav-data")))
	taskID := uuid.New()
	reqID := "req-create-requeue"
	_ = f.tasks.Create(ctx, &SunoTask{ID: taskID, RequestID: reqID, APIKeyID: key.ID, Operation: VoiceOperationCreate, Status: ClipUpstreamSubmitted})
	_ = f.logRepo.Create(ctx, &SunoUsageLog{ID: reqID, KeyID: key.ID, Status: UsageStatusRunning})

	if err := f.voiceUC.ProcessVoiceCreate(ctx, SunoVoiceCreatePayload{
		TaskID: taskID, RequestID: reqID, APIKeyID: key.ID, PhraseID: "p-retry", Name: "V",
		SourceFileID: srcFileID, VerificationFileID: verFileID,
		StartedAt: time.Now(), Attempt: 1, DeadlineAt: time.Now().Add(10 * time.Minute),
	}); err != nil {
		t.Fatalf("ProcessVoiceCreate(requeue): %v", err)
	}
	for _, tok := range f.driver.tokensFor("upload") {
		if tok != "tok1" {
			t.Fatalf("ProcessVoiceCreate switched away from phrase account: %v", f.driver.tokensFor("upload"))
		}
	}
	if acc1, _ := f.accRepo.Get(ctx, a1.ID); acc1.CooldownUntil != nil {
		t.Fatalf("acc1 must NOT be cooled down on processing requeue, got %v", acc1.CooldownUntil)
	}
	if requeued, ok := f.queue.popCreate(); !ok || requeued.Attempt != 2 {
		t.Fatalf("expected requeued attempt 2, got (%+v, ok=%v)", requeued, ok)
	}

	// 2. Unknown 403 must stop immediately without requeueing.
	f.driver.uploadStatus = "complete"
	f.driver.stemFailures = map[string]error{"tok1": &SunoUpstreamError{StatusCode: http.StatusForbidden, Message: "generic forbidden"}}
	taskID2 := uuid.New()
	reqID2 := "req-create-403"
	_ = f.tasks.Create(ctx, &SunoTask{ID: taskID2, RequestID: reqID2, APIKeyID: key.ID, Operation: VoiceOperationCreate, Status: ClipUpstreamSubmitted})
	_ = f.logRepo.Create(ctx, &SunoUsageLog{ID: reqID2, KeyID: key.ID, Status: UsageStatusRunning})

	if err := f.voiceUC.ProcessVoiceCreate(ctx, SunoVoiceCreatePayload{
		TaskID: taskID2, RequestID: reqID2, APIKeyID: key.ID, PhraseID: "p-retry", Name: "V",
		SourceFileID: srcFileID, VerificationFileID: verFileID,
		StartedAt: time.Now(), Attempt: 1, DeadlineAt: time.Now().Add(10 * time.Minute),
	}); err != nil {
		t.Fatalf("ProcessVoiceCreate(403): %v", err)
	}
	if _, ok := f.queue.popCreate(); ok {
		t.Fatal("unknown 403 must NOT requeue")
	}
	if task2, _ := f.tasks.Get(ctx, taskID2); task2.Status != ClipUpstreamError {
		t.Fatalf("unknown 403 task status = %q; want error", task2.Status)
	}
}

type errStorageTester struct {
	err error
}

func (e *errStorageTester) Test(context.Context, ObjectStorageConfig) (bool, error) {
	return false, e.err
}

type toctouEnrolmentRepo struct {
	SunoVoiceEnrolmentRepo
	onOrphans func()
}

func (r *toctouEnrolmentRepo) OrphanVoiceRecordings(ctx context.Context, before time.Time, limit int) ([]*SunoVoiceRecording, error) {
	out, err := r.SunoVoiceEnrolmentRepo.OrphanVoiceRecordings(ctx, before, limit)
	if r.onOrphans != nil {
		r.onOrphans()
	}
	return out, err
}

func TestVoiceCreateFromFileURLsAndMixedInputs(t *testing.T) {
	ctx := context.Background()

	t.Run("both file_url and verification_file_url download into S3 and create voice", func(t *testing.T) {
		f := newVoiceFixture(t)
		rawKey, _ := f.addKey(t, "keyA")
		f.addAccount(t, "acc1", 1, "tok1")
		if resp := f.fetchPhrase(t, rawKey); resp.StatusCode != http.StatusOK {
			t.Fatalf("phrase: %d %s", resp.StatusCode, resp.Body)
		}

		// Invalid phrase_id must NOT trigger any file_url fetch.
		badResp := f.call(t, rawKey, voiceCreateRoute(SunoVoiceCreateParams{
			FileURL:             "https://cdn.example.com/src.mp3",
			VerificationFileURL: "https://cdn.example.com/ver.wav",
			PhraseID:            "phrase-missing",
			Name:                "Bad",
		}), http.MethodPost, "/v0/voices", nil)
		wantVoiceError(t, badResp, http.StatusNotFound, "not_found")
		if len(f.fileQueue.fetches) != 0 {
			t.Fatalf("invalid phrase triggered %d file fetches; want 0", len(f.fileQueue.fetches))
		}

		// Providing both file_id and file_url is refused with 400.
		bothResp := f.call(t, rawKey, voiceCreateRoute(SunoVoiceCreateParams{
			FileID:              "f-1",
			FileURL:             "https://cdn.example.com/src.mp3",
			VerificationFileURL: "https://cdn.example.com/ver.wav",
			PhraseID:            "phrase-1",
			Name:                "Both",
		}), http.MethodPost, "/v0/voices", nil)
		wantVoiceError(t, bothResp, http.StatusBadRequest, "invalid_request")

		// Both URLs -> returns task_id immediately and enqueues 2 file:fetch jobs capped at VoiceMaxUploadBytes.
		resp := f.call(t, rawKey, voiceCreateRoute(SunoVoiceCreateParams{
			FileURL:             "https://cdn.example.com/src.mp3?sig=1",
			VerificationFileURL: "https://cdn.example.com/ver.wav?sig=2",
			PhraseID:            "phrase-1",
			Name:                "URL Voice",
		}), http.MethodPost, "/v0/voices", nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("POST /v0/voices (URLs): %d %s", resp.StatusCode, resp.Body)
		}
		taskID := decodeVoiceBody(t, resp)["task_id"].(string)
		if len(f.fileQueue.fetches) != 2 {
			t.Fatalf("file fetches = %d; want 2", len(f.fileQueue.fetches))
		}
		for i, fp := range f.fileQueue.fetches {
			if fp.MaxBytes != VoiceMaxUploadBytes {
				t.Fatalf("fetch[%d].MaxBytes = %d; want %d", i, fp.MaxBytes, VoiceMaxUploadBytes)
			}
		}

		// While files are still processing, ProcessVoiceCreate requeues cleanly without touching Suno.
		p1, ok := f.queue.popCreate()
		if !ok {
			t.Fatal("expected queued voice create task")
		}
		if err := f.voiceUC.ProcessVoiceCreate(ctx, p1); err != nil {
			t.Fatalf("ProcessVoiceCreate(processing): %v", err)
		}
		p2, ok := f.queue.popCreate()
		if !ok || p2.Attempt != 2 {
			t.Fatalf("expected requeued attempt 2, got (%+v, ok=%v)", p2, ok)
		}

		// Complete both file:fetch jobs -> bytes land in S3 under files/{id}.
		f.fileFetcher.data = []byte("fetched-voice-audio")
		for _, fp := range f.fileQueue.fetches {
			if err := f.fileUC.ProcessFetch(ctx, fp); err != nil {
				t.Fatalf("ProcessFetch: %v", err)
			}
		}
		if err := f.voiceUC.ProcessVoiceCreate(ctx, p2); err != nil {
			t.Fatalf("ProcessVoiceCreate(ready): %v", err)
		}
		taskBody := decodeVoiceBody(t, f.getTask(t, rawKey, taskID))
		if taskBody["status"] != ClipUpstreamComplete || taskBody["voice"] == nil {
			t.Fatalf("task = %v; want complete with voice", taskBody)
		}
	})

	t.Run("mixed file_id + verification_file_url works and fetch error fails fast", func(t *testing.T) {
		f := newVoiceFixture(t)
		rawKey, _ := f.addKey(t, "keyA")
		a1 := f.addAccount(t, "acc1", 1, "tok1")
		if resp := f.fetchPhrase(t, rawKey); resp.StatusCode != http.StatusOK {
			t.Fatalf("phrase: %d %s", resp.StatusCode, resp.Body)
		}
		srcFileID := f.storeFile(t, rawKey, []byte("pre-uploaded-source"))

		// Mixed: file_id + verification_file_url.
		resp := f.call(t, rawKey, voiceCreateRoute(SunoVoiceCreateParams{
			FileID:              srcFileID,
			VerificationFileURL: "https://cdn.example.com/ver.wav",
			PhraseID:            "phrase-1",
			Name:                "Mixed Voice",
		}), http.MethodPost, "/v0/voices", nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("POST /v0/voices (mixed): %d %s", resp.StatusCode, resp.Body)
		}
		taskID := decodeVoiceBody(t, resp)["task_id"].(string)
		if len(f.fileQueue.fetches) != 1 {
			t.Fatalf("file fetches = %d; want 1 (verification only)", len(f.fileQueue.fetches))
		}
		f.fileFetcher.data = []byte("ver-wav-bytes")
		if err := f.fileUC.ProcessFetch(ctx, f.fileQueue.fetches[0]); err != nil {
			t.Fatalf("ProcessFetch(ver): %v", err)
		}
		p, _ := f.queue.popCreate()
		if err := f.voiceUC.ProcessVoiceCreate(ctx, p); err != nil {
			t.Fatalf("ProcessVoiceCreate(mixed): %v", err)
		}
		if body := decodeVoiceBody(t, f.getTask(t, rawKey, taskID)); body["status"] != ClipUpstreamComplete {
			t.Fatalf("mixed voice task = %v; want complete", body)
		}

		// Permanent fetch error on verification_file_url fails task fast at file stage without cooling down acc1.
		phraseResp2 := f.fetchPhrase(t, rawKey)
		if phraseResp2.StatusCode != http.StatusOK {
			t.Fatalf("phrase 2: %d %s", phraseResp2.StatusCode, phraseResp2.Body)
		}
		phraseID2 := decodeVoiceBody(t, phraseResp2)["phrase_id"].(string)
		f.fileFetcher.err = &SunoRemoteFetchError{Code: RemoteFetchNotFound, Message: "404 not found"}
		resp2 := f.call(t, rawKey, voiceCreateRoute(SunoVoiceCreateParams{
			FileID:              srcFileID,
			VerificationFileURL: "https://cdn.example.com/missing-ver.wav",
			PhraseID:            phraseID2,
			Name:                "Fail Voice",
		}), http.MethodPost, "/v0/voices", nil)
		if resp2.StatusCode != http.StatusOK {
			t.Fatalf("POST /v0/voices (fail URL): %d %s", resp2.StatusCode, resp2.Body)
		}
		taskID2 := decodeVoiceBody(t, resp2)["task_id"].(string)
		if err := f.fileUC.ProcessFetch(ctx, f.fileQueue.fetches[1]); err != nil {
			t.Fatalf("ProcessFetch(404): %v", err)
		}
		p2, _ := f.queue.popCreate()
		if err := f.voiceUC.ProcessVoiceCreate(ctx, p2); err != nil {
			t.Fatalf("ProcessVoiceCreate(404): %v", err)
		}
		if _, requeued := f.queue.popCreate(); requeued {
			t.Fatal("failed file fetch must not requeue voice create")
		}
		stored2, _ := f.tasks.Get(ctx, uuid.MustParse(taskID2))
		if stored2.Status != ClipUpstreamError || stored2.ErrorStage != ClipErrStageFile || !strings.Contains(stored2.ErrorMessage, RemoteFetchNotFound) {
			t.Fatalf("stored2 = %+v; want error/file mentioning %s", stored2, RemoteFetchNotFound)
		}
		if acc, _ := f.accRepo.Get(ctx, a1.ID); acc.CooldownUntil != nil {
			t.Fatalf("account must not be cooled down on client file fetch error: %v", acc.CooldownUntil)
		}
	})

	t.Run("requeue Redis error returns retry error instead of failing task", func(t *testing.T) {
		f := newVoiceFixture(t)
		rawKey, _ := f.addKey(t, "keyA")
		f.addAccount(t, "acc1", 1, "tok1")
		if resp := f.fetchPhrase(t, rawKey); resp.StatusCode != http.StatusOK {
			t.Fatalf("phrase: %d %s", resp.StatusCode, resp.Body)
		}
		srcFileID := f.storeFile(t, rawKey, []byte("pre-uploaded-source"))
		resp := f.call(t, rawKey, voiceCreateRoute(SunoVoiceCreateParams{
			FileID:              srcFileID,
			VerificationFileURL: "https://cdn.example.com/slow-ver.wav",
			PhraseID:            "phrase-1",
			Name:                "Retry Voice",
		}), http.MethodPost, "/v0/voices", nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("POST /v0/voices: %d %s", resp.StatusCode, resp.Body)
		}
		taskID := uuid.MustParse(decodeVoiceBody(t, resp)["task_id"].(string))
		p, _ := f.queue.popCreate()

		f.queue.createErr = errors.New("redis connection refused")
		if err := f.voiceUC.ProcessVoiceCreate(ctx, p); err == nil {
			t.Fatal("ProcessVoiceCreate should return Redis enqueue error for Asynq retry")
		}
		if stored, _ := f.tasks.Get(ctx, taskID); stored.IsTerminal() {
			t.Fatalf("voice task became terminal (%+v) on Redis enqueue error; want retryable", stored)
		}
	})

	t.Run("bad verification_file_id prevents triggering file_url fetch and failed file short-circuits sibling wait", func(t *testing.T) {
		f := newVoiceFixture(t)
		rawKey, _ := f.addKey(t, "keyA")
		f.addAccount(t, "acc1", 1, "tok1")
		if resp := f.fetchPhrase(t, rawKey); resp.StatusCode != http.StatusOK {
			t.Fatalf("phrase: %d %s", resp.StatusCode, resp.Body)
		}

		// 1. file_url paired with an unknown verification_file_id must fail 404
		// BEFORE creating any SunoFile or queuing file:fetch.
		badResp := f.call(t, rawKey, voiceCreateRoute(SunoVoiceCreateParams{
			FileURL:            "https://cdn.example.com/src.mp3",
			VerificationFileID: uuid.NewString(),
			PhraseID:           "phrase-1",
			Name:               "No Side Effects",
		}), http.MethodPost, "/v0/voices", nil)
		if badResp.StatusCode != http.StatusNotFound {
			t.Fatalf("bad verification_file_id status = %d %s; want 404", badResp.StatusCode, badResp.Body)
		}
		if len(f.fileQueue.fetches) != 0 {
			t.Fatalf("bad verification_file_id triggered %d file fetches; want 0", len(f.fileQueue.fetches))
		}

		// 2. When one file fails permanently while the sibling is still processing,
		// loadVoiceCreateFiles cancels the sibling wait immediately rather than blocking for fileWaitWindow.
		f.voiceUC.fileWaitWindow = 5 * time.Second
		resp := f.call(t, rawKey, voiceCreateRoute(SunoVoiceCreateParams{
			FileURL:             "https://cdn.example.com/missing-src.mp3",
			VerificationFileURL: "https://cdn.example.com/slow-ver.wav",
			PhraseID:            "phrase-1",
			Name:                "Short Circuit",
		}), http.MethodPost, "/v0/voices", nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("POST /v0/voices: %d %s", resp.StatusCode, resp.Body)
		}
		taskID := uuid.MustParse(decodeVoiceBody(t, resp)["task_id"].(string))
		f.fileFetcher.err = &SunoRemoteFetchError{Code: RemoteFetchNotFound, Message: "404"}
		if err := f.fileUC.ProcessFetch(ctx, f.fileQueue.fetches[0]); err != nil {
			t.Fatalf("ProcessFetch(fail src): %v", err)
		}
		p, _ := f.queue.popCreate()
		start := time.Now()
		if err := f.voiceUC.ProcessVoiceCreate(ctx, p); err != nil {
			t.Fatalf("ProcessVoiceCreate: %v", err)
		}
		if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
			t.Fatalf("ProcessVoiceCreate took %s despite immediate permanent failure on sibling; want fast short-circuit", elapsed)
		}
		stored, _ := f.tasks.Get(ctx, taskID)
		if stored.Status != ClipUpstreamError || stored.ErrorStage != ClipErrStageFile {
			t.Fatalf("stored task = %+v; want error/file", stored)
		}
	})
}

// A provider that cannot clone the voice (its language, say) ends the
// rebuild without an error to retry, and the voice is not put in error:
// nothing about it is wrong, and a change of provider brings it back.
func TestRebuildVoiceStopsWhenTheProviderCannotCloneIt(t *testing.T) {
	f := newVoiceFixture(t)
	_, key := f.addKey(t, "keyA")
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	f.addAccount(t, "acc2", 2, "tok2")
	ctx := context.Background()
	voice := f.seedVoice(t, key, a1, "fr")
	f.lose(t, voice, a1.ID)
	f.cloner.unsupported = map[string]bool{"fr": true, "en": true}

	if err := f.voiceUC.Rebuild(ctx, SunoVoiceBindPayload{VoiceID: voice.ID, Kind: VoiceBindNeed, DeadlineAt: time.Now().Add(10 * time.Minute)}); err != nil {
		t.Fatalf("rebuild = %v, want nil: nothing is left to retry", err)
	}
	stored, _ := f.voices.GetVoice(ctx, voice.ID)
	if stored.State != VoiceStateReady || stored.ErrorMessage != "" {
		t.Fatalf("voice = state %q error %q; want it untouched", stored.State, stored.ErrorMessage)
	}
	// The lease is held on for the longest back-off, not counted as a
	// failure, so a generation waiting for the voice does not queue a
	// rebuild every dedupe window.
	if stored.BindLeaseUntil == nil || stored.BindLeaseUntil.Before(time.Now().Add(voiceBindBackoffMax-time.Minute)) {
		t.Fatalf("lease until %v; want about %v from now", stored.BindLeaseUntil, voiceBindBackoffMax)
	}
	if stored.BindFailureCount != 0 {
		t.Fatalf("a provider's limitation counted as a failed rebuild: %d", stored.BindFailureCount)
	}
	// What was and was not asked of Suno and the provider is for
	// TestRebuildVoiceRefusesAnUnsupportedLanguageBeforeUploading to say.
	if logs := f.logRepo.logs; len(logs) == 0 || logs[len(logs)-1].Status != UsageStatusFailed || logs[len(logs)-1].ErrorType != UsageErrBadRequest {
		t.Fatalf("usage log = %+v; want a failed rebuild logged as bad_request", logs)
	}
}

// A voice in a language the provider cannot clone is still brought back
// from Suno's trash: that copy needs no clone. Only a fresh enrolment is
// refused, before a sample is uploaded or a phrase fetched.
func TestRebuildVoiceRestoresFromTheTrashWithoutTheProvider(t *testing.T) {
	f := newVoiceFixture(t)
	_, key := f.addKey(t, "keyA")
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	voice := f.seedVoice(t, key, a1, "fr")
	ctx := context.Background()
	// The copy is evicted to Suno's trash; its account is usable again.
	inst := f.voices.instance(voice.ID, a1.ID)
	if ok, err := f.voices.MarkVoiceInstanceUnavailable(ctx, inst.ID, VoiceInstanceEvicting, time.Now()); err != nil || !ok {
		t.Fatalf("mark evicting = %v, %v", ok, err)
	}
	if ok, err := f.voices.RetagVoiceInstance(ctx, inst.ID, VoiceInstanceEvicting, VoiceInstanceEvicted, time.Now()); err != nil || !ok {
		t.Fatalf("retag evicted = %v, %v", ok, err)
	}
	f.cloner.unsupported = map[string]bool{"fr": true, "en": true}

	if err := f.voiceUC.Rebuild(ctx, SunoVoiceBindPayload{VoiceID: voice.ID, Kind: VoiceBindNeed, DeadlineAt: time.Now().Add(10 * time.Minute)}); err != nil {
		t.Fatalf("rebuild: %v", err)
	}
	if restored := f.voices.instance(voice.ID, a1.ID); restored == nil || restored.Status != VoiceInstanceReady {
		t.Fatalf("instance = %+v; want it restored from the trash", restored)
	}
	for _, name := range f.driver.calls {
		if name == "upload" || name == "phrase" {
			t.Fatalf("the rebuild reached %s: a restored copy needs no clone (calls %v)", name, f.driver.calls)
		}
	}
	if f.cloner.callCount() != 0 {
		t.Fatalf("the cloner was asked %d times", f.cloner.callCount())
	}
}

// A voice recorded in a language the cloner does not speak is rebuilt
// with Suno's phrase asked in one it does: Suno issues a phrase in any
// language, its personas have none, and the verification matches the
// sample by voice, which is the customer's whatever they spoke.
func TestRebuildVoiceAsksThePhraseInALanguageTheClonerSpeaks(t *testing.T) {
	f := newVoiceFixture(t)
	_, key := f.addKey(t, "keyA")
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	a2 := f.addAccount(t, "acc2", 2, "tok2")
	voice := f.seedVoice(t, key, a1, "fr")
	ctx := context.Background()
	f.lose(t, voice, a1.ID)
	f.cloner.unsupported = map[string]bool{"fr": true}

	if err := f.voiceUC.Rebuild(ctx, SunoVoiceBindPayload{VoiceID: voice.ID, Kind: VoiceBindNeed, DeadlineAt: time.Now().Add(10 * time.Minute)}); err != nil {
		t.Fatalf("rebuild: %v", err)
	}
	if inst := f.voices.instance(voice.ID, a2.ID); inst == nil || inst.Status != VoiceInstanceReady {
		t.Fatalf("instance = %+v; want the voice rebuilt on the second account", inst)
	}
	// The phrase was asked for in English, the fallback for a voice that
	// is not Chinese, and read in it.
	if len(f.driver.languages) != 1 || f.driver.languages[0] != "en" {
		t.Fatalf("phrase languages = %v; want the fallback en", f.driver.languages)
	}
	if len(f.cloner.calls) != 1 || f.cloner.calls[0].Language != "en" || f.cloner.calls[0].Text != "read this phrase aloud" {
		t.Fatalf("cloner calls = %+v; want one, in en", f.cloner.calls)
	}
	// The voice's own language is untouched: the next rebuild tries it first.
	if stored, _ := f.voices.GetVoice(ctx, voice.ID); stored.Language != "fr" {
		t.Fatalf("voice language = %q; want it left as enrolled", stored.Language)
	}
}

// A Chinese voice is asked in Chinese: its language is the one the
// cloner speaks, so the fallback is not for it.
func TestRebuildVoiceKeepsChineseForAChineseVoice(t *testing.T) {
	f := newVoiceFixture(t)
	_, key := f.addKey(t, "keyA")
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	f.addAccount(t, "acc2", 2, "tok2")
	voice := f.seedVoice(t, key, a1, "zh")
	ctx := context.Background()
	f.lose(t, voice, a1.ID)
	if err := f.voiceUC.Rebuild(ctx, SunoVoiceBindPayload{VoiceID: voice.ID, Kind: VoiceBindNeed, DeadlineAt: time.Now().Add(10 * time.Minute)}); err != nil {
		t.Fatalf("rebuild: %v", err)
	}
	if len(f.driver.languages) != 1 || f.driver.languages[0] != "zh" || len(f.cloner.calls) != 1 || f.cloner.calls[0].Language != "zh" {
		t.Fatalf("phrase languages = %v, cloner = %+v; want zh", f.driver.languages, f.cloner.calls)
	}
}

// A rebuild of a voice the provider cannot take stops before anything is
// uploaded to Suno or asked of the provider, and holds the lease for the
// longest back-off without counting a failure.
func TestRebuildVoiceRefusesAnUnsupportedLanguageBeforeUploading(t *testing.T) {
	f := newVoiceFixture(t)
	_, key := f.addKey(t, "keyA")
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	f.addAccount(t, "acc2", 2, "tok2")
	voice := f.seedVoice(t, key, a1, "fr")
	ctx := context.Background()
	f.lose(t, voice, a1.ID)
	f.cloner.unsupported = map[string]bool{"fr": true, "en": true}

	if err := f.voiceUC.Rebuild(ctx, SunoVoiceBindPayload{VoiceID: voice.ID, Kind: VoiceBindNeed, DeadlineAt: time.Now().Add(10 * time.Minute)}); err != nil {
		t.Fatalf("rebuild = %v, want nil: nothing is left to retry", err)
	}
	// Personas are listed and slots looked at; nothing is uploaded, no
	// phrase is fetched, nothing is synthesized.
	for _, name := range f.driver.calls {
		if name == "upload" || name == "phrase" || name == "verify" || name == "create-persona" {
			t.Fatalf("the rebuild reached %s for a voice the provider cannot clone (calls %v)", name, f.driver.calls)
		}
	}
	if f.cloner.callCount() != 0 {
		t.Fatalf("the cloner was asked %d times", f.cloner.callCount())
	}
	stored, _ := f.voices.GetVoice(ctx, voice.ID)
	if stored.State != VoiceStateReady || stored.BindFailureCount != 0 || stored.BindLeaseUntil == nil ||
		stored.BindLeaseUntil.Before(time.Now().Add(voiceBindBackoffMax-time.Minute)) {
		t.Fatalf("voice = state %q failures %d lease %v; want ready, no failure, lease held for the back-off", stored.State, stored.BindFailureCount, stored.BindLeaseUntil)
	}
}

// A settings store that cannot say what the provider takes is a failure to
// retry, not a verdict that the voice cannot be cloned.
func TestRebuildVoiceRetriesWhenTheProviderCannotBeRead(t *testing.T) {
	box, err := secure.NewBox(strings.Repeat("k", 32), "voice-test")
	if err != nil {
		t.Fatal(err)
	}
	f := newVoiceFixture(t)
	_, key := f.addKey(t, "keyA")
	a1 := f.addAccount(t, "acc1", 1, "tok1")
	f.addAccount(t, "acc2", 2, "tok2")
	voice := f.seedVoice(t, key, a1, "en")
	ctx := context.Background()
	f.lose(t, voice, a1.ID)
	// A cloner whose settings can be read for "is it enabled" and then
	// fail when the rebuild asks what the provider takes.
	store := newMemSettingRepo()
	if err := store.Save(ctx, settingVoice, storedVoiceSettings{Enabled: true, Provider: VoiceProviderVolcengine, APIKeyBox: box.Seal("k")}); err != nil {
		t.Fatal(err)
	}
	flaky := &flakySettingRepo{memSettingRepo: store, failLoadsAfter: 1}
	f.voiceUC.cloner = NewDynamicVoiceCloner(flaky, box, &fakeClonerFactory{cloner: f.cloner})

	err = f.voiceUC.Rebuild(ctx, SunoVoiceBindPayload{VoiceID: voice.ID, Kind: VoiceBindNeed, DeadlineAt: time.Now().Add(10 * time.Minute)})
	if err == nil || errors.Is(err, ErrVoiceClonerUnsupported) {
		t.Fatalf("rebuild = %v, want a retryable error", err)
	}
	stored, _ := f.voices.GetVoice(ctx, voice.ID)
	if stored.State == VoiceStateError {
		t.Fatalf("voice = state %q; a store that cannot be read is no verdict on it", stored.State)
	}
}

// flakySettingRepo reads fine a given number of times, then fails.
type flakySettingRepo struct {
	*memSettingRepo
	loads          int
	failLoadsAfter int
}

func (r *flakySettingRepo) Load(ctx context.Context, key string, v any) (bool, error) {
	if r.loads >= r.failLoadsAfter {
		return false, errors.New("settings store is down")
	}
	r.loads++
	return r.memSettingRepo.Load(ctx, key, v)
}

// fakeClonerFactory builds one cloner whatever the configuration.
type fakeClonerFactory struct{ cloner VoiceCloner }

func (f *fakeClonerFactory) Build(VoiceConfig) (VoiceCloner, error) { return f.cloner, nil }
func (f *fakeClonerFactory) AACSupported() bool                     { return true }
func (f *fakeClonerFactory) Providers() []VoiceProviderInfo         { return nil }
