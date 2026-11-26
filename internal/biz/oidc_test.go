package biz

import (
	"context"
	"errors"
	"testing"

	"github.com/aapeli/suno2api-go/internal/pkg/secure"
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
	for _, perm := range []string{PermSettingUpdate, PermUserUpdate, PermRoleUpdate} {
		if !isPrivilegedForSSOAutoLink(&Access{Permissions: []string{perm}}) {
			t.Fatalf("account with %s must not be auto-linked", perm)
		}
	}
	if isPrivilegedForSSOAutoLink(&Access{Permissions: []string{PermSettingRead}}) {
		t.Fatal("read-only account should remain eligible for email auto-link")
	}
}

func TestSaveOIDC_RequiresSuperForProviderChangeAndClearsSecret(t *testing.T) {
	box, err := secure.NewBox("0123456789abcdef0123456789abcdef", "oidc-test")
	if err != nil {
		t.Fatal(err)
	}
	repo := newMemSettingRepo()
	initial := OIDCSettings{
		Enabled:            false,
		Issuer:             "https://old.example.com",
		ClientID:           "old-client",
		ClientSecretSealed: box.Seal("old-secret"),
	}
	if err := repo.Save(context.Background(), settingOIDC, initial); err != nil {
		t.Fatal(err)
	}
	uc := NewSettingUsecase(repo, nil, box, nil, nil, nil, nil, AuthOptions{})

	// Non-super with setting:update cannot change issuer or client ID.
	nonSuperCtx := WithPrincipal(context.Background(), &Principal{
		User:   &User{Email: "admin@example.com"},
		Access: &Access{Permissions: []string{PermSettingUpdate}},
	})
	_, err = uc.SaveOIDC(nonSuperCtx, OIDCSettingsInput{
		OIDCSettings: OIDCSettings{
			Issuer:   "https://evil.example.com",
			ClientID: "old-client",
		},
	})
	if !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden for non-super issuer change, got %v", err)
	}

	// Super admin changing issuer without re-entering secret clears old sealed secret.
	superCtx := WithPrincipal(context.Background(), &Principal{
		User:   &User{Email: "super@example.com"},
		Access: &Access{IsSuper: true},
	})
	saved, err := uc.SaveOIDC(superCtx, OIDCSettingsInput{
		OIDCSettings: OIDCSettings{
			Issuer:   "https://new.example.com",
			ClientID: "old-client",
		},
	})
	if err != nil {
		t.Fatalf("super admin SaveOIDC failed: %v", err)
	}
	if saved.ClientSecretSealed != "" {
		t.Fatal("expected ClientSecretSealed to be cleared when issuer changes without new secret")
	}
}
