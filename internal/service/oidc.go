package service

import (
	"context"
	"errors"
	stdhttp "net/http"
	"net/url"
	"time"

	"github.com/aapeli/suno2api-go/internal/biz"
	"github.com/aapeli/suno2api-go/internal/pkg/clientip"

	"github.com/go-kratos/kratos/v3/log"
	khttp "github.com/go-kratos/kratos/v3/transport/http"
)

// Single sign-on runs as browser redirects, not JSON calls, so its two
// routes are plain handlers that still go through the server middleware
// (metrics, session lookup) under these operation names.
const (
	opOIDCStart    = "/iam.v1.AuthService/StartOidc"
	opOIDCCallback = "/iam.v1.AuthService/OidcCallback"

	oidcStartPath = "/api/auth/oidc/start"
	signInPath    = "/sign-in"
	// A little longer than the server-side state lives.
	oidcStateCookieTTL = 15 * time.Minute
)

type OIDCService struct {
	uc      *biz.AuthUsecase
	cookies *Cookies
	ips     *clientip.Resolver
}

func NewOIDCService(uc *biz.AuthUsecase, cookies *Cookies, ips *clientip.Resolver) *OIDCService {
	return &OIDCService{uc: uc, cookies: cookies, ips: ips}
}

// RegisterRoutes adds GET /api/auth/oidc/start and the callback.
func (s *OIDCService) RegisterRoutes(srv *khttp.Server) {
	r := srv.Route("/")
	r.GET(oidcStartPath, s.start)
	r.GET(biz.OIDCCallbackPath, s.callback)
}

// start sends the browser to the provider. ?redirect= is where to land
// after signing in (a path on this site).
func (s *OIDCService) start(hc khttp.Context) error {
	khttp.SetOperation(hc, opOIDCStart)
	redirect := hc.Query().Get("redirect")
	h := hc.Middleware(func(ctx context.Context, _ any) (any, error) {
		authURL, state, err := s.uc.StartOIDC(ctx, redirect, clientOf(ctx, s.ips))
		if err != nil {
			return nil, err
		}
		s.cookies.setOIDCState(ctx, state, oidcStateCookieTTL)
		return authURL, nil
	})
	out, err := h(hc, nil)
	if err != nil {
		return s.fail(hc, err, redirect)
	}
	stdhttp.Redirect(hc.Response(), hc.Request(), out.(string), stdhttp.StatusFound)
	return nil
}

func (s *OIDCService) callback(hc khttp.Context) error {
	khttp.SetOperation(hc, opOIDCCallback)
	q := hc.Query()
	var redirect string
	h := hc.Middleware(func(ctx context.Context, _ any) (any, error) {
		// The state cookie is spent whatever happens next.
		s.cookies.clearOIDCState(ctx)
		token, to, err := s.uc.FinishOIDC(ctx, biz.OIDCCallback{
			State:       q.Get("state"),
			CookieState: s.cookies.oidcState(ctx),
			Code:        q.Get("code"),
			Error:       q.Get("error"),
		}, s.cookies.session(ctx), clientOf(ctx, s.ips))
		redirect = to
		if err != nil {
			return nil, err
		}
		s.cookies.setSession(ctx, token)
		return to, nil
	})
	out, err := h(hc, nil)
	if err != nil {
		return s.fail(hc, err, redirect)
	}
	stdhttp.Redirect(hc.Response(), hc.Request(), out.(string), stdhttp.StatusFound)
	return nil
}

// fail sends the browser back to the sign-in page with an error code, never
// the provider's or the server's own text.
func (s *OIDCService) fail(hc khttp.Context, err error, redirect string) error {
	code := "sso_failed"
	var se *biz.SSOError
	if errors.As(err, &se) {
		code = se.Code
	} else {
		log.Error("single sign-on", "err", err)
	}
	q := url.Values{"sso_error": {code}}
	if r := biz.SafeRedirect(redirect); r != "/" {
		q.Set("redirect", r)
	}
	stdhttp.Redirect(hc.Response(), hc.Request(), signInPath+"?"+q.Encode(), stdhttp.StatusFound)
	return nil
}
