package data

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/aapeli/suno2api-go/internal/biz"
	"github.com/aapeli/suno2api-go/internal/conf"

	"github.com/google/uuid"
)

func TestBuiltinRolesAndUserRules(t *testing.T) {
	d := newIntegrationData(t)
	ctx := context.Background()
	users, roles := NewUserRepo(d), NewRoleRepo(d)

	super, err := roles.GetByCode(ctx, biz.RoleSuperadmin)
	if err != nil || !super.IsSuper || !super.IsBuiltin {
		t.Fatalf("superadmin = %+v, %v; want a built-in super role", super, err)
	}
	if _, err := roles.GetByCode(ctx, biz.RoleUser); err != nil {
		t.Fatal("the built-in user role is missing:", err)
	}
	// Running the seed again (another instance starting) changes nothing.
	if err := ensureIAM(ctx, d.db); err != nil {
		t.Fatal(err)
	}
	all, _ := roles.List(ctx)
	if len(all) != 2 {
		t.Fatalf("got %d roles after a second seed, want 2", len(all))
	}

	a, err := users.Create(ctx, &biz.User{Email: "a@example.com", PasswordHash: "h", Status: biz.UserActive}, []uuid.UUID{super.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := users.Create(ctx, &biz.User{Email: "a@example.com", PasswordHash: "h", Status: biz.UserActive}, nil); !errors.Is(err, biz.ErrEmailTaken) {
		t.Fatalf("duplicate email: %v, want ErrEmailTaken", err)
	}
	if _, err := users.Create(ctx, &biz.User{Email: "Upper@example.com", PasswordHash: "h", Status: biz.UserActive}, nil); err == nil {
		t.Fatal("the database accepted an email that is not lowercase")
	}

	// The only active super user cannot be disabled or demoted.
	disabled := biz.UserDisabled
	if _, err := users.Update(ctx, a.ID, biz.UserChanges{Status: &disabled}); !errors.Is(err, biz.ErrLastSuperadmin) {
		t.Fatalf("disable last super user: %v, want ErrLastSuperadmin", err)
	}
	none := []uuid.UUID{}
	if _, err := users.Update(ctx, a.ID, biz.UserChanges{RoleIDs: &none}); !errors.Is(err, biz.ErrLastSuperadmin) {
		t.Fatalf("demote last super user: %v, want ErrLastSuperadmin", err)
	}
	if got, _ := users.Get(ctx, a.ID); got.Status != biz.UserActive || len(got.Roles) != 1 {
		t.Fatalf("a refused change was applied: %+v", got)
	}
	// With a second super user it is allowed.
	b, err := users.Create(ctx, &biz.User{Email: "b@example.com", PasswordHash: "h", Status: biz.UserActive}, []uuid.UUID{super.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := users.Update(ctx, a.ID, biz.UserChanges{Status: &disabled}); err != nil {
		t.Fatal(err)
	}
	counts, err := roles.UserCounts(ctx, []uuid.UUID{super.ID})
	if err != nil || counts[super.ID] != 2 {
		t.Fatalf("UserCounts = %v, %v; want 2", counts, err)
	}

	// Recovery codes are single-use and replaced on re-enrolment.
	if err := users.EnableTotp(ctx, b.ID, "sealed", []string{"h1", "h2"}); err != nil {
		t.Fatal(err)
	}
	if ok, _ := users.UseRecoveryCode(ctx, b.ID, "h1"); !ok {
		t.Fatal("a fresh recovery code was refused")
	}
	if ok, _ := users.UseRecoveryCode(ctx, b.ID, "h1"); ok {
		t.Fatal("a recovery code worked twice")
	}
	if ok, _ := users.UseRecoveryCode(ctx, a.ID, "h2"); ok {
		t.Fatal("another user's recovery code was accepted")
	}
	if n, _ := users.CountRecoveryCodes(ctx, b.ID); n != 1 {
		t.Fatalf("%d codes left, want 1", n)
	}
	if err := users.DisableTotp(ctx, b.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := users.Get(ctx, b.ID); got.TotpEnabled() || got.TotpSecretEncrypted != nil {
		t.Fatal("DisableTotp left the secret")
	}
}

func TestRetiredPermissionsArePruned(t *testing.T) {
	d := newIntegrationData(t)
	ctx := context.Background()
	r, err := d.db.Role.Create().SetCode("ops").SetName("Ops").SetPermissions([]string{biz.PermUserRead, "proxy:read"}).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := ensureIAM(ctx, d.db); err != nil {
		t.Fatal(err)
	}
	got, _ := NewRoleRepo(d).Get(ctx, r.ID)
	if len(got.Permissions) != 1 || got.Permissions[0] != biz.PermUserRead {
		t.Fatalf("permissions = %v, want only user:read", got.Permissions)
	}
}

func TestAuthState(t *testing.T) {
	d := newIntegrationData(t)
	ctx := context.Background()
	s := NewAuthStateRepo(d, &conf.Auth{})
	user := uuid.New()

	t1, _ := s.CreateSession(ctx, user, "127.0.0.1", "test")
	t2, _ := s.CreateSession(ctx, user, "127.0.0.1", "test")
	keep, err := s.GetSession(ctx, t1)
	if err != nil || keep == nil || keep.UserID != user || keep.Renewed {
		t.Fatalf("GetSession = %+v, %v", keep, err)
	}
	// Only the hash is stored: the token itself is not a key.
	if n, _ := d.rdb.Exists(ctx, d.redisKey("session", t1)).Result(); n != 0 {
		t.Fatal("a raw session token is stored in Redis")
	}
	if err := s.RevokeSessions(ctx, user, keep.TokenHash); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetSession(ctx, t2); got != nil {
		t.Fatal("RevokeSessions kept another session")
	}
	if got, _ := s.GetSession(ctx, t1); got == nil {
		t.Fatal("RevokeSessions ended the kept session")
	}
	if got, _ := s.GetSession(ctx, "not-a-token"); got != nil {
		t.Fatal("an unknown token resolved to a session")
	}

	// Email tokens are single-use.
	tok, _ := s.IssueEmailToken(ctx, biz.PasswordResetToken, user, time.Minute)
	if id, _ := s.ConsumeEmailToken(ctx, biz.EmailVerifyToken, tok); id != uuid.Nil {
		t.Fatal("a reset token worked as a verification token")
	}
	if id, _ := s.ConsumeEmailToken(ctx, biz.PasswordResetToken, tok); id != user {
		t.Fatal("a fresh token was refused")
	}
	if id, _ := s.ConsumeEmailToken(ctx, biz.PasswordResetToken, tok); id != uuid.Nil {
		t.Fatal("a token worked twice")
	}

	// Pending logins allow a fixed number of attempts, then vanish.
	p, _ := s.CreatePendingLogin(ctx, user)
	for i := range 2 {
		if id, ok, _ := s.PendingLogin(ctx, p, 2); id != user || !ok {
			t.Fatalf("attempt %d refused", i+1)
		}
	}
	if _, ok, _ := s.PendingLogin(ctx, p, 2); ok {
		t.Fatal("an attempt over the limit was allowed")
	}
	if id, _, _ := s.PendingLogin(ctx, p, 2); id != uuid.Nil {
		t.Fatal("the pending login survived running out of attempts")
	}

	// Fixed-window rate limit, and reset.
	for i := range 3 {
		if ok, _ := s.Hit(ctx, "t", "x", 3, time.Minute); !ok {
			t.Fatalf("hit %d over the limit", i+1)
		}
	}
	if ok, _ := s.Hit(ctx, "t", "x", 3, time.Minute); ok {
		t.Fatal("the fourth hit was allowed")
	}
	_ = s.ResetHits(ctx, "t", "x")
	if ok, _ := s.Hit(ctx, "t", "x", 3, time.Minute); !ok {
		t.Fatal("ResetHits did not reset")
	}

	// Access cache: per user and global invalidation.
	_ = s.CacheAccess(ctx, user, &biz.Access{Permissions: []string{biz.PermUserRead}})
	if a, _ := s.CachedAccess(ctx, user); a == nil || !a.Has(biz.PermUserRead) {
		t.Fatal("cached access lost")
	}
	_ = s.InvalidateAllAccess(ctx)
	if a, _ := s.CachedAccess(ctx, user); a != nil {
		t.Fatal("access survived a global invalidation")
	}
}
