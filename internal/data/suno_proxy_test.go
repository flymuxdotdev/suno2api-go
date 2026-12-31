package data

import (
	"context"
	"errors"
	"fmt"
	"sync"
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

func TestSunoProxyRepoNestedUpstreamConstraintsIntegration(t *testing.T) {
	d := newIntegrationData(t)
	ctx := context.Background()
	proxies := NewSunoProxyRepo(d)

	// 1. Create relay A (no upstream) and exit B (upstream = A).
	if n, err := proxies.CreateMany(ctx, []biz.SunoProxyInput{{
		Name:     "relay-a",
		Protocol: biz.SunoProxyProtocolHTTP,
		Host:     "relay.example.com",
		Port:     8080,
		Fallback: biz.SunoProxyFallbackNone,
	}}); err != nil || n != 1 {
		t.Fatalf("CreateMany relay-a: %d, %v", n, err)
	}
	var relayID uuid.UUID
	for _, p := range mustListProxies(t, proxies) {
		if p.Name == "relay-a" {
			relayID = p.ID
		}
	}

	if n, err := proxies.CreateMany(ctx, []biz.SunoProxyInput{{
		Name:            "exit-b",
		Protocol:        biz.SunoProxyProtocolSOCKS5,
		Host:            "exit.example.com",
		Port:            1080,
		Fallback:        biz.SunoProxyFallbackNone,
		UpstreamProxyID: &relayID,
	}}); err != nil || n != 1 {
		t.Fatalf("CreateMany exit-b: %d, %v", n, err)
	}
	var exitID uuid.UUID
	for _, p := range mustListProxies(t, proxies) {
		if p.Name == "exit-b" {
			exitID = p.ID
		}
	}
	gotExit, err := proxies.Get(ctx, exitID)
	if err != nil || gotExit.UpstreamProxyID == nil || *gotExit.UpstreamProxyID != relayID {
		t.Fatalf("Get exit-b = %+v, err=%v", gotExit, err)
	}

	// 2. Creating a 3rd hop (C -> B -> A) must fail with ErrSunoProxyChainTooDeep.
	if _, err := proxies.CreateMany(ctx, []biz.SunoProxyInput{{
		Name:            "exit-c",
		Protocol:        biz.SunoProxyProtocolHTTP,
		Host:            "exit-c.example.com",
		Port:            8080,
		Fallback:        biz.SunoProxyFallbackNone,
		UpstreamProxyID: &exitID,
	}}); !errors.Is(err, biz.ErrSunoProxyChainTooDeep) {
		t.Fatalf("CreateMany 3-hop chain err = %v, want ErrSunoProxyChainTooDeep", err)
	}

	// 3. Updating relay-a to point to another proxy D would make B a 3-hop chain -> rejected.
	if _, err := proxies.CreateMany(ctx, []biz.SunoProxyInput{{
		Name:     "relay-d",
		Protocol: biz.SunoProxyProtocolHTTP,
		Host:     "relay-d.example.com",
		Port:     8080,
		Fallback: biz.SunoProxyFallbackNone,
	}}); err != nil {
		t.Fatalf("CreateMany relay-d: %v", err)
	}
	var relayDID uuid.UUID
	for _, p := range mustListProxies(t, proxies) {
		if p.Name == "relay-d" {
			relayDID = p.ID
		}
	}
	if _, err := proxies.Update(ctx, relayID, biz.SunoProxyInput{
		Name:            "relay-a",
		Protocol:        biz.SunoProxyProtocolHTTP,
		Host:            "relay.example.com",
		Port:            8080,
		Fallback:        biz.SunoProxyFallbackNone,
		UpstreamProxyID: &relayDID,
	}); !errors.Is(err, biz.ErrSunoProxyChainTooDeep) {
		t.Fatalf("Update relay-a with downstream exit-b err = %v, want ErrSunoProxyChainTooDeep", err)
	}

	// 4. Updating relay-a to point to exit-b (2-node cycle) -> ErrSunoProxyChainCycle.
	if _, err := proxies.Update(ctx, relayID, biz.SunoProxyInput{
		Name:            "relay-a",
		Protocol:        biz.SunoProxyProtocolHTTP,
		Host:            "relay.example.com",
		Port:            8080,
		Fallback:        biz.SunoProxyFallbackNone,
		UpstreamProxyID: &exitID,
	}); !errors.Is(err, biz.ErrSunoProxyChainCycle) {
		t.Fatalf("Update 2-node cycle err = %v, want ErrSunoProxyChainCycle", err)
	}

	// 5. Deleting relay-a alone skips it because exit-b references it as upstream.
	delRelay, err := proxies.Delete(ctx, []uuid.UUID{relayID})
	if err != nil || delRelay.Deleted != 0 || delRelay.Skipped != 1 {
		t.Fatalf("Delete referenced upstream = %+v, err=%v", delRelay, err)
	}

	// 6. Batch deleting [relay-a, exit-b] together deletes exit-b first, then relay-a cleanly.
	delBoth, err := proxies.Delete(ctx, []uuid.UUID{relayID, exitID})
	if err != nil || delBoth.Deleted != 2 || delBoth.Skipped != 0 {
		t.Fatalf("Batch delete [upstream, downstream] = %+v, err=%v", delBoth, err)
	}
}

func TestSunoProxyRepoConcurrentDeleteAndSetUpstreamIntegration(t *testing.T) {
	d := newIntegrationData(t)
	ctx := context.Background()
	proxies := NewSunoProxyRepo(d)

	// Race Delete(Q) against Update(P.upstream=Q) and CreateMany(C.upstream=Q)
	// repeatedly: neither path may leave a dangling upstream_proxy_id or fail
	// with an unhandled FK/deadlock error.
	for i := range 12 {
		qName := fmt.Sprintf("race-q-%d", i)
		pName := fmt.Sprintf("race-p-%d", i)
		if _, err := proxies.CreateMany(ctx, []biz.SunoProxyInput{
			{Name: qName, Protocol: biz.SunoProxyProtocolHTTP, Host: "q.example.com", Port: 8080, Fallback: biz.SunoProxyFallbackNone},
			{Name: pName, Protocol: biz.SunoProxyProtocolSOCKS5, Host: "p.example.com", Port: 1080, Fallback: biz.SunoProxyFallbackNone},
		}); err != nil {
			t.Fatalf("seed iteration %d: %v", i, err)
		}
		var qID, pID uuid.UUID
		for _, p := range mustListProxies(t, proxies) {
			if p.Name == qName {
				qID = p.ID
			}
			if p.Name == pName {
				pID = p.ID
			}
		}

		start := make(chan struct{})
		var (
			wg      sync.WaitGroup
			delRes  *biz.SunoProxyDeleteResult
			delErr  error
			updErr  error
			creErr  error
			creName = fmt.Sprintf("race-c-%d", i)
		)
		wg.Add(3)
		go func() {
			defer wg.Done()
			<-start
			delRes, delErr = proxies.Delete(ctx, []uuid.UUID{qID})
		}()
		go func() {
			defer wg.Done()
			<-start
			_, updErr = proxies.Update(ctx, pID, biz.SunoProxyInput{
				Name:            pName,
				Protocol:        biz.SunoProxyProtocolSOCKS5,
				Host:            "p.example.com",
				Port:            1080,
				Fallback:        biz.SunoProxyFallbackNone,
				UpstreamProxyID: &qID,
			})
		}()
		go func() {
			defer wg.Done()
			<-start
			_, creErr = proxies.CreateMany(ctx, []biz.SunoProxyInput{{
				Name:            creName,
				Protocol:        biz.SunoProxyProtocolHTTP,
				Host:            "c.example.com",
				Port:            8080,
				Fallback:        biz.SunoProxyFallbackNone,
				UpstreamProxyID: &qID,
			}})
		}()
		close(start)
		wg.Wait()

		if delErr != nil {
			t.Fatalf("iter %d Delete(Q) unexpected error: %v", i, delErr)
		}
		if updErr != nil && !errors.Is(updErr, biz.ErrSunoProxyNotFound) {
			t.Fatalf("iter %d Update(P.upstream=Q) unexpected error: %v", i, updErr)
		}
		if creErr != nil && !errors.Is(creErr, biz.ErrSunoProxyNotFound) {
			t.Fatalf("iter %d CreateMany(C.upstream=Q) unexpected error: %v", i, creErr)
		}

		// Verify strict referential consistency: if Q was deleted, neither P nor C may point to Q.
		all := mustListProxies(t, proxies)
		exists := make(map[uuid.UUID]bool, len(all))
		for _, p := range all {
			exists[p.ID] = true
		}
		for _, p := range all {
			if p.UpstreamProxyID != nil && !exists[*p.UpstreamProxyID] {
				t.Fatalf("iter %d dangling upstream_proxy_id %s on proxy %s (delRes=%+v)", i, p.UpstreamProxyID, p.Name, delRes)
			}
		}
		if delRes.Deleted == 1 && (updErr == nil || creErr == nil) {
			t.Fatalf("iter %d Delete(Q) succeeded while reference write also succeeded: updErr=%v creErr=%v", i, updErr, creErr)
		}
		if delRes.Deleted == 0 && delRes.Skipped != 1 {
			t.Fatalf("iter %d unexpected delRes=%+v", i, delRes)
		}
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
