package biz

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
)

type spyBillingTokenProvider struct {
	*fakeTokenProvider
	mu            sync.Mutex
	refreshCalls  []uuid.UUID
	refreshCh     chan uuid.UUID
	refreshResult map[uuid.UUID]*SunoAccount
}

func newSpyBillingTokenProvider(base *fakeTokenProvider) *spyBillingTokenProvider {
	return &spyBillingTokenProvider{
		fakeTokenProvider: base,
		refreshCh:             make(chan uuid.UUID, 16),
		refreshResult:         map[uuid.UUID]*SunoAccount{},
	}
}

func (s *spyBillingTokenProvider) RefreshAccountBilling(_ context.Context, id uuid.UUID) (*SunoAccount, error) {
	s.mu.Lock()
	s.refreshCalls = append(s.refreshCalls, id)
	res := s.refreshResult[id]
	s.mu.Unlock()
	select {
	case s.refreshCh <- id:
	default:
	}
	return res, nil
}

func (s *spyBillingTokenProvider) callCount(id uuid.UUID) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, cid := range s.refreshCalls {
		if cid == id {
			n++
		}
	}
	return n
}

func TestGroupAllowedTiersAndDowngradeAutoEviction(t *testing.T) {
	ctx := context.Background()
	f := newGatewayFixture()

	paidGroup := &SunoGroup{
		ID:           uuid.New(),
		Name:         "PaidOnly",
		Dispatch:     SunoGroupDispatchPriority,
		AllowedTiers: []string{SunoTierPro, SunoTierPremier},
	}
	anyPaidGroup := &SunoGroup{
		ID:           uuid.New(),
		Name:         "AnyPaid",
		Dispatch:     SunoGroupDispatchPriority,
		AllowedTiers: []string{SunoTierPaid},
	}
	groups := &memSunoGroupRepo{groups: map[uuid.UUID]*SunoGroup{
		paidGroup.ID:    paidGroup,
		anyPaidGroup.ID: anyPaidGroup,
	}}
	f.uc.UseGroups(groups)

	proAcc := f.addAccount(t, "pro", 1, "t1")
	proAcc.GroupID = &paidGroup.ID
	proAcc.Tier = SunoTierPro
	f.accRepo.accounts[proAcc.ID] = proAcc

	freeAcc := f.addAccount(t, "free", 0, "t2")
	freeAcc.GroupID = &paidGroup.ID
	freeAcc.Tier = SunoTierFree
	f.accRepo.accounts[freeAcc.ID] = freeAcc

	platAcc := f.addAccount(t, "plat", 2, "t3")
	platAcc.GroupID = &paidGroup.ID
	platAcc.Tier = SunoTierPlatinum
	f.accRepo.accounts[platAcc.ID] = platAcc

	route := SunoGatewayRoute{Operation: "generate", Capability: SunoCapAudio}
	all, _ := f.accRepo.List(ctx)

	// PaidOnly allows only pro/premier, skipping free (even higher priority) and platinum.
	got := f.uc.selectCandidates(ctx, all, &paidGroup.ID, route, f.uc.now())
	if len(got) != 1 || got[0].ID != proAcc.ID {
		t.Fatalf("PaidOnly candidates = %v; want only [proAcc]", got)
	}

	// Simulate proAcc expiring and billing refresh updating its Tier to free.
	if _, err := f.accRepo.UpdateProfile(ctx, proAcc.ID, SunoTierFree, "plan-free"); err != nil {
		t.Fatalf("UpdateProfile: %v", err)
	}
	all, _ = f.accRepo.List(ctx)
	gotAfterDowngrade := f.uc.selectCandidates(ctx, all, &paidGroup.ID, route, f.uc.now())
	if len(gotAfterDowngrade) != 0 {
		t.Fatalf("PaidOnly candidates after downgrade to free = %v; want empty", gotAfterDowngrade)
	}

	// AnyPaid ("paid") admits pro/premier/platinum/paid, but excludes free.
	platAcc.GroupID = &anyPaidGroup.ID
	f.accRepo.accounts[platAcc.ID] = platAcc
	freeAcc.GroupID = &anyPaidGroup.ID
	f.accRepo.accounts[freeAcc.ID] = freeAcc
	all, _ = f.accRepo.List(ctx)
	gotAnyPaid := f.uc.selectCandidates(ctx, all, &anyPaidGroup.ID, route, f.uc.now())
	if len(gotAnyPaid) != 1 || gotAnyPaid[0].ID != platAcc.ID {
		t.Fatalf("AnyPaid candidates = %v; want only [platAcc]", gotAnyPaid)
	}
}

func TestSunoGroupValidationAllowedTiers(t *testing.T) {
	repo := &fakeSunoGroupRepo{}
	uc := NewSunoGroupUsecase(repo)
	ctx := superCtx()

	g, err := uc.Create(ctx, SunoGroupInput{
		Name:         "ProGroup",
		AllowedTiers: []string{" Pro ", "premier", "pro", ""},
	})
	if err != nil {
		t.Fatalf("Create valid allowed_tiers: %v", err)
	}
	if !slices.Equal(repo.lastInput.AllowedTiers, []string{SunoTierPro, SunoTierPremier}) {
		t.Fatalf("sanitized AllowedTiers = %v; want [pro premier]", repo.lastInput.AllowedTiers)
	}
	_ = g

	if _, err := uc.Create(ctx, SunoGroupInput{
		Name:         "BadTier",
		AllowedTiers: []string{"enterprise"},
	}); err == nil {
		t.Fatal("expected invalid tier in AllowedTiers to fail")
	}
}

func TestManualAccountTierUpdateAndBillingCalibration(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	oauth := &fakeSunoOAuthClient{
		billingFn: func(_ context.Context, _ ProxyChain, _ string, _ uuid.UUID) (*SunoOAuthBilling, error) {
			return &SunoOAuthBilling{
				Tier:    SunoTierFree,
				Billing: SunoAccountBilling{PlanID: "plan-free", Credits: 50, FetchedAt: now},
			}, nil
		},
	}
	uc, repo, state := newTestSunoAccountUsecaseWithOAuth(t, oauth)
	uc.now = func() time.Time { return now }
	ctx := superCtx()

	acc, err := uc.ImportAccount(ctx, SunoAccountImportInput{
		Credentials: SunoCredentialsInput{AuthType: SunoAuthTypeOAuth, OAuthRefreshToken: "rt-manual-tier"},
	})
	if err != nil {
		t.Fatalf("ImportAccount: %v", err)
	}
	if acc.Tier != SunoTierFree {
		t.Fatalf("initial tier = %q; want free", acc.Tier)
	}
	_ = state.MarkOperationUnsupported(ctx, acc.ID, "stems")

	// Reject invalid manual tier.
	if _, err := uc.UpdateAccount(ctx, acc.ID, SunoAccountUpdateInput{
		Name:   acc.Name,
		Weight: 1,
		Tier:   "invalid-tier",
	}); err == nil {
		t.Fatal("expected invalid manual tier to be rejected")
	}

	// Manually override tier to premier -> persisted immediately, clears unsupported ops & updates billing cache.
	updated, err := uc.UpdateAccount(ctx, acc.ID, SunoAccountUpdateInput{
		Name:   acc.Name,
		Weight: 1,
		Tier:   " Premier ",
	})
	if err != nil {
		t.Fatalf("UpdateAccount(tier=premier): %v", err)
	}
	if updated.Tier != SunoTierPremier {
		t.Fatalf("updated tier = %q; want premier", updated.Tier)
	}
	if ops, _ := state.UnsupportedOperations(ctx, acc.ID); len(ops) != 0 {
		t.Fatalf("unsupported ops after tier change = %v; want empty", ops)
	}
	if cached, _ := state.GetBillingCache(ctx, acc.ID); cached == nil || cached.Tier != SunoTierPremier {
		t.Fatalf("cached billing tier = %+v; want premier", cached)
	}

	// Subsequent RefreshBilling calibrates back to upstream billing's latest tier (free).
	refreshed, err := uc.RefreshBilling(ctx, acc.ID)
	if err != nil {
		t.Fatalf("RefreshBilling: %v", err)
	}
	if refreshed.Tier != SunoTierFree {
		t.Fatalf("tier after RefreshBilling = %q; want free", refreshed.Tier)
	}
	if stored, _ := repo.Get(ctx, acc.ID); stored.Tier != SunoTierFree {
		t.Fatalf("stored tier after RefreshBilling = %q; want free", stored.Tier)
	}
}

func TestRequiresPaidPlanPreFilterAndOwnerState(t *testing.T) {
	ctx := context.Background()
	f := newGatewayFixture()
	f.driver.caps[SunoCapVoiceGenerate] = true

	freeAcc := f.addAccount(t, "free-acc", 0, "tok-free")
	freeAcc.Tier = SunoTierFree
	f.accRepo.accounts[freeAcc.ID] = freeAcc

	emptyTierAcc := f.addAccount(t, "empty-tier-acc", 0, "tok-empty")
	emptyTierAcc.Tier = ""
	f.accRepo.accounts[emptyTierAcc.ID] = emptyTierAcc

	proAcc := f.addAccount(t, "pro-acc", 5, "tok-pro")
	proAcc.Tier = SunoTierPro
	f.accRepo.accounts[proAcc.ID] = proAcc

	all, _ := f.accRepo.List(ctx)

	paidRoutes := []SunoGatewayRoute{
		{Operation: "stems", Capability: SunoCapAudio, RequiresPaidPlan: true},
		{Operation: "midi", Capability: SunoCapAudio, RequiresPaidPlan: true},
		{Operation: "infill", Capability: SunoCapAudio, RequiresPaidPlan: true},
		{Operation: "generate", Capability: SunoCapAudio, MaxMode: true},
		{Operation: "generate", Capability: SunoCapAudio, HasDuration: true},
		{Operation: "generate", Capability: SunoCapVoiceGenerate, AffinityType: SunoResourceVoice},
	}
	for _, r := range paidRoutes {
		got := f.uc.selectCandidates(ctx, all, nil, r, f.uc.now())
		if len(got) != 1 || got[0].ID != proAcc.ID {
			t.Fatalf("route %+v selected %v; want only [proAcc]", r.Operation, got)
		}
		if usable, perm := f.uc.ownerState(ctx, freeAcc, nil, r); usable || perm == "" {
			t.Fatalf("ownerState(freeAcc, %s) = (%v, %q); want (false, non-empty)", r.Operation, usable, perm)
		}
	}

	// ownerState also respects UnsupportedOperations.
	_ = f.stateRepo.MarkOperationUnsupported(ctx, proAcc.ID, "stems")
	if usable, perm := f.uc.ownerState(ctx, proAcc, nil, SunoGatewayRoute{Operation: "stems", Capability: SunoCapAudio, RequiresPaidPlan: true}); usable || perm != "" {
		t.Fatalf("ownerState(proAcc with blocked stems) = (%v, %q); want (false, \"\")", usable, perm)
	}
}

func TestPlan403TriggersThrottledAsyncBillingHealAndBlocksMultiModifiers(t *testing.T) {
	ctx := context.Background()
	f := newGatewayFixture()
	spyTokens := newSpyBillingTokenProvider(f.tokens)
	f.uc.tokens = spyTokens
	rawKey, _ := f.addKey(t, "k1")

	acc1 := f.addAccount(t, "expired-pro", 0, "tok1")
	acc1.Tier = SunoTierPro
	f.accRepo.accounts[acc1.ID] = acc1

	acc2 := f.addAccount(t, "healthy-pro", 1, "tok2")
	acc2.Tier = SunoTierPro
	f.accRepo.accounts[acc2.ID] = acc2

	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		if req.Account.ID == acc1.ID {
			return &SunoUpstreamResponse{
				StatusCode: http.StatusForbidden,
				Body:       []byte(`{"error":"This feature isn't available on your current plan.","code":"forbidden"}`),
			}, nil
		}
		return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(`{"id":"c1","status":"submitted"}`)}, nil
	}

	// Multi-modifier route (max_mode + custom_duration): PlanBlockKey must be non-empty,
	// both modifiers get blocked on acc1, and async billing heal fires once.
	route := &SunoGatewayRoute{
		Operation:        "generate",
		Capability:       SunoCapAudio,
		MaxMode:          true,
		HasDuration:      true,
		RequiresPaidPlan: true,
	}
	if route.PlanBlockKey() == "" {
		t.Fatal("PlanBlockKey() returned empty string for multi-modifier route")
	}
	resp := f.uc.Handle(ctx, SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		Body:        []byte(`{"description":"test","max_mode":true,"duration":60}`),
		BearerToken: rawKey,
		Route:       route,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("Handle status = %d body = %s; want 200", resp.StatusCode, resp.Body)
	}

	// Wait for async RefreshAccountBilling goroutine.
	select {
	case healedID := <-spyTokens.refreshCh:
		if healedID != acc1.ID {
			t.Fatalf("healed account = %s; want %s", healedID, acc1.ID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for async RefreshAccountBilling on 403 planLacksFeature")
	}

	ops, _ := f.stateRepo.UnsupportedOperations(ctx, acc1.ID)
	if !slices.Contains(ops, "max_mode") || !slices.Contains(ops, "custom_duration") {
		t.Fatalf("unsupported ops on acc1 = %v; want max_mode and custom_duration", ops)
	}

	// Triggering a second 403 on acc1 within the throttle window must NOT fire another refresh.
	f.uc.triggerPlanBillingHeal(ctx, acc1)
	time.Sleep(50 * time.Millisecond)
	if n := spyTokens.callCount(acc1.ID); n != 1 {
		t.Fatalf("RefreshAccountBilling call count = %d; want 1 (throttled)", n)
	}
}

func TestBillingAutoSyncsModelsOnlyWhenUnconfigured(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	freeModels := []SunoAccountModel{{Name: "v6-mini", MV: StudioModelV6Mini, IsDefault: true}}
	oauth := &fakeSunoOAuthClient{
		billingFn: func(_ context.Context, _ ProxyChain, _ string, _ uuid.UUID) (*SunoOAuthBilling, error) {
			return &SunoOAuthBilling{
				Tier:    SunoTierFree,
				Billing: SunoAccountBilling{PlanID: "plan-free", Credits: 50, FetchedAt: now},
				Models:  freeModels,
			}, nil
		},
	}
	uc, repo, _ := newTestSunoAccountUsecaseWithOAuth(t, oauth)
	uc.now = func() time.Time { return now }
	ctx := superCtx()

	// 1. ImportAccount without explicit Models auto-syncs b.Models.
	acc, err := uc.ImportAccount(ctx, SunoAccountImportInput{
		Credentials: SunoCredentialsInput{AuthType: SunoAuthTypeOAuth, OAuthRefreshToken: "rt-free-auto"},
	})
	if err != nil {
		t.Fatalf("ImportAccount: %v", err)
	}
	if len(acc.Models) != 1 || acc.Models[0].MV != StudioModelV6Mini {
		t.Fatalf("auto-synced models on import = %+v; want [v6-mini]", acc.Models)
	}
	// Free account with auto-synced models must NOT admit v6.
	if _, ok := ResolveAccountModel(acc, "v6", StudioModelV6); ok {
		t.Fatal("expected free account with auto-synced models to reject v6")
	}

	// 2. Existing account with empty Models auto-syncs on RefreshBilling.
	emptyAcc, err := repo.Create(ctx, &SunoAccount{
		Name:                 "legacy-empty-models",
		AuthType:             SunoAuthTypeOAuth,
		Status:               SunoAccountStatusActive,
		Tier:                 SunoTierFree,
		CredentialsEncrypted: acc.CredentialsEncrypted,
		Weight:               1,
	})
	if err != nil {
		t.Fatalf("Create legacy account: %v", err)
	}
	refreshed, err := uc.RefreshBilling(ctx, emptyAcc.ID)
	if err != nil {
		t.Fatalf("RefreshBilling: %v", err)
	}
	if len(refreshed.Models) != 1 || refreshed.Models[0].MV != StudioModelV6Mini {
		t.Fatalf("auto-synced models on refresh = %+v; want [v6-mini]", refreshed.Models)
	}
}

func TestStemsAndMIDIClipMigration(t *testing.T) {
	ctx := context.Background()

	newMigFixture := func(t *testing.T) (*gatewayFixture, string, *SunoAPIKey, *memSunoClipRepo, *memSunoTaskRepo, *memObjectStore, *memSunoClipQueue) {
		t.Helper()
		f := newGatewayFixture()
		rawKey, k := f.addKey(t, "k-mig")
		clipRepo := newMemSunoClipRepo()
		taskRepo := newMemSunoTaskRepo()
		store := newMemObjectStore()
		queue := &memSunoClipQueue{}
		f.uc.pipeline = NewSunoClipPipelineUsecase(clipRepo, taskRepo, queue, store, f.accRepo, f.tokens, nil, []SunoDriver{f.driver})
		f.uc.migrateCoverPollInterval = 5 * time.Millisecond
		f.uc.migrateCoverPollTimeout = 2 * time.Second
		return f, rawKey, k, clipRepo, taskRepo, store, queue
	}

	t.Run("deleted owner -> upload succeeds -> stems succeeds -> shadow_clip_id cached and reused", func(t *testing.T) {
		f, rawKey, k, clipRepo, _, store, _ := newMigFixture(t)
		f.uc.pipeline.queue = nil // sync mode for direct verification

		deletedOwnerID := uuid.New()
		paidAcc := f.addAccount(t, "paid-target", 1, "tok-paid")
		paidAcc.Tier = SunoTierPro
		f.accRepo.accounts[paidAcc.ID] = paidAcc

		sourceID := "clip-src-upload"
		audioKey := "clips/" + sourceID + "/audio.mp3"
		store.objects[audioKey] = []byte("ID3-fake-mp3-audio-bytes")
		_ = clipRepo.UpsertSubmitted(ctx, &SunoClip{
			ClipID:         sourceID,
			AccountID:      deletedOwnerID,
			APIKeyID:       k.ID,
			Title:          "Old Song",
			Style:          "indie rock",
			Lyrics:         "la la la",
			UpstreamStatus: ClipUpstreamComplete,
			MediaStatus:    ClipMediaReady,
			AudioObjectKey: audioKey,
		})
		_ = f.resRepo.UpsertMany(ctx, []SunoResource{{
			ResourceType: SunoResourceClip, ResourceID: sourceID, AccountID: deletedOwnerID, APIKeyID: k.ID,
		}})

		var uploadCalls, coverCalls, stemsCalls int
		var stemsPaths []string
		f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
			switch {
			case req.Path == "/v0/audio/uploads":
				uploadCalls++
				if req.UploadObjectKey != audioKey {
					t.Errorf("upload key = %q; want %q", req.UploadObjectKey, audioKey)
				}
				return &SunoUpstreamResponse{StatusCode: 200, Body: []byte(`{"id":"clip-uploaded-1","status":"complete"}`)}, nil
			case strings.HasSuffix(req.Path, "/covers"):
				coverCalls++
				return &SunoUpstreamResponse{StatusCode: 500, Body: []byte(`{"error":"should not cover"}`)}, nil
			case strings.HasSuffix(req.Path, "/stems"):
				stemsCalls++
				stemsPaths = append(stemsPaths, req.Path)
				return &SunoUpstreamResponse{
					StatusCode: 200,
					Body:       []byte(`{"source_audio_id":"clip-uploaded-1","mode":"two","stems":[{"name":"vocals","audio_id":"stem-v1","take":1}]}`),
				}, nil
			default:
				return &SunoUpstreamResponse{StatusCode: 404, Body: []byte(`{"error":"unexpected path"}`)}, nil
			}
		}

		stemsReq := SunoGatewayRequest{
			Method:      http.MethodPost,
			Path:        "/v0/audio/" + sourceID + "/stems",
			Body:        []byte(`{"mode":"two"}`),
			BearerToken: rawKey,
			Route: &SunoGatewayRoute{
				Operation:        "stems",
				Capability:       SunoCapAudio,
				AffinityMode:     AffinityRequired,
				AffinityType:     SunoResourceClip,
				AffinityID:       sourceID,
				EmitsType:        SunoResourceStemGroup,
				StemMode:         "two",
				RequiresPaidPlan: true,
			},
		}

		// First call: migrates via Upload (0 credits) and persists shadow_clip_id.
		resp1 := f.uc.Handle(ctx, stemsReq)
		if resp1.StatusCode != http.StatusOK {
			t.Fatalf("first stems status = %d body = %s; want 200", resp1.StatusCode, resp1.Body)
		}
		if uploadCalls != 1 || coverCalls != 0 || stemsCalls != 1 {
			t.Fatalf("first call counts upload=%d cover=%d stems=%d; want 1,0,1", uploadCalls, coverCalls, stemsCalls)
		}
		c, _ := clipRepo.GetByClipID(ctx, sourceID)
		if c.ShadowClipID != "clip-uploaded-1" {
			t.Fatalf("shadow_clip_id = %q; want clip-uploaded-1", c.ShadowClipID)
		}

		// Second call: hits shadow_clip_id cache directly with 0 uploads and 0 covers!
		resp2 := f.uc.Handle(ctx, stemsReq)
		if resp2.StatusCode != http.StatusOK {
			t.Fatalf("second stems status = %d body = %s; want 200", resp2.StatusCode, resp2.Body)
		}
		if uploadCalls != 1 || coverCalls != 0 || stemsCalls != 2 {
			t.Fatalf("second call counts upload=%d cover=%d stems=%d; want 1,0,2 (cached)", uploadCalls, coverCalls, stemsCalls)
		}
		if stemsPaths[1] != "/v0/audio/clip-uploaded-1/stems" {
			t.Fatalf("second stems path = %q; want /v0/audio/clip-uploaded-1/stems", stemsPaths[1])
		}
	})

	t.Run("free owner -> upload rejected (copyright duplicate) -> falls back to high-fidelity cover -> stems succeeds", func(t *testing.T) {
		f, rawKey, k, clipRepo, _, store, _ := newMigFixture(t)
		f.uc.pipeline.queue = nil

		freeOwner := f.addAccount(t, "free-owner", 0, "tok-free")
		freeOwner.Tier = SunoTierFree
		f.accRepo.accounts[freeOwner.ID] = freeOwner

		paidAcc := f.addAccount(t, "paid-target", 1, "tok-paid")
		paidAcc.Tier = SunoTierPremier
		f.accRepo.accounts[paidAcc.ID] = paidAcc

		sourceID := "clip-src-dup"
		audioKey := "clips/" + sourceID + "/audio.mp3"
		store.objects[audioKey] = []byte("ID3-copyrighted-audio")
		_ = clipRepo.UpsertSubmitted(ctx, &SunoClip{
			ClipID:         sourceID,
			AccountID:      freeOwner.ID,
			APIKeyID:       k.ID,
			Title:          "Duplicate Track",
			Style:          "synthwave",
			Lyrics:         "neon lights",
			UpstreamStatus: ClipUpstreamComplete,
			MediaStatus:    ClipMediaReady,
			AudioObjectKey: audioKey,
		})
		_ = f.resRepo.UpsertMany(ctx, []SunoResource{{
			ResourceType: SunoResourceClip, ResourceID: sourceID, AccountID: freeOwner.ID, APIKeyID: k.ID,
		}})

		var coverBody []byte
		var pollCount int
		f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
			switch {
			case req.Path == "/v0/audio/uploads":
				return &SunoUpstreamResponse{StatusCode: http.StatusUnprocessableEntity, Body: []byte(`{"error":"copyrighted audio match"}`)}, nil
			case req.Path == "/v0/audio/"+sourceID+"/covers":
				coverBody = append([]byte(nil), req.Body...)
				return &SunoUpstreamResponse{StatusCode: 200, Body: []byte(`{"clips":[{"id":"clip-cover-1","title":"Duplicate Track"}]}`)}, nil
			case req.Path == "/v0/audio/clip-cover-1":
				pollCount++
				if pollCount == 1 {
					return &SunoUpstreamResponse{StatusCode: 200, Body: []byte(`{"id":"clip-cover-1","status":"streaming"}`)}, nil
				}
				return &SunoUpstreamResponse{StatusCode: 200, Body: []byte(`{"id":"clip-cover-1","status":"complete"}`)}, nil
			case req.Path == "/v0/audio/clip-cover-1/stems":
				return &SunoUpstreamResponse{
					StatusCode: 200,
					Body:       []byte(`{"source_audio_id":"clip-cover-1","mode":"two","stems":[{"name":"vocals","audio_id":"stem-cov-1","take":1}]}`),
				}, nil
			default:
				return &SunoUpstreamResponse{StatusCode: 404, Body: []byte(`{"error":"unexpected: ` + req.Path + `"}`)}, nil
			}
		}

		resp := f.uc.Handle(ctx, SunoGatewayRequest{
			Method:      http.MethodPost,
			Path:        "/v0/audio/" + sourceID + "/stems",
			Body:        []byte(`{"mode":"two"}`),
			BearerToken: rawKey,
			Route: &SunoGatewayRoute{
				Operation:        "stems",
				Capability:       SunoCapAudio,
				AffinityMode:     AffinityRequired,
				AffinityType:     SunoResourceClip,
				AffinityID:       sourceID,
				EmitsType:        SunoResourceStemGroup,
				StemMode:         "two",
				RequiresPaidPlan: true,
			},
		})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("cover fallback stems status = %d body = %s; want 200", resp.StatusCode, resp.Body)
		}
		var parsedCover struct {
			Title    string `json:"title"`
			Style    string `json:"style"`
			Lyrics   string `json:"lyrics"`
			Controls struct {
				AudioInfluence float64 `json:"audio_influence"`
			} `json:"controls"`
		}
		if err := json.Unmarshal(coverBody, &parsedCover); err != nil {
			t.Fatalf("unmarshal cover body: %v", err)
		}
		if parsedCover.Title != "Duplicate Track" || parsedCover.Style != "synthwave" || parsedCover.Lyrics != "neon lights" || parsedCover.Controls.AudioInfluence < 0.9 {
			t.Fatalf("cover body = %+v; want metadata + high audio_influence", parsedCover)
		}
		c, _ := clipRepo.GetByClipID(ctx, sourceID)
		if c.ShadowClipID != "clip-cover-1" {
			t.Fatalf("shadow_clip_id = %q; want clip-cover-1", c.ShadowClipID)
		}
	})

	t.Run("upload succeeds but stems on uploaded clip rejected -> falls back to cover", func(t *testing.T) {
		f, rawKey, k, clipRepo, _, store, _ := newMigFixture(t)
		f.uc.pipeline.queue = nil

		disabledOwner := f.addAccount(t, "disabled-owner", 0, "tok-dis")
		disabledOwner.Status = SunoAccountStatusDisabled
		f.accRepo.accounts[disabledOwner.ID] = disabledOwner

		paidAcc := f.addAccount(t, "paid-target", 1, "tok-paid")
		paidAcc.Tier = SunoTierPro
		f.accRepo.accounts[paidAcc.ID] = paidAcc

		sourceID := "clip-src-rej"
		audioKey := "clips/" + sourceID + "/audio.mp3"
		store.objects[audioKey] = []byte("ID3-audio")
		_ = clipRepo.UpsertSubmitted(ctx, &SunoClip{
			ClipID:         sourceID,
			AccountID:      disabledOwner.ID,
			APIKeyID:       k.ID,
			Title:          "Uploaded Rejected",
			UpstreamStatus: ClipUpstreamComplete,
			MediaStatus:    ClipMediaReady,
			AudioObjectKey: audioKey,
		})
		_ = f.resRepo.UpsertMany(ctx, []SunoResource{{
			ResourceType: SunoResourceClip, ResourceID: sourceID, AccountID: disabledOwner.ID, APIKeyID: k.ID,
		}})

		var uploadStemsTried, coverStemsTried int
		f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
			switch req.Path {
			case "/v0/audio/uploads":
				return &SunoUpstreamResponse{StatusCode: 200, Body: []byte(`{"id":"clip-up-rej","status":"complete"}`)}, nil
			case "/v0/audio/clip-up-rej/stems":
				uploadStemsTried++
				return &SunoUpstreamResponse{StatusCode: http.StatusUnprocessableEntity, Body: []byte(`{"error":"stems not supported on uploaded clip"}`)}, nil
			case "/v0/audio/" + sourceID + "/covers":
				return &SunoUpstreamResponse{StatusCode: 200, Body: []byte(`{"clips":[{"id":"clip-cov-ok"}]}`)}, nil
			case "/v0/audio/clip-cov-ok":
				return &SunoUpstreamResponse{StatusCode: 200, Body: []byte(`{"id":"clip-cov-ok","status":"complete"}`)}, nil
			case "/v0/audio/clip-cov-ok/stems":
				coverStemsTried++
				return &SunoUpstreamResponse{
					StatusCode: 200,
					Body:       []byte(`{"source_audio_id":"clip-cov-ok","mode":"two","stems":[{"name":"vocals","audio_id":"stem-cov-ok","take":1}]}`),
				}, nil
			default:
				return &SunoUpstreamResponse{StatusCode: 404, Body: []byte(`{"error":"unexpected"}`)}, nil
			}
		}

		resp := f.uc.Handle(ctx, SunoGatewayRequest{
			Method:      http.MethodPost,
			Path:        "/v0/audio/" + sourceID + "/stems",
			Body:        []byte(`{"mode":"two"}`),
			BearerToken: rawKey,
			Route: &SunoGatewayRoute{
				Operation:        "stems",
				Capability:       SunoCapAudio,
				AffinityMode:     AffinityRequired,
				AffinityType:     SunoResourceClip,
				AffinityID:       sourceID,
				EmitsType:        SunoResourceStemGroup,
				StemMode:         "two",
				RequiresPaidPlan: true,
			},
		})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d body = %s; want 200", resp.StatusCode, resp.Body)
		}
		if uploadStemsTried != 1 || coverStemsTried != 1 {
			t.Fatalf("uploadStemsTried=%d coverStemsTried=%d; want 1,1", uploadStemsTried, coverStemsTried)
		}
		c, _ := clipRepo.GetByClipID(ctx, sourceID)
		if c.ShadowClipID != "clip-cov-ok" {
			t.Fatalf("shadow_clip_id = %q; want clip-cov-ok", c.ShadowClipID)
		}
	})

	t.Run("owner hits 403 planLacksFeature on MIDI -> transparent migration via upload succeeds", func(t *testing.T) {
		f, rawKey, k, clipRepo, taskRepo, store, queue := newMigFixture(t)

		var midiDriverCalls atomic.Int32
		midiDrv := &migFakeMIDIDriver{
			fakeSunoDriver: f.driver,
			transcribeFn: func(_ context.Context, req SunoUpstreamRequest, clipID string) (*SunoMIDITranscriptionResult, error) {
				midiDriverCalls.Add(1)
				if req.Account.Name == "stale-pro" {
					return nil, &SunoUpstreamError{
						StatusCode: http.StatusForbidden,
						Message:    "This feature isn't available on your current plan.",
					}
				}
				return &SunoMIDITranscriptionResult{
					Status:         "ok",
					ObjectKey:      "clips/" + clipID + "/midi.mid",
					NotesObjectKey: "clips/" + clipID + "/notes.json",
				}, nil
			},
		}
		f.uc.drivers[SunoAuthTypeOAuth] = midiDrv

		staleOwner := f.addAccount(t, "stale-pro", 0, "tok-stale")
		staleOwner.Tier = SunoTierPro
		f.accRepo.accounts[staleOwner.ID] = staleOwner

		paidAcc := f.addAccount(t, "healthy-pro", 1, "tok-paid")
		paidAcc.Tier = SunoTierPro
		f.accRepo.accounts[paidAcc.ID] = paidAcc

		sourceID := "clip-midi-403"
		audioKey := "clips/" + sourceID + "/audio.mp3"
		store.objects[audioKey] = []byte("ID3-midi-source")
		_ = clipRepo.UpsertSubmitted(ctx, &SunoClip{
			ClipID:         sourceID,
			AccountID:      staleOwner.ID,
			APIKeyID:       k.ID,
			Title:          "MIDI Song",
			UpstreamStatus: ClipUpstreamComplete,
			MediaStatus:    ClipMediaReady,
			AudioObjectKey: audioKey,
		})
		_ = f.resRepo.UpsertMany(ctx, []SunoResource{{
			ResourceType: SunoResourceClip, ResourceID: sourceID, AccountID: staleOwner.ID, APIKeyID: k.ID,
		}})

		f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
			if req.Path == "/v0/audio/uploads" {
				return &SunoUpstreamResponse{StatusCode: 200, Body: []byte(`{"id":"clip-midi-up","status":"complete"}`)}, nil
			}
			return &SunoUpstreamResponse{StatusCode: 404, Body: []byte(`{"error":"unexpected"}`)}, nil
		}

		resp := f.uc.Handle(ctx, SunoGatewayRequest{
			Method:      http.MethodPost,
			Path:        "/v0/audio/" + sourceID + "/midi",
			BearerToken: rawKey,
			Route: &SunoGatewayRoute{
				Operation:        "midi",
				Capability:       SunoCapAudio,
				AffinityMode:     AffinityRequired,
				AffinityType:     SunoResourceClip,
				AffinityID:       sourceID,
				TracksAsyncMIDI:  true,
				RequiresPaidPlan: true,
			},
		})
		if resp.StatusCode != http.StatusOK || len(queue.midis) != 1 {
			t.Fatalf("enqueue MIDI status=%d midis=%d body=%s", resp.StatusCode, len(queue.midis), resp.Body)
		}

		if err := f.uc.ProcessMIDI(ctx, queue.midis[0]); err != nil {
			t.Fatalf("ProcessMIDI: %v", err)
		}
		task, err := taskRepo.Get(ctx, queue.midis[0].TaskID)
		if err != nil || task.Status != ClipUpstreamComplete {
			t.Fatalf("MIDI task = %+v, err=%v; want complete", task, err)
		}
		if task.AccountID == nil || *task.AccountID != paidAcc.ID {
			t.Fatalf("MIDI task account = %v; want %s", task.AccountID, paidAcc.ID)
		}
		if c, _ := clipRepo.GetByClipID(ctx, sourceID); c.ShadowClipID != "clip-midi-up" {
			t.Fatalf("shadow_clip_id = %q; want clip-midi-up", c.ShadowClipID)
		}
	})
}

type migFakeMIDIDriver struct {
	*fakeSunoDriver
	transcribeFn func(ctx context.Context, req SunoUpstreamRequest, clipID string) (*SunoMIDITranscriptionResult, error)
}

func (d *migFakeMIDIDriver) TranscribeMIDI(ctx context.Context, req SunoUpstreamRequest, clipID string) (*SunoMIDITranscriptionResult, error) {
	return d.transcribeFn(ctx, req, clipID)
}

func TestIsUploadedClipRejectedPrecisionAndCachedShadowNoRedundantCover(t *testing.T) {
	// 1. Unit-level precision checks for isUploadedClipRejected.
	shouldReject := []*SunoFailoverError{
		{StatusCode: http.StatusUnprocessableEntity, Scope: ScopeRequest, Action: ActionStop, Message: "stems not supported on uploaded clip"},
		{StatusCode: http.StatusBadRequest, Scope: ScopeRequest, Action: ActionStop, Message: "cannot create stems for this source clip"},
		{StatusCode: http.StatusForbidden, Scope: ScopeRequest, Action: ActionStop, Message: "access denied for clip"},
		{StatusCode: http.StatusNotFound, Scope: ScopeRequest, Action: ActionStop, Message: "clip not found"},
	}
	for _, fe := range shouldReject {
		if !isUploadedClipRejected(fe, nil) {
			t.Fatalf("expected isUploadedClipRejected=true for %+v", fe)
		}
	}

	shouldNotReject := []*SunoFailoverError{
		{StatusCode: http.StatusBadRequest, Scope: ScopeRequest, Action: ActionStop, Message: "invalid mode"},
		{StatusCode: http.StatusUnprocessableEntity, Scope: ScopeRequest, Action: ActionStop, ErrType: UsageErrContentRejected, Message: "lyrics flagged by moderation"},
		{StatusCode: http.StatusUnprocessableEntity, Scope: ScopeRequest, Action: ActionStop, Message: "instrumental track contains no vocals"},
		{StatusCode: http.StatusUnprocessableEntity, Scope: ScopeRequest, Action: ActionStop, Message: "MIDI transcription failed"},
		{StatusCode: http.StatusForbidden, Scope: ScopeAccountCapability, Action: ActionFailover, Effect: EffectBlockOperation, Message: "This feature isn't available on your current plan."},
	}
	for _, fe := range shouldNotReject {
		if isUploadedClipRejected(fe, nil) {
			t.Fatalf("expected isUploadedClipRejected=false for %+v", fe)
		}
	}

	// 2. Business rejection on an already-cached shadow_clip_id must NOT trigger Upload or Cover.
	ctx := context.Background()
	f := newGatewayFixture()
	rawKey, k := f.addKey(t, "k-shadow-biz")
	clipRepo := newMemSunoClipRepo()
	taskRepo := newMemSunoTaskRepo()
	store := newMemObjectStore()
	f.uc.pipeline = NewSunoClipPipelineUsecase(clipRepo, taskRepo, nil, store, f.accRepo, f.tokens, nil, []SunoDriver{f.driver})

	paidAcc := f.addAccount(t, "paid-shadow", 1, "tok-paid")
	paidAcc.Tier = SunoTierPro
	f.accRepo.accounts[paidAcc.ID] = paidAcc

	sourceID := "clip-src-cached"
	shadowID := "clip-shadow-cov"
	store.objects["clips/"+sourceID+"/audio.mp3"] = []byte("ID3-audio")
	_ = clipRepo.UpsertSubmitted(ctx, &SunoClip{
		ClipID:         sourceID,
		AccountID:      uuid.New(), // deleted owner
		APIKeyID:       k.ID,
		UpstreamStatus: ClipUpstreamComplete,
		MediaStatus:    ClipMediaReady,
		AudioObjectKey: "clips/" + sourceID + "/audio.mp3",
		ShadowClipID:   shadowID,
	})
	_ = f.resRepo.UpsertMany(ctx, []SunoResource{
		{ResourceType: SunoResourceClip, ResourceID: sourceID, AccountID: uuid.New(), APIKeyID: k.ID},
		{ResourceType: SunoResourceClip, ResourceID: shadowID, AccountID: paidAcc.ID, APIKeyID: k.ID},
	})

	var uploadCalls, coverCalls int
	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		switch {
		case req.Path == "/v0/audio/uploads":
			uploadCalls++
		case strings.HasSuffix(req.Path, "/covers"):
			coverCalls++
		case req.Path == "/v0/audio/"+shadowID+"/stems":
			return &SunoUpstreamResponse{StatusCode: http.StatusUnprocessableEntity, Body: []byte(`{"error":"instrumental track contains no vocals"}`)}, nil
		}
		return &SunoUpstreamResponse{StatusCode: 500, Body: []byte(`{"error":"unexpected"}`)}, nil
	}

	resp := f.uc.Handle(ctx, SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio/" + sourceID + "/stems",
		Body:        []byte(`{"mode":"two"}`),
		BearerToken: rawKey,
		Route: &SunoGatewayRoute{
			Operation:        "stems",
			Capability:       SunoCapAudio,
			AffinityMode:     AffinityRequired,
			AffinityType:     SunoResourceClip,
			AffinityID:       sourceID,
			EmitsType:        SunoResourceStemGroup,
			StemMode:         "two",
			RequiresPaidPlan: true,
		},
	})
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d body = %s; want 422", resp.StatusCode, resp.Body)
	}
	if uploadCalls != 0 || coverCalls != 0 {
		t.Fatalf("business rejection on cached shadow triggered upload=%d cover=%d; want 0,0", uploadCalls, coverCalls)
	}
}

func TestCoverPollTimeoutNeverDoubleChargesAndEarlyPersistsShadow(t *testing.T) {
	ctx := context.Background()

	t.Run("cover poll timeout stops without failing over to second paid account", func(t *testing.T) {
		f := newGatewayFixture()
		_, k := f.addKey(t, "k-cov-to")
		clipRepo := newMemSunoClipRepo()
		taskRepo := newMemSunoTaskRepo()
		store := newMemObjectStore()
		f.uc.pipeline = NewSunoClipPipelineUsecase(clipRepo, taskRepo, nil, store, f.accRepo, f.tokens, nil, []SunoDriver{f.driver})
		f.uc.migrateCoverPollInterval = 5 * time.Millisecond
		f.uc.migrateCoverPollTimeout = 20 * time.Millisecond

		p1 := f.addAccount(t, "paid-1", 1, "t1")
		p1.Tier = SunoTierPro
		f.accRepo.accounts[p1.ID] = p1
		p2 := f.addAccount(t, "paid-2", 2, "t2")
		p2.Tier = SunoTierPro
		f.accRepo.accounts[p2.ID] = p2

		sourceID := "clip-src-cov-timeout"
		_ = clipRepo.UpsertSubmitted(ctx, &SunoClip{
			ClipID:         sourceID,
			AccountID:      uuid.New(),
			APIKeyID:       k.ID,
			UpstreamStatus: ClipUpstreamComplete,
			MediaStatus:    ClipMediaReady,
		})

		var coverSubmits atomic.Int32
		var sawInstrumentalFalse atomic.Bool
		f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
			switch req.Path {
			case "/v0/audio/" + sourceID + "/covers":
				coverSubmits.Add(1)
				var body map[string]any
				if json.Unmarshal(req.Body, &body) == nil {
					if v, ok := body["instrumental"].(bool); ok && !v {
						sawInstrumentalFalse.Store(true)
					}
				}
				return &SunoUpstreamResponse{StatusCode: 200, Body: []byte(`{"clips":[{"id":"clip-cov-hang"}]}`)}, nil
			case "/v0/audio/clip-cov-hang":
				return &SunoUpstreamResponse{StatusCode: 200, Body: []byte(`{"id":"clip-cov-hang","status":"streaming"}`)}, nil
			default:
				return &SunoUpstreamResponse{StatusCode: 404, Body: []byte(`{"error":"unexpected"}`)}, nil
			}
		}

		route := SunoGatewayRoute{
			Operation:        "stems",
			Capability:       SunoCapAudio,
			AffinityMode:     AffinityRequired,
			AffinityType:     SunoResourceClip,
			AffinityID:       sourceID,
			RequiresPaidPlan: true,
		}
		res := f.uc.executeMigratedRequest(ctx, k.ID, nil, route, SunoGatewayRequest{
			Method: http.MethodPost,
			Path:   "/v0/audio/" + sourceID + "/stems",
			Body:   []byte(`{"mode":"two"}`),
			Route:  &route,
		}, uuid.Nil, nil, nil)

		if res.Succeeded {
			t.Fatal("expected cover timeout to fail")
		}
		if coverSubmits.Load() != 1 {
			t.Fatalf("cover submits = %d; want 1 (must never double-charge second account)", coverSubmits.Load())
		}
		if !res.SawChargedFailure || !res.SawSubmitUnknown {
			t.Fatalf("SawChargedFailure=%v SawSubmitUnknown=%v; want true,true", res.SawChargedFailure, res.SawSubmitUnknown)
		}
		if !sawInstrumentalFalse.Load() {
			t.Fatal("expected cover request to explicitly set instrumental=false")
		}
	})

	t.Run("cover completion persists shadow_clip_id even if downstream exec fails", func(t *testing.T) {
		f := newGatewayFixture()
		_, k := f.addKey(t, "k-early-shadow")
		clipRepo := newMemSunoClipRepo()
		taskRepo := newMemSunoTaskRepo()
		store := newMemObjectStore()
		f.uc.pipeline = NewSunoClipPipelineUsecase(clipRepo, taskRepo, nil, store, f.accRepo, f.tokens, nil, []SunoDriver{f.driver})
		f.uc.migrateCoverPollInterval = 5 * time.Millisecond
		f.uc.migrateCoverPollTimeout = 2 * time.Second

		p1 := f.addAccount(t, "paid-1", 1, "t1")
		p1.Tier = SunoTierPro
		f.accRepo.accounts[p1.ID] = p1

		sourceID := "clip-src-early-persist"
		_ = clipRepo.UpsertSubmitted(ctx, &SunoClip{
			ClipID:         sourceID,
			AccountID:      uuid.New(),
			APIKeyID:       k.ID,
			UpstreamStatus: ClipUpstreamComplete,
			MediaStatus:    ClipMediaReady,
		})

		f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
			switch req.Path {
			case "/v0/audio/" + sourceID + "/covers":
				return &SunoUpstreamResponse{StatusCode: 200, Body: []byte(`{"clips":[{"id":"clip-cov-ready"}]}`)}, nil
			case "/v0/audio/clip-cov-ready":
				return &SunoUpstreamResponse{StatusCode: 200, Body: []byte(`{"id":"clip-cov-ready","status":"complete"}`)}, nil
			case "/v0/audio/clip-cov-ready/stems":
				return &SunoUpstreamResponse{StatusCode: http.StatusInternalServerError, Body: []byte(`{"error":"transient stems error"}`)}, nil
			default:
				return &SunoUpstreamResponse{StatusCode: 404, Body: []byte(`{"error":"unexpected"}`)}, nil
			}
		}

		route := SunoGatewayRoute{
			Operation:        "stems",
			Capability:       SunoCapAudio,
			AffinityMode:     AffinityRequired,
			AffinityType:     SunoResourceClip,
			AffinityID:       sourceID,
			RequiresPaidPlan: true,
		}
		_ = f.uc.executeMigratedRequest(ctx, k.ID, nil, route, SunoGatewayRequest{
			Method: http.MethodPost,
			Path:   "/v0/audio/" + sourceID + "/stems",
			Body:   []byte(`{"mode":"two"}`),
			Route:  &route,
		}, uuid.Nil, nil, nil)

		src, _ := clipRepo.GetByClipID(ctx, sourceID)
		if src.ShadowClipID != "clip-cov-ready" {
			t.Fatalf("shadow_clip_id = %q; want clip-cov-ready persisted immediately after cover completion", src.ShadowClipID)
		}
		cov, _ := clipRepo.GetByClipID(ctx, "clip-cov-ready")
		if cov == nil || cov.UpstreamStatus != ClipUpstreamComplete {
			t.Fatalf("migrated cover clip status = %+v; want complete", cov)
		}
	})
}

func TestConcurrentClipMigrationDeduplicates(t *testing.T) {
	ctx := context.Background()
	f := newGatewayFixture()
	_, k := f.addKey(t, "k-conc")
	clipRepo := newMemSunoClipRepo()
	taskRepo := newMemSunoTaskRepo()
	store := newMemObjectStore()
	f.uc.pipeline = NewSunoClipPipelineUsecase(clipRepo, taskRepo, nil, store, f.accRepo, f.tokens, nil, []SunoDriver{f.driver})

	p1 := f.addAccount(t, "paid-conc", 1, "t1")
	p1.Tier = SunoTierPro
	f.accRepo.accounts[p1.ID] = p1

	sourceID := "clip-src-concurrent"
	audioKey := "clips/" + sourceID + "/audio.mp3"
	store.objects[audioKey] = []byte("ID3-concurrent-audio")
	_ = clipRepo.UpsertSubmitted(ctx, &SunoClip{
		ClipID:         sourceID,
		AccountID:      uuid.New(),
		APIKeyID:       k.ID,
		UpstreamStatus: ClipUpstreamComplete,
		MediaStatus:    ClipMediaReady,
		AudioObjectKey: audioKey,
	})

	var uploadCalls atomic.Int32
	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		if req.Path == "/v0/audio/uploads" {
			uploadCalls.Add(1)
			time.Sleep(40 * time.Millisecond)
			return &SunoUpstreamResponse{StatusCode: 200, Body: []byte(`{"id":"clip-up-shared","status":"complete"}`)}, nil
		}
		return &SunoUpstreamResponse{StatusCode: 404, Body: []byte(`{"error":"unexpected"}`)}, nil
	}

	route := SunoGatewayRoute{
		Operation:        "stems",
		Capability:       SunoCapAudio,
		AffinityMode:     AffinityRequired,
		AffinityType:     SunoResourceClip,
		AffinityID:       sourceID,
		RequiresPaidPlan: true,
	}

	var wg sync.WaitGroup
	results := make([]*SunoClipMigrationTarget, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			target, _, _ := f.uc.RunWithClipMigration(ctx, sourceID, k.ID, nil, route, uuid.Nil,
				func(_ context.Context, _ *SunoAccount, _ string) (bool, bool, *SunoFailoverError, error) {
					return true, false, nil, nil
				})
			results[idx] = target
		}(i)
	}
	wg.Wait()

	if uploadCalls.Load() != 1 {
		t.Fatalf("concurrent upload calls = %d; want 1 (deduplicated)", uploadCalls.Load())
	}
	for i, r := range results {
		if r == nil || r.ClipID != "clip-up-shared" {
			t.Fatalf("caller %d result = %+v; want clip-up-shared", i, r)
		}
	}
	if !results[0].FromCache && !results[1].FromCache {
		t.Fatalf("expected one concurrent caller to hit cache after lock release; got %+v and %+v", results[0], results[1])
	}
}

func TestProcessMIDIRejectsCrossGroupOwnerWithoutMigration(t *testing.T) {
	ctx := context.Background()
	f := newGatewayFixture()
	_, k := f.addKey(t, "k-xgroup")
	clipRepo := newMemSunoClipRepo()
	taskRepo := newMemSunoTaskRepo()
	store := newMemObjectStore()
	queue := &memSunoClipQueue{}
	f.uc.pipeline = NewSunoClipPipelineUsecase(clipRepo, taskRepo, queue, store, f.accRepo, f.tokens, nil, []SunoDriver{f.driver})

	groupA := uuid.New()
	groupB := uuid.New()

	ownerMovedToB := f.addAccount(t, "owner-in-b", 1, "t1")
	ownerMovedToB.Tier = SunoTierPro
	ownerMovedToB.GroupID = &groupB
	f.accRepo.accounts[ownerMovedToB.ID] = ownerMovedToB

	paidInA := f.addAccount(t, "paid-in-a", 1, "t2")
	paidInA.Tier = SunoTierPro
	paidInA.GroupID = &groupA
	f.accRepo.accounts[paidInA.ID] = paidInA

	var migrated atomic.Bool
	f.driver.fn = func(_ context.Context, _ SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		migrated.Store(true)
		return &SunoUpstreamResponse{StatusCode: 200, Body: []byte(`{"id":"should-not-happen"}`)}, nil
	}

	taskID := uuid.New()
	_ = taskRepo.Create(ctx, &SunoTask{
		ID:        taskID,
		RequestID: "req-xgroup-midi",
		APIKeyID:  k.ID,
		AccountID: &ownerMovedToB.ID,
		Operation: "midi",
		Status:    ClipUpstreamSubmitted,
	})
	payload := SunoMIDIPayload{
		RequestID:  "req-xgroup-midi",
		TaskID:     taskID,
		ClipID:     "clip-in-b",
		AccountID:  ownerMovedToB.ID,
		GroupID:    &groupA,
		APIKeyID:   k.ID,
		StartedAt:  f.uc.now(),
		Attempt:    1,
		DeadlineAt: f.uc.now().Add(time.Minute),
	}

	if err := f.uc.ProcessMIDI(ctx, payload); err != nil {
		t.Fatalf("ProcessMIDI: %v", err)
	}
	if migrated.Load() {
		t.Fatal("ProcessMIDI must NOT migrate a clip whose owner belongs to another group")
	}
	task, _ := taskRepo.Get(ctx, taskID)
	if task.Status != ClipUpstreamError {
		t.Fatalf("task status = %q; want error", task.Status)
	}
}

var _ = bytes.NewReader
