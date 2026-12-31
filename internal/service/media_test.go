package service

import (
	"bytes"
	"context"
	"io"
	stdhttp "net/http"
	"net/http/httptest"
	"strconv"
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
	calls   int
	lastReq biz.LocalMediaRequest
	file    *biz.LocalMediaFile
	err     error
}

func (f *fakeMediaReader) OpenLocalMedia(_ context.Context, req biz.LocalMediaRequest) (*biz.LocalMediaFile, error) {
	f.calls++
	f.lastReq = req
	return f.file, f.err
}

func TestMediaServiceUnitSecurityAndParsing(t *testing.T) {
	modTime := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)

	t.Run("disallows non-GET/HEAD methods with Allow header and no-store", func(t *testing.T) {
		svc := NewMediaService(&fakeMediaReader{})
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(stdhttp.MethodDelete, "/media/clips/c1/a.mp3", nil)
		svc.ServeHTTP(rec, req)
		if rec.Code != stdhttp.StatusMethodNotAllowed || rec.Header().Get("Allow") != "GET, HEAD" || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("DELETE = %d Allow=%q CC=%q, want 405 GET, HEAD no-store", rec.Code, rec.Header().Get("Allow"), rec.Header().Get("Cache-Control"))
		}
	})

	t.Run("empty /media/ returns 404 with no-store", func(t *testing.T) {
		svc := NewMediaService(&fakeMediaReader{})
		for _, p := range []string{"/media", "/media/"} {
			rec := httptest.NewRecorder()
			svc.ServeHTTP(rec, httptest.NewRequest(stdhttp.MethodGet, p, nil))
			if rec.Code != stdhttp.StatusNotFound || rec.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("GET %s = %d CC=%q, want 404 no-store", p, rec.Code, rec.Header().Get("Cache-Control"))
			}
		}
	})

	t.Run("rejects malformed paths with 400 and duplicate/unknown signed params with 403 directly without calling reader", func(t *testing.T) {
		for _, tc := range []struct {
			raw        string
			wantStatus int
		}{
			{"/media/clips/../files/a", stdhttp.StatusBadRequest},
			{"/media/clips/a%2fb.mp3", stdhttp.StatusBadRequest},
			{"/media/clips/a%5cb.mp3", stdhttp.StatusBadRequest},
			{"/media/clips/a.mp3?exp=1;sig=abc", stdhttp.StatusBadRequest},
			{"/media/clips/a.mp3?exp=1&exp=2&sig=abc", stdhttp.StatusForbidden},
			{"/media/clips/a.mp3?exp=1&sig=abc&extra=1", stdhttp.StatusForbidden},
		} {
			reader := &fakeMediaReader{}
			svc := NewMediaService(reader)
			req := httptest.NewRequest(stdhttp.MethodGet, "http://example.com"+tc.raw, nil)
			req.RequestURI = tc.raw
			rec := httptest.NewRecorder()
			svc.ServeHTTP(rec, req)
			if rec.Code != tc.wantStatus || reader.calls != 0 || rec.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("GET %q = %d calls=%d CC=%q, want %d calls=0 no-store", tc.raw, rec.Code, reader.calls, rec.Header().Get("Cache-Control"), tc.wantStatus)
			}
		}
	})

	t.Run("unsigned requests ignore extraneous query params and return public Cache-Control", func(t *testing.T) {
		reader := &fakeMediaReader{
			file: &biz.LocalMediaFile{
				Content: fakeReadSeekCloser{bytes.NewReader([]byte("ID3audio"))},
				Info: &biz.ObjectInfo{
					Key:          "clips/c1/audio.mp3",
					Size:         8,
					ContentType:  "audio/mpeg",
					ETag:         "etag-pub",
					LastModified: modTime,
				},
				Public: true,
			},
		}
		svc := NewMediaService(reader)
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(stdhttp.MethodGet, "/media/clips/c1/audio.mp3?_t=123&v=1", nil)
		svc.ServeHTTP(rec, req)
		if rec.Code != stdhttp.StatusOK || reader.calls != 1 || reader.lastReq.HasExp || reader.lastReq.HasSig {
			t.Fatalf("public GET with extra query = %d calls=%d req=%+v, want 200", rec.Code, reader.calls, reader.lastReq)
		}
		if got := rec.Header().Get("Cache-Control"); got != "public, max-age=86400" {
			t.Fatalf("public Cache-Control = %q, want public, max-age=86400", got)
		}
		if got := rec.Header().Get("Content-Disposition"); got != "" {
			t.Fatalf("inline public audio Content-Disposition = %q, want empty", got)
		}
	})

	t.Run("private signed Cache-Control reflects remaining TTL bounded to [0, 3600]", func(t *testing.T) {
		cases := []struct {
			name      string
			expiresAt time.Time
			minAge    int
			maxAge    int
		}{
			{"short ttl", time.Now().Add(120 * time.Second), 115, 120},
			{"capped at 3600", time.Now().Add(4 * time.Hour), 3600, 3600},
			{"expired or zero floored at 0", time.Time{}, 0, 0},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				reader := &fakeMediaReader{
					file: &biz.LocalMediaFile{
						Content: fakeReadSeekCloser{bytes.NewReader([]byte("ID3audio"))},
						Info: &biz.ObjectInfo{
							Key:          "clips/c1/audio.mp3",
							Size:         8,
							ContentType:  "audio/mpeg",
							ETag:         "etag-priv",
							LastModified: modTime,
						},
						Public:    false,
						ExpiresAt: tc.expiresAt,
					},
				}
				svc := NewMediaService(reader)
				rec := httptest.NewRecorder()
				req := httptest.NewRequest(stdhttp.MethodGet, "/media/clips/c1/audio.mp3?exp=9999999999&sig=ok", nil)
				svc.ServeHTTP(rec, req)
				if rec.Code != stdhttp.StatusOK {
					t.Fatalf("status = %d, want 200", rec.Code)
				}
				cc := rec.Header().Get("Cache-Control")
				if !strings.HasPrefix(cc, "private, max-age=") {
					t.Fatalf("Cache-Control = %q, want private, max-age=...", cc)
				}
				n, err := strconv.Atoi(strings.TrimPrefix(cc, "private, max-age="))
				if err != nil || n < tc.minAge || n > tc.maxAge {
					t.Fatalf("Cache-Control max-age = %q (%d), want in [%d, %d]", cc, n, tc.minAge, tc.maxAge)
				}
			})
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
					Filename:  "evil\r\n/name.html",
					ExpiresAt: time.Now().Add(300 * time.Second),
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
			if got := rec.Header().Get("Cache-Control"); !strings.HasPrefix(got, "private, max-age=") {
				t.Fatalf("%s Cache-Control = %q, want private, max-age=...", tc.key, got)
			}
		}
	})

	t.Run("maps ErrMediaUnavailable to 404 with no-store", func(t *testing.T) {
		reader := &fakeMediaReader{err: biz.ErrMediaUnavailable}
		svc := NewMediaService(reader)
		rec := httptest.NewRecorder()
		svc.ServeHTTP(rec, httptest.NewRequest(stdhttp.MethodGet, "/media/clips/c1/a.mp3?bad=1", nil))
		if rec.Code != stdhttp.StatusNotFound || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("unavailable = %d CC=%q, want 404 no-store", rec.Code, rec.Header().Get("Cache-Control"))
		}
		_, _ = io.ReadAll(rec.Body)
	})
}
