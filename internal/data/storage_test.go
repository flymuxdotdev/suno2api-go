package data

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
)

func TestObjectStoreRoundTrip(t *testing.T) {
	requireIntegration(t)
	ctx := context.Background()
	fb, err := buildS3Backend(ctx, devObjectStorageConfig(), true)
	if err != nil {
		t.Fatal(err)
	}
	store := &objectStore{staticBackend: fb}
	key := "it/" + time.Now().Format("150405.000000000") + ".txt"
	t.Cleanup(func() { _ = store.Delete(ctx, key) })

	if _, err := store.Put(ctx, key, strings.NewReader("hello"), 5, "text/plain"); err != nil {
		t.Fatal(err)
	}
	info, err := store.Stat(ctx, key)
	if err != nil || info.Size != 5 || info.ContentType != "text/plain" {
		t.Fatalf("Stat = %+v, %v; want 5 bytes of text/plain", info, err)
	}

	r, err := store.Open(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(r)
	r.Close()
	if string(body) != "hello" {
		t.Fatalf("Open read %q, want hello", body)
	}

	// A presigned URL works without credentials and names the download.
	u, err := store.PresignGet(ctx, key, time.Minute, "报告.txt")
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(got) != "hello" {
		t.Fatalf("presigned GET = %d %q, want 200 hello", resp.StatusCode, got)
	}
	if cd := resp.Header.Get("Content-Disposition"); !strings.Contains(cd, "filename*=utf-8''") {
		t.Errorf("Content-Disposition = %q, want an RFC 2231 filename", cd)
	}

	// Uploads arrive as a stream of unknown length.
	if _, err := store.Put(ctx, key, iotest.OneByteReader(strings.NewReader("replaced")), -1, "application/octet-stream"); err != nil {
		t.Fatalf("Put of unknown size: %v", err)
	}
	if info, err := store.Stat(ctx, key); err != nil || info.Size != int64(len("replaced")) {
		t.Fatalf("after a Put of unknown size Stat = %+v, %v", info, err)
	}

	if err := store.Delete(ctx, key); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Stat(ctx, key); !errors.Is(err, biz.ErrObjectNotFound) {
		t.Fatalf("Stat after Delete = %v, want ErrObjectNotFound", err)
	}
	if _, err := store.Open(ctx, key); !errors.Is(err, biz.ErrObjectNotFound) {
		t.Fatalf("Open after Delete = %v, want ErrObjectNotFound", err)
	}
}

func TestS3BackendKeyValidation(t *testing.T) {
	b := &s3Backend{prefix: "clips/media"}
	for _, valid := range []struct {
		in   string
		want string
	}{
		{"a/b.mp3", "clips/media/a/b.mp3"},
		{"voices/recordings/rec-1/sample.wav", "clips/media/voices/recordings/rec-1/sample.wav"},
	} {
		got, err := b.key(valid.in)
		if err != nil || got != valid.want {
			t.Errorf("b.key(%q) = (%q, %v), want (%q, nil)", valid.in, got, err, valid.want)
		}
	}
	for _, bad := range []string{
		"",
		"/",
		"/etc/passwd",
		"../secret.wav",
		"a/../../secret.wav",
		"a/../b",
		".",
		"a\\b.wav",
		"a\x00b.wav",
	} {
		if got, err := b.key(bad); err == nil {
			t.Errorf("b.key(%q) = %q, nil; want error", bad, got)
		}
	}

	// Empty prefix still rejects traversal and accepts normal relative keys.
	noPrefix := &s3Backend{}
	if got, err := noPrefix.key("a/b.wav"); err != nil || got != "a/b.wav" {
		t.Errorf("noPrefix.key = (%q, %v), want (a/b.wav, nil)", got, err)
	}
	if _, err := noPrefix.key("../escape"); err == nil {
		t.Error("noPrefix.key accepted traversal")
	}
}

func TestNewMinioFromConfigRejectsUnsafeEndpoint(t *testing.T) {
	baseCfg := biz.ObjectStorageConfig{
		Region:       "us-east-1",
		Bucket:       "suno-media",
		AccessKey:    "ak",
		SecretKey:    "sk",
		BucketLookup: "path",
	}
	for _, bad := range []string{
		"http://user:pass@127.0.0.1:9000",
		"https://s3.example.com/subpath",
		"https://s3.example.com?foo=bar",
		"https://s3.example.com#frag",
		"ftp://s3.example.com",
	} {
		if _, err := newMinioFromConfig(bad, baseCfg); err == nil {
			t.Errorf("newMinioFromConfig(%q) succeeded, want error", bad)
		}
	}
	for _, okURL := range []string{
		"https://s3.example.com",
		"https://s3.example.com/",
		"http://127.0.0.1:9000/",
	} {
		if _, err := newMinioFromConfig(okURL, baseCfg); err != nil {
			t.Errorf("newMinioFromConfig(%q) failed: %v", okURL, err)
		}
	}
}

// A prefix is read the way path.Join reads it: "./suno", "suno//media" and
// "." used to refuse every key as escaping the prefix.
func TestS3BackendKeyCleansThePrefix(t *testing.T) {
	for prefix, want := range map[string]string{
		"./suno":       "suno/clips/abc/audio.mp3",
		"suno//media":  "suno/media/clips/abc/audio.mp3",
		"a/./b":        "a/b/clips/abc/audio.mp3",
		".":            "clips/abc/audio.mp3",
		"/suno/":       "suno/clips/abc/audio.mp3",
		" suno/media ": "suno/media/clips/abc/audio.mp3",
	} {
		got, err := (&s3Backend{prefix: prefix}).key("clips/abc/audio.mp3")
		if err != nil || got != want {
			t.Errorf("prefix %q: key = %q, %v; want %q", prefix, got, err, want)
		}
	}
}

func TestCloudflareR2PrivatePresignIgnoresPublicEndpoint(t *testing.T) {
	ctx := context.Background()

	for _, tc := range []struct {
		name           string
		cfg            biz.ObjectStorageConfig
		wantHost       string
		wantPathPrefix string
		wantRegion     string
	}{
		{
			name: "cloudflare_r2 with r2.dev public endpoint signs against S3 API endpoint",
			cfg: biz.ObjectStorageConfig{
				Provider:       biz.ObjectStorageProviderCloudflareR2,
				Endpoint:       "0123456789abcdef0123456789abcdef",
				PublicEndpoint: "https://pub-deadbeef.r2.dev",
				Region:         "us-east-1", // must be overridden to auto
				Bucket:         "suno-media",
				AccessKey:      "r2-ak",
				SecretKey:      "r2-sk",
				BucketLookup:   "dns", // must be overridden to path
				KeyPrefix:      "prod",
				CreateBucket:   true, // must be overridden to false
				PublicRead:     false,
			},
			wantHost:       "0123456789abcdef0123456789abcdef.r2.cloudflarestorage.com",
			wantPathPrefix: "/suno-media/prod/clips/c1/audio.mp3",
			wantRegion:     "auto",
		},
		{
			name: "cloudflare_r2 jurisdictional EU endpoint with custom public domain signs against EU API endpoint",
			cfg: biz.ObjectStorageConfig{
				Provider:       biz.ObjectStorageProviderCloudflareR2,
				Endpoint:       "https://0123456789abcdef0123456789abcdef.eu.r2.cloudflarestorage.com",
				PublicEndpoint: "https://media.example.com",
				Bucket:         "suno-eu",
				AccessKey:      "r2-ak",
				SecretKey:      "r2-sk",
				PublicRead:     false,
			},
			wantHost:       "0123456789abcdef0123456789abcdef.eu.r2.cloudflarestorage.com",
			wantPathPrefix: "/suno-eu/clips/c1/audio.mp3",
			wantRegion:     "auto",
		},
		{
			name: "generic s3 with r2.cloudflarestorage.com endpoint ignores custom public_endpoint on private presign",
			cfg: biz.ObjectStorageConfig{
				Provider:       biz.ObjectStorageProviderS3,
				Endpoint:       "https://acct123.r2.cloudflarestorage.com",
				PublicEndpoint: "https://files.example.com",
				Region:         "auto",
				Bucket:         "suno-media",
				AccessKey:      "r2-ak",
				SecretKey:      "r2-sk",
				BucketLookup:   "path",
				PublicRead:     false,
			},
			wantHost:       "acct123.r2.cloudflarestorage.com",
			wantPathPrefix: "/suno-media/clips/c1/audio.mp3",
			wantRegion:     "auto",
		},
		{
			name: "generic s3 with r2.dev public_endpoint ignores r2.dev on private presign",
			cfg: biz.ObjectStorageConfig{
				Provider:       biz.ObjectStorageProviderS3,
				Endpoint:       "https://s3-origin.example.com",
				PublicEndpoint: "https://pub-12345.r2.dev",
				Region:         "auto",
				Bucket:         "suno-media",
				AccessKey:      "ak",
				SecretKey:      "sk",
				BucketLookup:   "path",
				PublicRead:     false,
			},
			wantHost:       "s3-origin.example.com",
			wantPathPrefix: "/suno-media/clips/c1/audio.mp3",
			wantRegion:     "auto",
		},
		{
			name: "generic s3 behind non-R2 reverse proxy still signs against public_endpoint",
			cfg: biz.ObjectStorageConfig{
				Provider:       biz.ObjectStorageProviderS3,
				Endpoint:       "http://rustfs:9000",
				PublicEndpoint: "https://s3-public.example.com",
				Region:         "us-east-1",
				Bucket:         "suno-media",
				AccessKey:      "ak",
				SecretKey:      "sk",
				BucketLookup:   "path",
				PublicRead:     false,
			},
			wantHost:       "s3-public.example.com",
			wantPathPrefix: "/suno-media/clips/c1/audio.mp3",
			wantRegion:     "us-east-1",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, err := buildStorageBackend(ctx, tc.cfg, false, LocalStorageOptions{})
			if err != nil {
				t.Fatalf("buildStorageBackend: %v", err)
			}
			store := &objectStore{staticBackend: b}
			dl, err := store.DownloadURL(ctx, "clips/c1/audio.mp3", time.Hour, "My Song.mp3")
			if err != nil {
				t.Fatalf("DownloadURL: %v", err)
			}
			if dl.ExpiresAt == nil {
				t.Fatalf("private DownloadURL returned nil ExpiresAt: %+v", dl)
			}
			u, err := url.Parse(dl.URL)
			if err != nil {
				t.Fatalf("url.Parse(%q): %v", dl.URL, err)
			}
			if u.Host != tc.wantHost {
				t.Fatalf("presigned host = %q, want %q (full URL: %s)", u.Host, tc.wantHost, dl.URL)
			}
			if u.Path != tc.wantPathPrefix {
				t.Fatalf("presigned path = %q, want %q", u.Path, tc.wantPathPrefix)
			}
			q := u.Query()
			if q.Get("X-Amz-Signature") == "" {
				t.Fatalf("missing X-Amz-Signature in %s", dl.URL)
			}
			wantCredScope := "/" + tc.wantRegion + "/s3/aws4_request"
			if cred := q.Get("X-Amz-Credential"); !strings.Contains(cred, wantCredScope) {
				t.Fatalf("X-Amz-Credential = %q, want scope containing %q", cred, wantCredScope)
			}
			if cd := q.Get("response-content-disposition"); !strings.Contains(cd, "My Song.mp3") {
				t.Fatalf("response-content-disposition = %q, want filename", cd)
			}
		})
	}
}

func TestCloudflareR2ConnectivityNeverCreatesBucket(t *testing.T) {
	ctx := context.Background()
	var (
		mu          sync.Mutex
		requests    []string
		headStatus  = http.StatusOK
		seenAuthHdr string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		requests = append(requests, r.Method+" "+r.URL.Path)
		if r.Method == http.MethodHead {
			seenAuthHdr = r.Header.Get("Authorization")
			w.WriteHeader(headStatus)
			return
		}
		// Bucket creation (PUT /<bucket>) must never be called for cloudflare_r2.
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()

	tester := NewObjectStorageTester(LocalStorageOptions{})
	cfg := biz.ObjectStorageConfig{
		Provider:     biz.ObjectStorageProviderCloudflareR2,
		Endpoint:     srv.URL,
		Region:       "us-east-1", // must be forced to auto
		Bucket:       "r2-bucket",
		AccessKey:    "r2-ak",
		SecretKey:    "r2-sk",
		BucketLookup: "dns", // must be forced to path
		CreateBucket: true,  // must be forced to false
		PublicRead:   false,
	}

	exists, err := tester.Test(ctx, cfg)
	if err != nil || !exists {
		t.Fatalf("Test(existing bucket) = (%v, %v), want (true, nil)", exists, err)
	}
	mu.Lock()
	gotReqs := append([]string(nil), requests...)
	gotAuth := seenAuthHdr
	requests = nil
	headStatus = http.StatusNotFound
	mu.Unlock()

	if len(gotReqs) != 1 || gotReqs[0] != "HEAD /r2-bucket/" {
		t.Fatalf("requests = %v, want [HEAD /r2-bucket/]", gotReqs)
	}
	if !strings.Contains(gotAuth, "/auto/s3/aws4_request") {
		t.Fatalf("Authorization = %q, want region=auto scope", gotAuth)
	}

	// Missing bucket returns (false, nil) without calling PUT /r2-bucket (MakeBucket),
	// even if buildStorageBackend is invoked with ensureBucket=true.
	b, err := buildStorageBackend(ctx, cfg, true, LocalStorageOptions{})
	if err != nil {
		t.Fatalf("buildStorageBackend(cloudflare_r2, ensureBucket=true) failed: %v", err)
	}
	exists, err = b.Test(ctx)
	if err != nil || exists {
		t.Fatalf("Test(missing bucket) = (%v, %v), want (false, nil)", exists, err)
	}
	mu.Lock()
	gotMissingReqs := append([]string(nil), requests...)
	mu.Unlock()
	for _, req := range gotMissingReqs {
		if strings.HasPrefix(req, "PUT ") {
			t.Fatalf("cloudflare_r2 unexpectedly called bucket creation: %v", gotMissingReqs)
		}
	}
}
