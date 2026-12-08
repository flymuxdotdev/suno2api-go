package data

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/qiniu/go-sdk/v7/storagev2/region"
)

func verifyQiniuDownloadURL(t *testing.T, rawURL, ak, sk string) {
	t.Helper()
	idx := strings.LastIndex(rawURL, "&token=")
	if idx < 0 {
		t.Fatalf("download URL %q missing trailing &token=", rawURL)
	}
	unsigned := rawURL[:idx]
	gotToken := rawURL[idx+len("&token="):]
	if strings.Contains(gotToken, "&") {
		t.Fatalf("token must be the last query parameter in %q", rawURL)
	}
	mac := hmac.New(sha1.New, []byte(sk))
	_, _ = mac.Write([]byte(unsigned))
	wantToken := ak + ":" + base64.URLEncoding.EncodeToString(mac.Sum(nil))
	if gotToken != wantToken {
		t.Fatalf("download token = %q, want %q (unsigned=%q)", gotToken, wantToken, unsigned)
	}
}

func verifyQiniuUploadTokenPolicy(t *testing.T, token, ak, sk, wantBucket, wantKey string) {
	t.Helper()
	parts := strings.Split(token, ":")
	if len(parts) != 3 {
		t.Fatalf("upload token %q has %d parts, want 3", token, len(parts))
	}
	if parts[0] != ak {
		t.Fatalf("upload token ak = %q, want %q", parts[0], ak)
	}
	mac := hmac.New(sha1.New, []byte(sk))
	_, _ = mac.Write([]byte(parts[2]))
	wantSign := base64.URLEncoding.EncodeToString(mac.Sum(nil))
	if parts[1] != wantSign {
		t.Fatalf("upload token sign = %q, want %q", parts[1], wantSign)
	}
	rawPolicy, err := base64.URLEncoding.DecodeString(parts[2])
	if err != nil {
		t.Fatalf("decode upload policy: %v", err)
	}
	var policy struct {
		Scope      string `json:"scope"`
		Deadline   int64  `json:"deadline"`
		InsertOnly int    `json:"insertOnly"`
	}
	if err := json.Unmarshal(rawPolicy, &policy); err != nil {
		t.Fatalf("unmarshal upload policy: %v", err)
	}
	wantScope := wantBucket + ":" + wantKey
	if policy.Scope != wantScope || policy.InsertOnly != 0 || policy.Deadline <= 0 {
		t.Fatalf("unexpected upload policy: %+v (want scope=%q, insertOnly=0)", policy, wantScope)
	}
}

func TestQiniuKodoBackendRoundTripAndMultipart(t *testing.T) {
	const (
		bucket = "qiniu-bucket"
		prefix = "suno2api"
		ak     = "qiniu_ak_123"
		sk     = "qiniu_sk_456"
	)

	var (
		mu             sync.Mutex
		objects        = map[string][]byte{}
		ctypes         = map[string]string{}
		parts          = map[int][]byte{}
		formUploads    int
		multipartInits int
		originGets     int
		cdnGets        int
		putTime100     = time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC).UnixNano() / 100
	)

	// Upload-only server: accepts POST/PUT uploads, rejects GET (just like real Qiniu up-*.qiniup.com).
	upSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("X-Reqid", "up-req-1")

		if r.Method == http.MethodGet {
			t.Errorf("upload host must never receive GET requests: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"no such domain"}`))
			return
		}

		// Form upload: POST /
		if r.Method == http.MethodPost && r.URL.Path == "/" {
			formUploads++
			mr, err := r.MultipartReader()
			if err != nil {
				t.Errorf("MultipartReader: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			var token, key, ct string
			var fileData []byte
			for {
				p, err := mr.NextPart()
				if errors.Is(err, io.EOF) {
					break
				}
				if err != nil {
					t.Errorf("NextPart: %v", err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				b, _ := io.ReadAll(p)
				switch p.FormName() {
				case "token":
					token = string(b)
				case "key":
					key = string(b)
				case "file":
					ct = p.Header.Get("Content-Type")
					fileData = b
				}
			}
			verifyQiniuUploadTokenPolicy(t, token, ak, sk, bucket, key)
			objects[key] = fileData
			ctypes[key] = ct
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{
				"hash": "hash-" + strconv.Itoa(len(fileData)),
				"key":  key,
			})
			return
		}

		// Resumable Upload v2: /buckets/{bucket}/objects/{encodedKey}/uploads[/{uploadId}[/{partNum}]]
		if strings.HasPrefix(r.URL.Path, "/buckets/") {
			authHdr := r.Header.Get("Authorization")
			if !strings.HasPrefix(authHdr, "UpToken ") {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			token := strings.TrimPrefix(authHdr, "UpToken ")
			segs := strings.Split(strings.TrimPrefix(r.URL.Path, "/buckets/"), "/")
			if len(segs) < 4 || segs[0] != bucket || segs[1] != "objects" || segs[3] != "uploads" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			rawKey, err := base64.URLEncoding.DecodeString(segs[2])
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			key := string(rawKey)
			verifyQiniuUploadTokenPolicy(t, token, ak, sk, bucket, key)

			switch {
			case r.Method == http.MethodPost && len(segs) == 4:
				multipartInits++
				parts = map[int][]byte{}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"uploadId": "u-test-1",
					"expireAt": time.Now().Add(time.Hour).Unix(),
				})
				return
			case r.Method == http.MethodPut && len(segs) == 6 && segs[4] == "u-test-1":
				partNum, _ := strconv.Atoi(segs[5])
				body, _ := io.ReadAll(r.Body)
				parts[partNum] = body
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]string{
					"etag": fmt.Sprintf("etag-%d", partNum),
					"md5":  "d41d8cd98f00b204e9800998ecf8427e",
				})
				return
			case r.Method == http.MethodPost && len(segs) == 5 && segs[4] == "u-test-1":
				var fin struct {
					Parts []struct {
						PartNumber int    `json:"partNumber"`
						ETag       string `json:"etag"`
					} `json:"parts"`
					MimeType string `json:"mimeType"`
				}
				if err := json.NewDecoder(r.Body).Decode(&fin); err != nil {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				var assembled bytes.Buffer
				for _, p := range fin.Parts {
					assembled.Write(parts[p.PartNumber])
				}
				objects[key] = assembled.Bytes()
				ctypes[key] = fin.MimeType
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]string{
					"hash": "hash-mp-" + strconv.Itoa(assembled.Len()),
					"key":  key,
				})
				return
			}
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer upSrv.Close()

	// Official origin download (io_src) server.
	originSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		originGets++
		fullURL := "http://" + r.Host + r.URL.RequestURI()
		verifyQiniuDownloadURL(t, fullURL, ak, sk)
		key := strings.TrimPrefix(r.URL.Path, "/")
		data, ok := objects[key]
		if !ok {
			w.WriteHeader(qiniuStatusNoSuchFile)
			_, _ = w.Write([]byte(`{"error":"no such file or directory"}`))
			return
		}
		if ct := ctypes[key]; ct != "" {
			w.Header().Set("Content-Type", ct)
		}
		_, _ = w.Write(data)
	}))
	defer originSrv.Close()

	// Bound CDN / public download domain server.
	cdnSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		cdnGets++
		fullURL := "http://" + r.Host + r.URL.RequestURI()
		verifyQiniuDownloadURL(t, fullURL, ak, sk)
		key := strings.TrimPrefix(r.URL.Path, "/")
		data, ok := objects[key]
		if !ok {
			w.WriteHeader(qiniuStatusNoSuchFile)
			_, _ = w.Write([]byte(`{"error":"no such file or directory"}`))
			return
		}
		_, _ = w.Write(data)
	}))
	defer cdnSrv.Close()

	// RS / RSF management server.
	rsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("X-Reqid", "rs-req-1")
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Qiniu "+ak+":") &&
			!strings.HasPrefix(r.Header.Get("Authorization"), "QBox "+ak+":") {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"bad token"}`))
			return
		}
		switch {
		case r.URL.Path == "/list":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{}})
		case strings.HasPrefix(r.URL.Path, "/stat/"):
			raw, err := base64.URLEncoding.DecodeString(strings.TrimPrefix(r.URL.Path, "/stat/"))
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_, key, ok := strings.Cut(string(raw), ":")
			if !ok {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			data, exists := objects[key]
			if !exists {
				w.WriteHeader(qiniuStatusNoSuchFile)
				_, _ = w.Write([]byte(`{"error":"no such file or directory"}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"fsize":    len(data),
				"hash":     "hash-" + strconv.Itoa(len(data)),
				"mimeType": ctypes[key],
				"putTime":  putTime100,
			})
		case strings.HasPrefix(r.URL.Path, "/delete/"):
			raw, err := base64.URLEncoding.DecodeString(strings.TrimPrefix(r.URL.Path, "/delete/"))
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_, key, _ := strings.Cut(string(raw), ":")
			if _, exists := objects[key]; !exists {
				w.WriteHeader(qiniuStatusNoSuchFile)
				_, _ = w.Write([]byte(`{"error":"no such file or directory"}`))
				return
			}
			delete(objects, key)
			delete(ctypes, key)
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer rsSrv.Close()

	// UC /v4/query server returning distinct hosts for up, io_src, rs, and rsf.
	ucSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v4/query" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Reqid", "uc-req-1")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"hosts": []map[string]any{
				{
					"region": "z0",
					"ttl":    3600,
					"up":     map[string]any{"domains": []string{strings.TrimPrefix(upSrv.URL, "http://")}},
					"io_src": map[string]any{"domains": []string{strings.TrimPrefix(originSrv.URL, "http://")}},
					"io":     map[string]any{"domains": []string{strings.TrimPrefix(originSrv.URL, "http://")}},
					"rs":     map[string]any{"domains": []string{strings.TrimPrefix(rsSrv.URL, "http://")}},
					"rsf":    map[string]any{"domains": []string{strings.TrimPrefix(rsSrv.URL, "http://")}},
					"api":    map[string]any{"domains": []string{strings.TrimPrefix(rsSrv.URL, "http://")}},
				},
			},
		})
	}))
	defer ucSrv.Close()

	fixedNow := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	b, err := newQiniuKodoBackend(biz.ObjectStorageConfig{
		Provider:       biz.ObjectStorageProviderQiniuKodo,
		PublicEndpoint: cdnSrv.URL,
		Bucket:         bucket,
		AccessKey:      ak,
		SecretKey:      sk,
		KeyPrefix:      prefix,
	}, qiniuBackendOptions{
		ucHosts:             region.Endpoints{Preferred: []string{ucSrv.URL}},
		useInsecureProtocol: true,
		regionCachePath:     filepath.Join(t.TempDir(), "uc.cache.json"),
		partSize:            1 << 20, // 1 MiB minimum accepted by Qiniu SDK
		multiPartsThreshold: 1 << 20,
		now:                 func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatalf("newQiniuKodoBackend: %v", err)
	}

	ctx := context.Background()

	// 1. Small form Put + overwrite.
	payload1 := []byte("hello-kodo-v1")
	info, err := b.Put(ctx, "files/test.mp3", bytes.NewReader(payload1), int64(len(payload1)), "audio/mpeg")
	if err != nil {
		t.Fatalf("Put small: %v", err)
	}
	if info.Size != int64(len(payload1)) || info.Key != "files/test.mp3" || info.ETag == "" {
		t.Fatalf("unexpected Put info: %+v", info)
	}
	payload2 := []byte("hello-kodo-v2-overwritten")
	if _, err := b.Put(ctx, "files/test.mp3", bytes.NewReader(payload2), int64(len(payload2)), "audio/mpeg"); err != nil {
		t.Fatalf("Put overwrite: %v", err)
	}

	// 2. Stat hits rs host.
	st, err := b.Stat(ctx, "files/test.mp3")
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if st.Size != int64(len(payload2)) || st.ContentType != "audio/mpeg" {
		t.Fatalf("unexpected Stat: %+v", st)
	}

	// 3. Open reads from official origin (io_src) without touching cdnSrv or upSrv!
	rc, err := b.Open(ctx, "files/test.mp3")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	got, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil || !bytes.Equal(got, payload2) {
		t.Fatalf("Open read = (%q, %v), want %q", got, err, payload2)
	}
	mu.Lock()
	gotOrigin, gotCDN := originGets, cdnGets
	mu.Unlock()
	if gotOrigin != 1 || gotCDN != 0 {
		t.Fatalf("expected Open to use origin only: originGets=%d cdnGets=%d", gotOrigin, gotCDN)
	}

	// 4. Unknown-size streaming upload larger than multiPartsThreshold uses Resumable Upload v2.
	large := bytes.Repeat([]byte("A"), (1<<20)+128)
	mpInfo, err := b.Put(ctx, "clips/c1/audio.wav", iotest.OneByteReader(bytes.NewReader(large)), -1, "audio/wav")
	if err != nil {
		t.Fatalf("Put multipart: %v", err)
	}
	if mpInfo.Size != int64(len(large)) {
		t.Fatalf("multipart size = %d, want %d", mpInfo.Size, len(large))
	}
	mu.Lock()
	gotMPInits := multipartInits
	mu.Unlock()
	if gotMPInits != 1 {
		t.Fatalf("multipartInits = %d, want 1", gotMPInits)
	}

	// 5. PresignGet signs download URL on bound CDN domain (publicEndpoint) with attname %20 encoding.
	signed, err := b.PresignGet(ctx, "files/test.mp3", 10*time.Minute, "My Song.mp3")
	if err != nil {
		t.Fatalf("PresignGet: %v", err)
	}
	if !strings.HasPrefix(signed, cdnSrv.URL+"/suno2api/files/test.mp3?attname=My%20Song.mp3&e=") {
		t.Fatalf("unexpected PresignGet URL: %s", signed)
	}
	verifyQiniuDownloadURL(t, signed, ak, sk)

	// 6. Test connectivity runs list + Put + origin Open + CDN PresignGet + Delete.
	exists, err := b.Test(ctx)
	if err != nil || !exists {
		t.Fatalf("Test = (%v, %v), want (true, nil)", exists, err)
	}

	// 7. Delete + idempotent second Delete + ErrObjectNotFound on Stat and Open.
	if err := b.Delete(ctx, "files/test.mp3"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if err := b.Delete(ctx, "files/test.mp3"); err != nil {
		t.Fatalf("second Delete should be idempotent: %v", err)
	}
	if _, err := b.Stat(ctx, "files/test.mp3"); !errors.Is(err, biz.ErrObjectNotFound) {
		t.Fatalf("Stat deleted = %v, want ErrObjectNotFound", err)
	}
	if _, err := b.Open(ctx, "files/test.mp3"); !errors.Is(err, biz.ErrObjectNotFound) {
		t.Fatalf("Open deleted = %v, want ErrObjectNotFound", err)
	}
}

func TestQiniuKodoBackendOpenFallbackAndDomain404(t *testing.T) {
	const (
		bucket = "qiniu-bucket"
		ak     = "ak-fallback"
		sk     = "sk-fallback"
	)

	// UC returns no io_src domains -> Open falls back to publicEndpoint.
	ucSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"hosts": []map[string]any{
				{"region": "z0", "ttl": 3600},
			},
		})
	}))
	defer ucSrv.Close()

	// Misconfigured download domain returning 404 "no such domain" (e.g. an upload host).
	badDomainSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"no such domain"}`))
	}))
	defer badDomainSrv.Close()

	b, err := newQiniuKodoBackend(biz.ObjectStorageConfig{
		Provider:       biz.ObjectStorageProviderQiniuKodo,
		PublicEndpoint: badDomainSrv.URL,
		Bucket:         bucket,
		AccessKey:      ak,
		SecretKey:      sk,
	}, qiniuBackendOptions{
		ucHosts:             region.Endpoints{Preferred: []string{ucSrv.URL}},
		useInsecureProtocol: true,
		regionCachePath:     filepath.Join(t.TempDir(), "uc.cache.json"),
	})
	if err != nil {
		t.Fatalf("newQiniuKodoBackend: %v", err)
	}

	_, err = b.Open(context.Background(), "files/exists.mp3")
	if err == nil {
		t.Fatal("expected error when download domain returns no such domain")
	}
	if errors.Is(err, biz.ErrObjectNotFound) {
		t.Fatalf("domain 404 must NOT be mapped to ErrObjectNotFound: %v", err)
	}
}

func TestQiniuKodoBackendCustomUploadEndpointOverride(t *testing.T) {
	const (
		bucket = "qiniu-bucket"
		ak     = "ak-custom"
		sk     = "sk-custom"
	)

	var customUpHits int
	customUpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		customUpHits++
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Reqid", "custom-up-1")
		_ = json.NewEncoder(w).Encode(map[string]string{"hash": "h-custom", "key": "a.txt"})
	}))
	defer customUpSrv.Close()

	ucSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("UC should not be queried when custom upload endpoint is set for Put")
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer ucSrv.Close()

	b, err := newQiniuKodoBackend(biz.ObjectStorageConfig{
		Provider:       biz.ObjectStorageProviderQiniuKodo,
		Endpoint:       customUpSrv.URL,
		PublicEndpoint: "https://cdn.example.com",
		Bucket:         bucket,
		AccessKey:      ak,
		SecretKey:      sk,
	}, qiniuBackendOptions{
		ucHosts:             region.Endpoints{Preferred: []string{ucSrv.URL}},
		useInsecureProtocol: true,
		regionCachePath:     filepath.Join(t.TempDir(), "uc.cache.json"),
	})
	if err != nil {
		t.Fatalf("newQiniuKodoBackend: %v", err)
	}

	info, err := b.Put(context.Background(), "a.txt", strings.NewReader("abc"), 3, "text/plain")
	if err != nil {
		t.Fatalf("Put with custom upload endpoint: %v", err)
	}
	if customUpHits != 1 || info.ETag != "h-custom" {
		t.Fatalf("customUpHits=%d info=%+v", customUpHits, info)
	}
}

func TestQiniuKodoBackendTestErrors(t *testing.T) {
	cases := []struct {
		name       string
		listStatus int
		listBody   string
		wantExists bool
		wantErr    error
	}{
		{
			name:       "bucket missing 631",
			listStatus: qiniuStatusNoSuchBucket,
			listBody:   `{"error":"no such bucket"}`,
			wantExists: false,
			wantErr:    nil,
		},
		{
			name:       "unauthorized 401",
			listStatus: http.StatusUnauthorized,
			listBody:   `{"error":"bad token"}`,
			wantExists: false,
			wantErr:    biz.ErrObjectStorageAuthFailed,
		},
		{
			name:       "forbidden 403",
			listStatus: http.StatusForbidden,
			listBody:   `{"error":"access denied"}`,
			wantExists: false,
			wantErr:    biz.ErrObjectStorageAccessDenied,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rsfSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("X-Reqid", "rsf-1")
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.listStatus)
				_, _ = w.Write([]byte(tc.listBody))
			}))
			defer rsfSrv.Close()

			ucSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("X-Reqid", "uc-1")
				w.Header().Set("Content-Type", "application/json")
				host := strings.TrimPrefix(rsfSrv.URL, "http://")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"hosts": []map[string]any{
						{
							"region": "z0",
							"ttl":    3600,
							"rsf":    map[string]any{"domains": []string{host}},
							"rs":     map[string]any{"domains": []string{host}},
							"up":     map[string]any{"domains": []string{host}},
							"io_src": map[string]any{"domains": []string{host}},
						},
					},
				})
			}))
			defer ucSrv.Close()

			b, err := newQiniuKodoBackend(biz.ObjectStorageConfig{
				Provider:       biz.ObjectStorageProviderQiniuKodo,
				PublicEndpoint: "https://cdn.example.com",
				Bucket:         "test-bucket",
				AccessKey:      "ak",
				SecretKey:      "sk",
			}, qiniuBackendOptions{
				ucHosts:             region.Endpoints{Preferred: []string{ucSrv.URL}},
				useInsecureProtocol: true,
				regionCachePath:     filepath.Join(t.TempDir(), "uc.cache.json"),
			})
			if err != nil {
				t.Fatalf("newQiniuKodoBackend: %v", err)
			}

			exists, err := b.Test(context.Background())
			if exists != tc.wantExists {
				t.Fatalf("exists = %v, want %v (err=%v)", exists, tc.wantExists, err)
			}
			if tc.wantErr == nil && err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestQiniuKodoBackendSanitizesSignedURLInErrors(t *testing.T) {
	ucSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"hosts": []map[string]any{
				{"region": "z0", "ttl": 3600, "io_src": map[string]any{"domains": []string{"127.0.0.1:1"}}},
			},
		})
	}))
	defer ucSrv.Close()

	b, err := newQiniuKodoBackend(biz.ObjectStorageConfig{
		Provider:       biz.ObjectStorageProviderQiniuKodo,
		PublicEndpoint: "http://127.0.0.1:1",
		Bucket:         "test-bucket",
		AccessKey:      "secret_ak_marker",
		SecretKey:      "secret_sk_marker",
	}, qiniuBackendOptions{
		ucHosts:             region.Endpoints{Preferred: []string{ucSrv.URL}},
		useInsecureProtocol: true,
		regionCachePath:     filepath.Join(t.TempDir(), "uc.cache.json"),
	})
	if err != nil {
		t.Fatalf("newQiniuKodoBackend: %v", err)
	}

	_, err = b.Open(context.Background(), "clips/c1/audio.mp3")
	if err == nil {
		t.Fatal("expected error from unreachable origin")
	}
	if strings.Contains(err.Error(), "token=") || strings.Contains(err.Error(), "secret_ak_marker") {
		t.Fatalf("error leaked signed download token: %v", err)
	}
}
