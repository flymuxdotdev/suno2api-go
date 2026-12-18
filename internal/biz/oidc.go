package biz

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strings"
	"time"

	v1 "github.com/flymuxdotdev/suno2api-go/api/iam/v1"
	"github.com/flymuxdotdev/suno2api-go/internal/conf"
	"github.com/flymuxdotdev/suno2api-go/internal/pkg/clientip"
	"github.com/flymuxdotdev/suno2api-go/internal/pkg/secure"

	kerrors "github.com/go-kratos/kratos/v3/errors"
	"github.com/go-kratos/kratos/v3/log"
	"github.com/google/uuid"
)

// Single sign-on through one OpenID Connect provider (authorization code
// flow with PKCE, state and nonce). The settings live in the "oidc"
// settings section; the client secret is stored sealed.

const (
	settingOIDC = "oidc"
	// How long a started sign-in waits for the provider's callback.
	oidcLoginTTL = 10 * time.Minute
	// OIDCCallbackPath is the SPA route where the provider sends the browser back.
	OIDCCallbackPath = "/auth/oidc/callback"
)

var limitOIDCStartIP = rateLimit{"oidc_start_ip", 30, 10 * time.Minute}

var (
	ErrPasswordLoginDisabled = kerrors.Forbidden(v1.ErrorReason_PASSWORD_LOGIN_DISABLED.String(), "Sign in with single sign-on")
	ErrOIDCDiscoveryFailed   = kerrors.BadRequest(v1.ErrorReason_OIDC_DISCOVERY_FAILED.String(), "The provider's discovery document could not be used")
	ErrOIDCIncomplete        = kerrors.BadRequest(v1.ErrorReason_OIDC_INCOMPLETE.String(), "Single sign-on needs an issuer, a client ID and a client secret")
	ErrSSODisabled           = kerrors.Forbidden(v1.ErrorReason_SSO_DISABLED.String(), "Single sign-on is disabled")
	ErrSSOStateInvalid       = kerrors.BadRequest(v1.ErrorReason_SSO_STATE_INVALID.String(), "The sign-in state is invalid or expired")
	ErrSSODenied             = kerrors.Forbidden(v1.ErrorReason_SSO_DENIED.String(), "Sign-in was cancelled at the provider")
	ErrSSOFailed             = kerrors.BadRequest(v1.ErrorReason_SSO_FAILED.String(), "Single sign-on failed")
	ErrSSOAutoLinkForbidden  = kerrors.Forbidden(v1.ErrorReason_SSO_FAILED.String(), "Privileged accounts cannot be linked automatically by email")
	ErrSSOUnverifiedAutoLink = kerrors.Forbidden(v1.ErrorReason_SSO_FAILED.String(), "Unverified local accounts cannot be linked automatically by email")
	ErrSSOEmailUnverified    = kerrors.Forbidden(v1.ErrorReason_SSO_EMAIL_UNVERIFIED.String(), "The provider did not verify your email address")
	ErrSSODomainDenied       = kerrors.Forbidden(v1.ErrorReason_SSO_DOMAIN_NOT_ALLOWED.String(), "Your email domain is not allowed to sign in")
	ErrSSONoAccount          = kerrors.Forbidden(v1.ErrorReason_SSO_NO_ACCOUNT.String(), "No account exists for this email address")
	ErrSSOAccountDisabled    = ErrAccountDisabled
	ErrSSORateLimited        = ErrRateLimited
)

// OIDCSettings is the stored provider configuration.
type OIDCSettings struct {
	Enabled            bool   `json:"enabled"`
	ButtonLabel        string `json:"button_label"`
	Issuer             string `json:"issuer"`
	ClientID           string `json:"client_id"`
	ClientSecretSealed string `json:"client_secret_sealed,omitempty"`
	// Extra scopes besides openid; empty means profile and email.
	Scopes                []string   `json:"scopes"`
	AutoCreateUsers       bool       `json:"auto_create_users"`
	DefaultRoleID         *uuid.UUID `json:"default_role_id,omitempty"`
	AllowedEmailDomains   []string   `json:"allowed_email_domains"`
	PasswordLoginDisabled bool       `json:"password_login_disabled"`
	AllowUnverifiedEmail  bool       `json:"allow_unverified_email"`
}

// Complete: everything a sign-in needs is set.
func (s *OIDCSettings) Complete() bool {
	return s.Issuer != "" && s.ClientID != "" && s.ClientSecretSealed != ""
}

// Active: the sign-in button works.
func (s *OIDCSettings) Active() bool { return s.Enabled && s.Complete() }

// PasswordOnlyForSuper: only super administrators may use a password.
func (s *OIDCSettings) PasswordOnlyForSuper() bool {
	return s.Active() && s.PasswordLoginDisabled
}

// RequestScopes is what the authorization request asks for.
func (s *OIDCSettings) RequestScopes() []string {
	extra := s.Scopes
	if len(extra) == 0 {
		extra = []string{"profile", "email"}
	}
	return append([]string{"openid"}, extra...)
}

func (s *OIDCSettings) domainAllowed(email string) bool {
	if len(s.AllowedEmailDomains) == 0 {
		return true
	}
	at := strings.LastIndexByte(email, '@')
	return at >= 0 && slices.Contains(s.AllowedEmailDomains, email[at+1:])
}

// OIDCSettingsInput is a save request: the settings plus a new client
// secret, empty to keep the stored one.
type OIDCSettingsInput struct {
	OIDCSettings
	ClientSecret string
}

// OIDCClient is what the provider adapter needs for one request.
type OIDCClient struct {
	Issuer       string
	ClientID     string
	ClientSecret string
	RedirectURL  string
	Scopes       []string
}

// OIDCDiscovery is the part of a discovery document the console shows.
type OIDCDiscovery struct {
	Issuer                string
	AuthorizationEndpoint string
	TokenEndpoint         string
	ScopesSupported       []string
}

// OIDCIdentity is a verified ID token's claims.
type OIDCIdentity struct {
	Subject       string
	Nonce         string
	Email         string
	EmailVerified bool
	Name          string
}

// OIDCProvider talks to the provider. Implementations verify the ID token
// (signature against the provider's keys, issuer, audience, expiry, and
// only asymmetric algorithms); the caller checks the nonce.
type OIDCProvider interface {
	Discover(ctx context.Context, issuer string) (*OIDCDiscovery, error)
	AuthCodeURL(ctx context.Context, c OIDCClient, state, nonce, verifier string) (string, error)
	Exchange(ctx context.Context, c OIDCClient, code, verifier string) (*OIDCIdentity, error)
}

// OIDCLogin is a started sign-in, kept in Redis under its state.
type OIDCLogin struct {
	Nonce    string `json:"nonce"`
	Verifier string `json:"verifier"`
	Redirect string `json:"redirect"`
	Issuer   string `json:"issuer"`
	ClientID string `json:"client_id"`
}

// UserIdentity links an account to a provider's subject.
type UserIdentity struct {
	Issuer  string
	Subject string
	Email   string
}

// NewSecretBox seals secrets kept in the settings table.
func NewSecretBox(c *conf.Auth) (*secure.Box, error) {
	box, err := secure.NewBox(c.GetSecretKey(), "suno2api:settings")
	if err != nil {
		return nil, fmt.Errorf("auth.secret_key (set SUNO2API_AUTH_SECRET_KEY): %w", err)
	}
	return box, nil
}

// NewMediaSigningKey derives an isolated domain-separated HMAC-SHA256 subkey
// for signing local filesystem /media/* download URLs.
func NewMediaSigningKey(c *conf.Auth) ([]byte, error) {
	key, err := secure.DeriveKey(c.GetSecretKey(), "suno2api:local-media-url:v1")
	if err != nil {
		return nil, fmt.Errorf("auth.secret_key (set SUNO2API_AUTH_SECRET_KEY): %w", err)
	}
	return key, nil
}

func loadOIDCSettings(ctx context.Context, repo SettingRepo) (OIDCSettings, error) {
	var s OIDCSettings
	if _, err := repo.Load(ctx, settingOIDC, &s); err != nil {
		return OIDCSettings{}, err
	}
	return s, nil
}

// OIDCRedirectURL is the callback registered at the provider.
func OIDCRedirectURL(publicBaseURL string) string {
	base := strings.TrimRight(strings.TrimSpace(publicBaseURL), "/")
	if base == "" {
		base = DefaultPublicBaseURL
	}
	return base + OIDCCallbackPath
}

// SignInOptions are the public flags the sign-in page needs.
type SignInOptions struct {
	SSOEnabled           bool
	SSOButtonLabel       string
	PasswordLoginEnabled bool
}

func (uc *AuthUsecase) SignInOptions(ctx context.Context) (SignInOptions, error) {
	s, err := loadOIDCSettings(ctx, uc.settings)
	if err != nil {
		return SignInOptions{}, err
	}
	label := s.ButtonLabel
	if label == "" {
		label = "SSO"
	}
	return SignInOptions{
		SSOEnabled:           s.Active(),
		SSOButtonLabel:       label,
		PasswordLoginEnabled: !s.PasswordOnlyForSuper(),
	}, nil
}

// StartOIDC begins a sign-in: it returns the provider URL to send the
// browser to and the state the caller binds to the browser (cookie).
func (uc *AuthUsecase) StartOIDC(ctx context.Context, redirect string, client Client) (authURL, state string, err error) {
	s, err := loadOIDCSettings(ctx, uc.settings)
	if err != nil {
		return "", "", err
	}
	if !s.Active() {
		return "", "", ErrSSODisabled
	}
	if ok, err := uc.state.Hit(ctx, limitOIDCStartIP.scope, clientip.RateLimitKey(client.IP), limitOIDCStartIP.limit, limitOIDCStartIP.window); err != nil {
		return "", "", err
	} else if !ok {
		return "", "", ErrSSORateLimited
	}
	c, err := uc.oidcClient(ctx, s)
	if err != nil {
		return "", "", err
	}
	login := &OIDCLogin{
		Nonce:    secure.NewToken(),
		Verifier: secure.NewToken() + secure.NewToken(), // 86 chars, within PKCE's 43-128
		Redirect: SafeRedirect(redirect),
		Issuer:   s.Issuer,
		ClientID: s.ClientID,
	}
	state = secure.NewToken()
	authURL, err = uc.oidc.AuthCodeURL(ctx, c, state, login.Nonce, login.Verifier)
	if err != nil {
		log.Warn("oidc: build authorization URL", "err", err)
		return "", "", ErrSSOFailed
	}
	if err := uc.state.SaveOIDCLogin(ctx, state, login, oidcLoginTTL); err != nil {
		return "", "", err
	}
	return authURL, state, nil
}

// OIDCCallback is what the provider sent back, plus the state cookie.
type OIDCCallback struct {
	State       string
	CookieState string
	Code        string
	// The provider's error parameter (the user declined, say).
	Error string
}

// FinishOIDC completes a sign-in and starts a session. redirect is where
// the browser goes next (set even on some errors).
func (uc *AuthUsecase) FinishOIDC(ctx context.Context, cb OIDCCallback, previousToken string, client Client) (token, redirect string, err error) {
	// The state must match the cookie of the browser that started, and is
	// single-use.
	if cb.State == "" || subtle.ConstantTimeCompare([]byte(cb.State), []byte(cb.CookieState)) != 1 {
		return "", "", ErrSSOStateInvalid
	}
	login, err := uc.state.TakeOIDCLogin(ctx, cb.State)
	if err != nil {
		return "", "", err
	}
	if login == nil {
		return "", "", ErrSSOStateInvalid
	}
	if cb.Error != "" {
		return "", login.Redirect, ErrSSODenied
	}
	if cb.Code == "" {
		return "", login.Redirect, ErrSSOFailed
	}
	s, err := loadOIDCSettings(ctx, uc.settings)
	if err != nil {
		return "", "", err
	}
	if !s.Active() {
		return "", login.Redirect, ErrSSODisabled
	}
	// Settings changed since the start: the token would be checked
	// against a provider the browser was not sent to.
	if s.Issuer != login.Issuer || s.ClientID != login.ClientID {
		return "", login.Redirect, ErrSSOStateInvalid
	}
	c, err := uc.oidcClient(ctx, s)
	if err != nil {
		return "", "", err
	}
	id, err := uc.oidc.Exchange(ctx, c, cb.Code, login.Verifier)
	if err != nil {
		log.Warn("oidc: code exchange or ID token check failed", "err", err)
		return "", login.Redirect, ErrSSOFailed
	}
	if subtle.ConstantTimeCompare([]byte(id.Nonce), []byte(login.Nonce)) != 1 {
		log.Warn("oidc: nonce mismatch")
		return "", login.Redirect, ErrSSOFailed
	}
	user, err := uc.oidcUser(ctx, &s, id)
	if err != nil {
		return "", login.Redirect, err
	}
	if !user.Active() {
		return "", login.Redirect, ErrSSOAccountDisabled
	}
	token, err = uc.startSession(ctx, user.ID, previousToken, client)
	if err != nil {
		return "", "", err
	}
	return token, login.Redirect, nil
}

// oidcUser finds the account for a verified identity: the linked one, or
// one with the same verified email (then linked), or a new one when the
// settings allow it.
//
// An email the provider did not verify is never used as an account's
// address: with AllowUnverifiedEmail the new account gets a placeholder
// address derived from the identity instead. So such a claim can neither
// link an existing account nor occupy somebody else's address.
func (uc *AuthUsecase) oidcUser(ctx context.Context, s *OIDCSettings, id *OIDCIdentity) (*User, error) {
	user, err := uc.users.GetByIdentity(ctx, s.Issuer, id.Subject)
	if err == nil {
		return user, nil
	}
	if !errors.Is(err, ErrUserNotFound) {
		return nil, err
	}

	claimed := normalizeEmail(id.Email)
	if claimed == "" || (!id.EmailVerified && !s.AllowUnverifiedEmail) {
		return nil, ErrSSOEmailUnverified
	}
	if !s.domainAllowed(claimed) {
		return nil, ErrSSODomainDenied
	}
	link := UserIdentity{Issuer: s.Issuer, Subject: id.Subject, Email: claimed}
	name := strings.TrimSpace(id.Name)

	email := claimed
	var emailVerifiedAt *time.Time
	if id.EmailVerified {
		now := time.Now()
		emailVerifiedAt = &now
		user, err = uc.users.GetByEmail(ctx, email)
		if err == nil {
			return uc.linkOIDCUser(ctx, user, link)
		}
		if !errors.Is(err, ErrUserNotFound) {
			return nil, err
		}
	} else {
		email = oidcPlaceholderEmail(s.Issuer, id.Subject)
		if name == "" {
			// The only hint an administrator has of who this is.
			name = claimed
		}
	}
	if !s.AutoCreateUsers {
		return nil, ErrSSONoAccount
	}

	roleID, err := uc.defaultSSORole(ctx, s)
	if err != nil {
		return nil, err
	}
	if r := []rune(name); len(r) > 64 {
		name = string(r[:64])
	}
	user, err = uc.users.CreateWithIdentity(ctx, &User{
		Email: email,
		// Nobody knows it; a password can be set through "forgot password".
		PasswordHash:    secure.HashPassword(secure.NewToken()),
		DisplayName:     name,
		Status:          UserActive,
		EmailVerifiedAt: emailVerifiedAt,
	}, []uuid.UUID{roleID}, link)
	if errors.Is(err, ErrEmailTaken) {
		// A concurrent first sign-in created it; it is linked now.
		return uc.users.GetByIdentity(ctx, s.Issuer, id.Subject)
	}
	return user, err
}

// linkOIDCUser links an existing account to an identity whose email the
// provider verified.
func (uc *AuthUsecase) linkOIDCUser(ctx context.Context, user *User, link UserIdentity) (*User, error) {
	// Never auto-link accounts that hold any permission, nor unverified
	// local accounts (which an attacker could have pre-registered).
	if isPrivilegedForSSOAutoLink(accessOf(user.Roles)) {
		return nil, ErrSSOAutoLinkForbidden
	}
	if !user.EmailVerified() {
		return nil, ErrSSOUnverifiedAutoLink
	}
	if err := uc.users.AddIdentity(ctx, user.ID, link); err != nil {
		return nil, err
	}
	// Revoke any pre-existing sessions and personal admin API keys on the
	// linked local account so credentials created prior to SSO linking
	// cannot persist across identity binding.
	if uc.state != nil {
		if err := uc.state.RevokeSessions(ctx, user.ID, ""); err != nil {
			return nil, err
		}
	}
	if uc.keys != nil {
		if err := uc.keys.DeleteAllByUser(ctx, user.ID); err != nil {
			return nil, err
		}
	}
	return user, nil
}

// OIDCPlaceholderEmailDomain ends the address of an account created from
// an identity whose email the provider did not verify. ".invalid" never
// resolves (RFC 2606), so nothing is ever delivered to it.
const OIDCPlaceholderEmailDomain = "@sso.invalid"

// oidcPlaceholderEmail is stable for an identity and unique to it.
func oidcPlaceholderEmail(issuer, subject string) string {
	sum := sha256.Sum256([]byte(issuer + "\x00" + subject))
	return "oidc-" + hex.EncodeToString(sum[:16]) + OIDCPlaceholderEmailDomain
}

func (uc *AuthUsecase) defaultSSORole(ctx context.Context, s *OIDCSettings) (uuid.UUID, error) {
	if s.DefaultRoleID != nil {
		r, err := uc.roles.Get(ctx, *s.DefaultRoleID)
		if err == nil && !r.IsSuper {
			return r.ID, nil
		}
		if err != nil && !errors.Is(err, ErrRoleNotFound) {
			return uuid.Nil, err
		}
		// Deleted (or somehow super) since it was chosen: fall back.
	}
	r, err := uc.roles.GetByCode(ctx, RoleUser)
	if err != nil {
		return uuid.Nil, err
	}
	return r.ID, nil
}

func (uc *AuthUsecase) oidcClient(ctx context.Context, s OIDCSettings) (OIDCClient, error) {
	secret, err := uc.box.Open(s.ClientSecretSealed)
	if err != nil {
		// Usually a changed auth.secret_key: the secret must be entered again.
		return OIDCClient{}, fmt.Errorf("oidc: open client secret: %w", err)
	}
	authSettings, err := loadAuthSettings(ctx, uc.settings)
	if err != nil {
		return OIDCClient{}, err
	}
	return OIDCClient{
		Issuer:       s.Issuer,
		ClientID:     s.ClientID,
		ClientSecret: secret,
		RedirectURL:  OIDCRedirectURL(authSettings.PublicBaseURL),
		Scopes:       s.RequestScopes(),
	}, nil
}

// SafeRedirect keeps a post-sign-in target on this site: an absolute path,
// not a scheme-relative or backslash trick. Anything else becomes "/".
func SafeRedirect(r string) string {
	if r == "" || r[0] != '/' || strings.HasPrefix(r, "//") || strings.ContainsAny(r, "\\\r\n\t") {
		return "/"
	}
	u, err := url.Parse(r)
	if err != nil || u.Scheme != "" || u.Host != "" {
		return "/"
	}
	return r
}

// Settings administration.

func (uc *SettingUsecase) OIDC(ctx context.Context) (OIDCSettings, error) {
	if _, err := Require(ctx, PermSettingRead); err != nil {
		return OIDCSettings{}, err
	}
	return loadOIDCSettings(ctx, uc.settings)
}

// OIDCRedirectURL is the callback to register at the provider.
func (uc *SettingUsecase) OIDCRedirectURL(ctx context.Context) string {
	s, err := loadAuthSettings(ctx, uc.settings)
	if err != nil {
		return OIDCRedirectURL(DefaultPublicBaseURL)
	}
	return OIDCRedirectURL(s.PublicBaseURL)
}

// SaveOIDC validates and stores the provider. Turning it on checks the
// discovery document first, so a typo cannot lock everyone out.
func (uc *SettingUsecase) SaveOIDC(ctx context.Context, in OIDCSettingsInput) (OIDCSettings, error) {
	p, err := Require(ctx, PermSettingUpdate)
	if err != nil {
		return OIDCSettings{}, err
	}
	current, err := loadOIDCSettings(ctx, uc.settings)
	if err != nil {
		return OIDCSettings{}, err
	}
	s := in.OIDCSettings
	s.ButtonLabel = strings.TrimSpace(s.ButtonLabel)
	s.Issuer = strings.TrimSpace(s.Issuer)
	s.ClientID = strings.TrimSpace(s.ClientID)
	if s.Issuer != "" {
		if err := validIssuer(s.Issuer); err != nil {
			return OIDCSettings{}, err
		}
	}
	s.Scopes = normalizeList(s.Scopes, func(v string) string {
		if v == "openid" {
			return ""
		}
		return v
	})
	s.AllowedEmailDomains = normalizeList(s.AllowedEmailDomains, func(v string) string {
		return strings.TrimPrefix(strings.ToLower(v), "@")
	})
	if sensitiveOIDCChanged(current, s, in.ClientSecret) && !p.Access.IsSuper {
		return OIDCSettings{}, ErrForbidden
	}
	s.ClientSecretSealed = current.ClientSecretSealed
	if in.ClientSecret != "" {
		s.ClientSecretSealed = uc.box.Seal(in.ClientSecret)
	}
	if s.DefaultRoleID != nil {
		r, err := uc.roles.Get(ctx, *s.DefaultRoleID)
		if errors.Is(err, ErrRoleNotFound) {
			return OIDCSettings{}, ErrUnknownRole
		}
		if err != nil {
			return OIDCSettings{}, err
		}
		if r.IsSuper {
			return OIDCSettings{}, Invalid("defaultRoleId: the super administrator role cannot be given automatically")
		}
		// Choosing the default role hands its permissions out.
		if err := p.Access.EnsureCanGrant(r.Permissions); err != nil {
			return OIDCSettings{}, err
		}
	}
	if s.PasswordLoginDisabled && !s.Enabled {
		return OIDCSettings{}, Invalid("passwordLoginDisabled: turn on single sign-on first")
	}
	if s.AllowUnverifiedEmail && !s.AutoCreateUsers {
		return OIDCSettings{}, Invalid("allowUnverifiedEmail: turn on auto-create users first")
	}
	if s.Enabled {
		if !s.Complete() {
			return OIDCSettings{}, ErrOIDCIncomplete
		}
		if _, err := uc.discover(ctx, s.Issuer); err != nil {
			return OIDCSettings{}, err
		}
	}
	return s, uc.settings.Save(ctx, settingOIDC, s)
}

func sensitiveOIDCChanged(cur, next OIDCSettings, newSecret string) bool {
	if next.Enabled != cur.Enabled ||
		next.Issuer != cur.Issuer ||
		next.ClientID != cur.ClientID ||
		newSecret != "" ||
		next.AutoCreateUsers != cur.AutoCreateUsers ||
		!equalUUIDPtr(next.DefaultRoleID, cur.DefaultRoleID) ||
		!slices.Equal(next.AllowedEmailDomains, cur.AllowedEmailDomains) ||
		next.PasswordLoginDisabled != cur.PasswordLoginDisabled ||
		next.AllowUnverifiedEmail != cur.AllowUnverifiedEmail ||
		!slices.Equal(next.Scopes, cur.Scopes) {
		return true
	}
	return false
}

func equalUUIDPtr(a, b *uuid.UUID) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// TestOIDC fetches the discovery document for an issuer.
func (uc *SettingUsecase) TestOIDC(ctx context.Context, issuer string) (*OIDCDiscovery, error) {
	p, err := Require(ctx, PermSettingUpdate)
	if err != nil {
		return nil, err
	}
	if !p.Access.IsSuper {
		return nil, ErrForbidden
	}
	issuer = strings.TrimSpace(issuer)
	if err := validIssuer(issuer); err != nil {
		return nil, err
	}
	return uc.discover(ctx, issuer)
}

func (uc *SettingUsecase) discover(ctx context.Context, issuer string) (*OIDCDiscovery, error) {
	d, err := uc.oidc.Discover(ctx, issuer)
	if err != nil {
		log.Warn("oidc: discovery failed", "issuer", issuer, "err", err)
		return nil, ErrOIDCDiscoveryFailed.WithMetadata(map[string]string{"detail": categorizeOIDCDiscoveryError(err)})
	}
	return d, nil
}

func categorizeOIDCDiscoveryError(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "discovery request timed out"
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		if netErr.Timeout() {
			return "discovery request timed out"
		}
		return "failed to connect to identity provider"
	}
	return "failed to fetch or validate discovery document"
}

// validIssuer: an https URL, or http on a loopback host for local testing.
func validIssuer(issuer string) error {
	u, err := url.Parse(issuer)
	if err != nil || u.Host == "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return Invalid("issuer: must be an absolute URL without query or fragment")
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		host := u.Hostname()
		if host == "localhost" || strings.HasSuffix(host, ".localhost") {
			return nil
		}
		if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
			return nil
		}
	}
	return Invalid("issuer: must use https (http only for localhost)")
}

// normalizeList trims, maps, drops empties and duplicates, keeping order.
func normalizeList(in []string, f func(string) string) []string {
	out := make([]string, 0, len(in))
	for _, v := range in {
		v = f(strings.TrimSpace(v))
		if v != "" && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

func isPrivilegedForSSOAutoLink(a *Access) bool {
	if a == nil {
		return false
	}
	return a.IsSuper || len(a.Permissions) > 0
}
