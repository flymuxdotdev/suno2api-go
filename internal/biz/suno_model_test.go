package biz

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/uuid"
)

func TestStudioModelFor(t *testing.T) {
	for in, want := range map[string]string{
		"":                 StudioModelV6,
		"auto":             StudioModelV6,
		" V6 ":             StudioModelV6,
		"v6.1":             StudioModelV61,
		" V6.1 ":           StudioModelV61,
		"v6.1-wild":        StudioModelV61Wild,
		"v6-mini":          StudioModelV6Mini,
		"v6-wild":          StudioModelV6Wild,
		"chirp-hawk":       StudioModelV6,
		"chirp-junco":      StudioModelV61,
		"chirp-junco-wild": StudioModelV61Wild,
		"chirp-goose":      StudioModelV6Mini,
		"chirp-hawk-wild":  StudioModelV6Wild,
		"chirp-crow":       "chirp-crow",
		"v6.2":             "v6.2",
		"v7":               "v7",
		"no-such-one":      "no-such-one",
	} {
		if got := StudioModelFor(in); got != want {
			t.Errorf("StudioModelFor(%q) = %q, want %q", in, got, want)
		}
	}
	for mv, wantAlias := range map[string]string{
		StudioModelV61:     "v6.1",
		StudioModelV61Wild: "v6.1-wild",
		StudioModelV6:      "v6",
		StudioModelV6Mini:  "v6-mini",
		StudioModelV6Wild:  "v6-wild",
	} {
		if got := v0AliasForStudioModel(mv); got != wantAlias {
			t.Errorf("v0AliasForStudioModel(%q) = %q, want %q", mv, got, wantAlias)
		}
	}
}

// freeModels is what a free plan's persisted model list contains (2026-11-27).
func freeModels() []SunoAccountModel {
	return []SunoAccountModel{{Name: "v6-mini", MV: StudioModelV6Mini, IsDefault: true}}
}

func modelAudio(rawKey, model string) SunoGatewayRequest {
	req := syncAudio(rawKey)
	req.Route.Model = model
	req.Route.RequiredModel = StudioModelFor(model)
	return req
}

func TestSunoGatewaySchedulesOnlyAccountsWithTheModel(t *testing.T) {
	f := newGatewayFixture()
	rawKey, _ := f.addKey(t, "k1")
	free := f.addAccount(t, "free", 1, "tok1")
	paid := f.addAccount(t, "paid", 2, "tok2")
	cold := f.addAccount(t, "cold", 3, "tok3")
	ctx := context.Background()
	if _, err := f.accRepo.Update(ctx, free.ID, SunoAccountUpdateInput{Name: free.Name, Priority: free.Priority, Weight: free.Weight, Models: freeModels()}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.accRepo.Update(ctx, paid.ID, SunoAccountUpdateInput{Name: paid.Name, Priority: paid.Priority, Weight: paid.Weight, Models: []SunoAccountModel{
		{Name: "v6", MV: StudioModelV6}, {Name: "v6-wild", MV: StudioModelV6Wild}, {Name: "v6-mini", MV: StudioModelV6Mini},
	}}); err != nil {
		t.Fatal(err)
	}
	var tried []uuid.UUID
	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		tried = append(tried, req.Account.ID)
		return &SunoUpstreamResponse{StatusCode: http.StatusBadGateway, Body: []byte(`{"error":"down","code":"upstream_error"}`)}, nil
	}

	cases := []struct {
		model string
		want  []uuid.UUID
	}{
		// No model is v6: the free account is left out, the account whose
		// billing was never read is not held to lack it.
		{"", []uuid.UUID{paid.ID, cold.ID}},
		{"v6", []uuid.UUID{paid.ID, cold.ID}},
		{"v6-wild", []uuid.UUID{paid.ID, cold.ID}},
		{"v6-mini", []uuid.UUID{free.ID, paid.ID, cold.ID}},
	}
	for _, tc := range cases {
		tried = nil
		for _, a := range []*SunoAccount{free, paid, cold} {
			_ = f.accRepo.ClearCooldown(ctx, a.ID)
		}
		f.uc.Handle(ctx, modelAudio(rawKey, tc.model))
		if !sameIDs(tried, tc.want) {
			t.Errorf("model %q tried %v, want %v", tc.model, tried, tc.want)
		}
	}
}

func sameIDs(got, want []uuid.UUID) bool {
	if len(got) != len(want) {
		return false
	}
	seen := map[uuid.UUID]bool{}
	for _, id := range got {
		seen[id] = true
	}
	for _, id := range want {
		if !seen[id] {
			return false
		}
	}
	return true
}

// A route that makes nothing with a model (a read, an upload) is never held
// to one, so a free account still serves it.
func TestSunoGatewayModelIsOnlyAskedOfGenerations(t *testing.T) {
	f := newGatewayFixture()
	rawKey, _ := f.addKey(t, "k1")
	free := f.addAccount(t, "free", 1, "tok1")
	if _, err := f.accRepo.Update(context.Background(), free.ID, SunoAccountUpdateInput{Name: free.Name, Priority: free.Priority, Weight: free.Weight, Models: freeModels()}); err != nil {
		t.Fatal(err)
	}
	var tried []uuid.UUID
	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		tried = append(tried, req.Account.ID)
		return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(okClip)}, nil
	}
	f.uc.Handle(context.Background(), syncAudio(rawKey))
	if len(tried) != 1 || tried[0] != free.ID {
		t.Fatalf("tried %v; a route with no RequiredModel should reach the free account", tried)
	}
}

// Samples the driver could not sort are no fault of the account: the next
// one is tried and the first is not cooled down.
func TestSunoGatewayUnresolvedSamplesFailOverWithoutPenalty(t *testing.T) {
	f := newGatewayFixture()
	rawKey, _ := f.addKey(t, "k1")
	acc1 := f.addAccount(t, "acc1", 1, "tok1")
	acc2 := f.addAccount(t, "acc2", 2, "tok2")
	var tried []uuid.UUID
	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		tried = append(tried, req.Account.ID)
		if req.Account.ID == acc1.ID {
			return &SunoUpstreamResponse{StatusCode: http.StatusBadGateway,
				Body: []byte(`{"error":"could not tell its samples apart","code":"` + SunoCodePreviewUnresolved + `"}`)}, nil
		}
		return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(okClip)}, nil
	}
	resp := f.uc.Handle(context.Background(), syncAudio(rawKey))
	if resp.StatusCode != http.StatusOK || len(tried) != 2 || tried[1] != acc2.ID {
		t.Fatalf("status=%d tried=%v; want a fail-over to acc2", resp.StatusCode, tried)
	}
	if got := accountOf(t, f, acc1.ID); got.CooldownUntil != nil || got.Status != SunoAccountStatusActive {
		t.Fatalf("acc1 status=%s cooldown=%v; it did nothing wrong", got.Status, got.CooldownUntil)
	}
}

func TestValidateAndNormalizeModelMapping(t *testing.T) {
	got, err := ValidateAndNormalizeModelMapping(map[string]string{
		" ABC ":   " ABC ",
		"v6":      "chirp-goose",
		"v6-mini": "v6-mini",
		" ":       " ",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 3 || got["ABC"] != "ABC" || got["v6"] != "chirp-goose" || got["v6-mini"] != "v6-mini" {
		t.Fatalf("unexpected normalized mapping: %+v", got)
	}

	invalidCases := []map[string]string{
		// Model names match exactly: '*' is refused anywhere.
		{"*": "chirp-goose"},
		{"v6*": "chirp-goose"},
		{"*v6": "chirp-goose"},
		{"v6": "chirp-*"},
		{"v6": ""},
		{"": "chirp-hawk"},
		{"V6": "chirp-hawk", "v6": "chirp-goose"},
	}
	for _, tc := range invalidCases {
		if _, err := ValidateAndNormalizeModelMapping(tc); err == nil {
			t.Errorf("expected error for invalid mapping %+v", tc)
		}
	}
}

func TestResolveAccountModelAndUpstreamMV(t *testing.T) {
	customOnly := &SunoAccount{
		ModelMapping: map[string]string{"ABC": "ABC"},
	}
	if mv, ok := ResolveAccountModel(customOnly, "ABC", StudioModelFor("ABC")); !ok || mv != "ABC" {
		t.Fatalf("custom ABC -> (%q, %v), want (ABC, true)", mv, ok)
	}
	if mv := ResolveUpstreamMV(customOnly, "ABC"); mv != "ABC" {
		t.Fatalf("ResolveUpstreamMV(ABC) = %q, want ABC", mv)
	}
	if _, ok := ResolveAccountModel(customOnly, "v6", StudioModelV6); ok {
		t.Fatalf("expected v6 to be rejected by ABC-only account")
	}

	downgrade := &SunoAccount{
		ModelMapping: map[string]string{"v6": "v6-mini"},
	}
	for _, req := range []string{"", "v6", StudioModelV6} {
		if mv, ok := ResolveAccountModel(downgrade, req, StudioModelV6); !ok || mv != StudioModelV6Mini {
			t.Fatalf("downgrade req=%q -> (%q, %v), want (%q, true)", req, mv, ok, StudioModelV6Mini)
		}
	}
	if _, ok := ResolveAccountModel(downgrade, "ABC", StudioModelFor("ABC")); ok {
		t.Fatalf("custom ABC must not falsely match v6 mapping via StudioModelFor fallback")
	}

	// A '*' left in a stored mapping is a model name like any other: it
	// matches nothing but itself.
	literal := &SunoAccount{
		ModelMapping: map[string]string{"v6*": "chirp-goose"},
	}
	if _, ok := ResolveAccountModel(literal, "v6-wild", StudioModelV6Wild); ok {
		t.Fatalf("v6* must not match v6-wild as a prefix")
	}
}

func TestSunoGatewayRoutesCustomMappedModelOnlyToMappedAccount(t *testing.T) {
	f := newGatewayFixture()
	rawKey, _ := f.addKey(t, "k1")
	v6Acc := f.addAccount(t, "v6-only", 1, "tok1")
	customAcc := f.addAccount(t, "custom", 2, "tok2")
	ctx := context.Background()

	if _, err := f.accRepo.Update(ctx, v6Acc.ID, SunoAccountUpdateInput{
		Name: v6Acc.Name, Priority: v6Acc.Priority, Weight: v6Acc.Weight,
		Models: []SunoAccountModel{{Name: "v6", MV: StudioModelV6}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.accRepo.Update(ctx, customAcc.ID, SunoAccountUpdateInput{
		Name: customAcc.Name, Priority: customAcc.Priority, Weight: customAcc.Weight,
		ModelMapping: map[string]string{"ABC": "ABC"},
	}); err != nil {
		t.Fatal(err)
	}

	var tried []uuid.UUID
	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		tried = append(tried, req.Account.ID)
		if req.ResolvedModel != "ABC" {
			t.Errorf("req.ResolvedModel = %q, want ABC", req.ResolvedModel)
		}
		if mv := ResolveUpstreamMV(req.Account, "ABC"); mv != "ABC" {
			t.Errorf("resolved upstream mv = %q, want ABC", mv)
		}
		return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(okClip)}, nil
	}

	resp := f.uc.Handle(ctx, modelAudio(rawKey, "ABC"))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d body=%s", resp.StatusCode, string(resp.Body))
	}
	if len(tried) != 1 || tried[0] != customAcc.ID {
		t.Fatalf("tried=%v, want only customAcc (%s)", tried, customAcc.ID)
	}
}

func TestResolveAccountModelCustomWhitelistPreservesMV(t *testing.T) {
	acc := &SunoAccount{
		Models: []SunoAccountModel{
			{Name: "my-v5", MV: "chirp-crow"},
			{Name: "custom-passthrough", MV: ""},
		},
	}
	if mv, ok := ResolveAccountModel(acc, "my-v5", ""); !ok || mv != "chirp-crow" {
		t.Fatalf("ResolveAccountModel(my-v5) = (%q, %v); want (chirp-crow, true)", mv, ok)
	}
	if mv := ResolveUpstreamMV(acc, "my-v5"); mv != "chirp-crow" {
		t.Fatalf("ResolveUpstreamMV(my-v5) = %q; want chirp-crow", mv)
	}
	if mv, ok := ResolveAccountModel(acc, "custom-passthrough", ""); !ok || mv != "custom-passthrough" {
		t.Fatalf("ResolveAccountModel(custom-passthrough) = (%q, %v); want (custom-passthrough, true)", mv, ok)
	}
	if mv := ResolveUpstreamMV(acc, "custom-passthrough"); mv != "custom-passthrough" {
		t.Fatalf("ResolveUpstreamMV(custom-passthrough) = %q; want custom-passthrough", mv)
	}
	if _, ok := ResolveAccountModel(acc, "unknown-other", ""); ok {
		t.Fatal("expected unknown-other to be excluded by whitelist")
	}
}

func TestResolveAccountModelEmptyAccountAllowsOnlyPresetModels(t *testing.T) {
	emptyAcc := &SunoAccount{}

	for _, preset := range []struct {
		req  string
		want string
	}{
		{"", StudioModelV6},
		{"auto", StudioModelV6},
		{"v6", StudioModelV6},
		{"v6.1", StudioModelV61},
		{"v6.1-wild", StudioModelV61Wild},
		{"v6-mini", StudioModelV6Mini},
		{"v6-wild", StudioModelV6Wild},
		{StudioModelV6, StudioModelV6},
		{StudioModelV61, StudioModelV61},
		{StudioModelV61Wild, StudioModelV61Wild},
		{StudioModelV6Mini, StudioModelV6Mini},
		{StudioModelV6Wild, StudioModelV6Wild},
	} {
		got, ok := ResolveAccountModel(emptyAcc, preset.req, StudioModelFor(preset.req))
		if !ok || got != preset.want {
			t.Errorf("empty account ResolveAccountModel(%q) = (%q, %v); want (%q, true)", preset.req, got, ok, preset.want)
		}
	}

	for _, unknown := range []string{"v6.2", "v7", "chirp-crow", "chirp-unknown", "custom-model"} {
		if got, ok := ResolveAccountModel(emptyAcc, unknown, StudioModelFor(unknown)); ok {
			t.Errorf("empty account must reject unknown model %q, got (%q, true)", unknown, got)
		}
	}
}

func TestTwoTierModelResolutionPipeline(t *testing.T) {
	t.Run("global v6->v6-mini then account mapping v6-mini->v5-mini yields v5-mini", func(t *testing.T) {
		f := newGatewayFixture()
		ctx := context.Background()
		rawKey, _ := f.addKey(t, "k1")
		acc := f.addAccount(t, "mapped", 1, "tok1")
		if _, err := f.accRepo.Update(ctx, acc.ID, SunoAccountUpdateInput{
			Name: acc.Name, Priority: acc.Priority, Weight: acc.Weight,
			ModelMapping: map[string]string{"v6-mini": "v5-mini"},
		}); err != nil {
			t.Fatal(err)
		}
		f.uc.UseModelMappingSource(StaticSunoModelMapping{
			Mapping: map[string]string{"v6": "v6-mini"},
		})
		var gotMV string
		f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
			gotMV = req.ResolvedModel
			return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(okClip)}, nil
		}
		resp := f.uc.Handle(ctx, modelAudio(rawKey, "v6"))
		if resp.StatusCode != http.StatusOK || gotMV != "v5-mini" {
			t.Fatalf("status=%d resolvedMV=%q body=%s; want 200 and v5-mini", resp.StatusCode, gotMV, string(resp.Body))
		}
	})

	t.Run("global v6->v6-mini then account whitelist containing v6-mini yields chirp-goose", func(t *testing.T) {
		f := newGatewayFixture()
		ctx := context.Background()
		rawKey, _ := f.addKey(t, "k1")
		acc := f.addAccount(t, "wl-mini", 1, "tok1")
		if _, err := f.accRepo.Update(ctx, acc.ID, SunoAccountUpdateInput{
			Name: acc.Name, Priority: acc.Priority, Weight: acc.Weight,
			Models: []SunoAccountModel{{Name: "v6-mini", MV: StudioModelV6Mini}},
		}); err != nil {
			t.Fatal(err)
		}
		f.uc.UseModelMappingSource(StaticSunoModelMapping{
			Mapping: map[string]string{"v6": "v6-mini"},
		})
		var gotMV string
		f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
			gotMV = req.ResolvedModel
			return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(okClip)}, nil
		}
		resp := f.uc.Handle(ctx, modelAudio(rawKey, "v6"))
		if resp.StatusCode != http.StatusOK || gotMV != StudioModelV6Mini {
			t.Fatalf("status=%d resolvedMV=%q body=%s; want 200 and %s", resp.StatusCode, gotMV, string(resp.Body), StudioModelV6Mini)
		}
	})

	t.Run("global v6->v6-mini rejects account whose whitelist only has v6", func(t *testing.T) {
		f := newGatewayFixture()
		ctx := context.Background()
		rawKey, _ := f.addKey(t, "k1")
		acc := f.addAccount(t, "wl-v6-only", 1, "tok1")
		if _, err := f.accRepo.Update(ctx, acc.ID, SunoAccountUpdateInput{
			Name: acc.Name, Priority: acc.Priority, Weight: acc.Weight,
			Models: []SunoAccountModel{{Name: "v6", MV: StudioModelV6}},
		}); err != nil {
			t.Fatal(err)
		}
		f.uc.UseModelMappingSource(StaticSunoModelMapping{
			Mapping: map[string]string{"v6": "v6-mini"},
		})
		called := false
		f.driver.fn = func(_ context.Context, _ SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
			called = true
			return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(okClip)}, nil
		}
		resp := f.uc.Handle(ctx, modelAudio(rawKey, "v6"))
		code, _ := decodeV0Error(t, resp)
		if called || resp.StatusCode != http.StatusBadRequest || code != SunoCodeModelNotSupported {
			t.Fatalf("expected 400 %s for account with only v6 whitelist after global v6->v6-mini; called=%v status=%d code=%q body=%s",
				SunoCodeModelNotSupported, called, resp.StatusCode, code, string(resp.Body))
		}
	})

	t.Run("unknown model v6.2 is rejected by empty account with 400 model_not_supported and never falls back to v6", func(t *testing.T) {
		f := newGatewayFixture()
		ctx := context.Background()
		rawKey, _ := f.addKey(t, "k1")
		f.addAccount(t, "empty", 1, "tok1")
		called := false
		f.driver.fn = func(_ context.Context, _ SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
			called = true
			return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(okClip)}, nil
		}
		resp := f.uc.Handle(ctx, modelAudio(rawKey, "v6.2"))
		code, _ := decodeV0Error(t, resp)
		if called || resp.StatusCode != http.StatusBadRequest || code != SunoCodeModelNotSupported {
			t.Fatalf("expected 400 %s for unknown v6.2; called=%v status=%d code=%q body=%s",
				SunoCodeModelNotSupported, called, resp.StatusCode, code, string(resp.Body))
		}
	})

	t.Run("async SubmitClip fails immediately without requeue for unknown model", func(t *testing.T) {
		f := newGatewayFixture()
		ctx := context.Background()
		clips := newMemSunoClipRepo()
		tasks := newMemSunoTaskRepo()
		queue := &memSunoClipQueue{}
		f.uc.pipeline = NewSunoClipPipelineUsecase(clips, tasks, queue, newMemObjectStore(), f.accRepo, f.tokens, nil, []SunoDriver{f.driver})

		_, key := f.addKey(t, "k-async-unknown")
		f.addAccount(t, "empty", 1, "tok1")

		taskID := uuid.New()
		if err := tasks.Create(ctx, &SunoTask{
			ID:        taskID,
			RequestID: "req-unknown-model",
			APIKeyID:  key.ID,
			Operation: "generate",
			Model:     "v6.2",
			Status:    ClipUpstreamSubmitted,
		}); err != nil {
			t.Fatal(err)
		}
		payload := SunoSubmitClipPayload{
			RequestID:  "req-unknown-model",
			TaskID:     taskID,
			APIKeyID:   key.ID,
			APIKeyName: key.Name,
			Route: SunoGatewayRoute{
				Operation:       "generate",
				Capability:      SunoCapAudio,
				Model:           "v6.2",
				RequiredModel:   StudioModelFor("v6.2"),
				AffinityMode:    AffinityNone,
				EmitsType:       SunoResourceClip,
				TracksAsyncClip: true,
			},
			Method:  http.MethodPost,
			Path:    "/v0/audio",
			Body:    []byte(`{"prompt":"x","model":"v6.2"}`),
			Attempt: 1,
		}
		if err := f.uc.SubmitClip(ctx, payload); err != nil {
			t.Fatalf("SubmitClip returned error: %v", err)
		}
		if len(queue.submits) != 0 {
			t.Fatalf("expected 0 requeues for unknown model, got %d", len(queue.submits))
		}
		gotTask, err := tasks.Get(ctx, taskID)
		if err != nil {
			t.Fatalf("GetTask: %v", err)
		}
		if gotTask.Status != ClipUpstreamError || gotTask.Result == nil || gotTask.Result.ErrorCode != SunoCodeModelNotSupported {
			t.Fatalf("task = status:%q result:%+v; want status:%q code:%q", gotTask.Status, gotTask.Result, ClipUpstreamError, SunoCodeModelNotSupported)
		}
	})

	t.Run("async enqueue + SubmitClip applies global mapping before account mapping", func(t *testing.T) {
		f := newGatewayFixture()
		ctx := context.Background()
		clips := newMemSunoClipRepo()
		tasks := newMemSunoTaskRepo()
		queue := &memSunoClipQueue{}
		f.uc.pipeline = NewSunoClipPipelineUsecase(clips, tasks, queue, newMemObjectStore(), f.accRepo, f.tokens, nil, []SunoDriver{f.driver})

		rawKey, _ := f.addKey(t, "k-async")
		acc := f.addAccount(t, "mapped-async", 1, "tok1")
		if _, err := f.accRepo.Update(ctx, acc.ID, SunoAccountUpdateInput{
			Name: acc.Name, Priority: acc.Priority, Weight: acc.Weight,
			ModelMapping: map[string]string{"v6-mini": "v5-mini"},
		}); err != nil {
			t.Fatal(err)
		}
		f.uc.UseModelMappingSource(StaticSunoModelMapping{
			Mapping: map[string]string{"v6": "v6-mini"},
		})

		var gotMV string
		f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
			gotMV = req.ResolvedModel
			return &SunoUpstreamResponse{
				StatusCode: http.StatusOK,
				Body:       []byte(`{"id":"up-1","status":"submitted","clip_ids":["up-1"]}`),
			}, nil
		}

		resp := f.uc.Handle(ctx, SunoGatewayRequest{
			Method:      http.MethodPost,
			Path:        "/v0/audio",
			Body:        []byte(`{"description":"async test","model":"v6"}`),
			BearerToken: rawKey,
			Route: &SunoGatewayRoute{
				Operation:       "generate",
				Capability:      SunoCapAudio,
				Model:           "v6",
				RequiredModel:   StudioModelV6,
				AffinityMode:    AffinityNone,
				EmitsType:       SunoResourceClip,
				TracksAsyncClip: true,
			},
		})
		if resp.StatusCode != http.StatusOK || len(queue.submits) != 1 {
			t.Fatalf("enqueue status=%d submits=%d body=%s", resp.StatusCode, len(queue.submits), string(resp.Body))
		}
		if err := f.uc.SubmitClip(ctx, queue.submits[0]); err != nil {
			t.Fatalf("SubmitClip: %v", err)
		}
		if gotMV != "v5-mini" {
			t.Fatalf("async SubmitClip resolvedMV=%q; want v5-mini", gotMV)
		}
	})
}

func TestVoiceUnsupportedModelFailsFastWithoutRebuildOrRequeue(t *testing.T) {
	f := newVoiceFixture(t)
	ctx := context.Background()
	rawKey, key := f.addKey(t, "k-voice-unsupported")
	acc := f.addAccount(t, "paid-voice", 1, "tok1")
	acc.Tier = SunoTierPro
	f.accRepo.accounts[acc.ID] = acc

	voice := &SunoVoice{
		ID:       uuid.New(),
		APIKeyID: key.ID,
		Name:     "Singer",
	}
	inst := &SunoVoiceInstance{
		ID:              uuid.New(),
		VoiceID:         voice.ID,
		AccountID:       acc.ID,
		NativePersonaID: "persona-1",
		Status:          VoiceInstanceReady,
	}
	if err := f.voices.EnrolClipVoice(ctx, voice, inst); err != nil {
		t.Fatal(err)
	}

	// 1. Sync/enqueue Handle rejects unknown model v6.2 with 400 model_not_supported
	// and must NOT queue a voice rebuild or async clip submit.
	resp := f.uc.Handle(ctx, SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		Body:        []byte(`{"prompt":"x","model":"v6.2","voice_id":"` + voice.ID.String() + `"}`),
		BearerToken: rawKey,
		Route: &SunoGatewayRoute{
			Operation:        "generate",
			Capability:       SunoCapVoiceGenerate,
			Model:            "v6.2",
			RequiredModel:    StudioModelFor("v6.2"),
			AffinityMode:     AffinityRequired,
			AffinityType:     SunoResourceVoice,
			AffinityID:       voice.ID.String(),
			EmitsType:        SunoResourceClip,
			TracksAsyncClip:  true,
			RequiresPaidPlan: true,
		},
	})
	code, _ := decodeV0Error(t, resp)
	if resp.StatusCode != http.StatusBadRequest || code != SunoCodeModelNotSupported {
		t.Fatalf("Handle status=%d code=%q body=%s; want 400 %s", resp.StatusCode, code, string(resp.Body), SunoCodeModelNotSupported)
	}
	if len(f.queue.binds) != 0 {
		t.Fatalf("expected 0 voice rebuilds queued, got %d", len(f.queue.binds))
	}
	if len(f.clipQueue.submits) != 0 {
		t.Fatalf("expected 0 async clip submits queued, got %d", len(f.clipQueue.submits))
	}

	// 2. Async SubmitClip for a queued voice task whose model is unsupported
	// across the group must fail immediately with model_not_supported and 0 requeues.
	taskID := uuid.New()
	if err := f.tasks.Create(ctx, &SunoTask{
		ID:        taskID,
		RequestID: "req-voice-unknown",
		APIKeyID:  key.ID,
		Operation: "generate",
		Model:     "v6.2",
		Status:    ClipUpstreamSubmitted,
	}); err != nil {
		t.Fatal(err)
	}
	payload := SunoSubmitClipPayload{
		RequestID:  "req-voice-unknown",
		TaskID:     taskID,
		APIKeyID:   key.ID,
		APIKeyName: key.Name,
		Route: SunoGatewayRoute{
			Operation:        "generate",
			Capability:       SunoCapVoiceGenerate,
			Model:            "v6.2",
			RequiredModel:    StudioModelFor("v6.2"),
			AffinityMode:     AffinityRequired,
			AffinityType:     SunoResourceVoice,
			AffinityID:       voice.ID.String(),
			EmitsType:        SunoResourceClip,
			TracksAsyncClip:  true,
			RequiresPaidPlan: true,
		},
		Method:  http.MethodPost,
		Path:    "/v0/audio",
		Body:    []byte(`{"prompt":"x","model":"v6.2","voice_id":"` + voice.ID.String() + `"}`),
		Attempt: 1,
	}
	if err := f.uc.SubmitClip(ctx, payload); err != nil {
		t.Fatalf("SubmitClip: %v", err)
	}
	if len(f.queue.binds) != 0 {
		t.Fatalf("expected 0 voice rebuilds on SubmitClip, got %d", len(f.queue.binds))
	}
	if len(f.clipQueue.submits) != 0 {
		t.Fatalf("expected 0 SubmitClip requeues, got %d", len(f.clipQueue.submits))
	}
	gotTask, err := f.tasks.Get(ctx, taskID)
	if err != nil {
		t.Fatalf("GetTask: %v", err)
	}
	if gotTask.Status != ClipUpstreamError || gotTask.Result == nil || gotTask.Result.ErrorCode != SunoCodeModelNotSupported {
		t.Fatalf("task = status:%q result:%+v; want status:%q code:%q", gotTask.Status, gotTask.Result, ClipUpstreamError, SunoCodeModelNotSupported)
	}
}

func TestRequiredMIDIOwnerUnsupportedModelReturns400ModelNotSupported(t *testing.T) {
	f := newGatewayFixture()
	ctx := context.Background()
	rawKey, key := f.addKey(t, "k-midi-owner")
	owner := f.addAccount(t, "midi-owner", 1, "tok1")
	if _, err := f.accRepo.Update(ctx, owner.ID, SunoAccountUpdateInput{
		Name: owner.Name, Priority: owner.Priority, Weight: owner.Weight,
		Models: []SunoAccountModel{{Name: "v6", MV: StudioModelV6}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.resRepo.UpsertMany(ctx, []SunoResource{{
		ResourceType: SunoResourceMIDIUpload,
		ResourceID:   "midi-1",
		AccountID:    owner.ID,
		APIKeyID:     key.ID,
	}}); err != nil {
		t.Fatal(err)
	}

	resp := f.uc.Handle(ctx, SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		Body:        []byte(`{"prompt":"x","model":"v6-wild","midi_upload_id":"midi-1"}`),
		BearerToken: rawKey,
		Route: &SunoGatewayRoute{
			Operation:     "generate",
			Capability:    SunoCapAudio,
			Model:         "v6-wild",
			RequiredModel: StudioModelV6Wild,
			AffinityMode:  AffinityRequired,
			AffinityType:  SunoResourceMIDIUpload,
			AffinityID:    "midi-1",
		},
	})
	code, _ := decodeV0Error(t, resp)
	if resp.StatusCode != http.StatusBadRequest || code != SunoCodeModelNotSupported {
		t.Fatalf("status=%d code=%q body=%s; want 400 %s", resp.StatusCode, code, string(resp.Body), SunoCodeModelNotSupported)
	}
}
