package biz

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	sunov1 "github.com/flymuxdotdev/suno2api-go/api/suno/v1"
	"github.com/flymuxdotdev/suno2api-go/internal/conf"
	"github.com/flymuxdotdev/suno2api-go/internal/pkg/secure"

	kerrors "github.com/go-kratos/kratos/v3/errors"
	"github.com/google/uuid"
)

const (
	SunoProxyProtocolHTTP    = "http"
	SunoProxyProtocolHTTPS   = "https"
	SunoProxyProtocolSOCKS5  = "socks5"
	SunoProxyProtocolSOCKS5H = "socks5h"

	SunoProxyStatusActive   = "active"
	SunoProxyStatusDisabled = "disabled"
	SunoProxyStatusExpired  = "expired"

	SunoProxyFallbackNone   = "none"
	SunoProxyFallbackBackup = "backup"
	SunoProxyFallbackDirect = "direct"

	sunoProxyBoxPurpose = "suno-proxy-credentials"
)

var (
	ErrSunoProxyNotFound         = kerrors.NotFound(sunov1.SunoErrorReason_SUNO_PROXY_NOT_FOUND.String(), "Outbound proxy not found")
	ErrSunoProxyInvalid          = kerrors.BadRequest(sunov1.SunoErrorReason_SUNO_PROXY_INVALID.String(), "Invalid proxy configuration")
	ErrSunoProxyCapacityExceeded = kerrors.Conflict(sunov1.SunoErrorReason_SUNO_PROXY_CAPACITY_EXCEEDED.String(), "Proxy has reached its maximum bound accounts")
)

// SunoProxyCheck is the result of probing an outbound proxy.
type SunoProxyCheck struct {
	OK        bool
	LatencyMs *int
	ExitIP    string
	Country   string
	City      string
	Suno      string // "ok", "captcha", "blocked" or ""
	Error     string
	CheckedAt time.Time
}

// SunoProxy is a managed outbound proxy entry.
type SunoProxy struct {
	ID                uuid.UUID
	Name              string
	Protocol          string
	Host              string
	Port              int
	Username          string
	PasswordEncrypted string
	HasAuth           bool
	Status            string
	Check             *SunoProxyCheck
	AccountCount      int
	MaxAccounts       *int
	ExpiresAt         *time.Time
	Fallback          string
	BackupProxyID     *uuid.UUID
	Note              string
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

// Display returns a redacted address without credentials.
func (p *SunoProxy) Display() string {
	return FormatProxyDisplay(p.Protocol, p.Host, p.Port)
}

// FormatProxyDisplay formats protocol://host:port without credentials.
func FormatProxyDisplay(protocol, host string, port int) string {
	return fmt.Sprintf("%s://%s", protocol, net.JoinHostPort(host, strconv.Itoa(port)))
}

// NormalizeProxyURL builds a runtime proxy URL, upgrading socks5 to socks5h
// so DNS resolves through the proxy rather than leaking locally.
func NormalizeProxyURL(protocol, host string, port int, username, password string) (*url.URL, error) {
	p := strings.ToLower(strings.TrimSpace(protocol))
	switch p {
	case SunoProxyProtocolHTTP, SunoProxyProtocolHTTPS, SunoProxyProtocolSOCKS5H:
	case SunoProxyProtocolSOCKS5:
		p = SunoProxyProtocolSOCKS5H
	default:
		return nil, fmt.Errorf("unsupported proxy protocol %q", protocol)
	}
	h := strings.TrimSpace(host)
	if h == "" || strings.ContainsAny(h, " \t\r\n/@") {
		return nil, fmt.Errorf("invalid proxy host %q", host)
	}
	if port < 1 || port > 65535 {
		return nil, fmt.Errorf("invalid proxy port %d", port)
	}
	u := &url.URL{
		Scheme: p,
		Host:   net.JoinHostPort(h, strconv.Itoa(port)),
	}
	if username != "" || password != "" {
		u.User = url.UserPassword(username, password)
	}
	return u, nil
}

// SunoProxyInput is the payload for creating or editing a proxy.
type SunoProxyInput struct {
	Name              string
	Protocol          string
	Host              string
	Port              int
	Username          string
	Password          string // Empty on update keeps existing password.
	PasswordEncrypted *string
	MaxAccounts       *int
	ExpiresAt         *time.Time
	Fallback          string
	BackupProxyID     *uuid.UUID
	Note              string
}

// SunoProxyAccountRef is a lightweight account entry bound to a proxy.
type SunoProxyAccountRef struct {
	ID       uuid.UUID
	Name     string
	AuthType string
	Status   string
	Note     string
}

// SunoProxyDeleteResult reports deleted and skipped (still bound) proxies.
type SunoProxyDeleteResult struct {
	Deleted int
	Skipped int
}

// SunoProxyRepo persists outbound proxies in Postgres.
type SunoProxyRepo interface {
	List(ctx context.Context) ([]*SunoProxy, error)
	Get(ctx context.Context, id uuid.UUID) (*SunoProxy, error)
	ListAccounts(ctx context.Context, id uuid.UUID) ([]*SunoProxyAccountRef, error)
	CreateMany(ctx context.Context, inputs []SunoProxyInput) (int, error)
	Update(ctx context.Context, id uuid.UUID, in SunoProxyInput) (*SunoProxy, error)
	Delete(ctx context.Context, ids []uuid.UUID) (*SunoProxyDeleteResult, error)
	SetStatus(ctx context.Context, ids []uuid.UUID, status string) error
	SaveCheck(ctx context.Context, id uuid.UUID, check *SunoProxyCheck) (*SunoProxy, error)
	// SweepExpired marks active proxies past expires_at as expired and applies
	// their fallback policy to bound accounts inside a transaction.
	SweepExpired(ctx context.Context, now time.Time) (int, error)
}

// SunoProxyProber tests connectivity, exit IP and Suno reachability through a proxy URL.
type SunoProxyProber interface {
	Probe(ctx context.Context, proxyURL *url.URL) *SunoProxyCheck
}

// SunoProxyResolver resolves an optional proxy ID into a runtime proxy URL.
type SunoProxyResolver interface {
	ResolveProxyURL(ctx context.Context, proxyID *uuid.UUID) (*url.URL, error)
}

// SunoProxyUsecase manages outbound proxies.
type SunoProxyUsecase struct {
	repo   SunoProxyRepo
	prober SunoProxyProber
	box    *secure.Box
}

// NewSunoProxyUsecase creates a SunoProxyUsecase with a dedicated secret box.
func NewSunoProxyUsecase(repo SunoProxyRepo, prober SunoProxyProber, c *conf.Auth) (*SunoProxyUsecase, error) {
	box, err := secure.NewBox(c.GetSecretKey(), sunoProxyBoxPurpose)
	if err != nil {
		return nil, fmt.Errorf("suno proxy box: %w", err)
	}
	return &SunoProxyUsecase{repo: repo, prober: prober, box: box}, nil
}

// NewSunoProxyUsecaseWithBox is a constructor for tests supplying a box directly.
func NewSunoProxyUsecaseWithBox(repo SunoProxyRepo, prober SunoProxyProber, box *secure.Box) *SunoProxyUsecase {
	return &SunoProxyUsecase{repo: repo, prober: prober, box: box}
}

func (uc *SunoProxyUsecase) List(ctx context.Context) ([]*SunoProxy, error) {
	if _, err := Require(ctx, PermProxyRead); err != nil {
		return nil, err
	}
	return uc.repo.List(ctx)
}

func (uc *SunoProxyUsecase) ListAccounts(ctx context.Context, id uuid.UUID) ([]*SunoProxyAccountRef, error) {
	if _, err := Require(ctx, PermProxyRead); err != nil {
		return nil, err
	}
	return uc.repo.ListAccounts(ctx, id)
}

func (uc *SunoProxyUsecase) CreateMany(ctx context.Context, inputs []SunoProxyInput) (int, error) {
	if _, err := Require(ctx, PermProxyCreate); err != nil {
		return 0, err
	}
	if len(inputs) == 0 {
		return 0, Invalid("proxies must not be empty")
	}
	clean := make([]SunoProxyInput, len(inputs))
	for i, in := range inputs {
		c, err := uc.prepareInput(in, nil)
		if err != nil {
			return 0, err
		}
		if in.Password != "" {
			sealed := uc.box.Seal(in.Password)
			c.PasswordEncrypted = &sealed
		}
		clean[i] = c
	}
	return uc.repo.CreateMany(ctx, clean)
}

func (uc *SunoProxyUsecase) Update(ctx context.Context, id uuid.UUID, in SunoProxyInput) (*SunoProxy, error) {
	if _, err := Require(ctx, PermProxyUpdate); err != nil {
		return nil, err
	}
	existing, err := uc.repo.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	clean, err := uc.prepareInput(in, &id)
	if err != nil {
		return nil, err
	}
	targetChanged := !strings.EqualFold(clean.Protocol, existing.Protocol) ||
		!strings.EqualFold(clean.Host, existing.Host) ||
		clean.Port != existing.Port
	if in.Password != "" {
		sealed := uc.box.Seal(in.Password)
		clean.PasswordEncrypted = &sealed
	} else if clean.Username == "" || targetChanged {
		// Clearing username or pointing the proxy at a different host/port/scheme
		// clears the stored password so it is never sent to another host.
		empty := ""
		clean.PasswordEncrypted = &empty
	} else if existing.PasswordEncrypted != "" {
		// Preserve existing sealed password when editing without entering a new one.
		keep := existing.PasswordEncrypted
		clean.PasswordEncrypted = &keep
	}
	return uc.repo.Update(ctx, id, clean)
}

func (uc *SunoProxyUsecase) Delete(ctx context.Context, ids []uuid.UUID) (*SunoProxyDeleteResult, error) {
	if _, err := Require(ctx, PermProxyDelete); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, Invalid("ids must not be empty")
	}
	return uc.repo.Delete(ctx, ids)
}

func (uc *SunoProxyUsecase) SetStatus(ctx context.Context, ids []uuid.UUID, status string) error {
	if _, err := Require(ctx, PermProxyUpdate); err != nil {
		return err
	}
	if len(ids) == 0 {
		return Invalid("ids must not be empty")
	}
	if status != SunoProxyStatusActive && status != SunoProxyStatusDisabled {
		return Invalid("status must be active or disabled")
	}
	return uc.repo.SetStatus(ctx, ids, status)
}

func (uc *SunoProxyUsecase) TestProxies(ctx context.Context, ids []uuid.UUID) ([]*SunoProxy, error) {
	if _, err := Require(ctx, PermProxyUpdate); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, Invalid("ids must not be empty")
	}
	out := make([]*SunoProxy, 0, len(ids))
	for _, id := range ids {
		p, err := uc.repo.Get(ctx, id)
		if err != nil {
			return nil, err
		}
		var password string
		if p.PasswordEncrypted != "" {
			password, err = uc.box.Open(p.PasswordEncrypted)
			if err != nil {
				check := &SunoProxyCheck{
					OK:        false,
					Error:     "failed to decrypt proxy credentials",
					CheckedAt: time.Now().UTC(),
				}
				updated, serr := uc.repo.SaveCheck(ctx, id, check)
				if serr != nil {
					return nil, serr
				}
				out = append(out, updated)
				continue
			}
		}
		u, err := NormalizeProxyURL(p.Protocol, p.Host, p.Port, p.Username, password)
		if err != nil {
			check := &SunoProxyCheck{
				OK:        false,
				Error:     err.Error(),
				CheckedAt: time.Now().UTC(),
			}
			updated, serr := uc.repo.SaveCheck(ctx, id, check)
			if serr != nil {
				return nil, serr
			}
			out = append(out, updated)
			continue
		}
		check := uc.prober.Probe(ctx, u)
		updated, err := uc.repo.SaveCheck(ctx, id, check)
		if err != nil {
			return nil, err
		}
		out = append(out, updated)
	}
	return out, nil
}

// SweepExpired runs from the background worker to expire proxies and apply
// their fallback policies across replicas.
func (uc *SunoProxyUsecase) SweepExpired(ctx context.Context) (int, error) {
	return uc.repo.SweepExpired(ctx, time.Now().UTC())
}

// ResolveProxyURL returns the normalized outbound proxy URL for proxyID, or nil
// when proxyID is nil (direct connection). Disabled, expired or malformed
// proxies fail closed rather than silently falling back to direct.
func (uc *SunoProxyUsecase) ResolveProxyURL(ctx context.Context, proxyID *uuid.UUID) (*url.URL, error) {
	if proxyID == nil {
		return nil, nil
	}
	p, err := uc.repo.Get(ctx, *proxyID)
	if err != nil {
		return nil, err
	}
	if p.Status != SunoProxyStatusActive {
		return nil, ErrSunoProxyInvalid
	}
	if p.ExpiresAt != nil && !p.ExpiresAt.After(time.Now().UTC()) {
		return nil, ErrSunoProxyInvalid
	}
	var password string
	if p.PasswordEncrypted != "" {
		password, err = uc.box.Open(p.PasswordEncrypted)
		if err != nil {
			// This replica's auth.secret_key cannot open what another
			// sealed: a fault of the replica, never of the proxy or of the
			// accounts bound to it.
			return nil, ErrSunoCredentialUnsealFailed.WithCause(err)
		}
	}
	u, err := NormalizeProxyURL(p.Protocol, p.Host, p.Port, p.Username, password)
	if err != nil {
		return nil, ErrSunoProxyInvalid
	}
	return u, nil
}

func (uc *SunoProxyUsecase) prepareInput(in SunoProxyInput, selfID *uuid.UUID) (SunoProxyInput, error) {
	protocol := strings.ToLower(strings.TrimSpace(in.Protocol))
	host := strings.TrimSpace(in.Host)
	if _, err := NormalizeProxyURL(protocol, host, in.Port, "", ""); err != nil {
		return SunoProxyInput{}, ErrSunoProxyInvalid
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = host
	}
	if len(name) > 100 {
		return SunoProxyInput{}, Invalid("name is too long")
	}
	if in.MaxAccounts != nil && *in.MaxAccounts < 1 {
		return SunoProxyInput{}, Invalid("max_accounts must be at least 1")
	}
	fallback := strings.TrimSpace(in.Fallback)
	if fallback == "" {
		fallback = SunoProxyFallbackNone
	}
	switch fallback {
	case SunoProxyFallbackNone, SunoProxyFallbackBackup, SunoProxyFallbackDirect:
	default:
		return SunoProxyInput{}, Invalid("fallback must be none, backup or direct")
	}
	var backupID *uuid.UUID
	if fallback == SunoProxyFallbackBackup {
		if in.BackupProxyID == nil {
			return SunoProxyInput{}, Invalid("backup_proxy_id is required when fallback is backup")
		}
		if selfID != nil && *in.BackupProxyID == *selfID {
			return SunoProxyInput{}, Invalid("backup_proxy_id cannot reference itself")
		}
		id := *in.BackupProxyID
		backupID = &id
	}
	return SunoProxyInput{
		Name:          name,
		Protocol:      protocol,
		Host:          host,
		Port:          in.Port,
		Username:      strings.TrimSpace(in.Username),
		MaxAccounts:   in.MaxAccounts,
		ExpiresAt:     in.ExpiresAt,
		Fallback:      fallback,
		BackupProxyID: backupID,
		Note:          strings.TrimSpace(in.Note),
	}, nil
}
