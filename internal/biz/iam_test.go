package biz

import (
	"context"
	stderrors "errors"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/pkg/secure"

	"github.com/go-kratos/kratos/v3/errors"
	"github.com/google/uuid"
)

func TestAccessRules(t *testing.T) {
	admin := accessOf([]*Role{{Permissions: []string{PermUserRead, PermUserUpdate}}, {Permissions: []string{PermUserRead, PermRoleRead}}})
	if admin.IsSuper || len(admin.Permissions) != 3 {
		t.Fatalf("accessOf merged to %+v, want three unique codes", admin)
	}
	super := accessOf([]*Role{{IsSuper: true}, {}})
	if !super.IsSuper || !super.Has(PermSettingUpdate) || len(super.Effective()) != len(Permissions) {
		t.Fatal("a super role does not pass every check")
	}

	// Granting: only what you hold; the error names what is missing.
	if err := admin.EnsureCanGrant([]string{PermUserRead}); err != nil {
		t.Fatal(err)
	}
	err := admin.EnsureCanGrant([]string{PermUserRead, PermRoleDelete, PermUserCreate})
	if e := errors.FromError(err); e.Reason != "INSUFFICIENT_PRIVILEGE" || e.Metadata["missing"] != "role:delete,user:create" {
		t.Fatalf("EnsureCanGrant = %v, want insufficient_privilege missing role:delete,user:create", err)
	}
	if super.EnsureCanGrant(AllPermissionCodes()) != nil {
		t.Fatal("a super user cannot grant")
	}

	// Managing: only accounts whose permissions you cover, never a super user.
	if admin.EnsureCovers(&Access{Permissions: []string{PermUserRead}}) != nil {
		t.Fatal("cannot manage a less privileged account")
	}
	if admin.EnsureCovers(&Access{Permissions: []string{PermSettingRead}}) == nil {
		t.Fatal("managed an account holding a permission the actor lacks")
	}
	if admin.EnsureCovers(&Access{IsSuper: true}) == nil {
		t.Fatal("a non-super user managed a super user")
	}
	if ensureCanAssign(admin, []*Role{{IsSuper: true}}) == nil {
		t.Fatal("a non-super user assigned the super role")
	}
}

func TestRequire(t *testing.T) {
	if _, err := Require(context.Background(), PermUserRead); !errors.IsUnauthorized(err) {
		t.Fatalf("no principal: %v, want 401", err)
	}
	ctx := WithPrincipal(context.Background(), &Principal{User: &User{}, Session: &Session{}, Access: &Access{Permissions: []string{PermUserRead}}})
	if _, err := Require(ctx, PermUserRead); err != nil {
		t.Fatal(err)
	}
	_, err := Require(ctx, PermUserRead, PermUserCreate)
	if e := errors.FromError(err); e.Code != 403 || e.Metadata["missing"] != "user:create" {
		t.Fatalf("Require = %v, want 403 missing user:create", err)
	}
}

func TestValidCodes(t *testing.T) {
	codes, err := validCodes([]string{PermUserRead, PermRoleRead, PermUserRead})
	if err != nil || len(codes) != 2 || codes[0] != PermRoleRead {
		t.Fatalf("validCodes = %v, %v; want sorted unique", codes, err)
	}
	if _, err := validCodes([]string{PermUserRead, "nope:read"}); errors.FromError(err).Metadata["unknown"] != "nope:read" {
		t.Fatalf("unknown code: %v", err)
	}
}

// --- Fake repos for unit tests ---

type fakeUserRepo struct {
	byID           map[uuid.UUID]*User
	byEmail        map[string]*User
	created        []*User
	addedIdentity  bool
	markedVerified bool
	updatedHash    string
}

func (r *fakeUserRepo) Get(_ context.Context, id uuid.UUID) (*User, error) {
	if u, ok := r.byID[id]; ok {
		return u, nil
	}
	return nil, ErrUserNotFound
}

func (r *fakeUserRepo) GetByEmail(_ context.Context, email string) (*User, error) {
	if u, ok := r.byEmail[email]; ok {
		return u, nil
	}
	return nil, ErrUserNotFound
}

func (r *fakeUserRepo) List(context.Context, UserFilter) ([]*User, int, error) { return nil, 0, nil }
func (r *fakeUserRepo) Create(_ context.Context, u *User, _ []uuid.UUID) (*User, error) {
	if u.ID == uuid.Nil {
		u.ID = uuid.New()
	}
	r.created = append(r.created, u)
	if r.byEmail != nil {
		r.byEmail[u.Email] = u
	}
	return u, nil
}
func (r *fakeUserRepo) Update(_ context.Context, id uuid.UUID, _ UserChanges) (*User, error) {
	return r.byID[id], nil
}
func (r *fakeUserRepo) SetPasswordHash(_ context.Context, _ uuid.UUID, hash string) error {
	r.updatedHash = hash
	return nil
}
func (r *fakeUserRepo) SetDisplayName(_ context.Context, id uuid.UUID, _ string) (*User, error) {
	return r.byID[id], nil
}
func (r *fakeUserRepo) MarkEmailVerified(context.Context, uuid.UUID) error {
	r.markedVerified = true
	return nil
}
func (r *fakeUserRepo) TouchLastLogin(context.Context, uuid.UUID) error { return nil }
func (r *fakeUserRepo) Roles(_ context.Context, id uuid.UUID) ([]*Role, error) {
	if u, ok := r.byID[id]; ok {
		return u.Roles, nil
	}
	return nil, ErrUserNotFound
}
func (r *fakeUserRepo) GetByIdentity(context.Context, string, string) (*User, error) {
	return nil, ErrUserNotFound
}
func (r *fakeUserRepo) AddIdentity(context.Context, uuid.UUID, UserIdentity) error {
	r.addedIdentity = true
	return nil
}
func (r *fakeUserRepo) CreateWithIdentity(_ context.Context, u *User, _ []uuid.UUID, _ UserIdentity) (*User, error) {
	return u, nil
}

type fakeRoleRepo struct {
	byID    map[uuid.UUID]*Role
	byCode  map[string]*Role
	updated bool
	deleted bool
}

func (r *fakeRoleRepo) List(context.Context) ([]*Role, error) { return nil, nil }
func (r *fakeRoleRepo) Get(_ context.Context, id uuid.UUID) (*Role, error) {
	if role, ok := r.byID[id]; ok {
		return role, nil
	}
	return nil, ErrRoleNotFound
}
func (r *fakeRoleRepo) GetByCode(_ context.Context, code string) (*Role, error) {
	if role, ok := r.byCode[code]; ok {
		return role, nil
	}
	return nil, ErrRoleNotFound
}
func (r *fakeRoleRepo) GetMany(context.Context, []uuid.UUID) ([]*Role, error) { return nil, nil }
func (r *fakeRoleRepo) Create(_ context.Context, role *Role) (*Role, error)   { return role, nil }
func (r *fakeRoleRepo) Update(_ context.Context, id uuid.UUID, _ RoleChanges) (*Role, error) {
	r.updated = true
	return r.byID[id], nil
}
func (r *fakeRoleRepo) Delete(context.Context, uuid.UUID) error {
	r.deleted = true
	return nil
}
func (r *fakeRoleRepo) UserCounts(context.Context, []uuid.UUID) (map[uuid.UUID]int, error) {
	return map[uuid.UUID]int{}, nil
}

type fakeAuthStateRepo struct {
	cachedAccess      *Access
	accessVersion     string
	writtenVersion    string
	writtenAccess     *Access
	createdSessions   []string
	revokedSession    []string
	revokedKeepHashes []string
	hitKeys           []string
	onCachedAccess    func()
	issuedKinds       []EmailTokenKind
	revokedLinks      []uuid.UUID
	revokedTTLs       []time.Duration
	refuseHits        bool
}

func (s *fakeAuthStateRepo) CreateSession(_ context.Context, _ uuid.UUID, _, _ string, _ time.Duration) (string, error) {
	tok := secure.NewToken()
	s.createdSessions = append(s.createdSessions, tok)
	return tok, nil
}
func (s *fakeAuthStateRepo) GetSession(context.Context, string, time.Duration) (*Session, error) {
	return nil, nil
}
func (s *fakeAuthStateRepo) RevokeSession(_ context.Context, sess *Session) error {
	s.revokedSession = append(s.revokedSession, sess.TokenHash)
	return nil
}
func (s *fakeAuthStateRepo) RevokeSessions(_ context.Context, _ uuid.UUID, keep string) error {
	s.revokedKeepHashes = append(s.revokedKeepHashes, keep)
	return nil
}
func (s *fakeAuthStateRepo) SaveOIDCLogin(context.Context, string, *OIDCLogin, time.Duration) error {
	return nil
}
func (s *fakeAuthStateRepo) TakeOIDCLogin(context.Context, string) (*OIDCLogin, error) {
	return nil, nil
}
func (s *fakeAuthStateRepo) IssueEmailToken(_ context.Context, kind EmailTokenKind, _ uuid.UUID, _ time.Duration) (string, error) {
	s.issuedKinds = append(s.issuedKinds, kind)
	return "tok", nil
}
func (s *fakeAuthStateRepo) ConsumeEmailToken(context.Context, EmailTokenKind, string) (uuid.UUID, error) {
	return uuid.Nil, nil
}
func (s *fakeAuthStateRepo) RevokeEmailTokens(_ context.Context, kind EmailTokenKind, id uuid.UUID, ttl time.Duration) error {
	if kind == PasswordResetToken {
		s.revokedLinks = append(s.revokedLinks, id)
		s.revokedTTLs = append(s.revokedTTLs, ttl)
	}
	return nil
}
func (s *fakeAuthStateRepo) Hit(_ context.Context, scope, ident string, _ int, _ time.Duration) (bool, error) {
	s.hitKeys = append(s.hitKeys, scope+":"+ident)
	return !s.refuseHits, nil
}
func (s *fakeAuthStateRepo) ResetHits(context.Context, string, string) error { return nil }
func (s *fakeAuthStateRepo) CachedAccess(context.Context, uuid.UUID) (*Access, string, error) {
	if s.onCachedAccess != nil {
		s.onCachedAccess()
	}
	return s.cachedAccess, s.accessVersion, nil
}
func (s *fakeAuthStateRepo) CacheAccess(_ context.Context, _ uuid.UUID, version string, a *Access) error {
	s.writtenVersion = version
	s.writtenAccess = a
	return nil
}
func (s *fakeAuthStateRepo) InvalidateAccess(context.Context, uuid.UUID) error { return nil }
func (s *fakeAuthStateRepo) InvalidateAllAccess(context.Context) error         { return nil }
func (s *fakeAuthStateRepo) PruneSessionIndexes(context.Context) (int, error)  { return 0, nil }

func TestLoadAccessPropagatesVersion(t *testing.T) {
	uid := uuid.New()
	users := &fakeUserRepo{byID: map[uuid.UUID]*User{
		uid: {ID: uid, Roles: []*Role{{Permissions: []string{PermUserRead}}}},
	}}
	state := &fakeAuthStateRepo{accessVersion: "7:3"}
	got, err := loadAccess(context.Background(), users, state, uid)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Has(PermUserRead) {
		t.Fatalf("got access = %+v", got)
	}
	if state.writtenVersion != "7:3" {
		t.Fatalf("CacheAccess received version %q, want %q", state.writtenVersion, "7:3")
	}
}

func TestUserUpdateEnsureCoversUsesFreshDBNotStaleCache(t *testing.T) {
	targetID := uuid.New()
	actorID := uuid.New()
	// Target user has PermSettingUpdate in DB, while Redis cache still holds stale empty permissions.
	users := &fakeUserRepo{byID: map[uuid.UUID]*User{
		targetID: {
			ID:     targetID,
			Status: UserActive,
			Roles:  []*Role{{Permissions: []string{PermSettingUpdate}}},
		},
	}}
	state := &fakeAuthStateRepo{
		cachedAccess:  &Access{Permissions: []string{}}, // stale cache!
		accessVersion: "1:0",
	}
	uc := NewUserUsecase(users, &fakeRoleRepo{}, state, nil, nil)
	ctx := WithPrincipal(context.Background(), &Principal{
		User:   &User{ID: actorID},
		Access: &Access{Permissions: []string{PermUserUpdate}}, // lacks PermSettingUpdate
	})
	newName := "Hijacked"
	if _, err := uc.Update(ctx, targetID, UserUpdate{DisplayName: &newName}); !stderrors.Is(err, ErrInsufficientManage) {
		t.Fatalf("Update with stale cache = %v, want ErrInsufficientManage", err)
	}
}

func TestRoleUsecaseBlocksTamperingWithHigherPrivilegedRole(t *testing.T) {
	roleID := uuid.New()
	roles := &fakeRoleRepo{byID: map[uuid.UUID]*Role{
		roleID: {
			ID:          roleID,
			Code:        "ops_admin",
			Name:        "Ops Admin",
			Permissions: []string{PermUserRead, PermSettingUpdate},
		},
	}}
	uc := NewRoleUsecase(roles, &fakeAuthStateRepo{})
	actorCtx := WithPrincipal(context.Background(), &Principal{
		User:   &User{ID: uuid.New()},
		Access: &Access{Permissions: []string{PermRoleUpdate, PermRoleDelete, PermUserRead}}, // lacks PermSettingUpdate
	})

	// Attempting to strip PermSettingUpdate from ops_admin must fail.
	stripped := []string{PermUserRead}
	if _, err := uc.Update(actorCtx, roleID, RoleUpdate{Permissions: &stripped}); !stderrors.Is(err, ErrInsufficientGrant) {
		t.Fatalf("Update stripping higher perm = %v, want ErrInsufficientGrant", err)
	}
	// Attempting to rename ops_admin must also fail.
	newName := "Renamed"
	if _, err := uc.Update(actorCtx, roleID, RoleUpdate{Name: &newName}); !stderrors.Is(err, ErrInsufficientGrant) {
		t.Fatalf("Update renaming higher role = %v, want ErrInsufficientGrant", err)
	}
	// Attempting to delete ops_admin must fail.
	if err := uc.Delete(actorCtx, roleID); !stderrors.Is(err, ErrInsufficientGrant) {
		t.Fatalf("Delete higher role = %v, want ErrInsufficientGrant", err)
	}
	if roles.updated || roles.deleted {
		t.Fatal("higher-privileged role was mutated")
	}
}

func TestAccountChangePasswordRotatesSession(t *testing.T) {
	uid := uuid.New()
	oldHash := secure.HashPassword("old-password-1")
	users := &fakeUserRepo{byID: map[uuid.UUID]*User{
		uid: {ID: uid, PasswordHash: oldHash},
	}}
	state := &fakeAuthStateRepo{}
	uc := NewAccountUsecase(users, state, &fakeAdminAPIKeyRepo{}, nil)
	oldSessHash := secure.HashToken("old-session-token")
	ctx := WithPrincipal(context.Background(), &Principal{
		User:    &User{ID: uid, PasswordHash: oldHash},
		Session: &Session{TokenHash: oldSessHash, UserID: uid},
		Access:  &Access{},
	})

	newTok, err := uc.ChangePassword(ctx, "old-password-1", "new-password-2", Client{IP: "203.0.113.5", UserAgent: "test"})
	if err != nil {
		t.Fatal(err)
	}
	if newTok == "" || len(state.createdSessions) != 1 || state.createdSessions[0] != newTok {
		t.Fatalf("expected one new rotated session, got %q / %v", newTok, state.createdSessions)
	}
	if len(state.revokedKeepHashes) != 1 || state.revokedKeepHashes[0] != secure.HashToken(newTok) {
		t.Fatalf("RevokeSessions keep hash = %v, want new session hash", state.revokedKeepHashes)
	}
	if len(state.revokedSession) != 1 || state.revokedSession[0] != oldSessHash {
		t.Fatalf("old session not explicitly revoked: %v", state.revokedSession)
	}
	if !secure.VerifyPassword(users.updatedHash, "new-password-2") {
		t.Fatal("password hash was not updated")
	}
}

func TestAuthUsecaseBucketsIPv6RateLimitKeys(t *testing.T) {
	state := &fakeAuthStateRepo{}
	users := &fakeUserRepo{byEmail: map[string]*User{}}
	settings := newMemSettingRepo()
	uc := NewAuthUsecase(users, &fakeRoleRepo{}, settings, state, nil, nil, nil, nil)

	_, _ = uc.Login(context.Background(), "nobody@example.com", "wrong-pass", "", Client{IP: "2001:db8:abcd:12::1234"})
	if len(state.hitKeys) == 0 || state.hitKeys[0] != "login_ip:2001:db8:abcd:12::/64" {
		t.Fatalf("rate limit hit keys = %v, want IPv6 /64 bucket", state.hitKeys)
	}
}

func TestRegisterExistingEmailRunsDummyArgonWork(t *testing.T) {
	now := time.Now()
	state := &fakeAuthStateRepo{}
	users := &fakeUserRepo{byEmail: map[string]*User{
		"taken@example.com": {ID: uuid.New(), Email: "taken@example.com", Status: UserActive, EmailVerifiedAt: &now},
	}}
	settings := newMemSettingRepo()
	uc := NewAuthUsecase(users, &fakeRoleRepo{}, settings, state, nil, nil, nil, nil)

	start := time.Now()
	res, err := uc.Register(context.Background(), "taken@example.com", "some-password-1", "Taken", "", Client{IP: "203.0.113.10"})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("Register existing email returned error: %v", err)
	}
	if res.SessionToken != "" {
		t.Fatal("Register existing email should not issue a session")
	}
	// Dummy Argon2id (m=19MiB, t=2, p=1) always takes at least a few milliseconds.
	if elapsed < time.Millisecond {
		t.Fatalf("Register existing email returned in %v; expected dummy Argon2id work", elapsed)
	}
}

// A password set by any means ends the reset links issued before it; one's
// own is changed only with the current one, and guessing it is limited.
func TestPasswordChangesEndResetLinksAndNeedTheCurrentOne(t *testing.T) {
	uid := uuid.New()
	hash := secure.HashPassword("old-password-1")
	users := &fakeUserRepo{byID: map[uuid.UUID]*User{uid: {ID: uid, PasswordHash: hash, Status: UserActive}}}
	state := &fakeAuthStateRepo{}
	self := WithPrincipal(context.Background(), &Principal{
		User:    &User{ID: uid, PasswordHash: hash},
		Session: &Session{TokenHash: "h", UserID: uid},
		Access:  &Access{IsSuper: true},
	})

	keys := &fakeAdminAPIKeyRepo{}
	if _, err := NewAccountUsecase(users, state, keys, nil).ChangePassword(self, "old-password-1", "new-password-2", Client{}); err != nil {
		t.Fatal(err)
	}
	if len(keys.deletedAllFor) != 1 || keys.deletedAllFor[0] != uid {
		t.Fatalf("admin keys revoked for %v, want %v", keys.deletedAllFor, uid)
	}
	if len(state.revokedLinks) != 1 || state.revokedLinks[0] != uid {
		t.Fatalf("reset links revoked for %v; want the user's", state.revokedLinks)
	}
	if want := time.Duration(maxPasswordResetTTLSeconds) * time.Second; len(state.revokedTTLs) != 1 || state.revokedTTLs[0] != want {
		t.Fatalf("reset link revocation TTL = %v; want %v (maxPasswordResetTTLSeconds)", state.revokedTTLs, want)
	}

	newPass := "another-password-3"
	if _, err := NewUserUsecase(users, &fakeRoleRepo{}, state, nil, nil).Update(self, uid, UserUpdate{Password: &newPass}); !stderrors.Is(err, ErrForbidden) {
		t.Fatalf("setting one's own password without the current one = %v; want ErrForbidden", err)
	}

	limited := &fakeAuthStateRepo{refuseHits: true}
	if _, err := NewAccountUsecase(users, limited, keys, nil).ChangePassword(self, "old-password-1", "x-password-4", Client{}); !stderrors.Is(err, ErrRateLimited) {
		t.Fatalf("ChangePassword over the limit = %v; want ErrRateLimited", err)
	}
}

type fakeMailQueue struct {
	sent []*Email
}

func (q *fakeMailQueue) EnqueueEmail(_ context.Context, e *Email) error {
	q.sent = append(q.sent, e)
	return nil
}

type fakeAdminAPIKeyRepo struct {
	deletedAllFor []uuid.UUID
}

func (r *fakeAdminAPIKeyRepo) ListByUser(context.Context, uuid.UUID) ([]*AdminAPIKey, error) {
	return nil, nil
}
func (r *fakeAdminAPIKeyRepo) GetByHash(context.Context, string) (*AdminAPIKey, error) {
	return nil, ErrAdminAPIKeyNotFound
}
func (r *fakeAdminAPIKeyRepo) Create(_ context.Context, k *AdminAPIKey) (*AdminAPIKey, error) {
	return k, nil
}
func (r *fakeAdminAPIKeyRepo) TouchLastUsed(context.Context, uuid.UUID, time.Time) error { return nil }
func (r *fakeAdminAPIKeyRepo) DeleteByUser(context.Context, uuid.UUID, uuid.UUID) error  { return nil }
func (r *fakeAdminAPIKeyRepo) DeleteAllByUser(_ context.Context, userID uuid.UUID) error {
	r.deletedAllFor = append(r.deletedAllFor, userID)
	return nil
}

func TestRegisterWithoutVerificationDoesNotMarkEmailVerified(t *testing.T) {
	state := &fakeAuthStateRepo{}
	users := &fakeUserRepo{byEmail: map[string]*User{}}
	roles := &fakeRoleRepo{byCode: map[string]*Role{RoleUser: {ID: uuid.New(), Code: RoleUser}}}
	settings := newMemSettingRepo()
	_ = settings.Save(context.Background(), settingAuth, AuthSettings{
		RegistrationEnabled:       true,
		EmailVerificationRequired: false,
	})
	uc := NewAuthUsecase(users, roles, settings, state, nil, nil, nil, nil)

	res, err := uc.Register(context.Background(), "victim@example.com", "attacker-pass-1", "Attacker", "", Client{IP: "203.0.113.10"})
	if err != nil {
		t.Fatalf("Register without verification: %v", err)
	}
	if res.SessionToken == "" {
		t.Fatal("expected immediate session when email verification is not required")
	}
	if len(users.created) != 1 || users.created[0].EmailVerified() {
		t.Fatalf("created user EmailVerified() = %v; must remain unverified so OIDC cannot auto-link", users.created[0].EmailVerified())
	}

	// OIDC must refuse to auto-link this pre-registered account.
	_, err = uc.oidcUser(context.Background(), &OIDCSettings{Issuer: "https://idp.example.com"}, &OIDCIdentity{
		Subject: "sub-victim", Email: "victim@example.com", EmailVerified: true,
	})
	if !stderrors.Is(err, ErrSSOUnverifiedAutoLink) {
		t.Fatalf("oidcUser on non-verified registration = %v; want ErrSSOUnverifiedAutoLink", err)
	}
}

func TestRegisterDuplicateUnverifiedSendsResetNotVerification(t *testing.T) {
	state := &fakeAuthStateRepo{}
	mail := &fakeMailQueue{}
	users := &fakeUserRepo{byEmail: map[string]*User{
		"victim@example.com": {ID: uuid.New(), Email: "victim@example.com", Status: UserActive},
	}}
	settings := newMemSettingRepo()
	_ = settings.Save(context.Background(), settingAuth, AuthSettings{
		RegistrationEnabled:       true,
		EmailVerificationRequired: true,
	})
	uc := NewAuthUsecase(users, &fakeRoleRepo{}, settings, state, nil, mail, nil, nil)

	res, err := uc.Register(context.Background(), "victim@example.com", "victim-pass-1", "Victim", "", Client{IP: "203.0.113.20"})
	if err != nil || res.SessionToken != "" {
		t.Fatalf("duplicate Register = (%+v, %v); want empty session without error", res, err)
	}
	if len(state.issuedKinds) != 1 || state.issuedKinds[0] != PasswordResetToken {
		t.Fatalf("issued token kinds = %v; want [PasswordResetToken], never EmailVerifyToken", state.issuedKinds)
	}
	if len(mail.sent) != 1 {
		t.Fatalf("sent mails = %d; want 1 reset email", len(mail.sent))
	}
}
