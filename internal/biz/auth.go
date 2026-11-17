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
	"github.com/aapeli/suno2api-go/internal/pkg/secure"

	"github.com/go-kratos/kratos/v3/log"
	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/durationpb"
)

const (
	pendingLoginMaxAttempts = 5
	totpSetupTTL            = 10 * time.Minute
	mailSendTimeout         = time.Minute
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
)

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
	TotpIssuer       string
}

// NewAuthOptions reads conf.Auth, applying defaults.
func NewAuthOptions(c *conf.Auth) AuthOptions {
	orDefault := func(d *durationpb.Duration, def time.Duration) time.Duration {
		if d == nil {
			return def
		}
		return d.AsDuration()
	}
	issuer := c.GetTotpIssuer()
	if issuer == "" {
		issuer = "Suno2API"
	}
	return AuthOptions{
		PublicBaseURL:    strings.TrimRight(c.GetPublicBaseUrl(), "/"),
		SessionTTL:       orDefault(c.GetSessionTtl(), 7*24*time.Hour),
		EmailVerifyTTL:   orDefault(c.GetEmailVerifyTtl(), 24*time.Hour),
		PasswordResetTTL: orDefault(c.GetPasswordResetTtl(), time.Hour),
		TotpIssuer:       issuer,
	}
}

// NewSecretBox is the box TOTP secrets are encrypted with.
func NewSecretBox(c *conf.Auth) (*secure.Box, error) {
	box, err := secure.NewBox(c.GetSecretKey(), "suno2api:totp")
	if err != nil {
		return nil, fmt.Errorf("auth.secret_key (set SUNO2API_AUTH_SECRET_KEY): %w", err)
	}
	return box, nil
}

// Client is where a request came from, for rate limits and session records.
type Client struct {
	IP        string
	UserAgent string
}

// LoginResult says how a login step ended. Exactly one token is set.
type LoginResult struct {
	// TotpRequired: PendingToken goes back for LoginTotp.
	TotpRequired bool
	PendingToken string
	SessionToken string
}

// AuthUsecase covers sign-in, sessions, registration and email links.
type AuthUsecase struct {
	users    UserRepo
	roles    RoleRepo
	settings SettingRepo
	state    AuthStateRepo
	mailer   Mailer
	box      *secure.Box
	opts     AuthOptions
}

func NewAuthUsecase(users UserRepo, roles RoleRepo, settings SettingRepo, state AuthStateRepo, mailer Mailer, box *secure.Box, opts AuthOptions) *AuthUsecase {
	return &AuthUsecase{users: users, roles: roles, settings: settings, state: state, mailer: mailer, box: box, opts: opts}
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
	if err := uc.limit(ctx, limitLoginIP, client.IP); err != nil {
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
	if secure.NeedsRehash(user.PasswordHash) {
		if err := uc.users.SetPasswordHash(ctx, user.ID, secure.HashPassword(password)); err != nil {
			return nil, err
		}
	}
	if err := uc.state.ResetHits(ctx, limitLoginEmail.scope, email); err != nil {
		return nil, err
	}
	if user.TotpEnabled() {
		token, err := uc.state.CreatePendingLogin(ctx, user.ID)
		if err != nil {
			return nil, err
		}
		return &LoginResult{TotpRequired: true, PendingToken: token}, nil
	}
	token, err := uc.startSession(ctx, user.ID, previousToken, client)
	if err != nil {
		return nil, err
	}
	return &LoginResult{SessionToken: token}, nil
}

// LoginTotp finishes a two-factor login. Exactly one of code and
// recoveryCode is set (the service checks).
func (uc *AuthUsecase) LoginTotp(ctx context.Context, pendingToken, code, recoveryCode, previousToken string, client Client) (*LoginResult, error) {
	if pendingToken == "" {
		return nil, ErrLoginExpired
	}
	userID, ok, err := uc.state.PendingLogin(ctx, pendingToken, pendingLoginMaxAttempts)
	if err != nil {
		return nil, err
	}
	if userID == uuid.Nil {
		return nil, ErrLoginExpired
	}
	if !ok {
		return nil, ErrRateLimited
	}
	user, err := uc.users.Get(ctx, userID)
	if err != nil || !user.Active() || user.TotpSecretEncrypted == nil {
		_ = uc.state.DeletePendingLogin(ctx, pendingToken)
		return nil, ErrLoginExpired
	}

	if code != "" {
		secret, err := uc.box.Open(*user.TotpSecretEncrypted)
		if err != nil {
			return nil, err
		}
		last, err := uc.state.TotpLastStep(ctx, user.ID)
		if err != nil {
			return nil, err
		}
		step := secure.VerifyTOTP(secret, code, last, time.Now())
		if step < 0 {
			return nil, ErrTotpInvalid
		}
		if err := uc.state.SetTotpLastStep(ctx, user.ID, step); err != nil {
			return nil, err
		}
	} else {
		used, err := uc.users.UseRecoveryCode(ctx, user.ID, secure.HashRecoveryCode(recoveryCode))
		if err != nil {
			return nil, err
		}
		if !used {
			return nil, ErrTotpInvalid
		}
	}

	if err := uc.state.DeletePendingLogin(ctx, pendingToken); err != nil {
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
	if err := uc.limit(ctx, limitRegisterIP, client.IP); err != nil {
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
	if err := uc.limit(ctx, limitMailIP, client.IP); err != nil {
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
	if err := uc.limit(ctx, limitMailIP, client.IP); err != nil {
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
	uc.sendAsync(resetPasswordEmail(user.Email, link, uc.opts.PasswordResetTTL))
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
	// Following the link proved the address works.
	if !user.EmailVerified() {
		if err := uc.users.MarkEmailVerified(ctx, user.ID); err != nil {
			return err
		}
	}
	return uc.state.RevokeSessions(ctx, user.ID, "")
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
	uc.sendAsync(verifyEmail(user.Email, uc.link("/verify-email", token), uc.opts.EmailVerifyTTL))
}

// sendAsync sends outside the request, so the reply (and its timing) does
// not depend on the mail server or on whether a mail was sent at all.
func (uc *AuthUsecase) sendAsync(e *Email) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), mailSendTimeout)
		defer cancel()
		if err := uc.mailer.Send(ctx, e); err != nil {
			log.Error("send email", "subject", e.Subject, "err", err)
		}
	}()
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
	if a, err := state.CachedAccess(ctx, userID); err != nil || a != nil {
		return a, err
	}
	roles, err := users.Roles(ctx, userID)
	if err != nil {
		return nil, err
	}
	a := accessOf(roles)
	return a, state.CacheAccess(ctx, userID, a)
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
