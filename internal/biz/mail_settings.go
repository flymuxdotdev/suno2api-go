package biz

import (
	"context"
	"crypto/x509"
	"errors"
	"net"
	"net/mail"
	"strings"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/pkg/secure"

	"github.com/go-kratos/kratos/v3/log"
)

const (
	settingMail            = "mail"
	defaultSMTPPort        = 587
	defaultSMTPSecurity    = "starttls"
	defaultMailTimeoutSecs = 30
	minMailTimeoutSecs     = 5
	maxMailTimeoutSecs     = 120
)

// MailConfig is the decrypted runtime SMTP configuration.
type MailConfig struct {
	From                   string
	SMTPHost               string
	SMTPPort               int
	SMTPUsername           string
	SMTPPassword           string
	SMTPSecurity           string
	SMTPInsecureSkipVerify bool
	Timeout                time.Duration
}

// MailSettings is the non-secret view returned to the admin console.
type MailSettings struct {
	Enabled                bool
	From                   string
	SMTPHost               string
	SMTPPort               int32
	SMTPUsername           string
	SMTPPasswordSet        bool
	SMTPSecurity           string
	SMTPInsecureSkipVerify bool
	TimeoutSeconds         int32
}

// MailSettingsInput is the operator update/test payload.
type MailSettingsInput struct {
	Enabled                bool
	From                   string
	SMTPHost               string
	SMTPPort               int32
	SMTPUsername           string
	SMTPPassword           string
	SMTPSecurity           string
	SMTPInsecureSkipVerify bool
	TimeoutSeconds         int32
}

// MailTestResult reports the outcome of sending a test email.
type MailTestResult struct {
	OK        bool
	To        string
	LatencyMs int64
	Error     string
}

// MailTester tests an SMTP configuration by sending a test message.
type MailTester interface {
	Test(ctx context.Context, cfg MailConfig, to string) error
}

type storedMailSettings struct {
	Enabled                bool   `json:"enabled"`
	From                   string `json:"from,omitempty"`
	SMTPHost               string `json:"smtp_host,omitempty"`
	SMTPPort               int32  `json:"smtp_port,omitempty"`
	SMTPUsername           string `json:"smtp_username,omitempty"`
	SMTPPasswordBox        string `json:"smtp_password_box,omitempty"`
	SMTPSecurity           string `json:"smtp_security,omitempty"`
	SMTPInsecureSkipVerify bool   `json:"smtp_insecure_skip_verify,omitempty"`
	TimeoutSeconds         int32  `json:"timeout_seconds,omitempty"`
}

func loadStoredMail(ctx context.Context, repo SettingRepo) (storedMailSettings, error) {
	var s storedMailSettings
	ok, err := repo.Load(ctx, settingMail, &s)
	if err != nil {
		return storedMailSettings{}, err
	}
	if !ok {
		return storedMailSettings{
			SMTPPort:       defaultSMTPPort,
			SMTPSecurity:   defaultSMTPSecurity,
			TimeoutSeconds: defaultMailTimeoutSecs,
		}, nil
	}
	if s.SMTPPort == 0 {
		s.SMTPPort = defaultSMTPPort
	}
	if s.SMTPSecurity == "" {
		s.SMTPSecurity = defaultSMTPSecurity
	}
	if s.TimeoutSeconds == 0 {
		s.TimeoutSeconds = defaultMailTimeoutSecs
	}
	return s, nil
}

// LoadMailConfig returns the active admin-configured MailConfig when enabled in
// SettingRepo, or (nil, nil) when callers should fall back to configs/config.yaml.
func LoadMailConfig(ctx context.Context, repo SettingRepo, box *secure.Box) (*MailConfig, error) {
	if repo == nil || box == nil {
		return nil, nil
	}
	s, err := loadStoredMail(ctx, repo)
	if err != nil || !s.Enabled {
		return nil, err
	}
	var password string
	if s.SMTPPasswordBox != "" {
		password, err = box.Open(s.SMTPPasswordBox)
		if err != nil {
			return nil, err
		}
	}
	return &MailConfig{
		From:                   s.From,
		SMTPHost:               s.SMTPHost,
		SMTPPort:               int(s.SMTPPort),
		SMTPUsername:           s.SMTPUsername,
		SMTPPassword:           password,
		SMTPSecurity:           s.SMTPSecurity,
		SMTPInsecureSkipVerify: s.SMTPInsecureSkipVerify,
		Timeout:                time.Duration(s.TimeoutSeconds) * time.Second,
	}, nil
}

func validateMailInput(in MailSettingsInput, requireEnabledFields bool) (MailSettingsInput, error) {
	out := MailSettingsInput{
		Enabled:                in.Enabled,
		From:                   strings.TrimSpace(in.From),
		SMTPHost:               strings.TrimSpace(in.SMTPHost),
		SMTPPort:               in.SMTPPort,
		SMTPUsername:           strings.TrimSpace(in.SMTPUsername),
		SMTPPassword:           in.SMTPPassword,
		SMTPSecurity:           strings.ToLower(strings.TrimSpace(in.SMTPSecurity)),
		SMTPInsecureSkipVerify: in.SMTPInsecureSkipVerify,
		TimeoutSeconds:         in.TimeoutSeconds,
	}
	if out.SMTPPort == 0 {
		out.SMTPPort = defaultSMTPPort
	}
	if out.SMTPPort < 1 || out.SMTPPort > 65535 {
		return MailSettingsInput{}, Invalid("smtpPort must be between 1 and 65535")
	}
	if out.SMTPSecurity == "" {
		out.SMTPSecurity = defaultSMTPSecurity
	}
	switch out.SMTPSecurity {
	case "starttls", "tls", "none":
	default:
		return MailSettingsInput{}, Invalid("smtpSecurity must be starttls, tls or none")
	}
	if out.TimeoutSeconds == 0 {
		out.TimeoutSeconds = defaultMailTimeoutSecs
	}
	if out.TimeoutSeconds < minMailTimeoutSecs || out.TimeoutSeconds > maxMailTimeoutSecs {
		return MailSettingsInput{}, Invalid("timeoutSeconds must be between 5 and 120")
	}
	if out.From != "" {
		if _, err := mail.ParseAddress(out.From); err != nil {
			return MailSettingsInput{}, Invalid("from must be a valid RFC 5322 email address")
		}
	}
	if requireEnabledFields || out.Enabled {
		if out.From == "" {
			return MailSettingsInput{}, Invalid("from is required when SMTP is enabled")
		}
		if out.SMTPHost == "" {
			return MailSettingsInput{}, Invalid("smtpHost is required when SMTP is enabled")
		}
	}
	return out, nil
}

func (s storedMailSettings) toView() MailSettings {
	return MailSettings{
		Enabled:                s.Enabled,
		From:                   s.From,
		SMTPHost:               s.SMTPHost,
		SMTPPort:               s.SMTPPort,
		SMTPUsername:           s.SMTPUsername,
		SMTPPasswordSet:        s.SMTPPasswordBox != "",
		SMTPSecurity:           s.SMTPSecurity,
		SMTPInsecureSkipVerify: s.SMTPInsecureSkipVerify,
		TimeoutSeconds:         s.TimeoutSeconds,
	}
}

func (uc *SettingUsecase) Mail(ctx context.Context) (MailSettings, error) {
	if _, err := Require(ctx, PermSettingRead); err != nil {
		return MailSettings{}, err
	}
	s, err := loadStoredMail(ctx, uc.settings)
	if err != nil {
		return MailSettings{}, err
	}
	return s.toView(), nil
}

func mailCredentialsInvalidated(cur storedMailSettings, next MailSettingsInput) bool {
	if !strings.EqualFold(next.SMTPHost, cur.SMTPHost) ||
		next.SMTPPort != cur.SMTPPort ||
		next.SMTPSecurity != cur.SMTPSecurity ||
		(!cur.SMTPInsecureSkipVerify && next.SMTPInsecureSkipVerify) ||
		next.SMTPUsername != cur.SMTPUsername {
		return true
	}
	return false
}

// mailRouteChanged says whether a change decides where mail goes or who it
// claims to come from. Password reset links travel by mail, so whoever routes
// mail can reset any account's password, a super administrator's included:
// only a super administrator may change the route (as with OIDC's provider).
func mailRouteChanged(cur storedMailSettings, next MailSettingsInput) bool {
	return !strings.EqualFold(next.SMTPHost, cur.SMTPHost) ||
		next.SMTPPort != cur.SMTPPort ||
		next.SMTPSecurity != cur.SMTPSecurity ||
		next.SMTPInsecureSkipVerify != cur.SMTPInsecureSkipVerify ||
		next.SMTPUsername != cur.SMTPUsername ||
		!strings.EqualFold(next.From, cur.From)
}

func categorizeMailTestError(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "SMTP connection timed out"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "SMTP connection timed out"
	}
	var (
		certErr x509.CertificateInvalidError
		hostErr x509.HostnameError
		unkAuth x509.UnknownAuthorityError
	)
	if errors.As(err, &certErr) || errors.As(err, &hostErr) || errors.As(err, &unkAuth) {
		return "SMTP TLS certificate verification failed"
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "mail: auth") || strings.Contains(msg, "authentication") || strings.Contains(msg, "535"):
		return "SMTP authentication failed"
	case strings.Contains(msg, "starttls") || strings.Contains(msg, "tls"):
		return "SMTP TLS negotiation failed"
	case strings.Contains(msg, "mail: connect"):
		return "failed to connect to SMTP server"
	case strings.Contains(msg, "mail: mail from") || strings.Contains(msg, "mail: rcpt to"):
		return "SMTP server rejected sender or recipient address"
	default:
		return "SMTP test failed; check server logs for details"
	}
}

func (uc *SettingUsecase) SaveMail(ctx context.Context, in MailSettingsInput) (MailSettings, error) {
	p, err := Require(ctx, PermSettingUpdate)
	if err != nil {
		return MailSettings{}, err
	}
	cur, err := loadStoredMail(ctx, uc.settings)
	if err != nil {
		return MailSettings{}, err
	}
	clean, err := validateMailInput(in, false)
	if err != nil {
		return MailSettings{}, err
	}
	if mailRouteChanged(cur, clean) && !p.Access.IsSuper {
		return MailSettings{}, ErrForbidden
	}
	passwordBox := cur.SMTPPasswordBox
	if mailCredentialsInvalidated(cur, clean) {
		passwordBox = ""
	}
	if clean.SMTPPassword != "" {
		passwordBox = uc.box.Seal(clean.SMTPPassword)
	}
	next := storedMailSettings{
		Enabled:                clean.Enabled,
		From:                   clean.From,
		SMTPHost:               clean.SMTPHost,
		SMTPPort:               clean.SMTPPort,
		SMTPUsername:           clean.SMTPUsername,
		SMTPPasswordBox:        passwordBox,
		SMTPSecurity:           clean.SMTPSecurity,
		SMTPInsecureSkipVerify: clean.SMTPInsecureSkipVerify,
		TimeoutSeconds:         clean.TimeoutSeconds,
	}
	if err := uc.settings.Save(ctx, settingMail, next); err != nil {
		return MailSettings{}, err
	}
	return next.toView(), nil
}

func (uc *SettingUsecase) TestMail(ctx context.Context, in MailSettingsInput, to string) (MailTestResult, error) {
	p, err := Require(ctx, PermSettingUpdate)
	if err != nil {
		return MailTestResult{}, err
	}
	// The test dials whatever host it is given and reports how that went,
	// which is a port scanner for anyone short of a super administrator.
	if !p.Access.IsSuper {
		return MailTestResult{}, ErrForbidden
	}
	clean, err := validateMailInput(in, true)
	if err != nil {
		return MailTestResult{}, err
	}
	recipient := strings.TrimSpace(to)
	if recipient == "" {
		recipient = strings.TrimSpace(p.User.Email)
	}
	addr, err := mail.ParseAddress(recipient)
	if err != nil || addr.Address == "" {
		return MailTestResult{}, Invalid("recipient email address is invalid")
	}
	recipient = addr.Address

	password := clean.SMTPPassword
	if password == "" {
		cur, err := loadStoredMail(ctx, uc.settings)
		if err != nil {
			return MailTestResult{}, err
		}
		if cur.SMTPPasswordBox != "" {
			if mailCredentialsInvalidated(cur, clean) {
				return MailTestResult{}, Invalid("smtpPassword: must be re-entered when changing SMTP host, port, security, TLS verification, or username")
			}
			password, err = uc.box.Open(cur.SMTPPasswordBox)
			if err != nil {
				return MailTestResult{}, err
			}
		}
	}
	if uc.mailTester == nil {
		return MailTestResult{
			OK:    false,
			To:    recipient,
			Error: "mail tester is not configured",
		}, nil
	}

	cfg := MailConfig{
		From:                   clean.From,
		SMTPHost:               clean.SMTPHost,
		SMTPPort:               int(clean.SMTPPort),
		SMTPUsername:           clean.SMTPUsername,
		SMTPPassword:           password,
		SMTPSecurity:           clean.SMTPSecurity,
		SMTPInsecureSkipVerify: clean.SMTPInsecureSkipVerify,
		Timeout:                time.Duration(clean.TimeoutSeconds) * time.Second,
	}
	start := time.Now()
	testErr := uc.mailTester.Test(ctx, cfg, recipient)
	latency := time.Since(start).Milliseconds()
	if testErr != nil {
		log.Warn("mail: smtp test failed", "host", clean.SMTPHost, "port", clean.SMTPPort, "err", testErr)
		return MailTestResult{
			OK:        false,
			To:        recipient,
			LatencyMs: latency,
			Error:     categorizeMailTestError(testErr),
		}, nil
	}
	return MailTestResult{
		OK:        true,
		To:        recipient,
		LatencyMs: latency,
	}, nil
}
