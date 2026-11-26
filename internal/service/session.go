package service

import (
	"context"
	stdhttp "net/http"
	"net/mail"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/aapeli/suno2api-go/internal/biz"
	"github.com/aapeli/suno2api-go/internal/conf"
	"github.com/aapeli/suno2api-go/internal/pkg/clientip"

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
	sessionTTL  time.Duration
	secure      bool
}

func NewCookies(c *conf.Auth, opts biz.AuthOptions) *Cookies {
	ck := &Cookies{
		sessionName: c.GetSessionCookieName(),
		sessionTTL:  opts.SessionTTL,
		secure:      c.GetCookieSecure(),
	}
	if ck.sessionName == "" {
		ck.sessionName = "suno2api_session"
	}
	return ck
}

func (c *Cookies) setSession(ctx context.Context, token string) {
	setCookie(ctx, c.cookie(c.sessionName, token, "/", c.sessionTTL))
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

func readAdminBearer(ctx context.Context) string {
	req, ok := khttp.RequestFromServerContext(ctx)
	if !ok {
		return ""
	}
	tok := extractBearerToken(req.Header.Get("Authorization"))
	if strings.HasPrefix(tok, biz.AdminAPIKeyPrefix) {
		return tok
	}
	return ""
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
	return biz.Client{IP: ips.IP(req), UserAgent: req.UserAgent()}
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

// Authenticator resolves the session cookie on every request. Every
// operation outside publicOperations needs a valid session (401 otherwise).
type Authenticator struct {
	auth    *biz.AuthUsecase
	cookies *Cookies
}

func NewAuthenticator(auth *biz.AuthUsecase, cookies *Cookies) *Authenticator {
	return &Authenticator{auth: auth, cookies: cookies}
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
			if bearer := readAdminBearer(ctx); bearer != "" {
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
					a.cookies.setSession(ctx, a.cookies.session(ctx))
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
