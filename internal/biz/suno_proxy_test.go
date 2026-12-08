package biz

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/pkg/secure"

	"github.com/google/uuid"
)

type memSunoProxyRepo struct {
	proxies map[uuid.UUID]*SunoProxy
}

func newMemSunoProxyRepo() *memSunoProxyRepo {
	return &memSunoProxyRepo{proxies: map[uuid.UUID]*SunoProxy{}}
}

func (r *memSunoProxyRepo) List(_ context.Context) ([]*SunoProxy, error) {
	out := make([]*SunoProxy, 0, len(r.proxies))
	for _, p := range r.proxies {
		cp := *p
		out = append(out, &cp)
	}
	return out, nil
}

func (r *memSunoProxyRepo) Get(_ context.Context, id uuid.UUID) (*SunoProxy, error) {
	p, ok := r.proxies[id]
	if !ok {
		return nil, ErrSunoProxyNotFound
	}
	cp := *p
	return &cp, nil
}

func (r *memSunoProxyRepo) ListAccounts(_ context.Context, _ uuid.UUID) ([]*SunoProxyAccountRef, error) {
	return nil, nil
}

func (r *memSunoProxyRepo) CreateMany(_ context.Context, inputs []SunoProxyInput) (int, error) {
	for _, in := range inputs {
		id := uuid.Must(uuid.NewV7())
		enc := ""
		if in.PasswordEncrypted != nil {
			enc = *in.PasswordEncrypted
		}
		r.proxies[id] = &SunoProxy{
			ID:                id,
			Name:              in.Name,
			Protocol:          in.Protocol,
			Host:              in.Host,
			Port:              in.Port,
			Username:          in.Username,
			PasswordEncrypted: enc,
			HasAuth:           in.Username != "" || enc != "",
			Status:            SunoProxyStatusActive,
			Fallback:          in.Fallback,
			BackupProxyID:     in.BackupProxyID,
		}
	}
	return len(inputs), nil
}

func (r *memSunoProxyRepo) Update(_ context.Context, id uuid.UUID, in SunoProxyInput) (*SunoProxy, error) {
	p, ok := r.proxies[id]
	if !ok {
		return nil, ErrSunoProxyNotFound
	}
	p.Name = in.Name
	p.Protocol = in.Protocol
	p.Host = in.Host
	p.Port = in.Port
	p.Username = in.Username
	if in.PasswordEncrypted != nil {
		p.PasswordEncrypted = *in.PasswordEncrypted
	}
	p.HasAuth = p.Username != "" || p.PasswordEncrypted != ""
	p.Fallback = in.Fallback
	p.BackupProxyID = in.BackupProxyID
	cp := *p
	return &cp, nil
}

func (r *memSunoProxyRepo) Delete(_ context.Context, ids []uuid.UUID) (*SunoProxyDeleteResult, error) {
	for _, id := range ids {
		delete(r.proxies, id)
	}
	return &SunoProxyDeleteResult{Deleted: len(ids)}, nil
}

func (r *memSunoProxyRepo) SetStatus(_ context.Context, ids []uuid.UUID, status string) error {
	for _, id := range ids {
		if p, ok := r.proxies[id]; ok {
			p.Status = status
		}
	}
	return nil
}

func (r *memSunoProxyRepo) SaveCheck(_ context.Context, id uuid.UUID, check *SunoProxyCheck) (*SunoProxy, error) {
	p, ok := r.proxies[id]
	if !ok {
		return nil, ErrSunoProxyNotFound
	}
	p.Check = check
	cp := *p
	return &cp, nil
}

func (r *memSunoProxyRepo) SweepExpired(_ context.Context, _ time.Time) (int, error) {
	return 0, nil
}

type fakeProxyProber struct {
	lastURL *url.URL
}

func (f *fakeProxyProber) Probe(_ context.Context, u *url.URL) *SunoProxyCheck {
	f.lastURL = u
	ms := 42
	return &SunoProxyCheck{
		OK:        true,
		LatencyMs: &ms,
		ExitIP:    "203.0.113.10",
		Country:   "US",
		City:      "Ashburn",
		Suno:      "ok",
		CheckedAt: time.Now().UTC(),
	}
}

func TestNormalizeProxyURL(t *testing.T) {
	u, err := NormalizeProxyURL("socks5", "10.0.0.1", 1080, "u", "p")
	if err != nil {
		t.Fatalf("NormalizeProxyURL: %v", err)
	}
	if u.Scheme != "socks5h" || u.Host != "10.0.0.1:1080" {
		t.Fatalf("unexpected url: %s", u.String())
	}
	if _, err := NormalizeProxyURL("ftp", "10.0.0.1", 21, "", ""); err == nil {
		t.Fatal("expected invalid protocol to fail")
	}
	if _, err := NormalizeProxyURL("http", "10.0.0.1", 70000, "", ""); err == nil {
		t.Fatal("expected out-of-range port to fail")
	}
}

func TestSunoProxyUsecaseSealingAndProbe(t *testing.T) {
	box, err := secure.NewBox(strings.Repeat("p", 32), sunoProxyBoxPurpose)
	if err != nil {
		t.Fatal(err)
	}
	repo := newMemSunoProxyRepo()
	prober := &fakeProxyProber{}
	uc := NewSunoProxyUsecaseWithBox(repo, prober, box)

	// Read-only caller cannot create proxies.
	roCtx := WithPrincipal(context.Background(), &Principal{
		User:   &User{ID: uuid.Must(uuid.NewV7()), Status: UserActive},
		Access: &Access{Permissions: []string{PermProxyRead}},
	})
	if _, err := uc.CreateMany(roCtx, []SunoProxyInput{{Protocol: "http", Host: "1.2.3.4", Port: 8080}}); err == nil {
		t.Fatal("expected CreateMany to fail without proxy:create")
	}

	ctx := superCtx()
	created, err := uc.CreateMany(ctx, []SunoProxyInput{{
		Name:     "us-res-1",
		Protocol: "socks5",
		Host:     "proxy.example.com",
		Port:     1080,
		Username: "alice",
		Password: "secret-password",
	}})
	if err != nil || created != 1 {
		t.Fatalf("CreateMany = %d, %v", created, err)
	}
	list, _ := uc.List(ctx)
	id := list[0].ID
	if strings.Contains(list[0].PasswordEncrypted, "secret-password") {
		t.Fatal("proxy password stored in plaintext!")
	}

	// Updating without a password keeps the existing sealed password.
	updated, err := uc.Update(ctx, id, SunoProxyInput{
		Name:     "us-res-1-renamed",
		Protocol: "socks5",
		Host:     "proxy.example.com",
		Port:     1080,
		Username: "alice",
		Password: "",
	})
	if err != nil || !updated.HasAuth || updated.PasswordEncrypted == "" {
		t.Fatalf("Update lost sealed password: %+v, err=%v", updated, err)
	}

	// TestProxies decrypts the sealed password and upgrades socks5 to socks5h.
	tested, err := uc.TestProxies(ctx, []uuid.UUID{id})
	if err != nil || len(tested) != 1 || tested[0].Check == nil || !tested[0].Check.OK {
		t.Fatalf("TestProxies: %+v, err=%v", tested, err)
	}
	if prober.lastURL == nil || prober.lastURL.Scheme != "socks5h" {
		t.Fatalf("probed URL = %v, want socks5h", prober.lastURL)
	}
	if pw, ok := prober.lastURL.User.Password(); !ok || pw != "secret-password" {
		t.Fatalf("probed password = %q (%v), want secret-password", pw, ok)
	}
}
