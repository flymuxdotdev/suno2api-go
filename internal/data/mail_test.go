package data

import (
	"context"
	"encoding/json"
	"fmt"
	"mime"
	"net/http"
	"net/mail"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
)

func TestBuildSMTPMailerRejectsBadConfig(t *testing.T) {
	cases := map[string]biz.MailConfig{
		"bad from":     {From: "not an address", SMTPHost: "h", SMTPPort: 25, SMTPSecurity: "none"},
		"bad security": {From: "a@example.com", SMTPHost: "h", SMTPPort: 25, SMTPSecurity: "ssl"},
		"no host":      {From: "a@example.com", SMTPSecurity: "none"},
	}
	for name, mc := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := buildSMTPMailer(mc); err == nil {
				t.Fatal("buildSMTPMailer accepted an invalid config")
			}
		})
	}
}

func TestComposeEncodesUTF8AndAlternatives(t *testing.T) {
	m := &smtpMailer{from: mustAddress(t, "Suno2API <no-reply@example.com>")}
	msg, err := m.compose(&biz.Email{
		To:      []string{"user@example.com"},
		Subject: "验证你的邮箱",
		Text:    "你好",
		HTML:    "<p>你好</p>",
	})
	if err != nil {
		t.Fatal(err)
	}
	raw := string(msg)
	header, _, _ := strings.Cut(raw, "\r\n\r\n")
	var subject string
	for _, line := range strings.Split(header, "\r\n") {
		if v, ok := strings.CutPrefix(line, "Subject: "); ok {
			subject = v
		}
	}
	decoded, err := new(mime.WordDecoder).DecodeHeader(subject)
	if err != nil || decoded != "验证你的邮箱" {
		t.Fatalf("subject = %q (%v), want the original text", decoded, err)
	}
	for _, want := range []string{"multipart/alternative", "text/plain; charset=UTF-8", "text/html; charset=UTF-8", "Message-ID: <", "@example.com>"} {
		if !strings.Contains(raw, want) {
			t.Errorf("message lacks %q", want)
		}
	}
}

func TestSMTPMailerDeliversToMailpit(t *testing.T) {
	requireIntegration(t)
	mailer, err := buildSMTPMailer(devMailConfig())
	if err != nil {
		t.Fatal(err)
	}
	to := fmt.Sprintf("it-%d@example.com", time.Now().UnixNano())
	err = mailer.Send(context.Background(), &biz.Email{To: []string{to}, Subject: "测试 subject", Text: "plain body", HTML: "<b>html body</b>"})
	if err != nil {
		t.Fatal(err)
	}

	resp, err := http.Get("http://127.0.0.1:28025/api/v1/search?query=" + url.QueryEscape("to:"+to))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var found struct {
		Messages []struct{ Subject string } `json:"messages"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&found); err != nil {
		t.Fatal(err)
	}
	if len(found.Messages) != 1 || found.Messages[0].Subject != "测试 subject" {
		t.Fatalf("mailpit has %+v for %s, want one message with the subject", found.Messages, to)
	}
}

func mustAddress(t *testing.T, s string) *mail.Address {
	t.Helper()
	a, err := mail.ParseAddress(s)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestRedactMailTokens(t *testing.T) {
	text := "Reset: https://app.example.com/reset-password?token=secret-reset-123&next=/\n" +
		"Verify: https://app.example.com/verify-email?foo=bar&token=secret_verify-456\n"
	got := redactMailTokens(text)
	if strings.Contains(got, "secret-reset-123") || strings.Contains(got, "secret_verify-456") {
		t.Fatalf("tokens leaked in redacted mail text: %q", got)
	}
	if !strings.Contains(got, "token=[REDACTED]&next=/") || !strings.Contains(got, "foo=bar&token=[REDACTED]") {
		t.Fatalf("unexpected redaction output: %q", got)
	}
}
