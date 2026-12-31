package biz

import (
	"context"
	"net/http"
	"testing"
	"time"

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

func TestKnownStudioMV(t *testing.T) {
	for in, want := range map[string]string{
		"v6":               StudioModelV6,
		"V6.1":             StudioModelV61,
		"v6.1-wild":        StudioModelV61Wild,
		"v6-mini":          StudioModelV6Mini,
		"v6-wild":          StudioModelV6Wild,
		"chirp-hawk":       StudioModelV6,
		"chirp-v7":         "chirp-v7",
		"auto":             "",
		"":                 "",
		"suno-custom-v7":   "",
		"gpt-4o":           "",
	} {
		if got := KnownStudioMV(in); got != want {
			t.Errorf("KnownStudioMV(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAggregateV0Models(t *testing.T) {
	g1 := uuid.New()
	g2 := uuid.New()
	gEmpty := uuid.New()

	futureCooldown := time.Now().UTC().Add(10 * time.Minute)
	accounts := []*SunoAccount{
		// Group 1: empty models + mapping -> defaults to preset catalog.
		{ID: uuid.New(), Name: "g1-default", Status: SunoAccountStatusActive, GroupID: &g1},
		// Group 1: disabled account with exclusive model must be excluded.
		{
			ID: uuid.New(), Name: "g1-disabled", Status: SunoAccountStatusDisabled, GroupID: &g1,
			Models: []SunoAccountModel{{Name: "disabled-only", MV: "chirp-disabled"}},
		},
		// Group 1: error account with exclusive model must also be excluded (aligned with selectCandidates).
		{
			ID: uuid.New(), Name: "g1-error", Status: SunoAccountStatusError, GroupID: &g1,
			Models: []SunoAccountModel{{Name: "error-only", MV: "chirp-error"}},
		},
		// Group 1: active account in temporary cooldown must remain listed.
		{
			ID: uuid.New(), Name: "g1-cooldown", Status: SunoAccountStatusActive, GroupID: &g1,
			CooldownUntil: &futureCooldown, CooldownReason: "rate_limited",
			Models: []SunoAccountModel{{Name: "cooldown-ok", MV: "chirp-cool"}},
		},
		// Group 2: whitelist + model_mapping union.
		{
			ID: uuid.New(), Name: "g2-custom", Status: SunoAccountStatusActive, GroupID: &g2,
			Models: []SunoAccountModel{
				{Name: "v6-mini", MV: StudioModelV6Mini, Label: "Mini Fast", IsDefault: false},
				{Name: "zebra-model", MV: "", Label: "Zebra"},
			},
			ModelMapping: map[string]string{
				"suno-pro":     "v6",
				"alias-custom": "unknown-target",
			},
		},
		// Group 2: duplicate case-insensitive ID merges MV / DisplayName / IsDefault.
		{
			ID: uuid.New(), Name: "g2-dup", Status: SunoAccountStatusActive, GroupID: &g2,
			Models: []SunoAccountModel{
				{Name: "V6-MINI", MV: "", Label: "v6-mini", IsDefault: true},
				{Name: "alpha-model", MV: "chirp-alpha"},
			},
		},
	}

	globalMap := map[string]string{
		"global-v6":       "v6",          // only exposed if an account can actually schedule v6
		"global-suno-pro": "suno-pro",    // exposed when an account serves suno-pro via model_mapping
		"global-mv":       "chirp-goose", // resolves via Studio MV of v6-mini
		"global-missing":  "v6-wild",     // excluded when v6-wild is not schedulable
		"global-zebra":    "zebra-model", // resolves via custom ID
	}

	// 1. Group 1 (presets + cooled-down active account + matching global aliases; disabled & error excluded).
	gotG1 := AggregateV0Models(accounts, &g1, globalMap)
	wantG1IDs := []string{"v6", "v6.1", "v6.1-wild", "v6-mini", "v6-wild", "cooldown-ok", "global-missing", "global-mv", "global-v6"}
	if ids := v0ModelIDs(gotG1); !equalStrings(ids, wantG1IDs) {
		t.Fatalf("g1 models = %v, want %v", ids, wantG1IDs)
	}
	if !gotG1[0].IsDefault || gotG1[0].ID != "v6" || gotG1[0].MV != StudioModelV6 {
		t.Fatalf("expected v6 default first in g1, got %+v", gotG1[0])
	}

	// 2. Group 2: global-v6 MUST NOT appear because no account in g2 accepts "v6" via ResolveAccountModel
	// (g2-custom only maps "suno-pro" -> "v6"), whereas global-suno-pro IS schedulable and appears.
	gotG2 := AggregateV0Models(accounts, &g2, globalMap)
	wantG2IDs := []string{"v6-mini", "alias-custom", "alpha-model", "global-mv", "global-suno-pro", "global-zebra", "suno-pro", "zebra-model"}
	if ids := v0ModelIDs(gotG2); !equalStrings(ids, wantG2IDs) {
		t.Fatalf("g2 models = %v, want %v", ids, wantG2IDs)
	}
	// v6-mini became default via merge from g2-dup while preserving "Mini Fast" label and chirp-goose MV.
	if gotG2[0].ID != "v6-mini" || !gotG2[0].IsDefault || gotG2[0].MV != StudioModelV6Mini || gotG2[0].DisplayName != "Mini Fast" {
		t.Fatalf("unexpected merged v6-mini: %+v", gotG2[0])
	}
	// suno-pro mapped to v6 -> resolved MV chirp-hawk; alias-custom mapped to unknown -> empty MV.
	byID := map[string]V0Model{}
	for _, m := range gotG2 {
		byID[m.ID] = m
	}
	if byID["suno-pro"].MV != StudioModelV6 {
		t.Fatalf("suno-pro MV = %q, want %q", byID["suno-pro"].MV, StudioModelV6)
	}
	if byID["global-suno-pro"].MV != StudioModelV6 {
		t.Fatalf("global-suno-pro MV = %q, want %q", byID["global-suno-pro"].MV, StudioModelV6)
	}
	if _, hasGlobalV6 := byID["global-v6"]; hasGlobalV6 {
		t.Fatalf("global-v6 must not appear when no account in g2 can schedule v6 via ResolveAccountModel")
	}
	if byID["alias-custom"].MV != "" {
		t.Fatalf("alias-custom MV = %q, want empty", byID["alias-custom"].MV)
	}
	if byID["global-mv"].MV != StudioModelV6Mini {
		t.Fatalf("global-mv MV = %q, want %q", byID["global-mv"].MV, StudioModelV6Mini)
	}
	if _, hasMissing := byID["global-missing"]; hasMissing {
		t.Fatalf("global-missing should not appear when v6-wild is unavailable in g2")
	}

	// 3. Unbound key (groupID == nil) aggregates all active accounts across groups, excluding disabled & error.
	gotAll := AggregateV0Models(accounts, nil, globalMap)
	allByID := map[string]V0Model{}
	for _, m := range gotAll {
		allByID[m.ID] = m
	}
	for _, forbidden := range []string{"disabled-only", "error-only"} {
		if _, has := allByID[forbidden]; has {
			t.Fatalf("%s model must not appear in full pool", forbidden)
		}
	}
	for _, mustHave := range []string{"v6", "v6.1", "v6-mini", "cooldown-ok", "suno-pro", "alpha-model", "zebra-model", "global-v6", "global-suno-pro", "global-zebra"} {
		if _, ok := allByID[mustHave]; !ok {
			t.Fatalf("expected %q in unbound pool, got %v", mustHave, v0ModelIDs(gotAll))
		}
	}

	// 4. Empty group / empty pool returns empty non-nil slice.
	gotEmpty := AggregateV0Models(accounts, &gEmpty, globalMap)
	if gotEmpty == nil || len(gotEmpty) != 0 {
		t.Fatalf("expected empty non-nil slice for empty group, got %#v", gotEmpty)
	}
	gotNone := AggregateV0Models(nil, nil, globalMap)
	if gotNone == nil || len(gotNone) != 0 {
		t.Fatalf("expected empty non-nil slice for empty pool, got %#v", gotNone)
	}
}

func TestAggregateV0ModelsGlobalMappingAndMappingPrecedence(t *testing.T) {
	// Regression 1: Account only configures model_mapping {"suno-pro": "v6"} and
	// global mapping has {"global-v6": "v6"}. Real requests for "global-v6" rewrite
	// to "v6", which ResolveAccountModel rejects on this account, so "global-v6"
	// MUST NOT be exposed.
	onlyMapping := []*SunoAccount{
		{
			ID:           uuid.New(),
			Name:         "mapping-only",
			Status:       SunoAccountStatusActive,
			ModelMapping: map[string]string{"suno-pro": "v6"},
		},
	}
	got := AggregateV0Models(onlyMapping, nil, map[string]string{
		"global-v6":       "v6",
		"global-suno-pro": "suno-pro",
	})
	if ids := v0ModelIDs(got); !equalStrings(ids, []string{"global-suno-pro", "suno-pro"}) {
		t.Fatalf("mapping-only + global mapping = %v, want [global-suno-pro suno-pro]", ids)
	}
	if _, allowed := ResolveAccountModel(onlyMapping[0], "v6", StudioModelFor("v6")); allowed {
		t.Fatalf("sanity check: ResolveAccountModel must reject v6 on mapping-only account")
	}

	// Regression 2: Account-level model_mapping takes precedence over whitelist MV
	// for the same model ID, matching ResolveAccountModel.
	overrideAcc := []*SunoAccount{
		{
			ID:     uuid.New(),
			Name:   "override-mv",
			Status: SunoAccountStatusActive,
			Models: []SunoAccountModel{
				{Name: "v6", MV: StudioModelV6, Label: "Suno v6", IsDefault: true},
				{Name: "v6-mini", MV: StudioModelV6Mini, Label: "Suno v6 Mini"},
			},
			ModelMapping: map[string]string{
				"v6":      "v6.1",
				"v6-mini": "custom-upstream",
			},
		},
	}
	gotOverride := AggregateV0Models(overrideAcc, nil, nil)
	byID := map[string]V0Model{}
	for _, m := range gotOverride {
		byID[m.ID] = m
	}
	if byID["v6"].MV != StudioModelV61 || !byID["v6"].IsDefault || byID["v6"].DisplayName != "Suno v6" {
		t.Fatalf("expected model_mapping to override v6 MV to %s while preserving label/default, got %+v", StudioModelV61, byID["v6"])
	}
	if byID["v6-mini"].MV != "" {
		t.Fatalf("expected model_mapping to custom target to clear stale whitelist MV, got %+v", byID["v6-mini"])
	}

	// Regression 3: Global mapping overriding an existing model name to an
	// unschedulable target (e.g. v6 -> v7 when no active account serves v7)
	// must remove v6 from the exposed catalog, since ApplyGlobalModelMapping
	// rewrites v6 -> v7 before scheduling.
	presetAcc := []*SunoAccount{
		{ID: uuid.New(), Name: "preset-only", Status: SunoAccountStatusActive},
	}
	gotOverridden := AggregateV0Models(presetAcc, nil, map[string]string{
		"v6":      "v7",   // unschedulable target -> v6 must be removed
		"v6-mini": "v6.1", // schedulable target -> v6-mini MV updates to chirp-junco
	})
	overriddenByID := map[string]V0Model{}
	for _, m := range gotOverridden {
		overriddenByID[m.ID] = m
	}
	if _, hasV6 := overriddenByID["v6"]; hasV6 {
		t.Fatalf("expected v6 removed when global mapping rewrites v6 -> unschedulable v7, got %v", v0ModelIDs(gotOverridden))
	}
	if overriddenByID["v6-mini"].MV != StudioModelV61 {
		t.Fatalf("expected global mapping v6-mini -> v6.1 to update MV to %s, got %+v", StudioModelV61, overriddenByID["v6-mini"])
	}
}

func TestSunoGatewayListModelsAuthAndGroupScoping(t *testing.T) {
	f := newGatewayFixture()
	ctx := context.Background()

	g1 := uuid.New()
	rawUnbound, _ := f.addKey(t, "unbound-key")
	rawBound, boundKey := f.addKey(t, "bound-key")
	if _, err := f.keyRepo.Update(ctx, boundKey.ID, SunoAPIKeyInput{Name: boundKey.Name, GroupID: &g1}); err != nil {
		t.Fatalf("bind key group: %v", err)
	}

	_, _ = f.accRepo.Create(ctx, &SunoAccount{
		Name: "g1-acc", AuthType: SunoAuthTypeOAuth, Status: SunoAccountStatusActive,
		GroupID: &g1, Weight: 1,
		Models: []SunoAccountModel{{Name: "v6-mini", MV: StudioModelV6Mini, Label: "v6 Mini", IsDefault: true}},
	})
	_, _ = f.accRepo.Create(ctx, &SunoAccount{
		Name: "other-acc", AuthType: SunoAuthTypeV0, BaseURL: "https://up.example.com", Status: SunoAccountStatusActive,
		Weight: 1,
		Models: []SunoAccountModel{{Name: "v6", MV: StudioModelV6, Label: "v6", IsDefault: true}},
	})
	f.uc.UseModelMappingSource(StaticSunoModelMapping{Mapping: map[string]string{
		"music-fast": "v6-mini",
		"music-pro":  "v6",
	}})

	// Missing / invalid Bearer key -> 401 unauthorized.
	if _, err := f.uc.ListModels(ctx, ""); err == nil {
		t.Fatalf("expected unauthorized error for empty bearer")
	}
	if _, err := f.uc.ListModels(ctx, "sk-suno-invalid"); err == nil {
		t.Fatalf("expected unauthorized error for invalid bearer")
	}

	// Group-bound key only sees g1 models + global mapping whose target is in g1.
	boundModels, err := f.uc.ListModels(ctx, rawBound)
	if err != nil {
		t.Fatalf("ListModels(bound): %v", err)
	}
	if ids := v0ModelIDs(boundModels); !equalStrings(ids, []string{"v6-mini", "music-fast"}) {
		t.Fatalf("bound models = %v, want [v6-mini music-fast]", ids)
	}

	// Unbound key sees full pool + all matching global mappings.
	unboundModels, err := f.uc.ListModels(ctx, rawUnbound)
	if err != nil {
		t.Fatalf("ListModels(unbound): %v", err)
	}
	if ids := v0ModelIDs(unboundModels); !equalStrings(ids, []string{"v6", "v6-mini", "music-fast", "music-pro"}) {
		t.Fatalf("unbound models = %v, want [v6 v6-mini music-fast music-pro]", ids)
	}
}

func v0ModelIDs(in []V0Model) []string {
	out := make([]string, len(in))
	for i, m := range in {
		out[i] = m.ID
	}
	return out
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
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
