package data

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/qiniu/go-sdk/v7/storagev2/region"
)

func TestObjectStoragePublicReadURLs(t *testing.T) {
	ctx := context.Background()

	t.Run("configFingerprint changes when PublicRead toggles", func(t *testing.T) {
		base := biz.ObjectStorageConfig{
			Provider:       biz.ObjectStorageProviderQiniuKodo,
			PublicEndpoint: "https://cdn.example.com",
			Bucket:         "bkt",
			AccessKey:      "ak",
			SecretKey:      "sk",
		}
		pub := base
		pub.PublicRead = true
		if configFingerprintWithLocal(base, "") == configFingerprintWithLocal(pub, "") {
			t.Fatal("configFingerprintWithLocal must change when PublicRead toggles")
		}
	})

	t.Run("s3 public URLs across topologies", func(t *testing.T) {
		for _, tc := range []struct {
			name           string
			endpoint       string
			publicEndpoint string
			bucketLookup   string
			keyPrefix      string
			want           string
		}{
			{
				name:           "R2 or CDN custom domain",
				endpoint:       "https://acct.r2.cloudflarestorage.com",
				publicEndpoint: "https://files.example.com",
				bucketLookup:   "auto",
				keyPrefix:      "suno",
				want:           "https://files.example.com/suno/clips/c1/audio.mp3",
			},
			{
				name:         "AWS S3 auto direct uses virtual-host",
				endpoint:     "https://s3.us-east-1.amazonaws.com",
				bucketLookup: "auto",
				want:         "https://my-bucket.s3.us-east-1.amazonaws.com/clips/c1/audio.mp3",
			},
			{
				name:         "AWS S3 dns direct",
				endpoint:     "https://s3.us-east-1.amazonaws.com",
				bucketLookup: "dns",
				want:         "https://my-bucket.s3.us-east-1.amazonaws.com/clips/c1/audio.mp3",
			},
			{
				name:           "Aliyun OSS internal and public endpoint dns",
				endpoint:       "https://oss-cn-hangzhou-internal.aliyuncs.com",
				publicEndpoint: "https://oss-cn-hangzhou.aliyuncs.com",
				bucketLookup:   "dns",
				want:           "https://my-bucket.oss-cn-hangzhou.aliyuncs.com/clips/c1/audio.mp3",
			},
			{
				name:           "Aliyun OSS bucket-prefixed public endpoint auto avoids duplicate bucket",
				endpoint:       "https://oss-cn-hangzhou-internal.aliyuncs.com",
				publicEndpoint: "https://my-bucket.oss-cn-hangzhou.aliyuncs.com",
				bucketLookup:   "auto",
				want:           "https://my-bucket.oss-cn-hangzhou.aliyuncs.com/clips/c1/audio.mp3",
			},
			{
				name:         "AWS S3 bucket-prefixed endpoint auto avoids duplicate bucket",
				endpoint:     "https://my-bucket.s3.us-east-1.amazonaws.com",
				bucketLookup: "auto",
				want:         "https://my-bucket.s3.us-east-1.amazonaws.com/clips/c1/audio.mp3",
			},
			{
				name:         "MinIO auto direct uses path",
				endpoint:     "http://127.0.0.1:29000",
				bucketLookup: "auto",
				want:         "http://127.0.0.1:29000/my-bucket/clips/c1/audio.mp3",
			},
			{
				name:         "MinIO path direct",
				endpoint:     "http://127.0.0.1:29000",
				bucketLookup: "path",
				want:         "http://127.0.0.1:29000/my-bucket/clips/c1/audio.mp3",
			},
			{
				name:           "MinIO behind public proxy path",
				endpoint:       "http://rustfs:9000",
				publicEndpoint: "https://s3.example.com",
				bucketLookup:   "path",
				want:           "https://s3.example.com/my-bucket/clips/c1/audio.mp3",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				b, err := buildS3Backend(ctx, biz.ObjectStorageConfig{
					Provider:       biz.ObjectStorageProviderS3,
					Endpoint:       tc.endpoint,
					PublicEndpoint: tc.publicEndpoint,
					Region:         "us-east-1",
					Bucket:         "my-bucket",
					AccessKey:      "ak",
					SecretKey:      "sk",
					BucketLookup:   tc.bucketLookup,
					KeyPrefix:      tc.keyPrefix,
					PublicRead:     true,
				}, false)
				if err != nil {
					t.Fatalf("buildS3Backend: %v", err)
				}
				got, err := b.PresignGet(ctx, "clips/c1/audio.mp3", time.Hour, "Song.mp3")
				if err != nil {
					t.Fatalf("PresignGet: %v", err)
				}
				if got != tc.want {
					t.Fatalf("PresignGet = %q, want %q", got, tc.want)
				}
			})
		}
	})

	t.Run("ucloud_us3 public URLs", func(t *testing.T) {
		b, err := buildUCloudUS3Backend(biz.ObjectStorageConfig{
			Provider:       biz.ObjectStorageProviderUCloudUS3,
			Endpoint:       "https://my-bucket.internal-us-ca.ufileos.com",
			PublicEndpoint: "https://cdn.example.com",
			Bucket:         "my-bucket",
			AccessKey:      "ak",
			SecretKey:      "sk",
			KeyPrefix:      "suno",
			PublicRead:     true,
		})
		if err != nil {
			t.Fatalf("buildUCloudUS3Backend: %v", err)
		}
		got, err := b.PresignGet(ctx, "clips/c1/audio.mp3", time.Hour, "")
		if err != nil || got != "https://cdn.example.com/suno/clips/c1/audio.mp3" {
			t.Fatalf("PresignGet no filename = (%q, %v)", got, err)
		}
		gotNamed, err := b.PresignGet(ctx, "clips/c1/audio.mp3", time.Hour, "My Song.mp3")
		if err != nil || !strings.HasPrefix(gotNamed, "https://cdn.example.com/suno/clips/c1/audio.mp3?ufileattname=") || strings.Contains(gotNamed, "Signature=") {
			t.Fatalf("PresignGet with filename = (%q, %v)", gotNamed, err)
		}
	})

	t.Run("qiniu_kodo public URLs and Test rejects private bucket", func(t *testing.T) {
		var uploaded map[string][]byte
		uploaded = map[string][]byte{}
		privateStatus := 0

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Reqid", "pub-req-1")
			switch {
			case r.URL.Path == "/v4/query":
				host := strings.TrimPrefix(r.Host, "http://")
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"hosts": []map[string]any{{
						"region": "z0",
						"ttl":    3600,
						"up":     map[string]any{"domains": []string{host}},
						"rs":     map[string]any{"domains": []string{host}},
						"rsf":    map[string]any{"domains": []string{host}},
					}},
				})
			case r.URL.Path == "/list":
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{}})
			case r.Method == http.MethodPost && r.URL.Path == "/":
				mr, err := r.MultipartReader()
				if err != nil {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				var key string
				var body []byte
				for {
					p, err := mr.NextPart()
					if err != nil {
						break
					}
					raw := make([]byte, 0, 128)
					buf := make([]byte, 128)
					for {
						n, rerr := p.Read(buf)
						if n > 0 {
							raw = append(raw, buf[:n]...)
						}
						if rerr != nil {
							break
						}
					}
					switch p.FormName() {
					case "key":
						key = string(raw)
					case "file":
						body = raw
					}
				}
				uploaded[key] = body
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]string{"hash": "h1", "key": key})
			case strings.HasPrefix(r.URL.Path, "/delete/"):
				w.WriteHeader(http.StatusOK)
			case r.Method == http.MethodGet:
				if r.URL.Query().Get("token") != "" || r.URL.Query().Get("e") != "" {
					t.Errorf("publicRead must not send token/e query params: %s", r.URL.RawQuery)
				}
				if privateStatus != 0 {
					w.WriteHeader(privateStatus)
					_, _ = w.Write([]byte(`{"error":"download token not specified"}`))
					return
				}
				key := strings.TrimPrefix(r.URL.Path, "/")
				_, _ = w.Write(uploaded[key])
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()

		b, err := newQiniuKodoBackend(biz.ObjectStorageConfig{
			Provider:       biz.ObjectStorageProviderQiniuKodo,
			PublicEndpoint: srv.URL,
			Bucket:         "qiniu-pub",
			AccessKey:      "ak",
			SecretKey:      "sk",
			PublicRead:     true,
		}, qiniuBackendOptions{
			ucHosts:             region.Endpoints{Preferred: []string{srv.URL}},
			useInsecureProtocol: true,
			regionCachePath:     filepath.Join(t.TempDir(), "uc.cache.json"),
		})
		if err != nil {
			t.Fatalf("newQiniuKodoBackend: %v", err)
		}

		u, err := b.PresignGet(ctx, "clips/c1/audio.mp3", time.Hour, "")
		if err != nil || u != srv.URL+"/clips/c1/audio.mp3" {
			t.Fatalf("PresignGet = (%q, %v)", u, err)
		}
		uNamed, err := b.PresignGet(ctx, "clips/c1/audio.mp3", time.Hour, "My Song.mp3")
		if err != nil || uNamed != srv.URL+"/clips/c1/audio.mp3?attname=My%20Song.mp3" {
			t.Fatalf("PresignGet named = (%q, %v)", uNamed, err)
		}

		exists, err := b.Test(ctx)
		if err != nil || !exists {
			t.Fatalf("Test on public bucket = (%v, %v), want (true, nil)", exists, err)
		}

		for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
			privateStatus = status
			_, err = b.Test(ctx)
			if !errors.Is(err, biz.ErrObjectStorageAccessDenied) {
				t.Fatalf("Test on private bucket (HTTP %d) with publicRead=true = %v, want ErrObjectStorageAccessDenied", status, err)
			}
		}
	})

	t.Run("s3 Test verifies public read probe (200 ok, 403 denied, 404 bad lookup)", func(t *testing.T) {
		var (
			mu         sync.Mutex
			objects    = map[string][]byte{}
			anonStatus = http.StatusOK
		)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			switch r.Method {
			case http.MethodHead:
				w.WriteHeader(http.StatusOK)
			case http.MethodPut:
				data, _ := io.ReadAll(r.Body)
				// minio-go uses STREAMING-AWS4-HMAC-SHA256-PAYLOAD chunk framing on HTTP PUT.
				if strings.HasPrefix(r.Header.Get("X-Amz-Content-Sha256"), "STREAMING-") {
					if i := strings.Index(string(data), "\r\n"); i >= 0 {
						rest := data[i+2:]
						if j := strings.Index(string(rest), "\r\n"); j >= 0 {
							data = rest[:j]
						}
					}
				}
				objects[r.URL.Path] = data
				w.Header().Set("ETag", `"etag1"`)
				w.WriteHeader(http.StatusOK)
			case http.MethodDelete:
				delete(objects, r.URL.Path)
				w.WriteHeader(http.StatusNoContent)
			case http.MethodGet:
				if r.Header.Get("Authorization") != "" || r.URL.Query().Get("X-Amz-Signature") != "" {
					t.Errorf("public read probe must be anonymous, got auth=%q query=%q", r.Header.Get("Authorization"), r.URL.RawQuery)
				}
				if anonStatus != http.StatusOK {
					w.WriteHeader(anonStatus)
					return
				}
				data, ok := objects[r.URL.Path]
				if !ok {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				_, _ = w.Write(data)
			default:
				w.WriteHeader(http.StatusMethodNotAllowed)
			}
		}))
		defer srv.Close()

		b, err := buildS3Backend(ctx, biz.ObjectStorageConfig{
			Provider:     biz.ObjectStorageProviderS3,
			Endpoint:     srv.URL,
			Region:       "us-east-1",
			Bucket:       "my-bucket",
			AccessKey:    "ak",
			SecretKey:    "sk",
			BucketLookup: "path",
			PublicRead:   true,
		}, false)
		if err != nil {
			t.Fatalf("buildS3Backend: %v", err)
		}

		if exists, err := b.Test(ctx); err != nil || !exists {
			t.Fatalf("S3 Test(public ok) = (%v, %v); want (true, nil)", exists, err)
		}
		mu.Lock()
		remaining := len(objects)
		mu.Unlock()
		if remaining != 0 {
			t.Fatalf("probe object was not cleaned up: %d left", remaining)
		}

		mu.Lock()
		anonStatus = http.StatusForbidden
		mu.Unlock()
		if _, err := b.Test(ctx); !errors.Is(err, biz.ErrObjectStorageAccessDenied) {
			t.Fatalf("S3 Test(private 403) = %v; want ErrObjectStorageAccessDenied", err)
		}

		mu.Lock()
		anonStatus = http.StatusNotFound
		mu.Unlock()
		if _, err := b.Test(ctx); !errors.Is(err, biz.ErrObjectStorageInvalidConfig) {
			t.Fatalf("S3 Test(wrong path 404) = %v; want ErrObjectStorageInvalidConfig", err)
		}
	})

	t.Run("ucloud_us3 Test verifies public read probe", func(t *testing.T) {
		var (
			mu         sync.Mutex
			objects    = map[string][]byte{}
			anonStatus = http.StatusOK
		)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			switch {
			case r.Method == http.MethodGet && r.URL.RawQuery == "list&limit=1":
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"DataSet":[]}`))
			case r.Method == http.MethodPut:
				data, _ := io.ReadAll(r.Body)
				objects[r.URL.Path] = data
				w.Header().Set("ETag", `"u1"`)
				w.WriteHeader(http.StatusOK)
			case r.Method == http.MethodDelete:
				delete(objects, r.URL.Path)
				w.WriteHeader(http.StatusNoContent)
			case r.Method == http.MethodGet:
				if r.Header.Get("Authorization") != "" || r.URL.Query().Get("Signature") != "" {
					t.Errorf("ucloud public read probe must be anonymous")
				}
				if anonStatus != http.StatusOK {
					w.WriteHeader(anonStatus)
					return
				}
				data, ok := objects[r.URL.Path]
				if !ok {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				_, _ = w.Write(data)
			default:
				w.WriteHeader(http.StatusMethodNotAllowed)
			}
		}))
		defer srv.Close()

		b, err := buildUCloudUS3Backend(biz.ObjectStorageConfig{
			Provider:       biz.ObjectStorageProviderUCloudUS3,
			Endpoint:       srv.URL,
			PublicEndpoint: srv.URL,
			Bucket:         "my-bucket",
			AccessKey:      "ak",
			SecretKey:      "sk",
			PublicRead:     true,
		})
		if err != nil {
			t.Fatalf("buildUCloudUS3Backend: %v", err)
		}
		if exists, err := b.Test(ctx); err != nil || !exists {
			t.Fatalf("US3 Test(public ok) = (%v, %v); want (true, nil)", exists, err)
		}
		mu.Lock()
		anonStatus = http.StatusForbidden
		mu.Unlock()
		if _, err := b.Test(ctx); !errors.Is(err, biz.ErrObjectStorageAccessDenied) {
			t.Fatalf("US3 Test(private 403) = %v; want ErrObjectStorageAccessDenied", err)
		}
	})

	t.Run("objectStore.DownloadURL omits ExpiresAt when publicRead is true", func(t *testing.T) {
		pubBackend, err := buildS3Backend(ctx, biz.ObjectStorageConfig{
			Provider:       biz.ObjectStorageProviderS3,
			Endpoint:       "https://acct.r2.cloudflarestorage.com",
			PublicEndpoint: "https://files.example.com",
			Region:         "auto",
			Bucket:         "my-bucket",
			AccessKey:      "ak",
			SecretKey:      "sk",
			PublicRead:     true,
		}, false)
		if err != nil {
			t.Fatalf("buildS3Backend(public): %v", err)
		}
		pubStore := &objectStore{staticBackend: pubBackend}
		dl, err := pubStore.DownloadURL(ctx, "clips/c1/audio.mp3", time.Hour, "Song.mp3")
		if err != nil || dl.URL != "https://files.example.com/clips/c1/audio.mp3" || dl.ExpiresAt != nil {
			t.Fatalf("DownloadURL(public) = (%+v, %v); want permanent URL with nil ExpiresAt", dl, err)
		}

		privBackend, err := buildS3Backend(ctx, biz.ObjectStorageConfig{
			Provider:   biz.ObjectStorageProviderS3,
			Endpoint:   "http://127.0.0.1:29000",
			Region:     "us-east-1",
			Bucket:     "my-bucket",
			AccessKey:  "ak",
			SecretKey:  "sk",
			PublicRead: false,
		}, false)
		if err != nil {
			t.Fatalf("buildS3Backend(private): %v", err)
		}
		privStore := &objectStore{staticBackend: privBackend}
		dlPriv, err := privStore.DownloadURL(ctx, "clips/c1/audio.mp3", time.Hour, "Song.mp3")
		if err != nil || dlPriv.URL == "" || dlPriv.ExpiresAt == nil {
			t.Fatalf("DownloadURL(private) = (%+v, %v); want signed URL with non-nil ExpiresAt", dlPriv, err)
		}
	})
}
