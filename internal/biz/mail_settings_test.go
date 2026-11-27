package biz

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/aapeli/suno2api-go/internal/pkg/secure"
)

type stubMailTester struct {
	err     error
	lastCfg MailConfig
}

func (s *stubMailTester) Test(_ context.Context, cfg MailConfig, _ string) error {
	s.lastCfg = cfg
	return s.err
}

func TestSaveMailClearsPasswordOnDowngradeOrUsernameChange(t *testing.T) {
	box, err := secure.NewBox("0123456789abcdef0123456789abcdef", "mail-test")
	if err != nil {
		t.Fatal(err)
	}
	ctx := WithPrincipal(context.Background(), &Principal{
		User:   &User{Email: "admin@example.com"},
		Access: &Access{Permissions: []string{PermSettingUpdate}},
	})
	base := MailSettingsInput{
		Enabled:                true,
		From:                   "no-reply@example.com",
		SMTPHost:               "smtp.example.com",
		SMTPPort:               587,
		SMTPUsername:           "mailer",
		SMTPPassword:           "super-secret-pass",
		SMTPSecurity:           "starttls",
		SMTPInsecureSkipVerify: false,
		TimeoutSeconds:         30,
	}

	cases := map[string]func(MailSettingsInput) MailSettingsInput{
		"security downgrade starttls->none": func(in MailSettingsInput) MailSettingsInput {
			in.SMTPPassword = ""
			in.SMTPSecurity = "none"
			return in
		},
		"security change starttls->tls": func(in MailSettingsInput) MailSettingsInput {
			in.SMTPPassword = ""
			in.SMTPSecurity = "tls"
			return in
		},
		"insecure_skip_verify false->true": func(in MailSettingsInput) MailSettingsInput {
			in.SMTPPassword = ""
			in.SMTPInsecureSkipVerify = true
			return in
		},
		"username change": func(in MailSettingsInput) MailSettingsInput {
			in.SMTPPassword = ""
			in.SMTPUsername = "other-user"
			return in
		},
	}

	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			repo := newMemSettingRepo()
			tester := &stubMailTester{}
			uc := NewSettingUsecase(repo, nil, box, nil, nil, nil, tester, AuthOptions{})

			saved, err := uc.SaveMail(ctx, base)
			if err != nil || !saved.SMTPPasswordSet {
				t.Fatalf("initial SaveMail = %+v, %v", saved, err)
			}

			// TestMail must refuse reusing stored password on mutated config.
			mutated := mutate(base)
			if _, err := uc.TestMail(ctx, mutated, "dest@example.com"); err == nil {
				t.Fatalf("TestMail reused stored password across %s", name)
			}

			// SaveMail without re-entering password must clear the stored secret.
			after, err := uc.SaveMail(ctx, mutated)
			if err != nil {
				t.Fatalf("SaveMail(%s) = %v", name, err)
			}
			if after.SMTPPasswordSet {
				t.Fatalf("stored SMTPPassword was not cleared on %s", name)
			}
		})
	}
}

func TestTestMailSanitizesErrors(t *testing.T) {
	box, err := secure.NewBox("0123456789abcdef0123456789abcdef", "mail-test")
	if err != nil {
		t.Fatal(err)
	}
	repo := newMemSettingRepo()
	tester := &stubMailTester{
		err: errors.New("mail: connect 10.0.42.99:25: dial tcp 10.0.42.99:25: connect: connection refused (internal-relay.corp)"),
	}
	uc := NewSettingUsecase(repo, nil, box, nil, nil, nil, tester, AuthOptions{})
	ctx := WithPrincipal(context.Background(), &Principal{
		User:   &User{Email: "admin@example.com"},
		Access: &Access{Permissions: []string{PermSettingUpdate}},
	})
	res, err := uc.TestMail(ctx, MailSettingsInput{
		Enabled:      true,
		From:         "no-reply@example.com",
		SMTPHost:     "smtp.example.com",
		SMTPPort:     587,
		SMTPSecurity: "starttls",
	}, "admin@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if res.OK {
		t.Fatal("expected failed TestMail result")
	}
	if strings.Contains(res.Error, "10.0.42.99") || strings.Contains(res.Error, "internal-relay.corp") {
		t.Fatalf("TestMail leaked raw internal error: %q", res.Error)
	}
	if res.Error != "failed to connect to SMTP server" {
		t.Fatalf("categorized error = %q, want failed to connect to SMTP server", res.Error)
	}
}
