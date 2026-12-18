package data

import (
	"context"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/pkg/secure"

	"github.com/google/uuid"
)

// The full memory implementation is only used for contract tests. Production
// always uses durable mappings for sessions and email credentials.
type memoryCredentials struct {
	*memoryAuth
	sessions map[string]memorySession
	tokens   map[string]memoryEmail
}

type memorySession struct {
	id               uuid.UUID
	created, expires time.Time
	ip, agent        string
}

type memoryEmail struct {
	kind    biz.EmailTokenKind
	user    uuid.UUID
	expires time.Time
}

func (s *memoryCredentials) CreateSession(_ context.Context, id uuid.UUID, ip, ua string, ttl time.Duration) (string, error) {
	token := secure.NewToken()
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.clock()
	s.sessions[secure.HashToken(token)] = memorySession{id, now, now.Add(effectiveSessionTTL(ttl, maxSessionLifetime)), ip, ua[:min(len(ua), 256)]}
	return token, nil
}

func (s *memoryCredentials) GetSession(_ context.Context, token string, ttl time.Duration) (*biz.Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	hash := secure.HashToken(token)
	row := s.sessions[hash]
	now := s.clock()
	decision := evaluateSessionExpiry(row.created.Unix(), row.expires.Sub(now), effectiveSessionTTL(ttl, maxSessionLifetime), maxSessionLifetime, now)
	if decision.expired || !now.Before(row.expires) {
		delete(s.sessions, hash)
		return nil, nil
	}
	if d := max(decision.renewTTL, decision.clampTTL); d > 0 {
		row.expires = now.Add(d)
		s.sessions[hash] = row
	}
	return &biz.Session{UserID: row.id, TokenHash: hash, Renewed: decision.renewTTL > 0}, nil
}

func (s *memoryCredentials) RevokeSession(_ context.Context, v *biz.Session) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.sessions, v.TokenHash)
	return nil
}

func (s *memoryCredentials) RevokeSessions(_ context.Context, id uuid.UUID, keep string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for hash, v := range s.sessions {
		if v.id == id && hash != keep {
			delete(s.sessions, hash)
		}
	}
	return nil
}

func (s *memoryCredentials) PruneSessionIndexes(context.Context) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(s.sessions)
	for hash, v := range s.sessions {
		if !s.clock().Before(v.expires) {
			delete(s.sessions, hash)
		}
	}
	return n - len(s.sessions), nil
}

func (s *memoryCredentials) IssueEmailToken(_ context.Context, kind biz.EmailTokenKind, id uuid.UUID, ttl time.Duration) (string, error) {
	token := secure.NewToken()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tokens[secure.HashToken(token)] = memoryEmail{kind, id, s.clock().Add(ttl)}
	return token, nil
}

func (s *memoryCredentials) ConsumeEmailToken(_ context.Context, kind biz.EmailTokenKind, token string) (uuid.UUID, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	hash := secure.HashToken(token)
	row := s.tokens[hash]
	if row.kind != kind {
		return uuid.Nil, nil
	}
	delete(s.tokens, hash)
	if !s.clock().Before(row.expires) {
		return uuid.Nil, nil
	}
	return row.user, nil
}

func (s *memoryCredentials) RevokeEmailTokens(_ context.Context, kind biz.EmailTokenKind, id uuid.UUID, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for hash, v := range s.tokens {
		if v.kind == kind && v.user == id {
			delete(s.tokens, hash)
		}
	}
	return nil
}

func TestMemoryAuthContract(t *testing.T) {
	exerciseAuthState(t, &memoryCredentials{&memoryAuth{memoryState: newMemoryState(time.Now)}, make(map[string]memorySession), make(map[string]memoryEmail)})
}

func TestMemoryAuth(t *testing.T) {
	now := time.Now()
	s := &memoryAuth{memoryState: newMemoryState(func() time.Time { return now })}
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
	_, v, _ := s.CachedAccess(ctx, id)
	a := &biz.Access{Permissions: []string{"x"}}
	_ = s.CacheAccess(ctx, id, v, a)
	a.Permissions[0] = "y"
	if got, _, _ := s.CachedAccess(ctx, id); got == nil || got.Permissions[0] != "x" {
		t.Fatal(got)
	}
	_ = s.InvalidateAccess(ctx, id)
	_ = s.CacheAccess(ctx, id, v, a)
	if got, _, _ := s.CachedAccess(ctx, id); got != nil {
		t.Fatal(got)
	}
	_, v, _ = s.CachedAccess(ctx, id)
	_ = s.InvalidateAllAccess(ctx)
	_ = s.CacheAccess(ctx, id, v, a)
	if got, _, _ := s.CachedAccess(ctx, id); got != nil {
		t.Fatal(got)
	}
}
