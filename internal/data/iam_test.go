package data

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"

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
	_, err = users.Create(ctx, &biz.User{Email: "b@example.com", PasswordHash: "h", Status: biz.UserActive}, []uuid.UUID{super.ID})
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

}

func TestUnrecognizedPermissionsArePreserved(t *testing.T) {
	d := newIntegrationData(t)
	ctx := context.Background()
	r, err := d.db.Role.Create().SetCode("ops").SetName("Ops").SetPermissions([]string{biz.PermUserRead, "future:perm"}).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := ensureIAM(ctx, d.db); err != nil {
		t.Fatal(err)
	}
	got, _ := NewRoleRepo(d).Get(ctx, r.ID)
	if len(got.Permissions) != 2 || got.Permissions[0] != biz.PermUserRead || got.Permissions[1] != "future:perm" {
		t.Fatalf("permissions = %v, want unrecognized future permission preserved", got.Permissions)
	}
}

func TestAuthState(t *testing.T) {
	d := newIntegrationData(t)
	ctx := context.Background()
	s := NewAuthStateRepo(d)
	user := uuid.New()

	t1, _ := s.CreateSession(ctx, user, "127.0.0.1", "test", time.Hour)
	t2, _ := s.CreateSession(ctx, user, "127.0.0.1", "test", time.Hour)
	// The user session index must expire at maxSessionLifetime (not the shorter
	// current sessionTTL) so shortening sessionTTL never orphans older sessions.
	if idxTTL, err := d.rdb.TTL(ctx, redisKey("user_sessions", user.String())).Result(); err != nil || idxTTL < maxSessionLifetime-time.Minute {
		t.Fatalf("user_sessions TTL = %v (err=%v); want ~%v", idxTTL, err, maxSessionLifetime)
	}
	keep, err := s.GetSession(ctx, t1, time.Hour)
	if err != nil || keep == nil || keep.UserID != user || keep.Renewed {
		t.Fatalf("GetSession = %+v, %v", keep, err)
	}
	// Only the hash is stored: the token itself is not a key.
	if n, _ := d.rdb.Exists(ctx, redisKey("session", t1)).Result(); n != 0 {
		t.Fatal("a raw session token is stored in Redis")
	}
	if err := s.RevokeSessions(ctx, user, keep.TokenHash); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetSession(ctx, t2, time.Hour); got != nil {
		t.Fatal("RevokeSessions kept another session")
	}
	if got, _ := s.GetSession(ctx, t1, time.Hour); got == nil {
		t.Fatal("RevokeSessions ended the kept session")
	}
	if got, _ := s.GetSession(ctx, "not-a-token", time.Hour); got != nil {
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

	// A revocation ends the tokens issued before it, and only those.
	before, _ := s.IssueEmailToken(ctx, biz.PasswordResetToken, user, time.Minute)
	if err := s.RevokeEmailTokens(ctx, biz.PasswordResetToken, user, time.Minute); err != nil {
		t.Fatal(err)
	}
	after, _ := s.IssueEmailToken(ctx, biz.PasswordResetToken, user, time.Minute)
	if id, _ := s.ConsumeEmailToken(ctx, biz.PasswordResetToken, before); id != uuid.Nil {
		t.Fatal("a reset link issued before the revocation still worked")
	}
	if id, _ := s.ConsumeEmailToken(ctx, biz.PasswordResetToken, after); id != user {
		t.Fatal("a reset link issued after the revocation was refused")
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

	// Access cache: per user and global invalidation, plus stale version write guard.
	_, ver, err := s.CachedAccess(ctx, user)
	if err != nil {
		t.Fatal(err)
	}
	_ = s.CacheAccess(ctx, user, ver, &biz.Access{Permissions: []string{biz.PermUserRead}})
	if a, _, _ := s.CachedAccess(ctx, user); a == nil || !a.Has(biz.PermUserRead) {
		t.Fatal("cached access lost")
	}
	_ = s.InvalidateAllAccess(ctx)
	if a, _, _ := s.CachedAccess(ctx, user); a != nil {
		t.Fatal("access survived a global invalidation")
	}
	// Writing with the stale pre-invalidation version must not poison the bumped version.
	_ = s.CacheAccess(ctx, user, ver, &biz.Access{Permissions: []string{biz.PermUserRead}})
	if a, _, _ := s.CachedAccess(ctx, user); a != nil {
		t.Fatal("stale version poisoned the access cache after global invalidation")
	}
}
