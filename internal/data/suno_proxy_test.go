package data

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"

	"github.com/google/uuid"
)

func TestSunoProxyRepoIntegration(t *testing.T) {
	d := newIntegrationData(t)
	ctx := context.Background()
	proxies := NewSunoProxyRepo(d)
	accounts := NewSunoAccountRepo(d)

	maxOne := 1
	past := time.Now().UTC().Add(-time.Minute)

	// Create backup proxy first, then primary proxy with max_accounts=1 and expired timestamp.
	if n, err := proxies.CreateMany(ctx, []biz.SunoProxyInput{{
		Name:     "backup-1",
		Protocol: biz.SunoProxyProtocolHTTP,
		Host:     "backup.example.com",
		Port:     8080,
		Fallback: biz.SunoProxyFallbackNone,
	}}); err != nil || n != 1 {
		t.Fatalf("CreateMany backup: %d, %v", n, err)
	}
	list, err := proxies.List(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("List: %+v, %v", list, err)
	}
	backupID := list[0].ID

	if n, err := proxies.CreateMany(ctx, []biz.SunoProxyInput{{
		Name:          "primary-1",
		Protocol:      biz.SunoProxyProtocolSOCKS5,
		Host:          "primary.example.com",
		Port:          1080,
		MaxAccounts:   &maxOne,
		ExpiresAt:     &past,
		Fallback:      biz.SunoProxyFallbackBackup,
		BackupProxyID: &backupID,
	}}); err != nil || n != 1 {
		t.Fatalf("CreateMany primary: %d, %v", n, err)
	}
	all, _ := proxies.List(ctx)
	var primaryID uuid.UUID
	for _, p := range all {
		if p.Name == "primary-1" {
			primaryID = p.ID
		}
	}

	// Bind one account to primary-1 and verify ProxyDisplay + capacity enforcement.
	acc1, err := accounts.Create(ctx, &biz.SunoAccount{
		Name:                 "acc-1",
		AuthType:             biz.SunoAuthTypeOAuth,
		Status:               biz.SunoAccountStatusActive,
		Tier:                 biz.SunoTierPro,
		CredentialsEncrypted: "sealed",
		Weight:               1,
		ProxyID:              &primaryID,
	})
	if err != nil {
		t.Fatalf("Create acc1: %v", err)
	}
	if acc1.ProxyName != "primary-1" || acc1.ProxyDisplay != "socks5://primary.example.com:1080" {
		t.Fatalf("unexpected proxy ref: name=%q display=%q", acc1.ProxyName, acc1.ProxyDisplay)
	}

	// Second account exceeding max_accounts=1 must be rejected.
	if _, err := accounts.Create(ctx, &biz.SunoAccount{
		Name:                 "acc-2",
		AuthType:             biz.SunoAuthTypeOAuth,
		Status:               biz.SunoAccountStatusActive,
		Tier:                 biz.SunoTierFree,
		CredentialsEncrypted: "sealed",
		Weight:               1,
		ProxyID:              &primaryID,
	}); !errors.Is(err, biz.ErrSunoProxyCapacityExceeded) {
		t.Fatalf("expected ErrSunoProxyCapacityExceeded, got %v", err)
	}

	// Deleting a bound proxy skips it instead of deleting.
	delRes, err := proxies.Delete(ctx, []uuid.UUID{primaryID})
	if err != nil || delRes.Deleted != 0 || delRes.Skipped != 1 {
		t.Fatalf("Delete bound proxy = %+v, err=%v", delRes, err)
	}

	// Deleting a proxy referenced as backup_proxy_id by another proxy skips it too.
	delBackupRes, err := proxies.Delete(ctx, []uuid.UUID{backupID})
	if err != nil || delBackupRes.Deleted != 0 || delBackupRes.Skipped != 1 {
		t.Fatalf("Delete referenced backup proxy = %+v, err=%v", delBackupRes, err)
	}

	// ListAccounts returns acc1.
	bound, err := proxies.ListAccounts(ctx, primaryID)
	if err != nil || len(bound) != 1 || bound[0].ID != acc1.ID {
		t.Fatalf("ListAccounts = %+v, err=%v", bound, err)
	}

	// SweepExpired marks primary-1 expired and moves acc1 to backup-1.
	swept, err := proxies.SweepExpired(ctx, time.Now().UTC())
	if err != nil || swept != 1 {
		t.Fatalf("SweepExpired = %d, err=%v", swept, err)
	}
	primaryAfter, _ := proxies.Get(ctx, primaryID)
	if primaryAfter.Status != biz.SunoProxyStatusExpired {
		t.Fatalf("primary status = %q, want expired", primaryAfter.Status)
	}
	accAfter, _ := accounts.Get(ctx, acc1.ID)
	if accAfter.ProxyID == nil || *accAfter.ProxyID != backupID || accAfter.ProxyName != "backup-1" {
		t.Fatalf("account after expiry sweep: proxyID=%v name=%q", accAfter.ProxyID, accAfter.ProxyName)
	}

	// SweepExpired respects backup.MaxAccounts: create capped backup (max=1) and
	// an expired primary with 2 bound accounts; only 1 account moves to capped backup.
	if _, err := proxies.CreateMany(ctx, []biz.SunoProxyInput{{
		Name:        "backup-capped",
		Protocol:    biz.SunoProxyProtocolHTTP,
		Host:        "capped.example.com",
		Port:        8080,
		MaxAccounts: &maxOne,
		Fallback:    biz.SunoProxyFallbackNone,
	}}); err != nil {
		t.Fatalf("CreateMany backup-capped: %v", err)
	}
	var cappedID uuid.UUID
	for _, p := range mustListProxies(t, proxies) {
		if p.Name == "backup-capped" {
			cappedID = p.ID
		}
	}
	if _, err := proxies.CreateMany(ctx, []biz.SunoProxyInput{{
		Name:          "primary-overflow",
		Protocol:      biz.SunoProxyProtocolHTTP,
		Host:          "overflow.example.com",
		Port:          8080,
		ExpiresAt:     &past,
		Fallback:      biz.SunoProxyFallbackBackup,
		BackupProxyID: &cappedID,
	}}); err != nil {
		t.Fatalf("CreateMany primary-overflow: %v", err)
	}
	var overflowID uuid.UUID
	for _, p := range mustListProxies(t, proxies) {
		if p.Name == "primary-overflow" {
			overflowID = p.ID
		}
	}
	for _, name := range []string{"ov-1", "ov-2"} {
		if _, err := accounts.Create(ctx, &biz.SunoAccount{
			Name: name, AuthType: biz.SunoAuthTypeOAuth, Status: biz.SunoAccountStatusActive,
			Tier: biz.SunoTierPro, CredentialsEncrypted: "sealed", Weight: 1, ProxyID: &overflowID,
		}); err != nil {
			t.Fatalf("Create %s: %v", name, err)
		}
	}
	if _, err := proxies.SweepExpired(ctx, time.Now().UTC()); err != nil {
		t.Fatalf("SweepExpired overflow: %v", err)
	}
	cappedBound, err := proxies.ListAccounts(ctx, cappedID)
	if err != nil || len(cappedBound) != 1 {
		t.Fatalf("capped backup accounts = %d (err=%v); want 1 respecting MaxAccounts=1", len(cappedBound), err)
	}
}

func mustListProxies(t *testing.T, proxies biz.SunoProxyRepo) []*biz.SunoProxy {
	t.Helper()
	list, err := proxies.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return list
}
