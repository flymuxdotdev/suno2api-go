package data

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/authemailtoken"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/authsession"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/user"
	"github.com/flymuxdotdev/suno2api-go/internal/pkg/secure"

	"github.com/google/uuid"
)

// Local invalidation cannot reach another process sharing Postgres. Always
// resolve permissions against the database in the running service.
type dbAuth struct {
	*memoryState
	data *Data
}

func (s *dbAuth) SaveOIDCLogin(_ context.Context, state string, l *biz.OIDCLogin, ttl time.Duration) error {
	return s.put("oidc:"+secure.HashToken(state), *l, ttl)
}

func (s *dbAuth) TakeOIDCLogin(_ context.Context, state string) (*biz.OIDCLogin, error) {
	v, ok := readState[biz.OIDCLogin](s.memoryState, "oidc:"+secure.HashToken(state), true)
	if !ok {
		return nil, nil
	}
	return &v, nil
}

func (s *dbAuth) Hit(_ context.Context, scope, ident string, limit int, window time.Duration) (bool, error) {
	return s.increment("hits:"+scope+":"+ident, window) <= limit, nil
}

func (s *dbAuth) ResetHits(_ context.Context, scope, ident string) error {
	return s.del("hits:" + scope + ":" + ident)
}

func (*dbAuth) CachedAccess(context.Context, uuid.UUID) (*biz.Access, string, error) {
	return nil, "", nil
}

func (*dbAuth) CacheAccess(context.Context, uuid.UUID, string, *biz.Access) error { return nil }
func (*dbAuth) InvalidateAccess(context.Context, uuid.UUID) error                 { return nil }
func (*dbAuth) InvalidateAllAccess(context.Context) error                         { return nil }

func (s *dbAuth) CreateSession(ctx context.Context, id uuid.UUID, ip, ua string, ttl time.Duration) (string, error) {
	token := secure.NewToken()
	now := s.clock()
	ua = strings.ToValidUTF8(ua[:min(len(ua), 256)], "")
	err := s.data.db.AuthSession.Create().
		SetID(secure.HashToken(token)).
		SetUserID(id).
		SetIP(ip).
		SetUserAgent(ua).
		SetCreatedAt(now.UnixMilli()).
		SetExpiresAt(now.Add(effectiveSessionTTL(ttl, maxSessionLifetime)).UnixMilli()).Exec(ctx)
	return token, err
}

func (s *dbAuth) GetSession(ctx context.Context, token string, ttl time.Duration) (*biz.Session, error) {
	hash := secure.HashToken(token)
	sessions := s.data.db.AuthSession
	for {
		row, err := sessions.Get(ctx, hash)
		if ent.IsNotFound(err) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		now := s.clock()
		if row.ExpiresAt <= now.UnixMilli() {
			return nil, nil
		}
		decision := evaluateSessionExpiry(row.CreatedAt/1000, time.UnixMilli(row.ExpiresAt).Sub(now), effectiveSessionTTL(ttl, maxSessionLifetime), maxSessionLifetime, now)
		if decision.expired {
			return nil, nil
		}
		session := &biz.Session{UserID: row.UserID, TokenHash: hash}
		if d := max(decision.renewTTL, decision.clampTTL); d > 0 {
			n, err := sessions.Update().Where(authsession.ID(hash), authsession.ExpiresAt(row.ExpiresAt), authsession.ExpiresAtGT(now.UnixMilli())).
				SetExpiresAt(now.Add(d).UnixMilli()).Save(ctx)
			if err != nil {
				return nil, err
			}
			if n == 0 {
				continue
			}
			session.Renewed = decision.renewTTL > 0
		}
		return session, nil
	}
}

func (s *dbAuth) RevokeSession(ctx context.Context, v *biz.Session) error {
	_, err := s.data.db.AuthSession.Delete().Where(authsession.ID(v.TokenHash)).Exec(ctx)
	return err
}

func (s *dbAuth) RevokeSessions(ctx context.Context, id uuid.UUID, keep string) error {
	_, err := s.data.db.AuthSession.Delete().Where(authsession.UserID(id), authsession.IDNEQ(keep)).Exec(ctx)
	return err
}

func (s *dbAuth) PruneSessionIndexes(ctx context.Context) (int, error) {
	now := s.clock().UnixMilli()
	// Keep the single SQLite writer available between batches.
	count := 0
	for i, query := range []string{
		"DELETE FROM auth_sessions WHERE token_hash IN (SELECT token_hash FROM auth_sessions WHERE expires_at<=$1 LIMIT 256)",
		"DELETE FROM auth_email_tokens WHERE id IN (SELECT id FROM auth_email_tokens WHERE expires_at<=$1 LIMIT 256)",
	} {
		for {
			result, err := s.data.sqlDB.ExecContext(ctx, query, now)
			if err != nil {
				return count, err
			}
			n, err := result.RowsAffected()
			if err != nil {
				return count, err
			}
			if i == 0 {
				count += int(n)
			}
			if n < 256 {
				break
			}
		}
	}
	return count, nil
}

// Serialize issuance and revocation for a user. SQLite acquires the
// writer at BeginTx, while Postgres locks the matching user row.
func (s *dbAuth) emailChange(ctx context.Context, id uuid.UUID, fn func(*ent.AuthEmailTokenClient) error) error {
	return withTx(ctx, s.data.db, func(tx *ent.Tx) error {
		if _, err := lockRows(s.data.dialect, tx.User.Query().Where(user.ID(id))).IDs(ctx); err != nil {
			return err
		}
		return fn(tx.AuthEmailToken)
	})
}

func (s *dbAuth) IssueEmailToken(ctx context.Context, kind biz.EmailTokenKind, id uuid.UUID, ttl time.Duration) (string, error) {
	token := secure.NewToken()
	err := s.emailChange(ctx, id, func(tokens *ent.AuthEmailTokenClient) error {
		now := s.clock()
		return tokens.Create().
			SetKind(string(kind)).
			SetTokenHash(secure.HashToken(token)).
			SetUserID(id).
			SetIssuedAt(now.UnixMilli()).
			SetExpiresAt(now.Add(ttl).UnixMilli()).Exec(ctx)
	})
	return token, err
}

func (s *dbAuth) ConsumeEmailToken(ctx context.Context, kind biz.EmailTokenKind, token string) (uuid.UUID, error) {
	var id uuid.UUID
	err := s.data.sqlDB.QueryRowContext(ctx, "DELETE FROM auth_email_tokens WHERE kind=$1 AND token_hash=$2 AND expires_at>$3 RETURNING user_id", string(kind), secure.HashToken(token), s.clock().UnixMilli()).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return uuid.Nil, nil
	}
	return id, err
}

func (s *dbAuth) RevokeEmailTokens(ctx context.Context, kind biz.EmailTokenKind, id uuid.UUID, _ time.Duration) error {
	return s.emailChange(ctx, id, func(tokens *ent.AuthEmailTokenClient) error {
		_, err := tokens.Delete().Where(authemailtoken.Kind(string(kind)), authemailtoken.UserID(id)).Exec(ctx)
		return err
	})
}
