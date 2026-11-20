package service

import (
	"encoding/json"
	stdhttp "net/http"
	"strings"

	"github.com/aapeli/suno2api-go/internal/biz"
	webuiopen "github.com/aapeli/suno2api-go/webui"

	"github.com/go-kratos/kratos/v3/log"
)

const swaggerUIHTML = `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1" />
  <title>Suno2API — Swagger UI</title>
  <link rel="stylesheet" href="https://unpkg.com/swagger-ui-dist@5/swagger-ui.css" />
  <style>
    body { margin: 0; background: #fafafa; }
  </style>
</head>
<body>
  <div id="swagger-ui"></div>
  <script src="https://unpkg.com/swagger-ui-dist@5/swagger-ui-bundle.js"></script>
  <script src="https://unpkg.com/swagger-ui-dist@5/swagger-ui-standalone-preset.js"></script>
  <script>
    window.onload = function () {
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
  </script>
</body>
</html>`

// DocsService serves the Swagger UI and unified OpenAPI spec (generated from
// api/**/*.proto) at /swagger/* strictly for signed-in users.
type DocsService struct {
	auth    *biz.AuthUsecase
	cookies *Cookies
}

// NewDocsService creates a DocsService.
func NewDocsService(auth *biz.AuthUsecase, cookies *Cookies) *DocsService {
	return &DocsService{auth: auth, cookies: cookies}
}

func (s *DocsService) ServeHTTP(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	if r.Method != stdhttp.MethodGet && r.Method != stdhttp.MethodHead {
		w.WriteHeader(stdhttp.StatusMethodNotAllowed)
		return
	}

	var token string
	if ck, err := r.Cookie(s.cookies.sessionName); err == nil {
		token = ck.Value
	}
	principal, _, err := s.auth.Authenticate(r.Context(), token)
	if err != nil {
		log.Error("swagger authenticate failed", "err", err)
		writeDocsUnauthorized(w)
		return
	}
	if principal == nil {
		if isSwaggerPagePath(r.URL.Path) && strings.Contains(r.Header.Get("Accept"), "text/html") {
			stdhttp.Redirect(w, r, "/sign-in?redirect=/swagger", stdhttp.StatusFound)
			return
		}
		writeDocsUnauthorized(w)
		return
	}

	w.Header().Set("Cache-Control", "no-store")
	switch r.URL.Path {
	case "/swagger", "/swagger/", "/swagger/index.html":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(stdhttp.StatusOK)
		if r.Method == stdhttp.MethodGet {
			_, _ = w.Write([]byte(swaggerUIHTML))
		}
	case "/swagger/openapi.json":
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(stdhttp.StatusOK)
		if r.Method == stdhttp.MethodGet {
			_, _ = w.Write(webuiopen.AdminOpenAPI)
		}
	default:
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(stdhttp.StatusNotFound)
		_, _ = w.Write([]byte(`{"code":"not_found","message":"Not found"}`))
	}
}

func isSwaggerPagePath(p string) bool {
	return p == "/swagger" || p == "/swagger/" || p == "/swagger/index.html"
}

func writeDocsUnauthorized(w stdhttp.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(stdhttp.StatusUnauthorized)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"code":    "unauthorized",
		"message": "Not signed in",
	})
}
