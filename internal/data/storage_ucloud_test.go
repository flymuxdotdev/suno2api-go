package data

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aapeli/suno2api-go/internal/biz"
)

func expectedUCloudHeaderAuth(ak, sk, method, bucket, key, contentType string) string {
	sigData := method + "\n\n" + contentType + "\n\n/" + bucket + "/" + key
	mac := hmac.New(sha1.New, []byte(sk))
	_, _ = mac.Write([]byte(sigData))
	return "UCloud " + ak + ":" + base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func TestUCloudUS3BackendRoundTripAndMultipart(t *testing.T) {
	const (
		bucket = "example-bucket"
		prefix = "suno2api"
		ak     = "TOKEN_pub_123"
		sk     = "priv_secret_456"
	)

	var (
		mu      sync.Mutex
		objects = map[string][]byte{}
		ctypes  = map[string]string{}
		parts   = map[int][]byte{}
		inited  bool
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimPrefix(r.URL.Path, "/")
		wantAuth := expectedUCloudHeaderAuth(ak, sk, r.Method, bucket, key, r.Header.Get("Content-Type"))
		if got := r.Header.Get("Authorization"); got != wantAuth {
			t.Errorf("%s %s Authorization = %q, want %q", r.Method, r.URL.String(), got, wantAuth)
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"RetCode":-148643,"ErrMsg":"invalid signature"}`))
			return
		}

		mu.Lock()
		defer mu.Unlock()

		// Connectivity test: GET /?list&limit=1
		if r.Method == http.MethodGet && r.URL.Query().Has("list") && key == "" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"BucketName":"example-bucket","DataSet":[]}`))
			return
		}

		// Multipart initiate: POST /<key>?uploads
		if r.Method == http.MethodPost && r.URL.Query().Has("uploads") {
			inited = true
			parts = map[int][]byte{}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"UploadId":"up-123","BlkSize":4}`))
			return
		}

		// Multipart upload part (0-based): PUT /<key>?uploadId=up-123&partNumber=N
		if r.Method == http.MethodPut && r.URL.Query().Get("uploadId") == "up-123" {
			var partNum int
			if _, err := fmt.Sscanf(r.URL.Query().Get("partNumber"), "%d", &partNum); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			body, _ := io.ReadAll(r.Body)
			parts[partNum] = body
			w.Header().Set("ETag", fmt.Sprintf(`"etag-%d"`, partNum))
			w.WriteHeader(http.StatusOK)
			return
		}

		// Multipart finish: POST /<key>?uploadId=up-123
		if r.Method == http.MethodPost && r.URL.Query().Get("uploadId") == "up-123" {
			etagList, _ := io.ReadAll(r.Body)
			if string(etagList) != "etag-0,etag-1,etag-2" {
				t.Errorf("FinishMultipartUpload body = %q, want etag-0,etag-1,etag-2", string(etagList))
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			var combined []byte
			for i := 0; i < len(parts); i++ {
				combined = append(combined, parts[i]...)
			}
			objects[key] = combined
			ctypes[key] = r.Header.Get("Content-Type")
			w.Header().Set("ETag", `"final-etag"`)
			w.WriteHeader(http.StatusOK)
			return
		}

		switch r.Method {
		case http.MethodPut:
			body, _ := io.ReadAll(r.Body)
			objects[key] = body
			ctypes[key] = r.Header.Get("Content-Type")
			w.Header().Set("ETag", `"single-etag"`)
			w.WriteHeader(http.StatusOK)
		case http.MethodHead:
			data, ok := objects[key]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", ctypes[key])
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(data)))
			w.Header().Set("ETag", `"single-etag"`)
			w.Header().Set("Last-Modified", time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC).Format(http.TimeFormat))
			w.WriteHeader(http.StatusOK)
		case http.MethodGet:
			data, ok := objects[key]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", ctypes[key])
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(data)
		case http.MethodDelete:
			if _, ok := objects[key]; !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			delete(objects, key)
			delete(ctypes, key)
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer srv.Close()

	b, err := buildUCloudUS3Backend(biz.ObjectStorageConfig{
		Provider:       biz.ObjectStorageProviderUCloudUS3,
		Endpoint:       srv.URL,
		PublicEndpoint: "https://cdn.example.com",
		Region:         "us-ca",
		Bucket:         bucket,
		AccessKey:      ak,
		SecretKey:      sk,
		KeyPrefix:      prefix,
	})
	if err != nil {
		t.Fatalf("buildUCloudUS3Backend: %v", err)
	}
	fixedNow := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	b.now = func() time.Time { return fixedNow }

	ctx := context.Background()

	// 1. Connectivity test.
	exists, err := b.Test(ctx)
	if err != nil || !exists {
		t.Fatalf("Test = (%v, %v), want (true, nil)", exists, err)
	}

	// 2. Single PUT + Stat + Open.
	info, err := b.Put(ctx, "clips/c1/cover.jpg", strings.NewReader("jpeg-bytes"), 10, "image/jpeg")
	if err != nil || info.ETag != "single-etag" || info.Size != 10 {
		t.Fatalf("Put single = (%+v, %v)", info, err)
	}
	st, err := b.Stat(ctx, "clips/c1/cover.jpg")
	if err != nil || st.Size != 10 || st.ContentType != "image/jpeg" {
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

	// 3. Streaming unknown-length multipart PUT (10 bytes across BlkSize=4 => parts 0,1,2).
	mpInfo, err := b.Put(ctx, "clips/c1/audio.wav", bytes.NewReader([]byte("0123456789")), -1, "audio/wav")
	if err != nil || !inited || mpInfo.Size != 10 || mpInfo.ETag != "final-etag" {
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

	// 4. PresignGet uses PublicEndpoint (custom CDN), native HMAC-SHA1 signature, and ufileattname.
	signedGet, err := b.PresignGet(ctx, "clips/c1/audio.wav", time.Hour, "测试歌曲.wav")
	if err != nil {
		t.Fatalf("PresignGet: %v", err)
	}
	parsedGet, err := url.Parse(signedGet)
	if err != nil {
		t.Fatalf("parse signedGet: %v", err)
	}
	if parsedGet.Scheme != "https" || parsedGet.Host != "cdn.example.com" || parsedGet.Path != "/suno2api/clips/c1/audio.wav" {
		t.Fatalf("unexpected PresignGet base: %s", signedGet)
	}
	wantExpires := fmt.Sprintf("%d", fixedNow.Add(time.Hour).Unix())
	wantSigData := "GET\n\n\n" + wantExpires + "\n/example-bucket/suno2api/clips/c1/audio.wav"
	mac := hmac.New(sha1.New, []byte(sk))
	_, _ = mac.Write([]byte(wantSigData))
	wantSig := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	q := parsedGet.Query()
	if q.Get("UCloudPublicKey") != ak || q.Get("Expires") != wantExpires || q.Get("Signature") != wantSig || q.Get("ufileattname") != "测试歌曲.wav" {
		t.Fatalf("unexpected PresignGet query: %v", q)
	}

	// 5. PresignPut targets s3-<region>.ufileos.com with S3 SigV4 parameters.
	signedPut, err := b.PresignPut(ctx, "uploads/sessions/s1", 15*time.Minute)
	if err != nil {
		t.Fatalf("PresignPut: %v", err)
	}
	parsedPut, err := url.Parse(signedPut)
	if err != nil {
		t.Fatalf("parse signedPut: %v", err)
	}
	if parsedPut.Host != "example-bucket.s3-us-ca.ufileos.com" || parsedPut.Path != "/suno2api/uploads/sessions/s1" {
		t.Fatalf("unexpected PresignPut target: %s", signedPut)
	}
	if parsedPut.Query().Get("X-Amz-Algorithm") != "AWS4-HMAC-SHA256" {
		t.Fatalf("expected SigV4 X-Amz-Algorithm in PresignPut: %s", signedPut)
	}

	// 6. Delete + idempotent Delete + 404 mapping.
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

func TestUCloudUS3TestErrorClassification(t *testing.T) {
	for _, tc := range []struct {
		name       string
		status     int
		wantExists bool
		wantErr    error
	}{
		{name: "ok", status: http.StatusOK, wantExists: true},
		{name: "missing_bucket", status: http.StatusNotFound, wantExists: false},
		{name: "unauthorized", status: http.StatusUnauthorized, wantErr: biz.ErrObjectStorageAuthFailed},
		{name: "forbidden", status: http.StatusForbidden, wantErr: biz.ErrObjectStorageAccessDenied},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
			}))
			defer srv.Close()

			exists, err := NewObjectStorageTester().Test(context.Background(), biz.ObjectStorageConfig{
				Provider:  biz.ObjectStorageProviderUCloudUS3,
				Endpoint:  srv.URL,
				Region:    "us-ca",
				Bucket:    "example-bucket",
				AccessKey: "ak",
				SecretKey: "sk",
			})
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
