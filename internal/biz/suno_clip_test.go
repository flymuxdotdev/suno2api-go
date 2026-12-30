package biz

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

type memSunoClipRepo struct {
	mu    sync.Mutex
	clips map[string]*SunoClip
	// now is the clock writes are stamped with; nil means the real one.
	now func() time.Time
	// bindErrs is how many binds still fail, as a storage that is down would.
	bindErrs int
}

func newMemSunoClipRepo() *memSunoClipRepo {
	return &memSunoClipRepo{clips: map[string]*SunoClip{}}
}

func cloneClip(c *SunoClip) *SunoClip {
	if c == nil {
		return nil
	}
	cp := *c
	if c.TaskID != nil {
		tid := *c.TaskID
		cp.TaskID = &tid
	}
	if c.Duration != nil {
		d := *c.Duration
		cp.Duration = &d
	}
	return &cp
}

func (r *memSunoClipRepo) UpsertSubmitted(_ context.Context, c *SunoClip) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.bindErrs > 0 {
		r.bindErrs--
		return errors.New("storage is down")
	}
	if _, exists := r.clips[c.ClipID]; exists {
		return nil
	}
	cp := cloneClip(c)
	cp.CreatedAt = r.stamp()
	cp.UpdatedAt = cp.CreatedAt
	r.clips[c.ClipID] = cp
	return nil
}

func (r *memSunoClipRepo) GetByClipID(_ context.Context, clipID string) (*SunoClip, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	c, ok := r.clips[clipID]
	if !ok {
		return nil, ErrSunoClipNotFound
	}
	return cloneClip(c), nil
}

func (r *memSunoClipRepo) SetShadowClipID(_ context.Context, clipID, shadowClipID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if c, ok := r.clips[clipID]; ok {
		c.ShadowClipID = shadowClipID
		c.UpdatedAt = r.stamp()
	}
	return nil
}

func (r *memSunoClipRepo) ListByTaskID(_ context.Context, taskID uuid.UUID) ([]*SunoClip, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*SunoClip
	for _, c := range r.clips {
		if c.TaskID != nil && *c.TaskID == taskID {
			out = append(out, cloneClip(c))
		}
	}
	slices.SortFunc(out, func(a, b *SunoClip) int {
		if cmp := a.CreatedAt.Compare(b.CreatedAt); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.ClipID, b.ClipID)
	})
	return out, nil
}

func (r *memSunoClipRepo) UpdateUpstream(_ context.Context, clipID string, upd SunoClipUpstreamUpdate) (*SunoClip, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	c, ok := r.clips[clipID]
	if !ok {
		return nil, false, ErrSunoClipNotFound
	}
	if c.IsUpstreamTerminal() {
		return cloneClip(c), false, nil
	}
	c.UpstreamStatus = upd.UpstreamStatus
	if upd.ErrorStage != nil {
		c.ErrorStage = *upd.ErrorStage
	}
	if upd.ErrorMessage != nil {
		c.ErrorMessage = *upd.ErrorMessage
	}
	if upd.Title != nil {
		c.Title = *upd.Title
	}
	if upd.Model != nil {
		c.Model = *upd.Model
	}
	if upd.Duration != nil {
		d := *upd.Duration
		c.Duration = &d
	}
	if upd.SongURL != nil {
		c.SongURL = *upd.SongURL
	}
	if upd.UpstreamAudioURL != nil {
		c.UpstreamAudioURL = *upd.UpstreamAudioURL
	}
	if upd.UpstreamCoverURL != nil {
		c.UpstreamCoverURL = *upd.UpstreamCoverURL
	}
	if upd.UpstreamCoverLargeURL != nil {
		c.UpstreamCoverLargeURL = *upd.UpstreamCoverLargeURL
	}
	if upd.CreditsUsed != nil {
		c.CreditsUsed = *upd.CreditsUsed
	}
	c.UpdatedAt = r.stamp()
	return cloneClip(c), true, nil
}

func (r *memSunoClipRepo) UpdateMedia(_ context.Context, clipID string, upd SunoClipMediaUpdate) (*SunoClip, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	c, ok := r.clips[clipID]
	if !ok {
		return nil, false, ErrSunoClipNotFound
	}
	if c.MediaStatus == ClipMediaReady || (!upd.AllowFromFailed && c.MediaStatus == ClipMediaFailed) {
		return cloneClip(c), false, nil
	}
	if upd.MediaStatus != nil {
		c.MediaStatus = *upd.MediaStatus
	}
	if upd.ErrorStage != nil {
		c.ErrorStage = *upd.ErrorStage
	}
	if upd.ErrorMessage != nil {
		c.ErrorMessage = *upd.ErrorMessage
	}
	if upd.Title != nil {
		if title := strings.TrimSpace(*upd.Title); title != "" && strings.TrimSpace(c.Title) == "" {
			c.Title = title
		}
	}
	if upd.AudioObjectKey != nil {
		c.AudioObjectKey = *upd.AudioObjectKey
	}
	if upd.CoverObjectKey != nil {
		c.CoverObjectKey = *upd.CoverObjectKey
	}
	if upd.CoverLargeObjectKey != nil {
		c.CoverLargeObjectKey = *upd.CoverLargeObjectKey
	}
	c.UpdatedAt = r.stamp()
	return cloneClip(c), true, nil
}

func (r *memSunoClipRepo) stamp() time.Time {
	if r.now != nil {
		return r.now()
	}
	return time.Now().UTC()
}

type memSunoTaskRepo struct {
	mu               sync.Mutex
	tasks            map[uuid.UUID]*SunoTask
	now              func() time.Time
	clips            SunoClipRepo
	keyRepo          SunoAPIKeyRepo
	failUpdateStatus error
	// alwaysFailUpdateStatus fails every UpdateStatus while set.
	alwaysFailUpdateStatus error
}

func newMemSunoTaskRepo() *memSunoTaskRepo {
	return &memSunoTaskRepo{tasks: map[uuid.UUID]*SunoTask{}}
}

func cloneTaskResult(r *SunoTaskResult) *SunoTaskResult {
	if r == nil {
		return nil
	}
	res := *r
	if r.Voice != nil {
		v := *r.Voice
		res.Voice = &v
	}
	if r.Stems != nil {
		st := *r.Stems
		if len(r.Stems.Entries) > 0 {
			st.Entries = append([]SunoTaskStemEntry(nil), r.Stems.Entries...)
		}
		res.Stems = &st
	}
	if r.MIDI != nil {
		m := *r.MIDI
		if len(r.MIDI.Instruments) > 0 {
			m.Instruments = append([]SunoMIDIInstrument(nil), r.MIDI.Instruments...)
		}
		res.MIDI = &m
	}
	if r.RemotePoll != nil {
		rp := *r.RemotePoll
		res.RemotePoll = &rp
	}
	return &res
}

func cloneTask(t *SunoTask) *SunoTask {
	if t == nil {
		return nil
	}
	cp := *t
	if t.AccountID != nil {
		id := *t.AccountID
		cp.AccountID = &id
	}
	cp.Result = cloneTaskResult(t.Result)
	return &cp
}

func (r *memSunoTaskRepo) stamp() time.Time {
	if r.now != nil {
		return r.now()
	}
	return time.Now().UTC()
}

func (r *memSunoTaskRepo) Create(_ context.Context, t *SunoTask) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := cloneTask(t)
	if cp.ID == uuid.Nil {
		cp.ID = uuid.New()
		t.ID = cp.ID
	}
	if cp.Status == "" {
		cp.Status = ClipUpstreamSubmitted
	}
	cp.CreatedAt = r.stamp()
	cp.UpdatedAt = cp.CreatedAt
	r.tasks[cp.ID] = cp
	return nil
}

func (r *memSunoTaskRepo) Get(_ context.Context, id uuid.UUID) (*SunoTask, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	t, ok := r.tasks[id]
	if !ok {
		return nil, ErrSunoTaskNotFound
	}
	return cloneTask(t), nil
}

func (r *memSunoTaskRepo) BeginSubmission(_ context.Context, id uuid.UUID, n int) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	t := r.tasks[id]
	if t == nil || t.IsTerminal() || t.IsSubmitted() || t.SubmittingAttempt != nil {
		return false, nil
	}
	t.SubmittingAttempt = &n
	return true, nil
}
func (r *memSunoTaskRepo) ReleaseSubmission(_ context.Context, id uuid.UUID, n int) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if t := r.tasks[id]; t != nil && t.SubmittingAttempt != nil && *t.SubmittingAttempt == n {
		t.SubmittingAttempt = nil
	}
	return nil
}
func (r *memSunoTaskRepo) MarkSubmitted(_ context.Context, id, accountID uuid.UUID, creditsUsed int) (*SunoTask, bool, error) {
	return r.MarkSubmittedRemote(context.Background(), id, accountID, "", creditsUsed, nil)
}

func (r *memSunoTaskRepo) MarkSubmittedRemote(_ context.Context, id, accountID uuid.UUID, upstreamTaskID string, creditsUsed int, remoteMeta *SunoTaskRemotePollMeta) (*SunoTask, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	t, ok := r.tasks[id]
	if !ok {
		return nil, false, ErrSunoTaskNotFound
	}
	if t.Status != ClipUpstreamSubmitted || t.AccountID != nil {
		return cloneTask(t), false, nil
	}
	aid := accountID
	t.SubmittingAttempt = nil
	t.AccountID = &aid
	if upstreamTaskID != "" {
		t.UpstreamTaskID = upstreamTaskID
	}
	if remoteMeta != nil {
		cp := *remoteMeta
		t.Result = &SunoTaskResult{RemotePoll: &cp}
	}
	t.Status = ClipUpstreamQueued
	t.CreditsUsed = creditsUsed
	t.UpdatedAt = r.stamp()
	return cloneTask(t), true, nil
}

func (r *memSunoTaskRepo) UpdateStatus(_ context.Context, id uuid.UUID, upd SunoTaskUpdate) (*SunoTask, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.failUpdateStatus != nil {
		err := r.failUpdateStatus
		r.failUpdateStatus = nil
		return nil, false, err
	}
	if r.alwaysFailUpdateStatus != nil {
		return nil, false, r.alwaysFailUpdateStatus
	}
	t, ok := r.tasks[id]
	if !ok {
		return nil, false, ErrSunoTaskNotFound
	}
	if t.IsTerminal() {
		return cloneTask(t), false, nil
	}
	if upd.OnlyUnsubmitted && (t.Status != ClipUpstreamSubmitted || t.AccountID != nil) {
		return cloneTask(t), false, nil
	}
	// Preserve monotonic RemotePoll flags from existing state and atomically
	// record key usage inside the same lock when RecordRemoteKeyUsage is set.
	var nextResult *SunoTaskResult
	if upd.Result != nil {
		nextResult = cloneTaskResult(upd.Result)
	}
	if t.Result != nil && t.Result.RemotePoll != nil && nextResult != nil {
		if t.Result.RemotePoll.UsageRecorded {
			if nextResult.RemotePoll == nil {
				nextResult.RemotePoll = &SunoTaskRemotePollMeta{}
			}
			nextResult.RemotePoll.UsageRecorded = true
		}
		if t.Result.RemotePoll.ClipsSynced {
			if nextResult.RemotePoll == nil {
				nextResult.RemotePoll = &SunoTaskRemotePollMeta{}
			}
			nextResult.RemotePoll.ClipsSynced = true
		}
	}
	if upd.RecordRemoteKeyUsage != nil && upd.RecordRemoteKeyUsage.APIKeyID != uuid.Nil {
		alreadyRecorded := t.Result != nil && t.Result.RemotePoll != nil && t.Result.RemotePoll.UsageRecorded
		if !alreadyRecorded {
			if r.keyRepo != nil {
				u := upd.RecordRemoteKeyUsage
				if kerr := r.keyRepo.RecordUsage(context.Background(), u.APIKeyID, u.Success, u.Songs, u.At); kerr != nil && !errors.Is(kerr, ErrSunoAPIKeyNotFound) {
					return nil, false, kerr
				}
			}
			if nextResult == nil {
				if t.Result != nil {
					nextResult = cloneTaskResult(t.Result)
				} else {
					nextResult = &SunoTaskResult{}
				}
			}
			if nextResult.RemotePoll == nil {
				nextResult.RemotePoll = &SunoTaskRemotePollMeta{}
			}
			nextResult.RemotePoll.UsageRecorded = true
		}
	}
	if upd.Status != "" {
		t.Status = upd.Status
		t.SubmittingAttempt = nil
	}
	if upd.AccountID != nil {
		aid := *upd.AccountID
		t.AccountID = &aid
	}
	if upd.UpstreamTaskID != nil {
		t.UpstreamTaskID = *upd.UpstreamTaskID
	}
	if upd.Model != nil {
		t.Model = *upd.Model
	}
	if upd.ErrorStage != nil {
		t.ErrorStage = *upd.ErrorStage
	}
	if upd.ErrorMessage != nil {
		t.ErrorMessage = *upd.ErrorMessage
	}
	if upd.CreditsUsed != nil {
		t.CreditsUsed = *upd.CreditsUsed
	}
	if nextResult != nil {
		t.Result = nextResult
	}
	t.UpdatedAt = r.stamp()
	return cloneTask(t), true, nil
}

func (r *memSunoTaskRepo) ListUnsettled(_ context.Context, before time.Time, limit int) ([]*SunoTask, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*SunoTask
	for _, t := range r.tasks {
		if !t.UpdatedAt.Before(before) || t.IsTerminal() || t.AccountID == nil || t.Operation == "midi" {
			continue
		}
		if r.clips == nil {
			continue
		}
		clips, _ := r.clips.ListByTaskID(context.Background(), t.ID)
		open := len(clips) == 0
		for _, c := range clips {
			switch c.UpstreamStatus {
			case ClipUpstreamComplete, ClipUpstreamError, ClipUpstreamUnknown:
			default:
				open = true
			}
		}
		if !open {
			out = append(out, cloneTask(t))
		}
	}
	slices.SortFunc(out, func(a, b *SunoTask) int { return a.UpdatedAt.Compare(b.UpdatedAt) })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (r *memSunoTaskRepo) ListStaleSubmitted(_ context.Context, before, deadlineBefore time.Time, limit int) ([]*SunoTask, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*SunoTask
	for _, t := range r.tasks {
		if t.IsTerminal() {
			continue
		}
		stale := t.UpdatedAt.Before(before)
		isUnsubmitted := t.Status == ClipUpstreamSubmitted && t.AccountID == nil
		isMIDIUpload := t.Operation == SunoOperationMIDIUpload
		if (isUnsubmitted || isMIDIUpload) && t.SubmitDeadlineAt != nil {
			stale = t.SubmitDeadlineAt.Before(deadlineBefore)
		}
		if !stale {
			continue
		}
		isStaleAsyncOp := ((t.Operation == "midi" || t.Operation == "lyrics") && t.UpstreamTaskID == "") || isMIDIUpload
		isStaleQueued := t.Status == ClipUpstreamQueued && t.UpstreamTaskID == ""
		if !isUnsubmitted && !isStaleAsyncOp && !isStaleQueued {
			continue
		}
		out = append(out, cloneTask(t))
	}
	slices.SortFunc(out, func(a, b *SunoTask) int { return a.UpdatedAt.Compare(b.UpdatedAt) })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (r *memSunoTaskRepo) ListStaleRemoteTasks(_ context.Context, before time.Time, limit int) ([]*SunoTask, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*SunoTask
	for _, t := range r.tasks {
		if !t.UpdatedAt.Before(before) || t.IsTerminal() || t.AccountID == nil || t.UpstreamTaskID == "" {
			continue
		}
		out = append(out, cloneTask(t))
	}
	slices.SortFunc(out, func(a, b *SunoTask) int { return a.UpdatedAt.Compare(b.UpdatedAt) })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (r *memSunoClipRepo) ListStale(_ context.Context, before time.Time, limit int) ([]*SunoClip, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*SunoClip
	for _, c := range r.clips {
		if !c.UpdatedAt.Before(before) {
			continue
		}
		if c.IsUpstreamTerminal() && (c.UpstreamStatus != ClipUpstreamComplete || c.MediaStatus == ClipMediaReady || c.MediaStatus == ClipMediaFailed) {
			continue
		}
		out = append(out, cloneClip(c))
	}
	slices.SortFunc(out, func(a, b *SunoClip) int { return a.UpdatedAt.Compare(b.UpdatedAt) })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

type memSunoClipQueue struct {
	mu           sync.Mutex
	submits      []SunoSubmitClipPayload
	submitDelays []time.Duration
	polls        []SunoPollClipPayload
	remotePolls  []SunoPollRemoteTaskPayload
	ingests      []SunoMediaIngestPayload
	midis        []SunoMIDIPayload
	wavExports   []SunoExportWAVPayload
	mp3Exports   []SunoExportMP3Payload
	compatLyrics []SunoCompatLyricsPayload
	midiUploads  []SunoMIDIUploadPayload
	// delays holds the delay asked for each poll and ingest, in order.
	delays []time.Duration
	// pollErr and ingestErr make the matching enqueue fail, as a queue
	// that cannot be reached would.
	pollErr, remotePollErr, ingestErr, midiErr, wavErr, mp3Err, compatLyricsErr, submitErr, midiUploadErr error
}

func (q *memSunoClipQueue) EnqueueSubmit(_ context.Context, p SunoSubmitClipPayload, delay time.Duration) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.submitErr != nil {
		return q.submitErr
	}
	q.submits = append(q.submits, p)
	q.submitDelays = append(q.submitDelays, delay)
	return nil
}

func (q *memSunoClipQueue) EnqueueMIDI(_ context.Context, p SunoMIDIPayload, delay time.Duration) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.midiErr != nil {
		return q.midiErr
	}
	q.midis = append(q.midis, p)
	q.delays = append(q.delays, delay)
	return nil
}

func (q *memSunoClipQueue) EnqueueExportWAV(_ context.Context, p SunoExportWAVPayload) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.wavErr != nil {
		return q.wavErr
	}
	q.wavExports = append(q.wavExports, p)
	return nil
}

func (q *memSunoClipQueue) EnqueueExportMP3(_ context.Context, p SunoExportMP3Payload) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.mp3Err != nil {
		return q.mp3Err
	}
	q.mp3Exports = append(q.mp3Exports, p)
	return nil
}

func (q *memSunoClipQueue) EnqueueCompatLyrics(_ context.Context, p SunoCompatLyricsPayload) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.compatLyricsErr != nil {
		return q.compatLyricsErr
	}
	q.compatLyrics = append(q.compatLyrics, p)
	return nil
}

func (q *memSunoClipQueue) EnqueueMIDIUpload(_ context.Context, p SunoMIDIUploadPayload, _ time.Duration) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.midiUploadErr != nil {
		return q.midiUploadErr
	}
	q.midiUploads = append(q.midiUploads, p)
	return nil
}

func (q *memSunoClipQueue) EnqueuePoll(_ context.Context, p SunoPollClipPayload, delay time.Duration) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.pollErr != nil {
		return q.pollErr
	}
	q.polls = append(q.polls, p)
	q.delays = append(q.delays, delay)
	return nil
}

func (q *memSunoClipQueue) EnqueuePollRemoteTask(_ context.Context, p SunoPollRemoteTaskPayload, delay time.Duration) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.remotePollErr != nil {
		return q.remotePollErr
	}
	q.remotePolls = append(q.remotePolls, p)
	q.delays = append(q.delays, delay)
	return nil
}

func (q *memSunoClipQueue) EnqueueMediaIngest(_ context.Context, p SunoMediaIngestPayload, delay time.Duration) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.ingestErr != nil {
		return q.ingestErr
	}
	q.ingests = append(q.ingests, p)
	q.delays = append(q.delays, delay)
	return nil
}

type memObjectStore struct {
	mu      sync.Mutex
	objects map[string][]byte
	puts    map[string]int
	opens   map[string]int
	putErr  error // when set, Put reads the body and then fails with it
}

func newMemObjectStore() *memObjectStore {
	return &memObjectStore{
		objects: map[string][]byte{},
		puts:    map[string]int{},
		opens:   map[string]int{},
	}
}

func (s *memObjectStore) Put(_ context.Context, key string, r io.Reader, _ int64, ct string) (*ObjectInfo, error) {
	b, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	if s.putErr != nil {
		return nil, s.putErr
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.objects[key] = b
	s.puts[key]++
	return &ObjectInfo{Key: key, Size: int64(len(b)), ContentType: ct}, nil
}

func (s *memObjectStore) Open(_ context.Context, key string) (io.ReadCloser, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.opens[key]++
	b, ok := s.objects[key]
	if !ok {
		return nil, ErrObjectNotFound
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}
func (s *memObjectStore) Stat(_ context.Context, key string) (*ObjectInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.objects[key]
	if !ok {
		return nil, ErrObjectNotFound
	}
	return &ObjectInfo{Key: key, Size: int64(len(b))}, nil
}
func (s *memObjectStore) Delete(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.objects, key)
	return nil
}
func (s *memObjectStore) PresignGet(_ context.Context, key string, _ time.Duration, filename string) (string, error) {
	return "https://s3.local/" + key + "?fn=" + filename, nil
}

type recordingObserver struct {
	events []ClipEventType
}

func (o *recordingObserver) OnClipEvent(_ context.Context, ev ClipEvent) {
	o.events = append(o.events, ev.Type)
}

func TestSunoClipTwoStagePipelineAndLocalRead(t *testing.T) {
	f := newGatewayFixture()
	rawKeyA, _ := f.addKey(t, "keyA")
	rawKeyB, _ := f.addKey(t, "keyB")
	f.addAccount(t, "acc1", 1, "tok1")

	clipRepo := newMemSunoClipRepo()
	taskRepo := newMemSunoTaskRepo()
	queue := &memSunoClipQueue{}
	store := newMemObjectStore()
	obs := &recordingObserver{}

	fetcher := &fakeMediaFetcher{
		base: f.driver,
		audio: func(_ SunoUpstreamRequest) ([]byte, string, error) {
			return []byte("mp3-bytes"), "audio/mpeg", nil
		},
	}
	pipeline := NewSunoClipPipelineUsecase(clipRepo, taskRepo, queue, store, f.accRepo, f.tokens, nil, []SunoDriver{fetcher})
	pipeline.AddObserver(obs)
	f.uc.pipeline = pipeline

	// 1. POST /v0/audio creates a suno_tasks record and returns task_id (< 50ms).
	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		switch req.Path {
		case "/v0/audio":
			return &SunoUpstreamResponse{
				StatusCode: 200,
				Body:       []byte(`{"id":"clip-99","status":"submitted","created_at":"2026-11-21T10:00:00Z"}`),
			}, nil
		case "/v0/audio/clip-99":
			return &SunoUpstreamResponse{
				StatusCode: 200,
				Body:       []byte(`{"id":"clip-99","title":"Neon Rain","status":"complete","audio_url":"https://cdn.suno.ai/audio.mp3","cover_image_url":"https://cdn.suno.ai/cover.jpg","metadata":{"duration":120.5,"model":"v6"}}`),
			}, nil
		default:
			return &SunoUpstreamResponse{StatusCode: 404, Body: []byte(`{}`)}, nil
		}
	}

	submitResp := f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		Body:        []byte(`{"description":"neon rain synthwave"}`),
		BearerToken: rawKeyA,
		Route: &SunoGatewayRoute{
			Operation:       "generate",
			Capability:      SunoCapAudio,
			AffinityMode:    AffinityNone,
			EmitsType:       SunoResourceClip,
			TracksAsyncClip: true,
		},
	})
	if submitResp.StatusCode != 200 {
		t.Fatalf("submit status=%d body=%s", submitResp.StatusCode, submitResp.Body)
	}
	var submitOut struct {
		TaskID string `json:"task_id"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(submitResp.Body, &submitOut); err != nil || submitOut.TaskID == "" || submitOut.Status != ClipUpstreamSubmitted {
		t.Fatalf("unexpected submit body: %s (err=%v)", submitResp.Body, err)
	}
	if len(queue.submits) != 1 || queue.submits[0].TaskID.String() != submitOut.TaskID {
		t.Fatalf("expected 1 async submit enqueued for task %s, got %+v", submitOut.TaskID, queue.submits)
	}

	getTask := func(key string) *SunoGatewayResponse {
		return f.uc.Handle(context.Background(), SunoGatewayRequest{
			Method:      http.MethodGet,
			Path:        "/v0/tasks/" + submitOut.TaskID,
			BearerToken: key,
			Route: &SunoGatewayRoute{
				Operation:     "generate",
				Capability:    SunoCapAudio,
				AffinityID:    submitOut.TaskID,
				LocalTaskRead: true,
			},
		})
	}

	// 1a. Before SubmitClip runs, GET /v0/tasks/{id} returns submitted with clips:[].
	preResp := getTask(rawKeyB)
	if preResp.StatusCode != 200 || !strings.Contains(string(preResp.Body), `"status":"submitted"`) || !strings.Contains(string(preResp.Body), `"clips":[]`) {
		t.Fatalf("pre-submit task = %d %s", preResp.StatusCode, preResp.Body)
	}

	// 1b. Worker executes SubmitClip, recording real Suno clip "clip-99" and enqueueing PollClip.
	if err := f.uc.SubmitClip(context.Background(), queue.submits[0]); err != nil {
		t.Fatalf("SubmitClip: %v", err)
	}
	if len(queue.polls) != 1 || queue.polls[0].ClipID != "clip-99" {
		t.Fatalf("expected 1 poll enqueued for real clip-99, got %+v", queue.polls)
	}

	// 2. PollClip fetches upstream "clip-99", transitions upstream -> complete, and observer enqueues media_ingest.
	if err := pipeline.PollClip(context.Background(), queue.polls[0]); err != nil {
		t.Fatalf("PollClip: %v", err)
	}
	if len(queue.ingests) != 1 || queue.ingests[0].ClipID != "clip-99" {
		t.Fatalf("expected media_ingest enqueued by observer for clip-99, got %+v", queue.ingests)
	}

	// 3. Before media_ingest finishes, GET /v0/audio/{id} and GET /v0/tasks/{id} gate status to "streaming" (no upstream CDN fallback).
	midResp := f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method:      http.MethodGet,
		Path:        "/v0/audio/clip-99",
		BearerToken: rawKeyB,
		Route: &SunoGatewayRoute{
			Operation:     "generate",
			Capability:    SunoCapAudio,
			AffinityMode:  AffinityPreferred,
			AffinityType:  SunoResourceClip,
			AffinityID:    "clip-99",
			LocalClipRead: true,
		},
	})
	if midResp.StatusCode != 200 || !strings.Contains(string(midResp.Body), `"status":"streaming"`) || strings.Contains(string(midResp.Body), "cdn.suno.ai") {
		t.Fatalf("expected gated streaming without cdn fallback, got %d %s", midResp.StatusCode, midResp.Body)
	}
	midTask := getTask(rawKeyB)
	if midTask.StatusCode != 200 || !strings.Contains(string(midTask.Body), `"status":"streaming"`) || !strings.Contains(string(midTask.Body), `"id":"clip-99"`) {
		t.Fatalf("expected task streaming with real clip-99, got %d %s", midTask.StatusCode, midTask.Body)
	}

	// 4. IngestMedia uploads audio & cover to deterministic S3 keys under real clip-99.
	if err := pipeline.IngestMedia(context.Background(), queue.ingests[0]); err != nil {
		t.Fatalf("IngestMedia: %v", err)
	}
	// Re-running IngestMedia is strictly idempotent (zero duplicate S3 puts).
	if err := pipeline.IngestMedia(context.Background(), queue.ingests[0]); err != nil {
		t.Fatalf("second IngestMedia: %v", err)
	}
	if store.puts[ClipAudioObjectKey("clip-99")] != 1 || store.puts[ClipCoverObjectKey("clip-99")] != 1 {
		t.Fatalf("expected exactly 1 S3 put per asset, got %+v", store.puts)
	}

	// 5. GET /v0/tasks/{id} and GET /v0/audio/{id} now return "complete" + signed audio_url + cover_image_url.
	doneTask := getTask(rawKeyB)
	if doneTask.StatusCode != 200 || !strings.Contains(string(doneTask.Body), `"status":"complete"`) || !strings.Contains(string(doneTask.Body), `"audio_url":"https://s3.local/clips/clip-99/audio.mp3`) {
		t.Fatalf("expected complete task with signed audio_url, got %d body=%s", doneTask.StatusCode, doneTask.Body)
	}
	doneResp := f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method:      http.MethodGet,
		Path:        "/v0/audio/clip-99",
		BearerToken: rawKeyB,
		Route: &SunoGatewayRoute{
			Operation:     "generate",
			Capability:    SunoCapAudio,
			AffinityMode:  AffinityPreferred,
			AffinityType:  SunoResourceClip,
			AffinityID:    "clip-99",
			LocalClipRead: true,
		},
	})
	var clipOut V0AudioClipResponse
	_ = json.Unmarshal(doneResp.Body, &clipOut)
	if clipOut.Status != ClipUpstreamComplete ||
		clipOut.AudioURL == nil || !strings.Contains(*clipOut.AudioURL, "https://s3.local/clips/clip-99/audio.mp3") ||
		clipOut.CoverImageURL == nil || !strings.Contains(*clipOut.CoverImageURL, "https://s3.local/clips/clip-99/cover.jpg") {
		t.Fatalf("unexpected complete local clip: %+v", clipOut)
	}

	// 6. POST /v0/audio/{id}/download returns local S3 presigned URL without hitting upstream.
	dlResp := f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio/clip-99/download",
		Body:        []byte(`{"format":"mp3","confirm":true}`),
		BearerToken: rawKeyB,
		Route: &SunoGatewayRoute{
			Operation:     "export",
			Capability:    SunoCapAudio,
			AffinityMode:  AffinityPreferred,
			AffinityType:  SunoResourceClip,
			AffinityID:    "clip-99",
			LocalClipRead: true,
			LocalDownload: true,
		},
	})
	if dlResp.StatusCode != 200 || !strings.Contains(string(dlResp.Body), "https://s3.local/clips/clip-99/audio.mp3") {
		t.Fatalf("unexpected local download resp: %d %s", dlResp.StatusCode, dlResp.Body)
	}

	// Verify observer sequence.
	wantEvents := []ClipEventType{ClipEventSubmitted, ClipEventUpstreamCompleted, ClipEventMediaReady}
	if len(obs.events) != len(wantEvents) {
		t.Fatalf("observer events = %v, want %v", obs.events, wantEvents)
	}
}

func TestSunoClipFailureReconciliationDimensions(t *testing.T) {
	clipRepo := newMemSunoClipRepo()
	queue := &memSunoClipQueue{}
	store := newMemObjectStore()
	pipeline := NewSunoClipPipelineUsecase(clipRepo, nil, queue, store, newMemSunoAccountRepo(), &fakeTokenProvider{}, nil, nil)
	ctx := context.Background()

	// Case 1: Poll deadline exceeded -> upstream_status=unknown (poll_timeout), never misreported as upstream error.
	_ = clipRepo.UpsertSubmitted(ctx, &SunoClip{
		ClipID: "c-timeout", AccountID: uuid.New(), APIKeyID: uuid.New(),
		UpstreamStatus: ClipUpstreamSubmitted, MediaStatus: ClipMediaPending,
	})
	if err := pipeline.PollClip(ctx, SunoPollClipPayload{
		ClipID: "c-timeout", Attempt: 10, DeadlineAt: time.Now().Add(-time.Second),
	}); err != nil {
		t.Fatalf("PollClip timeout: %v", err)
	}
	c1, _ := clipRepo.GetByClipID(ctx, "c-timeout")
	if c1.UpstreamStatus != ClipUpstreamUnknown || c1.ErrorStage != ClipErrStagePollTimeout {
		t.Fatalf("expected unknown/poll_timeout, got %s/%s", c1.UpstreamStatus, c1.ErrorStage)
	}

	// Case 2: Media ingest deadline exceeded -> preserves upstream_status=complete, sets media_status=failed.
	_ = clipRepo.UpsertSubmitted(ctx, &SunoClip{
		ClipID: "c-media-fail", AccountID: uuid.New(), APIKeyID: uuid.New(),
		UpstreamStatus: ClipUpstreamComplete, MediaStatus: ClipMediaPending,
		UpstreamAudioURL: "https://cdn.suno.ai/fail.mp3", CreditsUsed: 5,
	})
	if err := pipeline.IngestMedia(ctx, SunoMediaIngestPayload{
		ClipID: "c-media-fail", DeadlineAt: time.Now().Add(-time.Second),
	}); err != nil {
		t.Fatalf("IngestMedia timeout: %v", err)
	}
	c2, _ := clipRepo.GetByClipID(ctx, "c-media-fail")
	if c2.UpstreamStatus != ClipUpstreamComplete || c2.MediaStatus != ClipMediaFailed || c2.ErrorStage != ClipErrStageMediaIngest || c2.CreditsUsed != 5 {
		t.Fatalf("expected complete+failed+credits=5, got upstream=%s media=%s stage=%s credits=%d", c2.UpstreamStatus, c2.MediaStatus, c2.ErrorStage, c2.CreditsUsed)
	}
}

func TestSunoGatewayThreeTierAffinity(t *testing.T) {
	f := newGatewayFixture()
	rawKey, k := f.addKey(t, "k1")
	a1 := f.addAccount(t, "acc1-dead", 10, "tok1")
	a2 := f.addAccount(t, "acc2-live", 1, "tok2")
	_ = f.accRepo.SetStatus(context.Background(), a1.ID, SunoAccountStatusDisabled, "disabled")

	_ = f.resRepo.UpsertMany(context.Background(), []SunoResource{{
		ResourceType: SunoResourceClip, ResourceID: "clip-owned-by-a1", AccountID: a1.ID, APIKeyID: k.ID,
	}})

	var usedAccount uuid.UUID
	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		usedAccount = req.Account.ID
		return &SunoUpstreamResponse{StatusCode: 200, Body: []byte(`{"id":"new-clip","status":"submitted"}`)}, nil
	}

	// AffinityPreferred (covers): owning account a1 is disabled -> falls back to healthy a2!
	rCover := f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio/clip-owned-by-a1/covers",
		Body:        []byte(`{"style":"jazz"}`),
		BearerToken: rawKey,
		Route: &SunoGatewayRoute{
			Operation:       "cover",
			Capability:      SunoCapAudio,
			AffinityMode:    AffinityPreferred,
			AffinityType:    SunoResourceClip,
			AffinityID:      "clip-owned-by-a1",
			EmitsType:       SunoResourceClip,
			TracksAsyncClip: true,
		},
	})
	if rCover.StatusCode != 200 || usedAccount != a2.ID {
		t.Fatalf("covers AffinityPreferred expected fallback to a2, got status=%d acc=%v", rCover.StatusCode, usedAccount)
	}

	// AffinityRequired (midi_upload): owning account a1 is disabled -> 503 account_unavailable!
	_ = f.resRepo.UpsertMany(context.Background(), []SunoResource{{
		ResourceType: SunoResourceMIDIUpload, ResourceID: "midi-owned-by-a1", AccountID: a1.ID, APIKeyID: k.ID,
	}})
	rReq := f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		Body:        []byte(`{"midi_upload_id":"midi-owned-by-a1"}`),
		BearerToken: rawKey,
		Route: &SunoGatewayRoute{
			Operation:    "generate",
			Capability:   SunoCapAudio,
			AffinityMode: AffinityRequired,
			AffinityType: SunoResourceMIDIUpload,
			AffinityID:   "midi-owned-by-a1",
			EmitsType:    SunoResourceClip,
		},
	})
	if rReq.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("AffinityRequired expected 503, got %d %s", rReq.StatusCode, rReq.Body)
	}
}

func TestGetTaskAggregatesPartialSuccessAndErrors(t *testing.T) {
	f := newGatewayFixture()
	rawKey, k := f.addKey(t, "k1")
	clipRepo := newMemSunoClipRepo()
	taskRepo := newMemSunoTaskRepo()
	store := newMemObjectStore()
	f.uc.pipeline = NewSunoClipPipelineUsecase(clipRepo, taskRepo, nil, store, f.accRepo, f.tokens, nil, []SunoDriver{f.driver})
	ctx := context.Background()

	getTask := func(id string) *SunoGatewayResponse {
		return f.uc.Handle(ctx, SunoGatewayRequest{
			Method:      http.MethodGet,
			Path:        "/v0/tasks/" + id,
			BearerToken: rawKey,
			Route: &SunoGatewayRoute{
				Operation:     "generate",
				Capability:    SunoCapAudio,
				AffinityID:    id,
				LocalTaskRead: true,
			},
		})
	}

	// Invalid / unknown task IDs return 404.
	if r := getTask("not-a-uuid"); r.StatusCode != http.StatusNotFound {
		t.Fatalf("invalid task id: %d %s", r.StatusCode, r.Body)
	}
	if r := getTask(uuid.NewString()); r.StatusCode != http.StatusNotFound {
		t.Fatalf("missing task id: %d %s", r.StatusCode, r.Body)
	}

	// Partial success: 1 clip complete (5 credits) + 1 clip moderation-rejected (0 credits) -> task complete, credits=5.
	partialID := uuid.New()
	_ = taskRepo.Create(ctx, &SunoTask{ID: partialID, RequestID: "req-partial", APIKeyID: k.ID, Operation: "generate", Status: ClipUpstreamQueued})
	_ = clipRepo.UpsertSubmitted(ctx, &SunoClip{
		ClipID: "real-ok", TaskID: &partialID, AccountID: uuid.New(), APIKeyID: k.ID,
		UpstreamStatus: ClipUpstreamComplete, MediaStatus: ClipMediaReady, AudioObjectKey: "clips/real-ok/audio.mp3", CreditsUsed: 5,
	})
	_ = clipRepo.UpsertSubmitted(ctx, &SunoClip{
		ClipID: "real-bad", TaskID: &partialID, AccountID: uuid.New(), APIKeyID: k.ID,
		UpstreamStatus: ClipUpstreamError, MediaStatus: ClipMediaPending, ErrorMessage: "moderation rejected", CreditsUsed: 0,
	})
	rPartial := getTask(partialID.String())
	if rPartial.StatusCode != http.StatusOK {
		t.Fatalf("partial task: status=%d body=%s", rPartial.StatusCode, rPartial.Body)
	}
	var partialOut V0TaskResponse
	if err := json.Unmarshal(rPartial.Body, &partialOut); err != nil {
		t.Fatal(err)
	}
	if partialOut.Status != ClipUpstreamComplete || len(partialOut.Clips) != 2 || partialOut.Error != nil {
		t.Fatalf("unexpected partial task response: %+v", partialOut)
	}

	// All clips failed -> task error with error reason, credits=0.
	failID := uuid.New()
	_ = taskRepo.Create(ctx, &SunoTask{ID: failID, RequestID: "req-fail", APIKeyID: k.ID, Operation: "generate", Status: ClipUpstreamQueued})
	_ = clipRepo.UpsertSubmitted(ctx, &SunoClip{
		ClipID: "fail-1", TaskID: &failID, AccountID: uuid.New(), APIKeyID: k.ID,
		UpstreamStatus: ClipUpstreamError, MediaStatus: ClipMediaPending, ErrorMessage: "lyrics flagged", CreditsUsed: 0,
	})
	rFail := getTask(failID.String())
	if rFail.StatusCode != http.StatusOK {
		t.Fatalf("failed task: status=%d body=%s", rFail.StatusCode, rFail.Body)
	}
	var failOut V0TaskResponse
	if err := json.Unmarshal(rFail.Body, &failOut); err != nil {
		t.Fatal(err)
	}
	if failOut.Status != ClipUpstreamError || failOut.Error == nil || *failOut.Error != "lyrics flagged" {
		t.Fatalf("unexpected failed task response: %+v", failOut)
	}
}

func TestUsageLogClipObserverSyncsStatusTitleDurationAndModel(t *testing.T) {
	ctx := context.Background()
	logs := &memSunoUsageLogRepo{}
	_ = logs.Create(ctx, &SunoUsageLog{
		ID:        "req-1",
		Operation: "generate",
		Model:     "",
		Status:    UsageStatusSuccess,
		Clips: []SunoUsageClip{
			{ID: "clip-1", Status: ClipUpstreamSubmitted},
			{ID: "clip-2", Status: ClipUpstreamSubmitted},
		},
	})

	obs := NewUsageLogClipObserver(logs)
	dur := 83.96
	obs.OnClipEvent(ctx, ClipEvent{
		Type: ClipEventUpstreamCompleted,
		Clip: &SunoClip{
			ClipID:         "clip-1",
			RequestID:      "req-1",
			Title:          "Neon Rain",
			Model:          "v6",
			Duration:       &dur,
			UpstreamStatus: ClipUpstreamComplete,
			MediaStatus:    ClipMediaPending,
		},
	})

	got, _ := logs.GetByRequestID(ctx, "req-1")
	if got.Model != "v6" {
		t.Fatalf("expected model v6, got %q", got.Model)
	}
	if got.Clips[0].Status != ClipUpstreamStreaming || got.Clips[0].Title != "Neon Rain" {
		t.Fatalf("expected streaming + title while media pending, got %+v", got.Clips[0])
	}
	if got.Clips[0].DurationSec == nil || *got.Clips[0].DurationSec != 84 {
		t.Fatalf("expected rounded duration 84, got %+v", got.Clips[0].DurationSec)
	}

	// Media ready transitions clip-1 to complete; clip-2 fails upstream.
	obs.OnClipEvent(ctx, ClipEvent{
		Type: ClipEventMediaReady,
		Clip: &SunoClip{
			ClipID:         "clip-1",
			RequestID:      "req-1",
			Title:          "Neon Rain",
			Model:          "v6",
			Duration:       &dur,
			UpstreamStatus: ClipUpstreamComplete,
			MediaStatus:    ClipMediaReady,
		},
	})
	obs.OnClipEvent(ctx, ClipEvent{
		Type: ClipEventUpstreamFailed,
		Clip: &SunoClip{
			ClipID:         "clip-2",
			RequestID:      "req-1",
			UpstreamStatus: ClipUpstreamError,
			MediaStatus:    ClipMediaPending,
		},
	})

	got, _ = logs.GetByRequestID(ctx, "req-1")
	if got.Clips[0].Status != ClipUpstreamComplete {
		t.Fatalf("expected clip-1 complete, got %+v", got.Clips[0])
	}
	if got.Clips[1].Status != ClipUpstreamError {
		t.Fatalf("expected clip-2 error, got %+v", got.Clips[1])
	}
}

func TestLocalDownloadThreeStateContract(t *testing.T) {
	f := newGatewayFixture()
	store := newMemObjectStore()
	clipRepo := newMemSunoClipRepo()
	queue := &memSunoClipQueue{}
	f.uc.pipeline = NewSunoClipPipelineUsecase(clipRepo, nil, queue, store, f.accRepo, nil, nil, []SunoDriver{f.driver})
	f.uc.UseAudioConverter(&fakeAudioConverter{mp3: []byte("ID3-converted-mp3")})
	rawKey, k := f.addKey(t, "k1")
	acc := f.addAccount(t, "acc1", 10, "tok1")

	ctx := context.Background()
	_, _ = store.Put(ctx, "clips/clip-ready/audio.m4a", strings.NewReader("fake-m4a-bytes"), int64(len("fake-m4a-bytes")), "audio/mp4")
	_ = clipRepo.UpsertSubmitted(ctx, &SunoClip{
		ClipID:         "clip-proc",
		AccountID:      acc.ID,
		APIKeyID:       k.ID,
		UpstreamStatus: ClipUpstreamStreaming,
		MediaStatus:    ClipMediaPending,
	})
	_ = clipRepo.UpsertSubmitted(ctx, &SunoClip{
		ClipID:         "clip-ready",
		AccountID:      acc.ID,
		APIKeyID:       k.ID,
		Title:          "Neon Rain",
		UpstreamStatus: ClipUpstreamComplete,
		MediaStatus:    ClipMediaReady,
		AudioObjectKey: "clips/clip-ready/audio.m4a",
	})

	callDownload := func(clipID, body string) *SunoGatewayResponse {
		return f.uc.Handle(ctx, SunoGatewayRequest{
			Method:      http.MethodPost,
			Path:        "/v0/audio/" + clipID + "/download",
			Body:        []byte(body),
			BearerToken: rawKey,
			Route: &SunoGatewayRoute{
				Operation:     "export",
				Capability:    SunoCapAudio,
				AffinityMode:  AffinityRequired,
				AffinityType:  SunoResourceClip,
				AffinityID:    clipID,
				LocalClipRead: true,
				LocalDownload: true,
			},
		})
	}

	// 1. Without confirm:true -> requires_credit (default format is mp3)
	r1 := callDownload("clip-ready", `{}`)
	if r1.StatusCode != http.StatusOK || !strings.Contains(string(r1.Body), `"status":"requires_credit"`) || !strings.Contains(string(r1.Body), `"format":"mp3"`) {
		t.Fatalf("expected requires_credit(mp3) without confirm, got %d %s", r1.StatusCode, r1.Body)
	}

	// 2. With confirm:true while still ingesting -> processing
	r2 := callDownload("clip-proc", `{"confirm":true,"format":"mp3"}`)
	if r2.StatusCode != http.StatusOK || !strings.Contains(string(r2.Body), `"status":"processing"`) {
		t.Fatalf("expected processing for pending clip, got %d %s", r2.StatusCode, r2.Body)
	}

	// 3. Explicit format="m4a" on m4a clip -> immediate ok with zero transcoding
	rM4A := callDownload("clip-ready", `{"confirm":true,"format":"m4a"}`)
	if rM4A.StatusCode != http.StatusOK || !strings.Contains(string(rM4A.Body), `"status":"ok"`) || !strings.Contains(string(rM4A.Body), `"format":"m4a"`) {
		t.Fatalf("expected immediate ok m4a, got %d %s", rM4A.StatusCode, rM4A.Body)
	}

	// 4. With confirm:true + format="mp3" on m4a clip -> processing + queued -> worker -> ok + url + expires_at (no download_url)
	r3 := callDownload("clip-ready", `{"confirm":true,"format":"mp3"}`)
	if r3.StatusCode != http.StatusOK || !strings.Contains(string(r3.Body), `"status":"processing"`) || !strings.Contains(string(r3.Body), `"format":"mp3"`) {
		t.Fatalf("expected 200 processing(mp3), got %d %s", r3.StatusCode, r3.Body)
	}
	if len(queue.mp3Exports) != 1 || queue.mp3Exports[0].ClipID != "clip-ready" {
		t.Fatalf("expected 1 mp3 export task enqueued, got %+v", queue.mp3Exports)
	}
	if err := f.uc.ProcessExportMP3(ctx, queue.mp3Exports[0], 0, 6); err != nil {
		t.Fatalf("ProcessExportMP3: %v", err)
	}
	r4 := callDownload("clip-ready", `{"confirm":true,"format":"mp3"}`)
	if r4.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 ok after mp3 export, got %d %s", r4.StatusCode, r4.Body)
	}
	var dl map[string]any
	if err := json.Unmarshal(r4.Body, &dl); err != nil {
		t.Fatalf("unmarshal download body: %v", err)
	}
	if dl["status"] != "ok" || dl["format"] != "mp3" || dl["url"] == "" || dl["expires_at"] == "" {
		t.Fatalf("expected ok + mp3 + url + expires_at, got %+v", dl)
	}
	if _, hasLegacy := dl["download_url"]; hasLegacy {
		t.Fatalf("unexpected legacy download_url field in %+v", dl)
	}
}

func TestBuildClientTaskResponseMIDINotes(t *testing.T) {
	ctx := context.Background()
	store := newMemObjectStore()
	uc := NewSunoClipPipelineUsecase(newMemSunoClipRepo(), newMemSunoTaskRepo(), &memSunoClipQueue{}, store, nil, nil, nil, nil)

	notesJSON := `[[{"pitch":60,"start":0.25,"end":0.75,"velocity":0.85}],[{"pitch":36,"start":0.0,"end":0.1,"velocity":1.0}]]`
	store.objects["clips/clip-1/notes.json"] = []byte(notesJSON)

	newTask := func(key string) *SunoTask {
		return &SunoTask{
			ID:        uuid.New(),
			Operation: "midi",
			Status:    ClipUpstreamComplete,
			CreatedAt: time.Now().UTC(),
			Result: &SunoTaskResult{
				MIDI: &SunoTaskMIDIResult{
					ClipID:         "clip-1",
					ObjectKey:      "clips/clip-1/transcription.mid",
					NotesObjectKey: key,
					Instruments: []SunoMIDIInstrument{
						{Name: "Piano", Program: 0, IsDrum: false, NoteCount: 1},
						{Name: "Drums", Program: 0, IsDrum: true, NoteCount: 1},
					},
				},
			},
		}
	}

	task := newTask("clips/clip-1/notes.json")
	resp, err := uc.BuildClientTaskResponse(ctx, task, nil)
	if err != nil {
		t.Fatalf("BuildClientTaskResponse: %v", err)
	}
	if resp.MIDI == nil || resp.MIDI.Status != "ok" || resp.MIDI.URL == nil {
		t.Fatalf("unexpected MIDI response: %+v", resp.MIDI)
	}
	if len(resp.MIDI.Instruments) != 2 {
		t.Fatalf("instruments len = %d, want 2", len(resp.MIDI.Instruments))
	}
	if len(resp.MIDI.Instruments[0].Notes) != 1 || resp.MIDI.Instruments[0].Notes[0].Pitch != 60 || resp.MIDI.Instruments[0].Notes[0].Velocity != 0.85 {
		t.Fatalf("unexpected piano notes: %+v", resp.MIDI.Instruments[0].Notes)
	}
	if len(resp.MIDI.Instruments[1].Notes) != 1 || resp.MIDI.Instruments[1].Notes[0].Pitch != 36 {
		t.Fatalf("unexpected drum notes: %+v", resp.MIDI.Instruments[1].Notes)
	}

	// Repeated poll for the same completed task must be served from the bounded
	// in-memory cache without re-opening notes.json from ObjectStore.
	resp2, err := uc.BuildClientTaskResponse(ctx, task, nil)
	if err != nil || len(resp2.MIDI.Instruments[0].Notes) != 1 {
		t.Fatalf("cached BuildClientTaskResponse = %+v err=%v", resp2, err)
	}
	if gotOpens := store.opens["clips/clip-1/notes.json"]; gotOpens != 1 {
		t.Fatalf("expected notes.json to be opened once (cached on poll 2), got %d", gotOpens)
	}

	// Missing notes.json must fail explicitly instead of silently returning notes: [].
	delete(store.objects, "clips/clip-1/notes.json")
	if _, err := uc.BuildClientTaskResponse(ctx, newTask("clips/clip-1/notes.json"), nil); err == nil {
		t.Fatalf("expected error when notes.json is missing from ObjectStore")
	}

	// Corrupt JSON must fail explicitly.
	store.objects["clips/clip-1/notes.json"] = []byte(`[{"broken"`)
	if _, err := uc.BuildClientTaskResponse(ctx, newTask("clips/clip-1/notes.json"), nil); err == nil {
		t.Fatalf("expected error when notes.json is invalid JSON")
	}

	// Oversized (> 16 MiB) artifact must fail explicitly instead of silent truncation.
	store.objects["clips/clip-1/notes.json"] = bytes.Repeat([]byte(" "), midiNotesMaxBytes+1)
	if _, err := uc.BuildClientTaskResponse(ctx, newTask("clips/clip-1/notes.json"), nil); err == nil {
		t.Fatalf("expected error when notes.json exceeds %d bytes", midiNotesMaxBytes)
	}

	// Track-count mismatch or empty track when note_count > 0 must fail explicitly.
	store.objects["clips/clip-1/notes.json"] = []byte(`[[{"pitch":60,"start":0.1,"end":0.2,"velocity":0.8}],[]]`)
	if _, err := uc.BuildClientTaskResponse(ctx, newTask("clips/clip-1/notes.json"), nil); err == nil {
		t.Fatalf("expected error when track has note_count > 0 but empty notes")
	}

	// handleLocalTaskRead surfaces the failure as 503 storage_unavailable.
	f := newGatewayFixture()
	taskRepo := newMemSunoTaskRepo()
	f.uc.pipeline = NewSunoClipPipelineUsecase(newMemSunoClipRepo(), taskRepo, &memSunoClipQueue{}, store, nil, nil, nil, nil)
	brokenTask := newTask("clips/clip-1/missing.json")
	_ = taskRepo.Create(ctx, brokenTask)
	httpResp := f.uc.handleLocalTaskRead(ctx, "req-midi-503", brokenTask.ID.String())
	if httpResp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(httpResp.Body), "storage_unavailable") {
		t.Fatalf("handleLocalTaskRead = status %d body=%s; want 503 storage_unavailable", httpResp.StatusCode, httpResp.Body)
	}
}

type publicReadTestStore struct {
	*memObjectStore
}

func (s publicReadTestStore) DownloadURL(ctx context.Context, key string, ttl time.Duration, filename string) (ObjectDownloadURL, error) {
	u, err := s.PresignGet(ctx, key, ttl, filename)
	if err != nil {
		return ObjectDownloadURL{}, err
	}
	return ObjectDownloadURL{URL: u}, nil
}

func TestPublicReadDownloadURLsOmitExpiresAt(t *testing.T) {
	ctx := context.Background()
	mem := newMemObjectStore()
	mem.objects["clips/c1/audio.mp3"] = []byte("mp3")
	mem.objects["clips/c1/transcription.mid"] = []byte("mid")
	mem.objects["clips/c1/notes.json"] = []byte(`[[{"pitch":60,"start":0.1,"end":0.2,"velocity":0.8}]]`)
	store := publicReadTestStore{memObjectStore: mem}

	clip := &SunoClip{
		ClipID:         "c1",
		Title:          "Public Song",
		UpstreamStatus: ClipUpstreamComplete,
		MediaStatus:    ClipMediaReady,
		AudioObjectKey: "clips/c1/audio.mp3",
	}
	pipeline := NewSunoClipPipelineUsecase(newMemSunoClipRepo(), newMemSunoTaskRepo(), &memSunoClipQueue{}, store, nil, nil, nil, nil)

	// 1. Playback audio_url omits attachment filename (inline playback), while
	// explicit download endpoint carries the attachment filename.
	clipResp := pipeline.BuildClientClipResponse(ctx, clip)
	if clipResp.AudioURL == nil || !strings.HasSuffix(*clipResp.AudioURL, "?fn=") {
		t.Fatalf("BuildClientClipResponse AudioURL = %v; want empty filename for inline playback", clipResp.AudioURL)
	}
	dl, ok, err := pipeline.BuildLocalDownloadResponse(ctx, clip, "mp3")
	if err != nil || !ok || dl.URL == nil || *dl.URL == "" || dl.ExpiresAt != nil || !strings.HasSuffix(*dl.URL, "?fn=Public Song.mp3") {
		t.Fatalf("BuildLocalDownloadResponse(publicRead) = (%+v, %v, %v); want URL with filename and nil ExpiresAt", dl, ok, err)
	}

	// 2. Gateway presignDownload omits expires_at when publicRead is true.
	f := newGatewayFixture()
	gwDL, err := f.uc.presignDownload(ctx, store, "clips/c1/audio.mp3", "c1", "Public Song", "mp3")
	if err != nil || gwDL.URL == nil || gwDL.ExpiresAt != nil {
		t.Fatalf("presignDownload(publicRead) = (%+v, %v); want URL with nil ExpiresAt", gwDL, err)
	}

	// 3. MIDI task response omits expires_at when publicRead is true.
	midiTask := &SunoTask{
		ID:        uuid.New(),
		Operation: "midi",
		Status:    ClipUpstreamComplete,
		CreatedAt: time.Now().UTC(),
		Result: &SunoTaskResult{
			MIDI: &SunoTaskMIDIResult{
				ClipID:         "c1",
				ObjectKey:      "clips/c1/transcription.mid",
				NotesObjectKey: "clips/c1/notes.json",
				Instruments:    []SunoMIDIInstrument{{Name: "Piano", NoteCount: 1}},
			},
		},
	}
	taskResp, err := pipeline.BuildClientTaskResponse(ctx, midiTask, nil)
	if err != nil || taskResp.MIDI == nil || taskResp.MIDI.URL == nil || taskResp.MIDI.ExpiresAt != nil {
		t.Fatalf("BuildClientTaskResponse(MIDI, publicRead) = (%+v, %v); want MIDI URL with nil ExpiresAt", taskResp, err)
	}
}
