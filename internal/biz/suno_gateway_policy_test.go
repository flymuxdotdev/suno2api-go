package biz

import (
	"context"
	"testing"
	"time"
)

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
