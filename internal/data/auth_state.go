package data

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/pkg/secure"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

const (
	accessCacheTTL     = 10 * time.Minute
	maxSessionLifetime = 30 * 24 * time.Hour
)

// cacheAccessScript atomically writes a user's access cache entry only if the
// per-user invalidation version has not advanced since CachedAccess read it.
// Both KEYS share the {userID} hash tag so the script is cluster-safe.
var cacheAccessScript = redis.NewScript(`
local cur = redis.call('GET', KEYS[1])
if not cur then cur = '0' end
if cur ~= ARGV[1] then return 0 end
redis.call('SET', KEYS[2], ARGV[2], 'EX', tonumber(ARGV[3]))
return 1
`)

// authState keeps short-lived sign-in state in Redis. Every token is
// stored only as its SHA-256, so a Redis dump cannot be replayed as cookies
// or links.
//
// Cluster-safe: a session key and its user's index hash to different slots,
// so writes touching both use plain pipelines (not MULTI). A failure
// between the two leaves at worst a stale index entry, which RevokeSessions
// tolerates and which expires with the index.
type authState struct {
	data          *Data
	maxSessionTTL time.Duration
}

// NewAuthStateRepo creates a biz.AuthStateRepo using Redis or durable database credentials.
func NewAuthStateRepo(data *Data) biz.AuthStateRepo {
	if data.rdb == nil {
		return &dbAuth{memoryAuth: &memoryAuth{memoryState: data.local}, data: data}
	}
	return &authState{
		data:          data,
		maxSessionTTL: maxSessionLifetime,
	}
}

func (s *authState) rdb() redis.UniversalClient { return s.data.rdb }

// Keys. A hash per session, plus a set of a user's session hashes so all of
// them can be revoked at once.
func (s *authState) sessionKey(hash string) string { return redisKey("session", hash) }
func (s *authState) userSessionsKey(id uuid.UUID) string {
	return redisKey("user_sessions", id.String())
}
func (s *authState) emailTokenKey(kind biz.EmailTokenKind, hash string) string {
	return redisKey(string(kind), hash)
}
func (s *authState) emailTokenRevokedKey(kind biz.EmailTokenKind, userID uuid.UUID) string {
	return redisKey(string(kind)+"_revoked", userID.String())
}
func (s *authState) oidcLoginKey(hash string) string { return redisKey("oidc_login", hash) }
func (s *authState) rateKey(scope, ident string) string {
	return redisKey("ratelimit", scope, ident)
}
func (s *authState) accessVersionKey() string { return redisKey("access_version") }
func (s *authState) userAccessVerKey(id uuid.UUID) string {
	return redisKey("access", "{"+id.String()+"}", "ver")
}
func (s *authState) accessKey(version string, id uuid.UUID) string {
	return redisKey("access", "{"+id.String()+"}", version)
}

func effectiveSessionTTL(sessionTTL, maxTTL time.Duration) time.Duration {
	if sessionTTL <= 0 {
		sessionTTL = biz.DefaultAuthSettings.SessionTTL()
	}
	return min(sessionTTL, maxTTL)
}

func (s *authState) CreateSession(ctx context.Context, userID uuid.UUID, ip, userAgent string, sessionTTL time.Duration) (string, error) {
	token := secure.NewToken()
	hash := secure.HashToken(token)
	if len(userAgent) > 256 {
		userAgent = userAgent[:256]
	}
	ttl := effectiveSessionTTL(sessionTTL, s.maxSessionTTL)
	key, index := s.sessionKey(hash), s.userSessionsKey(userID)
	_, err := s.rdb().Pipelined(ctx, func(p redis.Pipeliner) error {
		p.HSet(ctx, key, "user_id", userID.String(), "created_at", time.Now().Unix(), "ip", ip, "user_agent", userAgent)
		p.Expire(ctx, key, ttl)
		p.SAdd(ctx, index, hash)
		// Keep the index for the absolute session lifetime cap so shortening
		// sessionTTL later cannot expire the index while older sessions live.
		p.Expire(ctx, index, s.maxSessionTTL)
		return nil
	})
	return token, err
}

func (s *authState) GetSession(ctx context.Context, token string, sessionTTL time.Duration) (*biz.Session, error) {
	hash := secure.HashToken(token)
	key := s.sessionKey(hash)
	var fields *redis.SliceCmd
	var ttl *redis.DurationCmd
	if _, err := s.rdb().Pipelined(ctx, func(p redis.Pipeliner) error {
		fields = p.HMGet(ctx, key, "user_id", "created_at")
		ttl = p.TTL(ctx, key)
		return nil
	}); err != nil && !errors.Is(err, redis.Nil) {
		return nil, err
	}
	vals, err := fields.Result()
	if errors.Is(err, redis.Nil) || len(vals) < 2 || vals[0] == nil {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rawUser, ok := vals[0].(string)
	if !ok || rawUser == "" {
		return nil, nil
	}
	userID, err := uuid.Parse(rawUser)
	if err != nil {
		return nil, nil
	}
	session := &biz.Session{TokenHash: hash, UserID: userID}

	// Enforce absolute session lifetime based on created_at so sliding renewal
	// can never extend a session indefinitely.
	rawCreated, _ := vals[1].(string)
	createdAt, err := strconv.ParseInt(rawCreated, 10, 64)
	if err != nil || createdAt <= 0 {
		_ = s.RevokeSession(ctx, session)
		return nil, nil
	}
	effTTL := effectiveSessionTTL(sessionTTL, s.maxSessionTTL)
	decision := evaluateSessionExpiry(createdAt, ttl.Val(), effTTL, s.maxSessionTTL, time.Now())
	if decision.expired {
		_ = s.RevokeSession(ctx, session)
		return nil, nil
	}
	if decision.clampTTL > 0 {
		if err := s.rdb().Expire(ctx, key, decision.clampTTL).Err(); err != nil {
			return nil, err
		}
		return session, nil
	}
	if decision.renewTTL > 0 {
		if _, err := s.rdb().Pipelined(ctx, func(p redis.Pipeliner) error {
			p.Expire(ctx, key, decision.renewTTL)
			p.Expire(ctx, s.userSessionsKey(userID), s.maxSessionTTL)
			return nil
		}); err != nil {
			return nil, err
		}
		session.Renewed = true
	}
	return session, nil
}

type sessionExpiryDecision struct {
	expired  bool
	clampTTL time.Duration
	renewTTL time.Duration
}

// evaluateSessionExpiry computes whether a session has exceeded its absolute
// lifetime, needs its Redis TTL clamped to remaining absolute lifetime, or
// should slide in the second half of sessionTTL (capped by remaining lifetime).
func evaluateSessionExpiry(createdAt int64, left, sessionTTL, maxSessionTTL time.Duration, now time.Time) sessionExpiryDecision {
	if createdAt <= 0 {
		return sessionExpiryDecision{expired: true}
	}
	remaining := time.Unix(createdAt, 0).Add(maxSessionTTL).Sub(now)
	if remaining <= 0 {
		return sessionExpiryDecision{expired: true}
	}
	if left > remaining {
		return sessionExpiryDecision{clampTTL: remaining}
	}
	if left >= 0 && left < sessionTTL/2 {
		nextTTL := min(sessionTTL, remaining)
		if nextTTL > left {
			return sessionExpiryDecision{renewTTL: nextTTL}
		}
	}
	return sessionExpiryDecision{}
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

func (s *authState) SaveOIDCLogin(ctx context.Context, state string, l *biz.OIDCLogin, ttl time.Duration) error {
	raw, err := json.Marshal(l)
	if err != nil {
		return err
	}
	return s.rdb().Set(ctx, s.oidcLoginKey(secure.HashToken(state)), raw, ttl).Err()
}

func (s *authState) TakeOIDCLogin(ctx context.Context, state string) (*biz.OIDCLogin, error) {
	// GETDEL: a state is good for one callback, even across replicas.
	raw, err := s.rdb().GetDel(ctx, s.oidcLoginKey(secure.HashToken(state))).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var l biz.OIDCLogin
	if err := json.Unmarshal(raw, &l); err != nil {
		return nil, nil
	}
	return &l, nil
}

// An email token's value is its user and when it was issued, so that a
// revocation (RevokeEmailTokens) can end every token issued before it
// without keeping an index of them.
func (s *authState) IssueEmailToken(ctx context.Context, kind biz.EmailTokenKind, userID uuid.UUID, ttl time.Duration) (string, error) {
	token := secure.NewToken()
	value := userID.String() + "|" + strconv.FormatInt(time.Now().UnixNano(), 10)
	return token, s.rdb().Set(ctx, s.emailTokenKey(kind, secure.HashToken(token)), value, ttl).Err()
}

func (s *authState) ConsumeEmailToken(ctx context.Context, kind biz.EmailTokenKind, token string) (uuid.UUID, error) {
	raw, err := s.rdb().GetDel(ctx, s.emailTokenKey(kind, secure.HashToken(token))).Result()
	if errors.Is(err, redis.Nil) {
		return uuid.Nil, nil
	}
	if err != nil {
		return uuid.Nil, err
	}
	idPart, issuedPart, _ := strings.Cut(raw, "|")
	id, err := uuid.Parse(idPart)
	if err != nil {
		return uuid.Nil, nil
	}
	issued, _ := strconv.ParseInt(issuedPart, 10, 64)
	revokedRaw, err := s.rdb().Get(ctx, s.emailTokenRevokedKey(kind, id)).Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		return uuid.Nil, err
	}
	if revokedRaw != "" {
		if revoked, perr := strconv.ParseInt(revokedRaw, 10, 64); perr != nil || issued <= revoked {
			return uuid.Nil, nil
		}
	}
	return id, nil
}

// RevokeEmailTokens is kept for ttl, the life of the tokens it ends.
func (s *authState) RevokeEmailTokens(ctx context.Context, kind biz.EmailTokenKind, userID uuid.UUID, ttl time.Duration) error {
	return s.rdb().Set(ctx, s.emailTokenRevokedKey(kind, userID), strconv.FormatInt(time.Now().UnixNano(), 10), ttl).Err()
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

func (s *authState) userAccessVersion(ctx context.Context, userID uuid.UUID) (string, error) {
	v, err := s.rdb().Get(ctx, s.userAccessVerKey(userID)).Result()
	if errors.Is(err, redis.Nil) {
		return "0", nil
	}
	return v, err
}

func (s *authState) CachedAccess(ctx context.Context, userID uuid.UUID) (*biz.Access, string, error) {
	globalVer, err := s.accessVersion(ctx)
	if err != nil {
		return nil, "", err
	}
	userVer, err := s.userAccessVersion(ctx, userID)
	if err != nil {
		return nil, "", err
	}
	version := globalVer + ":" + userVer
	raw, err := s.rdb().Get(ctx, s.accessKey(version, userID)).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, version, nil
	}
	if err != nil {
		return nil, version, err
	}
	var c cachedAccess
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, version, nil
	}
	if c.Permissions == nil {
		c.Permissions = []string{}
	}
	return &biz.Access{IsSuper: c.IsSuper, Permissions: c.Permissions}, version, nil
}

func (s *authState) CacheAccess(ctx context.Context, userID uuid.UUID, version string, a *biz.Access) error {
	globalVer, userVer, ok := strings.Cut(version, ":")
	if !ok || globalVer == "" || userVer == "" {
		var err error
		globalVer, err = s.accessVersion(ctx)
		if err != nil {
			return err
		}
		userVer, err = s.userAccessVersion(ctx, userID)
		if err != nil {
			return err
		}
		version = globalVer + ":" + userVer
	}
	// Do not populate a bumped global version with a stale DB read.
	curGlobalVer, err := s.accessVersion(ctx)
	if err != nil {
		return err
	}
	if curGlobalVer != globalVer {
		return nil
	}
	raw, err := json.Marshal(cachedAccess{IsSuper: a.IsSuper, Permissions: a.Permissions})
	if err != nil {
		return err
	}
	ttlSecs := int(accessCacheTTL / time.Second)
	return cacheAccessScript.Run(ctx, s.rdb(),
		[]string{s.userAccessVerKey(userID), s.accessKey(version, userID)},
		userVer, raw, ttlSecs,
	).Err()
}

// InvalidateAccess gives the user a version never used before. A counter
// would not do: once its key expired it would count from zero again and land
// on a version whose cached entry, written after the last bump, is still
// alive, granting what was just revoked. The key outlives every entry cached
// under the version before it (accessCacheTTL), so a lapse only takes the
// user back to version "0", whose entries are all younger than the lapse.
func (s *authState) InvalidateAccess(ctx context.Context, userID uuid.UUID) error {
	return s.rdb().Set(ctx, s.userAccessVerKey(userID), uuid.NewString(), accessCacheTTL*2).Err()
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
