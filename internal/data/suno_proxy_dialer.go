package data

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/proxy"
)

type contextDialer interface {
	proxy.Dialer
	proxy.ContextDialer
}

// chainedProxyDialer dials through an ordered sequence of proxy hops
// (e.g. [upstream, exit]) to reach the final target address. Every hop may use
// http, https, socks5 or socks5h (socks5 always uses remote DNS via socks5h).
type chainedProxyDialer struct {
	dialer  contextDialer
	timeout time.Duration
}

// newChainedProxyDialer builds a context-aware dialer that tunnels through each
// proxy URL in order. hops must be non-empty and pre-validated.
func newChainedProxyDialer(hops []*url.URL, timeout time.Duration) (*chainedProxyDialer, error) {
	return newChainedProxyDialerWithTLS(hops, timeout, nil)
}

func newChainedProxyDialerWithTLS(hops []*url.URL, timeout time.Duration, baseTLS *tls.Config) (*chainedProxyDialer, error) {
	if len(hops) == 0 {
		return nil, fmt.Errorf("proxy chain must not be empty")
	}
	if timeout <= 0 {
		timeout = 20 * time.Second
	}

	var cur contextDialer = &net.Dialer{
		Timeout:   timeout,
		KeepAlive: 30 * time.Second,
	}

	for _, hop := range hops {
		if hop == nil || strings.TrimSpace(hop.Host) == "" {
			return nil, fmt.Errorf("invalid proxy hop url")
		}
		scheme := strings.ToLower(strings.TrimSpace(hop.Scheme))
		switch scheme {
		case "socks5", "socks5h":
			var auth *proxy.Auth
			if hop.User != nil {
				pwd, _ := hop.User.Password()
				auth = &proxy.Auth{
					User:     hop.User.Username(),
					Password: pwd,
				}
			}
			d, err := proxy.SOCKS5("tcp", hop.Host, auth, cur)
			if err != nil {
				return nil, fmt.Errorf("build socks5 hop dialer: %w", err)
			}
			cd, ok := d.(contextDialer)
			if !ok {
				return nil, fmt.Errorf("socks5 dialer does not implement contextDialer")
			}
			cur = cd
		case "http", "https":
			cur = &httpConnectDialer{
				forward:  cur,
				proxyURL: hop,
				useTLS:   scheme == "https",
				baseTLS:  baseTLS,
			}
		default:
			return nil, fmt.Errorf("unsupported proxy scheme %q", hop.Scheme)
		}
	}

	return &chainedProxyDialer{
		dialer:  cur,
		timeout: timeout,
	}, nil
}

func (d *chainedProxyDialer) Dial(network, addr string) (net.Conn, error) {
	return d.DialContext(context.Background(), network, addr)
}

func (d *chainedProxyDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	if d.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, d.timeout)
		defer cancel()
	}
	return d.dialer.DialContext(ctx, network, addr)
}

type httpConnectDialer struct {
	forward  proxy.ContextDialer
	proxyURL *url.URL
	useTLS   bool
	baseTLS  *tls.Config
}

func (d *httpConnectDialer) Dial(network, addr string) (net.Conn, error) {
	return d.DialContext(context.Background(), network, addr)
}

func (d *httpConnectDialer) DialContext(ctx context.Context, network, targetAddr string) (net.Conn, error) {
	if strings.ContainsAny(targetAddr, "\r\n") {
		return nil, fmt.Errorf("invalid connect target %q", targetAddr)
	}

	conn, err := d.forward.DialContext(ctx, "tcp", d.proxyURL.Host)
	if err != nil {
		return nil, fmt.Errorf("dial proxy %s: %w", d.proxyURL.Host, err)
	}

	if d.useTLS {
		var cfg *tls.Config
		if d.baseTLS != nil {
			cfg = d.baseTLS.Clone()
		} else {
			cfg = &tls.Config{MinVersion: tls.VersionTLS12}
		}
		if cfg.ServerName == "" {
			cfg.ServerName = d.proxyURL.Hostname()
		}
		tlsConn := tls.Client(conn, cfg)
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("tls handshake with proxy %s: %w", d.proxyURL.Host, err)
		}
		conn = tlsConn
	}

	if deadline, ok := ctx.Deadline(); ok && !deadline.IsZero() {
		_ = conn.SetDeadline(deadline)
	}
	done := make(chan struct{})
	errCh := make(chan error, 1)
	if ctx.Done() != nil {
		go func() {
			select {
			case <-ctx.Done():
				_ = conn.SetDeadline(time.Unix(1, 0))
				errCh <- ctx.Err()
			case <-done:
				errCh <- nil
			}
		}()
	} else {
		errCh <- nil
	}

	finishHandshake := func() error {
		close(done)
		return <-errCh
	}

	var b strings.Builder
	b.WriteString("CONNECT ")
	b.WriteString(targetAddr)
	b.WriteString(" HTTP/1.1\r\nHost: ")
	b.WriteString(targetAddr)
	b.WriteString("\r\n")
	if d.proxyURL.User != nil {
		user := d.proxyURL.User.Username()
		pwd, _ := d.proxyURL.User.Password()
		if user != "" || pwd != "" {
			creds := base64.StdEncoding.EncodeToString([]byte(user + ":" + pwd))
			b.WriteString("Proxy-Authorization: Basic ")
			b.WriteString(creds)
			b.WriteString("\r\n")
		}
	}
	b.WriteString("\r\n")

	if _, err := conn.Write([]byte(b.String())); err != nil {
		ctxErr := finishHandshake()
		_ = conn.Close()
		if ctxErr != nil {
			return nil, ctxErr
		}
		return nil, fmt.Errorf("write proxy CONNECT to %s: %w", d.proxyURL.Host, err)
	}

	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	ctxErr := finishHandshake()
	if err != nil {
		_ = conn.Close()
		if ctxErr != nil {
			return nil, ctxErr
		}
		return nil, fmt.Errorf("read proxy CONNECT response from %s: %w", d.proxyURL.Host, err)
	}
	_ = resp.Body.Close()
	if ctxErr != nil {
		_ = conn.Close()
		return nil, ctxErr
	}

	if resp.StatusCode != http.StatusOK {
		_ = conn.Close()
		return nil, fmt.Errorf("proxy %s rejected CONNECT %s: %s", d.proxyURL.Host, targetAddr, resp.Status)
	}

	_ = conn.SetDeadline(time.Time{})
	if br.Buffered() > 0 {
		return &bufferedConn{Conn: conn, br: br}, nil
	}
	return conn, nil
}

type bufferedConn struct {
	net.Conn
	br *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) {
	return c.br.Read(p)
}
