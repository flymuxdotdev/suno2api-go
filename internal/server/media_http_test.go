package server_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/conf"
	"github.com/flymuxdotdev/suno2api-go/internal/data"
	"github.com/flymuxdotdev/suno2api-go/internal/pkg/clientip"
	"github.com/flymuxdotdev/suno2api-go/internal/pkg/secure"
	"github.com/flymuxdotdev/suno2api-go/internal/server"
	"github.com/flymuxdotdev/suno2api-go/internal/service"
)

type testMemSettings struct {
	data map[string][]byte
}

func newTestMemSettings() *testMemSettings {
	return &testMemSettings{data: map[string][]byte{}}
}

func (m *testMemSettings) Load(_ context.Context, key string, v any) (bool, error) {
	raw, ok := m.data[key]
	if !ok {
		return false, nil
	}
	return true, json.Unmarshal(raw, v)
}

func (m *testMemSettings) Save(_ context.Context, key string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	m.data[key] = raw
	return nil
}

func newMediaTestHarness(t *testing.T, trustedProxies []string) (*httptest.Server, biz.ObjectStore, *testMemSettings, *secure.Box, string) {
	t.Helper()
	settings := newTestMemSettings()
	authCfg := &conf.Auth{SecretKey: strings.Repeat("m", 48)}
	box, err := biz.NewSecretBox(authCfg)
	if err != nil {
		t.Fatal(err)
	}
	sigKey, err := biz.NewMediaSigningKey(authCfg)
	if err != nil {
		t.Fatal(err)
	}
	localDir := t.TempDir()
	store := data.NewObjectStore(settings, box, data.LocalStorageOptions{
		LocalDir:   localDir,
		SigningKey: sigKey,
		Settings:   settings,
	})
	ips, err := clientip.New(trustedProxies)
	if err != nil {
		t.Fatal(err)
	}
	confSrv := &conf.Server{
		Http: &conf.Server_HTTP{
			Addr:           "127.0.0.1:0",
			TrustedProxies: trustedProxies,
		},
	}
	svc := &server.Services{
		Health:        service.NewHealthService(biz.NewHealthUsecase(nil)),
		Media:         service.NewMediaService(biz.ResolveLocalMediaReader(store)),
		Authenticator: service.NewAuthenticator(nil, service.NewCookies(authCfg)),
		ClientIP:      ips,
	}
	metrics, cleanupMetrics, err := server.NewMetrics(confSrv)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cleanupMetrics)
	kratosSrv := server.NewHTTPServer(confSrv, svc, metrics)
	ts := httptest.NewServer(kratosSrv)
	t.Cleanup(ts.Close)
	return ts, store, settings, box, localDir
}

func TestMediaHTTPEndToEndSecurityRangeAndFailover(t *testing.T) {
	ctx := context.Background()
	ts, store, settings, box, localDir := newMediaTestHarness(t, nil)
	client := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	audioBytes := append([]byte("ID3\x03\x00\x00\x00\x00\x00\x00"), []byte("0123456789abcdefghij")...)
	if _, err := store.Put(ctx, "clips/c1/audio.mp3", bytes.NewReader(audioBytes), int64(len(audioBytes)), "audio/mpeg"); err != nil {
		t.Fatalf("Put clip: %v", err)
	}
	if _, err := store.Put(ctx, "files/f1", strings.NewReader("private-file-body"), 17, "application/octet-stream"); err != nil {
		t.Fatalf("Put file: %v", err)
	}
	if _, err := store.Put(ctx, "voices/recordings/r1/sample.wav", strings.NewReader("RIFF\x00\x00\x00\x00WAVEdata"), 16, "audio/wav"); err != nil {
		t.Fatalf("Put voice: %v", err)
	}
	htmlBody := "<html><script>alert(1)</script></html>"
	if _, err := store.Put(ctx, "clips/c1/evil.html", strings.NewReader(htmlBody), int64(len(htmlBody)), "text/html"); err != nil {
		t.Fatalf("Put html: %v", err)
	}
	svgBody := `<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"></svg>`
	if _, err := store.Put(ctx, "clips/c1/evil.svg", strings.NewReader(svgBody), int64(len(svgBody)), "image/svg+xml"); err != nil {
		t.Fatalf("Put svg: %v", err)
	}

	// 1. Method other than GET/HEAD returns 405 + Allow: GET, HEAD + no-store.
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/media/clips/c1/audio.mp3", nil)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed || resp.Header.Get("Allow") != "GET, HEAD" || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("POST /media = %d Allow=%q CC=%q, want 405 Allow=GET, HEAD no-store", resp.StatusCode, resp.Header.Get("Allow"), resp.Header.Get("Cache-Control"))
	}

	// 2. Private mode: unsigned clip is 403 + no-store; signed clip is 200 with security headers & private max-age.
	resp, err = client.Get(ts.URL + "/media/clips/c1/audio.mp3")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("unsigned private GET = %d CC=%q, want 403 no-store", resp.StatusCode, resp.Header.Get("Cache-Control"))
	}

	// Inline playback URL (no filename) does not force Content-Disposition: attachment.
	signedInline, err := store.PresignGet(ctx, "clips/c1/audio.mp3", time.Hour, "")
	if err != nil {
		t.Fatalf("PresignGet(inline): %v", err)
	}
	resp, err = client.Get(ts.URL + signedInline)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Disposition") != "" {
		t.Fatalf("signed inline GET = %d CD=%q, want 200 empty Content-Disposition", resp.StatusCode, resp.Header.Get("Content-Disposition"))
	}

	// Explicit download URL (with filename) sets RFC 2231 Content-Disposition: attachment.
	signedRel, err := store.PresignGet(ctx, "clips/c1/audio.mp3", time.Hour, "测试歌曲.mp3")
	if err != nil {
		t.Fatalf("PresignGet: %v", err)
	}
	resp, err = client.Get(ts.URL + signedRel)
	if err != nil {
		t.Fatal(err)
	}
	gotBody, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !bytes.Equal(gotBody, audioBytes) {
		t.Fatalf("signed GET = %d (%d bytes), want 200 (%d bytes)", resp.StatusCode, len(gotBody), len(audioBytes))
	}
	cc := resp.Header.Get("Cache-Control")
	if !strings.HasPrefix(cc, "private, max-age=") {
		t.Fatalf("Cache-Control = %q, want private, max-age=...", cc)
	}
	if age, err := strconv.Atoi(strings.TrimPrefix(cc, "private, max-age=")); err != nil || age <= 0 || age > 3600 {
		t.Fatalf("Cache-Control max-age = %q (%d), want in (0, 3600]", cc, age)
	}
	if got := resp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
	}
	if got := resp.Header.Get("X-Frame-Options"); got != "DENY" {
		t.Fatalf("X-Frame-Options = %q, want DENY", got)
	}
	if got := resp.Header.Get("Referrer-Policy"); got != "no-referrer" {
		t.Fatalf("Referrer-Policy = %q, want no-referrer", got)
	}
	if got := resp.Header.Get("Content-Security-Policy"); !strings.Contains(got, "sandbox") || !strings.Contains(got, "default-src 'none'") {
		t.Fatalf("CSP = %q, want apiCSP + sandbox", got)
	}
	if cd := resp.Header.Get("Content-Disposition"); !strings.Contains(cd, "attachment") || !strings.Contains(cd, "filename*=utf-8''") {
		t.Fatalf("Content-Disposition = %q, want RFC 2231 attachment", cd)
	}
	etag := resp.Header.Get("ETag")
	if etag == "" {
		t.Fatal("expected ETag header")
	}

	// 3. Range 206, Range 416, HEAD 200, If-None-Match 304.
	rangeReq, _ := http.NewRequest(http.MethodGet, ts.URL+signedRel, nil)
	rangeReq.Header.Set("Range", "bytes=10-19")
	resp, err = client.Do(rangeReq)
	if err != nil {
		t.Fatal(err)
	}
	part, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent || string(part) != "0123456789" {
		t.Fatalf("Range GET = %d %q, want 206 '0123456789'", resp.StatusCode, part)
	}
	if cc := resp.Header.Get("Cache-Control"); !strings.HasPrefix(cc, "private, max-age=") {
		t.Fatalf("206 Cache-Control = %q, want private, max-age=...", cc)
	}

	badRangeReq, _ := http.NewRequest(http.MethodGet, ts.URL+signedRel, nil)
	badRangeReq.Header.Set("Range", "bytes=99999-")
	resp, err = client.Do(badRangeReq)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusRequestedRangeNotSatisfiable {
		t.Fatalf("out-of-range GET = %d, want 416", resp.StatusCode)
	}

	headReq, _ := http.NewRequest(http.MethodHead, ts.URL+signedRel, nil)
	resp, err = client.Do(headReq)
	if err != nil {
		t.Fatal(err)
	}
	headBody, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(headBody) != 0 {
		t.Fatalf("HEAD = %d (%d bytes), want 200 empty body", resp.StatusCode, len(headBody))
	}

	condReq, _ := http.NewRequest(http.MethodGet, ts.URL+signedRel, nil)
	condReq.Header.Set("If-None-Match", etag)
	resp, err = client.Do(condReq)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotModified {
		t.Fatalf("If-None-Match GET = %d, want 304", resp.StatusCode)
	}

	// 4. Tampered, expired, duplicate, and unknown query params on signed requests -> 403.
	parsedSigned, _ := url.Parse(signedRel)
	q := parsedSigned.Query()
	for name, badQuery := range map[string]string{
		"tampered sig":  "exp=" + q.Get("exp") + "&filename=" + url.QueryEscape(q.Get("filename")) + "&sig=AAAA",
		"expired":       "exp=1&sig=" + q.Get("sig"),
		"duplicate exp": parsedSigned.RawQuery + "&exp=" + q.Get("exp"),
		"duplicate sig": parsedSigned.RawQuery + "&sig=" + q.Get("sig"),
		"unknown param": parsedSigned.RawQuery + "&foo=bar",
		"tampered name": "exp=" + q.Get("exp") + "&filename=other.mp3&sig=" + q.Get("sig"),
		"missing sig":   "exp=" + q.Get("exp"),
	} {
		resp, err := client.Get(ts.URL + parsedSigned.Path + "?" + badQuery)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden || resp.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("%s = %d CC=%q, want 403 no-store", name, resp.StatusCode, resp.Header.Get("Cache-Control"))
		}
	}

	// 5. Missing file with valid signature -> 404 + no-store.
	missingURL, err := store.PresignGet(ctx, "clips/c1/missing.mp3", time.Hour, "")
	if err != nil {
		t.Fatal(err)
	}
	resp, err = client.Get(ts.URL + missingURL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("missing signed GET = %d CC=%q, want 404 no-store", resp.StatusCode, resp.Header.Get("Cache-Control"))
	}

	// 6. Traversal and encoded slash/backslash/NUL paths never succeed (never 200).
	for _, badRaw := range []string{
		"/media/clips/a%2fb.mp3",
		"/media/clips/a%5cb.mp3",
		"/media/clips/a%00.mp3",
		"/media/../etc/passwd",
		"/media/%2e%2e/etc/passwd",
		"/media/clips/..%2f..%2fetc/passwd",
	} {
		req, _ := http.NewRequest(http.MethodGet, ts.URL, nil)
		req.URL.Opaque = badRaw
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("raw path %q: %v", badRaw, err)
		}
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			t.Fatalf("bad path %q returned 200, must be rejected", badRaw)
		}
	}

	// 7. Symlink target escaping root -> 403 (never 200).
	if runtime.GOOS != "windows" {
		outside := filepath.Join(t.TempDir(), "outside.txt")
		_ = os.WriteFile(outside, []byte("secret"), 0o600)
		_ = os.Symlink(outside, filepath.Join(localDir, "clips", "c1", "sym.mp3"))
		symURL, err := store.PresignGet(ctx, "clips/c1/sym.mp3", time.Hour, "")
		if err != nil {
			t.Fatal(err)
		}
		resp, err = client.Get(ts.URL + symURL)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("symlink GET = %d, want 403", resp.StatusCode)
		}
	}

	// 8. PublicRead=true: canonical 3-segment published clips/ allowed unsigned
	// with Cache-Control: public, max-age=86400 and ignoring extraneous query params;
	// clips/archive/files/*, clips/test/*, files/ & voices/ -> 403;
	// signed HTML/SVG forced attachment+octet-stream.
	if _, err := store.Put(ctx, "clips/archive/files/f1", strings.NewReader("archived-private"), 16, "application/octet-stream"); err != nil {
		t.Fatalf("Put archived file: %v", err)
	}
	if _, err := store.Put(ctx, "clips/test/c1/audio.mp3", strings.NewReader("test-clip-audio"), 15, "audio/mpeg"); err != nil {
		t.Fatalf("Put test clip: %v", err)
	}
	if err := settings.Save(ctx, "object_storage", map[string]any{
		"provider":          biz.ObjectStorageProviderFilesystem,
		"local_public_read": true,
	}); err != nil {
		t.Fatal(err)
	}
	data.InvalidateObjectStoreCache(store)

	for _, pubURL := range []string{
		"/media/clips/c1/audio.mp3",
		"/media/clips/c1/audio.mp3?_t=123&v=1",
	} {
		resp, err = client.Get(ts.URL + pubURL)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "audio/mpeg" {
			t.Fatalf("public clip GET %s = %d ct=%q, want 200 audio/mpeg", pubURL, resp.StatusCode, resp.Header.Get("Content-Type"))
		}
		if cc := resp.Header.Get("Cache-Control"); cc != "public, max-age=86400" {
			t.Fatalf("public clip Cache-Control = %q, want public, max-age=86400", cc)
		}
		if cd := resp.Header.Get("Content-Disposition"); cd != "" {
			t.Fatalf("public clip Content-Disposition = %q, want empty (inline)", cd)
		}
	}

	for _, privPath := range []string{
		"/media/files/f1",
		"/media/files/f1?_t=123",
		"/media/voices/recordings/r1/sample.wav",
		"/media/clips/archive/files/f1",
		"/media/clips/test/c1/audio.mp3",
		"/media/clips/c1/evil.html",
		"/media/clips/c1/evil.svg",
	} {
		resp, err := client.Get(ts.URL + privPath)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("unsigned %s with PublicRead=true = %d, want 403", privPath, resp.StatusCode)
		}
	}

	for _, activeKey := range []string{"clips/c1/evil.html", "clips/c1/evil.svg"} {
		signedActive, err := store.PresignGet(ctx, activeKey, time.Hour, "")
		if err != nil {
			t.Fatalf("PresignGet(%s): %v", activeKey, err)
		}
		resp, err := client.Get(ts.URL + signedActive)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("signed GET %s = %d, want 200", activeKey, resp.StatusCode)
		}
		if ct := resp.Header.Get("Content-Type"); ct != "application/octet-stream" {
			t.Fatalf("%s Content-Type = %q, want application/octet-stream", activeKey, ct)
		}
		if cd := resp.Header.Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment") {
			t.Fatalf("%s Content-Disposition = %q, want attachment", activeKey, cd)
		}
	}

	// 9. Switching active storage to S3 immediately returns 404 on /media/* without
	// contacting the S3 endpoint or triggering bucket creation.
	var s3Hits atomic.Int32
	fakeS3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s3Hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer fakeS3.Close()
	if err := settings.Save(ctx, "object_storage", map[string]any{
		"provider":       biz.ObjectStorageProviderS3,
		"endpoint":       fakeS3.URL,
		"region":         "us-east-1",
		"bucket":         "bkt",
		"access_key":     "ak",
		"secret_key_box": box.Seal("sk"),
		"create_bucket":  true,
	}); err != nil {
		t.Fatal(err)
	}
	data.InvalidateObjectStoreCache(store)
	for _, p := range []string{"/media/clips/c1/audio.mp3", signedRel} {
		resp, err = client.Get(ts.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("GET %s when S3 is active = %d, want 404", p, resp.StatusCode)
		}
	}
	if s3Hits.Load() != 0 {
		t.Fatalf("anonymous /media/* contacted S3 endpoint %d times, want 0", s3Hits.Load())
	}
}

func TestRequestOriginFilterTrustBoundaries(t *testing.T) {
	ips, err := clientip.New([]string{"10.0.0.0/8"})
	if err != nil {
		t.Fatal(err)
	}

	var gotOrigin string
	capture := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotOrigin = biz.RequestOrigin(r.Context())
		w.WriteHeader(http.StatusOK)
	})
	filter := server.ExportRequestOriginFilterForTest(ips, false)(capture)
	secureFilter := server.ExportRequestOriginFilterForTest(ips, true)(capture)

	// 1. Direct loopback peer -> allowed.
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8000/v0/audio", nil)
	req.RemoteAddr = "127.0.0.1:54321"
	req.Host = "127.0.0.1:8000"
	filter.ServeHTTP(httptest.NewRecorder(), req)
	if gotOrigin != "http://127.0.0.1:8000" {
		t.Fatalf("loopback origin = %q, want http://127.0.0.1:8000", gotOrigin)
	}

	// 2. Direct LAN IP, domain, and bracketed IPv6 -> allowed.
	for _, tc := range []struct {
		name       string
		remoteAddr string
		host       string
		tls        bool
		useSecure  bool
		want       string
	}{
		{"LAN IPv4", "192.168.1.50:54321", "192.168.1.10:8000", false, false, "http://192.168.1.10:8000"},
		{"Direct domain HTTP", "203.0.113.5:54321", "suno.example.com", false, false, "http://suno.example.com"},
		{"Direct domain TLS", "203.0.113.5:54321", "suno.example.com:8443", true, false, "https://suno.example.com:8443"},
		{"Direct domain cookieSecure", "203.0.113.5:54321", "suno.example.com", false, true, "https://suno.example.com"},
		{"Direct IPv6", "[fd00::2]:54321", "[fd00::1]:8000", false, false, "http://[fd00::1]:8000"},
	} {
		req := httptest.NewRequest(http.MethodGet, "http://placeholder/v0/audio", nil)
		req.RemoteAddr = tc.remoteAddr
		req.Host = tc.host
		if tc.tls {
			req.TLS = &tls.ConnectionState{}
		}
		h := filter
		if tc.useSecure {
			h = secureFilter
		}
		h.ServeHTTP(httptest.NewRecorder(), req)
		if gotOrigin != tc.want {
			t.Fatalf("%s origin = %q, want %q", tc.name, gotOrigin, tc.want)
		}
	}

	// 3. Untrusted remote peer spoofing X-Forwarded-Host / X-Forwarded-Proto -> X-Forwarded-* ignored, r.Host used.
	req = httptest.NewRequest(http.MethodGet, "http://192.168.1.10:8000/v0/audio", nil)
	req.RemoteAddr = "203.0.113.5:54321"
	req.Host = "192.168.1.10:8000"
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Set("X-Forwarded-Host", "evil.com")
	filter.ServeHTTP(httptest.NewRecorder(), req)
	if gotOrigin != "http://192.168.1.10:8000" {
		t.Fatalf("untrusted peer with spoofed X-Forwarded-* = %q, want http://192.168.1.10:8000", gotOrigin)
	}

	// 4. Trusted proxy peer with real domain X-Forwarded-Host and X-Forwarded-Proto -> trusted.
	req = httptest.NewRequest(http.MethodGet, "http://internal/v0/audio", nil)
	req.RemoteAddr = "10.1.2.3:4444"
	req.Host = "internal:8000"
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Set("X-Forwarded-Host", "suno.example.com")
	filter.ServeHTTP(httptest.NewRecorder(), req)
	if gotOrigin != "https://suno.example.com" {
		t.Fatalf("trusted proxy domain origin = %q, want https://suno.example.com", gotOrigin)
	}

	// 5. Trusted proxy peer omitting X-Forwarded-Host falls back to r.Host.
	req = httptest.NewRequest(http.MethodGet, "http://suno.example.com:8443/v0/audio", nil)
	req.RemoteAddr = "10.1.2.3:4444"
	req.Host = "suno.example.com:8443"
	req.Header.Set("X-Forwarded-Proto", "https")
	filter.ServeHTTP(httptest.NewRecorder(), req)
	if gotOrigin != "https://suno.example.com:8443" {
		t.Fatalf("trusted proxy fallback r.Host = %q, want https://suno.example.com:8443", gotOrigin)
	}

	// 6. Trusted proxy peer with multi-value X-Forwarded-Proto or X-Forwarded-Host -> rejected.
	req = httptest.NewRequest(http.MethodGet, "http://localhost:8000/v0/audio", nil)
	req.RemoteAddr = "10.1.2.3:4444"
	req.Header.Set("X-Forwarded-Proto", "https, http")
	req.Header.Set("X-Forwarded-Host", "suno.example.com")
	filter.ServeHTTP(httptest.NewRecorder(), req)
	if gotOrigin != "" {
		t.Fatalf("multi-value comma X-Forwarded-Proto = %q, want empty", gotOrigin)
	}
	req = httptest.NewRequest(http.MethodGet, "http://localhost:8000/v0/audio", nil)
	req.RemoteAddr = "10.1.2.3:4444"
	req.Header.Add("X-Forwarded-Proto", "https")
	req.Header.Add("X-Forwarded-Proto", "http")
	req.Header.Set("X-Forwarded-Host", "suno.example.com")
	filter.ServeHTTP(httptest.NewRecorder(), req)
	if gotOrigin != "" {
		t.Fatalf("duplicate X-Forwarded-Proto = %q, want empty", gotOrigin)
	}
	req = httptest.NewRequest(http.MethodGet, "http://localhost:8000/v0/audio", nil)
	req.RemoteAddr = "10.1.2.3:4444"
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Add("X-Forwarded-Host", "a.example.com")
	req.Header.Add("X-Forwarded-Host", "b.example.com")
	filter.ServeHTTP(httptest.NewRecorder(), req)
	if gotOrigin != "" {
		t.Fatalf("duplicate X-Forwarded-Host = %q, want empty", gotOrigin)
	}
	req = httptest.NewRequest(http.MethodGet, "http://localhost:8000/v0/audio", nil)
	req.RemoteAddr = "10.1.2.3:4444"
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Set("X-Forwarded-Host", "a.example.com, b.example.com")
	filter.ServeHTTP(httptest.NewRecorder(), req)
	if gotOrigin != "" {
		t.Fatalf("comma-separated X-Forwarded-Host = %q, want empty", gotOrigin)
	}

	// 7. Malformed hosts (path, userinfo, whitespace/CRLF, invalid port, empty) -> rejected.
	for _, badHost := range []string{
		"",
		"localhost/inject",
		"user@suno.example.com",
		"suno.example.com:0",
		"suno.example.com:65536",
		"suno.example.com:080",
		"suno.example.com:",
		"suno.example.com\r\nX-Evil: 1",
		"bad host.com",
		".leading.dot",
		"trailing.dot.",
		"double..dot.com",
	} {
		req = httptest.NewRequest(http.MethodGet, "http://internal/v0/audio", nil)
		req.RemoteAddr = "10.1.2.3:4444"
		req.Header.Set("X-Forwarded-Proto", "https")
		req.Header.Set("X-Forwarded-Host", badHost)
		filter.ServeHTTP(httptest.NewRecorder(), req)
		if gotOrigin != "" {
			t.Fatalf("malformed host %q = %q, want empty", badHost, gotOrigin)
		}
	}
}
