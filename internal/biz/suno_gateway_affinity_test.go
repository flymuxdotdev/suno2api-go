package biz

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// srcClip records that the account owner made the clip "src-1", and returns
// the two accounts a cover of it may be made on: the owner, which the route
// prefers, at the priority given, and another 8 lower.
func srcClip(t *testing.T, f *gatewayFixture, key *SunoAPIKey, ownerPriority int) (owner, other *SunoAccount) {
	t.Helper()
	ctx := context.Background()
	owner = f.addAccount(t, "owner", ownerPriority, "tok-owner")
	other = f.addAccount(t, "other", ownerPriority+8, "tok-other")
	if err := f.resRepo.UpsertMany(ctx, []SunoResource{{
		ResourceType: SunoResourceClip, ResourceID: "src-1", AccountID: owner.ID, APIKeyID: key.ID,
	}}); err != nil {
		t.Fatal(err)
	}
	return owner, other
}

// askedBy makes the driver answer every request with a made clip, keeping
// which accounts it was asked of, in order.
func askedBy(f *gatewayFixture) *[]uuid.UUID {
	asked := &[]uuid.UUID{}
	f.driver.fn = func(_ context.Context, req SunoUpstreamRequest) (*SunoUpstreamResponse, error) {
		*asked = append(*asked, req.Account.ID)
		return &SunoUpstreamResponse{StatusCode: http.StatusOK, Body: []byte(`{"id":"new-clip","status":"submitted"}`)}, nil
	}
	return asked
}

// coverOf is a cover of "src-1", a route that prefers the clip's owner.
func coverOf(f *gatewayFixture, rawKey string) *SunoGatewayResponse {
	return f.uc.Handle(context.Background(), SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio/src-1/covers",
		Body:        []byte(`{"style":"jazz"}`),
		BearerToken: rawKey,
		Route: &SunoGatewayRoute{
			Operation:       "cover",
			Capability:      SunoCapAudio,
			AffinityMode:    AffinityPreferred,
			AffinityType:    SunoResourceClip,
			AffinityID:      "src-1",
			EmitsType:       SunoResourceClip,
			TracksAsyncClip: true,
		},
	})
}

// A route that prefers the clip's owner, as a cover, an extension, a mashup
// or a rework does, takes it first when it may be scheduled, and goes
// elsewhere when it may not. The owner used to be taken so long as it was
// active: a clip whose owner was cooling down kept being sent there, each
// 429 pushing the cooldown further.
func TestAPreferredOwnerIsTakenOnlyWhenItMayBeScheduled(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name string
		idle func(t *testing.T, f *gatewayFixture, owner *SunoAccount)
	}{
		{"cooling down after a 429", func(t *testing.T, f *gatewayFixture, owner *SunoAccount) {
			if err := f.accRepo.SetCooldown(ctx, owner.ID, time.Now().Add(time.Minute), cooldownRateLimited); err != nil {
				t.Fatal(err)
			}
		}},
		{"cooling down for want of credits", func(t *testing.T, f *gatewayFixture, owner *SunoAccount) {
			if err := f.accRepo.SetCooldown(ctx, owner.ID, time.Now().Add(time.Minute), cooldownOutOfCredits); err != nil {
				t.Fatal(err)
			}
		}},
		{"out of credits", func(t *testing.T, f *gatewayFixture, owner *SunoAccount) {
			if err := f.stateRepo.SetBillingCache(ctx, owner.ID, &SunoAccountCachedBilling{Billing: &SunoAccountBilling{Credits: 0}}, time.Minute); err != nil {
				t.Fatal(err)
			}
		}},
		{"on a plan without the operation", func(t *testing.T, f *gatewayFixture, owner *SunoAccount) {
			if err := f.stateRepo.MarkOperationUnsupported(ctx, owner.ID, "cover"); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newGatewayFixture()
			rawKey, key := f.addKey(t, "k1", SunoKeyBillingCalls, nil)
			// The owner has the highest priority: left to the pool alone,
			// it would be the first asked.
			owner, other := srcClip(t, f, key, 1)
			asked := askedBy(f)
			tc.idle(t, f, owner)

			if resp := coverOf(f, rawKey); resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d body = %s", resp.StatusCode, resp.Body)
			}
			if len(*asked) != 1 || (*asked)[0] != other.ID {
				t.Fatalf("accounts asked: %v; want only the other one, %s", *asked, other.Name)
			}
		})
	}
}

// When the owner may be scheduled it is the one asked, whatever the
// priorities say: that is what preferring it means.
func TestAPreferredOwnerGoesFirstWhenItMayBeScheduled(t *testing.T) {
	f := newGatewayFixture()
	rawKey, key := f.addKey(t, "k1", SunoKeyBillingCalls, nil)
	// Left to the pool, the owner would come last.
	owner, _ := srcClip(t, f, key, 9)
	asked := askedBy(f)

	if resp := coverOf(f, rawKey); resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body = %s", resp.StatusCode, resp.Body)
	}
	if len(*asked) != 1 || (*asked)[0] != owner.ID {
		t.Fatalf("accounts asked: %v; want the owner, %s", *asked, owner.Name)
	}
}

// With nowhere else for the request to go, it is refused rather than sent
// to an owner that may not be scheduled.
func TestAPreferredOwnerIsNotForcedWhenNothingElseCanTakeTheRequest(t *testing.T) {
	f := newGatewayFixture()
	rawKey, key := f.addKey(t, "k1", SunoKeyBillingCalls, nil)
	owner := f.addAccount(t, "owner", 1, "tok-owner")
	ctx := context.Background()
	if err := f.resRepo.UpsertMany(ctx, []SunoResource{{
		ResourceType: SunoResourceClip, ResourceID: "src-1", AccountID: owner.ID, APIKeyID: key.ID,
	}}); err != nil {
		t.Fatal(err)
	}
	if err := f.accRepo.SetCooldown(ctx, owner.ID, time.Now().Add(time.Minute), cooldownRateLimited); err != nil {
		t.Fatal(err)
	}
	asked := askedBy(f)

	resp := coverOf(f, rawKey)
	if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(resp.Body), "no_eligible_account") {
		t.Fatalf("status = %d body = %s; want 503 no_eligible_account", resp.StatusCode, resp.Body)
	}
	if len(*asked) != 0 {
		t.Fatalf("accounts asked: %v; the owner was sent the request while cooling down", *asked)
	}
}

// A key bound to a group does not reach an account outside it by working
// from that account's clip.
func TestAPreferredOwnerOutsideTheKeysGroupIsNotUsed(t *testing.T) {
	f := newGatewayFixture()
	rawKey, key := f.addKey(t, "k1", SunoKeyBillingCalls, nil)
	group := uuid.New()
	f.keyRepo.mu.Lock()
	f.keyRepo.keys[key.ID].GroupID = &group
	f.keyRepo.mu.Unlock()

	ctx := context.Background()
	owner, err := f.accRepo.Create(ctx, &SunoAccount{
		Name: "owner", AuthType: SunoAuthTypeOAuth, Status: SunoAccountStatusActive, Priority: 1, Weight: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	other, err := f.accRepo.Create(ctx, &SunoAccount{
		Name: "other", AuthType: SunoAuthTypeOAuth, Status: SunoAccountStatusActive, Priority: 9, Weight: 1, GroupID: &group,
	})
	if err != nil {
		t.Fatal(err)
	}
	f.tokens.tokens[owner.ID], f.tokens.tokens[other.ID] = "tok-owner", "tok-other"
	if err := f.resRepo.UpsertMany(ctx, []SunoResource{{
		ResourceType: SunoResourceClip, ResourceID: "src-1", AccountID: owner.ID, APIKeyID: key.ID,
	}}); err != nil {
		t.Fatal(err)
	}
	asked := askedBy(f)

	if resp := coverOf(f, rawKey); resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body = %s", resp.StatusCode, resp.Body)
	}
	if len(*asked) != 1 || (*asked)[0] != other.ID {
		t.Fatalf("accounts asked: %v; want only the one in the key's group", *asked)
	}
}

// What needs the owner, as transcribing a clip to MIDI does, asks for it all
// the same while it is cooling down: nothing else can do it, and the
// cooldown may be for a fault that costs this operation nothing.
func TestARequiredOwnerIsAskedForAllTheSame(t *testing.T) {
	f := newGatewayFixture()
	rawKey, key := f.addKey(t, "k1", SunoKeyBillingCalls, nil)
	owner, _ := srcClip(t, f, key, 1)
	ctx := context.Background()
	if err := f.accRepo.SetCooldown(ctx, owner.ID, time.Now().Add(time.Minute), cooldownOutOfCredits); err != nil {
		t.Fatal(err)
	}
	asked := askedBy(f)

	resp := f.uc.Handle(ctx, SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio/src-1/midi",
		BearerToken: rawKey,
		Route: &SunoGatewayRoute{
			Operation:    "midi",
			Capability:   SunoCapAudio,
			AffinityMode: AffinityRequired,
			AffinityType: SunoResourceClip,
			AffinityID:   "src-1",
		},
	})
	if resp.StatusCode != http.StatusOK || len(*asked) != 1 || (*asked)[0] != owner.ID {
		t.Fatalf("status = %d, accounts asked: %v; want the owner, %s", resp.StatusCode, *asked, owner.Name)
	}
}

// A cover submitted in the background is put on another account the same
// way.
func TestAnAsyncCoverOfACoolingOwnersClipIsMadeElsewhere(t *testing.T) {
	f := newGatewayFixture()
	rawKey, key := f.addKey(t, "k1", SunoKeyBillingCalls, nil)
	owner, other := srcClip(t, f, key, 1)
	clipRepo := newMemSunoClipRepo()
	taskRepo := newMemSunoTaskRepo()
	queue := &memSunoClipQueue{}
	f.uc.pipeline = NewSunoClipPipelineUsecase(clipRepo, taskRepo, queue, newMemObjectStore(), f.accRepo, f.tokens, nil, []SunoDriver{f.driver})
	ctx := context.Background()
	if err := f.accRepo.SetCooldown(ctx, owner.ID, time.Now().Add(time.Minute), cooldownRateLimited); err != nil {
		t.Fatal(err)
	}
	asked := askedBy(f)

	if resp := coverOf(f, rawKey); resp.StatusCode != http.StatusOK || len(queue.submits) != 1 {
		t.Fatalf("status = %d body = %s, submits = %d; want the cover queued", resp.StatusCode, resp.Body, len(queue.submits))
	}
	if err := f.uc.SubmitClip(ctx, queue.submits[0]); err != nil {
		t.Fatalf("SubmitClip: %v", err)
	}
	if len(*asked) != 1 || (*asked)[0] != other.ID {
		t.Fatalf("accounts asked: %v; want only the other one, %s", *asked, other.Name)
	}
}
