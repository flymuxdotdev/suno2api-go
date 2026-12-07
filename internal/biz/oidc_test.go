package biz

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/aapeli/suno2api-go/internal/pkg/secure"

	kerrors "github.com/go-kratos/kratos/v3/errors"
	"github.com/google/uuid"
)

func TestSafeRedirect(t *testing.T) {
	for in, want := range map[string]string{
		"":                       "/",
		"/users?page=2#top":      "/users?page=2#top",
		"//evil.example":         "/",
		"/\\evil.example":        "/",
		"https://evil.example/":  "/",
		"javascript:alert(1)":    "/",
		"users":                  "/",
		"/ok\r\nSet-Cookie: x=1": "/",
	} {
		if got := SafeRedirect(in); got != want {
			t.Errorf("SafeRedirect(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestValidIssuer(t *testing.T) {
	for issuer, ok := range map[string]bool{
		"https://sso.example.com":          true,
		"https://sso.example.com/realms/a": true,
		"http://localhost:18000":           true,
		"http://127.0.0.1:18000":           true,
		"http://sso.example.com":           false,
		"https://sso.example.com/?x=1":     false,
		"https://user:pw@sso.example.com":  false,
		"sso.example.com":                  false,
		"ftp://sso.example.com":            false,
	} {
		if err := validIssuer(issuer); (err == nil) != ok {
			t.Errorf("validIssuer(%q) = %v, want ok=%v", issuer, err, ok)
		}
	}
}

func TestOIDCSettingsDomains(t *testing.T) {
	s := OIDCSettings{AllowedEmailDomains: []string{"example.com"}}
	if !s.domainAllowed("a@example.com") || s.domainAllowed("a@sub.example.com") || s.domainAllowed("a@example.com.evil") {
		t.Fatal("domain allowlist is not exact")
	}
	if !(&OIDCSettings{}).domainAllowed("a@any.org") {
		t.Fatal("an empty allowlist must allow every domain")
	}
}

func TestIsPrivilegedForSSOAutoLink(t *testing.T) {
	if !isPrivilegedForSSOAutoLink(&Access{IsSuper: true}) {
		t.Fatal("super admin must not be auto-linked")
	}
	for _, perm := range []string{PermSettingRead, PermSettingUpdate, PermUserRead, PermUserUpdate, PermRoleUpdate, PermUsageRead} {
		if !isPrivilegedForSSOAutoLink(&Access{Permissions: []string{perm}}) {
			t.Fatalf("account with %s must not be auto-linked", perm)
		}
	}
	if isPrivilegedForSSOAutoLink(&Access{Permissions: nil}) {
		t.Fatal("account with zero permissions should remain eligible for email auto-link")
	}
	if isPrivilegedForSSOAutoLink(&Access{Permissions: []string{}}) {
		t.Fatal("account with empty permissions should remain eligible for email auto-link")
	}
}

type stubOIDCProvider struct {
	discoverErr error
	discovery   *OIDCDiscovery
}

func (s *stubOIDCProvider) Discover(_ context.Context, _ string) (*OIDCDiscovery, error) {
	if s.discoverErr != nil {
		return nil, s.discoverErr
	}
	if s.discovery != nil {
		return s.discovery, nil
	}
	return &OIDCDiscovery{
		Issuer:                "https://sso.example.com",
		AuthorizationEndpoint: "https://sso.example.com/auth",
		TokenEndpoint:         "https://sso.example.com/token",
	}, nil
}

func (s *stubOIDCProvider) AuthCodeURL(context.Context, OIDCClient, string, string, string) (string, error) {
	return "", nil
}

func (s *stubOIDCProvider) Exchange(context.Context, OIDCClient, string, string) (*OIDCIdentity, error) {
	return nil, nil
}

func TestSaveOIDC_RequiresSuperForSensitiveFieldsAndTestOIDC(t *testing.T) {
	box, err := secure.NewBox("0123456789abcdef0123456789abcdef", "oidc-test")
	if err != nil {
		t.Fatal(err)
	}
	repo := newMemSettingRepo()
	roleID := uuid.New()
	initial := OIDCSettings{
		Enabled:             false,
		ButtonLabel:         "Corp SSO",
		Issuer:              "https://old.example.com",
		ClientID:            "old-client",
		ClientSecretSealed:  box.Seal("old-secret"),
		AllowedEmailDomains: []string{"example.com"},
		AutoCreateUsers:     false,
	}
	if err := repo.Save(context.Background(), settingOIDC, initial); err != nil {
		t.Fatal(err)
	}
	oidcProv := &stubOIDCProvider{}
	uc := NewSettingUsecase(repo, nil, box, oidcProv, nil, nil, nil, nil, nil)

	nonSuperCtx := WithPrincipal(context.Background(), &Principal{
		User:   &User{Email: "admin@example.com"},
		Access: &Access{Permissions: []string{PermSettingUpdate}},
	})
	superCtx := WithPrincipal(context.Background(), &Principal{
		User:   &User{Email: "super@example.com"},
		Access: &Access{IsSuper: true},
	})

	// TestOIDC requires IsSuper.
	if _, err := uc.TestOIDC(nonSuperCtx, "https://sso.example.com"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("non-super TestOIDC = %v, want ErrForbidden", err)
	}
	if _, err := uc.TestOIDC(superCtx, "https://sso.example.com"); err != nil {
		t.Fatalf("super TestOIDC = %v", err)
	}

	// Non-super cannot change any sensitive OIDC field.
	sensitiveCases := map[string]OIDCSettingsInput{
		"issuer":                  {OIDCSettings: func() OIDCSettings { s := initial; s.Issuer = "https://evil.example.com"; return s }()},
		"client_id":               {OIDCSettings: func() OIDCSettings { s := initial; s.ClientID = "new-client"; return s }()},
		"client_secret":           {OIDCSettings: initial, ClientSecret: "new-secret"},
		"enabled":                 {OIDCSettings: func() OIDCSettings { s := initial; s.Enabled = true; return s }()},
		"allowed_email_domains":   {OIDCSettings: func() OIDCSettings { s := initial; s.AllowedEmailDomains = nil; return s }()},
		"auto_create_users":       {OIDCSettings: func() OIDCSettings { s := initial; s.AutoCreateUsers = true; return s }()},
		"default_role_id":         {OIDCSettings: func() OIDCSettings { s := initial; s.DefaultRoleID = &roleID; return s }()},
		"password_login_disabled": {OIDCSettings: func() OIDCSettings { s := initial; s.PasswordLoginDisabled = true; return s }()},
		"scopes":                  {OIDCSettings: func() OIDCSettings { s := initial; s.Scopes = []string{"profile"}; return s }()},
	}
	for name, in := range sensitiveCases {
		t.Run("non-super blocked on "+name, func(t *testing.T) {
			if _, err := uc.SaveOIDC(nonSuperCtx, in); !errors.Is(err, ErrForbidden) {
				t.Fatalf("SaveOIDC(%s) = %v, want ErrForbidden", name, err)
			}
		})
	}

	// Non-super may still change non-sensitive ButtonLabel.
	labelOnly := initial
	labelOnly.ButtonLabel = "Company Login"
	if saved, err := uc.SaveOIDC(nonSuperCtx, OIDCSettingsInput{OIDCSettings: labelOnly}); err != nil || saved.ButtonLabel != "Company Login" {
		t.Fatalf("non-super ButtonLabel update = %+v, %v", saved, err)
	}

	// Super admin changing issuer without re-entering secret keeps the stored sealed secret.
	saved, err := uc.SaveOIDC(superCtx, OIDCSettingsInput{
		OIDCSettings: OIDCSettings{
			Issuer:   "https://new.example.com",
			ClientID: "old-client",
		},
	})
	if err != nil {
		t.Fatalf("super admin SaveOIDC failed: %v", err)
	}
	if saved.ClientSecretSealed != initial.ClientSecretSealed {
		t.Fatal("expected ClientSecretSealed to be preserved when issuer changes without new secret")
	}

	// ErrOIDCDiscoveryFailed must never reflect raw upstream HTTP body.
	oidcProv.discoverErr = errors.New("oidc: 500 Internal Server Error: <html>INTERNAL_SECRET_BODY_12345</html>")
	_, err = uc.TestOIDC(superCtx, "https://sso.example.com")
	if err == nil {
		t.Fatal("expected discovery error")
	}
	se := kerrors.FromError(err)
	if strings.Contains(se.Error(), "INTERNAL_SECRET_BODY_12345") || strings.Contains(se.Metadata["detail"], "INTERNAL_SECRET_BODY_12345") {
		t.Fatalf("raw upstream response leaked in discovery error: %+v", se)
	}
}

func TestOIDCUserRefusesUnverifiedLocalAndAnyPermission(t *testing.T) {
	now := time.Now()
	unverifiedUser := &User{
		ID:     uuid.New(),
		Email:  "victim@example.com",
		Status: UserActive,
		Roles:  []*Role{{Code: RoleUser}},
	}
	privilegedUser := &User{
		ID:              uuid.New(),
		Email:           "viewer@example.com",
		Status:          UserActive,
		EmailVerifiedAt: &now,
		Roles:           []*Role{{Code: "viewer", Permissions: []string{PermUsageRead}}},
	}
	plainVerifiedUser := &User{
		ID:              uuid.New(),
		Email:           "plain@example.com",
		Status:          UserActive,
		EmailVerifiedAt: &now,
		Roles:           []*Role{{Code: RoleUser}},
	}

	users := &fakeUserRepo{
		byEmail: map[string]*User{
			unverifiedUser.Email:    unverifiedUser,
			privilegedUser.Email:    privilegedUser,
			plainVerifiedUser.Email: plainVerifiedUser,
		},
	}
	state := &fakeAuthStateRepo{}
	keys := &fakeAdminAPIKeyRepo{}
	uc := NewAuthUsecase(users, nil, nil, state, keys, nil, nil, nil)
	s := &OIDCSettings{Issuer: "https://idp.example.com"}

	// Unverified local account must not be auto-linked.
	if _, err := uc.oidcUser(context.Background(), s, &OIDCIdentity{
		Subject: "sub-1", Email: unverifiedUser.Email, EmailVerified: true,
	}); !errors.Is(err, ErrSSOUnverifiedAutoLink) {
		t.Fatalf("unverified local account: err = %v, want ErrSSOUnverifiedAutoLink", err)
	}
	if users.addedIdentity || users.markedVerified {
		t.Fatal("unverified local account was mutated on refused auto-link")
	}

	// Account with ANY permission (even read-only) must not be auto-linked.
	if _, err := uc.oidcUser(context.Background(), s, &OIDCIdentity{
		Subject: "sub-2", Email: privilegedUser.Email, EmailVerified: true,
	}); !errors.Is(err, ErrSSOAutoLinkForbidden) {
		t.Fatalf("privileged account: err = %v, want ErrSSOAutoLinkForbidden", err)
	}

	// Verified plain user with zero permissions is auto-linked, and all
	// pre-existing sessions and personal admin API keys are revoked.
	got, err := uc.oidcUser(context.Background(), s, &OIDCIdentity{
		Subject: "sub-3", Email: plainVerifiedUser.Email, EmailVerified: true,
	})
	if err != nil || got.ID != plainVerifiedUser.ID || !users.addedIdentity {
		t.Fatalf("plain verified user auto-link = %v, %v, added=%v", got, err, users.addedIdentity)
	}
	if len(state.revokedKeepHashes) != 1 || state.revokedKeepHashes[0] != "" {
		t.Fatalf("revoked session keep hashes = %v; want all existing sessions revoked", state.revokedKeepHashes)
	}
	if len(keys.deletedAllFor) != 1 || keys.deletedAllFor[0] != plainVerifiedUser.ID {
		t.Fatalf("deleted admin API keys for = %v; want [%s]", keys.deletedAllFor, plainVerifiedUser.ID)
	}
}
