package main

// End-to-end tests of sign-in, sessions, email links and
// account administration: the real HTTP server (service, biz and data) on a
// fresh Postgres database and a dedicated Redis database, driven like a
// browser with a cookie jar. They need the docker compose services and run
// with SUNO2API_INTEGRATION=1 (`make test-integration`).
//
// OWASP references: ASVS 4.0.3 V2 (authentication), V3 (session
// management), V4 (access control); Authentication, Session Management,
// Forgot Password and CSRF cheat sheets.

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
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/conf"
	"github.com/flymuxdotdev/suno2api-go/internal/data"
	"github.com/flymuxdotdev/suno2api-go/internal/server"
	"github.com/flymuxdotdev/suno2api-go/internal/service"

	"github.com/google/uuid"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/redis/go-redis/v9"
)

// e2eRedisDB is the Redis database these tests own and flush; the data
// package's tests use 15, and packages run in parallel.
const e2eRedisDB = 14

const adminEmail, adminPassword = "admin@example.com", "admin-password-1"

type testApp struct {
	t    *testing.T
	url  string
	mail *mailbox
	rdb  redis.UniversalClient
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
	ca := &conf.Auth{SecretKey: strings.Repeat("s", 32)}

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

	return authHTTPFixture(t, cs, ca, d, true)
}

func authHTTPFixture(t *testing.T, cs *conf.Server, ca *conf.Auth, d *data.Data, seed bool) *testApp {
	t.Helper()
	ctx := t.Context()
	users, roles, settings := data.NewUserRepo(d), data.NewRoleRepo(d), data.NewSettingRepo(d)
	seedAuth := biz.DefaultAuthSettings
	seedAuth.PublicBaseURL = "http://console.test"
	if err := settings.Save(ctx, "auth", seedAuth); err != nil {
		t.Fatal(err)
	}
	state := data.NewAuthStateRepo(d)
	mail := &mailbox{}
	box, err := biz.NewSecretBox(ca)
	if err != nil {
		t.Fatal(err)
	}
	oidc := data.NewOIDCProvider(
		data.WithOIDCHTTPClient(&http.Client{Timeout: 10 * time.Second}),
		data.WithOIDCAllowLoopbackHTTP(),
	)
	adminKeys := data.NewAdminAPIKeyRepo(d)
	voiceFactory := data.NewVoiceClonerFactory()
	tuningStore := biz.NewSunoTuningStore(settings)
	authUC := biz.NewAuthUsecase(users, roles, settings, state, adminKeys, mail, box, oidc)
	userUC := biz.NewUserUsecase(users, roles, state, adminKeys, settings)
	cookies := service.NewCookies(ca)
	ips, err := service.NewClientIP(cs)
	if err != nil {
		t.Fatal(err)
	}
	metrics, mcleanup, err := server.NewMetrics(cs)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mcleanup)
	settingUC := biz.NewSettingUsecase(settings, roles, box, oidc, nil, nil, nil, voiceFactory, tuningStore)
	settingUC.SetOnAuthSettingsSaved(authUC.InvalidateAuthSettingsCache)
	srv := server.NewHTTPServer(cs, &server.Services{
		Auth:          service.NewAuthService(authUC, cookies, ips),
		Account:       service.NewAccountService(biz.NewAccountUsecase(users, state, adminKeys, settings), cookies, ips),
		User:          service.NewUserService(userUC),
		Role:          service.NewRoleService(biz.NewRoleUsecase(roles, state)),
		Setting:       service.NewSettingService(settingUC),
		Health:        service.NewHealthService(biz.NewHealthUsecase(data.NewHealthRepo(d))),
		Docs:          service.NewDocsService(authUC, cookies),
		Authenticator: service.NewAuthenticator(authUC, cookies),
	}, metrics)
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	if seed {
		if _, err := userUC.CreateSuperuser(ctx, adminEmail, adminPassword, "Admin"); err != nil {
			t.Fatal(err)
		}
	}
	return &testApp{t: t, url: ts.URL, mail: mail, rdb: data.RedisClient(d)}
}

type deliveredMail chan *biz.Email

func (m deliveredMail) Send(ctx context.Context, msg *biz.Email) error {
	select {
	case m <- msg:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestSQLiteNoRedisRestart(t *testing.T) {
	t.Setenv("SUNO2API_REDIS_ADDR", "")
	t.Setenv("SUNO2API_REDIS_ADDRS", "")
	t.Setenv("SUNO2API_REDIS_MASTER_NAME", "")
	t.Setenv("SUNO2API_REDIS_MODE", "standalone")
	t.Setenv("SUNO2API_DATABASE_DRIVER", "sqlite")
	t.Setenv("SUNO2API_DATABASE_SOURCE", filepath.Join(t.TempDir(), "server.db"))
	t.Setenv("SUNO2API_AUTH_SECRET_KEY", strings.Repeat("s", 32))
	t.Setenv("SUNO2API_AUTH_COOKIE_SECURE", "false")
	bc, _, closeConfig, err := loadBootstrapConfig("../../configs", "")
	if err != nil {
		t.Fatal(err)
	}
	defer closeConfig()
	if addr := bc.Data.Redis.Addr; addr != "" {
		t.Fatalf("redis addr=%q", addr)
	}
	bc.Data.Database.AutoMigrate = true
	cs := &conf.Server{Http: &conf.Server_HTTP{}, Worker: &conf.Server_Worker{}}
	box, err := biz.NewMailBox(bc.Auth)
	if err != nil {
		t.Fatal(err)
	}
	var b *browser
	t.Run("enqueue", func(t *testing.T) {
		d, cleanup, err := data.NewData(bc.Data)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(cleanup)
		if data.RedisClient(d) != nil {
			t.Fatal("unexpected Redis")
		}
		b = authHTTPFixture(t, cs, bc.Auth, d, true).browser()
		expect(t, b.get("/api/health"), 200, "")
		b.mustLogin(adminEmail, adminPassword)
		if w, err := server.NewWorker(cs, nil, d.Jobs(), nil, nil); err != nil || w != nil {
			t.Fatal(w, err)
		}
		if err := data.NewMailQueue(d, box).EnqueueEmail(t.Context(), &biz.Email{Subject: "restart"}); err != nil {
			t.Fatal(err)
		}
	})
	if t.Failed() {
		return
	}
	d, cleanup, err := data.NewData(bc.Data)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cleanup)
	b.app = authHTTPFixture(t, cs, bc.Auth, d, false)
	expect(t, b.get("/api/auth/me"), 200, "")
	delivered := make(deliveredMail, 1)
	tasks := service.NewTaskService(biz.NewMailUsecase(delivered, box), biz.NewMaintenanceUsecase(data.NewAuthStateRepo(d)), biz.NewSunoProxyUsecaseWithBox(data.NewSunoProxyRepo(d), nil, nil), nil, nil, nil, nil)
	cs.Worker.Enabled = true
	w, err := server.NewWorker(cs, nil, d.Jobs(), tasks, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := w.Stop(t.Context()); err != nil {
			t.Error(err)
		}
	}()
	select {
	case m := <-delivered:
		if m.Subject != "restart" {
			t.Fatal(m.Subject)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("mail not consumed")
	}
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
func (b *browser) put(path string, body any) reply   { return b.do(http.MethodPut, path, body) }

func (b *browser) login(email, password string) reply {
	return b.post("/api/auth/login", map[string]string{"email": email, "password": password})
}

// mustLogin signs in with a password.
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

	// Pre-registration defense: if an attacker signs up with an unverified
	// address and the real owner later registers, the owner receives a
	// password-reset link (so they set their own password) rather than a
	// verification link that would validate the attacker's password.
	const victimEmail = "pre-reg@example.com"
	expect(t, app.browser().post("/api/auth/register", map[string]string{"email": victimEmail, "password": "attacker-password-1"}), 200, "")
	expect(t, app.browser().post("/api/auth/register", map[string]string{"email": victimEmail, "password": "victim-password-2"}), 200, "")
	mails := app.mail.to(victimEmail)
	if len(mails) != 2 || !strings.Contains(mails[1].Text, "/reset-password?token=") {
		t.Fatalf("duplicate registration of unverified account mailed %d messages, last=%q; want reset-password link", len(mails), mails[len(mails)-1].Text)
	}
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
	oldCookie := here.cookie("suno2api_session").Value

	expect(t, here.post("/api/account/password", map[string]string{"currentPassword": "wrong-password", "newPassword": "brand-new-password"}), 400, "invalid_password")
	expect(t, here.post("/api/account/password", map[string]string{"currentPassword": adminPassword, "newPassword": "brand-new-password"}), 200, "")
	// Other sessions end; this browser stays signed in with a rotated token and the old token is revoked.
	expect(t, elsewhere.get("/api/auth/me"), 401, "unauthorized")
	expect(t, here.get("/api/auth/me"), 200, "")
	if newCookie := here.cookie("suno2api_session").Value; newCookie == "" || newCookie == oldCookie {
		t.Fatalf("session cookie was not rotated on password change")
	}
	stale := app.browser()
	u, _ := url.Parse(app.url)
	stale.http.Jar.SetCookies(u, []*http.Cookie{{Name: "suno2api_session", Value: oldCookie, Path: "/"}})
	expect(t, stale.get("/api/auth/me"), 401, "unauthorized")
}

// Local two-factor sign-in is gone: a password completes the login in one
// step, and the old enrolment and second-step endpoints no longer exist.
func TestE2ENoLocalTwoFactor(t *testing.T) {
	app := newTestApp(t)
	b := app.browser()
	b.mustLogin(adminEmail, adminPassword)
	for _, path := range []string{
		"/api/auth/login/totp",
		"/api/account/totp/setup",
		"/api/account/totp/enable",
		"/api/account/totp/disable",
	} {
		if r := b.post(path, map[string]string{"code": "123456"}); r.status != 404 {
			t.Fatalf("POST %s = %d, want 404", path, r.status)
		}
	}
	if r := b.get("/api/account/totp"); r.status != 404 {
		t.Fatalf("GET /api/account/totp = %d, want 404", r.status)
	}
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

func TestE2EAdminAPIKeys(t *testing.T) {
	app := newTestApp(t)
	admin := app.browser()
	admin.mustLogin(adminEmail, adminPassword)

	// Create a personal admin API key.
	created := admin.post("/api/account/api-keys", map[string]any{"name": "Chrome Extension", "expiresInDays": 30})
	expect(t, created, 200, "")
	plainKey, _ := created.body["plainKey"].(string)
	if !strings.HasPrefix(plainKey, biz.AdminAPIKeyPrefix) {
		t.Fatalf("plainKey = %q, want %s prefix", plainKey, biz.AdminAPIKeyPrefix)
	}
	keyObj := created.body["apiKey"].(map[string]any)
	keyID := keyObj["id"].(string)

	// Helper calling the API with Bearer token only (no cookies, no X-Requested-With).
	callBearer := func(method, path, token string, body any) reply {
		t.Helper()
		var rdr *bytes.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rdr = bytes.NewReader(b)
		} else {
			rdr = bytes.NewReader(nil)
		}
		req, err := http.NewRequest(method, app.url+path, rdr)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return reply{status: resp.StatusCode, body: out, header: resp.Header}
	}

	// Valid Bearer key authenticates GET and unsafe POST without CSRF header.
	me := callBearer(http.MethodGet, "/api/auth/me", plainKey, nil)
	expect(t, me, 200, "")
	if me.body["user"].(map[string]any)["email"] != adminEmail {
		t.Fatalf("bearer me = %v", me.body)
	}
	expect(t, callBearer(http.MethodGet, "/api/admin/users", plainKey, nil), 200, "")

	// Session-only operations reject API key callers (no privilege escalation).
	expect(t, callBearer(http.MethodPost, "/api/account/api-keys", plainKey, map[string]any{"name": "nested"}), 403, "forbidden")
	expect(t, callBearer(http.MethodDelete, "/api/account/api-keys/"+keyID, plainKey, nil), 403, "forbidden")

	// Plain user's key inherits only their permissions (no user:read -> 403).
	app.createUser(admin, "plain@example.com", "plain-password-1", "user")
	plain := app.browser()
	plain.mustLogin("plain@example.com", "plain-password-1")
	plainCreated := plain.post("/api/account/api-keys", map[string]any{"name": "Plain Key"})
	expect(t, plainCreated, 200, "")
	plainBearer := plainCreated.body["plainKey"].(string)
	expect(t, callBearer(http.MethodGet, "/api/auth/me", plainBearer, nil), 200, "")
	expect(t, callBearer(http.MethodGet, "/api/admin/users", plainBearer, nil), 403, "forbidden")

	// A rejected password change preserves the key. A successful one revokes only this user's keys.
	expect(t, plain.post("/api/account/password", map[string]string{"currentPassword": "wrong-password", "newPassword": "new-password-2"}), 400, "invalid_password")
	expect(t, callBearer(http.MethodGet, "/api/auth/me", plainBearer, nil), 200, "")
	expect(t, plain.post("/api/account/password", map[string]string{"currentPassword": "plain-password-1", "newPassword": "new-password-2"}), 200, "")
	expect(t, callBearer(http.MethodGet, "/api/auth/me", plainBearer, nil), 401, "unauthorized")
	expect(t, callBearer(http.MethodGet, "/api/auth/me", plainKey, nil), 200, "")

	// Revoking the key invalidates it immediately.
	expect(t, admin.do(http.MethodDelete, "/api/account/api-keys/"+keyID, nil), 200, "")
	expect(t, callBearer(http.MethodGet, "/api/auth/me", plainKey, nil), 401, "unauthorized")
}

func TestRuntimeSystemSettingsE2E(t *testing.T) {
	app := newTestApp(t)
	admin := app.browser()
	admin.mustLogin(adminEmail, adminPassword)

	// 1. Initial GET /api/admin/settings includes auth runtime fields, voice, and sunoTuning.
	got := admin.get("/api/admin/settings")
	expect(t, got, 200, "")
	authMap := got.body["auth"].(map[string]any)
	if authMap["publicBaseUrl"] != "http://console.test" || authMap["enableDocs"] != false {
		t.Fatalf("unexpected initial auth settings: %v", authMap)
	}
	voiceMap := got.body["voice"].(map[string]any)
	if voiceMap["enabled"] != false || voiceMap["provider"] != "volcengine" || voiceMap["aacSupported"] != true {
		t.Fatalf("unexpected initial voice settings: %v", voiceMap)
	}
	tuningMap := got.body["sunoTuning"].(map[string]any)
	if tuningMap["failoverAttempts"] != float64(3) || tuningMap["clipPollTimeoutSeconds"] != float64(600) {
		t.Fatalf("unexpected initial sunoTuning settings: %v", tuningMap)
	}

	// 2. /swagger is 404 while enableDocs is false, then 200 immediately after enabling.
	expect(t, admin.get("/swagger"), 404, "not_found")

	updAuth := admin.put("/api/admin/settings/auth", map[string]any{
		"registrationEnabled":       true,
		"emailVerificationRequired": true,
		"publicBaseUrl":             "https://gateway.example.com/",
		"sessionTtlSeconds":         7200,
		"emailVerifyTtlSeconds":     3600,
		"passwordResetTtlSeconds":   1800,
		"enableDocs":                true,
	})
	expect(t, updAuth, 200, "")
	if updAuth.body["publicBaseUrl"] != "https://gateway.example.com" || updAuth.body["enableDocs"] != true {
		t.Fatalf("updated auth settings = %v", updAuth.body)
	}
	expect(t, admin.get("/swagger"), 200, "")
	afterAuth := admin.get("/api/admin/settings")
	expect(t, afterAuth, 200, "")
	if oidcMap := afterAuth.body["oidc"].(map[string]any); oidcMap["redirectUrl"] != "https://gateway.example.com/auth/oidc/callback" {
		t.Fatalf("oidc redirectUrl did not follow publicBaseUrl: %v", oidcMap["redirectUrl"])
	}

	// 3. Voice settings seal API key and never echo it back.
	updVoice := admin.put("/api/admin/settings/voice", map[string]any{
		"enabled":        true,
		"provider":       "volcengine",
		"apiKey":         "secret-volc-key",
		"timeoutSeconds": 75,
	})
	expect(t, updVoice, 200, "")
	if updVoice.body["enabled"] != true || updVoice.body["apiKeySet"] != true || updVoice.body["apiKey"] != "" {
		t.Fatalf("updated voice settings = %v", updVoice.body)
	}

	// 4. Suno tuning rejects invalid invariants and persists valid overrides.
	badTuning := admin.put("/api/admin/settings/suno-tuning", map[string]any{
		"refreshLockTtlSeconds":  40,
		"refreshLockWaitSeconds": 40,
	})
	expect(t, badTuning, 400, "validation_error")

	goodTuning := admin.put("/api/admin/settings/suno-tuning", map[string]any{
		"failoverAttempts":                    5,
		"cooldownRateLimitedSeconds":          180,
		"maintenanceClipSweepIntervalSeconds": 90,
		"voiceInstancesPerGroup":              3,
	})
	expect(t, goodTuning, 200, "")
	if goodTuning.body["failoverAttempts"] != float64(5) || goodTuning.body["maintenanceClipSweepIntervalSeconds"] != float64(90) ||
		goodTuning.body["voiceInstancesPerGroup"] != float64(3) || goodTuning.body["voiceDormantSweepIntervalSeconds"] != float64(0) ||
		goodTuning.body["voiceWaitTimeoutSeconds"] != float64(900) {
		t.Fatalf("updated sunoTuning = %v", goodTuning.body)
	}
	badVoiceTuning := admin.put("/api/admin/settings/suno-tuning", map[string]any{
		"voiceSlotReleaseThresholdPercent": 40,
	})
	expect(t, badVoiceTuning, 400, "validation_error")
}
