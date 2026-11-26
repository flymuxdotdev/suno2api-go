package biz

import (
	"context"
	"errors"
	"time"

	"github.com/go-kratos/kratos/v3/log"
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
		res.Checked++
		uc.maintainAccount(ctx, a, &res)
		select {
		case <-ctx.Done():
			return res, ctx.Err()
		case <-time.After(sunoPoolMaintenanceSpacing):
		}
	}
	return res, nil
}

func (uc *SunoAccountUsecase) maintainAccount(ctx context.Context, a *SunoAccount, res *SunoPoolMaintenance) {
	ctx, cancel := context.WithTimeout(ctx, sunoPoolMaintenancePerAccount)
	defer cancel()

	was := a.Status
	// An account in error is asked for a new session whatever is cached:
	// whether one can be had is what says if it can come back.
	var err error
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
		return
	}
	if now, gerr := uc.repo.Get(ctx, a.ID); gerr == nil && was == SunoAccountStatusError && now.Status == SunoAccountStatusActive {
		res.Recovered++
		a = now
	}

	// The balance. A failure is kept with the account for the console, and
	// tried again next time.
	updated, berr := uc.refreshBilling(ctx, a.ID)
	if berr != nil || updated == nil || updated.Billing == nil {
		return
	}
	switch {
	case updated.Billing.Credits <= 0 || updated.Billing.IsPastDue:
		reason := cooldownOutOfCredits
		if updated.Billing.IsPastDue {
			reason = cooldownPastDue
		}
		if err := uc.repo.SetCooldown(ctx, a.ID, time.Now().UTC().Add(uc.tuning.CooldownOutOfCredits), reason); err != nil {
			log.Warn("suno pool maintenance could not cool an account down", "account_id", a.ID, "err", err)
			return
		}
		res.Cooled++
	case a.CooldownUntil != nil && (a.CooldownReason == cooldownOutOfCredits || a.CooldownReason == cooldownPastDue):
		// Only a pause that was for want of credits is lifted, and only
		// by credits: one set for another reason runs its course.
		if err := uc.repo.ClearCooldown(ctx, a.ID); err != nil {
			log.Warn("suno pool maintenance could not lift an account's cooldown", "account_id", a.ID, "err", err)
			return
		}
		res.Cleared++
	}
}
