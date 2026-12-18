package data

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/pkg/secure"

	"github.com/google/uuid"
)

type memoryAuth struct {
	*memoryState
	mu         sync.Mutex
	generation string
}

func (s *memoryAuth) SaveOIDCLogin(_ context.Context, state string, l *biz.OIDCLogin, ttl time.Duration) error {
	return s.put("oidc:"+secure.HashToken(state), *l, ttl)
}

func (s *memoryAuth) TakeOIDCLogin(_ context.Context, state string) (*biz.OIDCLogin, error) {
	v, ok := readState[biz.OIDCLogin](s.memoryState, "oidc:"+secure.HashToken(state), true)
	if !ok {
		return nil, nil
	}
	return &v, nil
}

func (s *memoryAuth) Hit(_ context.Context, scope, ident string, limit int, window time.Duration) (bool, error) {
	return s.increment("hits:"+scope+":"+ident, window) <= limit, nil
}

func (s *memoryAuth) ResetHits(_ context.Context, scope, ident string) error {
	return s.del("hits:" + scope + ":" + ident)
}

func (s *memoryAuth) version(id uuid.UUID) string {
	v, _ := readState[string](s.memoryState, "version:"+id.String(), false)
	return s.generation + ":" + v
}

func (s *memoryAuth) CachedAccess(_ context.Context, id uuid.UUID) (*biz.Access, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	version := s.version(id)
	a, ok := readState[biz.Access](s.memoryState, "access:"+id.String()+":"+version, false)
	if !ok {
		return nil, version, nil
	}
	a.Permissions = slices.Clone(a.Permissions)
	return &a, version, nil
}

func (s *memoryAuth) CacheAccess(_ context.Context, id uuid.UUID, version string, a *biz.Access) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if version != s.version(id) || a == nil {
		return nil
	}
	return s.put("access:"+id.String()+":"+version, biz.Access{IsSuper: a.IsSuper, Permissions: slices.Clone(a.Permissions)}, accessCacheTTL)
}

func (s *memoryAuth) InvalidateAccess(_ context.Context, id uuid.UUID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.put("version:"+id.String(), uuid.NewString(), 2*accessCacheTTL)
}

func (s *memoryAuth) InvalidateAllAccess(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.generation = uuid.NewString()
	return nil
}
