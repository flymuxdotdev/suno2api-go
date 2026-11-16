package data

import (
	"context"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/aapeli/suno2api-go/internal/biz"
	"github.com/aapeli/suno2api-go/internal/conf"

	"github.com/google/uuid"
)

func TestNewRedisRejectsBadConfig(t *testing.T) {
	cases := map[string]*conf.Data_Redis{
		"unknown mode":                {Mode: "replicated", Addr: "x:1"},
		"standalone without addr":     {Mode: "standalone"},
		"sentinel without master":     {Mode: "sentinel", Addrs: []string{"x:1"}},
		"sentinel without sentinels":  {Mode: "sentinel", MasterName: "m", Addrs: []string{""}},
		"cluster without nodes":       {Mode: "cluster"},
		"cluster with a database num": {Mode: "cluster", Addrs: []string{"x:1"}, Db: 2},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := newRedis(context.Background(), c); err == nil {
				t.Fatal("newRedis accepted an invalid config")
			}
		})
	}
}

func TestSplitAddrs(t *testing.T) {
	// One environment variable can carry the whole list; an unset
	// placeholder leaves an empty entry.
	got := splitAddrs([]string{"a:1, b:2", "", "c:3"})
	if !slices.Equal(got, []string{"a:1", "b:2", "c:3"}) {
		t.Fatalf("splitAddrs = %v", got)
	}
}

// TestAuthStateInEveryRedisMode runs against the compose Redis services:
// `make redis-modes-up`, then SUNO2API_REDIS_MODES=1. In cluster mode a
// session key and its user's index live in different slots, so a MULTI
// over both fails with CROSSSLOT; this catches that.
func TestAuthStateInEveryRedisMode(t *testing.T) {
	if os.Getenv("SUNO2API_REDIS_MODES") != "1" {
		t.Skip("set SUNO2API_REDIS_MODES=1 after `make redis-modes-up`")
	}
	modes := map[string]*conf.Data_Redis{
		"standalone": {Mode: "standalone", Addr: "127.0.0.1:26379", Db: testRedisDB},
		"sentinel":   {Mode: "sentinel", Addrs: []string{"127.0.0.1:26392"}, MasterName: "suno2api"},
		"cluster":    {Mode: "cluster", Addrs: []string{"127.0.0.1:27001,127.0.0.1:27002"}},
	}
	for name, c := range modes {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			rdb, err := newRedis(ctx, c)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { rdb.Close() })
			exerciseAuthState(t, NewAuthStateRepo(&Data{rdb: rdb}, &conf.Auth{}))
		})
	}
}

func exerciseAuthState(t *testing.T, s biz.AuthStateRepo) {
	t.Helper()
	ctx := context.Background()
	user := uuid.New()

	tokens := make([]string, 5)
	for i := range tokens {
		tok, err := s.CreateSession(ctx, user, "127.0.0.1", "test")
		if err != nil {
			t.Fatal("CreateSession:", err)
		}
		tokens[i] = tok
	}
	keep, err := s.GetSession(ctx, tokens[0])
	if err != nil || keep == nil {
		t.Fatalf("GetSession = %v, %v", keep, err)
	}
	if err := s.RevokeSessions(ctx, user, keep.TokenHash); err != nil {
		t.Fatal("RevokeSessions:", err)
	}
	for _, tok := range tokens[1:] {
		if got, _ := s.GetSession(ctx, tok); got != nil {
			t.Fatal("a revoked session survived")
		}
	}
	if err := s.RevokeSession(ctx, keep); err != nil {
		t.Fatal("RevokeSession:", err)
	}
	if got, _ := s.GetSession(ctx, tokens[0]); got != nil {
		t.Fatal("RevokeSession left the session")
	}

	p, err := s.CreatePendingLogin(ctx, user)
	if err != nil {
		t.Fatal("CreatePendingLogin:", err)
	}
	if id, ok, err := s.PendingLogin(ctx, p, 5); id != user || !ok || err != nil {
		t.Fatalf("PendingLogin = %v %v %v", id, ok, err)
	}
	_ = s.DeletePendingLogin(ctx, p)

	ident := uuid.NewString()
	for range 2 {
		if ok, err := s.Hit(ctx, "modes", ident, 2, time.Minute); !ok || err != nil {
			t.Fatalf("Hit = %v, %v", ok, err)
		}
	}
	if ok, _ := s.Hit(ctx, "modes", ident, 2, time.Minute); ok {
		t.Fatal("the limit did not hold")
	}
	_ = s.ResetHits(ctx, "modes", ident)

	tok, _ := s.IssueEmailToken(ctx, biz.EmailVerifyToken, user, time.Minute)
	if id, err := s.ConsumeEmailToken(ctx, biz.EmailVerifyToken, tok); id != user || err != nil {
		t.Fatalf("ConsumeEmailToken = %v, %v", id, err)
	}
	if err := s.CacheAccess(ctx, user, &biz.Access{Permissions: []string{biz.PermUserRead}}); err != nil {
		t.Fatal(err)
	}
	if err := s.InvalidateAllAccess(ctx); err != nil {
		t.Fatal(err)
	}
	if a, err := s.CachedAccess(ctx, user); a != nil || err != nil {
		t.Fatalf("CachedAccess after invalidation = %v, %v", a, err)
	}
}
