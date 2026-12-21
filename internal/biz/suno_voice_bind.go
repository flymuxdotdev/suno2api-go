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
	// After a rebuild that failed for the moment, the next one waits
	// voiceBindBackoffBase, doubled for each further failure in a row, up to
	// voiceBindBackoffMax. The lease is held for the wait, so neither a
	// waiting generation nor a queued task starts another one before.
	voiceBindBackoffBase = 30 * time.Second
	voiceBindBackoffMax  = 5 * time.Minute
	// How many phrases a rebuild reads on each account before moving on.
	voiceBindPhraseAttempts = 2

	voiceProcessWait = 90 * time.Second
	voiceVerifyWait  = 90 * time.Second
	voiceMaxSample   = 64 << 20
	voicePruneBatch  = 200
)

// Rebuild is the suno:voice_bind task. It gives the voice one more copy in
// the group, on an account that holds none: restored from Suno's trash when
// the account still has the evicted persona, enrolled again otherwise. The
// error it returns is for asynq to retry, so it is nil once another attempt
// cannot help: a failure for good is recorded here and then, and never
// handed on as an error.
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

	// Another run may have given the group what this one is for while it
	// waited.
	done, err := uc.bindSatisfied(ctx, voice, p)
	if err != nil {
		return err
	}
	if done {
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
	deferred := false
	defer func() {
		if deferred {
			// Held on as the back-off; it runs out by itself.
			return
		}
		// The lease must not outlive this run, whatever became of ctx.
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = uc.voices.ReleaseBindLease(rctx, voice.ID, leaseUntil)
	}()

	bound, attempts, err := uc.bind(ctx, voice, p)
	uc.recordRebuild(ctx, voice, bound, attempts, err)
	if err == nil {
		// Keep a freshly restored or rebuilt copy out of eviction candidates
		// while a waiting generation picks it up.
		tctx, tcancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		_ = uc.voices.TouchVoiceUsed(tctx, voice.ID, uc.now(), voiceTouchInterval)
		if voice.BindFailureCount > 0 {
			_ = uc.voices.ResetBindFailures(tctx, voice.ID)
		}
		tcancel()
		// One copy a task: a group still short of copies gets the next one.
		// The lease is still held, so it is queued once this run is over.
		step := p.Step + 1
		if bound != nil {
			step = bound.Generation
		}
		uc.topUpAfter(ctx, voice.ID, p.GroupID, step)
		return nil
	}
	if voiceBindPermanent(err) {
		return uc.MarkBindFailed(ctx, voice, err)
	}
	// A group with no account to take another copy only gets one once its
	// accounts change, and then the next generation or account check queues
	// it again. Only a generation that waits for this copy keeps trying.
	// The same for a provider that cannot clone the voice: nothing changes
	// by asking again, so the next generation or a change of provider is
	// what brings it back.
	if errors.Is(err, ErrVoiceNoAccount) && p.Kind != VoiceBindNeed {
		return nil
	}
	if errors.Is(err, ErrVoiceClonerUnsupported) {
		// Nothing about the voice is wrong and asking again cannot help;
		// but the generations waiting for it would queue a rebuild each
		// dedupe window. Hold the lease for the longest back-off instead:
		// the next generation after it, or a change of provider, tries
		// again.
		hctx, hcancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		ok, herr := uc.voices.HoldBindLease(hctx, voice.ID, leaseUntil, uc.now().Add(voiceBindBackoffMax))
		hcancel()
		if herr == nil && ok {
			deferred = true
		}
		log.Warn("suno voice rebuild stopped: the voice provider cannot clone the voice",
			"voice_id", voice.ID, "language", voice.Language, "retry_in", voiceBindBackoffMax, "err", err)
		return nil
	}
	// A failure for the moment: hold the lease on as a back-off instead of
	// letting asynq retry at once. Every generation waiting for the voice
	// would otherwise queue a fresh rebuild each dedupe window, each with
	// its own retries, and each run may call the paid voice cloner. The
	// next generation after the back-off queues the next rebuild.
	retryAt := uc.now().Add(voiceBindBackoff(voice.BindFailureCount))
	dctx, dcancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	ok, derr := uc.voices.DeferBindLease(dctx, voice.ID, leaseUntil, retryAt)
	dcancel()
	if derr != nil || !ok {
		// The back-off could not be recorded: fall back to asynq's retry.
		return err
	}
	deferred = true
	log.Warn("suno voice rebuild failed; backing off",
		"voice_id", voice.ID, "failures", voice.BindFailureCount+1, "retry_at", retryAt, "err", err)
	return fmt.Errorf("%w: %w", ErrVoiceBindBackingOff, err)
}

// voiceBindBackoff is how long the next rebuild waits after failures
// rebuilds in a row failed for the moment, counting the one just over.
func voiceBindBackoff(failures int) time.Duration {
	d := voiceBindBackoffBase
	for range max(failures, 0) {
		d *= 2
		if d >= voiceBindBackoffMax {
			return voiceBindBackoffMax
		}
	}
	return d
}

// MarkBindFailed ends a rebuild that ran out of attempts. Only a rebuild
// that cannot ever succeed takes the voice out of service; any other leaves
// the voice for the next generation to try again.
func (uc *SunoVoiceUsecase) MarkBindFailed(ctx context.Context, voice *SunoVoice, err error) error {
	if !voiceBindPermanent(err) {
		return nil
	}
	// The message is shown to the client by GET /v0/voices/{id}; the usage
	// log of the rebuild keeps the cause in full for the operator.
	return uc.voices.SetVoiceError(ctx, voice.ID, sanitizeClientError(err.Error(), "the voice could not be rebuilt from its sample"))
}

// voiceClonerSupport is read by a rebuild to learn whether the cloner can
// take a voice before anything is asked of Suno or the provider.
type voiceClonerSupport interface {
	Supports(ctx context.Context, language string) (bool, error)
}

// rebuildPhraseLanguage is what a verification phrase is asked in when
// the cloner cannot speak the voice's own language. A voice's language is
// the one its owner read the enrolment phrase in, so it is theirs to
// pick; a rebuild's phrase is the gateway's to pick, and Suno issues one
// in whatever language is asked, its personas have no language, and its
// verification matches the phrase reading against the sample by voice
// alone: a voice is a voice whatever the customer spoke. A Chinese voice
// is asked in Chinese, the cloner speaking it; any other the cloner
// cannot speak is asked in English.
const rebuildPhraseLanguage = "en"

// phraseLanguageFor is the language to ask Suno's verification phrase in:
// the voice's own when the cloner speaks it, which keeps a rebuild like
// the enrolment Suno approved, else rebuildPhraseLanguage.
// ErrVoiceClonerUnsupported when it speaks neither. A cloner that cannot
// say is a gateway failure to retry, not a verdict on the voice.
func (uc *SunoVoiceUsecase) phraseLanguageFor(ctx context.Context, voice *SunoVoice) (string, error) {
	s, ok := uc.cloner.(voiceClonerSupport)
	if !ok {
		return voice.Language, nil
	}
	speaks := func(language string) (bool, error) {
		supported, err := s.Supports(ctx, language)
		if err != nil {
			if errors.Is(err, ErrVoiceClonerDisabled) {
				return true, nil
			}
			return false, wrapVoiceGatewayError(err)
		}
		return supported, nil
	}
	supported, err := speaks(voice.Language)
	if err != nil {
		return "", err
	}
	if supported {
		return voice.Language, nil
	}
	if supported, err = speaks(rebuildPhraseLanguage); err != nil {
		return "", err
	} else if supported {
		return rebuildPhraseLanguage, nil
	}
	return "", fmt.Errorf("%w: the configured voice provider clones in neither %q nor %q", ErrVoiceClonerUnsupported, voice.Language, rebuildPhraseLanguage)
}

// voiceBindPermanent reports errors another rebuild would hit unchanged.
// Object storage ErrObjectNotFound is intentionally NOT permanent: bucket/prefix
// misconfiguration or transient S3 issues must not permanently brick voices.
func voiceBindPermanent(err error) bool {
	return errors.Is(err, ErrVoiceClonerRejected) ||
		errors.Is(err, ErrVoiceSampleMissing) ||
		errors.Is(err, ErrVoiceSampleTooShort)
}

// wrapVoiceGatewayError marks a non-account error (such as the external voice
// cloning provider or local Postgres) as ScopeGateway / ActionRequeue so it
// never gets misclassified as a Suno account transport fault or cools down a
// healthy account.
func wrapVoiceGatewayError(err error) error {
	if err == nil || voiceBindPermanent(err) {
		return err
	}
	var existing *SunoFailoverError
	if errors.As(err, &existing) {
		return err
	}
	return &SunoFailoverError{
		Stage:          StageGateway,
		Scope:          ScopeGateway,
		Action:         ActionRequeue,
		Effect:         EffectNone,
		ErrType:        UsageErrUpstreamError,
		Message:        err.Error(),
		RetryableLater: true,
		Cause:          err,
	}
}

// applyAccountFailure classifies an upstream/token/proxy failure for acc and
// applies the unified health counter and cooldown/status effect.
func (uc *SunoVoiceUsecase) applyAccountFailure(ctx context.Context, acc *SunoAccount, operation string, err error) *SunoFailoverError {
	if err == nil || ctx.Err() != nil || acc == nil {
		return nil
	}
	fe := classifySunoError(err)
	if fe == nil || !fe.ShouldFailover() {
		return fe
	}
	if fe.CountsAgainstAccount() && uc.accounts != nil {
		_ = uc.accounts.RecordCallResult(ctx, acc.ID, false, uc.now())
	}
	applySunoAccountEffect(ctx, uc.accounts, uc.state, uc.now(), uc.currentTuning(ctx), acc, []string{operation}, "", fe, nil, nil, uc.triggerPlanBillingHeal)
	return fe
}

// triggerPlanBillingHeal mirrors gateway 403 billing self-heal for voice
// enrolment/rebuild failures on accounts still recorded as paid.
func (uc *SunoVoiceUsecase) triggerPlanBillingHeal(ctx context.Context, acc *SunoAccount) {
	if acc == nil || !isPaidTier(acc.Tier) {
		return
	}
	refresher, ok := uc.tokens.(SunoBillingRefresher)
	if !ok || refresher == nil {
		return
	}
	if uc.state != nil {
		acquired, err := uc.state.TryAcquireBillingHealThrottle(ctx, acc.ID, sunoPlanHealThrottleTTL)
		if err != nil || !acquired {
			return
		}
	}
	accID := acc.ID
	go func() {
		rctx, cancel := context.WithTimeout(context.Background(), sunoBillingRefreshTimeout)
		defer cancel()
		if _, err := refresher.RefreshAccountBilling(rctx, accID); err != nil {
			log.Warn("suno voice plan-mismatch async billing refresh failed", "account_id", accID, "err", err)
		}
	}()
}

// failoverDeps connects voice rebuild and source-recording failover to the
// shared executeFailover engine.
func (uc *SunoVoiceUsecase) failoverDeps() failoverDeps {
	return failoverDeps{
		accounts:      uc.accounts,
		now:           uc.now,
		currentTuning: uc.currentTuning,
		applyEffect: func(ctx context.Context, acc *SunoAccount, route SunoGatewayRoute, fe *SunoFailoverError) {
			applySunoAccountEffect(ctx, uc.accounts, uc.state, uc.now(), uc.currentTuning(ctx), acc, route.PlanBlockKeys(), "", fe, nil, nil, uc.triggerPlanBillingHeal)
		},
	}
}

// bind rebuilds voice on the first account that takes it using the shared
// failover engine (tuning.FailoverAttempts, group dispatch, unified classifier).
//
// exclude names further accounts not to use: the clip's own account when a
// voice made from a clip could not be created there.
func (uc *SunoVoiceUsecase) bind(ctx context.Context, voice *SunoVoice, p SunoVoiceBindPayload, exclude ...uuid.UUID) (*SunoVoiceInstance, []SunoUsageAttempt, error) {
	sample, vocalEnd, err := uc.loadSample(ctx, voice)
	if err != nil {
		return nil, nil, err
	}
	holders, err := uc.voices.ReadyVoiceInstances(ctx, voice.ID)
	if err != nil {
		return nil, nil, err
	}
	for _, h := range holders {
		exclude = append(exclude, h.AccountID)
	}
	candidates := uc.selectVoiceCandidates(ctx, p.GroupID, exclude, p.RequiredModel, p.Model)
	if len(candidates) == 0 {
		return nil, nil, ErrVoiceNoAccount
	}
	candidates = uc.evictedFirst(ctx, voice.ID, candidates)
	// Every account whose speaker match refuses the voice has cost a phrase
	// read by the cloning provider on each try. A full account costs nothing
	// and is passed over freely, but refusals stop the run once there have
	// been FailoverAttempts of them; the rebuild is tried again later.
	rejectLimit := uc.currentTuning(ctx).FailoverAttempts
	if rejectLimit <= 0 {
		rejectLimit = DefaultSunoTuning().FailoverAttempts
	}
	rejected := 0
	run := executeFailover(ctx, uc.failoverDeps(), candidates, SunoGatewayRoute{Operation: VoiceOperationRebind}, nil, nil, func(ctx context.Context, acc *SunoAccount) (*SunoVoiceInstance, int, *SunoFailoverError) {
		instance, berr := uc.bindOnAccount(ctx, voice, acc, sample, vocalEnd)
		if berr != nil {
			fe := classifySunoError(berr)
			if errors.Is(berr, ErrVoiceVerificationRejected) {
				if rejected++; rejected >= rejectLimit {
					stop := *fe
					stop.Action = ActionStop
					fe = &stop
				}
			}
			return nil, fe.StatusCode, fe
		}
		return instance, 0, nil
	})
	if run.Succeeded {
		return run.Value, run.Attempts, nil
	}
	if ctx.Err() != nil {
		return nil, run.Attempts, ctx.Err()
	}
	if run.LastErr != nil {
		return nil, run.Attempts, run.LastErr
	}
	return nil, run.Attempts, ErrVoiceNoAccount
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
	uc.releaseSlots(ctx, acc, client, call, personas)
	if personas.SlotsFull() {
		return nil, ErrVoiceSlotsFull
	}

	known, kerr := uc.voices.VoiceInstanceOnAccount(ctx, voice.ID, acc.ID)
	if kerr != nil {
		return nil, wrapVoiceGatewayError(kerr)
	}
	// A persona on its way to the trash is neither restored nor replaced
	// here until its eviction ends: its trash call may land after ours.
	if known != nil && known.Status == VoiceInstanceUnavailable && known.UnavailableReason == VoiceInstanceEvicting {
		if known, kerr = uc.claimStaleEviction(ctx, known); kerr != nil {
			return nil, kerr
		}
		if known != nil && known.Status == VoiceInstanceUnavailable && known.UnavailableReason == VoiceInstanceEvicting {
			return nil, ErrVoiceCopyEvicting
		}
	}
	// The gateway moved the voice's persona on this account to Suno's
	// trash to free its slot: bringing it back is one call, no clone.
	if known != nil && known.Status == VoiceInstanceUnavailable && known.UnavailableReason == VoiceInstanceEvicted {
		inst, rerr := uc.restoreEvicted(ctx, acc, client, call, known)
		if rerr != nil || inst != nil {
			return inst, rerr
		}
		known = nil
	}
	// An earlier rebuild may have created the persona on this account and
	// run out of time before recording it.
	if known != nil && known.NativePersonaID != "" && known.UnavailableReason != VoiceInstancePersonaMissing {
		persona, perr := voiceCall1(call, func(in SunoUpstreamRequest) (*SunoPersona, error) {
			return client.GetVoicePersona(ctx, in, known.NativePersonaID)
		})
		if perr == nil && persona != nil && persona.ID != "" && !persona.IsTrashed {
			pctx, pcancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer pcancel()
			inst, serr := uc.voices.PublishVoiceInstance(pctx, voice.ID, acc.ID, persona.ID, known.SourceRecordingID, uc.now())
			return inst, wrapVoiceGatewayError(serr)
		}
		if perr != nil && SunoUpstreamStatus(perr) != http.StatusNotFound {
			return nil, perr
		}
	}

	// From here the voice is enrolled again, which takes a phrase read in
	// the customer's voice. In which language is settled now, before a
	// sample is uploaded or a phrase fetched: the answer is the same
	// however often it is asked. A copy restored from the trash or a
	// persona found in place above needed no clone, so those came first.
	phraseLanguage, err := uc.phraseLanguageFor(ctx, voice)
	if err != nil {
		return nil, err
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
			return client.GetVoiceVerificationPhrase(ctx, in, phraseLanguage)
		})
		if err != nil {
			return nil, err
		}

		// The sample's own words are not on record: a source recording is
		// whatever the customer said, and a clip's is sung. A provider that
		// reads the reference by its words works them out itself.
		speech, err := uc.cloner.Speak(ctx, VoiceSpeechInput{
			Sample:   sample,
			Language: phraseLanguage,
			Text:     phrase.PhraseText,
		})
		if errors.Is(err, ErrVoiceClonerUnsupported) {
			// The provider cannot take the voice, however often it is asked;
			// the sample is not what is wrong.
			return nil, err
		}
		if err != nil {
			return nil, wrapVoiceGatewayError(err)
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
			inst, serr := uc.voices.PublishVoiceInstance(pctx, voice.ID, acc.ID, persona.ID, source.VoiceRecordingID, uc.now())
			return inst, wrapVoiceGatewayError(serr)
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

// selectVoiceCandidates returns all eligible voice-capable accounts ordered by
// the group's dispatch policy (balanced or priority_order + account weights).
//
// modelHint (Studio MV, then the /v0/ alias) keeps only accounts that serve
// that model. Without it, accounts that serve the default model come first,
// so a voice lands where every generation model is likely to work and a
// free account only takes it when those cannot.
func (uc *SunoVoiceUsecase) selectVoiceCandidates(ctx context.Context, groupID *uuid.UUID, exclude []uuid.UUID, modelHint ...string) []*SunoAccount {
	all, err := uc.accounts.List(ctx)
	if err != nil {
		return nil
	}
	grp := loadGroup(ctx, uc.groups, groupID)
	eligible := make([]*SunoAccount, 0, len(all))
	for _, acc := range all {
		if voiceExcluded(exclude, acc.ID) {
			continue
		}
		if !accountMatchesPlanAndGroup(acc, grp, true) {
			continue
		}
		if ok, _ := uc.accountUsableWithGroup(ctx, acc, groupID, grp, modelHint...); !ok {
			continue
		}
		if uc.voiceClient(acc) == nil {
			continue
		}
		eligible = append(eligible, acc)
	}
	ordered := orderAccountsByGroup(ctx, uc.groups, groupID, eligible)
	if studio, model := voiceModelHint(modelHint); studio != "" || model != "" {
		return ordered
	}
	full := make([]*SunoAccount, 0, len(ordered))
	limited := make([]*SunoAccount, 0, len(ordered))
	for _, acc := range ordered {
		if uc.accountServesModel(ctx, acc, StudioModelV6, "v6") {
			full = append(full, acc)
		} else {
			limited = append(limited, acc)
		}
	}
	return append(full, limited...)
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
		if sc := SunoUpstreamStatus(err); sc > 0 {
			attempt.HTTPStatus = &sc
		}
	}
	return attempt
}

// voiceBindOutcome names a failed account attempt for the usage log.
func voiceBindOutcome(err error) string {
	switch {
	case errors.Is(err, ErrVoiceSlotsFull), errors.Is(err, ErrVoiceCopyEvicting), errors.Is(err, ErrVoiceNoAccount), errors.Is(err, ErrVoiceDriverUnsupported):
		return UsageErrNoAccount
	case errors.Is(err, ErrVoiceClonerUnsupported):
		return UsageErrBadRequest
	case errors.Is(err, ErrVoiceVerificationRejected):
		return UsageErrContentRejected
	case voiceBindPermanent(err):
		return UsageErrBadRequest
	}
	if fe := classifySunoError(err); fe != nil {
		if fe.StatusCode == http.StatusForbidden && fe.ErrType == UsageErrBadRequest {
			return UsageErrAuthFailed
		}
		if fe.ErrType != "" {
			return fe.ErrType
		}
	}
	return UsageErrUpstreamError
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
