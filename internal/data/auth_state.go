package data

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/aapeli/suno2api-go/internal/biz"
	"github.com/aapeli/suno2api-go/internal/conf"
	"github.com/aapeli/suno2api-go/internal/pkg/secure"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

const (
	accessCacheTTL = 10 * time.Minute
	// The replay guard must outlive the window a code is accepted in
	// (current step ± 1).
	totpLastStepTTL = 4 * secure.TOTPStep
)

// authState keeps short-lived sign-in state in Redis. Every token is
// stored only as its SHA-256, so a Redis dump cannot be replayed as cookies
// or links.
//
// Cluster-safe: a session key and its user's index hash to different slots,
// so writes touching both use plain pipelines (not MULTI). A failure
// between the two leaves at worst a stale index entry, which RevokeSessions
// tolerates and which expires with the index.
type authState struct {
	data       *Data
	sessionTTL time.Duration
	pendingTTL time.Duration
}

// NewAuthStateRepo creates a biz.AuthStateRepo backed by Redis.
func NewAuthStateRepo(data *Data, c *conf.Auth) biz.AuthStateRepo {
	s := &authState{data: data, sessionTTL: 7 * 24 * time.Hour, pendingTTL: 5 * time.Minute}
	if c.GetSessionTtl() != nil {
		s.sessionTTL = c.GetSessionTtl().AsDuration()
	}
	if c.GetLoginPendingTtl() != nil {
		s.pendingTTL = c.GetLoginPendingTtl().AsDuration()
	}
	return s
}

func (s *authState) rdb() redis.UniversalClient { return s.data.rdb }

// Keys. A hash per session, plus a set of a user's session hashes so all of
// them can be revoked at once.
func (s *authState) sessionKey(hash string) string { return redisKey("session", hash) }
func (s *authState) userSessionsKey(id uuid.UUID) string {
	return redisKey("user_sessions", id.String())
}
func (s *authState) pendingKey(hash string) string { return redisKey("login_pending", hash) }
func (s *authState) emailTokenKey(kind biz.EmailTokenKind, hash string) string {
	return redisKey(string(kind), hash)
}
func (s *authState) totpSetupKey(id uuid.UUID) string {
	return redisKey("totp_setup", id.String())
}
func (s *authState) totpLastStepKey(id uuid.UUID) string {
	return redisKey("totp_last_step", id.String())
}
func (s *authState) rateKey(scope, ident string) string {
	return redisKey("ratelimit", scope, ident)
}
func (s *authState) accessVersionKey() string { return redisKey("access_version") }
func (s *authState) accessKey(version string, id uuid.UUID) string {
	return redisKey("access", version, id.String())
}

func (s *authState) CreateSession(ctx context.Context, userID uuid.UUID, ip, userAgent string) (string, error) {
	token := secure.NewToken()
	hash := secure.HashToken(token)
	if len(userAgent) > 256 {
		userAgent = userAgent[:256]
	}
	key, index := s.sessionKey(hash), s.userSessionsKey(userID)
	_, err := s.rdb().Pipelined(ctx, func(p redis.Pipeliner) error {
		p.HSet(ctx, key, "user_id", userID.String(), "created_at", time.Now().Unix(), "ip", ip, "user_agent", userAgent)
		p.Expire(ctx, key, s.sessionTTL)
		p.SAdd(ctx, index, hash)
		p.Expire(ctx, index, s.sessionTTL)
		return nil
	})
	return token, err
}

func (s *authState) GetSession(ctx context.Context, token string) (*biz.Session, error) {
	hash := secure.HashToken(token)
	key := s.sessionKey(hash)
	var userField *redis.StringCmd
	var ttl *redis.DurationCmd
	if _, err := s.rdb().Pipelined(ctx, func(p redis.Pipeliner) error {
		userField = p.HGet(ctx, key, "user_id")
		ttl = p.TTL(ctx, key)
		return nil
	}); err != nil && !errors.Is(err, redis.Nil) {
		return nil, err
	}
	raw, err := userField.Result()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	userID, err := uuid.Parse(raw)
	if err != nil {
		return nil, nil
	}
	session := &biz.Session{TokenHash: hash, UserID: userID}
	// Slide in the second half of the TTL, so active users stay signed in
	// without rewriting the cookie on every request.
	if left := ttl.Val(); left >= 0 && left < s.sessionTTL/2 {
		if _, err := s.rdb().Pipelined(ctx, func(p redis.Pipeliner) error {
			p.Expire(ctx, key, s.sessionTTL)
			p.Expire(ctx, s.userSessionsKey(userID), s.sessionTTL)
			return nil
		}); err != nil {
			return nil, err
		}
		session.Renewed = true
	}
	return session, nil
}

func (s *authState) RevokeSession(ctx context.Context, session *biz.Session) error {
	_, err := s.rdb().Pipelined(ctx, func(p redis.Pipeliner) error {
		p.Del(ctx, s.sessionKey(session.TokenHash))
		p.SRem(ctx, s.userSessionsKey(session.UserID), session.TokenHash)
		return nil
	})
	return err
}

func (s *authState) RevokeSessions(ctx context.Context, userID uuid.UUID, keepTokenHash string) error {
	index := s.userSessionsKey(userID)
	hashes, err := s.rdb().SMembers(ctx, index).Result()
	if err != nil {
		return err
	}
	var doomed []string
	for _, h := range hashes {
		if h != keepTokenHash {
			doomed = append(doomed, h)
		}
	}
	if len(doomed) == 0 {
		return nil
	}
	_, err = s.rdb().Pipelined(ctx, func(p redis.Pipeliner) error {
		for _, h := range doomed {
			p.Del(ctx, s.sessionKey(h))
			p.SRem(ctx, index, h)
		}
		return nil
	})
	return err
}

func (s *authState) CreatePendingLogin(ctx context.Context, userID uuid.UUID) (string, error) {
	token := secure.NewToken()
	key := s.pendingKey(secure.HashToken(token))
	_, err := s.rdb().TxPipelined(ctx, func(p redis.Pipeliner) error {
		p.HSet(ctx, key, "user_id", userID.String(), "attempts", 0)
		p.Expire(ctx, key, s.pendingTTL)
		return nil
	})
	return token, err
}

func (s *authState) PendingLogin(ctx context.Context, token string, maxAttempts int) (uuid.UUID, bool, error) {
	key := s.pendingKey(secure.HashToken(token))
	raw, err := s.rdb().HGet(ctx, key, "user_id").Result()
	if errors.Is(err, redis.Nil) {
		return uuid.Nil, false, nil
	}
	if err != nil {
		return uuid.Nil, false, err
	}
	userID, err := uuid.Parse(raw)
	if err != nil {
		return uuid.Nil, false, nil
	}
	attempts, err := s.rdb().HIncrBy(ctx, key, "attempts", 1).Result()
	if err != nil {
		return uuid.Nil, false, err
	}
	if attempts > int64(maxAttempts) {
		return userID, false, s.rdb().Del(ctx, key).Err()
	}
	return userID, true, nil
}

func (s *authState) DeletePendingLogin(ctx context.Context, token string) error {
	return s.rdb().Del(ctx, s.pendingKey(secure.HashToken(token))).Err()
}

func (s *authState) IssueEmailToken(ctx context.Context, kind biz.EmailTokenKind, userID uuid.UUID, ttl time.Duration) (string, error) {
	token := secure.NewToken()
	return token, s.rdb().Set(ctx, s.emailTokenKey(kind, secure.HashToken(token)), userID.String(), ttl).Err()
}

func (s *authState) ConsumeEmailToken(ctx context.Context, kind biz.EmailTokenKind, token string) (uuid.UUID, error) {
	raw, err := s.rdb().GetDel(ctx, s.emailTokenKey(kind, secure.HashToken(token))).Result()
	if errors.Is(err, redis.Nil) {
		return uuid.Nil, nil
	}
	if err != nil {
		return uuid.Nil, err
	}
	id, err := uuid.Parse(raw)
	if err != nil {
		return uuid.Nil, nil
	}
	return id, nil
}

func (s *authState) SetTotpSetup(ctx context.Context, userID uuid.UUID, secret string, ttl time.Duration) error {
	return s.rdb().Set(ctx, s.totpSetupKey(userID), secret, ttl).Err()
}

func (s *authState) TotpSetup(ctx context.Context, userID uuid.UUID) (string, error) {
	v, err := s.rdb().Get(ctx, s.totpSetupKey(userID)).Result()
	if errors.Is(err, redis.Nil) {
		return "", nil
	}
	return v, err
}

func (s *authState) DeleteTotpSetup(ctx context.Context, userID uuid.UUID) error {
	return s.rdb().Del(ctx, s.totpSetupKey(userID)).Err()
}

func (s *authState) TotpLastStep(ctx context.Context, userID uuid.UUID) (int64, error) {
	v, err := s.rdb().Get(ctx, s.totpLastStepKey(userID)).Int64()
	if errors.Is(err, redis.Nil) {
		return -1, nil
	}
	return v, err
}

func (s *authState) SetTotpLastStep(ctx context.Context, userID uuid.UUID, step int64) error {
	return s.rdb().Set(ctx, s.totpLastStepKey(userID), step, totpLastStepTTL).Err()
}

func (s *authState) Hit(ctx context.Context, scope, ident string, limit int, window time.Duration) (bool, error) {
	key := s.rateKey(scope, ident)
	var count *redis.IntCmd
	if _, err := s.rdb().TxPipelined(ctx, func(p redis.Pipeliner) error {
		count = p.Incr(ctx, key)
		p.ExpireNX(ctx, key, window)
		return nil
	}); err != nil {
		return false, err
	}
	return count.Val() <= int64(limit), nil
}

func (s *authState) ResetHits(ctx context.Context, scope, ident string) error {
	return s.rdb().Del(ctx, s.rateKey(scope, ident)).Err()
}

type cachedAccess struct {
	IsSuper     bool     `json:"is_super"`
	Permissions []string `json:"permissions"`
}

func (s *authState) accessVersion(ctx context.Context) (string, error) {
	v, err := s.rdb().Get(ctx, s.accessVersionKey()).Result()
	if errors.Is(err, redis.Nil) {
		return "0", nil
	}
	return v, err
}

func (s *authState) CachedAccess(ctx context.Context, userID uuid.UUID) (*biz.Access, error) {
	version, err := s.accessVersion(ctx)
	if err != nil {
		return nil, err
	}
	raw, err := s.rdb().Get(ctx, s.accessKey(version, userID)).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var c cachedAccess
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, nil
	}
	if c.Permissions == nil {
		c.Permissions = []string{}
	}
	return &biz.Access{IsSuper: c.IsSuper, Permissions: c.Permissions}, nil
}

func (s *authState) CacheAccess(ctx context.Context, userID uuid.UUID, a *biz.Access) error {
	version, err := s.accessVersion(ctx)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(cachedAccess{IsSuper: a.IsSuper, Permissions: a.Permissions})
	if err != nil {
		return err
	}
	return s.rdb().Set(ctx, s.accessKey(version, userID), raw, accessCacheTTL).Err()
}

func (s *authState) InvalidateAccess(ctx context.Context, userID uuid.UUID) error {
	version, err := s.accessVersion(ctx)
	if err != nil {
		return err
	}
	return s.rdb().Del(ctx, s.accessKey(version, userID)).Err()
}

// InvalidateAllAccess bumps the version; old entries expire on their own.
func (s *authState) InvalidateAllAccess(ctx context.Context) error {
	return s.rdb().Incr(ctx, s.accessVersionKey()).Err()
}

func (s *authState) PruneSessionIndexes(ctx context.Context) (int, error) {
	removed := 0
	err := scanKeys(ctx, s.rdb(), redisKey("user_sessions", "*"), func(client redis.Cmdable, index string) error {
		hashes, err := client.SMembers(ctx, index).Result()
		if err != nil || len(hashes) == 0 {
			return err
		}
		// Session keys live in other slots, so check them through the
		// top-level client, which routes each key in cluster mode.
		exists := make([]*redis.IntCmd, len(hashes))
		if _, err := s.rdb().Pipelined(ctx, func(p redis.Pipeliner) error {
			for i, h := range hashes {
				exists[i] = p.Exists(ctx, s.sessionKey(h))
			}
			return nil
		}); err != nil {
			return err
		}
		var stale []any
		for i, h := range hashes {
			if exists[i].Val() == 0 {
				stale = append(stale, h)
			}
		}
		if len(stale) == 0 {
			return nil
		}
		removed += len(stale)
		return client.SRem(ctx, index, stale...).Err()
	})
	return removed, err
}
