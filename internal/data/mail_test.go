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

	"github.com/aapeli/suno2api-go/internal/biz"
	"github.com/aapeli/suno2api-go/internal/conf"
)

func TestNewMailerRejectsBadConfig(t *testing.T) {
	cases := map[string]*conf.Data_Mail{
		"bad from":     {Backend: "smtp", From: "not an address", SmtpHost: "h", SmtpPort: 25, SmtpSecurity: "none"},
		"bad backend":  {Backend: "pigeon", From: "a@example.com"},
		"bad security": {Backend: "smtp", From: "a@example.com", SmtpHost: "h", SmtpPort: 25, SmtpSecurity: "ssl"},
		"no host":      {Backend: "smtp", From: "a@example.com", SmtpSecurity: "none"},
	}
	for name, mc := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := NewMailer(&conf.Data{Mail: mc}, nil, nil); err == nil {
				t.Fatal("NewMailer accepted an invalid config")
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
	mailer, err := NewMailer(devConf(), nil, nil)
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
