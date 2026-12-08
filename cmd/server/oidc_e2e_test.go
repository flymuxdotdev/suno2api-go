package main

// End-to-end tests of single sign-on (OpenID Connect, authorization code
// flow with PKCE) against a mock provider: settings administration, the
// state / nonce / PKCE guarantees, ID token checks, account linking and
// provisioning, and single-sign-on-only mode.
//
// OWASP references: ASVS 4.0.3 V2.1/V3.5 (federated sign-in), OAuth 2.0
// Security Best Current Practice (RFC 9700), OpenID Connect Core 3.1.3.7.

import (
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
)

const (
	idpClientID     = "suno2api-console"
	idpClientSecret = "client-secret-1"
	idpRedirectURI  = "http://console.test/auth/oidc/callback"
)

// mockIdP is a minimal OpenID provider: discovery, JWKS and a token
// endpoint that checks the client, the redirect URI and PKCE. The test
// plays the authorization endpoint by calling authorize.
type mockIdP struct {
	t   *testing.T
	srv *httptest.Server
	key *rsa.PrivateKey

	mu    sync.Mutex
	codes map[string]idpGrant
	// userInfoByToken stores optional UserInfo responses keyed by access token.
	userInfoByToken map[string]map[string]any
	// nextUserInfo, when set, is served by /userinfo for the next issued token.
	nextUserInfo map[string]any
	// tamper rewrites the ID token's claims (wrong aud, nonce, ...);
	// sign picks how it is signed ("RS256" by default).
	tamper func(claims map[string]any)
	sign   string
}

type idpGrant struct {
	challenge string
	nonce     string
	redirect  string
	claims    map[string]any
}

func newMockIdP(t *testing.T) *mockIdP {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	m := &mockIdP{t: t, key: key, codes: map[string]idpGrant{}, userInfoByToken: map[string]map[string]any{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{
			"issuer":                                m.issuer(),
			"authorization_endpoint":                m.issuer() + "/authorize",
			"token_endpoint":                        m.issuer() + "/token",
			"jwks_uri":                              m.issuer() + "/jwks",
			"userinfo_endpoint":                     m.issuer() + "/userinfo",
			"response_types_supported":              []string{"code"},
			"subject_types_supported":               []string{"public"},
			"id_token_signing_alg_values_supported": []string{"RS256"},
			"scopes_supported":                      []string{"openid", "profile", "email"},
		})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"keys": []any{map[string]any{
			"kty": "RSA", "alg": "RS256", "use": "sig", "kid": "k1",
			"n": b64(key.N.Bytes()),
			"e": b64(big.NewInt(int64(key.E)).Bytes()),
		}}})
	})
	mux.HandleFunc("/token", m.token)
	mux.HandleFunc("/userinfo", m.userInfo)
	m.srv = httptest.NewServer(mux)
	t.Cleanup(m.srv.Close)
	return m
}

func (m *mockIdP) issuer() string { return m.srv.URL }

// authorize is the user signing in at the provider: it checks the
// authorization request and returns a code for these claims.
func (m *mockIdP) authorize(authURL string, claims map[string]any) (code, state string) {
	m.t.Helper()
	u, err := url.Parse(authURL)
	if err != nil || !strings.HasPrefix(authURL, m.issuer()+"/authorize?") {
		m.t.Fatalf("not sent to the provider: %s", authURL)
	}
	q := u.Query()
	if q.Get("client_id") != idpClientID || q.Get("response_type") != "code" ||
		q.Get("redirect_uri") != idpRedirectURI || q.Get("code_challenge_method") != "S256" ||
		q.Get("code_challenge") == "" || q.Get("nonce") == "" || q.Get("state") == "" ||
		!strings.Contains(" "+q.Get("scope")+" ", " openid ") {
		m.t.Fatalf("bad authorization request: %v", q)
	}
	code = randomString()
	m.mu.Lock()
	m.codes[code] = idpGrant{challenge: q.Get("code_challenge"), nonce: q.Get("nonce"), redirect: q.Get("redirect_uri"), claims: claims}
	m.mu.Unlock()
	return code, q.Get("state")
}

func (m *mockIdP) token(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	id, secret, ok := r.BasicAuth()
	if !ok {
		id, secret = r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	}
	if id != idpClientID || secret != idpClientSecret {
		http.Error(w, `{"error":"invalid_client"}`, http.StatusUnauthorized)
		return
	}
	m.mu.Lock()
	g, ok := m.codes[r.PostForm.Get("code")]
	delete(m.codes, r.PostForm.Get("code"))
	m.mu.Unlock()
	sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
	if !ok || r.PostForm.Get("grant_type") != "authorization_code" ||
		r.PostForm.Get("redirect_uri") != g.redirect || b64(sum[:]) != g.challenge {
		http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
		return
	}
	now := time.Now()
	claims := map[string]any{
		"iss": m.issuer(), "aud": idpClientID, "nonce": g.nonce,
		"iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(),
	}
	for k, v := range g.claims {
		claims[k] = v
	}
	if m.tamper != nil {
		m.tamper(claims)
	}
	at := "at-" + randomString()
	m.mu.Lock()
	if m.nextUserInfo != nil {
		m.userInfoByToken[at] = m.nextUserInfo
		m.nextUserInfo = nil
	}
	m.mu.Unlock()
	writeJSON(w, map[string]any{
		"access_token": at, "token_type": "Bearer", "expires_in": 300,
		"id_token": m.idToken(claims),
	})
}

func (m *mockIdP) userInfo(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	m.mu.Lock()
	claims, ok := m.userInfoByToken[token]
	m.mu.Unlock()
	if !ok {
		http.Error(w, `{"error":"invalid_token"}`, http.StatusUnauthorized)
		return
	}
	writeJSON(w, claims)
}

func (m *mockIdP) idToken(claims map[string]any) string {
	alg := m.sign
	if alg == "" {
		alg = "RS256"
	}
	header, _ := json.Marshal(map[string]any{"alg": alg, "kid": "k1", "typ": "JWT"})
	payload, _ := json.Marshal(claims)
	input := b64(header) + "." + b64(payload)
	switch alg {
	case "none":
		return input + "."
	case "HS256":
		// The classic confusion attack: HMAC keyed with the client secret.
		mac := hmac.New(sha256.New, []byte(idpClientSecret))
		mac.Write([]byte(input))
		return input + "." + b64(mac.Sum(nil))
	}
	sum := sha256.Sum256([]byte(input))
	sig, err := rsa.SignPKCS1v15(rand.Reader, m.key, crypto.SHA256, sum[:])
	if err != nil {
		m.t.Fatal(err)
	}
	return input + "." + b64(sig)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func randomString() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return b64(b)
}

// ssoStart begins a sign-in via POST /api/auth/oidc/start and returns the
// provider authorization URL.
func (b *browser) ssoStart(redirect string) string {
	b.app.t.Helper()
	r := b.post("/api/auth/oidc/start", map[string]any{"redirect": redirect})
	expect(b.app.t, r, 200, "")
	authURL, _ := r.body["authorizationUrl"].(string)
	if authURL == "" {
		b.app.t.Fatalf("POST /api/auth/oidc/start returned empty authorizationUrl: %v", r.body)
	}
	return authURL
}

// sso signs in at the provider as claims and returns the FinishOidc reply.
func (b *browser) sso(idp *mockIdP, redirect string, claims map[string]any) reply {
	b.app.t.Helper()
	code, state := idp.authorize(b.ssoStart(redirect), claims)
	return b.callback(map[string]any{"code": code, "state": state})
}

func (b *browser) callback(body map[string]any) reply {
	return b.post("/api/auth/oidc/callback", body)
}

func ssoRedirect(t *testing.T, r reply, want string) {
	t.Helper()
	expect(t, r, 200, "")
	if got, _ := r.body["redirect"].(string); got != want {
		t.Fatalf("redirect = %q, want %q", got, want)
	}
}

func ssoError(t *testing.T, r reply, want string) {
	t.Helper()
	if r.status < 400 || r.status >= 500 || r.body["code"] != want {
		t.Fatalf("reply = %d %v, want 4xx with code %q", r.status, r.body, want)
	}
}

func (a *testApp) configureSSO(admin *browser, idp *mockIdP, extra map[string]any) {
	a.t.Helper()
	body := map[string]any{
		"enabled": true, "buttonLabel": "Mock", "issuer": idp.issuer(),
		"clientId": idpClientID, "clientSecret": idpClientSecret,
	}
	for k, v := range extra {
		body[k] = v
	}
	expect(a.t, admin.put("/api/admin/settings/oidc", body), 200, "")
}

func person(sub, email string) map[string]any {
	return map[string]any{"sub": sub, "email": email, "email_verified": true, "name": "Person " + sub}
}

func TestE2EOIDCSettings(t *testing.T) {
	app := newTestApp(t)
	idp := newMockIdP(t)
	admin := app.browser()
	admin.mustLogin(adminEmail, adminPassword)

	r := admin.get("/api/admin/settings")
	expect(t, r, 200, "")
	oidc := r.body["oidc"].(map[string]any)
	if oidc["enabled"] != false || oidc["clientSecretSet"] != false || oidc["redirectUrl"] != idpRedirectURI {
		t.Fatalf("default oidc settings = %v", oidc)
	}

	put := func(body map[string]any) reply { return admin.put("/api/admin/settings/oidc", body) }
	// Turning it on needs every piece, a sane issuer and a working one.
	expect(t, put(map[string]any{"enabled": true, "issuer": idp.issuer(), "clientId": idpClientID}), 400, "oidc_incomplete")
	expect(t, put(map[string]any{"enabled": true, "issuer": "http://idp.example.com", "clientId": "c", "clientSecret": "s"}), 400, "validation_error")
	expect(t, put(map[string]any{"enabled": true, "issuer": idp.issuer() + "/elsewhere", "clientId": "c", "clientSecret": "s"}), 400, "oidc_discovery_failed")
	expect(t, put(map[string]any{"passwordLoginDisabled": true}), 400, "validation_error")
	expect(t, put(map[string]any{"allowUnverifiedEmail": true}), 400, "validation_error")
	expect(t, put(map[string]any{"defaultRoleId": admin.roleID("superadmin")}), 400, "validation_error")

	saved := put(map[string]any{
		"enabled": true, "buttonLabel": " Mock ", "issuer": idp.issuer(), "clientId": idpClientID,
		"clientSecret": idpClientSecret, "scopes": []string{"openid", "email", "email"},
		"allowedEmailDomains": []string{"@Example.com", " example.com"},
	})
	expect(t, saved, 200, "")
	if saved.body["clientSecretSet"] != true || saved.body["clientSecret"] != "" || saved.body["buttonLabel"] != "Mock" {
		t.Fatalf("saved = %v", saved.body)
	}
	if got := saved.body["scopes"].([]any); len(got) != 1 || got[0] != "email" {
		t.Fatalf("scopes = %v", got)
	}
	if got := saved.body["allowedEmailDomains"].([]any); len(got) != 1 || got[0] != "example.com" {
		t.Fatalf("domains = %v", got)
	}
	// An empty secret keeps the stored one; it is never read back.
	again := put(map[string]any{"enabled": true, "issuer": idp.issuer(), "clientId": idpClientID})
	expect(t, again, 200, "")
	if again.body["clientSecretSet"] != true {
		t.Fatal("saving without a secret dropped the stored one")
	}
	if raw := admin.get("/api/admin/settings"); strings.Contains(raw.header.Get("Content-Type"), "json") {
		if b, _ := json.Marshal(raw.body); strings.Contains(string(b), idpClientSecret) {
			t.Fatal("the client secret came back")
		}
	}

	test := admin.post("/api/admin/settings/oidc/test", map[string]any{"issuer": idp.issuer()})
	expect(t, test, 200, "")
	if test.body["tokenEndpoint"] != idp.issuer()+"/token" {
		t.Fatalf("test = %v", test.body)
	}

	// The last save had no label: the button falls back to "SSO".
	cfg := app.browser().get("/api/auth/config")
	if cfg.body["ssoEnabled"] != true || cfg.body["ssoButtonLabel"] != "SSO" || cfg.body["passwordLoginEnabled"] != true {
		t.Fatalf("auth config = %v", cfg.body)
	}

	// Only setting:update may change or probe it.
	user := app.browser()
	app.createUser(admin, "plain@example.com", "plain-password-1", "user")
	user.mustLogin("plain@example.com", "plain-password-1")
	expect(t, user.put("/api/admin/settings/oidc", map[string]any{}), 403, "forbidden")
	expect(t, user.post("/api/admin/settings/oidc/test", map[string]any{"issuer": idp.issuer()}), 403, "forbidden")
}

func TestE2EOIDCLogin(t *testing.T) {
	app := newTestApp(t)
	idp := newMockIdP(t)
	admin := app.browser()
	admin.mustLogin(adminEmail, adminPassword)
	app.configureSSO(admin, idp, nil)
	app.createUser(admin, "alice@example.com", "alice-password-1", "user")

	// An existing account is found by verified email and linked.
	b := app.browser()
	ssoRedirect(t, b.sso(idp, "/users?page=2", person("alice-sub", "alice@example.com")), "/users?page=2")
	me := b.get("/api/auth/me")
	expect(t, me, 200, "")
	if me.body["user"].(map[string]any)["email"] != "alice@example.com" {
		t.Fatalf("me = %v", me.body)
	}
	// Later the link wins, even after the email changed at the provider.
	ssoRedirect(t, app.browser().sso(idp, "/", person("alice-sub", "alice.new@other.org")), "/")

	// Off-site targets are dropped.
	ssoRedirect(t, app.browser().sso(idp, "//evil.example/", person("alice-sub", "")), "/")

	// No account, and creating one is off.
	ssoError(t, app.browser().sso(idp, "/", person("bob-sub", "bob@example.com")), "sso_no_account")
	// An unverified email links nothing.
	unverified := person("mallory-sub", "alice@example.com")
	unverified["email_verified"] = false
	ssoError(t, app.browser().sso(idp, "/", unverified), "sso_email_unverified")
	// Some providers send the flag as a string.
	stringy := person("alice-sub-2", "alice@example.com")
	stringy["email_verified"] = "true"
	ssoRedirect(t, app.browser().sso(idp, "/", stringy), "/")

	// The user declined at the provider.
	c := app.browser()
	_, state := idp.authorize(c.ssoStart("/"), nil)
	ssoError(t, c.callback(map[string]any{"error": "access_denied", "state": state}), "sso_denied")

	// A disabled account stays out.
	id := app.createUser(admin, "dora@example.com", "dora-password-1", "user")
	expect(t, admin.patch("/api/admin/users/"+id, map[string]any{"status": "disabled"}), 200, "")
	ssoError(t, app.browser().sso(idp, "/", person("dora-sub", "dora@example.com")), "account_disabled")
}

func TestE2EOIDCStateAndTokenChecks(t *testing.T) {
	app := newTestApp(t)
	idp := newMockIdP(t)
	admin := app.browser()
	admin.mustLogin(adminEmail, adminPassword)
	app.configureSSO(admin, idp, nil)
	app.createUser(admin, "alice@example.com", "alice-password-1", "user")
	alice := person("alice-sub", "alice@example.com")

	// A callback is good once (replay).
	b := app.browser()
	code, state := idp.authorize(b.ssoStart("/"), alice)
	cb := map[string]any{"code": code, "state": state}
	ssoRedirect(t, b.callback(cb), "/")
	ssoError(t, b.callback(cb), "sso_state_invalid")

	// Another browser cannot finish someone's sign-in (login CSRF): its
	// state cookie is missing or different.
	victim, attacker := app.browser(), app.browser()
	code, state = idp.authorize(attacker.ssoStart("/"), alice)
	victim.ssoStart("/")
	ssoError(t, victim.callback(map[string]any{"code": code, "state": state}), "sso_state_invalid")
	expect(t, victim.get("/api/auth/me"), 401, "unauthorized")
	ssoError(t, app.browser().callback(map[string]any{"code": code, "state": state}), "sso_state_invalid")

	// An expired start (its Redis entry gone) fails the same way.
	e := app.browser()
	code, state = idp.authorize(e.ssoStart("/"), alice)
	if err := app.rdb.FlushDB(t.Context()).Err(); err != nil {
		t.Fatal(err)
	}
	ssoError(t, e.callback(map[string]any{"code": code, "state": state}), "sso_state_invalid")
	admin.mustLogin(adminEmail, adminPassword)

	// ID tokens that must not pass.
	cases := map[string]struct {
		sign   string
		tamper func(map[string]any)
	}{
		"wrong nonce":    {tamper: func(c map[string]any) { c["nonce"] = "other" }},
		"no nonce":       {tamper: func(c map[string]any) { delete(c, "nonce") }},
		"wrong audience": {tamper: func(c map[string]any) { c["aud"] = "someone-else" }},
		"wrong issuer":   {tamper: func(c map[string]any) { c["iss"] = "https://evil.example" }},
		"expired":        {tamper: func(c map[string]any) { c["exp"] = time.Now().Add(-time.Hour).Unix() }},
		"alg none":       {sign: "none"},
		"alg HS256":      {sign: "HS256"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			idp.sign, idp.tamper = tc.sign, tc.tamper
			defer func() { idp.sign, idp.tamper = "", nil }()
			x := app.browser()
			ssoError(t, x.sso(idp, "/", alice), "sso_failed")
			expect(t, x.get("/api/auth/me"), 401, "unauthorized")
		})
	}

	// Turned off between start and callback.
	f := app.browser()
	code, state = idp.authorize(f.ssoStart("/"), alice)
	expect(t, admin.put("/api/admin/settings/oidc", map[string]any{"enabled": false, "issuer": idp.issuer(), "clientId": idpClientID}), 200, "")
	ssoError(t, f.callback(map[string]any{"code": code, "state": state}), "sso_disabled")
	ssoError(t, app.browser().post("/api/auth/oidc/start", map[string]any{}), "sso_disabled")
}

func TestE2EOIDCProvisioning(t *testing.T) {
	app := newTestApp(t)
	idp := newMockIdP(t)
	admin := app.browser()
	admin.mustLogin(adminEmail, adminPassword)

	expect(t, admin.post("/api/admin/roles", map[string]any{"code": "viewer", "name": "Viewer", "permissions": []string{"user:read"}}), 200, "")
	app.configureSSO(admin, idp, map[string]any{
		"autoCreateUsers": true, "defaultRoleId": admin.roleID("viewer"),
		"allowedEmailDomains": []string{"example.com"},
	})

	ssoError(t, app.browser().sso(idp, "/", person("eve-sub", "eve@elsewhere.org")), "sso_domain_not_allowed")

	b := app.browser()
	ssoRedirect(t, b.sso(idp, "/", person("carol-sub", "carol@example.com")), "/")
	me := b.get("/api/auth/me")
	expect(t, me, 200, "")
	user := me.body["user"].(map[string]any)
	roles := me.body["roles"].([]any)
	if user["email"] != "carol@example.com" || user["displayName"] != "Person carol-sub" || user["emailVerified"] != true ||
		len(roles) != 1 || roles[0].(map[string]any)["code"] != "viewer" {
		t.Fatalf("created = %v", me.body)
	}
	// The same person again is the same account.
	ssoRedirect(t, app.browser().sso(idp, "/", person("carol-sub", "carol@example.com")), "/")
	if n := admin.get("/api/admin/users?q=carol").body["total"]; n != float64(1) {
		t.Fatalf("%v accounts for carol", n)
	}
	// Nobody knows the generated password.
	expect(t, app.browser().login("carol@example.com", ""), 400, "validation_error")
}

func TestE2EOIDCPasswordLoginDisabled(t *testing.T) {
	app := newTestApp(t)
	idp := newMockIdP(t)
	admin := app.browser()
	admin.mustLogin(adminEmail, adminPassword)
	app.createUser(admin, "alice@example.com", "alice-password-1", "user")
	expect(t, admin.put("/api/admin/settings/auth", map[string]any{"registrationEnabled": true, "emailVerificationRequired": false}), 200, "")
	app.configureSSO(admin, idp, map[string]any{"passwordLoginDisabled": true})

	cfg := app.browser().get("/api/auth/config")
	if cfg.body["passwordLoginEnabled"] != false || cfg.body["registrationEnabled"] != false || cfg.body["ssoEnabled"] != true {
		t.Fatalf("auth config = %v", cfg.body)
	}
	// Only super administrators keep the password way in.
	expect(t, app.browser().login("alice@example.com", "alice-password-1"), 403, "password_login_disabled")
	// A wrong password still says only that.
	expect(t, app.browser().login("alice@example.com", "wrong-password"), 401, "invalid_credentials")
	app.browser().mustLogin(adminEmail, adminPassword)
	expect(t, app.browser().post("/api/auth/register", map[string]any{"email": "new@example.com", "password": "new-password-1"}), 403, "registration_closed")
	// Single sign-on works.
	ssoRedirect(t, app.browser().sso(idp, "/", person("alice-sub", "alice@example.com")), "/")
}

func TestE2EOIDCUserInfoFallbackAndAllowUnverifiedEmail(t *testing.T) {
	app := newTestApp(t)
	idp := newMockIdP(t)
	admin := app.browser()
	admin.mustLogin(adminEmail, adminPassword)
	app.configureSSO(admin, idp, map[string]any{"autoCreateUsers": true})
	app.createUser(admin, "alice@example.com", "alice-password-1", "user")

	// Default strict mode (allowUnverifiedEmail=false): when ID token omits
	// email/email_verified, UserInfo fallback verifies the email and logs in.
	idp.mu.Lock()
	idp.nextUserInfo = map[string]any{
		"sub":            "alice-ui-sub",
		"email":          "alice@example.com",
		"email_verified": true,
		"name":           "Alice UI",
	}
	idp.mu.Unlock()
	ssoRedirect(t, app.browser().sso(idp, "/", map[string]any{"sub": "alice-ui-sub"}), "/")

	// With strict mode still on, an unverified email (both ID token & UserInfo)
	// is rejected.
	unverified := map[string]any{"sub": "bob-unv-sub", "email": "bob@example.com", "email_verified": false, "name": "Bob"}
	ssoError(t, app.browser().sso(idp, "/", unverified), "sso_email_unverified")

	// Enable allowUnverifiedEmail: an unverified claim gets a new account
	// under a placeholder address, never the claimed one.
	app.configureSSO(admin, idp, map[string]any{
		"autoCreateUsers":      true,
		"allowUnverifiedEmail": true,
	})
	placeholder := func(b *browser) string {
		t.Helper()
		me := b.get("/api/auth/me")
		expect(t, me, 200, "")
		user := me.body["user"].(map[string]any)
		email, _ := user["email"].(string)
		if !strings.HasSuffix(email, biz.OIDCPlaceholderEmailDomain) || user["emailVerified"] != false {
			t.Fatalf("user from an unverified claim = %v, want an unverified placeholder address", user)
		}
		return email
	}

	b := app.browser()
	ssoRedirect(t, b.sso(idp, "/", unverified), "/")
	bob := placeholder(b)
	// The next sign-in finds the same account by its identity.
	b = app.browser()
	ssoRedirect(t, b.sso(idp, "/", unverified), "/")
	if again := placeholder(b); again != bob {
		t.Fatalf("second sign-in landed on %q, want %q", again, bob)
	}

	// The claimed address stays free: its owner can still sign up with it
	// and the earlier sign-in gains nothing from that.
	owner := app.browser()
	expect(t, owner.post("/api/auth/register", map[string]any{
		"email": "bob@example.com", "password": "bob-password-1", "displayName": "Real Bob",
	}), 200, "")

	// Claiming an existing account's address, plain or privileged, does not
	// link it: each such sign-in is a separate placeholder account.
	app.createUser(admin, "carol@example.com", "carol-password-1", "user")
	for sub, email := range map[string]string{"carol-unv-sub": "carol@example.com", "admin-unv-sub": adminEmail} {
		b := app.browser()
		ssoRedirect(t, b.sso(idp, "/", map[string]any{"sub": sub, "email": email}), "/")
		if got := placeholder(b); got == bob {
			t.Fatalf("%s shares the account %q", sub, got)
		}
		expect(t, b.get("/api/admin/users"), 403, "")
	}

	// Nobody can take a placeholder address through the forms.
	expect(t, app.browser().post("/api/auth/register", map[string]any{
		"email": "oidc-00000000000000000000000000000000" + biz.OIDCPlaceholderEmailDomain, "password": "some-password-1",
	}), 400, "")
}
