package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestRunHealthcheck(t *testing.T) {
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer okSrv.Close()

	addr := strings.TrimPrefix(okSrv.URL, "http://")
	if err := runHealthcheck(addr); err != nil {
		t.Fatalf("runHealthcheck(%q) unexpected error: %v", addr, err)
	}

	failSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer failSrv.Close()

	failAddr := strings.TrimPrefix(failSrv.URL, "http://")
	if err := runHealthcheck(failAddr); err == nil {
		t.Fatalf("expected error for 503 healthcheck")
	}
}

func TestEnvParsingFailsFast(t *testing.T) {
	t.Run("unset falls back", func(t *testing.T) {
		t.Setenv("SUNO2API_MCP_TEST_DUR", "")
		t.Setenv("SUNO2API_MCP_TEST_BOOL", "  ")
		var errs envErrors
		if d := errs.duration("SUNO2API_MCP_TEST_DUR", 5*time.Second); d != 5*time.Second {
			t.Fatalf("duration = %v; want the fallback", d)
		}
		if b := errs.boolean("SUNO2API_MCP_TEST_BOOL", true); !b {
			t.Fatalf("boolean = false; want the fallback")
		}
		if len(errs) != 0 {
			t.Fatalf("errors = %v; want none", errs)
		}
	})

	t.Run("valid values parse", func(t *testing.T) {
		t.Setenv("SUNO2API_MCP_TEST_DUR", "90s")
		t.Setenv("SUNO2API_MCP_TEST_BOOL", "true")
		var errs envErrors
		if d := errs.duration("SUNO2API_MCP_TEST_DUR", time.Second); d != 90*time.Second {
			t.Fatalf("duration = %v; want 90s", d)
		}
		if b := errs.boolean("SUNO2API_MCP_TEST_BOOL", false); !b {
			t.Fatalf("boolean = false; want true")
		}
		if len(errs) != 0 {
			t.Fatalf("errors = %v; want none", errs)
		}
	})

	t.Run("invalid values are errors naming the variable", func(t *testing.T) {
		t.Setenv("SUNO2API_MCP_TEST_DUR", "60")
		t.Setenv("SUNO2API_MCP_TEST_BOOL", "yes")
		var errs envErrors
		errs.duration("SUNO2API_MCP_TEST_DUR", time.Second)
		errs.boolean("SUNO2API_MCP_TEST_BOOL", false)
		if len(errs) != 2 ||
			!strings.Contains(errs[0].Error(), "SUNO2API_MCP_TEST_DUR") ||
			!strings.Contains(errs[1].Error(), "SUNO2API_MCP_TEST_BOOL") {
			t.Fatalf("errors = %v; want one per invalid variable", errs)
		}
	})
}
