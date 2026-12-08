package service

import (
	"context"
	stdhttp "net/http"
	"net/mail"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/conf"
	"github.com/flymuxdotdev/suno2api-go/internal/pkg/clientip"

	"github.com/go-kratos/kratos/v3/log"
	"github.com/go-kratos/kratos/v3/middleware"
	"github.com/go-kratos/kratos/v3/transport"
	khttp "github.com/go-kratos/kratos/v3/transport/http"
	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// The single sign-on state cookie only travels to the OIDC routes.
const (
	oidcStateCookie = "suno2api_oidc_state"
	oidcCookiePath  = "/api/auth/oidc"
)

// Cookies sets and reads the session cookie and the single sign-on state
// cookie. They are HttpOnly and SameSite=Lax, Secure when configured; the session cookie's
// value is an opaque token whose hash is the Redis key.
type Cookies struct {
	sessionName string
	secure      bool
}

func NewCookies(c *conf.Auth) *Cookies {
	ck := &Cookies{
		sessionName: c.GetSessionCookieName(),
		secure:      c.GetCookieSecure(),
	}
	if ck.sessionName == "" {
		ck.sessionName = "suno2api_session"
	}
	return ck
}

func (c *Cookies) setSession(ctx context.Context, token string, ttl time.Duration) {
	if ttl <= 0 {
		ttl = biz.DefaultAuthSettings.SessionTTL()
	}
	setCookie(ctx, c.cookie(c.sessionName, token, "/", ttl))
}

func (c *Cookies) clearSession(ctx context.Context) {
	setCookie(ctx, c.cookie(c.sessionName, "", "/", -1))
}

func (c *Cookies) session(ctx context.Context) string { return readCookie(ctx, c.sessionName) }

// The state cookie binds a single sign-on to the browser that started it.
// SameSite=Lax still sends it on the provider's top-level redirect back.
func (c *Cookies) setOIDCState(ctx context.Context, state string, ttl time.Duration) {
	setCookie(ctx, c.cookie(oidcStateCookie, state, oidcCookiePath, ttl))
}

func (c *Cookies) clearOIDCState(ctx context.Context) {
	setCookie(ctx, c.cookie(oidcStateCookie, "", oidcCookiePath, -1))
}

func (c *Cookies) oidcState(ctx context.Context) string { return readCookie(ctx, oidcStateCookie) }

func (c *Cookies) cookie(name, value, path string, ttl time.Duration) *stdhttp.Cookie {
	ck := &stdhttp.Cookie{
		Name:     name,
		Value:    value,
		Path:     path,
		HttpOnly: true,
		Secure:   c.secure,
		SameSite: stdhttp.SameSiteLaxMode,
	}
	if ttl < 0 {
		ck.MaxAge = -1
	} else {
		ck.MaxAge = int(ttl / time.Second)
	}
	return ck
}

func setCookie(ctx context.Context, ck *stdhttp.Cookie) {
	if tr, ok := transport.FromServerContext(ctx); ok {
		tr.ReplyHeader().Add("Set-Cookie", ck.String())
	}
}

func readCookie(ctx context.Context, name string) string {
	req, ok := khttp.RequestFromServerContext(ctx)
	if !ok {
		return ""
	}
	ck, err := req.Cookie(name)
	if err != nil {
		return ""
	}
	return ck.Value
}

func rawAuthHeader(ctx context.Context) string {
	req, ok := khttp.RequestFromServerContext(ctx)
	if !ok {
		return ""
	}
	return strings.TrimSpace(req.Header.Get("Authorization"))
}

// NewClientIP builds the resolver for the client's address from
// server.http.trusted_proxies.
func NewClientIP(c *conf.Server) (*clientip.Resolver, error) {
	return clientip.New(c.GetHttp().GetTrustedProxies())
}

// clientOf is where the request came from, by the resolver's rules.
func clientOf(ctx context.Context, ips *clientip.Resolver) biz.Client {
	req, ok := khttp.RequestFromServerContext(ctx)
	if !ok {
		return biz.Client{}
	}
	var ip string
	if ips != nil {
		ip = ips.IP(req)
	}
	return biz.Client{IP: ip, UserAgent: req.UserAgent()}
}

// Operations reachable without a session.
var publicOperations = map[string]bool{
	"/iam.v1.AuthService/GetAuthConfig":      true,
	"/iam.v1.AuthService/Login":              true,
	"/iam.v1.AuthService/Register":           true,
	"/iam.v1.AuthService/VerifyEmail":        true,
	"/iam.v1.AuthService/ResendVerification": true,
	"/iam.v1.AuthService/ForgotPassword":     true,
	"/iam.v1.AuthService/ResetPassword":      true,
	"/iam.v1.AuthService/StartOidc":          true,
	"/iam.v1.AuthService/FinishOidc":         true,
}

// Authenticator resolves the session cookie or personal admin Bearer key on
// every control-plane request, and validates /v0/ Bearer keys before decoding
// large data-plane request bodies.
type Authenticator struct {
	auth    *biz.AuthUsecase
	cookies *Cookies
	v0Keys  *biz.SunoAPIKeyUsecase
}

func NewAuthenticator(auth *biz.AuthUsecase, cookies *Cookies) *Authenticator {
	return &Authenticator{auth: auth, cookies: cookies}
}

// WithV0Keys attaches the /v0/ client API key validator for pre-decode auth checks.
func (a *Authenticator) WithV0Keys(keys *biz.SunoAPIKeyUsecase) *Authenticator {
	a.v0Keys = keys
	return a
}

// CookieSecure reports whether auth.cookie_secure is enabled (HTTPS deployment).
func (a *Authenticator) CookieSecure() bool {
	return a != nil && a.cookies != nil && a.cookies.secure
}

// AuthenticateV0Bearer checks the Authorization header for a /v0/ request
// before large JSON or multipart bodies are buffered.
func (a *Authenticator) AuthenticateV0Bearer(ctx context.Context, authHeader string) (bool, error) {
	tok := extractBearerToken(authHeader)
	if tok == "" {
		return false, nil
	}
	if a == nil || a.v0Keys == nil {
		return true, nil
	}
	k, err := a.v0Keys.AuthenticateKey(ctx, tok)
	if err != nil {
		return false, err
	}
	return k != nil, nil
}

// Middleware is the HTTP server middleware.
func (a *Authenticator) Middleware() middleware.Middleware {
	return func(next middleware.Handler) middleware.Handler {
		return func(ctx context.Context, req any) (any, error) {
			tr, ok := transport.FromServerContext(ctx)
			if !ok {
				return nil, biz.ErrUnauthorized
			}
			op := tr.Operation()
			// If any Authorization header is present on /api/, authenticate
			// strictly via sk-admin- Bearer and never fall back to the session cookie.
			if authHdr := rawAuthHeader(ctx); authHdr != "" {
				bearer := extractBearerToken(authHdr)
				if !strings.HasPrefix(bearer, biz.AdminAPIKeyPrefix) {
					return nil, biz.ErrUnauthorized
				}
				principal, err := a.auth.AuthenticateAdminAPIKey(ctx, bearer)
				if err != nil {
					log.Error("authenticate admin api key", "err", err)
					return nil, err
				}
				if principal == nil {
					return nil, biz.ErrUnauthorized
				}
				ctx = biz.WithPrincipal(ctx, principal)
				return next(ctx, req)
			}
			principal, revoke, err := a.auth.Authenticate(ctx, a.cookies.session(ctx))
			if err != nil {
				log.Error("authenticate", "err", err)
				return nil, err
			}
			if revoke {
				a.cookies.clearSession(ctx)
			}
			if principal != nil {
				if principal.Session.Renewed {
					a.cookies.setSession(ctx, a.cookies.session(ctx), a.auth.SessionTTL(ctx))
				}
				ctx = biz.WithPrincipal(ctx, principal)
			} else if !publicOperations[op] {
				return nil, biz.ErrUnauthorized
			}
			return next(ctx, req)
		}
	}
}

// Input validation at the service boundary.

const (
	minPassword     = 8
	maxPassword     = 128
	maxDisplayName  = 64
	maxRoleName     = 64
	maxRoleDesc     = 500
	defaultPageSize = 20
	maxPageSize     = 100
)

var roleCodePattern = regexp.MustCompile(`^[a-z][a-z0-9_]{1,63}$`)

func validEmail(email string) (string, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email || len(email) > 254 {
		return "", biz.Invalid("email: not a valid email address")
	}
	// Reserved for accounts single sign-on creates without a verified email.
	if strings.HasSuffix(email, biz.OIDCPlaceholderEmailDomain) {
		return "", biz.Invalid("email: not a valid email address")
	}
	return email, nil
}

// validNewPassword checks a password being set.
func validNewPassword(field, pw string) error {
	n := utf8.RuneCountInString(pw)
	if n < minPassword || n > maxPassword {
		return biz.Invalid(field + ": must be 8 to 128 characters")
	}
	return nil
}

// validPasswordInput checks a password being entered: whatever was stored,
// capped to bound hashing cost.
func validPasswordInput(field, pw string) error {
	if pw == "" || utf8.RuneCountInString(pw) > maxPassword {
		return biz.Invalid(field + ": required, at most 128 characters")
	}
	return nil
}

func validDisplayName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if utf8.RuneCountInString(name) > maxDisplayName {
		return "", biz.Invalid("displayName: at most 64 characters")
	}
	return name, nil
}

func validStatus(status string) error {
	if status != biz.UserActive && status != biz.UserDisabled {
		return biz.Invalid(`status: must be "active" or "disabled"`)
	}
	return nil
}

func parseID(field, id string) (uuid.UUID, error) {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return uuid.Nil, biz.Invalid(field + ": not a valid id")
	}
	return parsed, nil
}

func parseIDs(field string, ids []string) ([]uuid.UUID, error) {
	out := make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		parsed, err := parseID(field, id)
		if err != nil {
			return nil, err
		}
		out = append(out, parsed)
	}
	return out, nil
}

func timestampOrNil(t *time.Time) *timestamppb.Timestamp {
	if t == nil {
		return nil
	}
	return timestamppb.New(*t)
}
