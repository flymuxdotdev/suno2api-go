package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	v1 "github.com/aapeli/suno2api-go/api/iam/v1"
	"github.com/aapeli/suno2api-go/internal/biz"
	"github.com/aapeli/suno2api-go/internal/conf"
	"github.com/aapeli/suno2api-go/internal/pkg/secure"

	kerrors "github.com/go-kratos/kratos/v3/errors"
	"github.com/go-kratos/kratos/v3/transport"
	khttp "github.com/go-kratos/kratos/v3/transport/http"
	"github.com/google/uuid"
)

type stubHeader http.Header

func (h stubHeader) Get(k string) string      { return http.Header(h).Get(k) }
func (h stubHeader) Set(k, v string)          { http.Header(h).Set(k, v) }
func (h stubHeader) Add(k, v string)          { http.Header(h).Add(k, v) }
func (h stubHeader) Keys() []string           { return nil }
func (h stubHeader) Values(k string) []string { return http.Header(h).Values(k) }

type stubHTTPTransporter struct {
	op    string
	req   *http.Request
	reply http.Header
}

func (t *stubHTTPTransporter) Kind() transport.Kind            { return transport.KindHTTP }
func (t *stubHTTPTransporter) Endpoint() string                { return "" }
func (t *stubHTTPTransporter) Operation() string               { return t.op }
func (t *stubHTTPTransporter) RequestHeader() transport.Header { return stubHeader(t.req.Header) }
func (t *stubHTTPTransporter) ReplyHeader() transport.Header   { return stubHeader(t.reply) }
func (t *stubHTTPTransporter) Request() *http.Request          { return t.req }
func (t *stubHTTPTransporter) PathTemplate() string            { return "" }

var _ khttp.Transporter = (*stubHTTPTransporter)(nil)

type svcStubUserRepo struct {
	user *biz.User
}

func (r *svcStubUserRepo) Get(_ context.Context, id uuid.UUID) (*biz.User, error) {
	if r.user != nil && r.user.ID == id {
		return r.user, nil
	}
	return nil, biz.ErrUserNotFound
}
func (r *svcStubUserRepo) GetByEmail(context.Context, string) (*biz.User, error) {
	return nil, biz.ErrUserNotFound
}
func (r *svcStubUserRepo) List(context.Context, biz.UserFilter) ([]*biz.User, int, error) {
	return nil, 0, nil
}
func (r *svcStubUserRepo) Create(_ context.Context, u *biz.User, _ []uuid.UUID) (*biz.User, error) {
	return u, nil
}
func (r *svcStubUserRepo) Update(_ context.Context, _ uuid.UUID, _ biz.UserChanges) (*biz.User, error) {
	return r.user, nil
}
func (r *svcStubUserRepo) SetPasswordHash(context.Context, uuid.UUID, string) error { return nil }
func (r *svcStubUserRepo) SetDisplayName(context.Context, uuid.UUID, string) (*biz.User, error) {
	return r.user, nil
}
func (r *svcStubUserRepo) MarkEmailVerified(context.Context, uuid.UUID) error { return nil }
func (r *svcStubUserRepo) TouchLastLogin(context.Context, uuid.UUID) error    { return nil }
func (r *svcStubUserRepo) Roles(context.Context, uuid.UUID) ([]*biz.Role, error) {
	if r.user != nil {
		return r.user.Roles, nil
	}
	return nil, nil
}
func (r *svcStubUserRepo) GetByIdentity(context.Context, string, string) (*biz.User, error) {
	return nil, biz.ErrUserNotFound
}
func (r *svcStubUserRepo) AddIdentity(context.Context, uuid.UUID, biz.UserIdentity) error { return nil }
func (r *svcStubUserRepo) CreateWithIdentity(_ context.Context, u *biz.User, _ []uuid.UUID, _ biz.UserIdentity) (*biz.User, error) {
	return u, nil
}

type svcStubAuthState struct {
	sessions map[string]*biz.Session
	created  []string
}

func (s *svcStubAuthState) CreateSession(_ context.Context, uid uuid.UUID, _, _ string) (string, error) {
	tok := secure.NewToken()
	if s.sessions == nil {
		s.sessions = map[string]*biz.Session{}
	}
	s.sessions[tok] = &biz.Session{TokenHash: secure.HashToken(tok), UserID: uid}
	s.created = append(s.created, tok)
	return tok, nil
}
func (s *svcStubAuthState) GetSession(_ context.Context, token string) (*biz.Session, error) {
	return s.sessions[token], nil
}
func (s *svcStubAuthState) RevokeSession(_ context.Context, sess *biz.Session) error {
	for k, v := range s.sessions {
		if v.TokenHash == sess.TokenHash {
			delete(s.sessions, k)
		}
	}
	return nil
}
func (s *svcStubAuthState) RevokeSessions(_ context.Context, _ uuid.UUID, keepHash string) error {
	for k, v := range s.sessions {
		if v.TokenHash != keepHash {
			delete(s.sessions, k)
		}
	}
	return nil
}
func (s *svcStubAuthState) SaveOIDCLogin(context.Context, string, *biz.OIDCLogin, time.Duration) error {
	return nil
}
func (s *svcStubAuthState) TakeOIDCLogin(context.Context, string) (*biz.OIDCLogin, error) {
	return nil, nil
}
func (s *svcStubAuthState) IssueEmailToken(context.Context, biz.EmailTokenKind, uuid.UUID, time.Duration) (string, error) {
	return "", nil
}
func (s *svcStubAuthState) ConsumeEmailToken(context.Context, biz.EmailTokenKind, string) (uuid.UUID, error) {
	return uuid.Nil, nil
}
func (s *svcStubAuthState) RevokeEmailTokens(context.Context, biz.EmailTokenKind, uuid.UUID, time.Duration) error {
	return nil
}
func (s *svcStubAuthState) Hit(context.Context, string, string, int, time.Duration) (bool, error) {
	return true, nil
}
func (s *svcStubAuthState) ResetHits(context.Context, string, string) error { return nil }
func (s *svcStubAuthState) CachedAccess(context.Context, uuid.UUID) (*biz.Access, string, error) {
	return nil, "0:0", nil
}
func (s *svcStubAuthState) CacheAccess(context.Context, uuid.UUID, string, *biz.Access) error {
	return nil
}
func (s *svcStubAuthState) InvalidateAccess(context.Context, uuid.UUID) error { return nil }
func (s *svcStubAuthState) InvalidateAllAccess(context.Context) error         { return nil }
func (s *svcStubAuthState) PruneSessionIndexes(context.Context) (int, error)  { return 0, nil }

type svcStubAdminKeys struct {
	key *biz.AdminAPIKey
}

func (k *svcStubAdminKeys) ListByUser(context.Context, uuid.UUID) ([]*biz.AdminAPIKey, error) {
	return nil, nil
}
func (k *svcStubAdminKeys) Create(_ context.Context, in *biz.AdminAPIKey) (*biz.AdminAPIKey, error) {
	return in, nil
}
func (k *svcStubAdminKeys) DeleteByUser(context.Context, uuid.UUID, uuid.UUID) error { return nil }
func (k *svcStubAdminKeys) DeleteAllByUser(context.Context, uuid.UUID) error         { return nil }
func (k *svcStubAdminKeys) GetByHash(_ context.Context, hash string) (*biz.AdminAPIKey, error) {
	if k.key != nil && k.key.KeyHash == hash {
		return k.key, nil
	}
	return nil, biz.ErrAdminAPIKeyNotFound
}
func (k *svcStubAdminKeys) TouchLastUsed(context.Context, uuid.UUID, time.Time) error { return nil }

func TestAuthenticatorNeverFallsBackToCookieWhenAuthorizationHeaderPresent(t *testing.T) {
	uid := uuid.New()
	user := &biz.User{ID: uid, Email: "admin@example.com", Status: biz.UserActive, Roles: []*biz.Role{{IsSuper: true}}}
	validSessionTok := "valid-session-token"
	state := &svcStubAuthState{
		sessions: map[string]*biz.Session{
			validSessionTok: {TokenHash: secure.HashToken(validSessionTok), UserID: uid},
		},
	}
	validAdminKey := biz.AdminAPIKeyPrefix + "good-key"
	adminKeys := &svcStubAdminKeys{
		key: &biz.AdminAPIKey{ID: uuid.New(), UserID: uid, KeyHash: secure.HashToken(validAdminKey)},
	}
	authUC := biz.NewAuthUsecase(&svcStubUserRepo{user: user}, nil, nil, state, adminKeys, nil, nil, nil, biz.AuthOptions{SessionTTL: time.Hour})
	cookies := NewCookies(&conf.Auth{}, biz.AuthOptions{SessionTTL: time.Hour})
	authn := NewAuthenticator(authUC, cookies)
	mw := authn.Middleware()

	call := func(authHeader string, withCookie bool) (bool, error) {
		req := httptest.NewRequest(http.MethodPost, "/api/admin/users", nil)
		if authHeader != "" {
			req.Header.Set("Authorization", authHeader)
		}
		if withCookie {
			req.AddCookie(&http.Cookie{Name: cookies.sessionName, Value: validSessionTok})
		}
		tr := &stubHTTPTransporter{op: "/iam.v1.UserService/CreateUser", req: req, reply: http.Header{}}
		ctx := transport.NewServerContext(context.Background(), tr)
		called := false
		_, err := mw(func(ctx context.Context, _ any) (any, error) {
			called = true
			return nil, nil
		})(ctx, nil)
		return called, err
	}

	// Valid cookie alone works.
	if called, err := call("", true); err != nil || !called {
		t.Fatalf("cookie-only auth = (%v, %v), want (true, nil)", called, err)
	}

	// Any malformed or invalid Authorization header MUST return 401 and NEVER fall back to the valid cookie.
	for _, badAuth := range []string{
		"Bearer not-an-admin-key",
		"Bearer " + biz.AdminAPIKeyPrefix + "wrong-key",
		"Basic dXNlcjpwYXNz",
		"InvalidScheme",
	} {
		called, err := call(badAuth, true)
		if called || !kerrors.IsUnauthorized(err) {
			t.Errorf("Authorization=%q with valid cookie: called=%v err=%v, want (false, 401)", badAuth, called, err)
		}
	}

	// Valid sk-admin- Bearer works without cookie.
	if called, err := call("Bearer "+validAdminKey, false); err != nil || !called {
		t.Fatalf("valid admin bearer = (%v, %v), want (true, nil)", called, err)
	}
}

func TestAccountServiceChangePasswordSetsRotatedCookie(t *testing.T) {
	uid := uuid.New()
	oldHash := secure.HashPassword("old-password-1")
	user := &biz.User{ID: uid, Email: "alice@example.com", PasswordHash: oldHash, Status: biz.UserActive}
	state := &svcStubAuthState{
		sessions: map[string]*biz.Session{
			"old-tok": {TokenHash: secure.HashToken("old-tok"), UserID: uid},
		},
	}
	accountUC := biz.NewAccountUsecase(&svcStubUserRepo{user: user}, state, &svcStubAdminKeys{}, biz.AuthOptions{SessionTTL: time.Hour})
	cookies := NewCookies(&conf.Auth{CookieSecure: true}, biz.AuthOptions{SessionTTL: time.Hour})
	svc := NewAccountService(accountUC, cookies, nil)

	req := httptest.NewRequest(http.MethodPost, "/api/account/password", nil)
	tr := &stubHTTPTransporter{op: "/iam.v1.AccountService/ChangePassword", req: req, reply: http.Header{}}
	ctx := transport.NewServerContext(context.Background(), tr)
	ctx = biz.WithPrincipal(ctx, &biz.Principal{
		User:    user,
		Session: state.sessions["old-tok"],
		Access:  &biz.Access{},
	})

	if _, err := svc.ChangePassword(ctx, &v1.ChangePasswordRequest{
		CurrentPassword: "old-password-1",
		NewPassword:     "new-password-2",
	}); err != nil {
		t.Fatalf("ChangePassword failed: %v", err)
	}
	setCookie := tr.reply.Get("Set-Cookie")
	if len(state.created) != 1 || !strings.Contains(setCookie, cookies.sessionName+"="+state.created[0]) {
		t.Fatalf("expected rotated session cookie in Set-Cookie=%q (created=%v)", setCookie, state.created)
	}
	if _, stillOld := state.sessions["old-tok"]; stillOld {
		t.Fatal("old session token survived password change")
	}
}
