package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestFetchMediaPrefixRangeAndWAVHeader(t *testing.T) {
	wav := makeSyntheticWAV(2.0)

	t.Run("206 Partial Content", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if got := r.Header.Get("Range"); got != "bytes=0-65535" {
				t.Errorf("Range header = %q; want bytes=0-65535", got)
			}
			end := min(len(wav), 65536)
			w.Header().Set("Content-Type", "audio/wav")
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", end-1, len(wav)))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(wav[:end])
		}))
		defer srv.Close()

		c := newProbeClient(srv.URL, "", 5*time.Second)
		raw, ct, total, err := c.fetchMediaPrefix(context.Background(), srv.URL+"/clip.wav", 64<<10)
		if err != nil {
			t.Fatalf("fetchMediaPrefix: %v", err)
		}
		if ct != "audio/wav" || total != int64(len(wav)) || len(raw) != min(len(wav), 65536) {
			t.Fatalf("got ct=%q total=%d len=%d; want audio/wav %d %d", ct, total, len(raw), len(wav), min(len(wav), 65536))
		}
		info, err := verifyWAVHeader(raw, total)
		if err != nil {
			t.Fatalf("verifyWAVHeader: %v", err)
		}
		if !strings.Contains(info, "2.0s") {
			t.Errorf("verifyWAVHeader info = %q; want duration 2.0s", info)
		}
	})

	t.Run("200 OK fallback", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "audio/wav")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(wav)
		}))
		defer srv.Close()

		c := newProbeClient(srv.URL, "", 5*time.Second)
		raw, _, total, err := c.fetchMediaPrefix(context.Background(), srv.URL+"/clip.wav", 64<<10)
		if err != nil {
			t.Fatalf("fetchMediaPrefix: %v", err)
		}
		if len(raw) != min(len(wav), 65536) {
			t.Fatalf("len(raw) = %d; want %d", len(raw), min(len(wav), 65536))
		}
		info, err := verifyWAVHeader(raw, total)
		if err != nil {
			t.Fatalf("verifyWAVHeader: %v", err)
		}
		if !strings.Contains(info, "2.0s") {
			t.Errorf("verifyWAVHeader info = %q; want duration 2.0s", info)
		}
	})
}
