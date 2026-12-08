package data

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/conf"

	"github.com/google/uuid"
)

type fakeOAuthClient struct {
	refresh func(ctx context.Context, proxyChain biz.ProxyChain, refreshToken, sessionID, clerkVersion string) (*biz.SunoOAuthTokenSet, error)
}

func (f *fakeOAuthClient) RefreshSession(ctx context.Context, proxyChain biz.ProxyChain, refreshToken, sessionID, clerkVersion string) (*biz.SunoOAuthTokenSet, error) {
	return f.refresh(ctx, proxyChain, refreshToken, sessionID, clerkVersion)
}

func (f *fakeOAuthClient) GetBilling(context.Context, biz.ProxyChain, string, uuid.UUID) (*biz.SunoOAuthBilling, error) {
	return &biz.SunoOAuthBilling{Tier: biz.SunoTierPro}, nil
}

// Two replicas of the service want a session refreshed at the same time.
// Clerk is asked once: the first takes the right to and the second takes
// the first's JWT from the cache both share.
func TestOneSessionRefreshAtATimeAcrossReplicasIntegration(t *testing.T) {
	d := newIntegrationData(t)
	ctx := context.Background()
	repo := NewSunoAccountRepo(d)
	state := NewSunoAccountStateRepo(d)

	var (
		clerkCalls atomic.Int32
		hold       atomic.Bool
		asked      = make(chan struct{}, 8)
	)
	letClerkAnswer := make(chan struct{})
	oauth := &fakeOAuthClient{refresh: func(_ context.Context, _ biz.ProxyChain, _, sessionID, _ string) (*biz.SunoOAuthTokenSet, error) {
		n := clerkCalls.Add(1)
		if hold.Load() {
			asked <- struct{}{}
			<-letClerkAnswer
		}
		return &biz.SunoOAuthTokenSet{
			AccessToken: fmt.Sprintf("jwt_%d", n), SessionID: sessionID, ExpiresAt: time.Now().Add(2 * time.Minute).UTC(),
		}, nil
	}}
	newReplica := func() *biz.SunoAccountUsecase {
		t.Helper()
		uc, err := biz.NewSunoAccountUsecase(repo, state, oauth, nil, &conf.Auth{SecretKey: strings.Repeat("k", 32)})
		if err != nil {
			t.Fatal(err)
		}
		return uc
	}
	first, second := newReplica(), newReplica()

	admin := biz.WithPrincipal(ctx, &biz.Principal{
		User:   &biz.User{ID: uuid.Must(uuid.NewV7()), Status: biz.UserActive},
		Access: &biz.Access{IsSuper: true},
	})
	acc, err := first.ImportAccount(admin, biz.SunoAccountImportInput{
		Credentials: biz.SunoCredentialsInput{AuthType: biz.SunoAuthTypeOAuth, OAuthRefreshToken: "clerk_refresh", OAuthSessionID: "sess_1"},
	})
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	// The import's JWT is dropped, so that both replicas have to refresh.
	if err := state.DeleteOAuthJWT(ctx, acc.ID); err != nil {
		t.Fatal(err)
	}
	clerkCalls.Store(0)
	hold.Store(true)

	type answer struct {
		token string
		err   error
	}
	results := make(chan answer, 2)
	go func() {
		token, _, err := first.AccessToken(ctx, acc.ID)
		results <- answer{token, err}
	}()
	// The first is in Clerk before the second starts waiting.
	select {
	case <-asked:
	case <-time.After(5 * time.Second):
		t.Fatal("the first replica never reached Clerk")
	}
	go func() {
		token, _, err := second.AccessToken(ctx, acc.ID)
		results <- answer{token, err}
	}()
	time.Sleep(3 * 250 * time.Millisecond)
	if clerkCalls.Load() != 1 {
		t.Fatalf("Clerk was asked %d times while the first held the right; the second should have been waiting", clerkCalls.Load())
	}
	close(letClerkAnswer)

	tokens := map[string]bool{}
	for range 2 {
		select {
		case a := <-results:
			if a.err != nil {
				t.Fatalf("AccessToken: %v", a.err)
			}
			tokens[a.token] = true
		case <-time.After(10 * time.Second):
			t.Fatal("a replica's refresh did not finish")
		}
	}
	if clerkCalls.Load() != 1 || len(tokens) != 1 {
		t.Fatalf("Clerk was asked %d times and the replicas hold %v; want one refresh, one JWT for both", clerkCalls.Load(), tokens)
	}
	if held := d.rdb.Exists(ctx, redisKey("suno_refresh_lock", acc.ID.String())).Val(); held != 0 {
		t.Fatal("the right to refresh was not given back")
	}
}
