package biz

import (
	"context"
	"errors"
	"time"

	"github.com/go-kratos/kratos/v3/log"
	"github.com/google/uuid"
)

// TaskSunoMaintainPool brings the account pool up to date with what Suno
// says about its accounts.
const TaskSunoMaintainPool = "suno:maintain_pool"

const (
	// Suno is asked about one account at a time.
	sunoPoolMaintenanceSpacing = 200 * time.Millisecond
	// A session and a balance each take a round trip.
	sunoPoolMaintenancePerAccount = 30 * time.Second

	cooldownPastDue = "past_due"
)

// SunoPoolMaintenance is what one go over the account pool found and did.
type SunoPoolMaintenance struct {
	// Checked is how many accounts were looked at.
	Checked int
	// Recovered were in error and are back: their session works again.
	Recovered int
	// Revoked were put in error: their session is no longer valid.
	Revoked int
	// Cooled have nothing to pay with, and are left alone until they have.
	Cooled int
	// Cleared had credits again, and are no longer left alone.
	Cleared int
}

// MaintainPool looks at every account the administrator has not disabled
// and makes the pool say what Suno says. A session that works again takes
// its account out of error, and one that is no longer valid puts it there.
// Each balance is brought up to date, so that an account with nothing to
// pay with is left alone until it has, without a client's request having to
// find that out.
func (uc *SunoAccountUsecase) MaintainPool(ctx context.Context) (SunoPoolMaintenance, error) {
	accounts, err := uc.repo.List(ctx)
	if err != nil {
		return SunoPoolMaintenance{}, err
	}
	var res SunoPoolMaintenance
	for _, a := range accounts {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		// Disabled is the administrator's, and stays so until they say
		// otherwise.
		if a.Status == SunoAccountStatusDisabled {
			continue
		}
		if !uc.maintainAccount(ctx, a.ID, &res) {
			continue
		}
		select {
		case <-ctx.Done():
			return res, ctx.Err()
		case <-time.After(sunoPoolMaintenanceSpacing):
		}
	}
	return res, nil
}

func (uc *SunoAccountUsecase) maintainAccount(ctx context.Context, id uuid.UUID, res *SunoPoolMaintenance) bool {
	ctx, cancel := context.WithTimeout(ctx, sunoPoolMaintenancePerAccount)
	defer cancel()

	// Re-read fresh so an account disabled or deleted after List() is skipped.
	a, err := uc.repo.Get(ctx, id)
	if err != nil || a == nil || a.Status == SunoAccountStatusDisabled {
		return false
	}
	res.Checked++

	was := a.Status
	// An account in error is asked for a new session whatever is cached:
	// whether one can be had is what says if it can come back.
	if was == SunoAccountStatusError {
		_, _, err = uc.ForceRefreshAccessToken(ctx, a.ID)
	} else {
		_, _, err = uc.AccessToken(ctx, a.ID)
	}
	if err != nil {
		if errors.Is(err, ErrSunoTokenRevoked) && was != SunoAccountStatusError {
			res.Revoked++
		}
		// Whatever else went wrong is on record with the refresh, and the
		// account is left as it is until the next go over the pool.
		return true
	}
	if now, gerr := uc.repo.Get(ctx, a.ID); gerr == nil && was == SunoAccountStatusError && now.Status == SunoAccountStatusActive {
		// Clerk signing a token says the session lives, not that Studio
		// takes it: an account put in error for Studio refusing its
		// tokens would otherwise come back every round, only to be
		// refused three times by clients' requests again.
		if uc.studioRefuses(ctx, now) {
			if _, merr := uc.repo.MarkError(ctx, a.ID, "Studio still refuses the account's tokens"); merr != nil {
				log.Warn("suno pool maintenance could not put an account back in error", "account_id", a.ID, "err", merr)
			}
			return true
		}
		res.Recovered++
		if uc.state != nil {
			_ = uc.state.ClearAuthFailure(ctx, a.ID)
		}
		a = now
	}

	// The balance. A failure is kept with the account for the console, and
	// tried again next time.
	updated, berr := uc.refreshBilling(ctx, a.ID)
	if berr != nil || updated == nil || updated.Billing == nil {
		return true
	}
	switch {
	case updated.Billing.Credits <= 0 || updated.Billing.IsPastDue:
		reason := cooldownOutOfCredits
		if updated.Billing.IsPastDue {
			reason = cooldownPastDue
		}
		if err := uc.repo.SetCooldown(ctx, a.ID, time.Now().UTC().Add(uc.tuning.CooldownOutOfCredits), reason); err != nil {
			log.Warn("suno pool maintenance could not cool an account down", "account_id", a.ID, "err", err)
			return true
		}
		res.Cooled++
	default:
		// Only a pause that was for want of credits or past-due is lifted,
		// checked atomically in storage so fresh rate_limited / proxy_invalid /
		// upstream_error cooldowns set concurrently are never wiped.
		cleared, err := uc.repo.ClearCooldownIfReason(ctx, a.ID, cooldownOutOfCredits, cooldownPastDue)
		if err != nil {
			log.Warn("suno pool maintenance could not lift an account's cooldown", "account_id", a.ID, "err", err)
			return true
		}
		if cleared {
			res.Cleared++
		}
	}
	return true
}

// studioRefuses says whether Studio turns the account's current token away
// (401 or 403 on the billing endpoint). Anything else, a fault on the way
// included, is not held against the account.
func (uc *SunoAccountUsecase) studioRefuses(ctx context.Context, acc *SunoAccount) bool {
	if uc.oauth == nil {
		return false
	}
	token, _, err := uc.AccessToken(ctx, acc.ID)
	if err != nil {
		return false
	}
	proxyURL, err := uc.resolveProxy(ctx, acc.ProxyID)
	if err != nil {
		return false
	}
	_, err = uc.oauth.GetBilling(ctx, proxyURL, token, acc.ID)
	var uerr *SunoUpstreamError
	return errors.As(err, &uerr) && (uerr.StatusCode == 401 || uerr.StatusCode == 403)
}
