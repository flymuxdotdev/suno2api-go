package data

import (
	"net/url"
	"slices"
	"testing"
	"time"

	fhttp "github.com/bogdanfinn/fhttp"
)

func TestNewSunoTLSClient(t *testing.T) {
	// Direct connection succeeds.
	if _, err := newSunoTLSClient(nil, 5*time.Second); err != nil {
		t.Fatalf("direct newSunoTLSClient: %v", err)
	}
	// Valid socks5 proxy succeeds (upgraded to socks5h internally).
	u, _ := url.Parse("socks5://user:pass@127.0.0.1:1080")
	if _, err := newSunoTLSClient(u, 5*time.Second); err != nil {
		t.Fatalf("socks5 newSunoTLSClient: %v", err)
	}
	// Unsupported scheme fails closed.
	bad, _ := url.Parse("ftp://127.0.0.1:21")
	if _, err := newSunoTLSClient(bad, 5*time.Second); err == nil {
		t.Fatal("expected unsupported proxy scheme to fail")
	}
}

func TestApplyChromeHeadersOrder(t *testing.T) {
	req, err := fhttp.NewRequest(fhttp.MethodPost, "https://api.suno.com/v0/me", nil)
	if err != nil {
		t.Fatal(err)
	}
	applyChromeHeaders(req, "application/json", "tok_123")

	if got := req.Header["user-agent"]; !slices.Equal(got, []string{sunoChromeUA}) {
		t.Fatalf("user-agent = %v, want [%q]", got, sunoChromeUA)
	}
	if got := req.Header["authorization"]; !slices.Equal(got, []string{"Bearer tok_123"}) {
		t.Fatalf("authorization = %v", got)
	}
	wantOrder := []string{
		"accept",
		"accept-language",
		"authorization",
		"content-type",
		"sec-ch-ua",
		"sec-ch-ua-mobile",
		"sec-ch-ua-platform",
		"sec-fetch-dest",
		"sec-fetch-mode",
		"sec-fetch-site",
		"user-agent",
	}
	if !slices.Equal(req.Header[fhttp.HeaderOrderKey], wantOrder) {
		t.Fatalf("HeaderOrderKey = %v, want %v", req.Header[fhttp.HeaderOrderKey], wantOrder)
	}
}
