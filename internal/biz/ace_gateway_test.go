package biz

import (
	"bytes"
	"context"
	"io"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/conf"
	kerrors "github.com/go-kratos/kratos/v3/errors"
	"github.com/google/uuid"
)

type fakeAceTaskRepo struct {
	tasks map[uuid.UUID]*AceTask
}

func (r *fakeAceTaskRepo) Create(_ context.Context, t *AceTask) error {
	if r.tasks == nil {
		r.tasks = make(map[uuid.UUID]*AceTask)
	}
	cp := *t
	r.tasks[cp.ID] = &cp
	return nil
}

func (r *fakeAceTaskRepo) Get(_ context.Context, id uuid.UUID) (*AceTask, error) {
	t, ok := r.tasks[id]
	if !ok {
		return nil, ErrAceTaskNotFound
	}
	cp := *t
	return &cp, nil
}

func (r *fakeAceTaskRepo) MarkSubmitted(_ context.Context, id, accountID uuid.UUID, credits int) (*AceTask, bool, error) {
	t, ok := r.tasks[id]
	if !ok {
		return nil, false, ErrAceTaskNotFound
	}
	t.AccountID = &accountID
	t.Status = ClipUpstreamQueued
	t.CreditsUsed = credits
	cp := *t
	return &cp, true, nil
}

func (r *fakeAceTaskRepo) UpdateStatus(_ context.Context, id uuid.UUID, upd AceTaskUpdate) (*AceTask, bool, error) {
	t, ok := r.tasks[id]
	if !ok {
		return nil, false, ErrAceTaskNotFound
	}
	t.Status = upd.Status
	if upd.ErrorStage != nil {
		t.ErrorStage = *upd.ErrorStage
	}
	if upd.ErrorMessage != nil {
		t.ErrorMessage = *upd.ErrorMessage
	}
	if upd.Result != nil {
		t.Result = upd.Result
	}
	cp := *t
	return &cp, true, nil
}

func (r *fakeAceTaskRepo) ListStaleSubmitted(_ context.Context, _ time.Time, _ int) ([]*AceTask, error) {
	return nil, nil
}

type fakeAceClipRepo struct {
	clips map[string]*AceClip
}

func (r *fakeAceClipRepo) UpsertSubmitted(_ context.Context, c *AceClip) error {
	if r.clips == nil {
		r.clips = make(map[string]*AceClip)
	}
	cp := *c
	r.clips[cp.ClipID] = &cp
	return nil
}

func (r *fakeAceClipRepo) GetByClipID(_ context.Context, clipID string) (*AceClip, error) {
	c, ok := r.clips[clipID]
	if !ok {
		return nil, ErrAceClipNotFound
	}
	cp := *c
	return &cp, nil
}

func (r *fakeAceClipRepo) ListByTaskID(_ context.Context, taskID uuid.UUID) ([]*AceClip, error) {
	var out []*AceClip
	for _, c := range r.clips {
		if c.TaskID != nil && *c.TaskID == taskID {
			cp := *c
			out = append(out, &cp)
		}
	}
	return out, nil
}

func (r *fakeAceClipRepo) UpdateUpstream(_ context.Context, clipID string, upd AceClipUpstreamUpdate) (*AceClip, bool, error) {
	c, ok := r.clips[clipID]
	if !ok {
		return nil, false, ErrAceClipNotFound
	}
	c.UpstreamStatus = upd.UpstreamStatus
	cp := *c
	return &cp, true, nil
}

func (r *fakeAceClipRepo) UpdateMedia(_ context.Context, clipID string, upd AceClipMediaUpdate) (*AceClip, bool, error) {
	c, ok := r.clips[clipID]
	if !ok {
		return nil, false, ErrAceClipNotFound
	}
	c.MediaStatus = upd.MediaStatus
	if upd.AudioObjectKey != nil {
		c.AudioObjectKey = *upd.AudioObjectKey
	}
	if upd.WAVObjectKey != nil {
		c.WAVObjectKey = *upd.WAVObjectKey
	}
	cp := *c
	return &cp, true, nil
}

func (r *fakeAceClipRepo) ListStalePending(_ context.Context, _ time.Time, _ int) ([]*AceClip, error) {
	return nil, nil
}

func TestAceGatewaySubmitFailoverAndClientErrorNoFailover(t *testing.T) {
	accRepo := newFakeAceAccountRepo()
	stateRepo := newFakeAceStateRepo()
	taskRepo := &fakeAceTaskRepo{}
	clipRepo := &fakeAceClipRepo{}

	attempts := 0
	cli := &fakeAceClient{
		createFn: func(tok string, in AceCreateAudioInput) ([]AceUpstreamSong, error) {
			attempts++
			if attempts == 1 {
				return nil, &AceUpstreamError{StatusCode: 402, Code: "insufficient_credits", Message: "out of credits"}
			}
			return []AceUpstreamSong{{TaskID: "so_ok_2", Status: "queued", Model: in.Model}}, nil
		},
	}

	accUC, err := NewAceAccountUsecase(accRepo, stateRepo, cli, nil, &conf.Auth{SecretKey: "test-secret-key-at-least-32-chars!"})
	if err != nil {
		t.Fatalf("NewAceAccountUsecase: %v", err)
	}
	ctx := adminCtx()
	a1, _ := accUC.Import(ctx, AceAccountImportInput{Credentials: AceCredentialsInput{RefreshToken: "rt-a"}})
	_, _ = accUC.Import(ctx, AceAccountImportInput{Credentials: AceCredentialsInput{RefreshToken: "rt-b"}})
	// Make a1 highest priority so it is attempted first.
	a1.Priority = -10
	accRepo.accounts[a1.ID].Priority = -10

	gw := NewAceGatewayUsecase(nil, nil, accRepo, accUC, nil, taskRepo, clipRepo, nil, nil, cli, nil)
	tid := uuid.New()
	_ = taskRepo.Create(ctx, &AceTask{ID: tid, RequestID: "req-1", APIKeyID: uuid.New(), Status: ClipUpstreamSubmitted})

	if err := gw.SubmitClip(ctx, AceSubmitClipPayload{
		TaskID:    tid,
		RequestID: "req-1",
		APIKeyID:  uuid.New(),
		Input:     AceCreateAudioInput{Style: "jazz", Instrumental: true, Model: "acemusic-v1"},
	}); err != nil {
		t.Fatalf("SubmitClip: %v", err)
	}
	if attempts != 2 {
		t.Fatalf("attempts = %d, want 2 (failover on 402)", attempts)
	}
	if accRepo.accounts[a1.ID].CooldownUntil == nil {
		t.Fatalf("expected failed account a1 to be cooled down")
	}
	if _, ok := clipRepo.clips["so_ok_2"]; !ok {
		t.Fatalf("expected clip so_ok_2 to be persisted")
	}

	// Client 400 error must NOT fail over.
	attempts = 0
	cli.createFn = func(tok string, in AceCreateAudioInput) ([]AceUpstreamSong, error) {
		attempts++
		return nil, &AceUpstreamError{StatusCode: 400, Code: "invalid_prompt", Message: "bad style"}
	}
	tid2 := uuid.New()
	_ = taskRepo.Create(ctx, &AceTask{ID: tid2, RequestID: "req-2", APIKeyID: uuid.New(), Status: ClipUpstreamSubmitted})
	_ = gw.SubmitClip(ctx, AceSubmitClipPayload{
		TaskID:    tid2,
		RequestID: "req-2",
		APIKeyID:  uuid.New(),
		Input:     AceCreateAudioInput{Style: "bad", Instrumental: true, Model: "acemusic-v1"},
	})
	if attempts != 1 {
		t.Fatalf("400 client error attempts = %d, want 1 (must not failover)", attempts)
	}
	if taskRepo.tasks[tid2].Status != ClipUpstreamError {
		t.Fatalf("task2 status = %s, want error", taskRepo.tasks[tid2].Status)
	}
}

type fakeAceUploadRepo struct {
	uploads map[uuid.UUID]*AceUpload
}

func (r *fakeAceUploadRepo) Create(_ context.Context, u *AceUpload) error {
	if r.uploads == nil {
		r.uploads = make(map[uuid.UUID]*AceUpload)
	}
	cp := *u
	if cp.ID == uuid.Nil {
		cp.ID = uuid.New()
		u.ID = cp.ID
	}
	r.uploads[cp.ID] = &cp
	return nil
}

func (r *fakeAceUploadRepo) Get(_ context.Context, id uuid.UUID) (*AceUpload, error) {
	u, ok := r.uploads[id]
	if !ok {
		return nil, ErrAceUploadNotFound
	}
	cp := *u
	return &cp, nil
}

func (r *fakeAceUploadRepo) GetByUpstreamID(_ context.Context, upstreamID string) (*AceUpload, error) {
	for _, u := range r.uploads {
		if u.UpstreamID == upstreamID {
			cp := *u
			return &cp, nil
		}
	}
	return nil, ErrAceUploadNotFound
}

func (r *fakeAceUploadRepo) Update(_ context.Context, id uuid.UUID, upd AceUploadUpdate) (*AceUpload, error) {
	u, ok := r.uploads[id]
	if !ok {
		return nil, ErrAceUploadNotFound
	}
	if upd.Status != "" {
		u.Status = upd.Status
	}
	if upd.Title != nil {
		u.Title = *upd.Title
	}
	if upd.Lyrics != nil {
		u.Lyrics = *upd.Lyrics
	}
	if upd.ABC != nil {
		u.ABC = *upd.ABC
	}
	if upd.ErrorMessage != nil {
		u.ErrorMessage = *upd.ErrorMessage
	}
	cp := *u
	return &cp, nil
}

type fakeAceMemStore struct {
	objects map[string][]byte
}

func (s *fakeAceMemStore) Put(_ context.Context, key string, r io.Reader, _ int64, _ string) (*ObjectInfo, error) {
	if s.objects == nil {
		s.objects = make(map[string][]byte)
	}
	b, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	s.objects[key] = b
	return &ObjectInfo{Key: key, Size: int64(len(b))}, nil
}

func (s *fakeAceMemStore) Open(_ context.Context, key string) (io.ReadCloser, error) {
	return io.NopCloser(bytes.NewReader(s.objects[key])), nil
}

func (s *fakeAceMemStore) Stat(_ context.Context, key string) (*ObjectInfo, error) {
	b, ok := s.objects[key]
	if !ok {
		return nil, ErrObjectNotFound
	}
	return &ObjectInfo{Key: key, Size: int64(len(b))}, nil
}

func (s *fakeAceMemStore) Delete(_ context.Context, key string) error {
	delete(s.objects, key)
	return nil
}

func (s *fakeAceMemStore) PresignGet(_ context.Context, key string, _ time.Duration, _ string) (string, error) {
	return "https://storage.local/" + key, nil
}

func (s *fakeAceMemStore) PresignPut(_ context.Context, key string, _ time.Duration) (string, error) {
	return "https://storage.local/put/" + key, nil
}

func TestAceGatewayOwnerAffinityCoverMashupAndPlanRequired(t *testing.T) {
	accRepo := newFakeAceAccountRepo()
	stateRepo := newFakeAceStateRepo()
	taskRepo := &fakeAceTaskRepo{}
	clipRepo := &fakeAceClipRepo{}
	uploadRepo := &fakeAceUploadRepo{}
	store := &fakeAceMemStore{}

	var lastToken string
	var lastInput AceCreateAudioInput
	cli := &fakeAceClient{
		createFn: func(tok string, in AceCreateAudioInput) ([]AceUpstreamSong, error) {
			lastToken = tok
			lastInput = in
			return []AceUpstreamSong{{TaskID: "so_cover_out", Status: "queued", Model: in.Model}}, nil
		},
		startStemsFn: func(tok, clipID, mode string) (map[string]AceUpstreamStemGroup, error) {
			return nil, &AceUpstreamError{StatusCode: 402, Code: "plan_required", Message: "Upgrade to split stems"}
		},
	}

	accUC, err := NewAceAccountUsecase(accRepo, stateRepo, cli, nil, &conf.Auth{SecretKey: "test-secret-key-at-least-32-chars!"})
	if err != nil {
		t.Fatalf("NewAceAccountUsecase: %v", err)
	}
	ctx := adminCtx()
	a1, _ := accUC.Import(ctx, AceAccountImportInput{Credentials: AceCredentialsInput{RefreshToken: "rt-owner"}})
	a2, _ := accUC.Import(ctx, AceAccountImportInput{Credentials: AceCredentialsInput{RefreshToken: "rt-other"}})
	// Make a2 higher priority to prove Owner Account Affinity still routes to a1!
	accRepo.accounts[a2.ID].Priority = -100
	accRepo.accounts[a1.ID].Priority = 10

	keyID := uuid.New()
	_ = clipRepo.UpsertSubmitted(ctx, &AceClip{
		ClipID:         "so_src_a1",
		AccountID:      a1.ID,
		APIKeyID:       keyID,
		UpstreamStatus: ClipUpstreamComplete,
		MediaStatus:    ClipMediaReady,
		Title:          "Source Track",
	})
	_ = clipRepo.UpsertSubmitted(ctx, &AceClip{
		ClipID:         "so_src_a2",
		AccountID:      a2.ID,
		APIKeyID:       keyID,
		UpstreamStatus: ClipUpstreamComplete,
		MediaStatus:    ClipMediaReady,
		Title:          "Other Account Track",
	})

	pipeline := NewAceClipPipelineUsecase(clipRepo, taskRepo, nil, store, accUC, nil, cli)
	pipeline.UseUploads(uploadRepo)
	gw := NewAceGatewayUsecase(nil, nil, accRepo, accUC, nil, taskRepo, clipRepo, nil, pipeline, cli, store)
	gw.UseUploads(uploadRepo)

	// Verify resolveAffinityInputs enforces single-account affinity and rejects cross-account mashups.
	refs, _, _, ownerID, readsReq, err := gw.resolveAffinityInputs(ctx, keyID, []AceReferenceInput{{AudioID: "so_src_a1"}}, nil, "")
	if err != nil || ownerID == nil || *ownerID != a1.ID || !readsReq || len(refs) != 1 || refs[0].LibID != "so_src_a1" {
		t.Fatalf("resolveAffinityInputs single failed: owner=%v reads=%v refs=%+v err=%v", ownerID, readsReq, refs, err)
	}
	if _, _, _, _, _, err := gw.resolveAffinityInputs(ctx, keyID, []AceReferenceInput{
		{AudioID: "so_src_a1"},
		{AudioID: "so_src_a2"},
	}, nil, ""); err == nil {
		t.Fatalf("expected cross-account mashup to be rejected")
	}

	// Submit cover via SubmitClip with Owner Account Affinity: must hit a1 and auto-upgrade acemusic-v1 -> acemusic-v1.1.
	tid := uuid.New()
	_ = taskRepo.Create(ctx, &AceTask{ID: tid, RequestID: "req-cover", APIKeyID: keyID, Operation: "cover", Status: ClipUpstreamSubmitted})
	if err := gw.SubmitClip(ctx, AceSubmitClipPayload{
		TaskID:    tid,
		RequestID: "req-cover",
		APIKeyID:  keyID,
		AccountID: &a1.ID,
		Operation: "cover",
		Input: AceCreateAudioInput{
			Mode:       "cover",
			Style:      "synthwave",
			Model:      "acemusic-v1",
			References: refs,
		},
	}); err != nil {
		t.Fatalf("SubmitClip cover: %v", err)
	}
	if lastToken != "jwt-for-rt-owner" {
		t.Fatalf("cover routed to token=%q, want owner jwt-for-rt-owner", lastToken)
	}
	if lastInput.Model != "acemusic-v1.1" {
		t.Fatalf("cover model = %q, want auto-upgraded acemusic-v1.1", lastInput.Model)
	}

	// Verify 402 plan_required does NOT set cooldown or mark account error!
	planErr := &AceUpstreamError{StatusCode: 402, Code: "plan_required", Message: "paid plan required"}
	gw.cooldownForError(ctx, a1.ID, planErr)
	if accRepo.accounts[a1.ID].CooldownUntil != nil || accRepo.accounts[a1.ID].Status != AceAccountStatusActive {
		t.Fatalf("plan_required must not cool down or disable account: status=%s cooldown=%v", accRepo.accounts[a1.ID].Status, accRepo.accounts[a1.ID].CooldownUntil)
	}
	clientErr := mapAceUpstreamToClientError(planErr)
	if ke := kerrors.FromError(clientErr); ke.Code != 402 || ke.Reason != "PLAN_REQUIRED" {
		t.Fatalf("expected 402 PLAN_REQUIRED, got %+v", ke)
	}
}

func TestAcePipelineStemsTranscribeAndMIDIExport(t *testing.T) {
	accRepo := newFakeAceAccountRepo()
	stateRepo := newFakeAceStateRepo()
	taskRepo := &fakeAceTaskRepo{}
	clipRepo := &fakeAceClipRepo{}
	store := &fakeAceMemStore{}

	dur := 123.5
	cli := &fakeAceClient{
		getSongFn: func(tok, clipID string) (*AceUpstreamSong, error) {
			return &AceUpstreamSong{
				TaskID:      clipID,
				Status:      "succeeded",
				ScoreStatus: "done",
				HasScore:    true,
				ABC:         "X:1\nK:C\nCDEF|",
				Stems: map[string]AceUpstreamStemGroup{
					"0": {
						Status: "done",
						Tracks: []AceUpstreamStemTrack{
							{ID: "st_vox", Type: "vocal", LocalAudio: "/data/st_vox.mp3", Duration: &dur},
							{ID: "st_ins", Type: "instrumental", LocalAudio: "/data/st_ins.mp3", Duration: &dur},
						},
					},
				},
			}, nil
		},
	}

	accUC, err := NewAceAccountUsecase(accRepo, stateRepo, cli, nil, &conf.Auth{SecretKey: "test-secret-key-at-least-32-chars!"})
	if err != nil {
		t.Fatalf("NewAceAccountUsecase: %v", err)
	}
	ctx := adminCtx()
	acc, _ := accUC.Import(ctx, AceAccountImportInput{Credentials: AceCredentialsInput{RefreshToken: "rt-paid"}})
	pipeline := NewAceClipPipelineUsecase(clipRepo, taskRepo, nil, store, accUC, nil, cli)

	// 1. PollStems ingests stem MP3s into ObjectStore and records AceTaskResult.Stems.
	stemsTaskID := uuid.New()
	_ = taskRepo.Create(ctx, &AceTask{ID: stemsTaskID, RequestID: "r-stems", APIKeyID: uuid.New(), Operation: "stems", Status: ClipUpstreamQueued})
	if err := pipeline.PollStems(ctx, AcePollStemsPayload{TaskID: stemsTaskID, ClipID: "so_1", AccountID: acc.ID, Mode: "0", Attempt: 1}); err != nil {
		t.Fatalf("PollStems: %v", err)
	}
	stTask := taskRepo.tasks[stemsTaskID]
	if stTask.Status != ClipUpstreamComplete || stTask.Result == nil || stTask.Result.Stems == nil || len(stTask.Result.Stems.Tracks) != 2 {
		t.Fatalf("unexpected stems task result: %+v", stTask)
	}
	if _, ok := store.objects["ace/stems/so_1/0/st_vox.mp3"]; !ok {
		t.Fatalf("expected vocal stem stored in ObjectStore")
	}

	// 2. PollTranscribe fetches ABC + melody metadata and settles AceTaskResult.Score.
	trTaskID := uuid.New()
	_ = taskRepo.Create(ctx, &AceTask{ID: trTaskID, RequestID: "r-tr", APIKeyID: uuid.New(), Operation: "transcribe", Status: ClipUpstreamQueued})
	if err := pipeline.PollTranscribe(ctx, AcePollTranscribePayload{TaskID: trTaskID, ClipID: "so_1", AccountID: acc.ID, Attempt: 1}); err != nil {
		t.Fatalf("PollTranscribe: %v", err)
	}
	trTask := taskRepo.tasks[trTaskID]
	if trTask.Status != ClipUpstreamComplete || trTask.Result == nil || trTask.Result.Score == nil || trTask.Result.Score.ABC == "" {
		t.Fatalf("unexpected transcribe task result: %+v", trTask)
	}

	// 3. ExportMIDI (midi & musicxml) stores files in ObjectStore and settles AceTaskResult.MIDI.
	midiTaskID := uuid.New()
	_ = taskRepo.Create(ctx, &AceTask{ID: midiTaskID, RequestID: "r-midi", APIKeyID: uuid.New(), Operation: "midi", Status: ClipUpstreamQueued})
	if err := pipeline.ExportMIDI(ctx, AceExportMIDIPayload{TaskID: midiTaskID, ClipID: "so_1", AccountID: acc.ID, Format: "midi", Attempt: 1}); err != nil {
		t.Fatalf("ExportMIDI midi: %v", err)
	}
	if _, ok := store.objects["ace/midi/so_1.mid"]; !ok {
		t.Fatalf("expected midi file in ObjectStore")
	}

	xmlTaskID := uuid.New()
	_ = taskRepo.Create(ctx, &AceTask{ID: xmlTaskID, RequestID: "r-xml", APIKeyID: uuid.New(), Operation: "musicxml", Status: ClipUpstreamQueued})
	if err := pipeline.ExportMIDI(ctx, AceExportMIDIPayload{TaskID: xmlTaskID, ClipID: "so_1", AccountID: acc.ID, Format: "musicxml", Attempt: 1}); err != nil {
		t.Fatalf("ExportMIDI musicxml: %v", err)
	}
	if _, ok := store.objects["ace/midi/so_1.musicxml"]; !ok {
		t.Fatalf("expected musicxml file in ObjectStore")
	}
}
