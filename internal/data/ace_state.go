package data

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

type aceAccountStateRepo struct {
	data *Data
}

// NewAceAccountStateRepo creates a cluster-safe Redis state repo (or process-local
// memory state when Redis is disabled) for ACE accounts.
func NewAceAccountStateRepo(d *Data) biz.AceAccountStateRepo {
	if d.rdb == nil {
		return &memoryAce{memoryState: d.local}
	}
	return &aceAccountStateRepo{data: d}
}

func (s *aceAccountStateRepo) rdb() redis.UniversalClient { return s.data.rdb }

func (s *aceAccountStateRepo) accessTokenKey(id uuid.UUID) string {
	return redisKey("ace_access_jwt", id.String())
}

func (s *aceAccountStateRepo) billingCacheKey(id uuid.UUID) string {
	return redisKey("ace_billing", id.String())
}

func (s *aceAccountStateRepo) refreshLockKey(id uuid.UUID) string {
	return redisKey("ace_refresh_lock", id.String())
}

type cachedAceAccessJWT struct {
	JWT       string    `json:"jwt"`
	ExpiresAt time.Time `json:"expires_at"`
}

func (s *aceAccountStateRepo) GetAccessToken(ctx context.Context, accountID uuid.UUID) (string, time.Time, error) {
	raw, err := s.rdb().Get(ctx, s.accessTokenKey(accountID)).Bytes()
	if errors.Is(err, redis.Nil) {
		return "", time.Time{}, nil
	}
	if err != nil {
		return "", time.Time{}, err
	}
	var cached cachedAceAccessJWT
	if err := json.Unmarshal(raw, &cached); err != nil {
		return "", time.Time{}, err
	}
	return cached.JWT, cached.ExpiresAt, nil
}

func (s *aceAccountStateRepo) SetAccessToken(ctx context.Context, accountID uuid.UUID, jwt string, expiresAt time.Time, ttl time.Duration) error {
	raw, err := json.Marshal(cachedAceAccessJWT{JWT: jwt, ExpiresAt: expiresAt.UTC()})
	if err != nil {
		return err
	}
	return s.rdb().Set(ctx, s.accessTokenKey(accountID), raw, ttl).Err()
}

func (s *aceAccountStateRepo) DeleteAccessToken(ctx context.Context, accountID uuid.UUID) error {
	return s.rdb().Del(ctx, s.accessTokenKey(accountID)).Err()
}

func (s *aceAccountStateRepo) GetBillingCache(ctx context.Context, accountID uuid.UUID) (*biz.AceAccountCachedBilling, error) {
	raw, err := s.rdb().Get(ctx, s.billingCacheKey(accountID)).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var cached biz.AceAccountCachedBilling
	if err := json.Unmarshal(raw, &cached); err != nil {
		return nil, err
	}
	return &cached, nil
}

func (s *aceAccountStateRepo) GetBillingCaches(ctx context.Context, accountIDs []uuid.UUID) (map[uuid.UUID]*biz.AceAccountCachedBilling, error) {
	out := make(map[uuid.UUID]*biz.AceAccountCachedBilling, len(accountIDs))
	if len(accountIDs) == 0 {
		return out, nil
	}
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
		var cached biz.AceAccountCachedBilling
		if json.Unmarshal(raw, &cached) == nil {
			out[accountIDs[i]] = &cached
		}
	}
	return out, nil
}

func (s *aceAccountStateRepo) SetBillingCache(ctx context.Context, accountID uuid.UUID, b *biz.AceAccountCachedBilling, ttl time.Duration) error {
	raw, err := json.Marshal(b)
	if err != nil {
		return err
	}
	return s.rdb().Set(ctx, s.billingCacheKey(accountID), raw, ttl).Err()
}

func (s *aceAccountStateRepo) DeleteBillingCache(ctx context.Context, accountID uuid.UUID) error {
	return s.rdb().Del(ctx, s.billingCacheKey(accountID)).Err()
}

func (s *aceAccountStateRepo) AcquireRefreshLock(ctx context.Context, accountID uuid.UUID, token string, ttl time.Duration) (bool, error) {
	return s.rdb().SetNX(ctx, s.refreshLockKey(accountID), token, ttl).Result()
}

func (s *aceAccountStateRepo) ReleaseRefreshLock(ctx context.Context, accountID uuid.UUID, token string) error {
	return releaseLockScript.Run(ctx, s.rdb(), []string{s.refreshLockKey(accountID)}, token).Err()
}

type memoryAce struct{ *memoryState }

func (s *memoryAce) GetAccessToken(_ context.Context, accountID uuid.UUID) (string, time.Time, error) {
	v, _ := readState[cachedAceAccessJWT](s.memoryState, "ace:jwt:"+accountID.String(), false)
	return v.JWT, v.ExpiresAt, nil
}

func (s *memoryAce) SetAccessToken(_ context.Context, accountID uuid.UUID, jwt string, expiresAt time.Time, ttl time.Duration) error {
	return s.put("ace:jwt:"+accountID.String(), cachedAceAccessJWT{JWT: jwt, ExpiresAt: expiresAt.UTC()}, ttl)
}

func (s *memoryAce) DeleteAccessToken(_ context.Context, accountID uuid.UUID) error {
	return s.del("ace:jwt:" + accountID.String())
}

func (s *memoryAce) GetBillingCache(_ context.Context, accountID uuid.UUID) (*biz.AceAccountCachedBilling, error) {
	raw, ok := readState[[]byte](s.memoryState, "ace:billing:"+accountID.String(), false)
	if !ok {
		return nil, nil
	}
	var v biz.AceAccountCachedBilling
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, err
	}
	return &v, nil
}

func (s *memoryAce) GetBillingCaches(ctx context.Context, accountIDs []uuid.UUID) (map[uuid.UUID]*biz.AceAccountCachedBilling, error) {
	out := make(map[uuid.UUID]*biz.AceAccountCachedBilling, len(accountIDs))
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

func (s *memoryAce) SetBillingCache(_ context.Context, accountID uuid.UUID, b *biz.AceAccountCachedBilling, ttl time.Duration) error {
	raw, err := json.Marshal(b)
	if err != nil {
		return err
	}
	return s.put("ace:billing:"+accountID.String(), raw, ttl)
}

func (s *memoryAce) DeleteBillingCache(_ context.Context, accountID uuid.UUID) error {
	return s.del("ace:billing:" + accountID.String())
}

func (s *memoryAce) AcquireRefreshLock(_ context.Context, accountID uuid.UUID, token string, ttl time.Duration) (bool, error) {
	return s.lock("ace:refresh:"+accountID.String(), token, ttl, false), nil
}

func (s *memoryAce) ReleaseRefreshLock(_ context.Context, accountID uuid.UUID, token string) error {
	return s.unlock("ace:refresh:"+accountID.String(), token)
}
