package biz

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/uuid"
)

func TestStudioModelFor(t *testing.T) {
	for in, want := range map[string]string{
		"":            StudioModelV6,
		"auto":        StudioModelV6,
		" V6 ":        StudioModelV6,
		"v6-mini":     StudioModelV6Mini,
		"v6-wild":     StudioModelV6Wild,
		"chirp-crow":  "chirp-crow",
		"no-such-one": StudioModelV6,
	} {
		if got := StudioModelFor(in); got != want {
			t.Errorf("StudioModelFor(%q) = %q, want %q", in, got, want)
		}
	}
}

// freeBilling is what a free plan's billing lists (2026-11-27).
func freeBilling() *SunoAccountCachedBilling {
	return &SunoAccountCachedBilling{
		Tier:    "free",
		Billing: &SunoAccountBilling{Credits: 90},
		Models:  []SunoAccountModel{{Name: "v6-mini", MV: StudioModelV6Mini, IsDefault: true}},
	}
}

func modelAudio(rawKey, model string) SunoGatewayRequest {
	req := syncAudio(rawKey)
	req.Route.Model = model
	req.Route.RequiredModel = StudioModelFor(model)
	return req
}

func TestSunoGatewaySchedulesOnlyAccountsWithTheModel(t *testing.T) {
	f := newGatewayFixture()
	rawKey, _ := f.addKey(t, "k1", SunoKeyBillingCalls, nil)
	free := f.addAccount(t, "free", 1, "tok1")
	paid := f.addAccount(t, "paid", 2, "tok2")
	cold := f.addAccount(t, "cold", 3, "tok3")
	ctx := context.Background()
	if err := f.stateRepo.SetBillingCache(ctx, free.ID, freeBilling(), 0); err != nil {
		t.Fatal(err)
	}
	if err := f.stateRepo.SetBillingCache(ctx, paid.ID, &SunoAccountCachedBilling{
		Billing: &SunoAccountBilling{Credits: 9000},
		Models: []SunoAccountModel{
			{Name: "v6", MV: StudioModelV6}, {Name: "v6-wild", MV: StudioModelV6Wild}, {Name: "v6-mini", MV: StudioModelV6Mini},
		},
	}, 0); err != nil {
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
	rawKey, _ := f.addKey(t, "k1", SunoKeyBillingCalls, nil)
	free := f.addAccount(t, "free", 1, "tok1")
	if err := f.stateRepo.SetBillingCache(context.Background(), free.ID, freeBilling(), 0); err != nil {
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
	rawKey, _ := f.addKey(t, "k1", SunoKeyBillingCalls, nil)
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
