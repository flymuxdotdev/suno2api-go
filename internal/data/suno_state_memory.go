package data

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"

	"github.com/google/uuid"
)

type memorySuno struct{ *memoryState }

func (s *memorySuno) mark(key, item string, ttl time.Duration) error {
	s.change(key, func(e *stateEntry, now time.Time) {
		set, _ := e.value.(map[string]struct{})
		if set == nil {
			set = make(map[string]struct{})
		}
		set[item] = struct{}{}
		*e = stateEntry{set, now.Add(ttl)}
	})
	return nil
}

func (s *memorySuno) list(key string) (items []string, err error) {
	s.change(key, func(e *stateEntry, _ time.Time) {
		set, _ := e.value.(map[string]struct{})
		items = slices.Collect(maps.Keys(set))
	})
	slices.Sort(items)
	return
}

// A member has its own expiry. The outer key lives until the last one expires.
type timedMembers map[string]int64

func (s *memorySuno) members(key string, fn func(timedMembers, int64)) {
	s.change(key, func(e *stateEntry, now time.Time) {
		m, _ := e.value.(timedMembers)
		if m == nil {
			m = make(timedMembers)
		}
		ms := now.UnixMilli()
		for k, v := range m {
			if v <= ms {
				delete(m, k)
			}
		}
		fn(m, ms)
		if len(m) == 0 {
			e.value = nil
			return
		}
		var last int64
		for _, v := range m {
			last = max(last, v)
		}
		*e = stateEntry{m, time.UnixMilli(last)}
	})
}

func (s *memorySuno) slot(id uuid.UUID, limit int, member string, ttl time.Duration, resume bool) (bool, error) {
	if member == "" {
		return true, nil
	}
	ok := false
	s.members("slot:"+id.String(), func(m timedMembers, now int64) {
		old, found := m[member]
		if found && !resume || !found && limit > 0 && len(m) >= limit {
			return
		}
		m[member] = max(old, now+ttlMillis(ttl, sunoDefaultSlotTTL))
		ok = true
	})
	return ok, nil
}

func poolKey(group string) string {
	if group == "" {
		group = biz.PoolWaitKeyDefault
	}
	return "pool:" + group
}

func (s *memorySuno) wait(key, id string, ttl time.Duration) error {
	if id != "" {
		s.members(key, func(m timedMembers, now int64) { m[id] = now + ttlMillis(ttl, sunoDefaultWaitTTL) })
	}
	return nil
}

func (s *memorySuno) leave(key, id string) error {
	s.members(key, func(m timedMembers, _ int64) { delete(m, id) })
	return nil
}

func (s *memorySuno) GetOAuthJWT(ctx context.Context, accountID uuid.UUID) (string, time.Time, error) {
	v, _ := readState[cachedOAuthJWT](s.memoryState, "jwt:"+accountID.String(), false)
	return v.JWT, v.ExpiresAt, nil
}

func (s *memorySuno) SetOAuthJWT(ctx context.Context, accountID uuid.UUID, jwt string, expiresAt time.Time, ttl time.Duration) error {
	return s.put("jwt:"+accountID.String(), cachedOAuthJWT{jwt, expiresAt.UTC()}, ttl)
}

func (s *memorySuno) DeleteOAuthJWT(ctx context.Context, accountID uuid.UUID) error {
	return s.del("jwt:" + accountID.String())
}

func (s *memorySuno) GetBillingCache(ctx context.Context, accountID uuid.UUID) (*biz.SunoAccountCachedBilling, error) {
	raw, ok := readState[[]byte](s.memoryState, "billing:"+accountID.String(), false)
	if !ok {
		return nil, nil
	}
	var v *biz.SunoAccountCachedBilling
	err := json.Unmarshal(raw, &v)
	return v, err
}

func (s *memorySuno) SetBillingCache(ctx context.Context, accountID uuid.UUID, b *biz.SunoAccountCachedBilling, ttl time.Duration) error {
	raw, err := json.Marshal(b)
	if err != nil {
		return err
	}
	return s.put("billing:"+accountID.String(), raw, ttl)
}

func (s *memorySuno) DeleteBillingCache(ctx context.Context, accountID uuid.UUID) error {
	return s.del("billing:" + accountID.String())
}

func (s *memorySuno) GetBillingCaches(ctx context.Context, accountIDs []uuid.UUID) (map[uuid.UUID]*biz.SunoAccountCachedBilling, error) {
	out := make(map[uuid.UUID]*biz.SunoAccountCachedBilling)
	for _, id := range accountIDs {
		v, err := s.GetBillingCache(ctx, id)
		if err != nil {
			return nil, err
		}
		if v != nil {
			out[id] = v
		}
	}
	return out, nil
}

func (s *memorySuno) CountAuthFailure(ctx context.Context, accountID uuid.UUID, window time.Duration) (int, error) {
	return s.increment("fail:"+accountID.String(), window.Truncate(time.Second)), nil
}

func (s *memorySuno) ClearAuthFailure(ctx context.Context, accountID uuid.UUID) error {
	return s.del("fail:" + accountID.String())
}

func (s *memorySuno) MarkOperationUnsupported(ctx context.Context, accountID uuid.UUID, operation string) error {
	return s.mark("Operation:"+accountID.String(), operation, sunoUnsupportedOpTTL)
}

func (s *memorySuno) UnsupportedOperations(ctx context.Context, accountID uuid.UUID) ([]string, error) {
	return s.list("Operation:" + accountID.String())
}

func (s *memorySuno) ClearUnsupportedOperations(ctx context.Context, accountID uuid.UUID) error {
	return s.del("Operation:" + accountID.String())
}

func (s *memorySuno) MarkModelUnsupported(ctx context.Context, accountID uuid.UUID, studioModel string) error {
	return s.mark("Model:"+accountID.String(), studioModel, sunoUnsupportedModelTTL)
}

func (s *memorySuno) UnsupportedModels(ctx context.Context, accountID uuid.UUID) ([]string, error) {
	return s.list("Model:" + accountID.String())
}

func (s *memorySuno) ClearUnsupportedModels(ctx context.Context, accountID uuid.UUID) error {
	return s.del("Model:" + accountID.String())
}

func (s *memorySuno) AcquireRefreshLock(ctx context.Context, accountID uuid.UUID, ttl time.Duration) (string, error) {
	token := uuid.NewString()
	if !s.lock("refresh:"+accountID.String(), token, ttl, false) {
		return "", nil
	}
	return token, nil
}

func (s *memorySuno) ReleaseRefreshLock(ctx context.Context, accountID uuid.UUID, token string) error {
	return s.unlock("refresh:"+accountID.String(), token)
}

func (s *memorySuno) AcquireClipMigrateLock(ctx context.Context, sourceClipID string, ttl time.Duration) (string, error) {
	if ttl <= 0 {
		ttl = 2 * time.Minute
	}
	token := uuid.NewString()
	if !s.lock("clip_migrate:"+sourceClipID, token, ttl, false) {
		return "", nil
	}
	return token, nil
}

func (s *memorySuno) ReleaseClipMigrateLock(ctx context.Context, sourceClipID, token string) error {
	if token == "" {
		return nil
	}
	return s.unlock("clip_migrate:"+sourceClipID, token)
}

func (s *memorySuno) TryAcquireBillingHealThrottle(ctx context.Context, accountID uuid.UUID, ttl time.Duration) (bool, error) {
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	return s.lock("billing_heal:"+accountID.String(), "1", ttl, false), nil
}

func (s *memorySuno) SetWAVDownloadCooldown(ctx context.Context, accountID uuid.UUID, ttl time.Duration, reason string) error {
	if ttl <= 0 {
		ttl = sunoUnsupportedOpTTL
	}
	if reason == "" {
		reason = "wav_unavailable"
	}
	return s.put("cool:"+accountID.String(), reason, ttl)
}

func (s *memorySuno) IsWAVDownloadCooledDown(ctx context.Context, accountID uuid.UUID) (bool, string, error) {
	v, ok := readState[string](s.memoryState, "cool:"+accountID.String(), false)
	return ok, v, nil
}

func (s *memorySuno) MarkWAVLosslessUnavailable(ctx context.Context, clipID string, ttl time.Duration) error {
	if ttl <= 0 {
		ttl = 30 * time.Minute
	}
	return s.put("lossless:"+clipID, true, ttl)
}

func (s *memorySuno) IsWAVLosslessUnavailable(ctx context.Context, clipID string) (bool, error) {
	v, _ := readState[bool](s.memoryState, "lossless:"+clipID, false)
	return v, nil
}

func (s *memorySuno) SetWAVExportError(ctx context.Context, key string, state *biz.SunoWAVExportError, ttl time.Duration) error {
	if state == nil {
		return nil
	}
	if ttl <= 0 {
		ttl = time.Minute
	}
	return s.put("WAV:"+key, *state, ttl)
}

func (s *memorySuno) TakeWAVExportError(ctx context.Context, key string) (*biz.SunoWAVExportError, error) {
	v, ok := readState[biz.SunoWAVExportError](s.memoryState, "WAV:"+key, true)
	if !ok {
		return nil, nil
	}
	return &v, nil
}

func (s *memorySuno) SetMP3ExportError(ctx context.Context, key string, state *biz.SunoWAVExportError, ttl time.Duration) error {
	if state == nil {
		return nil
	}
	if ttl <= 0 {
		ttl = time.Minute
	}
	return s.put("MP3:"+key, *state, ttl)
}

func (s *memorySuno) TakeMP3ExportError(ctx context.Context, key string) (*biz.SunoWAVExportError, error) {
	v, ok := readState[biz.SunoWAVExportError](s.memoryState, "MP3:"+key, true)
	if !ok {
		return nil, nil
	}
	return &v, nil
}

func (s *memorySuno) AcquireAccountSlot(ctx context.Context, accountID uuid.UUID, maxConcurrency int, slotID string, ttl time.Duration) (bool, error) {
	return s.slot(accountID, maxConcurrency, slotID, ttl, false)
}

func (s *memorySuno) AcquireOrResumeAccountSlot(ctx context.Context, accountID uuid.UUID, maxConcurrency int, slotID string, ttl time.Duration) (bool, error) {
	return s.slot(accountID, maxConcurrency, slotID, ttl, true)
}

func (s *memorySuno) ReleaseAccountSlot(ctx context.Context, accountID uuid.UUID, slotID string) error {
	return s.leave("slot:"+accountID.String(), slotID)
}

func (s *memorySuno) GetAccountSlotCounts(ctx context.Context, accountIDs []uuid.UUID) (map[uuid.UUID]int, error) {
	out := make(map[uuid.UUID]int)
	for _, id := range accountIDs {
		s.members("slot:"+id.String(), func(m timedMembers, _ int64) { out[id] = len(m) })
	}
	return out, nil
}

func (s *memorySuno) ListAccountSlotMembers(ctx context.Context, accountIDs []uuid.UUID, limit int) (map[uuid.UUID][]string, error) {
	out := make(map[uuid.UUID][]string)
	for _, id := range accountIDs {
		var snapshot timedMembers
		s.members("slot:"+id.String(), func(m timedMembers, _ int64) { snapshot = maps.Clone(m) })
		if len(snapshot) == 0 {
			continue
		}
		ids := slices.Collect(maps.Keys(snapshot))
		slices.SortFunc(ids, func(a, b string) int {
			if snapshot[a] < snapshot[b] {
				return -1
			}
			if snapshot[a] > snapshot[b] {
				return 1
			}
			return strings.Compare(a, b)
		})
		if limit > 0 && len(ids) > limit {
			ids = ids[:limit]
		}
		out[id] = ids
	}
	return out, nil
}

func (s *memorySuno) EnterAccountWait(ctx context.Context, accountID uuid.UUID, taskID string, ttl time.Duration) error {
	return s.wait("wait:"+accountID.String(), taskID, ttl)
}

func (s *memorySuno) LeaveAccountWait(ctx context.Context, accountID uuid.UUID, taskID string) error {
	return s.leave("wait:"+accountID.String(), taskID)
}

func (s *memorySuno) GetAccountWaitCounts(ctx context.Context, accountIDs []uuid.UUID) (map[uuid.UUID]int, error) {
	out := make(map[uuid.UUID]int)
	for _, id := range accountIDs {
		s.members("wait:"+id.String(), func(m timedMembers, _ int64) { out[id] = len(m) })
	}
	return out, nil
}

func (s *memorySuno) EnterPoolWait(ctx context.Context, groupKey, taskID string, ttl time.Duration) error {
	return s.wait(poolKey(groupKey), taskID, ttl)
}

func (s *memorySuno) LeavePoolWait(ctx context.Context, groupKey, taskID string) error {
	return s.leave(poolKey(groupKey), taskID)
}

func (s *memorySuno) GetPoolWaitCounts(ctx context.Context, groupKeys []string) (map[string]int, error) {
	out := make(map[string]int)
	for _, id := range groupKeys {
		s.members(poolKey(id), func(m timedMembers, _ int64) { out[id] = len(m) })
	}
	return out, nil
}

func (s *memorySuno) AcquireTaskSubmitClaim(ctx context.Context, taskID uuid.UUID, ownerToken string, ttl time.Duration) (bool, error) {
	if taskID == uuid.Nil || ownerToken == "" {
		return true, nil
	}
	if ttl <= 0 {
		ttl = time.Minute
	}
	return s.lock("claim:"+taskID.String(), ownerToken, ttl, false), nil
}

func (s *memorySuno) RefreshTaskSubmitClaim(ctx context.Context, taskID uuid.UUID, ownerToken string, ttl time.Duration) (bool, error) {
	if taskID == uuid.Nil || ownerToken == "" {
		return true, nil
	}
	return s.lock("claim:"+taskID.String(), ownerToken, time.Duration(ttlMillis(ttl, time.Minute))*time.Millisecond, true), nil
}

func (s *memorySuno) ReleaseTaskSubmitClaim(ctx context.Context, taskID uuid.UUID, ownerToken string) error {
	if taskID == uuid.Nil || ownerToken == "" {
		return nil
	}
	return s.unlock("claim:"+taskID.String(), ownerToken)
}
