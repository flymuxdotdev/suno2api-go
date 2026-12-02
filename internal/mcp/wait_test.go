package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func bearerRequest() *mcp.CallToolRequest {
	return &mcp.CallToolRequest{Extra: &mcp.RequestExtra{Header: http.Header{"Authorization": {"Bearer sk-test"}}}}
}

func testUpstreamClient(t *testing.T, upstreamURL string, wait time.Duration) *upstreamClient {
	t.Helper()
	cfg := DefaultConfig()
	cfg.UpstreamURL = upstreamURL
	cfg.PollInterval = 10 * time.Millisecond
	cfg.WaitTimeout = wait
	normalized, err := cfg.Normalize()
	if err != nil {
		t.Fatalf("Normalize: %v", err)
	}
	return newUpstreamClient(normalized)
}

func resultText(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	return firstTextContent(t, res)
}

func TestAudioWaitBatchKeepsSnapshotThroughTransientErrors(t *testing.T) {
	var c2Calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v0/audio/c1":
			_, _ = w.Write([]byte(`{"id":"c1","status":"complete"}`))
		case "/v0/audio/c2":
			switch c2Calls.Add(1) {
			case 1:
				_, _ = w.Write([]byte(`{"id":"c2","status":"queued"}`))
			case 2, 3:
				w.WriteHeader(http.StatusBadGateway)
				_, _ = w.Write([]byte(`{"error":"upstream hiccup","code":"bad_gateway"}`))
			default:
				_, _ = w.Write([]byte(`{"id":"c2","status":"complete"}`))
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	client := testUpstreamClient(t, upstream.URL, 2*time.Second)
	res, _, _ := handleAudioWait(context.Background(), bearerRequest(), client, AudioWaitInput{IDs: []string{"c1", "c2"}, Until: "complete"})
	if res.IsError {
		t.Fatalf("unexpected error: %s", resultText(t, res))
	}
	var parsed struct {
		Status string           `json:"status"`
		Clips  []map[string]any `json:"clips"`
	}
	if err := json.Unmarshal([]byte(resultText(t, res)), &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed.Status != "complete" || parsed.Clips[1]["status"] != "complete" || c2Calls.Load() < 4 {
		t.Fatalf("payload = %+v after %d c2 calls; want c2 polled through the 502s to complete", parsed, c2Calls.Load())
	}
}

func TestAudioWaitBatchStatusNeverOverclaims(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		// Real /v0/audio/{id} bodies always carry "error" (null unless the
		// clip failed): the gateway emits unpopulated fields.
		case "/v0/audio/done":
			_, _ = w.Write([]byte(`{"id":"done","status":"complete","error":null}`))
		case "/v0/audio/slow":
			_, _ = w.Write([]byte(`{"id":"slow","status":"queued","error":null}`))
		case "/v0/audio/sub":
			_, _ = w.Write([]byte(`{"id":"sub","status":"submitted","error":null}`))
		case "/v0/audio/failed":
			_, _ = w.Write([]byte(`{"id":"failed","status":"error","error":"moderated"}`))
		case "/v0/audio/flaky":
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"no such clip","code":"not_found"}`))
		}
	}))
	defer upstream.Close()
	client := testUpstreamClient(t, upstream.URL, 60*time.Millisecond)

	cases := []struct {
		ids  []string
		want string
	}{
		{[]string{"done", "done"}, "complete"},
		{[]string{"done", "slow"}, "queued"},
		{[]string{"slow", "sub"}, "submitted"},
		{[]string{"sub", "slow"}, "submitted"},
		{[]string{"done", "failed"}, "partial"},
		{[]string{"done", "flaky"}, "unknown"},
		{[]string{"done", "missing"}, "partial"},
		{[]string{"missing", "missing"}, "error"},
	}
	for _, tc := range cases {
		res, _, _ := handleAudioWait(context.Background(), bearerRequest(), client, AudioWaitInput{IDs: tc.ids, Until: "complete"})
		if res.IsError {
			t.Fatalf("%v: unexpected error: %s", tc.ids, resultText(t, res))
		}
		var parsed struct {
			Status string           `json:"status"`
			Clips  []map[string]any `json:"clips"`
		}
		if err := json.Unmarshal([]byte(resultText(t, res)), &parsed); err != nil {
			t.Fatal(err)
		}
		if parsed.Status != tc.want || len(parsed.Clips) != len(tc.ids) {
			t.Errorf("%v: status = %q (%s); want %q", tc.ids, parsed.Status, resultText(t, res), tc.want)
		}
	}
}

func TestAudioWaitCancelledIsAnError(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer upstream.Close()
	client := testUpstreamClient(t, upstream.URL, 5*time.Second)

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	res, _, _ := handleAudioWait(ctx, bearerRequest(), client, AudioWaitInput{IDs: []string{"c1", "c2"}})
	if !res.IsError || !strings.Contains(resultText(t, res), "wait cancelled") {
		t.Fatalf("result = %+v; want a cancellation error", res)
	}
}

func TestWaitPollsStopAtTheDeadline(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"x","status":"queued"}`))
			return
		}
		// Every later poll hangs far past the wait window.
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}))
	defer upstream.Close()
	client := testUpstreamClient(t, upstream.URL, 150*time.Millisecond)

	for name, run := range map[string]func() *mcp.CallToolResult{
		"task-wait": func() *mcp.CallToolResult {
			res, _, _ := handleTaskWait(context.Background(), bearerRequest(), client, TaskWaitInput{ID: "x"})
			return res
		},
		"audio-wait": func() *mcp.CallToolResult {
			res, _, _ := handleAudioWait(context.Background(), bearerRequest(), client, AudioWaitInput{ID: "x"})
			return res
		},
	} {
		calls.Store(0)
		started := time.Now()
		res := run()
		if elapsed := time.Since(started); elapsed > time.Second {
			t.Errorf("%s took %v; want it cut at the wait deadline", name, elapsed)
		}
		if res.IsError || !strings.Contains(resultText(t, res), `"status":"queued"`) {
			t.Errorf("%s = %s; want the last snapshot without an error", name, resultText(t, res))
		}
	}
}

func TestTaskWaitPassesThroughTransientErrors(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch calls.Add(1) {
		case 1:
			_, _ = w.Write([]byte(`{"id":"t","status":"queued"}`))
		case 2:
			w.WriteHeader(http.StatusInternalServerError)
		default:
			_, _ = w.Write([]byte(`{"id":"t","status":"complete"}`))
		}
	}))
	defer upstream.Close()
	client := testUpstreamClient(t, upstream.URL, 2*time.Second)
	res, _, _ := handleTaskWait(context.Background(), bearerRequest(), client, TaskWaitInput{ID: "t"})
	if res.IsError || !strings.Contains(resultText(t, res), `"status":"complete"`) {
		t.Fatalf("task-wait = %s; want complete after a 500", resultText(t, res))
	}
}

func TestUpstreamClientDoesNotFollowRedirects(t *testing.T) {
	var leaked atomic.Bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked.Store(true)
	}))
	defer target.Close()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/elsewhere", http.StatusFound)
	}))
	defer upstream.Close()

	client := testUpstreamClient(t, upstream.URL, time.Second)
	status, _, err := client.doRaw(context.Background(), http.MethodPost, "/v0/audio", "Bearer sk-test", "", nil)
	if err != nil || status != http.StatusFound || leaked.Load() {
		t.Fatalf("doRaw = %d, %v (followed=%v); want the 302 handed back", status, err, leaked.Load())
	}
	if tr, ok := client.httpClient.Transport.(*http.Transport); !ok || tr.Proxy == nil || tr.TLSHandshakeTimeout == 0 {
		t.Fatalf("transport = %#v; want http.DefaultTransport's defaults", client.httpClient.Transport)
	}
}

func TestConfigNormalizeRejectsConflicts(t *testing.T) {
	for name, mutate := range map[string]func(*Config){
		"health path":       func(c *Config) { c.Path = "/health" },
		"health path slash": func(c *Config) { c.Path = "/health/" },
		"upstream query":    func(c *Config) { c.UpstreamURL = "http://up.example/?a=b" },
		"upstream empty q":  func(c *Config) { c.UpstreamURL = "http://up.example?" },
		"upstream fragment": func(c *Config) { c.UpstreamURL = "http://up.example/#x" },
	} {
		cfg := DefaultConfig()
		mutate(&cfg)
		if _, err := cfg.Normalize(); err == nil {
			t.Errorf("%s: Normalize accepted %+v", name, cfg)
		}
	}
	cfg := DefaultConfig()
	cfg.UpstreamURL = "https://up.example/base/"
	if got, err := cfg.Normalize(); err != nil || got.UpstreamURL != "https://up.example/base" {
		t.Fatalf("Normalize = %q, %v", got.UpstreamURL, err)
	}
}

func TestCORSAllowListAlwaysVariesOnOrigin(t *testing.T) {
	handler := corsMiddleware("https://a.example", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	for _, origin := range []string{"", "https://a.example", "https://b.example"} {
		req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if got := rec.Header().Values("Vary"); len(got) != 1 || got[0] != "Origin" {
			t.Errorf("origin %q: Vary = %v; want [Origin]", origin, got)
		}
		wantACAO := ""
		if origin == "https://a.example" {
			wantACAO = origin
		}
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != wantACAO {
			t.Errorf("origin %q: ACAO = %q; want %q", origin, got, wantACAO)
		}
	}
}
