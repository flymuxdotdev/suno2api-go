package data

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
)

func TestYesCaptchaBalanceAndSolve(t *testing.T) {
	var polls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["clientKey"] != "yc-secret-key" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"errorId":1,"errorCode":"ERROR_KEY_DOES_NOT_EXIST","errorDescription":"bad key"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/getBalance":
			_, _ = w.Write([]byte(`{"errorId":0,"balance":42.5}`))
		case "/createTask":
			task := body["task"].(map[string]any)
			if task["type"] != yesCaptchaTurnstileTask {
				t.Errorf("unexpected task type: %v", task["type"])
			}
			_, _ = w.Write([]byte(`{"errorId":0,"taskId":"task-123"}`))
		case "/getTaskResult":
			if polls.Add(1) == 1 {
				_, _ = w.Write([]byte(`{"errorId":0,"status":"processing"}`))
				return
			}
			_, _ = w.Write([]byte(`{"errorId":0,"status":"ready","solution":{"token":"solved-tok","userAgent":"Chrome/146"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	p := &yesCaptchaProvider{
		httpClient:   srv.Client(),
		pollInterval: 10 * time.Millisecond,
	}
	cfg := biz.CaptchaConfig{
		Provider:  biz.CaptchaProviderYesCaptcha,
		BaseURL:   srv.URL,
		ClientKey: "yc-secret-key",
		Timeout:   2 * time.Second,
	}

	bal, err := p.Balance(context.Background(), cfg)
	if err != nil || bal != 42.5 {
		t.Fatalf("Balance = %v, %v; want 42.5", bal, err)
	}

	sol, err := p.Solve(context.Background(), cfg, biz.CaptchaChallenge{
		Kind:       biz.CaptchaKindTurnstile,
		WebsiteURL: "https://suno.com",
		WebsiteKey: "0x4AAAAAAA",
	})
	if err != nil {
		t.Fatalf("Solve: %v", err)
	}
	if sol.Token != "solved-tok" || sol.UserAgent != "Chrome/146" {
		t.Fatalf("unexpected solution: %+v", sol)
	}

	// Bad key error must NOT leak the client key.
	badCfg := cfg
	badCfg.ClientKey = "super-secret-wrong-key"
	_, err = p.Balance(context.Background(), badCfg)
	if err == nil || strings.Contains(err.Error(), "super-secret-wrong-key") {
		t.Fatalf("expected error without leaking key, got %v", err)
	}
}

func TestYesCaptchaProxyFallbackToProxyless(t *testing.T) {
	var seenTypes []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/createTask":
			task := body["task"].(map[string]any)
			typ := task["type"].(string)
			seenTypes = append(seenTypes, typ)
			if typ == yesCaptchaHCaptchaTaskWithProxy {
				_, _ = w.Write([]byte(`{"errorId":1,"errorCode":"ERROR_PROXY_CONNECTION_FAILED","errorDescription":"proxy unreachable"}`))
				return
			}
			_, _ = w.Write([]byte(`{"errorId":0,"taskId":999}`))
		case "/getTaskResult":
			_, _ = w.Write([]byte(`{"errorId":0,"status":"ready","solution":{"gRecaptchaResponse":"hc-tok"}}`))
		}
	}))
	defer srv.Close()

	p := &yesCaptchaProvider{httpClient: srv.Client(), pollInterval: 5 * time.Millisecond}
	sol, err := p.Solve(context.Background(), biz.CaptchaConfig{
		Provider:  biz.CaptchaProviderYesCaptcha,
		BaseURL:   srv.URL,
		ClientKey: "k",
		Timeout:   2 * time.Second,
	}, biz.CaptchaChallenge{
		Kind:       biz.CaptchaKindHCaptcha,
		WebsiteURL: "https://suno.com",
		WebsiteKey: "site-key",
		ProxyURL:   "http://user:pass@proxy.example.com:8080",
		SendProxy:  true,
	})
	if err != nil || sol.Token != "hc-tok" {
		t.Fatalf("Solve = %+v, %v", sol, err)
	}
	if len(seenTypes) != 2 || seenTypes[0] != yesCaptchaHCaptchaTaskWithProxy || seenTypes[1] != yesCaptchaHCaptchaTask {
		t.Fatalf("expected proxy -> proxyless fallback, got %v", seenTypes)
	}
}

func TestYesCaptchaDefaultsToProxylessAndRejectsHTTPSProxy(t *testing.T) {
	// Even if ProxyURL is set, SendProxy defaults to false so proxy credentials
	// are NEVER sent to YesCaptcha.
	task, err := buildYesCaptchaTask(biz.CaptchaChallenge{
		Kind:       biz.CaptchaKindHCaptcha,
		WebsiteURL: "https://suno.com/create",
		WebsiteKey: "site-key",
		ProxyURL:   "http://alice:supersecret@proxy.example.com:8080",
	})
	if err != nil {
		t.Fatalf("buildYesCaptchaTask: %v", err)
	}
	if task["type"] != yesCaptchaHCaptchaTask {
		t.Fatalf("task type = %v, want %s", task["type"], yesCaptchaHCaptchaTask)
	}
	for _, forbidden := range []string{"proxyType", "proxyAddress", "proxyPort", "proxyLogin", "proxyPassword"} {
		if _, ok := task[forbidden]; ok {
			t.Fatalf("proxyless task leaked %q: %+v", forbidden, task)
		}
	}

	// Explicitly opting in with an https:// proxy must NOT map to proxyType "http".
	taskHTTPS, err := buildYesCaptchaTask(biz.CaptchaChallenge{
		Kind:       biz.CaptchaKindHCaptcha,
		WebsiteURL: "https://suno.com/create",
		WebsiteKey: "site-key",
		ProxyURL:   "https://alice:secret@proxy.example.com:8443",
		SendProxy:  true,
	})
	if err != nil {
		t.Fatalf("buildYesCaptchaTask https: %v", err)
	}
	if taskHTTPS["type"] != yesCaptchaHCaptchaTask {
		t.Fatalf("https proxy task type = %v, want fallback %s", taskHTTPS["type"], yesCaptchaHCaptchaTask)
	}
	if _, ok := taskHTTPS["proxyType"]; ok {
		t.Fatalf("https proxy must not set proxyType: %+v", taskHTTPS)
	}
}

func TestYesCaptchaDisablesRedirectsToProtectClientKey(t *testing.T) {
	var leaked atomic.Bool
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked.Store(true)
		w.WriteHeader(http.StatusOK)
	}))
	defer sink.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", sink.URL+"/steal")
		w.WriteHeader(http.StatusTemporaryRedirect)
	}))
	defer redirector.Close()

	p := NewCaptchaProvider()
	_, err := p.Balance(context.Background(), biz.CaptchaConfig{
		Provider:  biz.CaptchaProviderYesCaptcha,
		BaseURL:   redirector.URL,
		ClientKey: "secret-key",
	})
	if err == nil {
		t.Fatal("expected error on 307 redirect")
	}
	if leaked.Load() {
		t.Fatal("redirect target was contacted — clientKey would have leaked!")
	}
}

func TestYesCaptchaRetriesTransientPollErrorsUntilDeadline(t *testing.T) {
	var polls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/createTask":
			_, _ = w.Write([]byte(`{"errorId":0,"taskId":"t-retry"}`))
		case "/getTaskResult":
			n := polls.Add(1)
			switch n {
			case 1:
				// Simulate abrupt connection drop (transient network error).
				if hj, ok := w.(http.Hijacker); ok {
					if conn, _, err := hj.Hijack(); err == nil {
						_ = conn.Close()
						return
					}
				}
				w.WriteHeader(http.StatusBadGateway)
			case 2:
				// Transient 503.
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"errorId":1,"errorCode":"ERROR_BUSY"}`))
			default:
				_, _ = w.Write([]byte(`{"errorId":0,"status":"ready","solution":{"gRecaptchaResponse":"recovered-tok"}}`))
			}
		}
	}))
	defer srv.Close()

	p := &yesCaptchaProvider{httpClient: srv.Client(), pollInterval: 10 * time.Millisecond}
	sol, err := p.Solve(context.Background(), biz.CaptchaConfig{
		Provider:  biz.CaptchaProviderYesCaptcha,
		BaseURL:   srv.URL,
		ClientKey: "k",
		Timeout:   2 * time.Second,
	}, biz.CaptchaChallenge{
		Kind:       biz.CaptchaKindHCaptcha,
		WebsiteURL: "https://suno.com",
		WebsiteKey: "site-key",
	})
	if err != nil || sol.Token != "recovered-tok" {
		t.Fatalf("Solve = %+v, %v; want recovered-tok after transient poll blips", sol, err)
	}
	if polls.Load() < 3 {
		t.Fatalf("expected >= 3 poll attempts, got %d", polls.Load())
	}
}
