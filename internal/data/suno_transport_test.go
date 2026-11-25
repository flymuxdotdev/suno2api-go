package data

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/url"
	"slices"
	"testing"
	"time"

	fhttp "github.com/bogdanfinn/fhttp"
	"github.com/bogdanfinn/tls-client/profiles"
)

func TestNewSunoTLSClient(t *testing.T) {
	gotID := sunoClientProfile.GetClientHelloId()
	wantID := profiles.Okhttp4Android13.GetClientHelloId()
	if gotID.Str() != wantID.Str() {
		t.Fatalf("sunoClientProfile = %q, want %q", gotID.Str(), wantID.Str())
	}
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

func TestApplyAndroidHeadersOrder(t *testing.T) {
	req, err := fhttp.NewRequest(fhttp.MethodPost, "https://studio-api-prod.suno.com/api/generate/v2/", nil)
	if err != nil {
		t.Fatal(err)
	}
	applyAndroidHeaders(req, "application/json", "tok_123", "anon-uuid-1")

	if got := req.Header["user-agent"]; !slices.Equal(got, []string{sunoAndroidUA}) {
		t.Fatalf("user-agent = %v, want [%q]", got, sunoAndroidUA)
	}
	if got := req.Header["authorization"]; !slices.Equal(got, []string{"Bearer tok_123"}) {
		t.Fatalf("authorization = %v", got)
	}
	if got := req.Header["anonymous-id"]; !slices.Equal(got, []string{"anon-uuid-1"}) {
		t.Fatalf("anonymous-id = %v", got)
	}
	for _, forbidden := range []string{"sec-ch-ua", "sec-ch-ua-mobile", "sec-ch-ua-platform", "origin", "referer"} {
		if _, exists := req.Header[forbidden]; exists {
			t.Fatalf("unexpected web header %q in Android request", forbidden)
		}
	}
	wantOrder := []string{
		"content-type",
		"accept-encoding",
		"user-agent",
		"anonymous-id",
		"accept-language",
		"authorization",
	}
	if !slices.Equal(req.Header[fhttp.HeaderOrderKey], wantOrder) {
		t.Fatalf("HeaderOrderKey = %v, want %v", req.Header[fhttp.HeaderOrderKey], wantOrder)
	}
	wantPOrder := []string{":method", ":path", ":scheme", ":authority"}
	if !slices.Equal(req.Header[fhttp.PHeaderOrderKey], wantPOrder) {
		t.Fatalf("PHeaderOrderKey = %v, want %v", req.Header[fhttp.PHeaderOrderKey], wantPOrder)
	}
}

func TestReadSunoResponseBodyGunzips(t *testing.T) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	_, _ = zw.Write([]byte(`{"ok":true}`))
	_ = zw.Close()

	resp := &fhttp.Response{
		Header: fhttp.Header{"Content-Encoding": {"gzip"}},
		Body:   io.NopCloser(bytes.NewReader(buf.Bytes())),
	}
	got, err := readSunoResponseBody(resp, 1<<20)
	if err != nil {
		t.Fatalf("readSunoResponseBody: %v", err)
	}
	if string(got) != `{"ok":true}` {
		t.Fatalf("got %q, want %q", string(got), `{"ok":true}`)
	}
}
