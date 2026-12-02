package data

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/aapeli/suno2api-go/internal/biz"
)

// mp3Bytes is the start of an MP3 file: an ID3 tag, which the sniffer knows.
var mp3Bytes = append([]byte("ID3\x04\x00\x00\x00\x00\x00\x00"), make([]byte, 64)...)

func remoteAudioErr(t *testing.T, err error) *biz.SunoRemoteAudioError {
	t.Helper()
	var re *biz.SunoRemoteAudioError
	if !errors.As(err, &re) {
		t.Fatalf("err = %v; want a *biz.SunoRemoteAudioError", err)
	}
	return re
}

func TestRemoteAudioFetcherDownloadsAudio(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") != remoteAudioUserAgent {
			t.Errorf("User-Agent = %q", r.Header.Get("User-Agent"))
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", `attachment; filename="my song.mp3"`)
		_, _ = w.Write(mp3Bytes)
	}))
	defer srv.Close()

	got, err := NewRemoteAudioFetcher(WithRemoteAudioAllowLoopback()).FetchAudio(context.Background(), srv.URL+"/a/b.bin", biz.SunoImportMaxBytes)
	if err != nil {
		t.Fatalf("FetchAudio: %v", err)
	}
	if string(got.Data) != string(mp3Bytes) || got.ContentType != "audio/mpeg" || got.Filename != "my song.mp3" {
		t.Fatalf("got = %d bytes, %q, %q", len(got.Data), got.ContentType, got.Filename)
	}
}

func TestRemoteAudioFetcherAnswers(t *testing.T) {
	cases := []struct {
		name      string
		status    int
		ct        string
		body      string
		code      string
		temporary bool
	}{
		{"not found", http.StatusNotFound, "", "", biz.RemoteAudioNotFound, false},
		{"gone", http.StatusGone, "", "", biz.RemoteAudioNotFound, false},
		{"forbidden", http.StatusForbidden, "", "", biz.RemoteAudioForbidden, false},
		{"bad request", http.StatusBadRequest, "", "", biz.RemoteAudioRejected, false},
		{"busy", http.StatusTooManyRequests, "", "", biz.RemoteAudioUnreachable, true},
		{"down", http.StatusServiceUnavailable, "", "", biz.RemoteAudioUnreachable, true},
		{"a web page", http.StatusOK, "text/html; charset=utf-8", "<html>sign in</html>", biz.RemoteAudioNotAudio, false},
		{"an API answer", http.StatusOK, "application/json", `{"error":"x"}`, biz.RemoteAudioNotAudio, false},
		{"empty", http.StatusOK, "audio/mpeg", "", biz.RemoteAudioNotAudio, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tc.ct != "" {
					w.Header().Set("Content-Type", tc.ct)
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			_, err := NewRemoteAudioFetcher(WithRemoteAudioAllowLoopback()).FetchAudio(context.Background(), srv.URL, biz.SunoImportMaxBytes)
			re := remoteAudioErr(t, err)
			if re.Code != tc.code || re.Temporary != tc.temporary {
				t.Fatalf("err = %+v; want %s temporary=%v", re, tc.code, tc.temporary)
			}
		})
	}
}

// Suno decides what audio it takes: a file the sniffer does not know, sent
// without a type that says it is not audio, goes through.
func TestRemoteAudioFetcherLeavesUnknownAudioToSuno(t *testing.T) {
	flac := append([]byte("fLaC"), make([]byte, 64)...)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "audio/flac")
		_, _ = w.Write(flac)
	}))
	defer srv.Close()
	got, err := NewRemoteAudioFetcher(WithRemoteAudioAllowLoopback()).FetchAudio(context.Background(), srv.URL, biz.SunoImportMaxBytes)
	if err != nil || got.ContentType != "audio/flac" {
		t.Fatalf("got = %+v, %v; want the FLAC file passed on", got, err)
	}
}

func TestRemoteAudioFetcherCapsTheSize(t *testing.T) {
	const max = 32
	t.Run("declared", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", strconv.Itoa(max+1))
			_, _ = w.Write(make([]byte, max+1))
		}))
		defer srv.Close()
		_, err := NewRemoteAudioFetcher(WithRemoteAudioAllowLoopback()).FetchAudio(context.Background(), srv.URL, max)
		if re := remoteAudioErr(t, err); re.Code != biz.RemoteAudioTooLarge || re.Temporary {
			t.Fatalf("err = %+v; want source_too_large", re)
		}
	})
	t.Run("undeclared", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.(http.Flusher).Flush() // chunked: no Content-Length
			_, _ = w.Write(make([]byte, max*4))
		}))
		defer srv.Close()
		_, err := NewRemoteAudioFetcher(WithRemoteAudioAllowLoopback()).FetchAudio(context.Background(), srv.URL, max)
		if re := remoteAudioErr(t, err); re.Code != biz.RemoteAudioTooLarge || re.Temporary {
			t.Fatalf("err = %+v; want source_too_large", re)
		}
	})
}

func TestRemoteAudioFetcherFollowsFewRedirects(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hop, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/"))
		if r.URL.Query().Get("stop") == strconv.Itoa(hop) {
			_, _ = w.Write(mp3Bytes)
			return
		}
		http.Redirect(w, r, srv.URL+"/"+strconv.Itoa(hop+1)+"?"+r.URL.RawQuery, http.StatusFound)
	}))
	defer srv.Close()
	f := NewRemoteAudioFetcher(WithRemoteAudioAllowLoopback())
	if _, err := f.FetchAudio(context.Background(), srv.URL+"/0?stop=3", biz.SunoImportMaxBytes); err != nil {
		t.Fatalf("three redirects: %v", err)
	}
	_, err := f.FetchAudio(context.Background(), srv.URL+"/0?stop=4", biz.SunoImportMaxBytes)
	if re := remoteAudioErr(t, err); re.Code != biz.RemoteAudioRejected || re.Temporary {
		t.Fatalf("four redirects: err = %+v; want source_rejected", re)
	}
}

// The real downloader never reaches the gateway's own network: a loopback
// server is not even dialled, directly or through a redirect.
func TestRemoteAudioFetcherBlocksPrivateAddresses(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write(mp3Bytes)
	}))
	defer srv.Close()

	f := NewRemoteAudioFetcher()
	for _, link := range []string{
		srv.URL,
		"http://169.254.169.254/latest/meta-data/",
		"http://[::1]:1/a.mp3",
		"http://10.0.0.1/a.mp3",
	} {
		_, err := f.FetchAudio(context.Background(), link, biz.SunoImportMaxBytes)
		if re := remoteAudioErr(t, err); re.Code != biz.RemoteAudioBlockedAddress || re.Temporary {
			t.Fatalf("%s: err = %+v; want source_blocked_address", link, re)
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("the loopback server was reached %d times", hits.Load())
	}

	// A public-looking test server that redirects into loopback: with only
	// loopback allowed for the first hop, the second is still checked.
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
	}))
	defer redirector.Close()
	_, err := NewRemoteAudioFetcher(WithRemoteAudioAllowLoopback()).FetchAudio(context.Background(), redirector.URL, biz.SunoImportMaxBytes)
	if re := remoteAudioErr(t, err); re.Code != biz.RemoteAudioBlockedAddress {
		t.Fatalf("redirect to metadata: err = %+v; want source_blocked_address", re)
	}
}

func TestRemoteAudioFetcherRefusesOtherSchemes(t *testing.T) {
	f := NewRemoteAudioFetcher()
	for _, link := range []string{"file:///etc/passwd", "ftp://example.com/a.mp3", "https://user:pw@example.com/a.mp3", "not a url"} {
		_, err := f.FetchAudio(context.Background(), link, biz.SunoImportMaxBytes)
		if re := remoteAudioErr(t, err); re.Code != biz.RemoteAudioInvalidURL || re.Temporary {
			t.Fatalf("%s: err = %+v; want source_invalid_url", link, re)
		}
	}
}

func TestIsBlockedSSRFIPForImports(t *testing.T) {
	for _, s := range []string{"127.0.0.1", "::1", "10.1.2.3", "172.16.0.1", "192.168.1.1", "169.254.169.254", "100.64.0.1", "198.18.0.1", "0.0.0.0", "fc00::1", "fe80::1", "::ffff:127.0.0.1"} {
		if !isBlockedSSRFIP(netip.MustParseAddr(s)) {
			t.Errorf("%s is not blocked", s)
		}
	}
	for _, s := range []string{"8.8.8.8", "1.1.1.1", "2606:4700:4700::1111"} {
		if isBlockedSSRFIP(netip.MustParseAddr(s)) {
			t.Errorf("%s is blocked", s)
		}
	}
}
