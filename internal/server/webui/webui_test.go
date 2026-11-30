package webui

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var inlineScriptRe = regexp.MustCompile(`(?is)<script\b[^>]*>.*?</script>`)

// TestIndexHTMLHasNoInlineScripts ensures webui/index.html stays compliant with
// the server's strict `script-src 'self'` Content-Security-Policy.
func TestIndexHTMLHasNoInlineScripts(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "webui", "index.html"))
	if err != nil {
		t.Fatalf("read webui/index.html: %v", err)
	}
	for _, match := range inlineScriptRe.FindAllString(string(raw), -1) {
		openTag, _, _ := strings.Cut(match, ">")
		if !strings.Contains(strings.ToLower(openTag), "src=") {
			t.Fatalf("webui/index.html contains inline <script> blocked by script-src 'self': %s", openTag)
		}
	}
}

func TestEmbeddedThemeInitScript(t *testing.T) {
	h := Handler()
	if h == nil {
		t.Skip("built without embedwebui tag")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/theme-init.js", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /theme-init.js status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "javascript") {
		t.Fatalf("GET /theme-init.js Content-Type = %q, want javascript", ct)
	}
}
