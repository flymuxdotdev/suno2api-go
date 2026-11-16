package biz

import (
	"context"
	"testing"

	"github.com/go-kratos/kratos/v3/errors"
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
	if _, err := validCodes([]string{PermUserRead, "proxy:read"}); errors.FromError(err).Metadata["unknown"] != "proxy:read" {
		t.Fatalf("unknown code: %v", err)
	}
}
