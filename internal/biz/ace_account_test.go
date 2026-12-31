package biz

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/conf"
	"github.com/google/uuid"
)

type fakeAceAccountRepo struct {
	mu       sync.Mutex
	accounts map[uuid.UUID]*AceAccount
}

func newFakeAceAccountRepo() *fakeAceAccountRepo {
	return &fakeAceAccountRepo{accounts: make(map[uuid.UUID]*AceAccount)}
}

func (r *fakeAceAccountRepo) List(_ context.Context) ([]*AceAccount, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*AceAccount, 0, len(r.accounts))
	for _, a := range r.accounts {
		cp := *a
		out = append(out, &cp)
	}
	return out, nil
}

func (r *fakeAceAccountRepo) Get(_ context.Context, id uuid.UUID) (*AceAccount, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.accounts[id]
	if !ok {
		return nil, ErrAceAccountNotFound
	}
	cp := *a
	return &cp, nil
}

func (r *fakeAceAccountRepo) Create(_ context.Context, a *AceAccount) (*AceAccount, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := *a
	if cp.ID == uuid.Nil {
		cp.ID = uuid.New()
	}
	now := time.Now().UTC()
	cp.CreatedAt = now
	cp.UpdatedAt = now
	r.accounts[cp.ID] = &cp
	res := cp
	return &res, nil
}

func (r *fakeAceAccountRepo) Update(_ context.Context, id uuid.UUID, in AceAccountUpdateInput) (*AceAccount, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.accounts[id]
	if !ok {
		return nil, ErrAceAccountNotFound
	}
	a.Name = in.Name
	a.Note = in.Note
	a.Priority = in.Priority
	a.Weight = in.Weight
	a.Models = in.Models
	a.ModelMapping = in.ModelMapping
	cp := *a
	return &cp, nil
}

func (r *fakeAceAccountRepo) UpdateToken(_ context.Context, id uuid.UUID, upd AceAccountTokenUpdate) (*AceAccount, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.accounts[id]
	if !ok {
		return nil, ErrAceAccountNotFound
	}
	if upd.CredentialsEncrypted != "" {
		a.CredentialsEncrypted = upd.CredentialsEncrypted
	}
	if upd.TokenExpiresAt != nil {
		t := *upd.TokenExpiresAt
		a.TokenExpiresAt = &t
	}
	if upd.Status != nil {
		a.Status = *upd.Status
	}
	if upd.StatusMessage != nil {
		a.StatusMessage = *upd.StatusMessage
	}
	if upd.RefreshFailureCount != nil {
		a.RefreshFailureCount = *upd.RefreshFailureCount
	}
	cp := *a
	return &cp, nil
}

func (r *fakeAceAccountRepo) SetStatus(_ context.Context, ids []uuid.UUID, status, msg string) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, id := range ids {
		if a, ok := r.accounts[id]; ok {
			a.Status = status
			a.StatusMessage = msg
			n++
		}
	}
	return n, nil
}

func (r *fakeAceAccountRepo) SetCooldown(_ context.Context, id uuid.UUID, until *time.Time, reason string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if a, ok := r.accounts[id]; ok {
		a.CooldownUntil = until
		a.CooldownReason = reason
	}
	return nil
}

func (r *fakeAceAccountRepo) ClearCooldown(_ context.Context, ids []uuid.UUID) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, id := range ids {
		if a, ok := r.accounts[id]; ok {
			a.CooldownUntil = nil
			a.CooldownReason = ""
			n++
		}
	}
	return n, nil
}

func (r *fakeAceAccountRepo) Reorder(_ context.Context, ids []uuid.UUID) error { return nil }

func (r *fakeAceAccountRepo) RecordUsage(_ context.Context, id uuid.UUID, success bool, at time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if a, ok := r.accounts[id]; ok {
		a.LastUsedAt = &at
		if success {
			a.SuccessCount++
		} else {
			a.FailureCount++
		}
	}
	return nil
}

func (r *fakeAceAccountRepo) ResetCounters(_ context.Context, ids []uuid.UUID, rs, rf bool) (int, error) {
	return len(ids), nil
}

func (r *fakeAceAccountRepo) Delete(_ context.Context, ids []uuid.UUID) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, id := range ids {
		if _, ok := r.accounts[id]; ok {
			delete(r.accounts, id)
			n++
		}
	}
	return n, nil
}

type fakeAceStateRepo struct {
	mu     sync.Mutex
	tokens map[uuid.UUID]struct {
		jwt string
		exp time.Time
	}
	billing map[uuid.UUID]*AceAccountCachedBilling
	locks   map[uuid.UUID]string
}

func newFakeAceStateRepo() *fakeAceStateRepo {
	return &fakeAceStateRepo{
		tokens: make(map[uuid.UUID]struct {
			jwt string
			exp time.Time
		}),
		billing: make(map[uuid.UUID]*AceAccountCachedBilling),
		locks:   make(map[uuid.UUID]string),
	}
}

func (s *fakeAceStateRepo) GetAccessToken(_ context.Context, id uuid.UUID) (string, time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.tokens[id]
	return v.jwt, v.exp, nil
}

func (s *fakeAceStateRepo) SetAccessToken(_ context.Context, id uuid.UUID, jwt string, exp time.Time, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tokens[id] = struct {
		jwt string
		exp time.Time
	}{jwt: jwt, exp: exp}
	return nil
}

func (s *fakeAceStateRepo) DeleteAccessToken(_ context.Context, id uuid.UUID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.tokens, id)
	return nil
}

func (s *fakeAceStateRepo) GetBillingCache(_ context.Context, id uuid.UUID) (*AceAccountCachedBilling, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.billing[id], nil
}

func (s *fakeAceStateRepo) GetBillingCaches(_ context.Context, ids []uuid.UUID) (map[uuid.UUID]*AceAccountCachedBilling, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[uuid.UUID]*AceAccountCachedBilling)
	for _, id := range ids {
		if b, ok := s.billing[id]; ok {
			out[id] = b
		}
	}
	return out, nil
}

func (s *fakeAceStateRepo) SetBillingCache(_ context.Context, id uuid.UUID, b *AceAccountCachedBilling, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.billing[id] = b
	return nil
}

func (s *fakeAceStateRepo) DeleteBillingCache(_ context.Context, id uuid.UUID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.billing, id)
	return nil
}

func (s *fakeAceStateRepo) AcquireRefreshLock(_ context.Context, id uuid.UUID, token string, _ time.Duration) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.locks[id]; exists {
		return false, nil
	}
	s.locks[id] = token
	return true, nil
}

func (s *fakeAceStateRepo) ReleaseRefreshLock(_ context.Context, id uuid.UUID, token string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.locks[id] == token {
		delete(s.locks, id)
	}
	return nil
}

type fakeAceClient struct {
	mu            sync.Mutex
	seenRTs       []string
	refreshCalls  int
	refreshFn     func(rt string) (*AceSessionResult, error)
	createFn      func(tok string, in AceCreateAudioInput) ([]AceUpstreamSong, error)
	getSongFn     func(tok, clipID string) (*AceUpstreamSong, error)
	startStemsFn  func(tok, clipID, mode string) (map[string]AceUpstreamStemGroup, error)
	transcribeFn  func(tok, clipID string) (*AceUpstreamSong, error)
	getScoreFn    func(tok, clipID string) (string, error)
	getMelodyFn   func(tok, clipID string) (*AceMelodyResult, error)
	getMusicXMLFn func(tok, clipID string) ([]byte, error)
	downloadFn    func(tok, clipID, kind string, poll bool) (*AceDownloadFileResult, error)
	uploadAudioFn func(tok, filename, title string, data []byte) (*AceUploadResult, error)
	uploadSheetFn func(tok, filename string, data []byte) (*AceUploadResult, error)
	getContextFn  func(tok, contextID string) (*AceContextResult, error)
	lyricsFn      func(tok string, in AceLyricsInput) (*AceLyricsResult, error)
	styleTagsFn   func(tok, style string, row []string) (*AceStyleTagsResult, error)
}

func (c *fakeAceClient) RefreshSession(_ context.Context, _ ProxyChain, rt string) (*AceSessionResult, error) {
	c.mu.Lock()
	c.seenRTs = append(c.seenRTs, rt)
	c.refreshCalls++
	c.mu.Unlock()
	if c.refreshFn != nil {
		return c.refreshFn(rt)
	}
	return &AceSessionResult{
		AccessToken:  "jwt-for-" + rt,
		RefreshToken: rt + "-rotated",
		ExpiresAt:    time.Now().UTC().Add(2 * time.Hour),
		UserID:       "u1",
		Email:        "maker@example.com",
		Tier:         "creator",
		PlanID:       "Creator",
	}, nil
}

func (c *fakeAceClient) GetStatus(_ context.Context, _ ProxyChain, _ string) (*AceStatusResult, error) {
	return &AceStatusResult{
		UserID: "u1",
		Email:  "maker@example.com",
		Tier:   "creator",
		Billing: AceAccountBilling{
			Credits:  1000,
			SongCost: 4,
		},
		Models: []AceAccountModel{
			{ID: "acemusic-v1", Name: "ACE Music v1", IsDefault: true},
			{ID: "acemusic-v1.1", Name: "ACE Music v1.1 Preview", Reads: true},
			{ID: "ace-step-1.5-xl", Name: "ACE-Step v1.5 XL", Free: true},
		},
	}, nil
}

func (c *fakeAceClient) CreateAudio(_ context.Context, _ ProxyChain, tok string, in AceCreateAudioInput) ([]AceUpstreamSong, error) {
	if c.createFn != nil {
		return c.createFn(tok, in)
	}
	return []AceUpstreamSong{{TaskID: "so_test1", Status: "queued", Model: in.Model}}, nil
}

func (c *fakeAceClient) GetSong(_ context.Context, _ ProxyChain, tok, clipID string) (*AceUpstreamSong, error) {
	if c.getSongFn != nil {
		return c.getSongFn(tok, clipID)
	}
	return &AceUpstreamSong{TaskID: clipID, Status: "succeeded", HasScore: true, LocalAudio: "/data/" + clipID + ".mp3"}, nil
}

func (c *fakeAceClient) GetFileParts(_ context.Context, _ ProxyChain, _, _, _ string) (*AceFileParts, error) {
	return nil, &AceUpstreamError{StatusCode: 402, Code: "plan_required", Message: "paid plan required"}
}

func (c *fakeAceClient) FetchMedia(_ context.Context, _ ProxyChain, _, _ string) ([]byte, string, error) {
	return []byte("MP3"), "audio/mpeg", nil
}

func (c *fakeAceClient) UpsampleStyle(_ context.Context, _ ProxyChain, _, style, _, _ string) (string, error) {
	return style + ", richly produced", nil
}

func (c *fakeAceClient) UploadCheck(_ context.Context, _ ProxyChain, _ string, _, _ float64) error {
	return nil
}

func (c *fakeAceClient) UploadAudio(_ context.Context, _ ProxyChain, tok, filename, _, title string, data []byte) (*AceUploadResult, error) {
	if c.uploadAudioFn != nil {
		return c.uploadAudioFn(tok, filename, title, data)
	}
	return &AceUploadResult{ID: "raw_1", Ext: "mp3", TaskID: "tr_up1", LocalAudio: "/data/tr_up1.mp3"}, nil
}

func (c *fakeAceClient) UploadSheet(_ context.Context, _ ProxyChain, tok, filename string, data []byte) (*AceUploadResult, error) {
	if c.uploadSheetFn != nil {
		return c.uploadSheetFn(tok, filename, data)
	}
	return &AceUploadResult{ID: "ctx_sheet1"}, nil
}

func (c *fakeAceClient) UploadMedia(_ context.Context, _ ProxyChain, _, _, _ string, _ []byte) (*AceUploadResult, error) {
	return &AceUploadResult{ID: "med_1", URL: "/data/med_1.jpg"}, nil
}

func (c *fakeAceClient) UploadStepRefAudio(_ context.Context, _ ProxyChain, _, _, _ string, _ []byte) (*AceUploadResult, error) {
	return &AceUploadResult{URL: "https://r2.acemusic.ai/ref_1.mp3"}, nil
}

func (c *fakeAceClient) GetContext(_ context.Context, _ ProxyChain, tok, contextID string) (*AceContextResult, error) {
	if c.getContextFn != nil {
		return c.getContextFn(tok, contextID)
	}
	return &AceContextResult{ID: contextID, Status: "succeeded", Title: "Sheet", Lyrics: "La la", ABC: "X:1\nK:C\nCDEF|"}, nil
}

func (c *fakeAceClient) StartStems(_ context.Context, _ ProxyChain, tok, clipID, mode string) (map[string]AceUpstreamStemGroup, error) {
	if c.startStemsFn != nil {
		return c.startStemsFn(tok, clipID, mode)
	}
	return map[string]AceUpstreamStemGroup{mode: {Status: "running"}}, nil
}

func (c *fakeAceClient) StartTranscribe(_ context.Context, _ ProxyChain, tok, clipID string) (*AceUpstreamSong, error) {
	if c.transcribeFn != nil {
		return c.transcribeFn(tok, clipID)
	}
	return &AceUpstreamSong{TaskID: clipID, ScoreStatus: "pending"}, nil
}

func (c *fakeAceClient) GetScore(_ context.Context, _ ProxyChain, tok, clipID string) (string, error) {
	if c.getScoreFn != nil {
		return c.getScoreFn(tok, clipID)
	}
	return "X:1\nT:Test\nK:C\nCDEF|", nil
}

func (c *fakeAceClient) GetMelody(_ context.Context, _ ProxyChain, tok, clipID string) (*AceMelodyResult, error) {
	if c.getMelodyFn != nil {
		return c.getMelodyFn(tok, clipID)
	}
	bpm := 120.0
	sec := 30.0
	return &AceMelodyResult{BPM: &bpm, Seconds: &sec, ScoreJSON: `{"bpm":120}`}, nil
}

func (c *fakeAceClient) GetMusicXML(_ context.Context, _ ProxyChain, tok, clipID string) ([]byte, error) {
	if c.getMusicXMLFn != nil {
		return c.getMusicXMLFn(tok, clipID)
	}
	return []byte("<score-partwise/>"), nil
}

func (c *fakeAceClient) RequestSongDownload(_ context.Context, _ ProxyChain, tok, clipID, kind string, poll bool) (*AceDownloadFileResult, error) {
	if c.downloadFn != nil {
		return c.downloadFn(tok, clipID, kind, poll)
	}
	return &AceDownloadFileResult{Ready: true, URL: "/data/" + clipID + ".mid"}, nil
}

func (c *fakeAceClient) GenerateLyrics(_ context.Context, _ ProxyChain, tok string, in AceLyricsInput) (*AceLyricsResult, error) {
	if c.lyricsFn != nil {
		return c.lyricsFn(tok, in)
	}
	return &AceLyricsResult{Lyrics: "[Verse]\nHello world", Title: "Hello"}, nil
}

func (c *fakeAceClient) SuggestStyleTags(_ context.Context, _ ProxyChain, tok, style string, row []string) (*AceStyleTagsResult, error) {
	if c.styleTagsFn != nil {
		return c.styleTagsFn(tok, style, row)
	}
	return &AceStyleTagsResult{Tags: []string{"indie pop", "warm guitar"}, Starter: 2}, nil
}

func adminCtx() context.Context {
	return WithPrincipal(context.Background(), &Principal{
		User:   &User{ID: uuid.New(), Status: UserActive},
		Access: &Access{IsSuper: true},
	})
}

func TestAceAccountImportAndRotatePersistence(t *testing.T) {
	repo := newFakeAceAccountRepo()
	state := newFakeAceStateRepo()
	cli := &fakeAceClient{}
	uc, err := NewAceAccountUsecase(repo, state, cli, nil, &conf.Auth{SecretKey: "test-secret-key-at-least-32-chars!"})
	if err != nil {
		t.Fatalf("NewAceAccountUsecase: %v", err)
	}

	ctx := adminCtx()
	acc, err := uc.Import(ctx, AceAccountImportInput{
		Credentials: AceCredentialsInput{RefreshToken: "rt-1"},
	})
	if err != nil {
		t.Fatalf("Import: %v", err)
	}
	if acc.Name != "ace-maker@example.com" || acc.Tier != AceTierCreator {
		t.Fatalf("unexpected account: %+v", acc)
	}

	// Second AccessToken call should hit Redis cache without rotating again.
	tok, _, err := uc.AccessToken(ctx, acc.ID)
	if err != nil || tok != "jwt-for-rt-1" {
		t.Fatalf("AccessToken cache hit failed: tok=%q err=%v", tok, err)
	}
	if cli.refreshCalls != 1 {
		t.Fatalf("refreshCalls = %d, want 1", cli.refreshCalls)
	}

	// ForceRefresh must use the previously rotated RT ("rt-1-rotated") and persist "rt-1-rotated-rotated".
	tok2, _, err := uc.ForceRefreshAccessToken(ctx, acc.ID)
	if err != nil || tok2 != "jwt-for-rt-1-rotated" {
		t.Fatalf("ForceRefreshAccessToken failed: tok=%q err=%v", tok2, err)
	}
	if len(cli.seenRTs) != 2 || cli.seenRTs[1] != "rt-1-rotated" {
		t.Fatalf("seenRTs = %v, expected persisted rotation", cli.seenRTs)
	}
}

func TestResolveAceAccountModel(t *testing.T) {
	acc := &AceAccount{
		Models: []AceAccountModel{
			{ID: "acemusic-v1", Name: "ACE Music v1"},
		},
		ModelMapping: map[string]string{
			"fast": "ace-step-1.5-xl",
		},
	}
	if mv, ok := ResolveAceAccountModel(acc, "fast"); !ok || mv != "ace-step-1.5-xl" {
		t.Fatalf("mapping failed: mv=%q ok=%v", mv, ok)
	}
	if mv, ok := ResolveAceAccountModel(acc, ""); !ok || mv != "acemusic-v1" {
		t.Fatalf("default model failed: mv=%q ok=%v", mv, ok)
	}
	if _, ok := ResolveAceAccountModel(acc, "acemusic-v1.1"); ok {
		t.Fatalf("expected unlisted model to be rejected")
	}

	readsAcc := &AceAccount{
		Models: []AceAccountModel{
			{ID: "acemusic-v1", Name: "ACE Music v1", Reads: false},
			{ID: "acemusic-v1.1", Name: "ACE Music v1.1 Preview", Reads: true},
		},
	}
	if mv, ok := ResolveAceReadsModel(readsAcc, "acemusic-v1", true); !ok || mv != "acemusic-v1.1" {
		t.Fatalf("expected automatic upgrade to acemusic-v1.1 when readsRequired=true, got mv=%q ok=%v", mv, ok)
	}
	if mv, ok := ResolveAceReadsModel(readsAcc, "", true); !ok || mv != "acemusic-v1.1" {
		t.Fatalf("expected default reads model acemusic-v1.1, got mv=%q ok=%v", mv, ok)
	}
}
