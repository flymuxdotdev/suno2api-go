package server

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/conf"
	"github.com/flymuxdotdev/suno2api-go/internal/pkg/secure"
	"github.com/flymuxdotdev/suno2api-go/internal/service"

	"github.com/google/uuid"
)

// The /v0/files routes take no session or CSRF header, refuse a caller
// without an API key before anything runs, and take a file only as multipart.
func TestV0FileRoutes(t *testing.T) {
	keyUC := biz.NewSunoAPIKeyUsecase(nil)
	gwUC := biz.NewSunoGatewayUsecase(keyUC, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	metrics, cleanup, err := NewMetrics(&conf.Server{})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	srv := NewHTTPServer(&conf.Server{Http: &conf.Server_HTTP{}}, &Services{
		SunoGateway:   service.NewSunoGatewayService(gwUC, biz.NewSunoFileUsecase(nil, nil, nil, nil, keyUC, nil), nil),
		Authenticator: service.NewAuthenticator(nil, nil),
	}, metrics)

	for _, tc := range []struct{ method, path, body string }{
		{http.MethodPost, "/v0/files", `{"file_url":"https://example.com/a.mp3"}`},
		{http.MethodGet, "/v0/files/" + uuid.NewString(), ""},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), `"code":"unauthorized"`) {
			t.Errorf("%s %s: status=%d body=%s; want 401 unauthorized", tc.method, tc.path, rec.Code, rec.Body)
		}
	}

	// With a key, a multipart file streams through to the usecase: an empty
	// one is refused there.
	repo, store := &memFileRepo{files: map[uuid.UUID]*biz.SunoFile{}}, &countingStore{objects: map[string]int64{}}
	srv = NewHTTPServer(&conf.Server{Http: &conf.Server_HTTP{}}, &Services{
		SunoGateway:   service.NewSunoGatewayService(gwUC, biz.NewSunoFileUsecase(repo, store, nil, nil, biz.NewSunoAPIKeyUsecase(oneKeyRepo{}), nil), nil),
		Authenticator: service.NewAuthenticator(nil, nil),
	}, metrics)
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if _, err := mw.CreateFormFile("file", "empty.wav"); err != nil {
		t.Fatal(err)
	}
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/v0/files", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+routeTestKey)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "file is empty") {
		t.Errorf("empty multipart file: status=%d body=%s; want 400 file is empty", rec.Code, rec.Body)
	}

	// A file larger than the old 32 MiB request limit is stored as it
	// arrives, and ready in the reply.
	const size = 33 << 20
	body, contentType := multipartStream("big.wav", io.LimitReader(zeros{}, size))
	req = httptest.NewRequest(http.MethodPost, "/v0/files", body)
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Authorization", "Bearer "+routeTestKey)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"ready"`) || !strings.Contains(rec.Body.String(), fmt.Sprintf(`"size":%d`, size)) {
		t.Fatalf("33 MiB upload: status=%d body=%s; want 200 ready", rec.Code, rec.Body)
	}
	if len(store.objects) != 1 || len(repo.files) != 1 {
		t.Fatalf("after the upload: objects %v, files %d", store.objects, len(repo.files))
	}

	// Even the uploading key cannot delete a stored file.
	for id := range repo.files {
		req := httptest.NewRequest(http.MethodDelete, "/v0/files/"+id.String(), nil)
		req.Header.Set("Authorization", "Bearer "+routeTestKey)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusMethodNotAllowed && rec.Code != http.StatusNotFound {
			t.Fatalf("DELETE file: status=%d body=%s", rec.Code, rec.Body)
		}
		if len(store.objects) != 1 || len(repo.files) != 1 {
			t.Fatal("DELETE removed the file or its bytes")
		}
	}

	// One past 80 MiB is refused, whether its size is declared or not, and
	// leaves nothing behind.
	for _, declared := range []bool{true, false} {
		body, contentType := multipartStream("huge.wav", io.LimitReader(zeros{}, biz.SunoFileMaxBytes+1))
		req = httptest.NewRequest(http.MethodPost, "/v0/files", body)
		req.Header.Set("Content-Type", contentType)
		req.Header.Set("Authorization", "Bearer "+routeTestKey)
		req.ContentLength = -1
		if declared {
			req.ContentLength = maxV0FileUploadBodyBytes + 1
		}
		rec = httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Errorf("upload past 80 MiB (size declared: %v): status=%d body=%s; want 413", declared, rec.Code, rec.Body)
		}
	}
	if len(store.objects) != 1 || len(repo.files) != 1 {
		t.Fatalf("after refused uploads: objects %v, files %d; want only the first file", store.objects, len(repo.files))
	}

	// Base64 in JSON is not a way in.
	req = httptest.NewRequest(http.MethodPost, "/v0/files", strings.NewReader(`{"file":"aGVsbG8=","filename":"a.wav"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+routeTestKey)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `multipart/form-data part \"file\"`) {
		t.Errorf("JSON file: status=%d body=%s; want 400", rec.Code, rec.Body)
	}
}

// multipartStream is a multipart body with one file part, written as it is
// read.
func multipartStream(filename string, content io.Reader) (io.Reader, string) {
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	go func() {
		part, err := mw.CreateFormFile("file", filename)
		if err == nil {
			_, err = io.Copy(part, content)
		}
		if err == nil {
			err = mw.Close()
		}
		pw.CloseWithError(err)
	}()
	return pr, mw.FormDataContentType()
}

// countingStore keeps only the size of what it stores.
type countingStore struct {
	mu      sync.Mutex
	objects map[string]int64
}

func (s *countingStore) Put(_ context.Context, key string, r io.Reader, _ int64, _ string) (*biz.ObjectInfo, error) {
	n, err := io.Copy(io.Discard, r)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.objects[key] = n
	return &biz.ObjectInfo{Key: key, Size: n}, nil
}

func (s *countingStore) Open(context.Context, string) (io.ReadCloser, error) {
	return nil, biz.ErrObjectNotFound
}

func (s *countingStore) Stat(context.Context, string) (*biz.ObjectInfo, error) {
	return nil, biz.ErrObjectNotFound
}

func (s *countingStore) Delete(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.objects, key)
	return nil
}

func (s *countingStore) PresignGet(context.Context, string, time.Duration, string) (string, error) {
	return "", nil
}

// memFileRepo is enough of a biz.SunoFileRepo to store uploads.
type memFileRepo struct {
	biz.SunoFileRepo
	mu    sync.Mutex
	files map[uuid.UUID]*biz.SunoFile
}

func (r *memFileRepo) Create(_ context.Context, f *biz.SunoFile) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := *f
	r.files[f.ID] = &cp
	return nil
}

func (r *memFileRepo) Delete(_ context.Context, id uuid.UUID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.files, id)
	return nil
}

func (r *memFileRepo) UpdateStatus(_ context.Context, id uuid.UUID, from string, upd biz.SunoFileUpdate) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	f, ok := r.files[id]
	if !ok || f.Status != from {
		return false, nil
	}
	f.Status = upd.Status
	if upd.Size != nil {
		f.Size = *upd.Size
	}
	return true, nil
}

const routeTestKey = "sk-route-test"

// oneKeyRepo knows one API key, routeTestKey.
type oneKeyRepo struct{ biz.SunoAPIKeyRepo }

func (oneKeyRepo) GetByHash(_ context.Context, hash string) (*biz.SunoAPIKey, error) {
	if hash != secure.HashToken(routeTestKey) {
		return nil, biz.ErrSunoAPIKeyNotFound
	}
	return &biz.SunoAPIKey{ID: uuid.New(), Name: "route test"}, nil
}
