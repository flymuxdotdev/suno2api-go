package biz

import "testing"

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
