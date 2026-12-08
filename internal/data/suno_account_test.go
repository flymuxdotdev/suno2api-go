package data

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"

	"github.com/google/uuid"
)

func TestSunoAccountRepoIntegration(t *testing.T) {
	d := newIntegrationData(t)
	ctx := context.Background()
	repo := NewSunoAccountRepo(d)
	state := NewSunoAccountStateRepo(d)

	// Also exercise Redis state in standalone integration mode.
	exerciseSunoAccountState(t, state)

	exp := time.Now().UTC().Add(15 * time.Minute).Truncate(time.Microsecond)
	a1, err := repo.Create(ctx, &biz.SunoAccount{
		Name:                 "oauth-one",
		AuthType:             biz.SunoAuthTypeOAuth,
		Status:               biz.SunoAccountStatusActive,
		Tier:                 biz.SunoTierPremier,
		CredentialsEncrypted: "sealed_1",
		Weight:               2,
		TokenExpiresAt:       &exp,
	})
	if err != nil {
		t.Fatalf("Create a1: %v", err)
	}
	a2, err := repo.Create(ctx, &biz.SunoAccount{
		Name:                 "oauth-two",
		AuthType:             biz.SunoAuthTypeOAuth,
		Status:               biz.SunoAccountStatusActive,
		Tier:                 biz.SunoTierPro,
		CredentialsEncrypted: "sealed_2",
		Weight:               1,
	})
	if err != nil {
		t.Fatalf("Create a2: %v", err)
	}

	// Reorder reverses display order.
	if err := repo.Reorder(ctx, []uuid.UUID{a2.ID, a1.ID}); err != nil {
		t.Fatalf("Reorder: %v", err)
	}
	list, err := repo.List(ctx)
	if err != nil || len(list) != 2 || list[0].ID != a2.ID || list[1].ID != a1.ID {
		t.Fatalf("List after reorder: %+v, err=%v", list, err)
	}

	// Update metadata.
	updated, err := repo.Update(ctx, a1.ID, biz.SunoAccountUpdateInput{
		Name:     "oauth-one-renamed",
		Note:     "primary",
		Priority: 10,
		Weight:   3,
	})
	if err != nil || updated.Name != "oauth-one-renamed" || updated.Priority != 10 || updated.Weight != 3 {
		t.Fatalf("Update: %+v, err=%v", updated, err)
	}

	// RecordRefreshFailure marks error and increments counter.
	if err := repo.RecordRefreshFailure(ctx, a1.ID, true, "invalid_grant"); err != nil {
		t.Fatalf("RecordRefreshFailure: %v", err)
	}
	got, err := repo.Get(ctx, a1.ID)
	if err != nil || got.Status != biz.SunoAccountStatusError || got.RefreshFailureCount != 1 || got.StatusMessage != "invalid_grant" {
		t.Fatalf("Get after failure: %+v, err=%v", got, err)
	}

	// Delete removes account and subsequent Get returns ErrSunoAccountNotFound.
	if err := repo.Delete(ctx, a1.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := repo.Get(ctx, a1.ID); !errors.Is(err, biz.ErrSunoAccountNotFound) {
		t.Fatalf("Get deleted: %v, want ErrSunoAccountNotFound", err)
	}
}

// The guards the gateway's automation leans on, against Postgres itself.
func TestSunoAccountRepoGuardsIntegration(t *testing.T) {
	d := newIntegrationData(t)
	ctx := context.Background()
	repo := NewSunoAccountRepo(d)

	create := func(t *testing.T, name, status string) *biz.SunoAccount {
		t.Helper()
		a, err := repo.Create(ctx, &biz.SunoAccount{
			Name: name, AuthType: biz.SunoAuthTypeOAuth, Status: status,
			Tier: biz.SunoTierPremier, CredentialsEncrypted: "sealed", Weight: 1,
		})
		if err != nil {
			t.Fatalf("Create %s: %v", name, err)
		}
		return a
	}
	get := func(t *testing.T, id uuid.UUID) *biz.SunoAccount {
		t.Helper()
		a, err := repo.Get(ctx, id)
		if err != nil {
			t.Fatalf("Get: %v", err)
		}
		return a
	}

	t.Run("a cooldown is extended and never shortened", func(t *testing.T) {
		a := create(t, "cooldown", biz.SunoAccountStatusActive)
		long := time.Now().UTC().Add(15 * time.Minute).Truncate(time.Microsecond)
		if err := repo.SetCooldown(ctx, a.ID, long, "out_of_credits"); err != nil {
			t.Fatalf("SetCooldown: %v", err)
		}
		if err := repo.SetCooldown(ctx, a.ID, long.Add(-10*time.Minute), "upstream_error"); err != nil {
			t.Fatalf("SetCooldown shorter: %v", err)
		}
		if got := get(t, a.ID); got.CooldownUntil == nil || !got.CooldownUntil.Equal(long) || got.CooldownReason != "out_of_credits" {
			t.Fatalf("cooldown = %v %q; want it kept at %v out_of_credits", got.CooldownUntil, got.CooldownReason, long)
		}
		longer := long.Add(time.Hour)
		if err := repo.SetCooldown(ctx, a.ID, longer, "rate_limited"); err != nil {
			t.Fatalf("SetCooldown longer: %v", err)
		}
		if got := get(t, a.ID); got.CooldownUntil == nil || !got.CooldownUntil.Equal(longer) || got.CooldownReason != "rate_limited" {
			t.Fatalf("cooldown = %v %q; want it extended to %v rate_limited", got.CooldownUntil, got.CooldownReason, longer)
		}
	})

	t.Run("only an active account is set to error", func(t *testing.T) {
		disabled := create(t, "disabled", biz.SunoAccountStatusDisabled)
		if applied, err := repo.MarkError(ctx, disabled.ID, "revoked"); err != nil || applied {
			t.Fatalf("MarkError on a disabled account = %v, %v; want it left alone", applied, err)
		}
		if err := repo.RecordRefreshFailure(ctx, disabled.ID, true, "invalid_grant"); err != nil {
			t.Fatalf("RecordRefreshFailure: %v", err)
		}
		if got := get(t, disabled.ID); got.Status != biz.SunoAccountStatusDisabled || got.RefreshFailureCount != 0 || got.StatusMessage != "" {
			t.Fatalf("account = %s with %d failures %q; a disabled account must not be modified", got.Status, got.RefreshFailureCount, got.StatusMessage)
		}

		active := create(t, "active", biz.SunoAccountStatusActive)
		if applied, err := repo.MarkError(ctx, active.ID, "first reason"); err != nil || !applied {
			t.Fatalf("MarkError = %v, %v; want it applied", applied, err)
		}
		if applied, err := repo.MarkError(ctx, active.ID, "second reason"); err != nil || applied {
			t.Fatalf("MarkError on an account already in error = %v, %v; want it left alone", applied, err)
		}
		if err := repo.RecordRefreshFailure(ctx, active.ID, false, "transient glitch"); err != nil {
			t.Fatalf("RecordRefreshFailure on error account: %v", err)
		}
		if got := get(t, active.ID); got.Status != biz.SunoAccountStatusError || got.StatusMessage != "first reason" || got.RefreshFailureCount != 1 {
			t.Fatalf("account = %s %q count=%d; want error with first reason preserved", got.Status, got.StatusMessage, got.RefreshFailureCount)
		}
	})

	t.Run("a working session takes an account back", func(t *testing.T) {
		a := create(t, "recover", biz.SunoAccountStatusError)
		read := get(t, a.ID)
		// Concurrent RecordCallResult / SetCooldown mutates updated_at without
		// changing credentials; RecoverTokens must still apply cleanly.
		if err := repo.RecordCallResult(ctx, a.ID, false, time.Now().UTC()); err != nil {
			t.Fatalf("RecordCallResult: %v", err)
		}
		zero, empty := 0, ""
		applied, updated, err := repo.RecoverTokens(ctx, a.ID, biz.SunoAccountTokenUpdate{
			CredentialsEncrypted: "sealed-again", StatusMessage: &empty, RefreshFailureCount: &zero,
		}, read.CredentialsEncrypted)
		if err != nil || !applied || updated == nil {
			t.Fatalf("RecoverTokens = %v, %+v, %v; want it applied", applied, updated, err)
		}
		if updated.Status != biz.SunoAccountStatusActive || updated.CredentialsEncrypted != "sealed-again" {
			t.Fatalf("account = %s %q; want it active with the new credentials", updated.Status, updated.CredentialsEncrypted)
		}
	})

	t.Run("an account changed since it was read is left as it was set", func(t *testing.T) {
		a := create(t, "superseded", biz.SunoAccountStatusError)
		read := get(t, a.ID)
		// The administrator re-imports while the refresh is under way.
		if _, err := repo.UpdateTokens(ctx, a.ID, biz.SunoAccountTokenUpdate{CredentialsEncrypted: "sealed-by-the-admin"}); err != nil {
			t.Fatalf("UpdateTokens: %v", err)
		}
		zero, empty := 0, ""
		applied, _, err := repo.RecoverTokens(ctx, a.ID, biz.SunoAccountTokenUpdate{
			CredentialsEncrypted: "sealed-stale", StatusMessage: &empty, RefreshFailureCount: &zero,
		}, read.CredentialsEncrypted)
		if err != nil || applied {
			t.Fatalf("RecoverTokens = %v, %v; want it to give way", applied, err)
		}
		if got := get(t, a.ID); got.CredentialsEncrypted != "sealed-by-the-admin" || got.Status != biz.SunoAccountStatusError {
			t.Fatalf("account = %s %q; the administrator's write should have been kept", got.Status, got.CredentialsEncrypted)
		}
	})

	t.Run("a disabled account is not taken back", func(t *testing.T) {
		a := create(t, "disabled-recover", biz.SunoAccountStatusDisabled)
		read := get(t, a.ID)
		zero, empty := 0, ""
		applied, _, err := repo.RecoverTokens(ctx, a.ID, biz.SunoAccountTokenUpdate{
			CredentialsEncrypted: "sealed-again", StatusMessage: &empty, RefreshFailureCount: &zero,
		}, read.CredentialsEncrypted)
		if err != nil || applied {
			t.Fatalf("RecoverTokens = %v, %v; a disabled account should be left to the administrator", applied, err)
		}
		if got := get(t, a.ID); got.Status != biz.SunoAccountStatusDisabled {
			t.Fatalf("account = %s; want it still disabled", got.Status)
		}
	})

	t.Run("an active account stays active when its session is written", func(t *testing.T) {
		a := create(t, "active-recover", biz.SunoAccountStatusActive)
		read := get(t, a.ID)
		zero, empty := 0, ""
		applied, updated, err := repo.RecoverTokens(ctx, a.ID, biz.SunoAccountTokenUpdate{
			CredentialsEncrypted: "sealed-again", StatusMessage: &empty, RefreshFailureCount: &zero,
		}, read.CredentialsEncrypted)
		if err != nil || !applied || updated.Status != biz.SunoAccountStatusActive {
			t.Fatalf("RecoverTokens = %v, %+v, %v; the account should have been written and left active", applied, updated, err)
		}
	})
}
