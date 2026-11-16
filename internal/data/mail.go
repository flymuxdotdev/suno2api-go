package data

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"strconv"
	"strings"
	"time"

	"github.com/aapeli/suno2api-go/internal/biz"
	"github.com/aapeli/suno2api-go/internal/conf"

	"github.com/go-kratos/kratos/v3/log"
)

const defaultMailTimeout = 30 * time.Second

// NewMailer returns the mailer the config selects: "smtp", or "console",
// which logs messages instead of sending them.
func NewMailer(c *conf.Data) (biz.Mailer, error) {
	mc := c.GetMail()
	from, err := mail.ParseAddress(mc.GetFrom())
	if err != nil {
		return nil, fmt.Errorf("data: mail.from %q: %w", mc.GetFrom(), err)
	}
	switch mc.GetBackend() {
	case "console":
		return consoleMailer{from: from}, nil
	case "smtp", "":
	default:
		return nil, fmt.Errorf("data: unknown mail backend %q", mc.GetBackend())
	}
	switch mc.GetSmtpSecurity() {
	case "starttls", "tls", "none":
	default:
		return nil, fmt.Errorf("data: mail.smtp_security must be starttls, tls or none, not %q", mc.GetSmtpSecurity())
	}
	if mc.GetSmtpHost() == "" || mc.GetSmtpPort() == 0 {
		return nil, errors.New("data: mail.smtp_host and mail.smtp_port are required for the smtp backend")
	}
	timeout := defaultMailTimeout
	if mc.GetTimeout() != nil {
		timeout = mc.GetTimeout().AsDuration()
	}
	return &smtpMailer{conf: mc, from: from, timeout: timeout}, nil
}

type consoleMailer struct {
	from *mail.Address
}

func (m consoleMailer) Send(_ context.Context, e *biz.Email) error {
	log.Warn("mail not sent (console backend)", "from", m.from.String(), "to", strings.Join(e.To, ", "), "subject", e.Subject, "text", e.Text)
	return nil
}

type smtpMailer struct {
	conf    *conf.Data_Mail
	from    *mail.Address
	timeout time.Duration
}

func (m *smtpMailer) Send(ctx context.Context, e *biz.Email) error {
	if len(e.To) == 0 {
		return errors.New("mail: no recipients")
	}
	msg, err := m.compose(e)
	if err != nil {
		return err
	}
	client, err := m.dial(ctx)
	if err != nil {
		return err
	}
	defer client.Close()

	if m.conf.GetSmtpUsername() != "" {
		if ok, _ := client.Extension("AUTH"); !ok {
			return errors.New("mail: server does not offer AUTH but credentials are configured")
		}
		if err := client.Auth(m.auth()); err != nil {
			return fmt.Errorf("mail: auth: %w", err)
		}
	}
	if err := client.Mail(m.from.Address); err != nil {
		return fmt.Errorf("mail: MAIL FROM: %w", err)
	}
	for _, to := range e.To {
		if err := client.Rcpt(to); err != nil {
			return fmt.Errorf("mail: RCPT TO %s: %w", to, err)
		}
	}
	w, err := client.Data()
	if err != nil {
		return fmt.Errorf("mail: DATA: %w", err)
	}
	if _, err := w.Write(msg); err != nil {
		return fmt.Errorf("mail: write message: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("mail: send message: %w", err)
	}
	return client.Quit()
}

// dial connects with implicit TLS ("tls") or plain TCP, upgrading with
// STARTTLS when configured. The whole conversation shares one deadline.
func (m *smtpMailer) dial(ctx context.Context) (*smtp.Client, error) {
	host := m.conf.GetSmtpHost()
	addr := net.JoinHostPort(host, strconv.Itoa(int(m.conf.GetSmtpPort())))
	tlsConfig := &tls.Config{
		ServerName:         host,
		InsecureSkipVerify: m.conf.GetSmtpInsecureSkipVerify(), // #nosec G402 -- explicit opt-in for self-hosted test servers.
		MinVersion:         tls.VersionTLS12,
	}
	deadline := time.Now().Add(m.timeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	dialer := &net.Dialer{Deadline: deadline}

	var conn net.Conn
	var err error
	if m.conf.GetSmtpSecurity() == "tls" {
		conn, err = (&tls.Dialer{NetDialer: dialer, Config: tlsConfig}).DialContext(ctx, "tcp", addr)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return nil, fmt.Errorf("mail: connect %s: %w", addr, err)
	}
	if err := conn.SetDeadline(deadline); err != nil {
		conn.Close()
		return nil, err
	}
	client, err := smtp.NewClient(conn, host)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("mail: greeting: %w", err)
	}
	if m.conf.GetSmtpSecurity() == "starttls" {
		if ok, _ := client.Extension("STARTTLS"); !ok {
			client.Close()
			return nil, errors.New("mail: server does not support STARTTLS")
		}
		if err := client.StartTLS(tlsConfig); err != nil {
			client.Close()
			return nil, fmt.Errorf("mail: STARTTLS: %w", err)
		}
	}
	return client, nil
}

// auth prefers PLAIN and falls back to LOGIN, which Outlook / Office 365
// and some Chinese providers require. net/smtp refuses PLAIN over an
// unencrypted connection to anything but localhost, which is what we want.
func (m *smtpMailer) auth() smtp.Auth {
	return &autoAuth{
		username: m.conf.GetSmtpUsername(),
		password: m.conf.GetSmtpPassword(),
		host:     m.conf.GetSmtpHost(),
	}
}

type autoAuth struct {
	username, password, host string
	login                    bool
}

func (a *autoAuth) Start(server *smtp.ServerInfo) (string, []byte, error) {
	if offers(server, "PLAIN") || !offers(server, "LOGIN") {
		return smtp.PlainAuth("", a.username, a.password, a.host).Start(server)
	}
	if !server.TLS && server.Name != "localhost" && server.Name != "127.0.0.1" && server.Name != "::1" {
		return "", nil, errors.New("unencrypted connection")
	}
	a.login = true
	return "LOGIN", nil, nil
}

func (a *autoAuth) Next(fromServer []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	if !a.login {
		return nil, errors.New("unexpected server challenge")
	}
	switch strings.ToLower(strings.TrimSpace(string(fromServer))) {
	case "username:":
		return []byte(a.username), nil
	case "password:":
		return []byte(a.password), nil
	default:
		return nil, fmt.Errorf("unexpected LOGIN challenge %q", fromServer)
	}
}

func offers(server *smtp.ServerInfo, mech string) bool {
	for _, m := range server.Auth {
		if strings.EqualFold(m, mech) {
			return true
		}
	}
	return false
}

// compose builds an RFC 5322 message: text, or text and HTML alternatives,
// both quoted-printable UTF-8.
func (m *smtpMailer) compose(e *biz.Email) ([]byte, error) {
	var buf bytes.Buffer
	idRaw := make([]byte, 12)
	if _, err := rand.Read(idRaw); err != nil {
		return nil, err
	}
	domain := m.from.Address[strings.LastIndex(m.from.Address, "@")+1:]
	headers := []struct{ k, v string }{
		{"From", m.from.String()},
		{"To", strings.Join(e.To, ", ")},
		{"Subject", mime.BEncoding.Encode("UTF-8", e.Subject)},
		{"Date", time.Now().Format(time.RFC1123Z)},
		{"Message-ID", fmt.Sprintf("<%d.%s@%s>", time.Now().UnixNano(), hex.EncodeToString(idRaw), domain)},
		{"MIME-Version", "1.0"},
	}
	for _, h := range headers {
		fmt.Fprintf(&buf, "%s: %s\r\n", h.k, h.v)
	}

	if e.HTML == "" {
		buf.WriteString("Content-Type: text/plain; charset=UTF-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n")
		if err := writeQP(&buf, e.Text); err != nil {
			return nil, err
		}
		return buf.Bytes(), nil
	}

	mw := multipart.NewWriter(&buf)
	fmt.Fprintf(&buf, "Content-Type: multipart/alternative; boundary=%q\r\n\r\n", mw.Boundary())
	for _, part := range []struct{ typ, body string }{{"text/plain", e.Text}, {"text/html", e.HTML}} {
		w, err := mw.CreatePart(textproto.MIMEHeader{
			"Content-Type":              {part.typ + "; charset=UTF-8"},
			"Content-Transfer-Encoding": {"quoted-printable"},
		})
		if err != nil {
			return nil, err
		}
		if err := writeQP(w, part.body); err != nil {
			return nil, err
		}
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func writeQP(w interface{ Write([]byte) (int, error) }, s string) error {
	qp := quotedprintable.NewWriter(w)
	if _, err := qp.Write([]byte(s)); err != nil {
		return err
	}
	return qp.Close()
}
