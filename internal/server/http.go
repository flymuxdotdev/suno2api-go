package server

import (
	"context"
	"net"
	stdhttp "net/http"
	"net/netip"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	iamv1 "github.com/flymuxdotdev/suno2api-go/api/iam/v1"
	sunoapi "github.com/flymuxdotdev/suno2api-go/api/suno/sunoapi"
	sunov0 "github.com/flymuxdotdev/suno2api-go/api/suno/v0"
	sunov1 "github.com/flymuxdotdev/suno2api-go/api/suno/v1"
	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/conf"
	"github.com/flymuxdotdev/suno2api-go/internal/pkg/clientip"
	"github.com/flymuxdotdev/suno2api-go/internal/server/webui"

	"github.com/go-kratos/kratos/v3/middleware/recovery"
	"github.com/go-kratos/kratos/v3/middleware/selector"
	"github.com/go-kratos/kratos/v3/middleware/validate"
	"github.com/go-kratos/kratos/v3/transport/http"
	"go.einride.tech/aip/fieldbehavior"
	"google.golang.org/protobuf/proto"
)

const (
	sunoV0OperationPrefix     = "/suno.v0.SunoV0GatewayService/"
	sunoCompatOperationPrefix = "/suno.sunoapi.SunoAPICompatService/"

	httpReadHeaderTimeout = 10 * time.Second
	httpIdleTimeout       = 60 * time.Second
	// A request body must have arrived within these of the request's start:
	// without a deadline, a client sending a byte every few seconds holds a
	// connection and its goroutine for as long as it likes. A JSON body gets
	// 30s; only a POST /v0/files upload, up to 80 MiB, gets as long as the
	// gateway takes to store it.
	httpBodyReadTimeout       = 30 * time.Second
	httpFileUploadReadTimeout = biz.SunoFileUploadTimeout
	httpMaxHeaderBytes        = 64 << 10

	apiCSP   = "default-src 'none'; frame-ancestors 'none'"
	mediaCSP = apiCSP + "; sandbox"
	spaCSP   = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; " +
		"img-src 'self' data: https:; media-src 'self' https: blob:; " +
		"connect-src 'self' https:; font-src 'self' data:; " +
		"frame-ancestors 'none'; base-uri 'self'; form-action 'self'"
)

func isMediaRequestPath(r *stdhttp.Request) bool {
	if r.URL.Path == "/media" || strings.HasPrefix(r.URL.Path, "/media/") {
		return true
	}
	raw := rawHTTPPath(r)
	if raw == "/media" || strings.HasPrefix(raw, "/media/") {
		return true
	}
	lowerRaw := strings.ToLower(raw)
	if strings.HasPrefix(lowerRaw, "/media%2f") || strings.HasPrefix(lowerRaw, "/%6dedia") {
		return true
	}
	if decoded, err := url.PathUnescape(raw); err == nil {
		if decoded == "/media" || strings.HasPrefix(decoded, "/media/") {
			return true
		}
	}
	return false
}

func rawHTTPPath(r *stdhttp.Request) string {
	if r.RequestURI != "" && strings.HasPrefix(r.RequestURI, "/") {
		p := r.RequestURI
		if i := strings.IndexAny(p, "?#"); i >= 0 {
			p = p[:i]
		}
		return p
	}
	if r.URL.RawPath != "" {
		return r.URL.RawPath
	}
	return r.URL.Path
}

func isControlPlaneOperation(_ context.Context, operation string) bool {
	return !strings.HasPrefix(operation, sunoV0OperationPrefix) &&
		!strings.HasPrefix(operation, sunoCompatOperationPrefix)
}

func securityHeaders(cookieSecure bool) http.FilterFunc {
	return func(next stdhttp.Handler) stdhttp.Handler {
		return stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
			hdr := w.Header()
			hdr.Set("X-Content-Type-Options", "nosniff")
			hdr.Set("X-Frame-Options", "DENY")
			hdr.Set("Referrer-Policy", "no-referrer")
			switch {
			case isMediaRequestPath(r):
				hdr.Set("Content-Security-Policy", mediaCSP)
			case isDataPlanePath(r.URL.Path) || r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/"):
				hdr.Set("Content-Security-Policy", apiCSP)
			default:
				hdr.Set("Content-Security-Policy", spaCSP)
			}
			if cookieSecure {
				hdr.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
			}
			next.ServeHTTP(w, r)
		})
	}
}

// requestOriginFilter attaches a verified HTTP origin to synchronous request
// contexts so local filesystem presigning can emit absolute URLs when neither
// storage.PublicEndpoint nor an explicit AuthSettings.PublicBaseURL is set.
func requestOriginFilter(ips *clientip.Resolver, cookieSecure bool) http.FilterFunc {
	return func(next stdhttp.Handler) stdhttp.Handler {
		return stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
			if origin := extractTrustedRequestOrigin(r, ips, cookieSecure); origin != "" {
				r = r.WithContext(biz.WithRequestOrigin(r.Context(), origin))
			}
			next.ServeHTTP(w, r)
		})
	}
}

func extractTrustedRequestOrigin(r *stdhttp.Request, ips *clientip.Resolver, cookieSecure bool) string {
	if r == nil {
		return ""
	}
	if ips != nil && ips.IsTrustedPeer(r.RemoteAddr) {
		scheme := "http"
		if r.TLS != nil || cookieSecure {
			scheme = "https"
		}
		xfpVals := r.Header.Values("X-Forwarded-Proto")
		if len(xfpVals) > 1 {
			return ""
		}
		if len(xfpVals) == 1 {
			xfp := strings.TrimSpace(xfpVals[0])
			if strings.ContainsRune(xfp, ',') {
				return ""
			}
			switch strings.ToLower(xfp) {
			case "http", "https":
				scheme = strings.ToLower(xfp)
			default:
				return ""
			}
		}
		xfhVals := r.Header.Values("X-Forwarded-Host")
		if len(xfhVals) > 1 {
			return ""
		}
		rawHost := strings.TrimSpace(r.Host)
		if len(xfhVals) == 1 {
			rawHost = strings.TrimSpace(xfhVals[0])
		}
		// Never trust arbitrary external domains from forwarded/Host headers
		// when no explicit PublicEndpoint or PublicBaseURL is configured;
		// only loopback hosts may form an absolute origin from request headers.
		hostname, normHost, ok := parseTrustedHTTPHost(rawHost)
		if !ok || !isLoopbackHostname(hostname) {
			return ""
		}
		return scheme + "://" + normHost
	}
	if isLoopbackRemoteAddr(r.RemoteAddr) {
		hostname, normHost, ok := parseTrustedHTTPHost(strings.TrimSpace(r.Host))
		if !ok || !isLoopbackHostname(hostname) {
			return ""
		}
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		return scheme + "://" + normHost
	}
	return ""
}

func isLoopbackRemoteAddr(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(strings.TrimSpace(remoteAddr))
	if err != nil {
		host = strings.TrimSpace(remoteAddr)
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	return addr.Unmap().IsLoopback()
}

func isLoopbackHostname(hostname string) bool {
	if strings.EqualFold(hostname, "localhost") {
		return true
	}
	addr, err := netip.ParseAddr(hostname)
	if err != nil {
		return false
	}
	return addr.Unmap().IsLoopback()
}

func parseTrustedHTTPHost(raw string) (hostname, normHost string, ok bool) {
	if raw == "" || strings.ContainsAny(raw, " \t\r\n,/\\@?#") {
		return "", "", false
	}
	u, err := url.Parse("http://" + raw)
	if err != nil || u.Host != raw || u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", "", false
	}
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != p {
			return "", "", false
		}
	}
	h := u.Hostname()
	if h == "" {
		return "", "", false
	}
	if _, err := netip.ParseAddr(h); err == nil {
		return h, u.Host, true
	}
	if !isValidDNSName(h) {
		return "", "", false
	}
	return h, u.Host, true
}

func isValidDNSName(name string) bool {
	if len(name) == 0 || len(name) > 253 || strings.HasPrefix(name, ".") || strings.HasSuffix(name, ".") {
		return false
	}
	for _, label := range strings.Split(name, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-') {
				return false
			}
		}
	}
	return true
}

// mediaRawPathGuard intercepts non-canonical and percent-encoded /media/*
// paths before gorilla/mux can rewrite or 301-redirect them.
func mediaRawPathGuard(media stdhttp.Handler) http.FilterFunc {
	return func(next stdhttp.Handler) stdhttp.Handler {
		return stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
			if isMediaRequestPath(r) {
				raw := rawHTTPPath(r)
				lowerRaw := strings.ToLower(raw)
				cleaned := path.Clean(r.URL.Path)
				needsDirect := (raw != "/media" && !strings.HasPrefix(raw, "/media/")) ||
					cleaned != r.URL.Path ||
					!strings.HasPrefix(r.URL.Path, "/media/") ||
					strings.Contains(raw, "//") ||
					strings.Contains(raw, "..") ||
					strings.ContainsAny(raw, "\\\x00") ||
					strings.Contains(lowerRaw, "%2f") ||
					strings.Contains(lowerRaw, "%5c") ||
					strings.Contains(lowerRaw, "%2e") ||
					strings.Contains(lowerRaw, "%00")
				if needsDirect {
					if media != nil {
						media.ServeHTTP(w, r)
					} else {
						w.Header().Set("Cache-Control", "private, no-store")
						stdhttp.Error(w, "Not found", stdhttp.StatusNotFound)
					}
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}

// bodyReadDeadline gives the request a deadline for reading its body. The
// server's ReadTimeout would do it for every route alike; a file upload
// needs longer than JSON. net/http resets the deadline when it reads the
// connection's next request.
func bodyReadDeadline(next stdhttp.Handler) stdhttp.Handler {
	return stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
		limit := httpBodyReadTimeout
		if isFileUpload(r) {
			limit = httpFileUploadReadTimeout
		}
		_ = stdhttp.NewResponseController(w).SetReadDeadline(time.Now().Add(limit))
		next.ServeHTTP(w, r)
	})
}

// isFileUpload reports POST /v0/files, the one route whose body may be a
// large file.
func isFileUpload(r *stdhttp.Request) bool {
	return r.Method == stdhttp.MethodPost && r.URL.Path == "/v0/files"
}

func applyHTTPServerLimits(srv *http.Server) {
	srv.ReadHeaderTimeout = httpReadHeaderTimeout
	srv.IdleTimeout = httpIdleTimeout
	srv.MaxHeaderBytes = httpMaxHeaderBytes
}

// NewHTTPServer new an HTTP server. The control-plane JSON API lives under
// /api/, the Suno-compatible data-plane API lives under /v0/, and every other
// path serves the embedded web UI when the binary carries it.
func NewHTTPServer(c *conf.Server, svc *Services, metrics *Metrics) *http.Server {
	var v0Auth func(context.Context, string) (bool, error)
	if svc != nil && svc.Authenticator != nil {
		v0Auth = svc.Authenticator.AuthenticateV0Bearer
	}
	var ipResolver *clientip.Resolver
	if svc != nil && svc.ClientIP != nil {
		ipResolver = svc.ClientIP
	} else if c != nil && c.Http != nil {
		ipResolver, _ = clientip.New(c.Http.GetTrustedProxies())
	}
	cookieSecure := svc != nil && svc.Authenticator != nil && svc.Authenticator.CookieSecure()
	var mediaHandler stdhttp.Handler
	if svc != nil && svc.Media != nil {
		mediaHandler = svc.Media
	}
	var opts = []http.ServerOption{
		http.Middleware(
			recovery.Recovery(),
			// Before sign-in, so 401s and rate limits are counted too.
			metrics.Middleware(),
			selector.Server(svc.Authenticator.Middleware()).Match(isControlPlaneOperation).Build(),
			validate.Validator(func(req any) error {
				if msg, ok := req.(proto.Message); ok {
					if err := fieldbehavior.ValidateRequiredFields(msg); err != nil {
						return err
					}
				}
				return nil
			}),
		),
		http.Filter(
			bodyReadDeadline,
			securityHeaders(cookieSecure),
			requestOriginFilter(ipResolver, cookieSecure),
			csrfGuard,
			mediaRawPathGuard(mediaHandler),
		),
		http.RequestDecoder(requestDecoder(v0Auth)),
		http.ResponseEncoder(encodeResponse),
		http.ErrorEncoder(encodeError),
		http.NotFoundHandler(notFound(webui.Handler())),
		http.MethodNotAllowedHandler(methodNotAllowed()),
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
	applyHTTPServerLimits(srv)
	iamv1.RegisterAuthServiceHTTPServer(srv, svc.Auth)
	iamv1.RegisterAccountServiceHTTPServer(srv, svc.Account)
	iamv1.RegisterUserServiceHTTPServer(srv, svc.User)
	iamv1.RegisterRoleServiceHTTPServer(srv, svc.Role)
	iamv1.RegisterSettingServiceHTTPServer(srv, svc.Setting)
	if svc.System != nil {
		iamv1.RegisterSystemServiceHTTPServer(srv, svc.System)
	}
	sunov1.RegisterSunoAccountServiceHTTPServer(srv, svc.SunoAccount)
	sunov1.RegisterSunoGroupServiceHTTPServer(srv, svc.SunoGroup)
	sunov1.RegisterSunoProxyServiceHTTPServer(srv, svc.SunoProxy)
	sunov1.RegisterSunoAPIKeyServiceHTTPServer(srv, svc.SunoAPIKey)
	sunov1.RegisterSunoUsageServiceHTTPServer(srv, svc.SunoUsage)
	sunov0.RegisterSunoV0GatewayServiceHTTPServer(srv, svc.SunoGateway)
	if svc.SunoAPICompat != nil {
		sunoapi.RegisterSunoAPICompatServiceHTTPServer(srv, svc.SunoAPICompat)
	}
	if svc.Docs != nil {
		srv.Handle("/swagger", svc.Docs)
		srv.HandlePrefix("/swagger/", svc.Docs)
	}
	if svc.Media != nil {
		srv.Handle("/media", svc.Media)
		srv.HandlePrefix("/media/", svc.Media)
	}
	// A plain handler: no middleware, so probes need no session.
	srv.Handle("/api/health", svc.Health)
	return srv
}

// methodNotAllowed answers wrong-method requests in the /v0/, /suno/, or /api/ error shape.
func methodNotAllowed() stdhttp.Handler {
	api := apiStatus(stdhttp.StatusMethodNotAllowed, "Method not allowed")
	return stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
		if isV0Path(r.URL.Path) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(stdhttp.StatusMethodNotAllowed)
			_, _ = w.Write([]byte(`{"error":"Method not allowed","code":"method_not_allowed"}`))
			return
		}
		if isSunoCompatPath(r.URL.Path) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(stdhttp.StatusMethodNotAllowed)
			_, _ = w.Write([]byte(`{"code":"method_not_allowed","message":"Method not allowed","data":null}`))
			return
		}
		api.ServeHTTP(w, r)
	})
}

// notFound answers unknown /api/, /v0/, and /suno/ paths in their respective error shapes
// and hands the rest to the SPA (or 404s when the binary has none).
func notFound(spa stdhttp.Handler) stdhttp.Handler {
	api := apiStatus(stdhttp.StatusNotFound, "Not found")
	return stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
		if isV0Path(r.URL.Path) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(stdhttp.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"Not found","code":"not_found"}`))
			return
		}
		if isSunoCompatPath(r.URL.Path) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(stdhttp.StatusNotFound)
			_, _ = w.Write([]byte(`{"code":"not_found","message":"Not found","data":null}`))
			return
		}
		if r.URL.Path == "/media" || strings.HasPrefix(r.URL.Path, "/media/") {
			w.Header().Set("Cache-Control", "no-store")
			stdhttp.Error(w, "Not found", stdhttp.StatusNotFound)
			return
		}
		if spa == nil || r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/") {
			api.ServeHTTP(w, r)
			return
		}
		spa.ServeHTTP(w, r)
	})
}
