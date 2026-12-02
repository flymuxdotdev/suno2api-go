package biz

import (
	"context"
	"time"

	"github.com/go-kratos/kratos/v3/log"
	"github.com/google/uuid"
)

// voiceAccountCheckBucket is how long one look at an account's voices
// stands for every change of the same kind to it.
const voiceAccountCheckBucket = 15 * time.Minute

// ObserveSunoAccountRepo wraps the account store so that every change that
// takes an account out of service for a while (deleted, in error, disabled,
// out of credits, a cooldown longer than a submission waits, moved out of a
// group, its session replaced) queues a look at the voices on it. Every
// writer of account state goes through the store, so none is missed. A
// short cooldown queues nothing: the copies on the account still count.
//
// The look is queued, never run inline, and a failure to queue it never
// fails the change itself: generations top a voice's copies up as well.
func ObserveSunoAccountRepo(inner SunoAccountRepo, queue SunoVoiceQueue, tuning SunoTuningSource) SunoAccountRepo {
	if inner == nil || queue == nil {
		return inner
	}
	return &observedSunoAccountRepo{
		SunoAccountRepo: inner,
		queue:           queue,
		tuning:          tuning,
		now:             func() time.Time { return time.Now().UTC() },
	}
}

type observedSunoAccountRepo struct {
	SunoAccountRepo
	queue  SunoVoiceQueue
	tuning SunoTuningSource
	now    func() time.Time
}

func (r *observedSunoAccountRepo) currentTuning(ctx context.Context) SunoTuning {
	if r.tuning != nil {
		return r.tuning.Current(ctx)
	}
	return DefaultSunoTuning()
}

func (r *observedSunoAccountRepo) notify(ctx context.Context, id uuid.UUID, kind string, groups ...*uuid.UUID) {
	// Keys without a group may use any account, so they lose the copy too.
	hasNil := false
	for _, g := range groups {
		hasNil = hasNil || g == nil
	}
	if !hasNil {
		groups = append(groups, nil)
	}
	p := SunoVoiceAccountCheckPayload{
		AccountID: id,
		Kind:      kind,
		Groups:    groups,
		Bucket:    r.now().Truncate(voiceAccountCheckBucket).Unix(),
	}
	if err := r.queue.EnqueueVoiceAccountCheck(context.WithoutCancel(ctx), p); err != nil {
		log.Warn("suno voice account check could not be queued", "account_id", id, "kind", kind, "err", err)
	}
}

// group reads the account's group before a change, for the copies it held.
func (r *observedSunoAccountRepo) group(ctx context.Context, id uuid.UUID) (*uuid.UUID, bool) {
	acc, err := r.SunoAccountRepo.Get(ctx, id)
	if err != nil || acc == nil {
		return nil, false
	}
	return acc.GroupID, true
}

func (r *observedSunoAccountRepo) Delete(ctx context.Context, id uuid.UUID) error {
	group, known := r.group(ctx, id)
	if err := r.SunoAccountRepo.Delete(ctx, id); err != nil {
		return err
	}
	if known {
		r.notify(ctx, id, VoiceAccountDeleted, group)
	} else {
		r.notify(ctx, id, VoiceAccountDeleted)
	}
	return nil
}

func (r *observedSunoAccountRepo) SetStatus(ctx context.Context, id uuid.UUID, status, message string) error {
	if err := r.SunoAccountRepo.SetStatus(ctx, id, status, message); err != nil {
		return err
	}
	if status == SunoAccountStatusError || status == SunoAccountStatusDisabled {
		r.notifyUnusable(ctx, id)
	}
	return nil
}

func (r *observedSunoAccountRepo) MarkError(ctx context.Context, id uuid.UUID, message string) (bool, error) {
	applied, err := r.SunoAccountRepo.MarkError(ctx, id, message)
	if err == nil && applied {
		r.notifyUnusable(ctx, id)
	}
	return applied, err
}

func (r *observedSunoAccountRepo) RecordRefreshFailure(ctx context.Context, id uuid.UUID, markError bool, message string) error {
	if err := r.SunoAccountRepo.RecordRefreshFailure(ctx, id, markError, message); err != nil {
		return err
	}
	if markError {
		r.notifyUnusable(ctx, id)
	}
	return nil
}

func (r *observedSunoAccountRepo) SetCooldown(ctx context.Context, id uuid.UUID, until time.Time, reason string) error {
	if err := r.SunoAccountRepo.SetCooldown(ctx, id, until, reason); err != nil {
		return err
	}
	if reason == cooldownOutOfCredits || reason == cooldownPastDue ||
		until.Sub(r.now()) > r.currentTuning(ctx).SubmitTimeout {
		r.notifyUnusable(ctx, id)
	}
	return nil
}

func (r *observedSunoAccountRepo) notifyUnusable(ctx context.Context, id uuid.UUID) {
	group, _ := r.group(ctx, id)
	r.notify(ctx, id, VoiceAccountUnusable, group)
}

func (r *observedSunoAccountRepo) Update(ctx context.Context, id uuid.UUID, in SunoAccountUpdateInput) (*SunoAccount, error) {
	before, known := r.group(ctx, id)
	updated, err := r.SunoAccountRepo.Update(ctx, id, in)
	if err != nil {
		return updated, err
	}
	if known && before != nil && (updated == nil || updated.GroupID == nil || *updated.GroupID != *before) {
		r.notify(ctx, id, VoiceAccountRegrouped, before)
	}
	return updated, nil
}

// UpdateTokens is how a session is reimported, which may be another Suno
// user's.
func (r *observedSunoAccountRepo) UpdateTokens(ctx context.Context, id uuid.UUID, upd SunoAccountTokenUpdate) (*SunoAccount, error) {
	updated, err := r.SunoAccountRepo.UpdateTokens(ctx, id, upd)
	if err != nil {
		return updated, err
	}
	var group *uuid.UUID
	if updated != nil {
		group = updated.GroupID
	}
	r.notify(ctx, id, VoiceAccountReimported, group)
	return updated, nil
}
