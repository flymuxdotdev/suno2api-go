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
		Access: &Access{IsSuper: true},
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
		Access: &Access{IsSuper: true},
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

// Mail carries password reset links, so routing it is a super
// administrator's call: a delegated settings admin who could point SMTP at
// a server of their own would receive a super administrator's reset link.
func TestMailRouteNeedsSuper(t *testing.T) {
	box, err := secure.NewBox("0123456789abcdef0123456789abcdef", "mail-test")
	if err != nil {
		t.Fatal(err)
	}
	super := WithPrincipal(context.Background(), &Principal{
		User:   &User{Email: "root@example.com"},
		Access: &Access{IsSuper: true},
	})
	delegate := WithPrincipal(context.Background(), &Principal{
		User:   &User{Email: "ops@example.com"},
		Access: &Access{Permissions: []string{PermSettingUpdate}},
	})
	base := MailSettingsInput{
		Enabled:        true,
		From:           "no-reply@example.com",
		SMTPHost:       "smtp.example.com",
		SMTPPort:       587,
		SMTPSecurity:   "starttls",
		TimeoutSeconds: 30,
	}
	uc := NewSettingUsecase(newMemSettingRepo(), nil, box, nil, nil, nil, &stubMailTester{}, AuthOptions{})
	if _, err := uc.SaveMail(delegate, base); !errors.Is(err, ErrForbidden) {
		t.Fatalf("delegate set up mail routing: %v", err)
	}
	if _, err := uc.SaveMail(super, base); err != nil {
		t.Fatal(err)
	}
	same := base
	same.Enabled = false
	same.TimeoutSeconds = 10
	if _, err := uc.SaveMail(delegate, same); err != nil {
		t.Fatalf("delegate could not change what does not route mail: %v", err)
	}
	for name, mutate := range map[string]func(*MailSettingsInput){
		"host":     func(in *MailSettingsInput) { in.SMTPHost = "attacker.example" },
		"port":     func(in *MailSettingsInput) { in.SMTPPort = 2525 },
		"security": func(in *MailSettingsInput) { in.SMTPSecurity = "none" },
		"username": func(in *MailSettingsInput) { in.SMTPUsername = "x" },
		"from":     func(in *MailSettingsInput) { in.From = "x@attacker.example" },
	} {
		in := same
		mutate(&in)
		if _, err := uc.SaveMail(delegate, in); !errors.Is(err, ErrForbidden) {
			t.Errorf("%s: delegate changed the route: %v", name, err)
		}
	}
	if _, err := uc.TestMail(delegate, base, "ops@example.com"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("delegate ran the SMTP test: %v", err)
	}
}

// A queued email is sealed: Redis holds no reset link a dump could replay,
// and what cannot be opened is refused for good rather than retried.
func TestQueuedEmailIsSealed(t *testing.T) {
	box, err := secure.NewBox("0123456789abcdef0123456789abcdef", "mail-queue-test")
	if err != nil {
		t.Fatal(err)
	}
	payload, err := SealEmail(box, &Email{To: []string{"a@example.com"}, Subject: "Reset", Text: "https://x/reset?token=SECRET"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(payload), "SECRET") {
		t.Fatal("the payload carries the link in the clear")
	}
	e, err := OpenEmail(box, payload)
	if err != nil || e.Text != "https://x/reset?token=SECRET" || e.To[0] != "a@example.com" {
		t.Fatalf("OpenEmail = %+v, %v", e, err)
	}
	if _, err := OpenEmail(box, []byte(`{"To":["a@example.com"]}`)); !errors.Is(err, ErrMailPayloadUnreadable) {
		t.Fatalf("an unsealed payload = %v; want ErrMailPayloadUnreadable", err)
	}
}
