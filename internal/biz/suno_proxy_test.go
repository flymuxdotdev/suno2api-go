package biz

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/pkg/secure"

	"github.com/google/uuid"
)

type memSunoProxyRepo struct {
	proxies map[uuid.UUID]*SunoProxy
	getErr  func(id uuid.UUID) error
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
	if r.getErr != nil {
		if err := r.getErr(id); err != nil {
			return nil, err
		}
	}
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
			UpstreamProxyID:   in.UpstreamProxyID,
			ExpiresAt:         in.ExpiresAt,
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
	p.UpstreamProxyID = in.UpstreamProxyID
	p.ExpiresAt = in.ExpiresAt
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
	lastChain ProxyChain
}

func (f *fakeProxyProber) Probe(_ context.Context, chain ProxyChain) *SunoProxyCheck {
	f.lastChain = chain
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
	if len(prober.lastChain) != 1 || prober.lastChain[0].Scheme != "socks5h" {
		t.Fatalf("probed chain = %v, want single socks5h hop", prober.lastChain)
	}
	if pw, ok := prober.lastChain[0].User.Password(); !ok || pw != "secret-password" {
		t.Fatalf("probed password = %q (%v), want secret-password", pw, ok)
	}
}

func TestSunoProxyUsecaseNestedChainResolutionAndProbe(t *testing.T) {
	box, err := secure.NewBox(strings.Repeat("p", 32), sunoProxyBoxPurpose)
	if err != nil {
		t.Fatal(err)
	}
	repo := newMemSunoProxyRepo()
	prober := &fakeProxyProber{}
	uc := NewSunoProxyUsecaseWithBox(repo, prober, box)
	ctx := superCtx()

	// Create upstream relay A and exit proxy B pointing to A.
	if _, err := uc.CreateMany(ctx, []SunoProxyInput{{
		Name:     "relay-a",
		Protocol: SunoProxyProtocolHTTP,
		Host:     "relay.example.com",
		Port:     8080,
		Username: "relayuser",
		Password: "relaypass",
	}}); err != nil {
		t.Fatalf("CreateMany relay: %v", err)
	}
	list, _ := uc.List(ctx)
	relayID := list[0].ID

	if _, err := uc.CreateMany(ctx, []SunoProxyInput{{
		Name:            "exit-b",
		Protocol:        SunoProxyProtocolSOCKS5,
		Host:            "exit.example.com",
		Port:            1080,
		Username:        "exituser",
		Password:        "exitpass",
		UpstreamProxyID: &relayID,
	}}); err != nil {
		t.Fatalf("CreateMany exit: %v", err)
	}
	var exitID uuid.UUID
	for _, p := range mustListBizProxies(t, uc, ctx) {
		if p.Name == "exit-b" {
			exitID = p.ID
		}
	}

	// Self-reference is rejected at usecase validation.
	if _, err := uc.Update(ctx, relayID, SunoProxyInput{
		Name:            "relay-a",
		Protocol:        SunoProxyProtocolHTTP,
		Host:            "relay.example.com",
		Port:            8080,
		UpstreamProxyID: &relayID,
	}); !errors.Is(err, ErrSunoProxyChainCycle) {
		t.Fatalf("self-reference Update err = %v, want ErrSunoProxyChainCycle", err)
	}

	// ResolveProxyChain returns [relay-a, exit-b] in dial order with decrypted passwords.
	chain, err := uc.ResolveProxyChain(ctx, &exitID)
	if err != nil {
		t.Fatalf("ResolveProxyChain: %v", err)
	}
	if len(chain) != 2 {
		t.Fatalf("chain len = %d, want 2", len(chain))
	}
	if chain[0].String() != "http://relayuser:relaypass@relay.example.com:8080" {
		t.Fatalf("hop 0 = %q", chain[0].String())
	}
	if chain[1].String() != "socks5h://exituser:exitpass@exit.example.com:1080" {
		t.Fatalf("hop 1 = %q", chain[1].String())
	}

	// TestProxies passes full [relay-a, exit-b] chain to prober.
	tested, err := uc.TestProxies(ctx, []uuid.UUID{exitID})
	if err != nil || len(tested) != 1 || tested[0].Check == nil || !tested[0].Check.OK {
		t.Fatalf("TestProxies nested: %+v, err=%v", tested, err)
	}
	if len(prober.lastChain) != 2 || prober.lastChain[0].Host != "relay.example.com:8080" || prober.lastChain[1].Host != "exit.example.com:1080" {
		t.Fatalf("probed chain = %v, want [relay, exit]", prober.lastChain)
	}

	// Disabling upstream fails closed for both runtime resolution and probe.
	if err := uc.SetStatus(ctx, []uuid.UUID{relayID}, SunoProxyStatusDisabled); err != nil {
		t.Fatal(err)
	}
	if _, err := uc.ResolveProxyChain(ctx, &exitID); !errors.Is(err, ErrSunoProxyInvalid) {
		t.Fatalf("ResolveProxyChain with disabled upstream = %v, want ErrSunoProxyInvalid", err)
	}
	prober.lastChain = nil
	tested, err = uc.TestProxies(ctx, []uuid.UUID{exitID})
	if err != nil || len(tested) != 1 || tested[0].Check == nil || tested[0].Check.OK {
		t.Fatalf("TestProxies with disabled upstream should record failure: %+v, err=%v", tested, err)
	}
	if prober.lastChain != nil {
		t.Fatalf("prober must not be invoked when upstream is disabled, got %v", prober.lastChain)
	}

	// Re-enable upstream, then expire it -> ResolveProxyChain fails closed.
	_ = uc.SetStatus(ctx, []uuid.UUID{relayID}, SunoProxyStatusActive)
	past := time.Now().UTC().Add(-time.Minute)
	repo.proxies[relayID].ExpiresAt = &past
	if _, err := uc.ResolveProxyChain(ctx, &exitID); !errors.Is(err, ErrSunoProxyInvalid) {
		t.Fatalf("ResolveProxyChain with expired upstream = %v, want ErrSunoProxyInvalid", err)
	}
	repo.proxies[relayID].ExpiresAt = nil

	// Unseal failure on upstream returns ErrSunoCredentialUnsealFailed.
	repo.proxies[relayID].PasswordEncrypted = "corrupted-ciphertext"
	if _, err := uc.ResolveProxyChain(ctx, &exitID); !errors.Is(err, ErrSunoCredentialUnsealFailed) {
		t.Fatalf("ResolveProxyChain with unreadable upstream secret = %v, want ErrSunoCredentialUnsealFailed", err)
	}
	repo.proxies[relayID].PasswordEncrypted = ""

	// Storage error fetching upstream during TestProxies must propagate instead
	// of being recorded as "upstream proxy not found".
	dbErr := errors.New("postgres connection reset")
	repo.getErr = func(id uuid.UUID) error {
		if id == relayID {
			return dbErr
		}
		return nil
	}
	defer func() { repo.getErr = nil }()
	if _, err := uc.TestProxies(ctx, []uuid.UUID{exitID}); !errors.Is(err, dbErr) {
		t.Fatalf("TestProxies with upstream DB error = %v, want %v", err, dbErr)
	}
}

func mustListBizProxies(t *testing.T, uc *SunoProxyUsecase, ctx context.Context) []*SunoProxy {
	t.Helper()
	list, err := uc.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return list
}
