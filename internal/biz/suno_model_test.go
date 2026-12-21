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
		"chirp-junco":      "chirp-junco",
		"chirp-junco-wild": "chirp-junco-wild",
		"chirp-crow":       "chirp-crow",
		"no-such-one":      StudioModelV6,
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
	if !groupAllowsModel([]string{"v6.1"}, "v6.1", StudioModelV61) {
		t.Error("groupAllowsModel should allow v6.1 -> chirp-junco")
	}
	if !groupAllowsModel([]string{"v6.1-wild"}, "v6.1-wild", StudioModelV61Wild) {
		t.Error("groupAllowsModel should allow v6.1-wild -> chirp-junco-wild")
	}
	if groupAllowsModel([]string{"v6"}, "v6.1", StudioModelV61) {
		t.Error("groupAllowsModel should not allow v6.1 when only v6 is allowed")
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

func TestGroupAllowlistDoesNotAdmitUnknownCustomModelViaV6Fallback(t *testing.T) {
	// Unknown model name "my-v5" defaults RequiredModel to chirp-hawk in the
	// service layer; a group that only allows ["v6"] must refuse "my-v5".
	if groupAllowsModel([]string{"v6"}, "my-v5", StudioModelFor("my-v5")) {
		t.Fatal("group [v6] must NOT admit unknown custom model my-v5 via chirp-hawk fallback")
	}
	if groupAllowsModel([]string{StudioModelV6}, "my-v5", StudioModelFor("my-v5")) {
		t.Fatal("group [chirp-hawk] must NOT admit unknown custom model my-v5 via fallback")
	}
	if !groupAllowsModel([]string{"v6", "my-v5"}, "my-v5", StudioModelFor("my-v5")) {
		t.Fatal("group [v6, my-v5] should admit explicitly listed custom model my-v5")
	}
	if !groupAllowsModel([]string{"v6"}, "", StudioModelV6) {
		t.Fatal("group [v6] should still admit default empty model (v6)")
	}
	if !groupAllowsModel([]string{"v6"}, "v6", StudioModelV6) {
		t.Fatal("group [v6] should admit known v6")
	}
}
