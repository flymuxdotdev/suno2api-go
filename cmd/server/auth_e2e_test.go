package main

// End-to-end tests of sign-in, sessions, two-factor, email links and
// account administration: the real HTTP server (service, biz and data) on a
// fresh Postgres database and a dedicated Redis database, driven like a
// browser with a cookie jar. They need the docker compose services and run
// with SUNO2API_INTEGRATION=1 (`make test-integration`).
//
// OWASP references: ASVS 4.0.3 V2 (authentication), V3 (session
// management), V4 (access control); Authentication, Session Management,
// Forgot Password, MFA and CSRF cheat sheets.

import (
	"bytes"
	"context"
	stdsql "database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aapeli/suno2api-go/internal/biz"
	"github.com/aapeli/suno2api-go/internal/conf"
	"github.com/aapeli/suno2api-go/internal/data"
	"github.com/aapeli/suno2api-go/internal/server"
	"github.com/aapeli/suno2api-go/internal/service"

	"github.com/google/uuid"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pquerna/otp/totp"
)

// e2eRedisDB is the Redis database these tests own and flush; the data
// package's tests use 15, and packages run in parallel.
const e2eRedisDB = 14

const adminEmail, adminPassword = "admin@example.com", "admin-password-1"

type testApp struct {
	t    *testing.T
	url  string
	mail *mailbox
}

// mailbox captures queued email instead of sending it.
type mailbox struct {
	mu   sync.Mutex
	sent []*biz.Email
}

func (m *mailbox) EnqueueEmail(_ context.Context, e *biz.Email) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sent = append(m.sent, e)
	return nil
}

func (m *mailbox) to(addr string) []*biz.Email {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*biz.Email
	for _, e := range m.sent {
		if len(e.To) == 1 && e.To[0] == addr {
			out = append(out, e)
		}
	}
	return out
}

var tokenInLink = regexp.MustCompile(`token=([A-Za-z0-9_-]+)`)

// lastToken is the token in the newest link mailed to addr.
func (m *mailbox) lastToken(t *testing.T, addr string) string {
	t.Helper()
	mails := m.to(addr)
	if len(mails) == 0 {
		t.Fatalf("no mail to %s", addr)
	}
	match := tokenInLink.FindStringSubmatch(mails[len(mails)-1].Text)
	if match == nil {
		t.Fatalf("no link in mail to %s", addr)
	}
	return match[1]
}

func newTestApp(t *testing.T) *testApp {
	t.Helper()
	if os.Getenv("SUNO2API_INTEGRATION") != "1" {
		t.Skip("set SUNO2API_INTEGRATION=1 and run `make dev-up` to run end-to-end tests")
	}
	ctx := context.Background()

	admin, err := stdsql.Open("pgx", "postgres://suno2api:suno2api@127.0.0.1:25432/postgres?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Close() })
	name := "e2e_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := admin.ExecContext(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = admin.ExecContext(context.Background(), "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
	})

	cs := &conf.Server{Http: &conf.Server_HTTP{}}
	cd := &conf.Data{
		Database: &conf.Data_Database{Driver: "postgres", Source: "postgres://suno2api:suno2api@127.0.0.1:25432/" + name + "?sslmode=disable", AutoMigrate: true},
		Redis:    &conf.Data_Redis{Addr: "127.0.0.1:26379", Db: e2eRedisDB},
	}
	ca := &conf.Auth{SecretKey: strings.Repeat("s", 32), PublicBaseUrl: "http://console.test"}

	d, cleanup, err := data.NewData(cd)
	if err != nil {
		t.Fatal(err)
	}
	rdb := data.RedisClient(d)
	if err := rdb.FlushDB(ctx).Err(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		rdb.FlushDB(context.Background())
		cleanup()
	})

	users, roles, settings := data.NewUserRepo(d), data.NewRoleRepo(d), data.NewSettingRepo(d)
	state := data.NewAuthStateRepo(d, ca)
	box, err := biz.NewSecretBox(ca)
	if err != nil {
		t.Fatal(err)
	}
	opts := biz.NewAuthOptions(ca)
	mail := &mailbox{}
	authUC := biz.NewAuthUsecase(users, roles, settings, state, mail, box, opts)
	userUC := biz.NewUserUsecase(users, roles, state)
	cookies := service.NewCookies(ca, opts)
	ips, err := service.NewClientIP(cs)
	if err != nil {
		t.Fatal(err)
	}
	metrics, mcleanup, err := server.NewMetrics(cs)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mcleanup)
	srv := server.NewHTTPServer(cs, &server.Services{
		Todo:          service.NewTodoService(biz.NewTodoUsecase(data.NewTodoRepo(d))),
		Auth:          service.NewAuthService(authUC, cookies, ips),
		Account:       service.NewAccountService(biz.NewAccountUsecase(users, state, box, opts)),
		User:          service.NewUserService(userUC),
		Role:          service.NewRoleService(biz.NewRoleUsecase(roles, state)),
		Setting:       service.NewSettingService(biz.NewSettingUsecase(settings)),
		Health:        service.NewHealthService(biz.NewHealthUsecase(data.NewHealthRepo(d))),
		Authenticator: service.NewAuthenticator(authUC, cookies),
	}, metrics)
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	if _, err := userUC.CreateSuperuser(ctx, adminEmail, adminPassword, "Admin"); err != nil {
		t.Fatal(err)
	}
	return &testApp{t: t, url: ts.URL, mail: mail}
}

// browser is one cookie jar: one signed-in (or not) browser.
type browser struct {
	app  *testApp
	http *http.Client
}

func (a *testApp) browser() *browser {
	jar, _ := cookiejar.New(nil)
	return &browser{app: a, http: &http.Client{Jar: jar}}
}

type reply struct {
	status int
	body   map[string]any
	header http.Header
}

// code is the error code of an error reply.
func (r reply) code() string {
	c, _ := r.body["code"].(string)
	return c
}

func (b *browser) do(method, path string, body any) reply {
	b.app.t.Helper()
	var r io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		r = bytes.NewReader(raw)
	}
	req, _ := http.NewRequest(method, b.app.url+path, r)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	resp, err := b.http.Do(req)
	if err != nil {
		b.app.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	out := reply{status: resp.StatusCode, header: resp.Header, body: map[string]any{}}
	_ = json.Unmarshal(raw, &out.body)
	return out
}

func (b *browser) get(path string) reply             { return b.do(http.MethodGet, path, nil) }
func (b *browser) post(path string, body any) reply  { return b.do(http.MethodPost, path, body) }
func (b *browser) patch(path string, body any) reply { return b.do(http.MethodPatch, path, body) }

func (b *browser) login(email, password string) reply {
	return b.post("/api/auth/login", map[string]string{"email": email, "password": password})
}

// mustLogin signs in an account without two-factor authentication.
func (b *browser) mustLogin(email, password string) {
	b.app.t.Helper()
	if r := b.login(email, password); r.status != 200 || r.body["status"] != "ok" {
		b.app.t.Fatalf("login %s = %d %v", email, r.status, r.body)
	}
}

func (b *browser) cookie(name string) *http.Cookie {
	u, _ := url.Parse(b.app.url + "/api/auth/")
	for _, c := range b.http.Jar.Cookies(u) {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func expect(t *testing.T, r reply, status int, code string) {
	t.Helper()
	if r.status != status || (code != "" && r.code() != code) {
		t.Fatalf("got %d %v, want %d %s", r.status, r.body, status, code)
	}
}

// createUser makes an active, verified account with the given role codes.
func (a *testApp) createUser(admin *browser, email, password string, roleCodes ...string) string {
	a.t.Helper()
	ids := []string{}
	for _, code := range roleCodes {
		ids = append(ids, admin.roleID(code))
	}
	r := admin.post("/api/admin/users", map[string]any{"email": email, "password": password, "roleIds": ids})
	expect(a.t, r, 200, "")
	return r.body["id"].(string)
}

func (b *browser) roleID(code string) string {
	b.app.t.Helper()
	r := b.get("/api/admin/roles")
	for _, role := range r.body["roles"].([]any) {
		m := role.(map[string]any)
		if m["code"] == code {
			return m["id"].(string)
		}
	}
	b.app.t.Fatalf("no role %s", code)
	return ""
}

func TestE2ELoginAndSession(t *testing.T) {
	app := newTestApp(t)
	b := app.browser()

	expect(t, b.get("/api/auth/me"), 401, "unauthorized")

	// Wrong password and unknown email are indistinguishable (V2.2, account
	// enumeration).
	wrong, unknown := b.login(adminEmail, "not-the-password"), b.login("nobody@example.com", "not-the-password")
	expect(t, wrong, 401, "invalid_credentials")
	if unknown.status != wrong.status || unknown.body["message"] != wrong.body["message"] {
		t.Fatalf("unknown email answered %v, wrong password %v", unknown.body, wrong.body)
	}

	r := b.login(strings.ToUpper(adminEmail), adminPassword)
	expect(t, r, 200, "")
	session := b.cookie("suno2api_session")
	if session == nil {
		t.Fatal("no session cookie")
	}
	setCookie := r.header.Get("Set-Cookie")
	for _, flag := range []string{"HttpOnly", "SameSite=Lax", "Path=/"} {
		if !strings.Contains(setCookie, flag) {
			t.Errorf("session cookie lacks %s: %s", flag, setCookie)
		}
	}
	me := b.get("/api/auth/me")
	expect(t, me, 200, "")
	if me.body["isSuper"] != true {
		t.Fatalf("me = %v", me.body)
	}

	// A new login replaces the browser's previous session (V3.2.1, fixation).
	old := session.Value
	b.mustLogin(adminEmail, adminPassword)
	stale := app.browser()
	u, _ := url.Parse(app.url)
	stale.http.Jar.SetCookies(u, []*http.Cookie{{Name: "suno2api_session", Value: old, Path: "/"}})
	expect(t, stale.get("/api/auth/me"), 401, "unauthorized")

	// Unsafe requests without X-Requested-With are refused (CSRF).
	req, _ := http.NewRequest(http.MethodPost, app.url+"/api/auth/logout", strings.NewReader("{}"))
	resp, err := b.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Fatalf("logout without X-Requested-With = %d, want 403", resp.StatusCode)
	}

	expect(t, b.post("/api/auth/logout", nil), 200, "")
	expect(t, b.get("/api/auth/me"), 401, "unauthorized")
}

func TestE2ELoginRateLimitPerAccount(t *testing.T) {
	app := newTestApp(t)
	b := app.browser()
	for i := range 10 {
		expect(t, b.login(adminEmail, "wrong-password-"+string(rune('a'+i))), 401, "invalid_credentials")
	}
	// Even the right password waits out the window now.
	expect(t, b.login(adminEmail, adminPassword), 429, "rate_limited")
	// Other accounts are unaffected.
	expect(t, b.login("other@example.com", "wrong-password"), 401, "invalid_credentials")
}

func TestE2ERegistrationWithVerification(t *testing.T) {
	app := newTestApp(t)
	b := app.browser()
	const email, password = "new@example.com", "new-password-1"

	r := b.post("/api/auth/register", map[string]string{"email": email, "password": password})
	expect(t, r, 200, "")
	if r.body["status"] != "verification_sent" {
		t.Fatalf("register = %v", r.body)
	}
	expect(t, b.login(email, password), 403, "email_not_verified")

	token := app.mail.lastToken(t, email)
	if !strings.Contains(app.mail.to(email)[0].Text, "http://console.test/verify-email?token=") {
		t.Fatal("the link does not point at the console")
	}
	expect(t, b.post("/api/auth/verify-email", map[string]string{"token": token}), 200, "")
	expect(t, b.post("/api/auth/verify-email", map[string]string{"token": token}), 400, "invalid_token")
	b.mustLogin(email, password)

	// Signing up with a registered address looks like a fresh sign-up and
	// creates nothing (no account enumeration).
	again := app.browser().post("/api/auth/register", map[string]string{"email": adminEmail, "password": "whatever-1234"})
	if again.status != 200 || again.body["status"] != "verification_sent" {
		t.Fatalf("register with a taken address = %v", again.body)
	}
	if len(app.mail.to(adminEmail)) != 0 {
		t.Fatal("a verified account got mail from someone registering its address")
	}
	expect(t, b.post("/api/auth/register", map[string]string{"email": "short@example.com", "password": "short"}), 400, "validation_error")
}

func TestE2ERegistrationSettings(t *testing.T) {
	app := newTestApp(t)
	admin := app.browser()
	admin.mustLogin(adminEmail, adminPassword)

	expect(t, admin.do(http.MethodPut, "/api/admin/settings/auth", map[string]bool{"registrationEnabled": false, "emailVerificationRequired": true}), 200, "")
	visitor := app.browser()
	expect(t, visitor.post("/api/auth/register", map[string]string{"email": "x@example.com", "password": "x-password-1"}), 403, "registration_closed")

	expect(t, admin.do(http.MethodPut, "/api/admin/settings/auth", map[string]bool{"registrationEnabled": true, "emailVerificationRequired": false}), 200, "")
	r := visitor.post("/api/auth/register", map[string]string{"email": "x@example.com", "password": "x-password-1"})
	if r.body["status"] != "ok" {
		t.Fatalf("register without verification = %v", r.body)
	}
	expect(t, visitor.get("/api/auth/me"), 200, "")
	// Without verification there is nothing to hide: a taken address says so.
	expect(t, app.browser().post("/api/auth/register", map[string]string{"email": "x@example.com", "password": "x-password-1"}), 409, "email_taken")
}

func TestE2EPasswordReset(t *testing.T) {
	app := newTestApp(t)
	signedIn := app.browser()
	signedIn.mustLogin(adminEmail, adminPassword)
	b := app.browser()

	// Unknown and known addresses get the same answer; only one gets mail.
	expect(t, b.post("/api/auth/forgot-password", map[string]string{"email": "nobody@example.com"}), 200, "")
	expect(t, b.post("/api/auth/forgot-password", map[string]string{"email": adminEmail}), 200, "")
	if len(app.mail.to("nobody@example.com")) != 0 {
		t.Fatal("mail went to an address without an account")
	}
	token := app.mail.lastToken(t, adminEmail)

	expect(t, b.post("/api/auth/reset-password", map[string]string{"token": token, "password": "brand-new-password"}), 200, "")
	expect(t, b.post("/api/auth/reset-password", map[string]string{"token": token, "password": "another-password"}), 400, "invalid_token")
	// Every existing session ends (V3.3.3).
	expect(t, signedIn.get("/api/auth/me"), 401, "unauthorized")
	expect(t, b.login(adminEmail, adminPassword), 401, "invalid_credentials")
	b.mustLogin(adminEmail, "brand-new-password")
}

func TestE2EChangePassword(t *testing.T) {
	app := newTestApp(t)
	here, elsewhere := app.browser(), app.browser()
	here.mustLogin(adminEmail, adminPassword)
	elsewhere.mustLogin(adminEmail, adminPassword)

	expect(t, here.post("/api/account/password", map[string]string{"currentPassword": "wrong-password", "newPassword": "brand-new-password"}), 400, "invalid_password")
	expect(t, here.post("/api/account/password", map[string]string{"currentPassword": adminPassword, "newPassword": "brand-new-password"}), 200, "")
	// Other sessions end; this one stays.
	expect(t, elsewhere.get("/api/auth/me"), 401, "unauthorized")
	expect(t, here.get("/api/auth/me"), 200, "")
}

func TestE2ETwoFactor(t *testing.T) {
	app := newTestApp(t)
	b := app.browser()
	b.mustLogin(adminEmail, adminPassword)

	setup := b.post("/api/account/totp/setup", nil)
	expect(t, setup, 200, "")
	secret := setup.body["secret"].(string)
	now := time.Now()
	code, _ := totp.GenerateCode(secret, now)
	expect(t, b.post("/api/account/totp/enable", map[string]string{"code": "000000"}), 400, "totp_invalid")
	enabled := b.post("/api/account/totp/enable", map[string]string{"code": code})
	expect(t, enabled, 200, "")
	recovery := enabled.body["recoveryCodes"].([]any)
	if len(recovery) != 10 {
		t.Fatalf("got %d recovery codes", len(recovery))
	}
	expect(t, b.post("/api/account/totp/setup", nil), 409, "totp_already_enabled")

	// A password alone no longer signs in.
	c := app.browser()
	r := c.login(adminEmail, adminPassword)
	if r.body["status"] != "totp_required" || c.cookie("suno2api_session") != nil {
		t.Fatalf("login with 2FA on = %v, session cookie %v", r.body, c.cookie("suno2api_session"))
	}
	pending := c.cookie("suno2api_login_pending")
	if pending == nil {
		t.Fatal("no pending-login cookie")
	}
	expect(t, c.get("/api/auth/me"), 401, "unauthorized")
	// The code used to enable cannot be replayed (V2.8.4).
	expect(t, c.post("/api/auth/login/totp", map[string]string{"code": code}), 400, "totp_invalid")
	next, _ := totp.GenerateCode(secret, now.Add(30*time.Second))
	expect(t, c.post("/api/auth/login/totp", map[string]string{"code": next}), 200, "")
	expect(t, c.get("/api/auth/me"), 200, "")

	// A recovery code works once, however it is typed.
	d := app.browser()
	d.login(adminEmail, adminPassword)
	typed := strings.ToLower(strings.ReplaceAll(recovery[0].(string), "-", ""))
	expect(t, d.post("/api/auth/login/totp", map[string]string{"recoveryCode": typed}), 200, "")
	e := app.browser()
	e.login(adminEmail, adminPassword)
	expect(t, e.post("/api/auth/login/totp", map[string]string{"recoveryCode": recovery[0].(string)}), 400, "totp_invalid")
	status := b.get("/api/account/totp")
	if status.body["recoveryCodesRemaining"] != float64(9) {
		t.Fatalf("totp status = %v", status.body)
	}

	// Five wrong codes, then the pending login is gone (V2.2.1).
	f := app.browser()
	f.login(adminEmail, adminPassword)
	for range 5 {
		expect(t, f.post("/api/auth/login/totp", map[string]string{"code": "111111"}), 400, "totp_invalid")
	}
	expect(t, f.post("/api/auth/login/totp", map[string]string{"code": "111111"}), 429, "rate_limited")
	fresh, _ := totp.GenerateCode(secret, now.Add(60*time.Second))
	expect(t, f.post("/api/auth/login/totp", map[string]string{"code": fresh}), 401, "login_expired")
	// Without a password step there is nothing to finish.
	expect(t, app.browser().post("/api/auth/login/totp", map[string]string{"code": fresh}), 401, "login_expired")

	// Turning it off needs the password.
	expect(t, b.post("/api/account/totp/disable", map[string]string{"password": "wrong-password"}), 400, "invalid_password")
	expect(t, b.post("/api/account/totp/disable", map[string]string{"password": adminPassword}), 200, "")
	app.browser().mustLogin(adminEmail, adminPassword)
}

func TestE2EAccessControl(t *testing.T) {
	app := newTestApp(t)
	admin := app.browser()
	admin.mustLogin(adminEmail, adminPassword)

	expect(t, admin.post("/api/admin/roles", map[string]any{"code": "manager", "name": "Manager", "permissions": []string{"user:read", "user:update", "role:read"}}), 200, "")
	expect(t, admin.post("/api/admin/roles", map[string]any{"code": "auditor", "name": "Auditor", "permissions": []string{"setting:read"}}), 200, "")
	managerID := app.createUser(admin, "manager@example.com", "manager-password", "manager")
	plainID := app.createUser(admin, "plain@example.com", "plain-password")
	adminID := admin.get("/api/auth/me").body["user"].(map[string]any)["id"].(string)

	m := app.browser()
	m.mustLogin("manager@example.com", "manager-password")
	expect(t, m.get("/api/admin/users"), 200, "")

	// Missing permission: 403 naming it.
	r := m.post("/api/admin/users", map[string]string{"email": "x@example.com", "password": "x-password-1"})
	expect(t, r, 403, "forbidden")
	if details, _ := r.body["details"].(map[string]any); details["missing"] != "user:create" {
		t.Fatalf("details = %v", r.body["details"])
	}
	// Cannot hand out a permission one lacks, nor the super role.
	expect(t, m.patch("/api/admin/users/"+plainID, map[string]any{"roleIds": []string{m.roleID("auditor")}}), 403, "insufficient_privilege")
	expect(t, m.patch("/api/admin/users/"+plainID, map[string]any{"roleIds": []string{m.roleID("superadmin")}}), 403, "insufficient_privilege")
	// Cannot manage a more privileged account.
	expect(t, m.patch("/api/admin/users/"+adminID, map[string]any{"displayName": "pwned"}), 403, "insufficient_privilege")
	// What one holds can be granted.
	expect(t, m.patch("/api/admin/users/"+plainID, map[string]any{"roleIds": []string{m.roleID("manager")}}), 200, "")

	// The last active super administrator stays.
	expect(t, admin.patch("/api/admin/users/"+adminID, map[string]any{"status": "disabled"}), 400, "cannot_disable_self")
	expect(t, admin.patch("/api/admin/users/"+adminID, map[string]any{"roleIds": []string{}}), 409, "last_superadmin")

	// Disabling an account ends its sessions at once.
	expect(t, admin.patch("/api/admin/users/"+managerID, map[string]any{"status": "disabled"}), 200, "")
	expect(t, m.get("/api/auth/me"), 401, "unauthorized")
	expect(t, m.login("manager@example.com", "manager-password"), 403, "account_disabled")

	// Changing a role's permissions applies to its holders right away.
	plain := app.browser()
	plain.mustLogin("plain@example.com", "plain-password")
	expect(t, plain.get("/api/admin/users"), 200, "")
	expect(t, admin.patch("/api/admin/roles/"+admin.roleID("manager"), map[string]any{"permissions": []string{"role:read"}}), 200, "")
	expect(t, plain.get("/api/admin/users"), 403, "forbidden")

	expect(t, admin.do(http.MethodDelete, "/api/admin/roles/"+admin.roleID("manager"), nil), 409, "role_in_use")
	expect(t, admin.do(http.MethodDelete, "/api/admin/roles/"+admin.roleID("superadmin"), nil), 403, "role_builtin")
	expect(t, admin.patch("/api/admin/roles/"+admin.roleID("superadmin"), map[string]any{"name": "x"}), 403, "role_immutable")
}

func TestE2EHealth(t *testing.T) {
	app := newTestApp(t)
	r := app.browser().get("/api/health")
	// Only the overall status: which dependency is down is not for outsiders.
	if r.status != 200 || len(r.body) != 1 || r.body["status"] != "ok" {
		t.Fatalf("health = %d %v", r.status, r.body)
	}
}
