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

func TestDetectMediaMagicAndPollMP3Download(t *testing.T) {
	if got := detectMediaMagic([]byte("ID3\x03\x00\x00\x00\x00\x00\x00\x00\x00")); got != "mp3(id3)" {
		t.Fatalf("detectMediaMagic(ID3) = %q, want mp3(id3)", got)
	}
	if got := detectMediaMagic([]byte{0xFF, 0xFB, 0x90, 0x00, 0, 0, 0, 0, 0, 0, 0, 0}); got != "mp3" {
		t.Fatalf("detectMediaMagic(MPEG sync) = %q, want mp3", got)
	}
	if got := detectMediaMagic([]byte{0xFF, 0xF1, 0x50, 0x80, 0, 0, 0, 0, 0, 0, 0, 0}); got != "aac(adts)" {
		t.Fatalf("detectMediaMagic(ADTS) = %q, want aac(adts)", got)
	}
	if got := detectMediaMagic([]byte{0, 0, 0, 0x18, 'f', 't', 'y', 'p', 'M', '4', 'A', ' '}); got != "m4a/mp4" {
		t.Fatalf("detectMediaMagic(M4A) = %q, want m4a/mp4", got)
	}

	calls := 0
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v0/audio/clip-1/download":
			calls++
			w.Header().Set("Content-Type", "application/json")
			if calls == 1 {
				_, _ = w.Write([]byte(`{"status":"processing","format":"mp3","message":"converting"}`))
				return
			}
			_, _ = w.Write([]byte(fmt.Sprintf(`{"status":"ok","format":"mp3","url":"%s/audio.mp3"}`, srvURL)))
		case "/audio.mp3":
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write([]byte{0xFF, 0xFB, 0x90, 0x64, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	c := newProbeClient(srv.URL, "sk-test", 5*time.Second)
	info, _, _, err := pollMP3Download(context.Background(), c, "clip-1", 10*time.Second)
	if err != nil {
		t.Fatalf("pollMP3Download: %v", err)
	}
	if !strings.HasPrefix(info, "mp3") {
		t.Fatalf("pollMP3Download info = %q; want mp3 prefix", info)
	}
	if calls != 3 {
		t.Fatalf("expected 3 download calls (processing + ok + cached ok), got %d", calls)
	}
}
