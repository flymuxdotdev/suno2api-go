package service

import (
	"encoding/json"
	stdhttp "net/http"
	"strings"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	webuiopen "github.com/flymuxdotdev/suno2api-go/webui"

	"github.com/go-kratos/kratos/v3/log"
)

const (
	swaggerDistVersion = "5.18.2"
	swaggerCSP         = "default-src 'none'; " +
		"script-src 'self' https://unpkg.com/swagger-ui-dist@" + swaggerDistVersion + "/swagger-ui-bundle.js https://unpkg.com/swagger-ui-dist@" + swaggerDistVersion + "/swagger-ui-standalone-preset.js; " +
		"style-src 'self' 'unsafe-inline' https://unpkg.com/swagger-ui-dist@" + swaggerDistVersion + "/swagger-ui.css; " +
		"img-src 'self' data: https://validator.swagger.io; " +
		"connect-src 'self'; " +
		"font-src 'self' data:; " +
		"frame-ancestors 'none'; " +
		"base-uri 'none'; " +
		"form-action 'none'"
)

// swaggerUIHTML loads swagger-ui-dist from unpkg pinned by version and by
// Subresource Integrity (hashes of swagger-ui-dist 5.18.2 as published on
// npm): a CDN or package that served other bytes would run script on the
// console's origin. A new swaggerDistVersion needs new hashes.
const swaggerUIHTML = `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1" />
  <title>Suno2API — Swagger UI</title>
  <link rel="stylesheet" href="https://unpkg.com/swagger-ui-dist@` + swaggerDistVersion + `/swagger-ui.css" integrity="sha384-rcbEi6xgdPk0iWkAQzT2F3FeBJXdG+ydrawGlfHAFIZG7wU6aKbQaRewysYpmrlW" crossorigin="anonymous" referrerpolicy="no-referrer" />
  <style>
    body { margin: 0; background: #fafafa; }
  </style>
</head>
<body>
  <div id="swagger-ui"></div>
  <script src="https://unpkg.com/swagger-ui-dist@` + swaggerDistVersion + `/swagger-ui-bundle.js" integrity="sha384-NXtFPpN61oWCuN4D42K6Zd5Rt2+uxeIT36R7kpXBuY9tLnZorzrJ4ykpqwJfgjpZ" crossorigin="anonymous" referrerpolicy="no-referrer"></script>
  <script src="https://unpkg.com/swagger-ui-dist@` + swaggerDistVersion + `/swagger-ui-standalone-preset.js" integrity="sha384-qr68CD0cvHa88PmVu7e1a58Ego4qvKtcvcLdS2a8Mo5zILI01gyIV9jVwJk7X2NU" crossorigin="anonymous" referrerpolicy="no-referrer"></script>
  <script src="/swagger/init.js"></script>
</body>
</html>`

const swaggerInitJS = `window.onload = function () {
  SwaggerUIBundle({
    url: "/swagger/openapi.json",
    dom_id: "#swagger-ui",
    deepLinking: true,
    presets: [SwaggerUIBundle.presets.apis, SwaggerUIStandalonePreset],
    layout: "StandaloneLayout",
    requestInterceptor: function (req) {
      // Control-plane unsafe requests require the CSRF header.
      if (req.url && req.url.indexOf("/api/") !== -1 && req.method && !["GET","HEAD","OPTIONS"].includes(req.method.toUpperCase())) {
        req.headers["X-Requested-With"] = "swagger-ui";
      }
      return req;
    }
  });
};
`

// DocsService serves the Swagger UI and unified OpenAPI spec (generated from
// api/**/*.proto) at /swagger/* strictly for signed-in admins with setting:read.
type DocsService struct {
	auth    *biz.AuthUsecase
	cookies *Cookies
}

// NewDocsService creates a DocsService.
func NewDocsService(auth *biz.AuthUsecase, cookies *Cookies) *DocsService {
	return &DocsService{auth: auth, cookies: cookies}
}

func (s *DocsService) ServeHTTP(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	if !s.auth.DocsEnabled(r.Context()) {
		writeDocsError(w, stdhttp.StatusNotFound, "not_found", "Not found")
		return
	}
	if r.Method != stdhttp.MethodGet && r.Method != stdhttp.MethodHead {
		w.WriteHeader(stdhttp.StatusMethodNotAllowed)
		return
	}

	var token string
	if s.cookies != nil {
		if ck, err := r.Cookie(s.cookies.sessionName); err == nil {
			token = ck.Value
		}
	}
	principal, revoke, err := s.auth.Authenticate(r.Context(), token)
	if revoke && s.cookies != nil {
		stdhttp.SetCookie(w, s.cookies.cookie(s.cookies.sessionName, "", "/", -1))
	}
	if err != nil {
		log.Error("swagger authenticate failed", "err", err)
		writeDocsError(w, stdhttp.StatusUnauthorized, "unauthorized", "Not signed in")
		return
	}
	if principal == nil {
		if isSwaggerPagePath(r.URL.Path) && strings.Contains(r.Header.Get("Accept"), "text/html") {
			stdhttp.Redirect(w, r, "/sign-in?redirect=/swagger", stdhttp.StatusFound)
			return
		}
		writeDocsError(w, stdhttp.StatusUnauthorized, "unauthorized", "Not signed in")
		return
	}
	if principal.Session != nil && principal.Session.Renewed && s.cookies != nil && token != "" {
		stdhttp.SetCookie(w, s.cookies.cookie(s.cookies.sessionName, token, "/", s.auth.SessionTTL(r.Context())))
	}
	if principal.Access == nil || !principal.Access.Has(biz.PermSettingRead) {
		writeDocsError(w, stdhttp.StatusForbidden, "forbidden", "Missing permission")
		return
	}

	switch r.URL.Path {
	case "/swagger", "/swagger/", "/swagger/index.html":
		w.Header().Set("Content-Security-Policy", swaggerCSP)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(stdhttp.StatusOK)
		if r.Method == stdhttp.MethodGet {
			_, _ = w.Write([]byte(swaggerUIHTML))
		}
	case "/swagger/init.js":
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		w.WriteHeader(stdhttp.StatusOK)
		if r.Method == stdhttp.MethodGet {
			_, _ = w.Write([]byte(swaggerInitJS))
		}
	case "/swagger/openapi.json":
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(stdhttp.StatusOK)
		if r.Method == stdhttp.MethodGet {
			_, _ = w.Write(webuiopen.AdminOpenAPI)
		}
	default:
		writeDocsError(w, stdhttp.StatusNotFound, "not_found", "Not found")
	}
}

func isSwaggerPagePath(p string) bool {
	return p == "/swagger" || p == "/swagger/" || p == "/swagger/index.html"
}

func writeDocsError(w stdhttp.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"code":    code,
		"message": message,
	})
}
