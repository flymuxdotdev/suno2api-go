package data

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

type sunoAccountStateRepo struct {
	data *Data
}

// NewSunoAccountStateRepo uses shared Redis or process-local account state.
func NewSunoAccountStateRepo(d *Data) biz.SunoAccountStateRepo {
	if d.rdb == nil {
		return &memorySuno{memoryState: d.local}
	}
	return &sunoAccountStateRepo{data: d}
}

func (s *sunoAccountStateRepo) rdb() redis.UniversalClient { return s.data.rdb }

func (s *sunoAccountStateRepo) billingCacheKey(id uuid.UUID) string {
	return redisKey("suno_billing", id.String())
}

func (s *sunoAccountStateRepo) oauthJWTKey(id uuid.UUID) string {
	return redisKey("suno_oauth_jwt", id.String())
}

type cachedOAuthJWT struct {
	JWT       string    `json:"jwt"`
	ExpiresAt time.Time `json:"expires_at"`
}

func (s *sunoAccountStateRepo) GetOAuthJWT(ctx context.Context, accountID uuid.UUID) (string, time.Time, error) {
	raw, err := s.rdb().Get(ctx, s.oauthJWTKey(accountID)).Bytes()
	if errors.Is(err, redis.Nil) {
		return "", time.Time{}, nil
	}
	if err != nil {
		return "", time.Time{}, err
	}
	var cached cachedOAuthJWT
	if err := json.Unmarshal(raw, &cached); err != nil {
		return "", time.Time{}, err
	}
	return cached.JWT, cached.ExpiresAt, nil
}

func (s *sunoAccountStateRepo) SetOAuthJWT(ctx context.Context, accountID uuid.UUID, jwt string, expiresAt time.Time, ttl time.Duration) error {
	raw, err := json.Marshal(cachedOAuthJWT{JWT: jwt, ExpiresAt: expiresAt.UTC()})
	if err != nil {
		return err
	}
	return s.rdb().Set(ctx, s.oauthJWTKey(accountID), raw, ttl).Err()
}

func (s *sunoAccountStateRepo) DeleteOAuthJWT(ctx context.Context, accountID uuid.UUID) error {
	return s.rdb().Del(ctx, s.oauthJWTKey(accountID)).Err()
}

func (s *sunoAccountStateRepo) GetBillingCache(ctx context.Context, accountID uuid.UUID) (*biz.SunoAccountCachedBilling, error) {
	raw, err := s.rdb().Get(ctx, s.billingCacheKey(accountID)).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var cached biz.SunoAccountCachedBilling
	if err := json.Unmarshal(raw, &cached); err != nil {
		return nil, err
	}
	return &cached, nil
}

func (s *sunoAccountStateRepo) SetBillingCache(ctx context.Context, accountID uuid.UUID, b *biz.SunoAccountCachedBilling, ttl time.Duration) error {
	raw, err := json.Marshal(b)
	if err != nil {
		return err
	}
	return s.rdb().Set(ctx, s.billingCacheKey(accountID), raw, ttl).Err()
}

func (s *sunoAccountStateRepo) DeleteBillingCache(ctx context.Context, accountID uuid.UUID) error {
	return s.rdb().Del(ctx, s.billingCacheKey(accountID)).Err()
}

func (s *sunoAccountStateRepo) GetBillingCaches(ctx context.Context, accountIDs []uuid.UUID) (map[uuid.UUID]*biz.SunoAccountCachedBilling, error) {
	out := make(map[uuid.UUID]*biz.SunoAccountCachedBilling, len(accountIDs))
	if len(accountIDs) == 0 {
		return out, nil
	}
	// One GET per key in a plain pipeline: the keys sit in different slots
	// of a cluster, so a multi-key command would not do.
	cmds, err := s.rdb().Pipelined(ctx, func(pipe redis.Pipeliner) error {
		for _, id := range accountIDs {
			pipe.Get(ctx, s.billingCacheKey(id))
		}
		return nil
	})
	if err != nil && !errors.Is(err, redis.Nil) {
		return nil, err
	}
	for i, cmd := range cmds {
		raw, cerr := cmd.(*redis.StringCmd).Bytes()
		if cerr != nil {
			continue
		}
		var cached biz.SunoAccountCachedBilling
		if json.Unmarshal(raw, &cached) == nil {
			out[accountIDs[i]] = &cached
		}
	}
	return out, nil
}

func (s *sunoAccountStateRepo) authFailureKey(id uuid.UUID) string {
	return redisKey("suno_auth_fail", id.String())
}

// countOnce runs a counter up and starts its life the first time, so that
// the window is counted from the first strike and not moved by the next.
var countOnce = redis.NewScript(`
local n = redis.call('INCR', KEYS[1])
if n == 1 then
	redis.call('EXPIRE', KEYS[1], ARGV[1])
end
return n
`)

func (s *sunoAccountStateRepo) CountAuthFailure(ctx context.Context, accountID uuid.UUID, window time.Duration) (int, error) {
	n, err := countOnce.Run(ctx, s.rdb(), []string{s.authFailureKey(accountID)}, int64(window.Seconds())).Int()
	return n, err
}

func (s *sunoAccountStateRepo) ClearAuthFailure(ctx context.Context, accountID uuid.UUID) error {
	return s.rdb().Del(ctx, s.authFailureKey(accountID)).Err()
}

func (s *sunoAccountStateRepo) unsupportedOpsKey(id uuid.UUID) string {
	return redisKey("suno_unsupported_op", id.String())
}

func (s *sunoAccountStateRepo) MarkOperationUnsupported(ctx context.Context, accountID uuid.UUID, operation string) error {
	key := s.unsupportedOpsKey(accountID)
	pipe := s.rdb().Pipeline()
	pipe.SAdd(ctx, key, operation)
	pipe.Expire(ctx, key, sunoUnsupportedOpTTL)
	_, err := pipe.Exec(ctx)
	return err
}

func (s *sunoAccountStateRepo) UnsupportedOperations(ctx context.Context, accountID uuid.UUID) ([]string, error) {
	return s.rdb().SMembers(ctx, s.unsupportedOpsKey(accountID)).Result()
}

func (s *sunoAccountStateRepo) ClearUnsupportedOperations(ctx context.Context, accountID uuid.UUID) error {
	return s.rdb().Del(ctx, s.unsupportedOpsKey(accountID)).Err()
}

func (s *sunoAccountStateRepo) unsupportedModelsKey(id uuid.UUID) string {
	return redisKey("suno_unsupported_model", id.String())
}

func (s *sunoAccountStateRepo) MarkModelUnsupported(ctx context.Context, accountID uuid.UUID, studioModel string) error {
	key := s.unsupportedModelsKey(accountID)
	pipe := s.rdb().Pipeline()
	pipe.SAdd(ctx, key, studioModel)
	pipe.Expire(ctx, key, sunoUnsupportedModelTTL)
	_, err := pipe.Exec(ctx)
	return err
}

func (s *sunoAccountStateRepo) UnsupportedModels(ctx context.Context, accountID uuid.UUID) ([]string, error) {
	return s.rdb().SMembers(ctx, s.unsupportedModelsKey(accountID)).Result()
}

func (s *sunoAccountStateRepo) ClearUnsupportedModels(ctx context.Context, accountID uuid.UUID) error {
	return s.rdb().Del(ctx, s.unsupportedModelsKey(accountID)).Err()
}

func (s *sunoAccountStateRepo) billingHealThrottleKey(id uuid.UUID) string {
	return redisKey("suno_billing_heal", id.String())
}

func (s *sunoAccountStateRepo) TryAcquireBillingHealThrottle(ctx context.Context, accountID uuid.UUID, ttl time.Duration) (bool, error) {
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	return s.rdb().SetNX(ctx, s.billingHealThrottleKey(accountID), "1", ttl).Result()
}

func (s *sunoAccountStateRepo) clipMigrateLockKey(sourceClipID string) string {
	return redisKey("suno_clip_migrate_lock", sourceClipID)
}

func (s *sunoAccountStateRepo) AcquireClipMigrateLock(ctx context.Context, sourceClipID string, ttl time.Duration) (string, error) {
	if ttl <= 0 {
		ttl = 2 * time.Minute
	}
	token := uuid.NewString()
	acquired, err := s.rdb().SetNX(ctx, s.clipMigrateLockKey(sourceClipID), token, ttl).Result()
	if err != nil || !acquired {
		return "", err
	}
	return token, nil
}

func (s *sunoAccountStateRepo) ReleaseClipMigrateLock(ctx context.Context, sourceClipID, token string) error {
	if token == "" {
		return nil
	}
	return releaseLockScript.Run(ctx, s.rdb(), []string{s.clipMigrateLockKey(sourceClipID)}, token).Err()
}

func (s *sunoAccountStateRepo) refreshLockKey(id uuid.UUID) string {
	return redisKey("suno_refresh_lock", id.String())
}

func (s *sunoAccountStateRepo) AcquireRefreshLock(ctx context.Context, accountID uuid.UUID, ttl time.Duration) (string, error) {
	// One key, so that it lands in one slot of a cluster. The value tells
	// the holder's right from the next one's.
	token := uuid.NewString()
	acquired, err := s.rdb().SetNX(ctx, s.refreshLockKey(accountID), token, ttl).Result()
	if err != nil || !acquired {
		return "", err
	}
	return token, nil
}

func (s *sunoAccountStateRepo) ReleaseRefreshLock(ctx context.Context, accountID uuid.UUID, token string) error {
	return releaseLockScript.Run(ctx, s.rdb(), []string{s.refreshLockKey(accountID)}, token).Err()
}

func (s *sunoAccountStateRepo) wavCooldownKey(id uuid.UUID) string {
	return redisKey("suno_wav_cooldown", id.String())
}

func (s *sunoAccountStateRepo) SetWAVDownloadCooldown(ctx context.Context, accountID uuid.UUID, ttl time.Duration, reason string) error {
	if ttl <= 0 {
		ttl = sunoUnsupportedOpTTL
	}
	if reason == "" {
		reason = "wav_unavailable"
	}
	return s.rdb().Set(ctx, s.wavCooldownKey(accountID), reason, ttl).Err()
}

func (s *sunoAccountStateRepo) IsWAVDownloadCooledDown(ctx context.Context, accountID uuid.UUID) (bool, string, error) {
	val, err := s.rdb().Get(ctx, s.wavCooldownKey(accountID)).Result()
	if errors.Is(err, redis.Nil) {
		return false, "", nil
	}
	if err != nil {
		return false, "", err
	}
	return true, val, nil
}

func (s *sunoAccountStateRepo) wavLosslessUnavailableKey(clipID string) string {
	return redisKey("suno_wav_lossless_unavailable", clipID)
}

func (s *sunoAccountStateRepo) MarkWAVLosslessUnavailable(ctx context.Context, clipID string, ttl time.Duration) error {
	if ttl <= 0 {
		ttl = 30 * time.Minute
	}
	return s.rdb().Set(ctx, s.wavLosslessUnavailableKey(clipID), "1", ttl).Err()
}

func (s *sunoAccountStateRepo) IsWAVLosslessUnavailable(ctx context.Context, clipID string) (bool, error) {
	n, err := s.rdb().Exists(ctx, s.wavLosslessUnavailableKey(clipID)).Result()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

func (s *sunoAccountStateRepo) wavErrorKey(key string) string {
	return redisKey("suno_wav_error", key)
}

func (s *sunoAccountStateRepo) SetWAVExportError(ctx context.Context, key string, state *biz.SunoWAVExportError, ttl time.Duration) error {
	if state == nil {
		return nil
	}
	if ttl <= 0 {
		ttl = time.Minute
	}
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	return s.rdb().Set(ctx, s.wavErrorKey(key), raw, ttl).Err()
}

func (s *sunoAccountStateRepo) TakeWAVExportError(ctx context.Context, key string) (*biz.SunoWAVExportError, error) {
	raw, err := s.rdb().GetDel(ctx, s.wavErrorKey(key)).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out biz.SunoWAVExportError
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *sunoAccountStateRepo) mp3ErrorKey(key string) string {
	return redisKey("suno_mp3_error", key)
}

func (s *sunoAccountStateRepo) SetMP3ExportError(ctx context.Context, key string, state *biz.SunoWAVExportError, ttl time.Duration) error {
	if state == nil {
		return nil
	}
	if ttl <= 0 {
		ttl = time.Minute
	}
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	return s.rdb().Set(ctx, s.mp3ErrorKey(key), raw, ttl).Err()
}

func (s *sunoAccountStateRepo) TakeMP3ExportError(ctx context.Context, key string) (*biz.SunoWAVExportError, error) {
	raw, err := s.rdb().GetDel(ctx, s.mp3ErrorKey(key)).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out biz.SunoWAVExportError
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// How long the gateway remembers an operation or model an account's plan does
// not offer at runtime.
const (
	sunoUnsupportedOpTTL    = 24 * time.Hour
	sunoUnsupportedModelTTL = 30 * time.Minute
	sunoDefaultSlotTTL      = 15 * time.Minute
	sunoDefaultWaitTTL      = time.Minute
)

func (s *sunoAccountStateRepo) accountSlotKey(id uuid.UUID) string {
	return redisKey("suno_acc_slot", id.String())
}

func (s *sunoAccountStateRepo) accountWaitKey(id uuid.UUID) string {
	return redisKey("suno_acc_wait", id.String())
}

func (s *sunoAccountStateRepo) poolWaitKey(groupKey string) string {
	if groupKey == "" {
		groupKey = biz.PoolWaitKeyDefault
	}
	return redisKey("suno_pool_wait", groupKey)
}

func (s *sunoAccountStateRepo) taskSubmitClaimKey(taskID uuid.UUID) string {
	return redisKey("suno_task_submit", taskID.String())
}

func (s *sunoAccountStateRepo) redisNowMs(ctx context.Context) int64 {
	if t, err := s.rdb().Time(ctx).Result(); err == nil && !t.IsZero() {
		return t.UnixMilli()
	}
	return time.Now().UnixMilli()
}

func ttlMillis(ttl, fallback time.Duration) int64 {
	if ttl <= 0 {
		ttl = fallback
	}
	ms := ttl.Milliseconds()
	if ms < 1000 {
		ms = 1000
	}
	return ms
}

// acquireAccountSlotScript atomically prunes expired leases on the owning Redis
// primary (scoring every member by its absolute expiry timestamp in ms), refuses
// duplicate live re-entry for the same slotID, checks maxConcurrency, and keeps
// the key's PEXPIRE at least as long as the longest live member's expiry.
var acquireAccountSlotScript = redis.NewScript(`
redis.replicate_commands()
local key = KEYS[1]
local maxConcurrency = tonumber(ARGV[1])
local ttlMs = tonumber(ARGV[2])
local slotID = ARGV[3]
local allowResume = tonumber(ARGV[4]) or 0

local t = redis.call('TIME')
local nowMs = tonumber(t[1]) * 1000 + math.floor(tonumber(t[2]) / 1000)
redis.call('ZREMRANGEBYSCORE', key, '-inf', nowMs)

local existing = redis.call('ZSCORE', key, slotID)
if existing ~= false then
	if allowResume ~= 1 then
		return 0
	end
	local expMs = nowMs + ttlMs
	local curExp = tonumber(existing) or 0
	if curExp > expMs then
		expMs = curExp
	end
	redis.call('ZADD', key, expMs, slotID)
	local top = redis.call('ZREVRANGE', key, 0, 0, 'WITHSCORES')
	local maxExp = expMs
	if #top >= 2 then
		local topScore = tonumber(top[2])
		if topScore and topScore > maxExp then
			maxExp = topScore
		end
	end
	local keyTTL = maxExp - nowMs
	if keyTTL < 1000 then
		keyTTL = 1000
	end
	redis.call('PEXPIRE', key, keyTTL)
	return 1
end

if maxConcurrency <= 0 or redis.call('ZCARD', key) < maxConcurrency then
	local expMs = nowMs + ttlMs
	redis.call('ZADD', key, expMs, slotID)
	local top = redis.call('ZREVRANGE', key, 0, 0, 'WITHSCORES')
	local maxExp = expMs
	if #top >= 2 then
		local topScore = tonumber(top[2])
		if topScore and topScore > maxExp then
			maxExp = topScore
		end
	end
	local keyTTL = maxExp - nowMs
	if keyTTL < 1000 then
		keyTTL = 1000
	end
	redis.call('PEXPIRE', key, keyTTL)
	return 1
end

return 0
`)

// enterWaitScript records taskID with an absolute expiration score (nowMs + ttlMs)
// on the owning Redis primary and keeps key PEXPIRE >= max member expiry.
var enterWaitScript = redis.NewScript(`
redis.replicate_commands()
local key = KEYS[1]
local ttlMs = tonumber(ARGV[1])
local taskID = ARGV[2]

local t = redis.call('TIME')
local nowMs = tonumber(t[1]) * 1000 + math.floor(tonumber(t[2]) / 1000)
redis.call('ZREMRANGEBYSCORE', key, '-inf', nowMs)
local expMs = nowMs + ttlMs
redis.call('ZADD', key, expMs, taskID)
local top = redis.call('ZREVRANGE', key, 0, 0, 'WITHSCORES')
local maxExp = expMs
if #top >= 2 then
	local topScore = tonumber(top[2])
	if topScore and topScore > maxExp then
		maxExp = topScore
	end
end
local keyTTL = maxExp - nowMs
if keyTTL < 1000 then
	keyTTL = 1000
end
redis.call('PEXPIRE', key, keyTTL)
return 1
`)

var refreshTaskSubmitClaimScript = redis.NewScript(`
if redis.call('GET', KEYS[1]) == ARGV[1] then
	redis.call('PEXPIRE', KEYS[1], tonumber(ARGV[2]))
	return 1
end
return 0
`)

func (s *sunoAccountStateRepo) AcquireAccountSlot(ctx context.Context, accountID uuid.UUID, maxConcurrency int, slotID string, ttl time.Duration) (bool, error) {
	if slotID == "" {
		return true, nil
	}
	ms := ttlMillis(ttl, sunoDefaultSlotTTL)
	n, err := acquireAccountSlotScript.Run(ctx, s.rdb(), []string{s.accountSlotKey(accountID)}, maxConcurrency, ms, slotID, 0).Int()
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

func (s *sunoAccountStateRepo) AcquireOrResumeAccountSlot(ctx context.Context, accountID uuid.UUID, maxConcurrency int, slotID string, ttl time.Duration) (bool, error) {
	if slotID == "" {
		return true, nil
	}
	ms := ttlMillis(ttl, sunoDefaultSlotTTL)
	n, err := acquireAccountSlotScript.Run(ctx, s.rdb(), []string{s.accountSlotKey(accountID)}, maxConcurrency, ms, slotID, 1).Int()
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

func (s *sunoAccountStateRepo) ReleaseAccountSlot(ctx context.Context, accountID uuid.UUID, slotID string) error {
	if slotID == "" {
		return nil
	}
	return s.rdb().ZRem(ctx, s.accountSlotKey(accountID), slotID).Err()
}

func (s *sunoAccountStateRepo) GetAccountSlotCounts(ctx context.Context, accountIDs []uuid.UUID) (map[uuid.UUID]int, error) {
	out := make(map[uuid.UUID]int, len(accountIDs))
	if len(accountIDs) == 0 {
		return out, nil
	}
	minScore := "(" + strconv.FormatInt(s.redisNowMs(ctx), 10)
	cmds := make([]*redis.IntCmd, len(accountIDs))
	_, err := s.rdb().Pipelined(ctx, func(pipe redis.Pipeliner) error {
		for i, id := range accountIDs {
			cmds[i] = pipe.ZCount(ctx, s.accountSlotKey(id), minScore, "+inf")
		}
		return nil
	})
	if err != nil && !errors.Is(err, redis.Nil) {
		return nil, err
	}
	for i, cmd := range cmds {
		if n, cerr := cmd.Result(); cerr == nil {
			out[accountIDs[i]] = int(n)
		}
	}
	return out, nil
}

func (s *sunoAccountStateRepo) ListAccountSlotMembers(ctx context.Context, accountIDs []uuid.UUID, limit int) (map[uuid.UUID][]string, error) {
	out := make(map[uuid.UUID][]string, len(accountIDs))
	if len(accountIDs) == 0 {
		return out, nil
	}
	minScore := "(" + strconv.FormatInt(s.redisNowMs(ctx), 10)
	cmds := make([]*redis.StringSliceCmd, len(accountIDs))
	_, err := s.rdb().Pipelined(ctx, func(pipe redis.Pipeliner) error {
		for i, id := range accountIDs {
			q := &redis.ZRangeBy{
				Min: minScore,
				Max: "+inf",
			}
			if limit > 0 {
				q.Offset = 0
				q.Count = int64(limit)
			}
			cmds[i] = pipe.ZRangeByScore(ctx, s.accountSlotKey(id), q)
		}
		return nil
	})
	if err != nil && !errors.Is(err, redis.Nil) {
		return nil, err
	}
	for i, cmd := range cmds {
		if members, cerr := cmd.Result(); cerr == nil && len(members) > 0 {
			out[accountIDs[i]] = members
		}
	}
	return out, nil
}

func (s *sunoAccountStateRepo) EnterAccountWait(ctx context.Context, accountID uuid.UUID, taskID string, ttl time.Duration) error {
	if taskID == "" {
		return nil
	}
	ms := ttlMillis(ttl, sunoDefaultWaitTTL)
	return enterWaitScript.Run(ctx, s.rdb(), []string{s.accountWaitKey(accountID)}, ms, taskID).Err()
}

func (s *sunoAccountStateRepo) LeaveAccountWait(ctx context.Context, accountID uuid.UUID, taskID string) error {
	if taskID == "" {
		return nil
	}
	return s.rdb().ZRem(ctx, s.accountWaitKey(accountID), taskID).Err()
}

func (s *sunoAccountStateRepo) GetAccountWaitCounts(ctx context.Context, accountIDs []uuid.UUID) (map[uuid.UUID]int, error) {
	out := make(map[uuid.UUID]int, len(accountIDs))
	if len(accountIDs) == 0 {
		return out, nil
	}
	minScore := "(" + strconv.FormatInt(s.redisNowMs(ctx), 10)
	cmds := make([]*redis.IntCmd, len(accountIDs))
	_, err := s.rdb().Pipelined(ctx, func(pipe redis.Pipeliner) error {
		for i, id := range accountIDs {
			cmds[i] = pipe.ZCount(ctx, s.accountWaitKey(id), minScore, "+inf")
		}
		return nil
	})
	if err != nil && !errors.Is(err, redis.Nil) {
		return nil, err
	}
	for i, cmd := range cmds {
		if n, cerr := cmd.Result(); cerr == nil {
			out[accountIDs[i]] = int(n)
		}
	}
	return out, nil
}

func (s *sunoAccountStateRepo) EnterPoolWait(ctx context.Context, groupKey, taskID string, ttl time.Duration) error {
	if taskID == "" {
		return nil
	}
	ms := ttlMillis(ttl, sunoDefaultWaitTTL)
	return enterWaitScript.Run(ctx, s.rdb(), []string{s.poolWaitKey(groupKey)}, ms, taskID).Err()
}

func (s *sunoAccountStateRepo) LeavePoolWait(ctx context.Context, groupKey, taskID string) error {
	if taskID == "" {
		return nil
	}
	return s.rdb().ZRem(ctx, s.poolWaitKey(groupKey), taskID).Err()
}

func (s *sunoAccountStateRepo) GetPoolWaitCounts(ctx context.Context, groupKeys []string) (map[string]int, error) {
	out := make(map[string]int, len(groupKeys))
	if len(groupKeys) == 0 {
		return out, nil
	}
	minScore := "(" + strconv.FormatInt(s.redisNowMs(ctx), 10)
	cmds := make([]*redis.IntCmd, len(groupKeys))
	_, err := s.rdb().Pipelined(ctx, func(pipe redis.Pipeliner) error {
		for i, gk := range groupKeys {
			cmds[i] = pipe.ZCount(ctx, s.poolWaitKey(gk), minScore, "+inf")
		}
		return nil
	})
	if err != nil && !errors.Is(err, redis.Nil) {
		return nil, err
	}
	for i, cmd := range cmds {
		if n, cerr := cmd.Result(); cerr == nil {
			out[groupKeys[i]] = int(n)
		}
	}
	return out, nil
}

func (s *sunoAccountStateRepo) AcquireTaskSubmitClaim(ctx context.Context, taskID uuid.UUID, ownerToken string, ttl time.Duration) (bool, error) {
	if taskID == uuid.Nil || ownerToken == "" {
		return true, nil
	}
	if ttl <= 0 {
		ttl = sunoDefaultWaitTTL
	}
	return s.rdb().SetNX(ctx, s.taskSubmitClaimKey(taskID), ownerToken, ttl).Result()
}

func (s *sunoAccountStateRepo) RefreshTaskSubmitClaim(ctx context.Context, taskID uuid.UUID, ownerToken string, ttl time.Duration) (bool, error) {
	if taskID == uuid.Nil || ownerToken == "" {
		return true, nil
	}
	ms := ttlMillis(ttl, sunoDefaultWaitTTL)
	n, err := refreshTaskSubmitClaimScript.Run(ctx, s.rdb(), []string{s.taskSubmitClaimKey(taskID)}, ownerToken, ms).Int()
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

func (s *sunoAccountStateRepo) ReleaseTaskSubmitClaim(ctx context.Context, taskID uuid.UUID, ownerToken string) error {
	if taskID == uuid.Nil || ownerToken == "" {
		return nil
	}
	return releaseLockScript.Run(ctx, s.rdb(), []string{s.taskSubmitClaimKey(taskID)}, ownerToken).Err()
}
