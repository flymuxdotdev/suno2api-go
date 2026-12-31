package data

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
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
		name     string
		auth     string
		token    string
		jwks     string
		userinfo string
	}{
		{"javascript auth", "javascript:alert(1)", "https://idp.example.com/token", "https://idp.example.com/jwks", ""},
		{"data auth", "data:text/html,<script>alert(1)</script>", "https://idp.example.com/token", "https://idp.example.com/jwks", ""},
		{"file token", "https://idp.example.com/auth", "file:///etc/passwd", "https://idp.example.com/jwks", ""},
		{"http non-loopback jwks", "https://idp.example.com/auth", "https://idp.example.com/token", "http://evil.example.com/jwks", ""},
		{"http non-loopback userinfo", "https://idp.example.com/auth", "https://idp.example.com/token", "https://idp.example.com/jwks", "http://evil.example.com/userinfo"},
		{"javascript userinfo", "https://idp.example.com/auth", "https://idp.example.com/token", "https://idp.example.com/jwks", "javascript:alert(1)"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var srv *httptest.Server
			srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				doc := map[string]any{
					"issuer":                 srv.URL,
					"authorization_endpoint": tc.auth,
					"token_endpoint":         tc.token,
					"jwks_uri":               tc.jwks,
				}
				if tc.userinfo != "" {
					doc["userinfo_endpoint"] = tc.userinfo
				}
				_ = json.NewEncoder(w).Encode(doc)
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

func TestOIDCProviderExchangeUserInfoFallback(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	b64 := func(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }
	signJWT := func(claims map[string]any) string {
		header, _ := json.Marshal(map[string]any{"alg": "RS256", "kid": "k1", "typ": "JWT"})
		payload, _ := json.Marshal(claims)
		input := b64(header) + "." + b64(payload)
		sum := sha256.Sum256([]byte(input))
		sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
		if err != nil {
			t.Fatal(err)
		}
		return input + "." + b64(sig)
	}

	cases := []struct {
		name             string
		idClaims         map[string]any
		userInfoStatus   int
		userInfoClaims   map[string]any
		wantErr          bool
		wantUserInfoHits int32
		wantEmail        string
		wantVerified     bool
		wantName         string
	}{
		{
			name:             "id token missing email and email_verified falls back to userinfo",
			idClaims:         map[string]any{"sub": "sub-1", "nonce": "n1"},
			userInfoStatus:   http.StatusOK,
			userInfoClaims:   map[string]any{"sub": "sub-1", "email": "alice@example.com", "email_verified": true, "name": "Alice"},
			wantUserInfoHits: 1,
			wantEmail:        "alice@example.com",
			wantVerified:     true,
			wantName:         "Alice",
		},
		{
			name:             "userinfo email_verified sent as a string",
			idClaims:         map[string]any{"sub": "sub-2", "nonce": "n2", "name": "Bob"},
			userInfoStatus:   http.StatusOK,
			userInfoClaims:   map[string]any{"sub": "sub-2", "email": "bob@example.com", "email_verified": "true", "name": "Robert"},
			wantUserInfoHits: 1,
			wantEmail:        "bob@example.com",
			wantVerified:     true,
			wantName:         "Bob",
		},
		{
			name:             "id token already has verified email skips userinfo",
			idClaims:         map[string]any{"sub": "sub-3", "nonce": "n3", "email": "carol@example.com", "email_verified": true, "name": "Carol"},
			userInfoStatus:   http.StatusOK,
			userInfoClaims:   map[string]any{"sub": "sub-3", "email": "carol@example.com", "email_verified": true},
			wantUserInfoHits: 0,
			wantEmail:        "carol@example.com",
			wantVerified:     true,
			wantName:         "Carol",
		},
		{
			name:             "userinfo subject mismatch fails hard",
			idClaims:         map[string]any{"sub": "sub-4", "nonce": "n4"},
			userInfoStatus:   http.StatusOK,
			userInfoClaims:   map[string]any{"sub": "other-sub", "email": "mallory@example.com", "email_verified": true},
			wantErr:          true,
			wantUserInfoHits: 1,
		},
		{
			name:             "id token email without email_verified is verified by userinfo",
			idClaims:         map[string]any{"sub": "sub-5", "nonce": "n5", "email": "a@example.com", "preferred_username": "a"},
			userInfoStatus:   http.StatusOK,
			userInfoClaims:   map[string]any{"sub": "sub-5", "email": "A@example.com", "email_verified": true},
			wantUserInfoHits: 1,
			wantEmail:        "a@example.com",
			wantVerified:     true,
			wantName:         "a",
		},
		{
			name:             "userinfo with another email does not verify the id token email",
			idClaims:         map[string]any{"sub": "sub-7", "nonce": "n7", "email": "a@example.com"},
			userInfoStatus:   http.StatusOK,
			userInfoClaims:   map[string]any{"sub": "sub-7", "email": "b@example.com", "email_verified": true},
			wantUserInfoHits: 1,
			wantEmail:        "a@example.com",
			wantVerified:     false,
		},
		{
			name:             "userinfo without an email does not verify the id token email",
			idClaims:         map[string]any{"sub": "sub-8", "nonce": "n8", "email": "a@example.com"},
			userInfoStatus:   http.StatusOK,
			userInfoClaims:   map[string]any{"sub": "sub-8", "email_verified": true},
			wantUserInfoHits: 1,
			wantEmail:        "a@example.com",
			wantVerified:     false,
		},
		{
			name:             "explicit email_verified false is final",
			idClaims:         map[string]any{"sub": "sub-9", "nonce": "n9", "email": "a@example.com", "email_verified": false},
			userInfoStatus:   http.StatusOK,
			userInfoClaims:   map[string]any{"sub": "sub-9", "email": "a@example.com", "email_verified": true},
			wantUserInfoHits: 0,
			wantEmail:        "a@example.com",
			wantVerified:     false,
		},
		{
			name:             "userinfo HTTP error leaves the id token claims as they are",
			idClaims:         map[string]any{"sub": "sub-6", "nonce": "n6", "preferred_username": "dan"},
			userInfoStatus:   http.StatusInternalServerError,
			wantUserInfoHits: 1,
			wantName:         "dan",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var hits atomic.Int32
			var srv *httptest.Server
			mux := http.NewServeMux()
			mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"issuer":                                srv.URL,
					"authorization_endpoint":                srv.URL + "/auth",
					"token_endpoint":                        srv.URL + "/token",
					"jwks_uri":                              srv.URL + "/jwks",
					"userinfo_endpoint":                     srv.URL + "/userinfo",
					"id_token_signing_alg_values_supported": []string{"RS256"},
				})
			})
			mux.HandleFunc("/jwks", func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{"keys": []any{map[string]any{
					"kty": "RSA", "alg": "RS256", "use": "sig", "kid": "k1",
					"n": b64(key.N.Bytes()),
					"e": b64(big.NewInt(int64(key.E)).Bytes()),
				}}})
			})
			mux.HandleFunc("/token", func(w http.ResponseWriter, _ *http.Request) {
				now := time.Now()
				claims := map[string]any{
					"iss": srv.URL,
					"aud": "client-1",
					"iat": now.Unix(),
					"exp": now.Add(5 * time.Minute).Unix(),
				}
				for k, v := range tc.idClaims {
					claims[k] = v
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"access_token": "at-1",
					"token_type":   "Bearer",
					"expires_in":   300,
					"id_token":     signJWT(claims),
				})
			})
			mux.HandleFunc("/userinfo", func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				if r.Header.Get("Authorization") != "Bearer at-1" {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				if tc.userInfoStatus != http.StatusOK {
					w.WriteHeader(tc.userInfoStatus)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(tc.userInfoClaims)
			})
			srv = httptest.NewServer(mux)
			defer srv.Close()

			p := NewOIDCProvider(
				WithOIDCHTTPClient(&http.Client{Timeout: 5 * time.Second}),
				WithOIDCAllowLoopbackHTTP(),
			)
			id, err := p.Exchange(context.Background(), biz.OIDCClient{
				Issuer:       srv.URL,
				ClientID:     "client-1",
				ClientSecret: "secret-1",
				RedirectURL:  "http://console.test/auth/oidc/callback",
			}, "code-1", "verifier-1")
			if tc.wantErr {
				if err == nil {
					t.Fatal("Exchange succeeded, want error")
				}
				if got := hits.Load(); got != tc.wantUserInfoHits {
					t.Fatalf("userinfo hits = %d, want %d", got, tc.wantUserInfoHits)
				}
				return
			}
			if err != nil {
				t.Fatalf("Exchange failed: %v", err)
			}
			if got := hits.Load(); got != tc.wantUserInfoHits {
				t.Fatalf("userinfo hits = %d, want %d", got, tc.wantUserInfoHits)
			}
			if id.Email != tc.wantEmail || id.EmailVerified != tc.wantVerified || id.Name != tc.wantName {
				t.Fatalf("identity = %+v, want email=%q verified=%v name=%q", id, tc.wantEmail, tc.wantVerified, tc.wantName)
			}
		})
	}
}
