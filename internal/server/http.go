package server

import (
	stdhttp "net/http"
	"strings"

	iamv1 "github.com/aapeli/suno2api-go/api/iam/v1"
	sunov1 "github.com/aapeli/suno2api-go/api/suno/v1"
	v1 "github.com/aapeli/suno2api-go/api/todo/v1"
	"github.com/aapeli/suno2api-go/internal/conf"
	"github.com/aapeli/suno2api-go/internal/server/webui"

	"github.com/go-kratos/kratos/v3/middleware/recovery"
	"github.com/go-kratos/kratos/v3/middleware/validate"
	"github.com/go-kratos/kratos/v3/transport/http"
	"go.einride.tech/aip/fieldbehavior"
	"google.golang.org/protobuf/proto"
)

// NewHTTPServer new an HTTP server. The JSON API lives under /api/; every
// other path serves the embedded web UI when the binary carries it.
func NewHTTPServer(c *conf.Server, svc *Services, metrics *Metrics) *http.Server {
	var opts = []http.ServerOption{
		http.Middleware(
			recovery.Recovery(),
			// Before sign-in, so 401s and rate limits are counted too.
			metrics.Middleware(),
			svc.Authenticator.Middleware(),
			validate.Validator(func(req any) error {
				if msg, ok := req.(proto.Message); ok {
					if err := fieldbehavior.ValidateRequiredFields(msg); err != nil {
						return err
					}
				}
				return nil
			}),
		),
		http.Filter(csrfGuard),
		http.RequestDecoder(decodeRequest),
		http.ResponseEncoder(encodeResponse),
		http.ErrorEncoder(encodeError),
		http.NotFoundHandler(notFound(webui.Handler())),
		http.MethodNotAllowedHandler(apiStatus(stdhttp.StatusMethodNotAllowed, "Method not allowed")),
	}
	if c.Http.Network != "" {
		opts = append(opts, http.Network(c.Http.Network))
	}
	if c.Http.Addr != "" {
		opts = append(opts, http.Address(c.Http.Addr))
	}
	if c.Http.Timeout != nil {
		opts = append(opts, http.Timeout(c.Http.Timeout.AsDuration()))
	}
	srv := http.NewServer(opts...)
	v1.RegisterTodoServiceHTTPServer(srv, svc.Todo)
	iamv1.RegisterAuthServiceHTTPServer(srv, svc.Auth)
	iamv1.RegisterAccountServiceHTTPServer(srv, svc.Account)
	iamv1.RegisterUserServiceHTTPServer(srv, svc.User)
	iamv1.RegisterRoleServiceHTTPServer(srv, svc.Role)
	iamv1.RegisterSettingServiceHTTPServer(srv, svc.Setting)
	sunov1.RegisterSunoAccountServiceHTTPServer(srv, svc.SunoAccount)
	sunov1.RegisterSunoGroupServiceHTTPServer(srv, svc.SunoGroup)
	sunov1.RegisterSunoProxyServiceHTTPServer(srv, svc.SunoProxy)
	sunov1.RegisterSunoAPIKeyServiceHTTPServer(srv, svc.SunoAPIKey)
	sunov1.RegisterSunoUsageServiceHTTPServer(srv, svc.SunoUsage)
	svc.OIDC.RegisterRoutes(srv)
	// Data plane (/v0/) runs as a plain handler outside /api/ protojson,
	// session-cookie auth and CSRF middleware.
	srv.HandlePrefix("/v0/", svc.SunoGateway)
	if c.GetHttp().GetEnableDocs() && svc.Docs != nil {
		srv.Handle("/swagger", svc.Docs)
		srv.HandlePrefix("/swagger/", svc.Docs)
	}
	// A plain handler: no middleware, so probes need no session.
	srv.Handle("/api/health", svc.Health)
	return srv
}

// notFound answers unknown /api/ and /v0/ paths in their respective error shapes
// and hands the rest to the SPA (or 404s when the binary has none).
func notFound(spa stdhttp.Handler) stdhttp.Handler {
	api := apiStatus(stdhttp.StatusNotFound, "Not found")
	return stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
		if r.URL.Path == "/v0" || strings.HasPrefix(r.URL.Path, "/v0/") {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(stdhttp.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"Not found","code":"not_found"}`))
			return
		}
		if spa == nil || r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/") {
			api.ServeHTTP(w, r)
			return
		}
		spa.ServeHTTP(w, r)
	})
}
