package biz

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/go-kratos/kratos/v3/log"
	"github.com/google/uuid"
)

// Rebuilding a voice.
//
// A rebuild repeats the enrolment steps without the customer: the kept
// sample is uploaded to another account, Suno's verification phrase is read
// in the customer's voice by the cloning provider, and the persona is
// created once Suno approves the match.
//
// It runs as the suno:voice_bind task. Suno's phrase stops being valid
// within about a minute of being issued, so from fetching it to submitting
// the match nothing may wait for a retry; everything around that may.

const (
	// How long one replica may hold a voice while rebuilding it. Must exceed
	// the Asynq attempt timeout (sunoVoiceBindAttemptTime = 6m) so the lease
	// never expires while an attempt is still running.
	voiceBindLease = 7 * time.Minute
	// Rebuilds give up after this horizon from when they were queued.
	voiceBindCycle = 15 * time.Minute
	// Burst deduplication bucket for EnqueueVoiceBind task IDs; kept short so
	// an archived or completed task never blacks out a 15-minute cycle.
	voiceBindDedupeWindow = 30 * time.Second
	// How many accounts one rebuild tries, and how many phrases it reads
	// on each before moving on.
	voiceBindMaxAccounts    = 3
	voiceBindPhraseAttempts = 2

	voiceProcessWait = 90 * time.Second
	voiceVerifyWait  = 90 * time.Second
	voiceMaxSample   = 64 << 20
	voicePruneBatch  = 200
)

// Rebuild is the suno:voice_bind task. It gives the voice an instance on an
// account outside p.Exclude. The error it returns is for asynq to retry,
// so it is nil once another attempt cannot help: a failure for good is
// recorded here and then, and never handed on as an error.
func (uc *SunoVoiceUsecase) Rebuild(ctx context.Context, p SunoVoiceBindPayload) error {
	voice, err := uc.voices.GetVoice(ctx, p.VoiceID)
	if err != nil {
		if errors.Is(err, ErrSunoVoiceNotFound) {
			return nil
		}
		return err
	}
	if !uc.Rebuildable(ctx) || voice.State == VoiceStateError {
		// A voice in error cannot be rebuilt from its sample: nothing is
		// left to try for it.
		return nil
	}
	if !p.DeadlineAt.IsZero() && !uc.now().Before(p.DeadlineAt) {
		// Giving up leaves the voice as it is, without a usable
		// instance: the next generation with it starts a fresh rebuild.
		return nil
	}

	// Another run may have rebuilt the voice while this task waited.
	instance, err := uc.voices.ReadyVoiceInstance(ctx, voice.ID)
	if err != nil {
		return err
	}
	if instance != nil && !voiceExcluded(p.Exclude, instance.AccountID) {
		return nil
	}

	now := uc.now()
	leaseUntil := now.Add(voiceBindLease)
	ok, err := uc.voices.AcquireBindLease(ctx, voice.ID, now, leaseUntil)
	if err != nil {
		return err
	}
	if !ok {
		return ErrVoiceBinding
	}
	defer func() {
		// The lease must not outlive this run, whatever became of ctx.
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = uc.voices.ReleaseBindLease(rctx, voice.ID, leaseUntil)
	}()

	bound, attempts, err := uc.bind(ctx, voice, p)
	uc.recordRebuild(ctx, voice, bound, attempts, err)
	if err == nil {
		return nil
	}
	if voiceBindPermanent(err) {
		return uc.MarkBindFailed(ctx, voice, err)
	}
	return err
}

// MarkBindFailed ends a rebuild that ran out of attempts. Only a rebuild
// that cannot ever succeed takes the voice out of service; any other leaves
// the voice for the next generation to try again.
func (uc *SunoVoiceUsecase) MarkBindFailed(ctx context.Context, voice *SunoVoice, err error) error {
	if !voiceBindPermanent(err) {
		return nil
	}
	return uc.voices.SetVoiceError(ctx, voice.ID, err.Error())
}

// voiceBindPermanent reports errors another rebuild would hit unchanged.
// Object storage ErrObjectNotFound is intentionally NOT permanent: bucket/prefix
// misconfiguration or transient S3 issues must not permanently brick voices.
func voiceBindPermanent(err error) bool {
	return errors.Is(err, ErrVoiceClonerRejected) ||
		errors.Is(err, ErrVoiceSampleMissing) ||
		errors.Is(err, ErrVoiceSampleTooShort)
}

// voiceBindSwitchAccount reports errors that are about the account, so the
// next one may do better. Everything else ends the rebuild.
func voiceBindSwitchAccount(err error) bool {
	if errors.Is(err, ErrVoiceSlotsFull) || errors.Is(err, ErrVoiceVerificationRejected) {
		return true
	}
	fe := classifySunoError(err)
	if fe == nil {
		return false
	}
	return fe.Scope == ScopeAccountCapability ||
		(fe.Stage == StageToken && fe.ShouldFailover()) ||
		fe.StatusCode == http.StatusUnauthorized ||
		fe.StatusCode == http.StatusForbidden
}

// bind rebuilds voice on the first account that takes it.
func (uc *SunoVoiceUsecase) bind(ctx context.Context, voice *SunoVoice, p SunoVoiceBindPayload) (*SunoVoiceInstance, []SunoUsageAttempt, error) {
	sample, vocalEnd, err := uc.loadSample(ctx, voice)
	if err != nil {
		return nil, nil, err
	}
	exclude := append([]uuid.UUID(nil), p.Exclude...)
	var (
		attempts []SunoUsageAttempt
		last     error
	)
	for n := 1; n <= voiceBindMaxAccounts; n++ {
		acc := uc.pickAccount(ctx, p.GroupID, exclude)
		if acc == nil {
			if last == nil {
				last = ErrVoiceNoAccount
			}
			break
		}
		exclude = append(exclude, acc.ID)

		started := uc.now()
		instance, berr := uc.bindOnAccount(ctx, voice, acc, sample, vocalEnd)
		attempts = append(attempts, voiceBindAttempt(n, acc, started, uc.now(), berr))
		if berr == nil {
			return instance, attempts, nil
		}
		last = berr
		if !voiceBindSwitchAccount(berr) {
			break
		}
	}
	return nil, attempts, last
}

// bindOnAccount enrols voice on acc with the synthesized phrase.
func (uc *SunoVoiceUsecase) bindOnAccount(ctx context.Context, voice *SunoVoice, acc *SunoAccount, sample []byte, vocalEnd float64) (*SunoVoiceInstance, error) {
	client := uc.voiceClient(acc)
	if client == nil {
		return nil, ErrVoiceDriverUnsupported
	}
	call := func(fn func(in SunoUpstreamRequest) error) error {
		return uc.voiceCall(ctx, acc, fn)
	}

	personas, err := voiceCall1(call, func(in SunoUpstreamRequest) (*SunoPersonaList, error) {
		return client.ListVoicePersonas(ctx, in)
	})
	if err != nil {
		return nil, err
	}
	if personas.SlotsFull() {
		return nil, ErrVoiceSlotsFull
	}

	// An earlier rebuild may have created the persona on this account and
	// run out of time before recording it.
	if known, kerr := uc.voices.VoiceInstanceOnAccount(ctx, voice.ID, acc.ID); kerr != nil {
		return nil, kerr
	} else if known != nil && known.NativePersonaID != "" {
		persona, perr := voiceCall1(call, func(in SunoUpstreamRequest) (*SunoPersona, error) {
			return client.GetVoicePersona(ctx, in, known.NativePersonaID)
		})
		if perr == nil && persona != nil && persona.ID != "" && !persona.IsTrashed {
			pctx, pcancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer pcancel()
			return uc.voices.PublishVoiceInstance(pctx, voice.ID, acc.ID, persona.ID, known.SourceRecordingID, uc.now())
		}
		if perr != nil && SunoUpstreamStatus(perr) != http.StatusNotFound {
			return nil, perr
		}
	}

	source, err := uc.uploadForRebuild(ctx, acc, call, client, sample, vocalEnd, false)
	if err != nil {
		return nil, err
	}
	if !source.Ready() || source.VoiceRecordingID == "" {
		return nil, fmt.Errorf("%w: the source recording is %s", ErrVoiceRecordingNotReady, source.Status)
	}

	for n := 0; n < voiceBindPhraseAttempts; n++ {
		// The phrase is short-lived: from here to submitting the match,
		// every step runs at once.
		phrase, err := voiceCall1(call, func(in SunoUpstreamRequest) (*SunoVoicePhrase, error) {
			return client.GetVoiceVerificationPhrase(ctx, in, voice.Language)
		})
		if err != nil {
			return nil, err
		}

		speech, err := uc.cloner.Speak(ctx, VoiceSpeechInput{
			Sample:   sample,
			Language: voice.Language,
			Text:     phrase.PhraseText,
		})
		if err != nil {
			return nil, err
		}

		verification, err := uc.uploadForRebuild(ctx, acc, call, client, speech, 0, true)
		if err != nil {
			return nil, err
		}
		if !verification.Ready() || verification.VoiceRecordingID == "" {
			return nil, fmt.Errorf("%w: the verification recording is %s", ErrVoiceRecordingNotReady, verification.Status)
		}

		match, err := voiceCall1(call, func(in SunoUpstreamRequest) (*SunoVoiceVerificationResult, error) {
			return client.SubmitVoiceVerification(ctx, in, SunoVoiceVerificationRequest{
				VoiceRecordingID:        source.VoiceRecordingID,
				VerificationRecordingID: verification.VoiceRecordingID,
				PhraseID:                phrase.PhraseID,
				WaitForResult:           voiceVerifyWait,
				RefreshToken:            uc.tokenRefresher(acc.ID),
			})
		})
		switch {
		case err != nil:
			// An expired phrase is not this account's fault: read a new one.
			if SunoUpstreamStatus(err) == http.StatusUnprocessableEntity {
				continue
			}
			return nil, err
		case match.Approved():
			persona, err := voiceCall1(call, func(in SunoUpstreamRequest) (*SunoPersona, error) {
				return client.CreateVoicePersona(ctx, in, SunoCreatePersonaRequest{
					Name:             voice.Name,
					Description:      voice.Description,
					PersonaType:      "vox",
					VoxAudioID:       source.ID,
					VocalStartS:      source.VocalStartS,
					VocalEndS:        source.VocalEndS,
					Source:           "random_song",
					IsVoiceRecording: true,
					VoiceRecordingID: source.VoiceRecordingID,
					VerificationID:   match.ID,
				})
			})
			if err != nil {
				return nil, err
			}
			// Detach from worker deadline cancellation because Suno has already created the persona.
			pctx, pcancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer pcancel()
			return uc.voices.PublishVoiceInstance(pctx, voice.ID, acc.ID, persona.ID, source.VoiceRecordingID, uc.now())
		case match.Rejected():
			continue
		default:
			return nil, fmt.Errorf("%w: speaker verification is %s", ErrVoiceRecordingNotReady, match.Status)
		}
	}
	return nil, ErrVoiceVerificationRejected
}

// uploadForRebuild uploads a PCM WAV to the account as a voice recording.
func (uc *SunoVoiceUsecase) uploadForRebuild(ctx context.Context, acc *SunoAccount, call func(func(SunoUpstreamRequest) error) error, client SunoVoiceClient, wav []byte, vocalEnd float64, verification bool) (*SunoProcessedVoice, error) {
	prefix := "persona-preview"
	if verification {
		prefix = "verification"
	}
	return voiceCall1(call, func(in SunoUpstreamRequest) (*SunoProcessedVoice, error) {
		return client.UploadVoiceRecording(ctx, in, SunoVoiceRecordingUpload{
			Audio:             wav,
			Extension:         "wav",
			Filename:          fmt.Sprintf("%s-%d.wav", prefix, uc.now().UnixMilli()),
			VocalStartS:       0,
			VocalEndS:         vocalEnd,
			Verification:      verification,
			WaitForProcessing: voiceProcessWait,
			RefreshToken:      uc.tokenRefresher(acc.ID),
		})
	})
}

// voiceCall1 runs fn through call and keeps its result.
func voiceCall1[T any](call func(func(SunoUpstreamRequest) error) error, fn func(in SunoUpstreamRequest) (T, error)) (T, error) {
	var out T
	err := call(func(in SunoUpstreamRequest) error {
		var err error
		out, err = fn(in)
		return err
	})
	return out, err
}

// loadSample reads the sample kept for a voice and the end of the vocal
// range Suno was told to use.
func (uc *SunoVoiceUsecase) loadSample(ctx context.Context, voice *SunoVoice) ([]byte, float64, error) {
	if uc.store == nil {
		// Misconfigured or temporarily unwired object storage is retryable and
		// must never permanently mark voices as VoiceStateError.
		return nil, 0, errors.New("object storage is not configured")
	}
	var (
		objectKey string
		vocalEnd  float64
	)
	if key := strings.TrimSpace(voice.SampleObjectKey); key != "" {
		// A generated_clip voice archives its dry-vocal PCM WAV directly on the
		// voice row (no suno_voice_recordings row exists for it).
		objectKey = key
		vocalEnd = voice.SampleDurationS
	} else {
		rec, err := uc.enrolments.GetVoiceRecording(ctx, voice.SourceRecordingID)
		if err != nil {
			if errors.Is(err, ErrVoiceRecordingNotFound) {
				return nil, 0, ErrVoiceSampleMissing
			}
			return nil, 0, err
		}
		if rec.SampleObjectKey == "" {
			return nil, 0, ErrVoiceSampleMissing
		}
		objectKey = rec.SampleObjectKey
		// The stored sample is already trimmed to [VocalStartS, VocalEndS], so on
		// rebuild it starts at 0 and spans the slice length.
		vocalEnd = rec.VocalEndS - rec.VocalStartS
	}
	rc, err := uc.store.Open(ctx, objectKey)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rc.Close() }()
	sample, err := io.ReadAll(io.LimitReader(rc, voiceMaxSample+1))
	if err != nil {
		return nil, 0, err
	}
	if len(sample) == 0 || len(sample) > voiceMaxSample {
		return nil, 0, ErrVoiceSampleMissing
	}
	if vocalEnd <= 0 || vocalEnd > VoiceVocalMaxSeconds {
		vocalEnd = VoiceVocalMaxSeconds
	}
	return sample, vocalEnd, nil
}

// pickAccount returns the best account that can take the voice now.
func (uc *SunoVoiceUsecase) pickAccount(ctx context.Context, groupID *uuid.UUID, exclude []uuid.UUID) *SunoAccount {
	all, err := uc.accounts.List(ctx)
	if err != nil {
		return nil
	}
	var best *SunoAccount
	for _, acc := range all {
		if voiceExcluded(exclude, acc.ID) {
			continue
		}
		if ok, _ := uc.accountUsable(ctx, acc, groupID); !ok {
			continue
		}
		if uc.voiceClient(acc) == nil {
			continue
		}
		if best == nil || acc.Priority < best.Priority ||
			(acc.Priority == best.Priority && acc.Position < best.Position) {
			best = acc
		}
	}
	return best
}

// voiceBindAttempt is one account's line in the rebuild's usage log.
func voiceBindAttempt(n int, acc *SunoAccount, started, ended time.Time, err error) SunoUsageAttempt {
	attempt := SunoUsageAttempt{
		N:           n,
		AccountID:   acc.ID.String(),
		AccountName: acc.Name,
		Outcome:     UsageStatusSuccess,
		DurationMs:  ended.Sub(started).Milliseconds(),
	}
	if err != nil {
		attempt.Outcome = voiceBindOutcome(err)
		attempt.Error = trimErr(err.Error())
	}
	return attempt
}

// voiceBindOutcome names a failed account attempt for the usage log.
func voiceBindOutcome(err error) string {
	switch {
	case errors.Is(err, ErrVoiceSlotsFull):
		return UsageErrNoAccount
	case errors.Is(err, ErrVoiceVerificationRejected):
		return UsageErrContentRejected
	case errors.Is(err, ErrSunoTokenRefreshFailed),
		SunoUpstreamStatus(err) == http.StatusUnauthorized,
		SunoUpstreamStatus(err) == http.StatusForbidden:
		return UsageErrAuthFailed
	case voiceBindPermanent(err):
		return UsageErrBadRequest
	default:
		return UsageErrUpstreamError
	}
}

// recordRebuild writes the rebuild into the usage log of the key that
// enrolled the voice.
func (uc *SunoVoiceUsecase) recordRebuild(ctx context.Context, voice *SunoVoice, instance *SunoVoiceInstance, attempts []SunoUsageAttempt, bindErr error) {
	if uc.logs == nil {
		return
	}
	entry := &SunoUsageLog{
		ID:        uuid.NewString(),
		At:        uc.now(),
		KeyID:     voice.APIKeyID,
		Operation: VoiceOperationRebind,
		Endpoint:  "suno:voice_bind " + voice.ID.String(),
		Status:    UsageStatusSuccess,
		Attempts:  attempts,
	}
	if key, err := uc.keys.Get(ctx, voice.APIKeyID); err == nil && key != nil {
		entry.KeyName = key.Name
	}
	if instance != nil {
		accountID := instance.AccountID
		entry.AccountID = &accountID
		if acc, err := uc.accounts.Get(ctx, accountID); err == nil && acc != nil {
			entry.AccountName = acc.Name
		}
	}
	if bindErr != nil {
		entry.Status = UsageStatusFailed
		entry.ErrorType = voiceBindOutcome(bindErr)
		entry.ErrorMessage = trimErr(bindErr.Error())
	}
	// The log must not fail the work it describes.
	if err := uc.logs.Create(ctx, entry); err != nil {
		log.Warn("suno voice write usage log failed", "request_id", entry.ID, "err", err)
	}
}

// PruneVoiceEnrolment forgets enrolment records older than cutoff that
// took no part in a voice: the samples of source recordings that never
// became one, and issued phrases. A customer's recording should not outlive
// the enrolment it was uploaded for.
func (uc *SunoVoiceUsecase) PruneVoiceEnrolment(ctx context.Context, cutoff time.Time) (recordings, phrases int, err error) {
	stale, err := uc.enrolments.OrphanVoiceRecordings(ctx, cutoff, voicePruneBatch)
	if err != nil {
		return 0, 0, err
	}
	for _, rec := range stale {
		// Delete the DB row conditionally (WHERE id = $1 AND voice_id IS NULL)
		// BEFORE removing the S3 sample so a concurrent EnrolVoice cannot lose
		// its sample to a TOCTOU race.
		deleted, derr := uc.enrolments.DeleteVoiceRecording(ctx, rec.ID)
		if derr != nil || !deleted {
			continue
		}
		if rec.SampleObjectKey != "" && uc.store != nil {
			if err := uc.store.Delete(ctx, rec.SampleObjectKey); err != nil {
				log.Warn("suno voice prune sample delete failed", "recording_id", rec.ID, "key", rec.SampleObjectKey, "err", err)
			}
		}
		recordings++
	}
	phrases, err = uc.enrolments.DeleteVoicePhrasesOlderThan(ctx, cutoff, voicePruneBatch)
	return recordings, phrases, err
}

func voiceExcluded(exclude []uuid.UUID, id uuid.UUID) bool {
	for _, e := range exclude {
		if e == id {
			return true
		}
	}
	return false
}
