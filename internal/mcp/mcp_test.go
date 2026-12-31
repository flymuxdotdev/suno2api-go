package mcpserver

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type headerRoundTripper struct {
	base    http.RoundTripper
	headers map[string]string
}

func (rt *headerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	for k, v := range rt.headers {
		clone.Header.Set(k, v)
	}
	base := rt.base
	if base == nil {
		base = http.DefaultTransport
	}
	return base.RoundTrip(clone)
}

func connectTestClient(t *testing.T, mcpURL string, headers map[string]string) (*mcp.ClientSession, func()) {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0.1"}, nil)
	httpClient := &http.Client{
		Transport: &headerRoundTripper{
			headers: headers,
		},
	}
	session, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint:   mcpURL,
		HTTPClient: httpClient,
	}, nil)
	if err != nil {
		t.Fatalf("connect MCP client: %v", err)
	}
	return session, func() { _ = session.Close() }
}

func firstTextContent(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	if res == nil || len(res.Content) == 0 {
		t.Fatalf("expected non-empty content, got %#v", res)
	}
	tc, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("expected TextContent, got %T", res.Content[0])
	}
	return tc.Text
}

func TestToolCountAndSchemas(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer upstream.Close()

	cfg := DefaultConfig()
	cfg.UpstreamURL = upstream.URL

	handler, err := NewHTTPHandler(cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("NewHTTPHandler: %v", err)
	}
	ts := httptest.NewServer(handler)
	defer ts.Close()

	session, closeClient := connectTestClient(t, ts.URL+"/mcp", nil)
	defer closeClient()

	toolsRes, err := session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if len(toolsRes.Tools) != 30 {
		t.Fatalf("got %d tools, want %d", len(toolsRes.Tools), 30)
	}

	for _, tool := range toolsRes.Tools {
		if strings.Contains(tool.Name, "delete") {
			t.Errorf("unexpected deletion tool %q", tool.Name)
		}
		rawSchema, err := json.Marshal(tool.InputSchema)
		if err != nil {
			t.Fatalf("marshal schema for %s: %v", tool.Name, err)
		}
		combined := strings.ToLower(tool.Name + " " + tool.Title + " " + tool.Description + " " + string(rawSchema))
		if strings.Contains(combined, "duration_guidance") || strings.Contains(combined, "duration_strict") {
			t.Errorf("tool %s schema must not expose unsupported duration flags: %s", tool.Name, string(rawSchema))
		}
		for _, forbidden := range []string{"suno2api", "flymux", "gateway", "upstream"} {
			if strings.Contains(combined, forbidden) {
				t.Errorf("tool %s leaks internal term %q: %s", tool.Name, forbidden, combined)
			}
		}
	}

	promptsRes, err := session.ListPrompts(context.Background(), nil)
	if err != nil {
		t.Fatalf("ListPrompts: %v", err)
	}
	if len(promptsRes.Prompts) != 1 || promptsRes.Prompts[0].Name != "getting-started" {
		t.Fatalf("unexpected prompts: %#v", promptsRes.Prompts)
	}
	promptRes, err := session.GetPrompt(context.Background(), &mcp.GetPromptParams{Name: "getting-started"})
	if err != nil {
		t.Fatalf("GetPrompt: %v", err)
	}
	if len(promptRes.Messages) == 0 {
		t.Fatalf("expected getting-started prompt message")
	}
	promptText := strings.ToLower(promptsRes.Prompts[0].Title + " " + promptsRes.Prompts[0].Description + " " + promptRes.Description + " " + promptRes.Messages[0].Content.(*mcp.TextContent).Text)
	for _, forbidden := range []string{"suno2api", "flymux", "gateway", "upstream"} {
		if strings.Contains(promptText, forbidden) {
			t.Errorf("prompt leaks internal term %q: %s", forbidden, promptText)
		}
	}
}

func TestBearerPassthroughAndFlymuxCompatibility(t *testing.T) {
	type capturedRequest struct {
		Method      string
		Path        string
		Auth        string
		ContentType string
		IdempKey    string
		Body        string
	}
	var last capturedRequest

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		last = capturedRequest{
			Method:      r.Method,
			Path:        r.URL.Path,
			Auth:        r.Header.Get("Authorization"),
			ContentType: r.Header.Get("Content-Type"),
			IdempKey:    r.Header.Get("Idempotency-Key"),
			Body:        string(raw),
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"task_id":"task-1","status":"submitted","created_at":"2026-12-02T00:00:00Z"}`))
	}))
	defer upstream.Close()

	cfg := DefaultConfig()
	// Include Flymux's /suno2api prefix to ensure base paths are preserved.
	cfg.UpstreamURL = upstream.URL + "/suno2api"
	handler, err := NewHTTPHandler(cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("NewHTTPHandler: %v", err)
	}
	ts := httptest.NewServer(handler)
	defer ts.Close()

	session, closeClient := connectTestClient(t, ts.URL+"/mcp", map[string]string{
		"Authorization": "Bearer sk-flymux-secret",
	})
	defer closeClient()

	res, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "audio-create",
		Arguments: map[string]any{
			"description":     "upbeat synthwave",
			"model":           "v6",
			"instrumental":    true,
			"idempotency_key": "idem-abc",
		},
	})
	if err != nil {
		t.Fatalf("CallTool audio-create: %v", err)
	}
	if res.IsError {
		t.Fatalf("unexpected tool error: %s", firstTextContent(t, res))
	}
	if last.Method != http.MethodPost || last.Path != "/suno2api/v0/audio" {
		t.Fatalf("unexpected upstream route: %s %s", last.Method, last.Path)
	}
	if last.Auth != "Bearer sk-flymux-secret" {
		t.Fatalf("auth not forwarded: %q", last.Auth)
	}
	if last.IdempKey != "idem-abc" {
		t.Fatalf("idempotency key not forwarded: %q", last.IdempKey)
	}
	if !strings.HasPrefix(last.ContentType, "application/json") {
		t.Fatalf("expected application/json Content-Type, got %q", last.ContentType)
	}

	// Empty-body POST routes must send "{}" + application/json and strip path "id".
	for _, tc := range []struct {
		tool     string
		wantPath string
	}{
		{tool: "audio-covers-create", wantPath: "/suno2api/v0/audio/clip-42/covers"},
		{tool: "audio-full-song", wantPath: "/suno2api/v0/audio/clip-42/full-song"},
		{tool: "audio-midi", wantPath: "/suno2api/v0/audio/clip-42/midi"},
		{tool: "audio-download", wantPath: "/suno2api/v0/audio/clip-42/download"},
	} {
		res, err := session.CallTool(context.Background(), &mcp.CallToolParams{
			Name:      tc.tool,
			Arguments: map[string]any{"id": "clip-42"},
		})
		if err != nil {
			t.Fatalf("CallTool %s: %v", tc.tool, err)
		}
		if res.IsError {
			t.Fatalf("unexpected tool error for %s: %s", tc.tool, firstTextContent(t, res))
		}
		if last.Path != tc.wantPath {
			t.Fatalf("%s path = %q, want %q", tc.tool, last.Path, tc.wantPath)
		}
		if last.Body != "{}" {
			t.Fatalf("%s body = %q, want %q", tc.tool, last.Body, "{}")
		}
		if !strings.HasPrefix(last.ContentType, "application/json") {
			t.Fatalf("%s content-type = %q, want application/json", tc.tool, last.ContentType)
		}
	}
}

func TestAuthHandlingAndUpstreamErrors(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusPaymentRequired)
		_, _ = w.Write([]byte(`{"error":"insufficient balance","code":"insufficient_credits"}`))
	}))
	defer upstream.Close()

	t.Run("default allows initialize but rejects missing auth on tools/call", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.UpstreamURL = upstream.URL
		handler, err := NewHTTPHandler(cfg, slog.New(slog.DiscardHandler))
		if err != nil {
			t.Fatalf("NewHTTPHandler: %v", err)
		}
		ts := httptest.NewServer(handler)
		defer ts.Close()

		session, closeClient := connectTestClient(t, ts.URL+"/mcp", nil)
		defer closeClient()

		res, err := session.CallTool(context.Background(), &mcp.CallToolParams{
			Name:      "lyrics-create",
			Arguments: map[string]any{"prompt": "rain"},
		})
		if err != nil {
			t.Fatalf("CallTool: %v", err)
		}
		if !res.IsError || !strings.Contains(firstTextContent(t, res), "Authorization") {
			t.Fatalf("expected missing Authorization tool error, got %#v", res)
		}
	})

	t.Run("upstream error formatted cleanly", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.UpstreamURL = upstream.URL
		handler, err := NewHTTPHandler(cfg, slog.New(slog.DiscardHandler))
		if err != nil {
			t.Fatalf("NewHTTPHandler: %v", err)
		}
		ts := httptest.NewServer(handler)
		defer ts.Close()

		session, closeClient := connectTestClient(t, ts.URL+"/mcp", map[string]string{
			"Authorization": "Bearer sk-valid",
		})
		defer closeClient()

		res, err := session.CallTool(context.Background(), &mcp.CallToolParams{
			Name:      "lyrics-create",
			Arguments: map[string]any{"prompt": "rain"},
		})
		if err != nil {
			t.Fatalf("CallTool: %v", err)
		}
		got := firstTextContent(t, res)
		if !res.IsError || got != "API error (402 insufficient_credits): insufficient balance" {
			t.Fatalf("unexpected error result: isError=%v text=%q", res.IsError, got)
		}
	})

	t.Run("strict require-auth-header returns 401 before MCP", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.UpstreamURL = upstream.URL
		cfg.RequireAuthHeader = true
		handler, err := NewHTTPHandler(cfg, slog.New(slog.DiscardHandler))
		if err != nil {
			t.Fatalf("NewHTTPHandler: %v", err)
		}
		ts := httptest.NewServer(handler)
		defer ts.Close()

		resp, err := http.Post(ts.URL+"/mcp", "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`))
		if err != nil {
			t.Fatalf("POST /mcp: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", resp.StatusCode)
		}
	})
}

func TestQueryTokenAuthCompatibility(t *testing.T) {
	var lastAuth string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"task_id":"task-q","status":"submitted"}`))
	}))
	defer upstream.Close()

	newServer := func(t *testing.T, requireAuth bool) *httptest.Server {
		t.Helper()
		cfg := DefaultConfig()
		cfg.UpstreamURL = upstream.URL
		cfg.RequireAuthHeader = requireAuth
		handler, err := NewHTTPHandler(cfg, slog.New(slog.DiscardHandler))
		if err != nil {
			t.Fatalf("NewHTTPHandler: %v", err)
		}
		ts := httptest.NewServer(handler)
		t.Cleanup(ts.Close)
		return ts
	}

	t.Run("raw ?token=<key> authenticates without Authorization header", func(t *testing.T) {
		lastAuth = ""
		ts := newServer(t, false)
		session, closeClient := connectTestClient(t, ts.URL+"/mcp?token=sk-query-secret", nil)
		defer closeClient()

		res, err := session.CallTool(context.Background(), &mcp.CallToolParams{
			Name:      "lyrics-create",
			Arguments: map[string]any{"prompt": "starlight"},
		})
		if err != nil {
			t.Fatalf("CallTool: %v", err)
		}
		if res.IsError {
			t.Fatalf("unexpected tool error: %s", firstTextContent(t, res))
		}
		if lastAuth != "Bearer sk-query-secret" {
			t.Fatalf("upstream auth = %q, want %q", lastAuth, "Bearer sk-query-secret")
		}
	})

	t.Run("?token=Bearer+<key> strips duplicate Bearer prefix", func(t *testing.T) {
		lastAuth = ""
		ts := newServer(t, false)
		session, closeClient := connectTestClient(t, ts.URL+"/mcp?token=Bearer%20sk-prefixed", nil)
		defer closeClient()

		res, err := session.CallTool(context.Background(), &mcp.CallToolParams{
			Name:      "lyrics-create",
			Arguments: map[string]any{"prompt": "moonlight"},
		})
		if err != nil || res.IsError {
			t.Fatalf("CallTool failed: err=%v res=%#v", err, res)
		}
		if lastAuth != "Bearer sk-prefixed" {
			t.Fatalf("upstream auth = %q, want %q", lastAuth, "Bearer sk-prefixed")
		}
	})

	t.Run("explicit Authorization header takes precedence over ?token", func(t *testing.T) {
		lastAuth = ""
		ts := newServer(t, false)
		session, closeClient := connectTestClient(t, ts.URL+"/mcp?token=sk-query-ignored", map[string]string{
			"Authorization": "Bearer sk-header-wins",
		})
		defer closeClient()

		res, err := session.CallTool(context.Background(), &mcp.CallToolParams{
			Name:      "lyrics-create",
			Arguments: map[string]any{"prompt": "dawn"},
		})
		if err != nil || res.IsError {
			t.Fatalf("CallTool failed: err=%v res=%#v", err, res)
		}
		if lastAuth != "Bearer sk-header-wins" {
			t.Fatalf("upstream auth = %q, want %q", lastAuth, "Bearer sk-header-wins")
		}
	})

	t.Run("invalid Authorization header is not overridden by ?token", func(t *testing.T) {
		ts := newServer(t, false)
		session, closeClient := connectTestClient(t, ts.URL+"/mcp?token=sk-query-fallback", map[string]string{
			"Authorization": "Basic dXNlcjpwYXNz",
		})
		defer closeClient()

		res, err := session.CallTool(context.Background(), &mcp.CallToolParams{
			Name:      "lyrics-create",
			Arguments: map[string]any{"prompt": "dusk"},
		})
		if err != nil {
			t.Fatalf("CallTool: %v", err)
		}
		if !res.IsError || !strings.Contains(firstTextContent(t, res), "invalid Authorization header") {
			t.Fatalf("expected invalid Authorization header error, got %#v", res)
		}
	})

	t.Run("empty or whitespace-containing ?token is rejected", func(t *testing.T) {
		ts := newServer(t, false)
		for _, rawQuery := range []string{"?token=", "?token=%20%20", "?token=Bearer%20", "?token=bad%20token"} {
			session, closeClient := connectTestClient(t, ts.URL+"/mcp"+rawQuery, nil)
			res, err := session.CallTool(context.Background(), &mcp.CallToolParams{
				Name:      "lyrics-create",
				Arguments: map[string]any{"prompt": "rain"},
			})
			closeClient()
			if err != nil {
				t.Fatalf("CallTool (%s): %v", rawQuery, err)
			}
			if !res.IsError {
				t.Fatalf("expected auth error for %s, got success: %s", rawQuery, firstTextContent(t, res))
			}
		}
	})

	t.Run("strict require-auth-header accepts ?token and rejects blank ?token", func(t *testing.T) {
		lastAuth = ""
		ts := newServer(t, true)

		session, closeClient := connectTestClient(t, ts.URL+"/mcp?token=sk-strict-ok", nil)
		defer closeClient()
		res, err := session.CallTool(context.Background(), &mcp.CallToolParams{
			Name:      "lyrics-create",
			Arguments: map[string]any{"prompt": "strict"},
		})
		if err != nil || res.IsError {
			t.Fatalf("strict ?token CallTool failed: err=%v res=%#v", err, res)
		}
		if lastAuth != "Bearer sk-strict-ok" {
			t.Fatalf("upstream auth = %q, want %q", lastAuth, "Bearer sk-strict-ok")
		}

		resp, err := http.Post(ts.URL+"/mcp?token=", "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`))
		if err != nil {
			t.Fatalf("POST /mcp?token=: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", resp.StatusCode)
		}
	})

	t.Run("middleware strips token from downstream URL while keeping other params", func(t *testing.T) {
		var gotQuery, gotAuth string
		mw := queryTokenAuthMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotQuery = r.URL.RawQuery
			gotAuth = r.Header.Get("Authorization")
			w.WriteHeader(http.StatusOK)
		}))
		req := httptest.NewRequest(http.MethodPost, "http://example.com/mcp?foo=bar&token=sk-secret&baz=1", nil)
		rec := httptest.NewRecorder()
		mw.ServeHTTP(rec, req)

		if gotAuth != "Bearer sk-secret" {
			t.Fatalf("downstream Authorization = %q, want %q", gotAuth, "Bearer sk-secret")
		}
		if strings.Contains(gotQuery, "sk-secret") || strings.Contains(gotQuery, "token") {
			t.Fatalf("token leaked into downstream query: %q", gotQuery)
		}
		if gotQuery != "baz=1&foo=bar" {
			t.Fatalf("other query params not preserved: %q", gotQuery)
		}
		if req.Header.Get("Authorization") != "" {
			t.Fatalf("original request header must not be mutated")
		}
	})
}

func TestTaskWaitPolling(t *testing.T) {
	var calls atomic.Int32
	statuses := []string{"submitted", "streaming", "complete"}

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v0/tasks/task-99" {
			http.NotFound(w, r)
			return
		}
		idx := int(calls.Add(1)) - 1
		if idx >= len(statuses) {
			idx = len(statuses) - 1
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":     "task-99",
			"status": statuses[idx],
			"clips":  []map[string]any{{"id": "clip-1", "status": statuses[idx]}},
		})
	}))
	defer upstream.Close()

	cfg := DefaultConfig()
	cfg.UpstreamURL = upstream.URL
	cfg.PollInterval = 10 * time.Millisecond
	cfg.WaitTimeout = 2 * time.Second
	handler, err := NewHTTPHandler(cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("NewHTTPHandler: %v", err)
	}
	ts := httptest.NewServer(handler)
	defer ts.Close()

	session, closeClient := connectTestClient(t, ts.URL+"/mcp", map[string]string{
		"Authorization": "Bearer sk-poll",
	})
	defer closeClient()

	// 1. until=playable stops at streaming (2 polls).
	res, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "task-wait",
		Arguments: map[string]any{"id": "task-99", "until": "playable"},
	})
	if err != nil {
		t.Fatalf("CallTool task-wait playable: %v", err)
	}
	if res.IsError || !strings.Contains(firstTextContent(t, res), `"status":"streaming"`) {
		t.Fatalf("expected streaming status, got isError=%v text=%s", res.IsError, firstTextContent(t, res))
	}

	// 2. default until=complete polls through to complete.
	calls.Store(0)
	res, err = session.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "task-wait",
		Arguments: map[string]any{"id": "task-99"},
	})
	if err != nil {
		t.Fatalf("CallTool task-wait complete: %v", err)
	}
	if res.IsError || !strings.Contains(firstTextContent(t, res), `"status":"complete"`) {
		t.Fatalf("expected complete status, got isError=%v text=%s", res.IsError, firstTextContent(t, res))
	}

	// 3. timeout returns latest pending snapshot without IsError.
	pendingUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"task-slow","status":"queued","clips":[]}`))
	}))
	defer pendingUpstream.Close()

	slowCfg := DefaultConfig()
	slowCfg.UpstreamURL = pendingUpstream.URL
	slowCfg.PollInterval = 10 * time.Millisecond
	slowCfg.WaitTimeout = 35 * time.Millisecond
	slowHandler, err := NewHTTPHandler(slowCfg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("NewHTTPHandler slow: %v", err)
	}
	slowTS := httptest.NewServer(slowHandler)
	defer slowTS.Close()

	slowSession, closeSlow := connectTestClient(t, slowTS.URL+"/mcp", map[string]string{
		"Authorization": "Bearer sk-poll",
	})
	defer closeSlow()

	res, err = slowSession.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "task-wait",
		Arguments: map[string]any{"id": "task-slow"},
	})
	if err != nil {
		t.Fatalf("CallTool task-wait timeout: %v", err)
	}
	if res.IsError || !strings.Contains(firstTextContent(t, res), `"status":"queued"`) {
		t.Fatalf("expected non-error queued snapshot on timeout, got isError=%v text=%s", res.IsError, firstTextContent(t, res))
	}
}

func TestAudioWait(t *testing.T) {
	var c2Calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v0/audio/c1":
			_, _ = w.Write([]byte(`{"id":"c1","title":"Song 1","status":"complete"}`))
		case "/v0/audio/c2":
			status := "queued"
			if c2Calls.Add(1) >= 2 {
				status = "complete"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "c2", "title": "Song 2", "status": status})
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	cfg := DefaultConfig()
	cfg.UpstreamURL = upstream.URL

	cfg.PollInterval = 10 * time.Millisecond
	cfg.WaitTimeout = 2 * time.Second
	handler, err := NewHTTPHandler(cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("NewHTTPHandler: %v", err)
	}
	ts := httptest.NewServer(handler)
	defer ts.Close()

	session, closeClient := connectTestClient(t, ts.URL+"/mcp", map[string]string{
		"Authorization": "Bearer sk-direct",
	})
	defer closeClient()

	res, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "audio-wait",
		Arguments: map[string]any{"ids": []string{"c1", "c2"}, "until": "complete"},
	})
	if err != nil {
		t.Fatalf("CallTool audio-wait: %v", err)
	}
	if res.IsError {
		t.Fatalf("unexpected error: %s", firstTextContent(t, res))
	}
	var parsed struct {
		ID     string           `json:"id"`
		Status string           `json:"status"`
		Clips  []map[string]any `json:"clips"`
	}
	if err := json.Unmarshal([]byte(firstTextContent(t, res)), &parsed); err != nil {
		t.Fatalf("unmarshal audio-wait response: %v", err)
	}
	if parsed.ID != "" || parsed.Status != "complete" || len(parsed.Clips) != 2 || parsed.Clips[1]["status"] != "complete" {
		t.Fatalf("unexpected batch audio-wait payload: %+v", parsed)
	}

	tooMany := make([]string, 13)
	for i := range tooMany {
		tooMany[i] = "clip"
	}
	res, err = session.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "audio-wait",
		Arguments: map[string]any{"ids": tooMany},
	})
	if err != nil {
		t.Fatalf("CallTool audio-wait >12: %v", err)
	}
	if !res.IsError {
		t.Fatalf("expected error for >12 clip IDs")
	}
}

func TestReverseProxyHostCORSAndHealth(t *testing.T) {
	cfg := DefaultConfig()
	handler, err := NewHTTPHandler(cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("NewHTTPHandler: %v", err)
	}
	ts := httptest.NewServer(handler)
	defer ts.Close()

	// 1. Health check.
	healthResp, err := http.Get(ts.URL + "/health")
	if err != nil {
		t.Fatalf("GET /health: %v", err)
	}
	defer healthResp.Body.Close()
	if healthResp.StatusCode != http.StatusOK {
		t.Fatalf("health status = %d, want 200", healthResp.StatusCode)
	}

	// 2. CORS preflight.
	optReq, _ := http.NewRequest(http.MethodOptions, ts.URL+"/mcp", nil)
	optReq.Header.Set("Origin", "https://inspector.example.com")
	optResp, err := http.DefaultClient.Do(optReq)
	if err != nil {
		t.Fatalf("OPTIONS /mcp: %v", err)
	}
	defer optResp.Body.Close()
	if optResp.StatusCode != http.StatusNoContent {
		t.Fatalf("OPTIONS status = %d, want 204", optResp.StatusCode)
	}
	if optResp.Header.Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("missing CORS allow-origin header: %q", optResp.Header.Get("Access-Control-Allow-Origin"))
	}

	// 3. Reverse-proxied Host header on 127.0.0.1 must succeed (DisableLocalhostProtection=true).
	initBody := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"proxy-test","version":"0.1"}}}`
	postReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/mcp", strings.NewReader(initBody))
	postReq.Host = "mcp.example.com"
	postReq.Header.Set("Content-Type", "application/json")
	postReq.Header.Set("Accept", "application/json, text/event-stream")
	postReq.Header.Set("Origin", "https://inspector.example.com")
	postResp, err := http.DefaultClient.Do(postReq)
	if err != nil {
		t.Fatalf("POST /mcp with proxied Host: %v", err)
	}
	defer postResp.Body.Close()
	if postResp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(postResp.Body)
		t.Fatalf("proxied POST /mcp status = %d, want 200; body=%s", postResp.StatusCode, string(raw))
	}
}

func TestGatewayFileUploadAndVoiceTools(t *testing.T) {
	var calls []string
	var lastCreateBody map[string]any

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.RequestURI())
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v0/files":
			_ = json.NewDecoder(r.Body).Decode(&lastCreateBody)
			_, _ = w.Write([]byte(`{"id":"file-1","task_id":"task-f1","status":"processing"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v0/files/task-f1":
			_, _ = w.Write([]byte(`{"id":"file-1","status":"ready","size":1024}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v0/tasks/task-f1":
			_, _ = w.Write([]byte(`{"id":"file-1","status":"ready","size":1024}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v0/voices/phrase":
			_, _ = w.Write([]byte(`{"phrase_id":"phrase-1","phrase_text":"请朗读这句话"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v0/voices/voice-1":
			_, _ = w.Write([]byte(`{"id":"voice-1","name":"My Voice","status":"ready"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v0/voices":
			_ = json.NewDecoder(r.Body).Decode(&lastCreateBody)
			_, _ = w.Write([]byte(`{"task_id":"task-v1","status":"submitted","created_at":"2026-12-08T00:00:00Z"}`))
		case r.Method == http.MethodPost && (r.URL.Path == "/v0/audio/uploads" || r.URL.Path == "/v0/midi/uploads"):
			_ = json.NewDecoder(r.Body).Decode(&lastCreateBody)
			_, _ = w.Write([]byte(`{"task_id":"task-u1","status":"submitted","created_at":"2026-12-08T00:00:00Z"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"not found","code":"not_found"}`))
		}
	}))
	defer upstream.Close()

	cfg := DefaultConfig()
	cfg.UpstreamURL = upstream.URL

	handler, err := NewHTTPHandler(cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("NewHTTPHandler: %v", err)
	}
	ts := httptest.NewServer(handler)
	defer ts.Close()

	session, closeClient := connectTestClient(t, ts.URL+"/mcp", map[string]string{
		"Authorization": "Bearer sk-test",
	})
	defer closeClient()

	res, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "file-create",
		Arguments: map[string]any{"file_url": "https://cdn.example.com/sample.m4a"},
	})
	if err != nil || res.IsError || lastCreateBody["file_url"] != "https://cdn.example.com/sample.m4a" {
		t.Fatalf("file-create failed: err=%v res=%#v body=%v", err, res, lastCreateBody)
	}

	res, err = session.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "file-retrieve",
		Arguments: map[string]any{"id": "task-f1"},
	})
	if err != nil || res.IsError {
		t.Fatalf("file-retrieve failed: err=%v res=%#v", err, res)
	}

	res, err = session.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "task-wait",
		Arguments: map[string]any{"id": "task-f1"},
	})
	if err != nil || res.IsError || !strings.Contains(firstTextContent(t, res), `"status":"ready"`) {
		t.Fatalf("task-wait on file task failed: err=%v res=%#v", err, res)
	}

	res, err = session.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "voice-phrase",
		Arguments: map[string]any{"language": "zh"},
	})
	if err != nil || res.IsError {
		t.Fatalf("voice-phrase failed: err=%v res=%#v", err, res)
	}

	res, err = session.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "voice-retrieve",
		Arguments: map[string]any{"id": "voice-1"},
	})
	if err != nil || res.IsError {
		t.Fatalf("voice-retrieve failed: err=%v res=%#v", err, res)
	}

	res, err = session.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "voice-create",
		Arguments: map[string]any{
			"file_id":              "file-src",
			"verification_file_id": "file-ver",
			"phrase_id":            "phrase-1",
			"name":                 "My Voice",
			"vocal_start_s":        1.5,
			"vocal_end_s":          15.0,
		},
	})
	if err != nil || res.IsError {
		t.Fatalf("voice-create failed: err=%v res=%#v", err, res)
	}

	wantCalls := []string{
		"POST /v0/files",
		"GET /v0/files/task-f1",
		"GET /v0/tasks/task-f1",
		"GET /v0/voices/phrase?language=zh",
		"GET /v0/voices/voice-1",
		"POST /v0/voices",
	}
	if len(calls) != len(wantCalls) {
		t.Fatalf("unexpected upstream calls: got %v want %v", calls, wantCalls)
	}
	for i, want := range wantCalls {
		if calls[i] != want {
			t.Fatalf("call[%d] = %q, want %q (all=%v)", i, calls[i], want, calls)
		}
	}
	if lastCreateBody["file_id"] != "file-src" || lastCreateBody["verification_file_id"] != "file-ver" ||
		lastCreateBody["phrase_id"] != "phrase-1" || lastCreateBody["name"] != "My Voice" {
		t.Fatalf("unexpected voice-create body: %v", lastCreateBody)
	}

	// Verify file_url / verification_file_url pass through on voice-create, audio-upload, and midi-upload.
	lastCreateBody = nil
	res, err = session.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "voice-create",
		Arguments: map[string]any{
			"file_url":              "https://cdn.example.com/src.mp3",
			"verification_file_url": "https://cdn.example.com/ver.wav",
			"phrase_id":             "phrase-1",
			"name":                  "URL Voice",
		},
	})
	if err != nil || res.IsError {
		t.Fatalf("voice-create(file_url) failed: err=%v res=%#v", err, res)
	}
	if lastCreateBody["file_url"] != "https://cdn.example.com/src.mp3" || lastCreateBody["verification_file_url"] != "https://cdn.example.com/ver.wav" {
		t.Fatalf("unexpected voice-create(url) body: %v", lastCreateBody)
	}

	lastCreateBody = nil
	res, err = session.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "audio-upload",
		Arguments: map[string]any{
			"file_url": "https://cdn.example.com/song.mp3",
			"title":    "From URL",
		},
	})
	if err != nil || res.IsError || lastCreateBody["file_url"] != "https://cdn.example.com/song.mp3" {
		t.Fatalf("audio-upload(file_url) failed: err=%v res=%#v body=%v", err, res, lastCreateBody)
	}

	lastCreateBody = nil
	res, err = session.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "midi-upload",
		Arguments: map[string]any{
			"file_url": "https://cdn.example.com/score.mid",
		},
	})
	if err != nil || res.IsError || lastCreateBody["file_url"] != "https://cdn.example.com/score.mid" {
		t.Fatalf("midi-upload(file_url) failed: err=%v res=%#v body=%v", err, res, lastCreateBody)
	}
}

func TestAudioReadTools(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer sk-reads" {
			t.Error("expected authenticated GET")
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"path": r.URL.Path})
	}))
	defer upstream.Close()
	cfg := DefaultConfig()
	cfg.UpstreamURL = upstream.URL
	handler, err := NewHTTPHandler(cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(handler)
	defer ts.Close()
	session, closeClient := connectTestClient(t, ts.URL+"/mcp", map[string]string{"Authorization": "Bearer sk-reads"})
	defer closeClient()
	for name, suffix := range map[string]string{
		"audio-retrieve":         "",
		"audio-analysis":         "/analysis",
		"audio-lyrics-alignment": "/lyrics-alignment",
		"audio-waveform":         "/waveform",
	} {
		res, err := session.CallTool(context.Background(), &mcp.CallToolParams{
			Name: name, Arguments: map[string]any{"id": "clip-1"},
		})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var got struct{ Path string }
		body := firstTextContent(t, res)
		if res.IsError || json.Unmarshal([]byte(body), &got) != nil || got.Path != "/v0/audio/clip-1"+suffix {
			t.Errorf("%s: unexpected result %s", name, body)
		}
	}
}
