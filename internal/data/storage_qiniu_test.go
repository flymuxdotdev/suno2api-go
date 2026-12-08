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
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
)

func expectedQiniuSignV2(ak, sk string, r *http.Request) string {
	var buf bytes.Buffer
	buf.WriteString(strings.ToUpper(r.Method))
	buf.WriteByte(' ')
	p := r.URL.EscapedPath()
	if p == "" {
		p = "/"
	}
	buf.WriteString(p)
	if r.URL.RawQuery != "" {
		buf.WriteByte('?')
		buf.WriteString(r.URL.RawQuery)
	}
	buf.WriteString("\nHost: ")
	buf.WriteString(r.Host)
	if ct := r.Header.Get("Content-Type"); ct != "" {
		buf.WriteString("\nContent-Type: ")
		buf.WriteString(ct)
	}
	buf.WriteString("\n\n")
	mac := hmac.New(sha1.New, []byte(sk))
	_, _ = mac.Write(buf.Bytes())
	return "Qiniu " + ak + ":" + base64.URLEncoding.EncodeToString(mac.Sum(nil))
}

func verifyQiniuUploadToken(t *testing.T, token, ak, sk, wantBucket, wantKey string) {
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
	var policy qiniuPutPolicy
	if err := json.Unmarshal(rawPolicy, &policy); err != nil {
		t.Fatalf("unmarshal upload policy: %v", err)
	}
	wantScope := wantBucket + ":" + wantKey
	if policy.Scope != wantScope || policy.InsertOnly != 0 || policy.Deadline <= 0 {
		t.Fatalf("unexpected upload policy: %+v (want scope=%q)", policy, wantScope)
	}
}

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

func TestQiniuKodoBackendRoundTripAndMultipart(t *testing.T) {
	const (
		bucket = "qiniu-bucket"
		prefix = "suno2api"
		ak     = "qiniu_ak_123"
		sk     = "qiniu_sk_456"
	)

	var (
		mu         sync.Mutex
		objects    = map[string][]byte{}
		ctypes     = map[string]string{}
		parts      = map[int][]byte{}
		inited     bool
		aborted    bool
		ucCalls    int
		failPart2  bool
		putTime100 = time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC).UnixNano() / 100
	)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()

		// 1. UC /v4/query host discovery.
		if r.Method == http.MethodGet && r.URL.Path == "/v4/query" {
			ucCalls++
			if r.URL.Query().Get("ak") != ak || r.URL.Query().Get("bucket") != bucket {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			host := strings.TrimPrefix(srv.URL, "http://")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"hosts": []map[string]any{
					{
						"ttl": 3600,
						"up":  map[string]any{"domains": []string{host}},
						"rs":  map[string]any{"domains": []string{host}},
						"rsf": map[string]any{"domains": []string{host}},
					},
				},
			})
			return
		}

		// 2. RSF /list (Test connectivity).
		if r.Method == http.MethodGet && r.URL.Path == "/list" {
			if got, want := r.Header.Get("Authorization"), expectedQiniuSignV2(ak, sk, r); got != want {
				t.Errorf("RSF /list Authorization = %q, want %q", got, want)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if r.URL.Query().Get("bucket") != bucket || r.URL.Query().Get("limit") != "1" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"items":[]}`))
			return
		}

		// 3. RS /stat/<entry>.
		if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/stat/") {
			if got, want := r.Header.Get("Authorization"), expectedQiniuSignV2(ak, sk, r); got != want {
				t.Errorf("RS /stat Authorization = %q, want %q", got, want)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			rawEntry, err := base64.URLEncoding.DecodeString(strings.TrimPrefix(r.URL.Path, "/stat/"))
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			bkt, key, ok := strings.Cut(string(rawEntry), ":")
			if !ok || bkt != bucket {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			data, exists := objects[key]
			if !exists {
				w.WriteHeader(qiniuStatusNoSuchFile)
				_, _ = w.Write([]byte(`{"error":"no such file or directory"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"fsize":    len(data),
				"hash":     "qiniu-etag",
				"mimeType": ctypes[key],
				"putTime":  putTime100,
			})
			return
		}

		// 4. RS /delete/<entry>.
		if r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/delete/") {
			if got, want := r.Header.Get("Authorization"), expectedQiniuSignV2(ak, sk, r); got != want {
				t.Errorf("RS /delete Authorization = %q, want %q", got, want)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			rawEntry, err := base64.URLEncoding.DecodeString(strings.TrimPrefix(r.URL.Path, "/delete/"))
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			bkt, key, ok := strings.Cut(string(rawEntry), ":")
			if !ok || bkt != bucket {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if _, exists := objects[key]; !exists {
				w.WriteHeader(qiniuStatusNoSuchFile)
				_, _ = w.Write([]byte(`{"error":"no such file or directory"}`))
				return
			}
			delete(objects, key)
			delete(ctypes, key)
			w.WriteHeader(http.StatusOK)
			return
		}

		// 5. Direct form upload: POST /
		if r.Method == http.MethodPost && r.URL.Path == "/" {
			if r.ContentLength <= 0 {
				t.Errorf("form upload expected positive Content-Length, got %d", r.ContentLength)
			}
			mr, err := r.MultipartReader()
			if err != nil {
				t.Errorf("MultipartReader: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			var token, key, fileCT string
			var fileBytes []byte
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
					fileBytes = b
					fileCT = p.Header.Get("Content-Type")
				}
			}
			verifyQiniuUploadToken(t, token, ak, sk, bucket, key)
			objects[key] = fileBytes
			ctypes[key] = fileCT
			_ = json.NewEncoder(w).Encode(map[string]string{
				"hash": "form-etag",
				"key":  key,
			})
			return
		}

		// 6. Resumable upload v2: /buckets/<bucket>/objects/<encodedKey>/uploads...
		if strings.HasPrefix(r.URL.Path, "/buckets/"+bucket+"/objects/") {
			rest := strings.TrimPrefix(r.URL.Path, "/buckets/"+bucket+"/objects/")
			encKey, after, ok := strings.Cut(rest, "/uploads")
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			rawKey, err := base64.URLEncoding.DecodeString(encKey)
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			key := string(rawKey)
			authHdr := r.Header.Get("Authorization")
			if !strings.HasPrefix(authHdr, "UpToken ") {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			verifyQiniuUploadToken(t, strings.TrimPrefix(authHdr, "UpToken "), ak, sk, bucket, key)

			// Init: POST .../uploads
			if r.Method == http.MethodPost && after == "" {
				inited = true
				parts = map[int][]byte{}
				_ = json.NewEncoder(w).Encode(map[string]any{"uploadId": "up-v2-123"})
				return
			}
			// Abort: DELETE .../uploads/up-v2-123
			if r.Method == http.MethodDelete && after == "/up-v2-123" {
				aborted = true
				w.WriteHeader(http.StatusNoContent)
				return
			}
			// Upload part: PUT .../uploads/up-v2-123/<partNumber>
			if r.Method == http.MethodPut && strings.HasPrefix(after, "/up-v2-123/") {
				partNum, err := strconv.Atoi(strings.TrimPrefix(after, "/up-v2-123/"))
				if err != nil || partNum < 1 {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				if failPart2 && partNum == 2 {
					w.WriteHeader(http.StatusInternalServerError)
					_, _ = w.Write([]byte(`{"error":"part 2 boom"}`))
					return
				}
				body, _ := io.ReadAll(r.Body)
				parts[partNum] = body
				_ = json.NewEncoder(w).Encode(map[string]string{
					"etag": fmt.Sprintf("part-etag-%d", partNum),
				})
				return
			}
			// Complete: POST .../uploads/up-v2-123
			if r.Method == http.MethodPost && after == "/up-v2-123" {
				var req qiniuCompleteMultipartReq
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				var combined []byte
				for i, p := range req.Parts {
					if p.PartNumber != i+1 || p.ETag != fmt.Sprintf("part-etag-%d", i+1) {
						t.Errorf("unexpected complete part[%d] = %+v", i, p)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					combined = append(combined, parts[p.PartNumber]...)
				}
				objects[key] = combined
				ctypes[key] = req.MimeType
				_ = json.NewEncoder(w).Encode(map[string]string{
					"hash": "mp-final-etag",
					"key":  key,
				})
				return
			}
		}

		// 7. Bound CDN download: GET /<fullKey>?e=...&token=...
		if r.Method == http.MethodGet {
			fullURL := srv.URL + r.URL.RequestURI()
			verifyQiniuDownloadURL(t, fullURL, ak, sk)
			key := strings.TrimPrefix(r.URL.Path, "/")
			data, exists := objects[key]
			if !exists {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", ctypes[key])
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(data)
			return
		}

		w.WriteHeader(http.StatusMethodNotAllowed)
	}))
	defer srv.Close()

	// Empty Endpoint triggers UC /v4/query auto-discovery; PublicEndpoint is the CDN domain.
	b, err := buildQiniuKodoBackend(biz.ObjectStorageConfig{
		Provider:       biz.ObjectStorageProviderQiniuKodo,
		PublicEndpoint: srv.URL,
		Bucket:         bucket,
		AccessKey:      ak,
		SecretKey:      sk,
		KeyPrefix:      prefix,
	})
	if err != nil {
		t.Fatalf("buildQiniuKodoBackend: %v", err)
	}
	b.ucURL, _ = url.Parse(srv.URL)
	fixedNow := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	b.now = func() time.Time { return fixedNow }

	ctx := context.Background()

	// 1. Connectivity test resolves region via UC, checks RSF /list, and runs
	// the upload -> signed CDN download -> delete probe round-trip cleanly.
	exists, err := b.Test(ctx)
	if err != nil || !exists {
		t.Fatalf("Test = (%v, %v), want (true, nil)", exists, err)
	}
	if ucCalls != 1 {
		t.Fatalf("ucCalls = %d, want 1", ucCalls)
	}
	mu.Lock()
	remainingAfterTest := len(objects)
	mu.Unlock()
	if remainingAfterTest != 0 {
		t.Fatalf("expected probe object to be cleaned up after Test, got %d leftover objects", remainingAfterTest)
	}

	// 2. Direct form upload + Stat + Open.
	info, err := b.Put(ctx, "clips/c1/cover.jpg", strings.NewReader("jpeg-bytes"), 10, "image/jpeg")
	if err != nil || info.ETag != "form-etag" || info.Size != 10 {
		t.Fatalf("Put form = (%+v, %v)", info, err)
	}
	st, err := b.Stat(ctx, "clips/c1/cover.jpg")
	if err != nil || st.Size != 10 || st.ContentType != "image/jpeg" || st.ETag != "qiniu-etag" || !st.LastModified.Equal(time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("Stat = (%+v, %v)", st, err)
	}
	rc, err := b.Open(ctx, "clips/c1/cover.jpg")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	gotBody, _ := io.ReadAll(rc)
	rc.Close()
	if string(gotBody) != "jpeg-bytes" {
		t.Fatalf("Open body = %q, want jpeg-bytes", gotBody)
	}
	// UC response should still be cached (no second /v4/query call).
	if ucCalls != 1 {
		t.Fatalf("ucCalls after cached ops = %d, want 1", ucCalls)
	}

	// 3. Unknown-length upload within read-ahead goes up as a single form POST.
	small, err := b.Put(ctx, "files/small", iotest.OneByteReader(strings.NewReader("tiny")), -1, "application/octet-stream")
	if err != nil || inited || small.ETag != "form-etag" || small.Size != 4 {
		t.Fatalf("Put small unknown-length = (%+v, %v) inited=%v; want single form POST", small, err, inited)
	}

	// 4. Longer unknown-length upload streams as Resumable Upload v2 (10 bytes across partSize=4 => parts 1,2,3).
	b.unsizedSinglePutMax = 4
	b.partSize = 4
	mpInfo, err := b.Put(ctx, "clips/c1/audio.wav", bytes.NewReader([]byte("0123456789")), -1, "audio/wav")
	if err != nil || !inited || mpInfo.Size != 10 || mpInfo.ETag != "mp-final-etag" {
		t.Fatalf("Put multipart = (%+v, %v) inited=%v", mpInfo, err, inited)
	}
	rc, err = b.Open(ctx, "clips/c1/audio.wav")
	if err != nil {
		t.Fatalf("Open multipart object: %v", err)
	}
	gotMP, _ := io.ReadAll(rc)
	rc.Close()
	if string(gotMP) != "0123456789" {
		t.Fatalf("Open multipart body = %q, want 0123456789", gotMP)
	}

	// 4b. Known-size upload exceeding singlePutMaxBytes also uses Resumable Upload v2.
	inited = false
	b.singlePutMaxBytes = 4
	sizedMPInfo, err := b.Put(ctx, "clips/c1/sized.wav", bytes.NewReader([]byte("abcdefghij")), 10, "audio/wav")
	if err != nil || !inited || sizedMPInfo.Size != 10 || sizedMPInfo.ETag != "mp-final-etag" {
		t.Fatalf("Put sized multipart = (%+v, %v) inited=%v", sizedMPInfo, err, inited)
	}
	rc, err = b.Open(ctx, "clips/c1/sized.wav")
	if err != nil {
		t.Fatalf("Open sized multipart object: %v", err)
	}
	gotSizedMP, _ := io.ReadAll(rc)
	rc.Close()
	if string(gotSizedMP) != "abcdefghij" {
		t.Fatalf("Open sized multipart body = %q, want abcdefghij", gotSizedMP)
	}
	b.singlePutMaxBytes = qiniuSinglePutMaxBytes

	// 5. Multipart failure aborts the upload cleanly.
	mu.Lock()
	failPart2 = true
	aborted = false
	mu.Unlock()
	if _, err := b.Put(ctx, "clips/c1/fail.wav", bytes.NewReader([]byte("0123456789")), -1, "audio/wav"); err == nil {
		t.Fatal("expected multipart error on part 2")
	}
	mu.Lock()
	gotAborted := aborted
	failPart2 = false
	mu.Unlock()
	if !gotAborted {
		t.Fatal("expected failed multipart upload to call DELETE abort")
	}

	// 6. PresignGet places attname BEFORE e and token LAST, signed with HMAC-SHA1,
	// encoding spaces in attname as %20.
	signedGet, err := b.PresignGet(ctx, "clips/c1/audio.wav", time.Hour, "测试 歌曲.wav")
	if err != nil {
		t.Fatalf("PresignGet: %v", err)
	}
	verifyQiniuDownloadURL(t, signedGet, ak, sk)
	wantAttname := strings.ReplaceAll(url.QueryEscape("测试 歌曲.wav"), "+", "%20")
	wantPrefix := srv.URL + "/suno2api/clips/c1/audio.wav?attname=" + wantAttname + "&e=" + strconv.FormatInt(fixedNow.Add(time.Hour).Unix(), 10) + "&token="
	if !strings.HasPrefix(signedGet, wantPrefix) {
		t.Fatalf("PresignGet = %q, want prefix %q", signedGet, wantPrefix)
	}

	// 7. Delete + idempotent Delete (612) + ErrObjectNotFound mapping.
	if err := b.Delete(ctx, "clips/c1/cover.jpg"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if err := b.Delete(ctx, "clips/c1/cover.jpg"); err != nil {
		t.Fatalf("idempotent Delete: %v", err)
	}
	if _, err := b.Stat(ctx, "clips/c1/cover.jpg"); !errors.Is(err, biz.ErrObjectNotFound) {
		t.Fatalf("Stat deleted = %v, want ErrObjectNotFound", err)
	}
	if _, err := b.Open(ctx, "clips/c1/cover.jpg"); !errors.Is(err, biz.ErrObjectNotFound) {
		t.Fatalf("Open deleted = %v, want ErrObjectNotFound", err)
	}
}

func TestQiniuKodoExplicitUploadEndpoint(t *testing.T) {
	var hitCustomUp bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v4/query" {
			t.Error("UC /v4/query should not be called for upload when explicit endpoint is configured")
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == "/" {
			hitCustomUp = true
			_, _ = io.Copy(io.Discard, r.Body)
			_ = json.NewEncoder(w).Encode(map[string]string{"hash": "custom-etag", "key": "k"})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	b, err := buildQiniuKodoBackend(biz.ObjectStorageConfig{
		Provider:       biz.ObjectStorageProviderQiniuKodo,
		Endpoint:       srv.URL,
		PublicEndpoint: "https://cdn.example.com",
		Bucket:         "bkt",
		AccessKey:      "ak",
		SecretKey:      "sk",
	})
	if err != nil {
		t.Fatalf("buildQiniuKodoBackend: %v", err)
	}
	b.ucURL, _ = url.Parse(srv.URL)

	info, err := b.Put(context.Background(), "k", strings.NewReader("hi"), 2, "text/plain")
	if err != nil || !hitCustomUp || info.ETag != "custom-etag" {
		t.Fatalf("Put with explicit endpoint = (%+v, %v), hitCustomUp=%v", info, err, hitCustomUp)
	}
}

func TestQiniuKodoTestErrorClassification(t *testing.T) {
	for _, tc := range []struct {
		name       string
		status     int
		wantExists bool
		wantErr    error
	}{
		{name: "ok", status: http.StatusOK, wantExists: true},
		{name: "missing_bucket_631", status: qiniuStatusNoSuchBucket, wantExists: false},
		{name: "missing_bucket_404", status: http.StatusNotFound, wantExists: false},
		{name: "unauthorized", status: http.StatusUnauthorized, wantErr: biz.ErrObjectStorageAuthFailed},
		{name: "forbidden", status: http.StatusForbidden, wantErr: biz.ErrObjectStorageAccessDenied},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var (
				mu      sync.Mutex
				objects = map[string][]byte{}
				srv     *httptest.Server
			)
			srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v4/query" {
					host := strings.TrimPrefix(srv.URL, "http://")
					_ = json.NewEncoder(w).Encode(map[string]any{
						"hosts": []map[string]any{
							{
								"ttl": 3600,
								"up":  map[string]any{"domains": []string{host}},
								"rs":  map[string]any{"domains": []string{host}},
								"rsf": map[string]any{"domains": []string{host}},
							},
						},
					})
					return
				}
				if r.URL.Path == "/list" {
					w.WriteHeader(tc.status)
					return
				}
				// Support probe round-trip when /list succeeds.
				mu.Lock()
				defer mu.Unlock()
				if r.Method == http.MethodPost && r.URL.Path == "/" {
					mr, err := r.MultipartReader()
					if err != nil {
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					var key string
					var fileBytes []byte
					for {
						p, err := mr.NextPart()
						if errors.Is(err, io.EOF) {
							break
						}
						if err != nil {
							w.WriteHeader(http.StatusBadRequest)
							return
						}
						data, _ := io.ReadAll(p)
						if p.FormName() == "key" {
							key = string(data)
						} else if p.FormName() == "file" {
							fileBytes = data
						}
					}
					objects[key] = fileBytes
					_ = json.NewEncoder(w).Encode(map[string]string{"hash": "probe-etag", "key": key})
					return
				}
				if r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/delete/") {
					rawEntry, _ := base64.URLEncoding.DecodeString(strings.TrimPrefix(r.URL.Path, "/delete/"))
					_, key, _ := strings.Cut(string(rawEntry), ":")
					delete(objects, key)
					w.WriteHeader(http.StatusOK)
					return
				}
				if r.Method == http.MethodGet {
					key := strings.TrimPrefix(r.URL.Path, "/")
					data, ok := objects[key]
					if !ok {
						w.WriteHeader(http.StatusNotFound)
						return
					}
					_, _ = w.Write(data)
					return
				}
				w.WriteHeader(http.StatusMethodNotAllowed)
			}))
			defer srv.Close()

			b, err := buildQiniuKodoBackend(biz.ObjectStorageConfig{
				Provider:       biz.ObjectStorageProviderQiniuKodo,
				PublicEndpoint: srv.URL,
				Bucket:         "qiniu-bucket",
				AccessKey:      "ak",
				SecretKey:      "sk",
			})
			if err != nil {
				t.Fatalf("buildQiniuKodoBackend: %v", err)
			}
			b.ucURL, _ = url.Parse(srv.URL)

			exists, err := b.Test(context.Background())
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("Test err = %v, want %v", err, tc.wantErr)
				}
				return
			}
			if err != nil || exists != tc.wantExists {
				t.Fatalf("Test = (%v, %v), want (%v, nil)", exists, err, tc.wantExists)
			}
		})
	}
}

func TestQiniuKodoTestProbeFailures(t *testing.T) {
	for _, tc := range []struct {
		name           string
		cdnStatus      int
		cdnBody        string
		customUpStatus int
		wantErr        error
		wantCleaned    bool
	}{
		{
			name:        "unbound_cdn_domain_404",
			cdnStatus:   http.StatusNotFound,
			wantErr:     biz.ErrObjectStorageInvalidConfig,
			wantCleaned: true,
		},
		{
			name:        "wrong_cdn_domain_unexpected_body",
			cdnStatus:   http.StatusOK,
			cdnBody:     "<html>not qiniu</html>",
			wantErr:     biz.ErrObjectStorageInvalidConfig,
			wantCleaned: true,
		},
		{
			name:        "cdn_unauthorized_401",
			cdnStatus:   http.StatusUnauthorized,
			wantErr:     biz.ErrObjectStorageAuthFailed,
			wantCleaned: true,
		},
		{
			name:           "bad_manual_upload_endpoint",
			customUpStatus: http.StatusNotFound,
			wantErr:        biz.ErrObjectStorageInvalidConfig,
			wantCleaned:    false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var (
				mu        sync.Mutex
				deleted   bool
				kodoSrv   *httptest.Server
				cdnSrv    *httptest.Server
				manualSrv *httptest.Server
			)
			kodoSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/v4/query":
					host := strings.TrimPrefix(kodoSrv.URL, "http://")
					_ = json.NewEncoder(w).Encode(map[string]any{
						"hosts": []map[string]any{
							{
								"ttl": 3600,
								"up":  map[string]any{"domains": []string{host}},
								"rs":  map[string]any{"domains": []string{host}},
								"rsf": map[string]any{"domains": []string{host}},
							},
						},
					})
				case r.URL.Path == "/list":
					w.WriteHeader(http.StatusOK)
				case r.Method == http.MethodPost && r.URL.Path == "/":
					_, _ = io.Copy(io.Discard, r.Body)
					_ = json.NewEncoder(w).Encode(map[string]string{"hash": "probe-etag", "key": "probe"})
				case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/delete/"):
					mu.Lock()
					deleted = true
					mu.Unlock()
					w.WriteHeader(http.StatusOK)
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer kodoSrv.Close()

			cdnSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				status := tc.cdnStatus
				if status == 0 {
					status = http.StatusOK
				}
				w.WriteHeader(status)
				_, _ = w.Write([]byte(tc.cdnBody))
			}))
			defer cdnSrv.Close()

			cfg := biz.ObjectStorageConfig{
				Provider:       biz.ObjectStorageProviderQiniuKodo,
				PublicEndpoint: cdnSrv.URL,
				Bucket:         "qiniu-bucket",
				AccessKey:      "ak",
				SecretKey:      "sk",
			}
			if tc.customUpStatus != 0 {
				manualSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(tc.customUpStatus)
				}))
				defer manualSrv.Close()
				cfg.Endpoint = manualSrv.URL
			}

			b, err := buildQiniuKodoBackend(cfg)
			if err != nil {
				t.Fatalf("buildQiniuKodoBackend: %v", err)
			}
			b.ucURL, _ = url.Parse(kodoSrv.URL)

			exists, err := b.Test(context.Background())
			if exists || !errors.Is(err, tc.wantErr) {
				t.Fatalf("Test = (%v, %v), want (false, %v)", exists, err, tc.wantErr)
			}
			mu.Lock()
			gotDeleted := deleted
			mu.Unlock()
			if gotDeleted != tc.wantCleaned {
				t.Fatalf("probe deleted = %v, want %v", gotDeleted, tc.wantCleaned)
			}
		})
	}
}

func TestQiniuKodoOpenSanitizesSignedURLOnNetError(t *testing.T) {
	closedSrv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	closedURL := closedSrv.URL
	closedSrv.Close()

	b, err := buildQiniuKodoBackend(biz.ObjectStorageConfig{
		Provider:       biz.ObjectStorageProviderQiniuKodo,
		PublicEndpoint: closedURL,
		Bucket:         "qiniu-bucket",
		AccessKey:      "secret-ak-value",
		SecretKey:      "secret-sk-value",
	})
	if err != nil {
		t.Fatalf("buildQiniuKodoBackend: %v", err)
	}

	_, err = b.Open(context.Background(), "clips/c1/audio.mp3")
	if err == nil {
		t.Fatal("expected network error from closed server")
	}
	var urlErr *url.Error
	if !errors.As(err, &urlErr) {
		t.Fatalf("expected *url.Error, got %T: %v", err, err)
	}
	msg := err.Error()
	if strings.Contains(msg, "token=") || strings.Contains(msg, "secret-ak-value") || strings.Contains(msg, "?e=") {
		t.Fatalf("Open error leaked signed query params: %q", msg)
	}
	if !strings.Contains(urlErr.URL, "/clips/c1/audio.mp3") {
		t.Fatalf("sanitized URL lost object path: %q", urlErr.URL)
	}
}

func TestQiniuKodoUCHostResolutionAndCacheExpiry(t *testing.T) {
	var (
		mu       sync.Mutex
		ucStatus = http.StatusInternalServerError
		ucCalls  int
		rsHost   string
		rs1Hits  int
		rs2Hits  int
	)

	rs1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		rs1Hits++
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"fsize": 1, "hash": "h1", "mimeType": "text/plain", "putTime": 100})
	}))
	defer rs1.Close()

	rs2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		rs2Hits++
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"fsize": 2, "hash": "h2", "mimeType": "text/plain", "putTime": 200})
	}))
	defer rs2.Close()

	ucSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		ucCalls++
		st := ucStatus
		target := rsHost
		mu.Unlock()
		if st != http.StatusOK {
			w.WriteHeader(st)
			_, _ = w.Write([]byte(`{"error":"uc down"}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"hosts": []map[string]any{
				{
					"ttl": 60,
					"up":  map[string]any{"domains": []string{target}},
					"rs":  map[string]any{"domains": []string{target}},
					"rsf": map[string]any{"domains": []string{target}},
				},
			},
		})
	}))
	defer ucSrv.Close()

	b, err := buildQiniuKodoBackend(biz.ObjectStorageConfig{
		Provider:       biz.ObjectStorageProviderQiniuKodo,
		PublicEndpoint: "https://cdn.example.com",
		Bucket:         "qiniu-bucket",
		AccessKey:      "ak",
		SecretKey:      "sk",
	})
	if err != nil {
		t.Fatalf("buildQiniuKodoBackend: %v", err)
	}
	b.ucURL, _ = url.Parse(ucSrv.URL)
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	b.now = func() time.Time { return now }

	ctx := context.Background()

	// 1. Cold UC failure returns error instead of silently hitting rs.qiniuapi.com.
	if _, err := b.Stat(ctx, "a.txt"); err == nil {
		t.Fatal("expected Stat to fail when UC fails with no cached hosts")
	}
	if err := b.Delete(ctx, "a.txt"); err == nil {
		t.Fatal("expected Delete to fail when UC fails with no cached hosts")
	}

	// 2. UC recovers with rs1 -> cached for 60s.
	mu.Lock()
	ucStatus = http.StatusOK
	rsHost = strings.TrimPrefix(rs1.URL, "http://")
	mu.Unlock()
	if st, err := b.Stat(ctx, "a.txt"); err != nil || st.ETag != "h1" {
		t.Fatalf("Stat after UC recovery = (%+v, %v)", st, err)
	}

	// 3. Cache expires while UC is down -> falls back to stale rs1 host.
	now = now.Add(2 * time.Minute)
	mu.Lock()
	ucStatus = http.StatusServiceUnavailable
	mu.Unlock()
	if st, err := b.Stat(ctx, "a.txt"); err != nil || st.ETag != "h1" {
		t.Fatalf("Stat with stale-while-error fallback = (%+v, %v)", st, err)
	}

	// 4. UC recovers with rs2 -> refreshes cache to rs2.
	mu.Lock()
	ucStatus = http.StatusOK
	rsHost = strings.TrimPrefix(rs2.URL, "http://")
	mu.Unlock()
	if st, err := b.Stat(ctx, "a.txt"); err != nil || st.ETag != "h2" {
		t.Fatalf("Stat after UC refresh to rs2 = (%+v, %v)", st, err)
	}
	mu.Lock()
	gotRS1, gotRS2 := rs1Hits, rs2Hits
	mu.Unlock()
	if gotRS1 != 2 || gotRS2 != 1 {
		t.Fatalf("rs1Hits=%d rs2Hits=%d, want 2 and 1", gotRS1, gotRS2)
	}
}

func TestQiniuSignRequestV2(t *testing.T) {
	b, err := buildQiniuKodoBackend(biz.ObjectStorageConfig{
		Provider:       biz.ObjectStorageProviderQiniuKodo,
		PublicEndpoint: "https://cdn.example.com",
		Bucket:         "bkt",
		AccessKey:      "my-ak",
		SecretKey:      "my-sk",
	})
	if err != nil {
		t.Fatalf("buildQiniuKodoBackend: %v", err)
	}

	// 1. JSON body + sorted X-Qiniu-* headers are included in signing string.
	body := []byte(`{"a":1}`)
	req, _ := http.NewRequest(http.MethodPost, "https://rs-z0.qiniuapi.com/batch?op=1", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Qiniu-Zeta", "2")
	req.Header.Set("x-qiniu-alpha", "1")
	req.Header.Set("X-Other", "ignored")

	wantPlain := "POST /batch?op=1\nHost: rs-z0.qiniuapi.com\nContent-Type: application/json\nX-Qiniu-Alpha: 1\nX-Qiniu-Zeta: 2\n\n{\"a\":1}"
	mac := hmac.New(sha1.New, []byte("my-sk"))
	_, _ = mac.Write([]byte(wantPlain))
	wantAuth := "Qiniu my-ak:" + base64.URLEncoding.EncodeToString(mac.Sum(nil))
	if got := b.signRequestV2(req, body); got != wantAuth {
		t.Fatalf("signRequestV2(json+x-qiniu) = %q, want %q", got, wantAuth)
	}

	// 2. application/octet-stream body is excluded from signing string.
	binReq, _ := http.NewRequest(http.MethodPost, "https://rs-z0.qiniuapi.com/upload", bytes.NewReader([]byte("binary")))
	binReq.Header.Set("Content-Type", "application/octet-stream")
	wantBinPlain := "POST /upload\nHost: rs-z0.qiniuapi.com\nContent-Type: application/octet-stream\n\n"
	mac2 := hmac.New(sha1.New, []byte("my-sk"))
	_, _ = mac2.Write([]byte(wantBinPlain))
	wantBinAuth := "Qiniu my-ak:" + base64.URLEncoding.EncodeToString(mac2.Sum(nil))
	if got := b.signRequestV2(binReq, []byte("binary")); got != wantBinAuth {
		t.Fatalf("signRequestV2(octet-stream) = %q, want %q", got, wantBinAuth)
	}
}
