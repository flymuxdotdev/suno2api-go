package service

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aapeli/suno2api-go/internal/biz"
	"github.com/aapeli/suno2api-go/internal/conf"
	"github.com/aapeli/suno2api-go/internal/pkg/secure"

	"github.com/google/uuid"
)

func TestDocsServiceAuthPermissionsAndHeaders(t *testing.T) {
	adminID := uuid.New()
	plainID := uuid.New()

	cookies := NewCookies(&conf.Auth{CookieSecure: true}, biz.AuthOptions{SessionTTL: time.Hour})

	newDocs := func(user *biz.User, tok string, renewed bool) *DocsService {
		state := &svcStubAuthState{sessions: map[string]*biz.Session{}}
		if user != nil && tok != "" {
			state.sessions[tok] = &biz.Session{TokenHash: secure.HashToken(tok), UserID: user.ID, Renewed: renewed}
		}
		authUC := biz.NewAuthUsecase(&svcStubUserRepo{user: user}, nil, nil, state, nil, nil, nil, nil, biz.AuthOptions{SessionTTL: time.Hour})
		return NewDocsService(authUC, cookies)
	}

	// 1. Revoked/unknown session clears cookie and returns 401.
	docs := newDocs(nil, "", false)
	req := httptest.NewRequest(http.MethodGet, "/swagger/openapi.json", nil)
	req.AddCookie(&http.Cookie{Name: cookies.sessionName, Value: "stale-token"})
	rec := httptest.NewRecorder()
	docs.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("stale session status = %d, want 401", rec.Code)
	}
	if !strings.Contains(rec.Header().Get("Set-Cookie"), "Max-Age=0") {
		t.Fatalf("expected clear cookie on revoked session, got Set-Cookie=%q", rec.Header().Get("Set-Cookie"))
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing nosniff header: %v", rec.Header())
	}

	// 2. Signed-in user WITHOUT setting:read gets 403 Forbidden.
	plainUser := &biz.User{ID: plainID, Email: "plain@example.com", Status: biz.UserActive, Roles: []*biz.Role{{Code: biz.RoleUser}}}
	docs = newDocs(plainUser, "plain-tok", false)
	req = httptest.NewRequest(http.MethodGet, "/swagger", nil)
	req.AddCookie(&http.Cookie{Name: cookies.sessionName, Value: "plain-tok"})
	rec = httptest.NewRecorder()
	docs.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("user without setting:read status = %d, want 403", rec.Code)
	}

	// 3. Signed-in admin WITH setting:read and renewed session gets 200, pinned CDN, strict CSP, and refreshed cookie.
	adminUser := &biz.User{
		ID:     adminID,
		Email:  "admin@example.com",
		Status: biz.UserActive,
		Roles:  []*biz.Role{{Code: "ops", Permissions: []string{biz.PermSettingRead}}},
	}
	docs = newDocs(adminUser, "admin-tok", true)
	req = httptest.NewRequest(http.MethodGet, "/swagger", nil)
	req.AddCookie(&http.Cookie{Name: cookies.sessionName, Value: "admin-tok"})
	rec = httptest.NewRecorder()
	docs.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin /swagger status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Header().Get("Set-Cookie"), cookies.sessionName+"=admin-tok") {
		t.Fatalf("expected renewed session Set-Cookie, got %q", rec.Header().Get("Set-Cookie"))
	}
	if rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("unexpected headers: %v", rec.Header())
	}
	csp := rec.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "swagger-ui-dist@"+swaggerDistVersion) || strings.Contains(csp, "script-src 'self' 'unsafe-inline'") {
		t.Fatalf("unexpected CSP: %q", csp)
	}
	body := rec.Body.String()
	if strings.Contains(body, "swagger-ui-dist@5/") {
		t.Fatal("Swagger HTML still uses unpinned swagger-ui-dist@5/")
	}
	if !strings.Contains(body, "swagger-ui-dist@"+swaggerDistVersion+"/") || !strings.Contains(body, `crossorigin="anonymous"`) {
		t.Fatalf("Swagger HTML missing pinned version or crossorigin: %s", body)
	}
	if !strings.Contains(body, `src="/swagger/init.js"`) {
		t.Fatal("Swagger HTML should load /swagger/init.js instead of inline script")
	}

	// 4. /swagger/init.js serves JS for authorized admin.
	req = httptest.NewRequest(http.MethodGet, "/swagger/init.js", nil)
	req.AddCookie(&http.Cookie{Name: cookies.sessionName, Value: "admin-tok"})
	rec = httptest.NewRecorder()
	docs.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "SwaggerUIBundle") {
		t.Fatalf("/swagger/init.js = %d %q", rec.Code, rec.Body.String())
	}
}

// Every script and stylesheet the page loads from a CDN is pinned by its
// hash, not only by its version.
func TestSwaggerUILoadsOnlyPinnedAssets(t *testing.T) {
	for _, tag := range strings.Split(swaggerUIHTML, "<")[1:] {
		if strings.Contains(tag, "https://") && !strings.Contains(tag, `integrity="sha384-`) {
			t.Errorf("an external asset is not pinned by Subresource Integrity: <%s", tag)
		}
	}
}
