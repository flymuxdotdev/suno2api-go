package biz

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

// A group's model list admits what it names. A name the gateway does not
// know stands for nothing: StudioModelFor would read it as v6, which let a
// list of custom names admit v6.
func TestGroupAllowsModelReadsOnlyWhatItKnows(t *testing.T) {
	cases := []struct {
		allowed     []string
		v0, studio  string
		wantAllowed bool
	}{
		{[]string{"v6-mini"}, "v6-mini", StudioModelV6Mini, true},
		{[]string{"v6-mini"}, "v6", StudioModelV6, false},
		{[]string{"v5"}, "v6", StudioModelV6, false},
		{[]string{"custom-model"}, "", StudioModelV6, false},
		{[]string{"v6"}, "", StudioModelV6, true},
		{[]string{StudioModelV6}, "v6", StudioModelV6, true},
	}
	for _, c := range cases {
		if got := groupAllowsModel(c.allowed, c.v0, c.studio); got != c.wantAllowed {
			t.Errorf("groupAllowsModel(%v, %q, %q) = %v, want %v", c.allowed, c.v0, c.studio, got, c.wantAllowed)
		}
	}
}

// A model the key's group refuses is the client's to change: the answer
// says so and is final, rather than claiming no account is free.
func TestAGroupsModelRefusalIsFinal(t *testing.T) {
	f := newGatewayFixture()
	ctx := context.Background()
	groups := newMemSunoGroupRepo()
	grp, err := groups.Create(ctx, SunoGroupInput{Name: "mini-only", Models: []string{"v6-mini"}})
	if err != nil {
		t.Fatal(err)
	}
	f.uc.UseGroups(groups)
	rawKey, key := f.addKey(t, "k1")
	f.keyRepo.keys[key.ID].GroupID = &grp.ID
	acc := f.addAccount(t, "a", 1, "t1")
	f.accRepo.accounts[acc.ID].GroupID = &grp.ID
	asked := askedBy(f)

	resp := f.uc.Handle(ctx, SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio",
		Body:        []byte(`{"prompt":"x","model":"v6"}`),
		BearerToken: rawKey,
		Route: &SunoGatewayRoute{
			Operation:     "generate",
			Capability:    SunoCapAudio,
			Model:         "v6",
			RequiredModel: StudioModelV6,
		},
	})
	var body struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(resp.Body, &body)
	if resp.StatusCode != http.StatusForbidden || body.Code != "model_not_allowed" || len(*asked) != 0 {
		t.Fatalf("status = %d code = %q asked = %v; want 403 model_not_allowed and no account asked", resp.StatusCode, body.Code, *asked)
	}
}

// A group's dispatch policy decides the order: balanced ignores priorities,
// and "lower first" takes the tiers the other way round.
func TestSelectCandidatesFollowsTheGroupsDispatch(t *testing.T) {
	f := newGatewayFixture()
	ctx := context.Background()
	groups := newMemSunoGroupRepo()
	f.uc.UseGroups(groups)
	now := time.Now()

	low, err := groups.Create(ctx, SunoGroupInput{Name: "low-first", Dispatch: SunoGroupDispatchPriority, PriorityOrder: SunoGroupPriorityLow})
	if err != nil {
		t.Fatal(err)
	}
	high := f.addAccount(t, "high", 1, "t1")
	lower := f.addAccount(t, "lower", 5, "t2")
	for _, a := range []*SunoAccount{high, lower} {
		f.accRepo.accounts[a.ID].GroupID = &low.ID
	}
	all, _ := f.accRepo.List(ctx)
	route := SunoGatewayRoute{Operation: "generate", Capability: SunoCapAudio}
	got := f.uc.selectCandidates(ctx, all, &low.ID, route, now)
	if len(got) != 2 || got[0].ID != lower.ID {
		t.Fatalf("lower-first order = %v; want the priority-5 account first", names(got))
	}

	balanced, err := groups.Create(ctx, SunoGroupInput{Name: "balanced", Dispatch: SunoGroupDispatchBalanced})
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range []*SunoAccount{high, lower} {
		f.accRepo.accounts[a.ID].GroupID = &balanced.ID
	}
	all, _ = f.accRepo.List(ctx)
	firsts := map[string]int{}
	for range 200 {
		got := f.uc.selectCandidates(ctx, all, &balanced.ID, route, now)
		firsts[got[0].Name]++
	}
	if firsts["high"] == 0 || firsts["lower"] == 0 {
		t.Fatalf("balanced dispatch always picked one tier first: %v", firsts)
	}
}

func names(accs []*SunoAccount) []string {
	out := make([]string, len(accs))
	for i, a := range accs {
		out[i] = a.Name
	}
	return out
}

// A clip whose affinity row was never written (it is written once, after
// the clip) is still found to belong to the account that made it.
func TestAClipsOwnerIsFoundWithoutItsAffinityRow(t *testing.T) {
	f := newGatewayFixture()
	ctx := context.Background()
	clips := newMemSunoClipRepo()
	f.uc.pipeline = NewSunoClipPipelineUsecase(clips, newMemSunoTaskRepo(), &memSunoClipQueue{}, nil, f.accRepo, f.tokens, nil, nil)
	acc := f.addAccount(t, "maker", 1, "t1")
	if err := clips.UpsertSubmitted(ctx, &SunoClip{ClipID: "lone", AccountID: acc.ID, UpstreamStatus: ClipUpstreamComplete, MediaStatus: ClipMediaReady}); err != nil {
		t.Fatal(err)
	}
	res, err := f.uc.resourceOwner(ctx, SunoResourceClip, "lone")
	if err != nil || res == nil || res.AccountID != acc.ID {
		t.Fatalf("resourceOwner = %+v, %v; want the clip's maker", res, err)
	}
	if res, err := f.uc.resourceOwner(ctx, SunoResourceClip, "nobody-made-this"); err != nil || res != nil {
		t.Fatalf("resourceOwner of an unknown clip = %+v, %v; want nothing", res, err)
	}
}
