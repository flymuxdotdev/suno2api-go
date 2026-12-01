package biz

import (
	"context"
	"maps"
	"strings"
	"sync"
	"time"

	"github.com/go-kratos/kratos/v3/log"
)

const (
	settingSunoModelMapping      = "suno_model_mapping"
	sunoModelMappingCacheTTL     = 5 * time.Second
	sunoModelMappingErrorBackoff = 5 * time.Second
)

// SunoModelMappingSource returns the live global model rewrite rules for
// callers that support runtime hot-reload across replicas.
type SunoModelMappingSource interface {
	Current(ctx context.Context) map[string]string
}

// StaticSunoModelMapping wraps a fixed mapping as a SunoModelMappingSource.
type StaticSunoModelMapping struct {
	Mapping map[string]string
}

func (s StaticSunoModelMapping) Current(context.Context) map[string]string {
	return s.Mapping
}

// SunoModelMappingStore reads global model mapping rules from SettingRepo with
// a short in-process cache so hot paths do not query Postgres on every call
// while changes made on any replica propagate within seconds.
type SunoModelMappingStore struct {
	repo SettingRepo
	ttl  time.Duration
	now  func() time.Time

	mu        sync.RWMutex
	cached    map[string]string
	hasCached bool
	expiresAt time.Time
}

// NewSunoModelMappingStore creates a live SunoModelMappingStore backed by repo.
func NewSunoModelMappingStore(repo SettingRepo) *SunoModelMappingStore {
	return &SunoModelMappingStore{
		repo: repo,
		ttl:  sunoModelMappingCacheTTL,
		now:  time.Now,
	}
}

// Current returns the currently active global model mapping, falling back to
// an empty map if nothing has been saved or if loading fails.
func (s *SunoModelMappingStore) Current(ctx context.Context) map[string]string {
	if s == nil || s.repo == nil {
		return nil
	}
	now := s.now()
	s.mu.RLock()
	if !s.expiresAt.IsZero() && now.Before(s.expiresAt) {
		val := s.cached
		s.mu.RUnlock()
		return val
	}
	s.mu.RUnlock()

	loaded, err := loadSunoModelMapping(ctx, s.repo)
	if err != nil {
		log.Warn("load suno model mapping failed; using cached/empty", "err", err)
		backoff := min(s.ttl, sunoModelMappingErrorBackoff)
		s.mu.Lock()
		val := s.cached
		if !s.hasCached {
			s.cached = nil
			s.hasCached = true
		}
		s.expiresAt = now.Add(backoff)
		s.mu.Unlock()
		return val
	}

	s.mu.Lock()
	s.cached = loaded
	s.hasCached = true
	s.expiresAt = now.Add(s.ttl)
	s.mu.Unlock()
	return loaded
}

// Invalidate drops the local cache so the next read loads fresh settings.
func (s *SunoModelMappingStore) Invalidate() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.expiresAt = time.Time{}
	s.mu.Unlock()
}

type storedSunoModelMapping struct {
	ModelMapping map[string]string `json:"model_mapping,omitempty"`
}

func loadSunoModelMapping(ctx context.Context, repo SettingRepo) (map[string]string, error) {
	if repo == nil {
		return nil, nil
	}
	var stored storedSunoModelMapping
	ok, err := repo.Load(ctx, settingSunoModelMapping, &stored)
	if err != nil {
		return nil, err
	}
	if !ok || len(stored.ModelMapping) == 0 {
		return nil, nil
	}
	clean, err := ValidateAndNormalizeModelMapping(stored.ModelMapping)
	if err != nil {
		log.Warn("stored suno model mapping invalid; ignoring", "err", err)
		return nil, nil
	}
	return clean, nil
}

// ApplyGlobalModelMapping applies gateway-wide pure-rewrite model mapping rules
// to a route's requestedModel and defaultStudioMV. Unlike account-level
// model_mapping, global rules never act as a whitelist: unmatched models are
// returned unchanged.
func ApplyGlobalModelMapping(mapping map[string]string, requestedModel, defaultStudioMV string) (mappedModel, mappedStudioMV string) {
	req := strings.TrimSpace(requestedModel)
	defMV := strings.TrimSpace(defaultStudioMV)
	if len(mapping) == 0 || (req == "" && defMV == "") {
		return req, defMV
	}
	if defMV == "" {
		defMV = StudioModelFor(req)
	}
	for _, cand := range mappingLookupCandidates(req, defMV) {
		if target, ok := matchModelMapping(mapping, cand); ok {
			t := strings.TrimSpace(target)
			return t, studioModelForMappingTarget(t)
		}
	}
	return req, defMV
}

// SunoModelMapping returns the saved global model mapping rules.
func (uc *SettingUsecase) SunoModelMapping(ctx context.Context) (map[string]string, error) {
	if _, err := Require(ctx, PermSettingRead); err != nil {
		return nil, err
	}
	m, err := loadSunoModelMapping(ctx, uc.settings)
	if err != nil {
		return nil, err
	}
	if len(m) == 0 {
		return map[string]string{}, nil
	}
	return maps.Clone(m), nil
}

// SaveSunoModelMapping validates and saves the global model mapping rules.
func (uc *SettingUsecase) SaveSunoModelMapping(ctx context.Context, in map[string]string) (map[string]string, error) {
	if _, err := Require(ctx, PermSettingUpdate); err != nil {
		return nil, err
	}
	clean, err := ValidateAndNormalizeModelMapping(in)
	if err != nil {
		return nil, err
	}
	if err := uc.settings.Save(ctx, settingSunoModelMapping, storedSunoModelMapping{ModelMapping: clean}); err != nil {
		return nil, err
	}
	if uc.modelMappingStore != nil {
		uc.modelMappingStore.Invalidate()
	}
	if len(clean) == 0 {
		return map[string]string{}, nil
	}
	return maps.Clone(clean), nil
}
