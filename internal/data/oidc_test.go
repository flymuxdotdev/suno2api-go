package data

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"
)

func TestIsBlockedSSRFIP(t *testing.T) {
	blocked := []string{
		"127.0.0.1",
		"127.255.255.254",
		"::1",
		"10.0.0.1",
		"172.16.0.1",
		"192.168.1.10",
		"169.254.169.254",
		"100.64.0.1",
		"100.127.255.254",
		"fe80::1",
		"fc00::1",
		"fd12:3456::1",
		"224.0.0.1",
		"ff02::1",
		"0.0.0.0",
		"::",
		"::ffff:127.0.0.1",
		"::ffff:169.254.169.254",
		"::ffff:10.0.0.1",
		"198.18.0.1",
	}
	for _, s := range blocked {
		addr := netip.MustParseAddr(s)
		if !isBlockedSSRFIP(addr) {
			t.Errorf("isBlockedSSRFIP(%s) = false, want true", s)
		}
	}

	allowed := []string{
		"1.1.1.1",
		"8.8.8.8",
		"93.184.216.34",
		"2606:4700:4700::1111",
	}
	for _, s := range allowed {
		addr := netip.MustParseAddr(s)
		if isBlockedSSRFIP(addr) {
			t.Errorf("isBlockedSSRFIP(%s) = true, want false", s)
		}
	}
}

func TestOIDCProviderDefaultBlocksLoopbackSSRF(t *testing.T) {
	var hit bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit = true
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	p := NewOIDCProvider()
	if _, err := p.Discover(context.Background(), srv.URL); err == nil {
		t.Fatal("default OIDCProvider dialed loopback httptest server")
	}
	if hit {
		t.Fatal("loopback server received request despite SSRF DialContext guard")
	}
}

// The provider never goes through an environment proxy, which would leave
// the dial-time address check looking at the proxy instead of the IdP.
func TestOIDCClientIgnoresEnvironmentProxy(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://10.0.0.1:3128")
	t.Setenv("HTTP_PROXY", "http://10.0.0.1:3128")
	tr, ok := newHardenedOIDCHTTPClient().Transport.(*http.Transport)
	if !ok {
		t.Fatal("transport is not an *http.Transport")
	}
	if tr.Proxy != nil {
		req, _ := http.NewRequest(http.MethodGet, "https://idp.example.com/.well-known/openid-configuration", nil)
		if u, _ := tr.Proxy(req); u != nil {
			t.Fatalf("proxy = %v; want a direct connection", u)
		}
	}
}

func TestOIDCProviderBlocksRedirects(t *testing.T) {
	var targetHit bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		targetHit = true
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/.well-known/openid-configuration", http.StatusFound)
	}))
	defer redirector.Close()

	p := NewOIDCProvider(
		WithOIDCHTTPClient(&http.Client{Timeout: 5 * time.Second}),
		WithOIDCAllowLoopbackHTTP(),
	)
	if _, err := p.Discover(context.Background(), redirector.URL); err == nil {
		t.Fatal("OIDCProvider followed redirect")
	}
	if targetHit {
		t.Fatal("redirect target was contacted")
	}
}

func TestOIDCProviderRejectsDisallowedEndpointSchemes(t *testing.T) {
	cases := []struct {
		name  string
		auth  string
		token string
		jwks  string
	}{
		{"javascript auth", "javascript:alert(1)", "https://idp.example.com/token", "https://idp.example.com/jwks"},
		{"data auth", "data:text/html,<script>alert(1)</script>", "https://idp.example.com/token", "https://idp.example.com/jwks"},
		{"file token", "https://idp.example.com/auth", "file:///etc/passwd", "https://idp.example.com/jwks"},
		{"http non-loopback jwks", "https://idp.example.com/auth", "https://idp.example.com/token", "http://evil.example.com/jwks"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var srv *httptest.Server
			srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"issuer":                 srv.URL,
					"authorization_endpoint": tc.auth,
					"token_endpoint":         tc.token,
					"jwks_uri":               tc.jwks,
				})
			}))
			defer srv.Close()

			p := NewOIDCProvider(
				WithOIDCHTTPClient(&http.Client{Timeout: 5 * time.Second}),
				WithOIDCAllowLoopbackHTTP(),
			)
			if _, err := p.Discover(context.Background(), srv.URL); err == nil {
				t.Fatalf("Discover accepted %s", tc.name)
			}
		})
	}
}

func TestOIDCProviderDiscoverDoesNotCacheAndCacheIsBounded(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                 srv.URL,
			"authorization_endpoint": srv.URL + "/auth",
			"token_endpoint":         srv.URL + "/token",
			"jwks_uri":               srv.URL + "/jwks",
		})
	}))
	defer srv.Close()

	raw := NewOIDCProvider(
		WithOIDCHTTPClient(&http.Client{Timeout: 5 * time.Second}),
		WithOIDCAllowLoopbackHTTP(),
	).(*oidcProvider)

	if _, err := raw.Discover(context.Background(), srv.URL); err != nil {
		t.Fatalf("Discover failed: %v", err)
	}
	if len(raw.cached) != 0 {
		t.Fatalf("Discover populated cache with %d entries, want 0", len(raw.cached))
	}

	base := time.Now()
	for i := range maxCachedOIDCProviders + 10 {
		raw.storeCached(fmt.Sprintf("https://issuer-%d.example.com", i), nil, base.Add(time.Duration(i)*time.Second))
	}
	if len(raw.cached) > maxCachedOIDCProviders {
		t.Fatalf("cached size = %d, want <= %d", len(raw.cached), maxCachedOIDCProviders)
	}
	if _, stillHasOldest := raw.cached["https://issuer-0.example.com"]; stillHasOldest {
		t.Fatal("oldest entry was not evicted when cache exceeded bound")
	}
}
