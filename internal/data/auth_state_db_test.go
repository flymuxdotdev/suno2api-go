package data

import (
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/conf"

	"github.com/google/uuid"
)

func localTestData(t *testing.T, path string) (*Data, func()) {
	t.Helper()
	d, closeDB, err := NewData(&conf.Data{Database: &conf.Data_Database{Driver: "sqlite", Source: path, AutoMigrate: true}, Redis: &conf.Data_Redis{Mode: "standalone", Addrs: []string{""}}})
	if err != nil {
		t.Fatal(err)
	}
	cleanup := sync.OnceFunc(closeDB)
	t.Cleanup(cleanup)
	if d.rdb != nil || NewHealthRepo(d).PingRedis(t.Context()) != nil {
		t.Fatal("redis enabled")
	}
	return d, cleanup
}

func TestDBAuthRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth.db")
	d, closeDB := localTestData(t, path)
	s := NewAuthStateRepo(d)
	exerciseAuthState(t, s)
	ctx := t.Context()
	id := uuid.New()
	token, err := s.CreateSession(ctx, id, "", "", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	link, err := s.IssueEmailToken(ctx, biz.EmailVerifyToken, id, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	closeDB()
	d, _ = localTestData(t, path)
	s = NewAuthStateRepo(d)
	if v, err := s.GetSession(ctx, token, time.Hour); err != nil || v == nil || v.UserID != id {
		t.Fatalf("session %v %v", v, err)
	}
	var winners atomic.Int32
	var wg sync.WaitGroup
	for range 24 {
		wg.Go(func() {
			got, err := s.ConsumeEmailToken(ctx, biz.EmailVerifyToken, link)
			if err != nil {
				t.Error(err)
			}
			if got == id {
				winners.Add(1)
			}
		})
	}
	wg.Wait()
	if winners.Load() != 1 {
		t.Fatalf("consumed %d times", winners.Load())
	}
	_, version, _ := s.CachedAccess(ctx, id)
	_ = s.CacheAccess(ctx, id, version, &biz.Access{IsSuper: true})
	if got, _, _ := s.CachedAccess(ctx, id); got != nil {
		t.Fatal("local access reuse")
	}
}

func TestDBAuthSlidingAndRevocation(t *testing.T) {
	d, _ := localTestData(t, ":memory:")
	now := time.Now().Truncate(time.Second)
	s := &dbAuth{memoryState: newMemoryState(func() time.Time { return now }), data: d}
	ctx := t.Context()
	hit := func(want bool) {
		t.Helper()
		if ok, err := s.Hit(ctx, "x", "a", 1, time.Minute); err != nil || ok != want {
			t.Fatal(ok, err)
		}
	}
	hit(true)
	now = now.Add(50 * time.Second)
	hit(false)
	now = now.Add(10 * time.Second)
	hit(true)
	_ = s.ResetHits(ctx, "x", "a")
	hit(true)
	login := &biz.OIDCLogin{Nonce: "a"}
	_ = s.SaveOIDCLogin(ctx, "key", login, time.Minute)
	login.Nonce = "b"
	if got, _ := s.TakeOIDCLogin(ctx, "key"); got == nil || got.Nonce != "a" {
		t.Fatal(got)
	}
	if got, _ := s.TakeOIDCLogin(ctx, "key"); got != nil {
		t.Fatal("replayed")
	}
	_ = s.SaveOIDCLogin(ctx, "key", login, time.Second)
	now = now.Add(time.Second)
	if got, _ := s.TakeOIDCLogin(ctx, "key"); got != nil {
		t.Fatal("expired")
	}
	id := uuid.New()
	token, err := s.CreateSession(ctx, id, "", "", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(30 * time.Minute)
	v, err := s.GetSession(ctx, token, time.Hour)
	if err != nil || v == nil || v.Renewed {
		t.Fatal(v, err)
	}
	now = now.Add(time.Second)
	v, err = s.GetSession(ctx, token, time.Hour)
	if err != nil || v == nil || !v.Renewed {
		t.Fatal(v, err)
	}
	now = now.Add(45 * time.Minute)
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			if _, err := s.GetSession(ctx, token, time.Hour); err != nil {
				t.Error(err)
			}
		})
	}
	if err := s.RevokeSession(ctx, v); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	if got, err := s.GetSession(ctx, token, time.Hour); got != nil || err != nil {
		t.Fatal(got, err)
	}
	token, _ = s.CreateSession(ctx, id, "", "", 60*24*time.Hour)
	now = now.Add(29 * 24 * time.Hour)
	if got, _ := s.GetSession(ctx, token, maxSessionLifetime); got == nil || got.Renewed {
		t.Fatal(got)
	}
	now = now.Add(24 * time.Hour)
	if got, _ := s.GetSession(ctx, token, maxSessionLifetime); got != nil {
		t.Fatal(got)
	}
	if n, err := s.PruneSessionIndexes(ctx); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	link, _ := s.IssueEmailToken(ctx, biz.EmailVerifyToken, id, time.Hour)
	if err := s.RevokeEmailTokens(ctx, biz.EmailVerifyToken, id, time.Hour); err != nil {
		t.Fatal(err)
	}
	if got, err := s.ConsumeEmailToken(ctx, biz.EmailVerifyToken, link); got != uuid.Nil || err != nil {
		t.Fatal(got, err)
	}
}
