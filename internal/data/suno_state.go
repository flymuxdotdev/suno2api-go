package data

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/aapeli/suno2api-go/internal/biz"
	"github.com/aapeli/suno2api-go/internal/pkg/secure"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

// releaseLockScript deletes key only when its value matches the caller's token.
// Touches a single key, so it is safe in Redis Cluster.
var releaseLockScript = redis.NewScript(`
if redis.call("GET", KEYS[1]) == ARGV[1] then
	return redis.call("DEL", KEYS[1])
end
return 0
`)

type sunoAccountStateRepo struct {
	data *Data
}

// NewSunoAccountStateRepo creates a cluster-safe Redis state repo for Suno accounts.
func NewSunoAccountStateRepo(d *Data) biz.SunoAccountStateRepo {
	return &sunoAccountStateRepo{data: d}
}

func (s *sunoAccountStateRepo) rdb() redis.UniversalClient { return s.data.rdb }

func (s *sunoAccountStateRepo) mcpFlowKey(hash string) string {
	return redisKey("suno_mcp_flow", hash)
}

func (s *sunoAccountStateRepo) refreshLockKey(id uuid.UUID) string {
	return redisKey("suno_refresh_lock", id.String())
}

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

func (s *sunoAccountStateRepo) SaveMCPFlow(ctx context.Context, flowID string, flow *biz.PendingMCPFlow, ttl time.Duration) error {
	raw, err := json.Marshal(flow)
	if err != nil {
		return err
	}
	return s.rdb().Set(ctx, s.mcpFlowKey(secure.HashToken(flowID)), raw, ttl).Err()
}

func (s *sunoAccountStateRepo) TakeMCPFlow(ctx context.Context, flowID string) (*biz.PendingMCPFlow, error) {
	raw, err := s.rdb().GetDel(ctx, s.mcpFlowKey(secure.HashToken(flowID))).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var flow biz.PendingMCPFlow
	if err := json.Unmarshal(raw, &flow); err != nil {
		return nil, err
	}
	return &flow, nil
}

func (s *sunoAccountStateRepo) AcquireRefreshLock(ctx context.Context, accountID uuid.UUID, ttl time.Duration) (func(context.Context), bool, error) {
	key := s.refreshLockKey(accountID)
	token := secure.NewToken()
	ok, err := s.rdb().SetNX(ctx, key, token, ttl).Result()
	if err != nil || !ok {
		return nil, false, err
	}
	unlock := func(releaseCtx context.Context) {
		if releaseCtx == nil || releaseCtx.Err() != nil {
			var cancel context.CancelFunc
			releaseCtx, cancel = context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
		}
		_ = releaseLockScript.Run(releaseCtx, s.rdb(), []string{key}, token).Err()
	}
	return unlock, true, nil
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
