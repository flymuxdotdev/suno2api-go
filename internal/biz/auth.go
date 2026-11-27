package biz

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/url"
	"strings"
	"time"

	"github.com/aapeli/suno2api-go/internal/conf"
	"github.com/aapeli/suno2api-go/internal/pkg/clientip"
	"github.com/aapeli/suno2api-go/internal/pkg/secure"

	"github.com/go-kratos/kratos/v3/log"
	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/durationpb"
)

// Rate limits, per OWASP Authentication / Forgot Password guidance: a
// generous per-IP cap, a tight per-account one.
var (
	limitLoginIP    = rateLimit{"login_ip", 50, 15 * time.Minute}
	limitLoginEmail = rateLimit{"login_email", 10, 15 * time.Minute}
	limitRegisterIP = rateLimit{"register_ip", 10, time.Hour}
	limitMailIP     = rateLimit{"mail_ip", 20, time.Hour}
	limitMailVerify = rateLimit{"mail_verify", 3, time.Hour}
	limitMailReset  = rateLimit{"mail_reset", 3, time.Hour}
	// Guessing the current password from a stolen session; each try also
	// costs an Argon2 hash.
	limitChangePassword = rateLimit{"change_password", 5, 15 * time.Minute}
)

// revokeResetLinks ends every password reset link issued to the user so far:
// once a password has been set, by whatever means, an older link (one sent
// to a mailbox that has since leaked, say) must not set it again.
func revokeResetLinks(ctx context.Context, state AuthStateRepo, userID uuid.UUID, opts AuthOptions) error {
	ttl := opts.PasswordResetTTL
	if ttl <= 0 {
		ttl = time.Hour
	}
	return state.RevokeEmailTokens(ctx, PasswordResetToken, userID, ttl)
}

type rateLimit struct {
	scope  string
	limit  int
	window time.Duration
}

// AuthOptions are the parts of the auth config the usecases need.
type AuthOptions struct {
	PublicBaseURL    string
	SessionTTL       time.Duration
	EmailVerifyTTL   time.Duration
	PasswordResetTTL time.Duration
}

// NewAuthOptions reads conf.Auth, applying defaults.
func NewAuthOptions(c *conf.Auth) AuthOptions {
	orDefault := func(d *durationpb.Duration, def time.Duration) time.Duration {
		if d == nil {
			return def
		}
		return d.AsDuration()
	}
	return AuthOptions{
		PublicBaseURL:    strings.TrimRight(c.GetPublicBaseUrl(), "/"),
		SessionTTL:       orDefault(c.GetSessionTtl(), 7*24*time.Hour),
		EmailVerifyTTL:   orDefault(c.GetEmailVerifyTtl(), 24*time.Hour),
		PasswordResetTTL: orDefault(c.GetPasswordResetTtl(), time.Hour),
	}
}

// Client is where a request came from, for rate limits and session records.
type Client struct {
	IP        string
	UserAgent string
}

// LoginResult is a started session.
type LoginResult struct {
	SessionToken string
}

// AuthUsecase covers sign-in, sessions, registration and email links.
type AuthUsecase struct {
	users    UserRepo
	roles    RoleRepo
	settings SettingRepo
	state    AuthStateRepo
	keys     AdminAPIKeyRepo
	mail     MailQueue
	box      *secure.Box
	oidc     OIDCProvider
	opts     AuthOptions
}

func NewAuthUsecase(users UserRepo, roles RoleRepo, settings SettingRepo, state AuthStateRepo, keys AdminAPIKeyRepo, mail MailQueue, box *secure.Box, oidc OIDCProvider, opts AuthOptions) *AuthUsecase {
	return &AuthUsecase{users: users, roles: roles, settings: settings, state: state, keys: keys, mail: mail, box: box, oidc: oidc, opts: opts}
}

// AuthenticateAdminAPIKey resolves a personal admin API key (sk-admin-...) to
// its owning user's principal and live RBAC access. Session is nil on the
// returned principal so session-only operations (password change, key minting)
// can reject API-key callers.
func (uc *AuthUsecase) AuthenticateAdminAPIKey(ctx context.Context, rawKey string) (*Principal, error) {
	rawKey = strings.TrimSpace(rawKey)
	if uc.keys == nil || !strings.HasPrefix(rawKey, AdminAPIKeyPrefix) {
		return nil, nil
	}
	key, err := uc.keys.GetByHash(ctx, hashAdminAPIKey(rawKey))
	if errors.Is(err, ErrAdminAPIKeyNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	if key.Expired(now) {
		return nil, nil
	}
	user, err := uc.users.Get(ctx, key.UserID)
	if errors.Is(err, ErrUserNotFound) || (err == nil && !user.Active()) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	access, err := loadAccess(ctx, uc.users, uc.state, user.ID)
	if err != nil {
		return nil, err
	}
	if key.LastUsedAt == nil || now.Sub(*key.LastUsedAt) > time.Minute {
		_ = uc.keys.TouchLastUsed(ctx, key.ID, now)
	}
	return &Principal{User: user, Session: nil, Access: access}, nil
}

// Authenticate resolves a session cookie to its principal. It returns nil
// (and no error) for a missing, expired or revoked session, or an account
// that is no longer active; revoke tells the caller to clear the cookie.
func (uc *AuthUsecase) Authenticate(ctx context.Context, token string) (p *Principal, revoke bool, err error) {
	if token == "" {
		return nil, false, nil
	}
	s, err := uc.state.GetSession(ctx, token)
	if err != nil || s == nil {
		return nil, s == nil && err == nil, err
	}
	user, err := uc.users.Get(ctx, s.UserID)
	if errors.Is(err, ErrUserNotFound) || (err == nil && !user.Active()) {
		return nil, true, uc.state.RevokeSession(ctx, s)
	}
	if err != nil {
		return nil, false, err
	}
	access, err := loadAccess(ctx, uc.users, uc.state, user.ID)
	if err != nil {
		return nil, false, err
	}
	return &Principal{User: user, Session: s, Access: access}, false, nil
}

// SessionTTL is how long a session cookie lives.
func (uc *AuthUsecase) SessionTTL() time.Duration { return uc.opts.SessionTTL }

// AuthSettings returns the sign-in settings.
func (uc *AuthUsecase) AuthSettings(ctx context.Context) (AuthSettings, error) {
	return loadAuthSettings(ctx, uc.settings)
}

// Login checks email and password. previousToken is the browser's current
// session cookie, which a fresh login replaces.
func (uc *AuthUsecase) Login(ctx context.Context, email, password, previousToken string, client Client) (*LoginResult, error) {
	email = normalizeEmail(email)
	if err := uc.limit(ctx, limitLoginIP, clientip.RateLimitKey(client.IP)); err != nil {
		return nil, err
	}
	if err := uc.limit(ctx, limitLoginEmail, email); err != nil {
		return nil, err
	}
	user, err := uc.users.GetByEmail(ctx, email)
	if err != nil && !errors.Is(err, ErrUserNotFound) {
		return nil, err
	}
	hash := ""
	if user != nil {
		hash = user.PasswordHash
	}
	// Always verify, so an unknown email takes as long as a wrong password.
	if !secure.VerifyPassword(hash, password) || user == nil {
		return nil, ErrInvalidCredentials
	}
	if !user.Active() {
		return nil, ErrAccountDisabled
	}
	settings, err := loadAuthSettings(ctx, uc.settings)
	if err != nil {
		return nil, err
	}
	if settings.EmailVerificationRequired && !user.EmailVerified() {
		return nil, ErrEmailNotVerified
	}
	// Single sign-on only: a password is the emergency way in for super
	// administrators, should the provider be down.
	sso, err := loadOIDCSettings(ctx, uc.settings)
	if err != nil {
		return nil, err
	}
	if sso.PasswordOnlyForSuper() {
		access, err := loadAccess(ctx, uc.users, uc.state, user.ID)
		if err != nil {
			return nil, err
		}
		if !access.IsSuper {
			return nil, ErrPasswordLoginDisabled
		}
	}
	if secure.NeedsRehash(user.PasswordHash) {
		if err := uc.users.SetPasswordHash(ctx, user.ID, secure.HashPassword(password)); err != nil {
			return nil, err
		}
	}
	if err := uc.state.ResetHits(ctx, limitLoginEmail.scope, email); err != nil {
		return nil, err
	}
	token, err := uc.startSession(ctx, user.ID, previousToken, client)
	if err != nil {
		return nil, err
	}
	return &LoginResult{SessionToken: token}, nil
}

func (uc *AuthUsecase) startSession(ctx context.Context, userID uuid.UUID, previousToken string, client Client) (string, error) {
	// A fresh login replaces whatever session this browser held (session
	// fixation).
	if previousToken != "" {
		if old, err := uc.state.GetSession(ctx, previousToken); err == nil && old != nil {
			if err := uc.state.RevokeSession(ctx, old); err != nil {
				return "", err
			}
		}
	}
	token, err := uc.state.CreateSession(ctx, userID, client.IP, client.UserAgent)
	if err != nil {
		return "", err
	}
	return token, uc.users.TouchLastLogin(ctx, userID)
}

// Logout ends the caller's session.
func (uc *AuthUsecase) Logout(ctx context.Context) error {
	p, err := PrincipalFrom(ctx)
	if err != nil {
		return err
	}
	if p.Session == nil {
		return nil
	}
	return uc.state.RevokeSession(ctx, p.Session)
}

// Me returns the caller.
func (uc *AuthUsecase) Me(ctx context.Context) (*Principal, error) {
	return PrincipalFrom(ctx)
}

// RegisterResult: SessionToken is set when the account is signed in now;
// otherwise a verification email went out (or the address was taken, which
// looks the same from outside).
type RegisterResult struct {
	SessionToken string
}

// Register creates a self-service account with the built-in user role.
func (uc *AuthUsecase) Register(ctx context.Context, email, password, displayName, previousToken string, client Client) (*RegisterResult, error) {
	email = normalizeEmail(email)
	settings, err := loadAuthSettings(ctx, uc.settings)
	if err != nil {
		return nil, err
	}
	if !settings.RegistrationEnabled {
		return nil, ErrRegistrationClosed
	}
	// Single sign-on only: accounts come from the provider.
	if sso, err := loadOIDCSettings(ctx, uc.settings); err != nil {
		return nil, err
	} else if sso.PasswordOnlyForSuper() {
		return nil, ErrRegistrationClosed
	}
	if err := uc.limit(ctx, limitRegisterIP, clientip.RateLimitKey(client.IP)); err != nil {
		return nil, err
	}

	existing, err := uc.users.GetByEmail(ctx, email)
	if err != nil && !errors.Is(err, ErrUserNotFound) {
		return nil, err
	}
	if existing != nil {
		if !settings.EmailVerificationRequired {
			return nil, ErrEmailTaken
		}
		// Run dummy Argon2id work matching HashPassword so response timing
		// cannot distinguish an existing account from a fresh sign-up.
		_ = secure.VerifyPassword("", password)
		// Same answer as a fresh sign-up, so the form cannot probe for
		// accounts. An unverified owner gets the link again.
		if !existing.EmailVerified() && existing.Active() {
			if ok, err := uc.state.Hit(ctx, limitMailVerify.scope, email, limitMailVerify.limit, limitMailVerify.window); err == nil && ok {
				uc.sendVerification(ctx, existing)
			}
		}
		return &RegisterResult{}, nil
	}

	role, err := uc.roles.GetByCode(ctx, RoleUser)
	if err != nil {
		return nil, err
	}
	user := &User{Email: email, PasswordHash: secure.HashPassword(password), DisplayName: displayName, Status: UserActive}
	if !settings.EmailVerificationRequired {
		now := time.Now()
		user.EmailVerifiedAt = &now
	}
	user, err = uc.users.Create(ctx, user, []uuid.UUID{role.ID})
	if errors.Is(err, ErrEmailTaken) && settings.EmailVerificationRequired {
		// Lost a race with another sign-up for the same address.
		return &RegisterResult{}, nil
	}
	if err != nil {
		return nil, err
	}
	if settings.EmailVerificationRequired {
		uc.sendVerification(ctx, user)
		return &RegisterResult{}, nil
	}
	token, err := uc.startSession(ctx, user.ID, previousToken, client)
	if err != nil {
		return nil, err
	}
	return &RegisterResult{SessionToken: token}, nil
}

// VerifyEmail consumes a verification link.
func (uc *AuthUsecase) VerifyEmail(ctx context.Context, token string) error {
	userID, err := uc.state.ConsumeEmailToken(ctx, EmailVerifyToken, token)
	if err != nil {
		return err
	}
	if userID == uuid.Nil {
		return ErrInvalidToken
	}
	user, err := uc.users.Get(ctx, userID)
	if errors.Is(err, ErrUserNotFound) {
		return ErrInvalidToken
	}
	if err != nil {
		return err
	}
	if user.EmailVerified() {
		return nil
	}
	return uc.users.MarkEmailVerified(ctx, user.ID)
}

// ResendVerification answers the same whether or not the account exists.
func (uc *AuthUsecase) ResendVerification(ctx context.Context, email string, client Client) error {
	email = normalizeEmail(email)
	if err := uc.limit(ctx, limitMailIP, clientip.RateLimitKey(client.IP)); err != nil {
		return err
	}
	if ok, err := uc.state.Hit(ctx, limitMailVerify.scope, email, limitMailVerify.limit, limitMailVerify.window); err != nil || !ok {
		return err
	}
	user, err := uc.users.GetByEmail(ctx, email)
	if errors.Is(err, ErrUserNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if user.Active() && !user.EmailVerified() {
		uc.sendVerification(ctx, user)
	}
	return nil
}

// ForgotPassword answers the same whether or not the account exists.
func (uc *AuthUsecase) ForgotPassword(ctx context.Context, email string, client Client) error {
	email = normalizeEmail(email)
	if err := uc.limit(ctx, limitMailIP, clientip.RateLimitKey(client.IP)); err != nil {
		return err
	}
	if ok, err := uc.state.Hit(ctx, limitMailReset.scope, email, limitMailReset.limit, limitMailReset.window); err != nil || !ok {
		return err
	}
	user, err := uc.users.GetByEmail(ctx, email)
	if errors.Is(err, ErrUserNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if !user.Active() {
		return nil
	}
	token, err := uc.state.IssueEmailToken(ctx, PasswordResetToken, user.ID, uc.opts.PasswordResetTTL)
	if err != nil {
		return err
	}
	link := uc.link("/reset-password", token)
	uc.enqueue(ctx, resetPasswordEmail(user.Email, link, uc.opts.PasswordResetTTL))
	return nil
}

// ResetPassword sets a new password from a reset link and ends every
// session of the account.
func (uc *AuthUsecase) ResetPassword(ctx context.Context, token, password string) error {
	userID, err := uc.state.ConsumeEmailToken(ctx, PasswordResetToken, token)
	if err != nil {
		return err
	}
	if userID == uuid.Nil {
		return ErrInvalidToken
	}
	user, err := uc.users.Get(ctx, userID)
	if errors.Is(err, ErrUserNotFound) || (err == nil && !user.Active()) {
		return ErrInvalidToken
	}
	if err != nil {
		return err
	}
	if err := uc.users.SetPasswordHash(ctx, user.ID, secure.HashPassword(password)); err != nil {
		return err
	}
	if err := revokeResetLinks(ctx, uc.state, user.ID, uc.opts); err != nil {
		return err
	}
	// Following the link proved the address works.
	if !user.EmailVerified() {
		if err := uc.users.MarkEmailVerified(ctx, user.ID); err != nil {
			return err
		}
	}
	if err := uc.state.RevokeSessions(ctx, user.ID, ""); err != nil {
		return err
	}
	if uc.keys != nil {
		if err := uc.keys.DeleteAllByUser(ctx, user.ID); err != nil {
			return err
		}
	}
	return nil
}

func (uc *AuthUsecase) limit(ctx context.Context, l rateLimit, ident string) error {
	ok, err := uc.state.Hit(ctx, l.scope, ident, l.limit, l.window)
	if err != nil {
		return err
	}
	if !ok {
		return ErrRateLimited
	}
	return nil
}

func (uc *AuthUsecase) sendVerification(ctx context.Context, user *User) {
	token, err := uc.state.IssueEmailToken(ctx, EmailVerifyToken, user.ID, uc.opts.EmailVerifyTTL)
	if err != nil {
		log.Error("issue email verification token", "err", err)
		return
	}
	uc.enqueue(ctx, verifyEmail(user.Email, uc.link("/verify-email", token), uc.opts.EmailVerifyTTL))
}

// enqueue hands mail to the worker. A failure (Redis down) is logged, not
// returned: the reply must look the same whether or not mail went out.
func (uc *AuthUsecase) enqueue(ctx context.Context, e *Email) {
	if err := uc.mail.EnqueueEmail(ctx, e); err != nil {
		log.Error("enqueue email", "subject", e.Subject, "err", err)
	}
}

func (uc *AuthUsecase) link(path, token string) string {
	return uc.opts.PublicBaseURL + path + "?" + url.Values{"token": {token}}.Encode()
}

func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

func loadAuthSettings(ctx context.Context, repo SettingRepo) (AuthSettings, error) {
	s := DefaultAuthSettings
	if _, err := repo.Load(ctx, settingAuth, &s); err != nil {
		return AuthSettings{}, err
	}
	return s, nil
}

// loadAccess reads the cached access, computing it from the roles on a miss.
func loadAccess(ctx context.Context, users UserRepo, state AuthStateRepo, userID uuid.UUID) (*Access, error) {
	a, version, err := state.CachedAccess(ctx, userID)
	if err != nil || a != nil {
		return a, err
	}
	roles, err := users.Roles(ctx, userID)
	if err != nil {
		return nil, err
	}
	a = accessOf(roles)
	return a, state.CacheAccess(ctx, userID, version, a)
}

func verifyEmail(to, link string, ttl time.Duration) *Email {
	return mailWithLink(to, "【Suno2API】验证你的邮箱", "请点击下面的链接验证你的邮箱地址：", link, "验证邮箱",
		fmt.Sprintf("链接 %d 小时内有效。如果这不是你本人的操作，请忽略这封邮件。", int(ttl.Hours())))
}

func resetPasswordEmail(to, link string, ttl time.Duration) *Email {
	return mailWithLink(to, "【Suno2API】重置密码", "我们收到了重置你账号密码的请求，请点击下面的链接设置新密码：", link, "重置密码",
		fmt.Sprintf("链接 %d 分钟内有效。如果这不是你本人的操作，请忽略这封邮件，密码不会改变。", int(ttl.Minutes())))
}

func mailWithLink(to, subject, intro, link, linkText, footer string) *Email {
	esc := html.EscapeString
	return &Email{
		To:      []string{to},
		Subject: subject,
		Text:    strings.Join([]string{"你好，", intro, link, "", footer}, "\n"),
		HTML: `<div style="font-family:sans-serif;font-size:14px;line-height:1.6">` +
			"<p>你好，</p><p>" + esc(intro) + `</p><p><a href="` + esc(link) + `">` + esc(linkText) + "</a></p>" +
			"<p>" + esc(footer) + "</p></div>",
	}
}
