package data

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	fhttp "github.com/bogdanfinn/fhttp"
	"github.com/flymuxdotdev/suno2api-go/internal/biz"
)

// startMockHTTPConnectProxy starts a local HTTP (or HTTPS when tlsCfg != nil)
// CONNECT proxy that optionally enforces Basic auth and counts accepted tunnels.
func startMockHTTPConnectProxy(t *testing.T, wantUser, wantPass string, tlsCfg *tls.Config) (addr string, hits *atomic.Int32) {
	t.Helper()
	var (
		ln  net.Listener
		err error
	)
	if tlsCfg != nil {
		ln, err = tls.Listen("tcp", "127.0.0.1:0", tlsCfg)
	} else {
		ln, err = net.Listen("tcp", "127.0.0.1:0")
	}
	if err != nil {
		t.Fatalf("listen mock http proxy: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	hits = &atomic.Int32{}
	wantAuth := ""
	if wantUser != "" || wantPass != "" {
		wantAuth = "Basic " + base64.StdEncoding.EncodeToString([]byte(wantUser+":"+wantPass))
	}

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(client net.Conn) {
				defer func() { _ = client.Close() }()
				br := bufio.NewReader(client)
				req, err := http.ReadRequest(br)
				if err != nil || req.Method != http.MethodConnect {
					_, _ = client.Write([]byte("HTTP/1.1 400 Bad Request\r\nContent-Length: 0\r\n\r\n"))
					return
				}
				if wantAuth != "" && req.Header.Get("Proxy-Authorization") != wantAuth {
					_, _ = client.Write([]byte("HTTP/1.1 407 Proxy Authentication Required\r\nContent-Length: 0\r\n\r\n"))
					return
				}
				upstream, err := net.DialTimeout("tcp", req.Host, 5*time.Second)
				if err != nil {
					_, _ = client.Write([]byte("HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n"))
					return
				}
				defer func() { _ = upstream.Close() }()
				hits.Add(1)
				if _, err := client.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n")); err != nil {
					return
				}
				proxyPipe(client, br, upstream)
			}(c)
		}
	}()
	return ln.Addr().String(), hits
}

// startMockSOCKS5Proxy starts a minimal RFC 1928 / RFC 1929 SOCKS5 proxy supporting
// IPv4, IPv6 and FQDN addresses, optional username/password auth, and hit counting.
func startMockSOCKS5Proxy(t *testing.T, wantUser, wantPass string) (addr string, hits *atomic.Int32) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock socks5 proxy: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	hits = &atomic.Int32{}
	requireAuth := wantUser != "" || wantPass != ""

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(client net.Conn) {
				defer func() { _ = client.Close() }()
				br := bufio.NewReader(client)

				// 1. Greeting: VER, NMETHODS, METHODS...
				hdr := make([]byte, 2)
				if _, err := io.ReadFull(br, hdr); err != nil || hdr[0] != 0x05 {
					return
				}
				methods := make([]byte, hdr[1])
				if _, err := io.ReadFull(br, methods); err != nil {
					return
				}
				if requireAuth {
					_, _ = client.Write([]byte{0x05, 0x02})
					// RFC 1929 subnegotiation: VER=1, ULEN, UNAME, PLEN, PASSWD
					ver, err := br.ReadByte()
					if err != nil || ver != 0x01 {
						return
					}
					ulen, err := br.ReadByte()
					if err != nil {
						return
					}
					uname := make([]byte, ulen)
					if _, err := io.ReadFull(br, uname); err != nil {
						return
					}
					plen, err := br.ReadByte()
					if err != nil {
						return
					}
					passwd := make([]byte, plen)
					if _, err := io.ReadFull(br, passwd); err != nil {
						return
					}
					if string(uname) != wantUser || string(passwd) != wantPass {
						_, _ = client.Write([]byte{0x01, 0x01})
						return
					}
					_, _ = client.Write([]byte{0x01, 0x00})
				} else {
					_, _ = client.Write([]byte{0x05, 0x00})
				}

				// 2. Request: VER=5, CMD=1(CONNECT), RSV=0, ATYP, DST.ADDR, DST.PORT
				reqHdr := make([]byte, 4)
				if _, err := io.ReadFull(br, reqHdr); err != nil || reqHdr[0] != 0x05 || reqHdr[1] != 0x01 {
					return
				}
				var host string
				switch reqHdr[3] {
				case 0x01: // IPv4
					ip := make([]byte, 4)
					if _, err := io.ReadFull(br, ip); err != nil {
						return
					}
					host = net.IP(ip).String()
				case 0x03: // FQDN
					dlen, err := br.ReadByte()
					if err != nil {
						return
					}
					dom := make([]byte, dlen)
					if _, err := io.ReadFull(br, dom); err != nil {
						return
					}
					host = string(dom)
				case 0x04: // IPv6
					ip := make([]byte, 16)
					if _, err := io.ReadFull(br, ip); err != nil {
						return
					}
					host = net.IP(ip).String()
				default:
					return
				}
				portBuf := make([]byte, 2)
				if _, err := io.ReadFull(br, portBuf); err != nil {
					return
				}
				port := binary.BigEndian.Uint16(portBuf)
				target := net.JoinHostPort(host, fmt.Sprintf("%d", port))

				upstream, err := net.DialTimeout("tcp", target, 5*time.Second)
				if err != nil {
					_, _ = client.Write([]byte{0x05, 0x05, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
					return
				}
				defer func() { _ = upstream.Close() }()
				hits.Add(1)
				if _, err := client.Write([]byte{0x05, 0x00, 0x00, 0x01, 127, 0, 0, 1, 0, 0}); err != nil {
					return
				}
				proxyPipe(client, br, upstream)
			}(c)
		}
	}()
	return ln.Addr().String(), hits
}

func proxyPipe(client net.Conn, clientReader io.Reader, upstream net.Conn) {
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(upstream, clientReader)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(client, upstream)
		done <- struct{}{}
	}()
	<-done
}

func generateSelfSignedLocalhostCert(t *testing.T) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, pool
}

func TestChainedProxyDialerTwoHopProtocols(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("hello-through-chain"))
	}))
	defer target.Close()
	targetURL, _ := url.Parse(target.URL)

	cert, certPool := generateSelfSignedLocalhostCert(t)
	httpsTLS := &tls.Config{Certificates: []tls.Certificate{cert}}
	clientTLS := &tls.Config{RootCAs: certPool, MinVersion: tls.VersionTLS12}

	cases := []struct {
		name     string
		hop1Type string
		hop2Type string
	}{
		{name: "http->socks5", hop1Type: "http", hop2Type: "socks5"},
		{name: "socks5->http", hop1Type: "socks5", hop2Type: "http"},
		{name: "socks5->socks5", hop1Type: "socks5", hop2Type: "socks5"},
		{name: "http->http", hop1Type: "http", hop2Type: "http"},
		{name: "https->socks5", hop1Type: "https", hop2Type: "socks5"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var (
				addr1, addr2 string
				hits1, hits2 *atomic.Int32
				scheme1      = tc.hop1Type
				scheme2      = tc.hop2Type
			)
			switch tc.hop1Type {
			case "http":
				addr1, hits1 = startMockHTTPConnectProxy(t, "u1", "p1", nil)
			case "https":
				addr1, hits1 = startMockHTTPConnectProxy(t, "u1", "p1", httpsTLS)
			case "socks5":
				addr1, hits1 = startMockSOCKS5Proxy(t, "u1", "p1")
				scheme1 = "socks5h"
			}
			switch tc.hop2Type {
			case "http":
				addr2, hits2 = startMockHTTPConnectProxy(t, "u2", "p2", nil)
			case "socks5":
				addr2, hits2 = startMockSOCKS5Proxy(t, "u2", "p2")
				scheme2 = "socks5h"
			}

			hop1, _ := url.Parse(fmt.Sprintf("%s://u1:p1@%s", scheme1, addr1))
			hop2, _ := url.Parse(fmt.Sprintf("%s://u2:p2@%s", scheme2, addr2))

			dialer, err := newChainedProxyDialerWithTLS([]*url.URL{hop1, hop2}, 5*time.Second, clientTLS)
			if err != nil {
				t.Fatalf("newChainedProxyDialer: %v", err)
			}

			hc := &http.Client{
				Transport: &http.Transport{
					DialContext: dialer.DialContext,
				},
				Timeout: 5 * time.Second,
			}
			resp, err := hc.Get(targetURL.String())
			if err != nil {
				t.Fatalf("GET via %s: %v", tc.name, err)
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			if string(body) != "hello-through-chain" {
				t.Fatalf("body = %q, want hello-through-chain", string(body))
			}
			if hits1.Load() != 1 || hits2.Load() != 1 {
				t.Fatalf("proxy hits = (%d, %d), want (1, 1)", hits1.Load(), hits2.Load())
			}
		})
	}
}

func TestNewSunoTLSClientTwoHopEndToEnd(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer target.Close()

	addr1, hits1 := startMockHTTPConnectProxy(t, "relay", "secret1", nil)
	addr2, hits2 := startMockSOCKS5Proxy(t, "exit", "secret2")

	hop1, _ := url.Parse("http://relay:secret1@" + addr1)
	hop2, _ := url.Parse("socks5://exit:secret2@" + addr2)

	doer, err := newSunoTLSClient(biz.ProxyChain{hop1, hop2}, 5*time.Second)
	if err != nil {
		t.Fatalf("newSunoTLSClient 2-hop: %v", err)
	}
	req, err := fhttp.NewRequest(fhttp.MethodGet, target.URL+"/ping", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := doer.Do(req)
	if err != nil {
		t.Fatalf("Do through 2-hop tls-client: %v", err)
	}
	defer resp.Body.Close()
	body, err := readSunoResponseBody(resp, 1024)
	if err != nil {
		t.Fatalf("readSunoResponseBody: %v", err)
	}
	if string(body) != `{"ok":true}` {
		t.Fatalf("body = %q, want {\"ok\":true}", string(body))
	}
	if hits1.Load() != 1 || hits2.Load() != 1 {
		t.Fatalf("expected traffic through both hops, got hits (%d, %d)", hits1.Load(), hits2.Load())
	}
}

func TestChainedProxyDialerAuthFailureAndContextCancel(t *testing.T) {
	addr1, _ := startMockHTTPConnectProxy(t, "u1", "good1", nil)
	addr2, _ := startMockSOCKS5Proxy(t, "u2", "good2")

	// 1. Hop 1 wrong password -> 407 failure.
	bad1, _ := url.Parse("http://u1:wrong@" + addr1)
	ok2, _ := url.Parse("socks5h://u2:good2@" + addr2)
	d1, err := newChainedProxyDialer([]*url.URL{bad1, ok2}, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d1.DialContext(context.Background(), "tcp", "127.0.0.1:443"); err == nil || !strings.Contains(err.Error(), "407") {
		t.Fatalf("hop 1 bad auth err = %v, want 407", err)
	}

	// 2. Hop 2 wrong password -> SOCKS5 auth failure.
	ok1, _ := url.Parse("http://u1:good1@" + addr1)
	bad2, _ := url.Parse("socks5h://u2:wrong@" + addr2)
	d2, err := newChainedProxyDialer([]*url.URL{ok1, bad2}, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d2.DialContext(context.Background(), "tcp", "127.0.0.1:443"); err == nil {
		t.Fatal("expected hop 2 bad auth to fail")
	}

	// 3. Context cancellation aborts a stalled proxy handshake promptly.
	stallLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stallLn.Close() }()
	go func() {
		conn, err := stallLn.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		time.Sleep(5 * time.Second)
	}()

	stallHop, _ := url.Parse("http://" + stallLn.Addr().String())
	dStall, err := newChainedProxyDialer([]*url.URL{stallHop, ok2}, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := dStall.DialContext(ctx, "tcp", "127.0.0.1:443"); err == nil {
		t.Fatal("expected stalled handshake to fail on context deadline")
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("stalled handshake did not respect context deadline: took %v", time.Since(start))
	}
}
