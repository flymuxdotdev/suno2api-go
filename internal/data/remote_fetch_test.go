package data

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aapeli/suno2api-go/internal/biz"
)

// mp3Bytes is the start of an MP3 file: an ID3 tag, which the sniffer knows.
var mp3Bytes = append([]byte("ID3\x04\x00\x00\x00\x00\x00\x00"), make([]byte, 64)...)

type memRemoteObjectStore struct {
	mu      sync.Mutex
	objects map[string][]byte
}

func newMemRemoteObjectStore() *memRemoteObjectStore {
	return &memRemoteObjectStore{objects: map[string][]byte{}}
}

func (s *memRemoteObjectStore) Put(_ context.Context, key string, r io.Reader, _ int64, ct string) (*biz.ObjectInfo, error) {
	b, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.objects[key] = b
	s.mu.Unlock()
	return &biz.ObjectInfo{Key: key, Size: int64(len(b)), ContentType: ct}, nil
}

func (s *memRemoteObjectStore) Open(_ context.Context, key string) (io.ReadCloser, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.objects[key]
	if !ok {
		return nil, biz.ErrObjectNotFound
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}

func (s *memRemoteObjectStore) Stat(_ context.Context, key string) (*biz.ObjectInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.objects[key]
	if !ok {
		return nil, biz.ErrObjectNotFound
	}
	return &biz.ObjectInfo{Key: key, Size: int64(len(b))}, nil
}

func (s *memRemoteObjectStore) Delete(_ context.Context, key string) error {
	s.mu.Lock()
	delete(s.objects, key)
	s.mu.Unlock()
	return nil
}

func (s *memRemoteObjectStore) PresignGet(context.Context, string, time.Duration, string) (string, error) {
	return "", nil
}

func (s *memRemoteObjectStore) PresignPut(context.Context, string, time.Duration) (string, error) {
	return "", nil
}

func remoteFetchErr(t *testing.T, err error) *biz.SunoRemoteFetchError {
	t.Helper()
	var re *biz.SunoRemoteFetchError
	if !errors.As(err, &re) {
		t.Fatalf("err = %v; want a *biz.SunoRemoteFetchError", err)
	}
	return re
}

func TestRemoteFetcherDownloadsAFile(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") != remoteFetchUserAgent {
			t.Errorf("User-Agent = %q", r.Header.Get("User-Agent"))
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", `attachment; filename="my song.mp3"`)
		_, _ = w.Write(mp3Bytes)
	}))
	defer srv.Close()

	store := newMemRemoteObjectStore()
	got, err := NewRemoteFetcher(WithRemoteFetchAllowLoopback()).FetchToStore(context.Background(), srv.URL+"/a/b.bin", biz.SunoFileMaxBytes, store, "files/f1")
	if err != nil {
		t.Fatalf("FetchToStore: %v", err)
	}
	if string(store.objects["files/f1"]) != string(mp3Bytes) || got.Filename != "my song.mp3" || got.Size != int64(len(mp3Bytes)) {
		t.Fatalf("got = %+v, stored = %d bytes", got, len(store.objects["files/f1"]))
	}
}

func TestRemoteFetcherAnswers(t *testing.T) {
	cases := []struct {
		name      string
		status    int
		ct        string
		body      string
		code      string
		temporary bool
	}{
		{"not found", http.StatusNotFound, "", "", biz.RemoteFetchNotFound, false},
		{"gone", http.StatusGone, "", "", biz.RemoteFetchNotFound, false},
		{"forbidden", http.StatusForbidden, "", "", biz.RemoteFetchForbidden, false},
		{"bad request", http.StatusBadRequest, "", "", biz.RemoteFetchRejected, false},
		{"busy", http.StatusTooManyRequests, "", "", biz.RemoteFetchUnreachable, true},
		{"down", http.StatusServiceUnavailable, "", "", biz.RemoteFetchUnreachable, true},
		{"empty", http.StatusOK, "audio/mpeg", "", biz.RemoteFetchEmpty, false},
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
			store := newMemRemoteObjectStore()
			_, err := NewRemoteFetcher(WithRemoteFetchAllowLoopback()).FetchToStore(context.Background(), srv.URL, biz.SunoFileMaxBytes, store, "k")
			re := remoteFetchErr(t, err)
			if re.Code != tc.code || re.Temporary != tc.temporary {
				t.Fatalf("err = %+v; want %s temporary=%v", re, tc.code, tc.temporary)
			}
			// Upstream HTTP status codes must not leak into client-facing messages.
			if tc.status >= 400 && strings.Contains(re.Message, strconv.Itoa(tc.status)) {
				t.Fatalf("error message %q leaked raw HTTP status %d", re.Message, tc.status)
			}
		})
	}
}

// The downloader judges nothing about a file: what it is, is for the
// operation that uses it (and Suno) to find out. A page or an API answer is
// stored as it came.
func TestRemoteFetcherStoresAnyFileAsItIs(t *testing.T) {
	for _, tc := range []struct{ ct, body string }{
		{"audio/flac", "fLaC" + strings.Repeat("\x00", 64)},
		{"text/html; charset=utf-8", "<html>sign in</html>"},
		{"application/json", `{"error":"x"}`},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", tc.ct)
			_, _ = w.Write([]byte(tc.body))
		}))
		store := newMemRemoteObjectStore()
		got, err := NewRemoteFetcher(WithRemoteFetchAllowLoopback()).FetchToStore(context.Background(), srv.URL, biz.SunoFileMaxBytes, store, "k")
		srv.Close()
		if err != nil || string(store.objects["k"]) != tc.body || got.Size != int64(len(tc.body)) {
			t.Fatalf("%s: got = %+v, %v; want the bytes stored as they came", tc.ct, got, err)
		}
	}
}

func TestRemoteFetcherCapsTheSize(t *testing.T) {
	const max = 32
	t.Run("declared", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", strconv.Itoa(max+1))
			_, _ = w.Write(make([]byte, max+1))
		}))
		defer srv.Close()
		store := newMemRemoteObjectStore()
		_, err := NewRemoteFetcher(WithRemoteFetchAllowLoopback()).FetchToStore(context.Background(), srv.URL, max, store, "k")
		if re := remoteFetchErr(t, err); re.Code != biz.RemoteFetchTooLarge || re.Temporary {
			t.Fatalf("err = %+v; want source_too_large", re)
		}
		if _, ok := store.objects["k"]; ok {
			t.Fatal("oversized file should not be stored")
		}
	})
	t.Run("undeclared", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.(http.Flusher).Flush() // chunked: no Content-Length
			_, _ = w.Write(make([]byte, max*64))
		}))
		defer srv.Close()
		store := newMemRemoteObjectStore()
		_, err := NewRemoteFetcher(WithRemoteFetchAllowLoopback()).FetchToStore(context.Background(), srv.URL, max, store, "k")
		if re := remoteFetchErr(t, err); re.Code != biz.RemoteFetchTooLarge || re.Temporary {
			t.Fatalf("err = %+v; want source_too_large", re)
		}
		if _, ok := store.objects["k"]; ok {
			t.Fatal("partial oversized file should be deleted")
		}
	})
}

func TestRemoteFetcherFollowsFewRedirects(t *testing.T) {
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
	f := NewRemoteFetcher(WithRemoteFetchAllowLoopback())
	store := newMemRemoteObjectStore()
	if _, err := f.FetchToStore(context.Background(), srv.URL+"/0?stop=3", biz.SunoFileMaxBytes, store, "k"); err != nil {
		t.Fatalf("three redirects: %v", err)
	}
	_, err := f.FetchToStore(context.Background(), srv.URL+"/0?stop=4", biz.SunoFileMaxBytes, store, "k2")
	if re := remoteFetchErr(t, err); re.Code != biz.RemoteFetchRejected || re.Temporary {
		t.Fatalf("four redirects: err = %+v; want source_rejected", re)
	}
}

// The real downloader never reaches the gateway's own network or non-standard
// ports: a loopback server or disallowed port is never dialled, directly or
// through a redirect.
func TestRemoteFetcherBlocksPrivateAddressesAndPorts(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write(mp3Bytes)
	}))
	defer srv.Close()

	f := NewRemoteFetcher()
	store := newMemRemoteObjectStore()
	for _, link := range []string{
		srv.URL,
		"http://169.254.169.254/latest/meta-data/",
		"http://[::1]:1/a.mp3",
		"http://10.0.0.1/a.mp3",
		"http://[64:ff9b::a00:1]/a.mp3",
		"http://8.8.8.8:8080/a.mp3",
		"https://8.8.8.8:8443/a.mp3",
	} {
		_, err := f.FetchToStore(context.Background(), link, biz.SunoFileMaxBytes, store, "k")
		if re := remoteFetchErr(t, err); re.Code != biz.RemoteFetchBlockedAddress || re.Temporary {
			t.Fatalf("%s: err = %+v; want source_blocked_address", link, re)
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("the loopback server was reached %d times", hits.Load())
	}

	// Redirect to cloud metadata or non-standard port is blocked.
	for _, target := range []string{
		"http://169.254.169.254/latest/meta-data/",
		"http://8.8.8.8:9000/secret",
	} {
		redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, target, http.StatusFound)
		}))
		_, err := NewRemoteFetcher(WithRemoteFetchAllowLoopback()).FetchToStore(context.Background(), redirector.URL, biz.SunoFileMaxBytes, store, "k")
		redirector.Close()
		if re := remoteFetchErr(t, err); re.Code != biz.RemoteFetchBlockedAddress {
			t.Fatalf("redirect to %s: err = %+v; want source_blocked_address", target, re)
		}
	}
}

func TestRemoteFetcherRefusesOtherSchemes(t *testing.T) {
	f := NewRemoteFetcher()
	store := newMemRemoteObjectStore()
	for _, link := range []string{"file:///etc/passwd", "ftp://example.com/a.mp3", "https://user:pw@example.com/a.mp3", "not a url"} {
		_, err := f.FetchToStore(context.Background(), link, biz.SunoFileMaxBytes, store, "k")
		if re := remoteFetchErr(t, err); re.Code != biz.RemoteFetchInvalidURL || re.Temporary {
			t.Fatalf("%s: err = %+v; want source_invalid_url", link, re)
		}
	}
}

func TestIsBlockedSSRFIPForFileLinks(t *testing.T) {
	blocked := []string{
		"0.0.0.0", "0.1.2.3",
		"10.1.2.3", "100.64.0.1", "127.0.0.1",
		"169.254.169.254", "172.16.0.1",
		"192.0.0.1", "192.0.2.1", "192.88.99.1", "192.168.1.1",
		"198.18.0.1", "198.51.100.1", "203.0.113.1",
		"224.0.0.1", "240.0.0.1", "255.255.255.255",
		"::", "::1", "::ffff:127.0.0.1", "::ffff:10.0.0.1",
		"64:ff9b::a00:1", "64:ff9b:1::a00:1",
		"100::1", "fc00::1", "fe80::1", "ff02::1",
		"2001::1", "2001:2::1", "2001:10::1", "2001:20::1", "2001:db8::1",
		"2002:a00:1::1", "3fff::1",
	}
	for _, s := range blocked {
		if !isBlockedSSRFIP(netip.MustParseAddr(s)) {
			t.Errorf("%s is not blocked", s)
		}
	}
	allowed := []string{"8.8.8.8", "1.1.1.1", "2606:4700:4700::1111", "2001:4860:4860::8888"}
	for _, s := range allowed {
		if isBlockedSSRFIP(netip.MustParseAddr(s)) {
			t.Errorf("%s is blocked", s)
		}
	}
}
