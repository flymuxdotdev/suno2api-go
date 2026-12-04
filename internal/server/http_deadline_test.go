package server

import (
	"bufio"
	"fmt"
	"io"
	"net"
	stdhttp "net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A body that trickles in is cut off at its deadline rather than holding
// the connection for as long as the client likes.
func TestBodyReadDeadlineCutsOffASlowBody(t *testing.T) {
	read := make(chan error, 1)
	srv := httptest.NewServer(bodyReadDeadline(stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
		// Shorten the deadline the filter set, for the test's sake.
		_ = stdhttp.NewResponseController(w).SetReadDeadline(time.Now().Add(200 * time.Millisecond))
		_, err := io.ReadAll(r.Body)
		read <- err
	})))
	defer srv.Close()

	conn, err := net.Dial("tcp", strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprintf(conn, "POST /api/auth/login HTTP/1.1\r\nHost: x\r\nContent-Length: 1000\r\n\r\nab")
	select {
	case err := <-read:
		if err == nil {
			t.Fatal("the slow body was read to its end")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the slow body held the handler past its deadline")
	}
	_, _ = bufio.NewReader(conn).ReadString('\n')
}

// The filter sets a deadline the writer it is given can take.
func TestBodyReadDeadlineSupportsTheServersWriter(t *testing.T) {
	var setErr error
	srv := httptest.NewServer(bodyReadDeadline(stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
		setErr = stdhttp.NewResponseController(w).SetReadDeadline(time.Now().Add(time.Second))
	})))
	defer srv.Close()
	resp, err := stdhttp.Post(srv.URL+"/v0/audio", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if setErr != nil {
		t.Fatalf("SetReadDeadline: %v", setErr)
	}
}

// Only a file upload gets the long body deadline: every other route, /v0/
// JSON included, keeps the short one.
func TestOnlyAFileUploadGetsTheLongBodyDeadline(t *testing.T) {
	for _, tc := range []struct {
		method, path string
		upload       bool
	}{
		{stdhttp.MethodPost, "/v0/files", true},
		{stdhttp.MethodGet, "/v0/files", false},
		{stdhttp.MethodPost, "/v0/files/x", false},
		{stdhttp.MethodPost, "/v0/audio", false},
		{stdhttp.MethodPost, "/api/auth/login", false},
	} {
		r := httptest.NewRequest(tc.method, tc.path, nil)
		if got := isFileUpload(r); got != tc.upload {
			t.Errorf("%s %s: file upload = %v; want %v", tc.method, tc.path, got, tc.upload)
		}
	}
}
