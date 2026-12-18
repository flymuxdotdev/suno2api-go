package service

import (
	"bytes"
	"context"
	"io"
	stdhttp "net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
)

type fakeReadSeekCloser struct {
	*bytes.Reader
}

func (f fakeReadSeekCloser) Close() error { return nil }

type fakeMediaReader struct {
	lastReq biz.LocalMediaRequest
	file    *biz.LocalMediaFile
	err     error
}

func (f *fakeMediaReader) OpenLocalMedia(_ context.Context, req biz.LocalMediaRequest) (*biz.LocalMediaFile, error) {
	f.lastReq = req
	return f.file, f.err
}

func TestMediaServiceUnitSecurityAndParsing(t *testing.T) {
	modTime := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)

	t.Run("disallows non-GET/HEAD methods with Allow header", func(t *testing.T) {
		svc := NewMediaService(&fakeMediaReader{})
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(stdhttp.MethodDelete, "/media/clips/c1/a.mp3", nil)
		svc.ServeHTTP(rec, req)
		if rec.Code != stdhttp.StatusMethodNotAllowed || rec.Header().Get("Allow") != "GET, HEAD" {
			t.Fatalf("DELETE = %d Allow=%q, want 405 GET, HEAD", rec.Code, rec.Header().Get("Allow"))
		}
	})

	t.Run("empty /media/ returns 404", func(t *testing.T) {
		svc := NewMediaService(&fakeMediaReader{})
		for _, p := range []string{"/media", "/media/"} {
			rec := httptest.NewRecorder()
			svc.ServeHTTP(rec, httptest.NewRequest(stdhttp.MethodGet, p, nil))
			if rec.Code != stdhttp.StatusNotFound {
				t.Fatalf("GET %s = %d, want 404", p, rec.Code)
			}
		}
	})

	t.Run("marks traversal, encoded slash, duplicate and unknown params invalid", func(t *testing.T) {
		for _, raw := range []string{
			"/media/clips/../files/a",
			"/media/clips/a%2fb.mp3",
			"/media/clips/a%5cb.mp3",
			"/media/clips/%61.mp3",
			"/media/clips/a.mp3?exp=1&exp=2&sig=abc",
			"/media/clips/a.mp3?exp=1&sig=abc&extra=1",
			"/media/clips/a.mp3?exp=1;sig=abc",
		} {
			reader := &fakeMediaReader{err: biz.ErrMediaForbidden}
			svc := NewMediaService(reader)
			req := httptest.NewRequest(stdhttp.MethodGet, "http://example.com"+raw, nil)
			req.RequestURI = raw
			rec := httptest.NewRecorder()
			svc.ServeHTTP(rec, req)
			if rec.Code != stdhttp.StatusForbidden || !reader.lastReq.Invalid {
				t.Fatalf("GET %q = %d invalid=%v, want 403 invalid=true", raw, rec.Code, reader.lastReq.Invalid)
			}
		}
	})

	t.Run("forces attachment and octet-stream for active content (JS/HTML/SVG)", func(t *testing.T) {
		for _, tc := range []struct {
			key string
			ct  string
		}{
			{"clips/c1/app.js", "application/javascript"},
			{"clips/c1/page.html", "text/html; charset=utf-8"},
			{"clips/c1/icon.svg", "image/svg+xml"},
			{"files/f1", "text/plain"},
		} {
			reader := &fakeMediaReader{
				file: &biz.LocalMediaFile{
					Content: fakeReadSeekCloser{bytes.NewReader([]byte("payload"))},
					Info: &biz.ObjectInfo{
						Key:          tc.key,
						Size:         7,
						ContentType:  tc.ct,
						ETag:         "etag-1",
						LastModified: modTime,
					},
					Filename:    "evil\r\n/name.html",
					PublicCache: false,
				},
			}
			svc := NewMediaService(reader)
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(stdhttp.MethodGet, "/media/"+tc.key+"?exp=9999999999&sig=ok", nil)
			svc.ServeHTTP(rec, req)
			if rec.Code != stdhttp.StatusOK {
				t.Fatalf("%s = %d, want 200", tc.key, rec.Code)
			}
			if got := rec.Header().Get("Content-Type"); got != "application/octet-stream" {
				t.Fatalf("%s Content-Type = %q, want application/octet-stream", tc.key, got)
			}
			cd := rec.Header().Get("Content-Disposition")
			if !strings.HasPrefix(cd, "attachment") || strings.ContainsAny(cd, "\r\n") {
				t.Fatalf("%s Content-Disposition = %q, want sanitized attachment", tc.key, cd)
			}
			if got := rec.Header().Get("Cache-Control"); got != "private, no-store" {
				t.Fatalf("%s Cache-Control = %q, want private, no-store", tc.key, got)
			}
		}
	})

	t.Run("maps ErrMediaUnavailable to 404 even for malformed query", func(t *testing.T) {
		reader := &fakeMediaReader{err: biz.ErrMediaUnavailable}
		svc := NewMediaService(reader)
		rec := httptest.NewRecorder()
		svc.ServeHTTP(rec, httptest.NewRequest(stdhttp.MethodGet, "/media/clips/c1/a.mp3?bad=1", nil))
		if rec.Code != stdhttp.StatusNotFound {
			t.Fatalf("unavailable = %d, want 404", rec.Code)
		}
		_, _ = io.ReadAll(rec.Body)
	})
}
