package data

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/sunovoicerecording"

	"entgo.io/ent/dialect/sql"
	"github.com/google/uuid"
)

// The voice stores against Postgres. Two repos stand for two replicas.
func TestSunoVoiceReposIntegration(t *testing.T) {
	d := newIntegrationData(t)
	ctx := context.Background()
	repo, other := NewSunoVoiceRepo(d), NewSunoVoiceRepo(d)
	enrolments := NewSunoVoiceEnrolmentRepo(d)
	keyID, acc1, acc2 := uuid.New(), uuid.New(), uuid.New()
	var firstVoiceID uuid.UUID

	t.Run("enrolling a voice closes its enrolment in one transaction", func(t *testing.T) {
		must(t, enrolments.CreateVoiceRecording(ctx, &biz.SunoVoiceRecording{
			ID: "rec-1", AccountID: acc1, APIKeyID: keyID, Kind: biz.VoiceRecordingSource, ProcessedClipID: "clip-1", VocalEndS: 12,
		}))
		must(t, enrolments.CreateVoicePhrase(ctx, &biz.SunoVoicePhraseRecord{ID: "phrase-1", AccountID: acc1, APIKeyID: keyID, Language: "en"}))
		must(t, enrolments.CreateVoiceVerification(ctx, &biz.SunoVoiceVerification{
			ID: "ver-1", AccountID: acc1, APIKeyID: keyID, VoiceRecordingID: "rec-1", PhraseID: "phrase-1", Status: biz.VoiceVerificationApproved,
		}))

		voice := &biz.SunoVoice{ID: uuid.New(), APIKeyID: keyID, SourceRecordingID: "rec-1", Name: "My voice", Language: "en"}
		firstVoiceID = voice.ID
		instance := &biz.SunoVoiceInstance{ID: uuid.New(), AccountID: acc1, NativePersonaID: "persona-1", SourceRecordingID: "rec-1"}
		must(t, repo.EnrolVoice(ctx, voice, instance, "ver-1"))

		stored, err := repo.GetVoice(ctx, voice.ID)
		must(t, err)
		if stored.State != biz.VoiceStateReady || stored.Language != "en" || stored.Name != "My voice" {
			t.Errorf("voice = %+v", stored)
		}
		ready, err := repo.ReadyVoiceInstances(ctx, voice.ID)
		must(t, err)
		if len(ready) != 1 || ready[0].AccountID != acc1 || ready[0].Generation != 1 || ready[0].NativePersonaID != "persona-1" {
			t.Errorf("instances = %+v; want the first one ready", ready)
		}
		if stored.LastUsedAt == nil {
			t.Errorf("voice = %+v; want it used as it is enrolled", stored)
		}
		rec, err := enrolments.GetVoiceRecording(ctx, "rec-1")
		must(t, err)
		if rec.VoiceID == nil || *rec.VoiceID != voice.ID {
			t.Errorf("the recording does not belong to the voice: %+v", rec)
		}
		verification, err := enrolments.GetVoiceVerification(ctx, "ver-1")
		must(t, err)
		if verification.VoiceID == nil || *verification.VoiceID != voice.ID {
			t.Errorf("the verification does not belong to the voice: %+v", verification)
		}
		if _, err := enrolments.GetVoicePhrase(ctx, "phrase-1"); !errors.Is(err, biz.ErrVoicePhraseNotFound) {
			t.Errorf("the phrase is still there: %v", err)
		}
	})

	t.Run("a failed enrolment leaves nothing behind", func(t *testing.T) {
		must(t, enrolments.CreateVoiceRecording(ctx, &biz.SunoVoiceRecording{
			ID: "rec-2", AccountID: acc1, APIKeyID: keyID, Kind: biz.VoiceRecordingSource, ProcessedClipID: "clip-2", VocalEndS: 12,
		}))
		must(t, enrolments.CreateVoicePhrase(ctx, &biz.SunoVoicePhraseRecord{ID: "phrase-2", AccountID: acc1, APIKeyID: keyID, Language: "en"}))
		must(t, enrolments.CreateVoiceVerification(ctx, &biz.SunoVoiceVerification{
			ID: "ver-2", AccountID: acc1, APIKeyID: keyID, VoiceRecordingID: "rec-2", PhraseID: "phrase-2",
		}))
		takenAll, err := repo.ReadyVoiceInstances(ctx, firstVoiceID)
		must(t, err)
		taken := takenAll[0]

		// The voice is stored and then its instance is not: the instance's
		// ID is the first voice's.
		voice := &biz.SunoVoice{ID: uuid.New(), APIKeyID: keyID, SourceRecordingID: "rec-2", Name: "Second", Language: "en"}
		instance := &biz.SunoVoiceInstance{ID: taken.ID, AccountID: acc2, NativePersonaID: "persona-2", SourceRecordingID: "rec-2"}
		if err := repo.EnrolVoice(ctx, voice, instance, "ver-2"); err == nil {
			t.Fatal("the enrolment succeeded with a taken instance ID")
		}
		if _, err := repo.GetVoice(ctx, voice.ID); !errors.Is(err, biz.ErrSunoVoiceNotFound) {
			t.Errorf("the voice was stored: %v", err)
		}
		if rec, err := enrolments.GetVoiceRecording(ctx, "rec-2"); err != nil || rec.VoiceID != nil {
			t.Errorf("the recording was attached: %+v, %v", rec, err)
		}
		if _, err := enrolments.GetVoicePhrase(ctx, "phrase-2"); err != nil {
			t.Errorf("the phrase was consumed: %v", err)
		}
	})

	t.Run("a recording pruned before the enrolment ends it", func(t *testing.T) {
		voice := &biz.SunoVoice{ID: uuid.New(), APIKeyID: keyID, SourceRecordingID: "rec-pruned", Name: "Gone", Language: "en"}
		instance := &biz.SunoVoiceInstance{ID: uuid.New(), AccountID: acc1, NativePersonaID: "persona-x", SourceRecordingID: "rec-pruned"}
		if err := repo.EnrolVoice(ctx, voice, instance, ""); !errors.Is(err, biz.ErrVoiceRecordingNotFound) {
			t.Fatalf("EnrolVoice without its recording = %v; want ErrVoiceRecordingNotFound", err)
		}
		if _, err := repo.GetVoice(ctx, voice.ID); !errors.Is(err, biz.ErrSunoVoiceNotFound) {
			t.Errorf("a voice with no sample was stored: %v", err)
		}
	})

	t.Run("a voice keeps one ready instance per account", func(t *testing.T) {
		now := time.Now().UTC()
		voiceID := uuid.New()
		must(t, enrolments.CreateVoiceRecording(ctx, &biz.SunoVoiceRecording{
			ID: "rec-3", AccountID: acc1, APIKeyID: keyID, Kind: biz.VoiceRecordingSource, ProcessedClipID: "clip-3", VocalEndS: 12,
		}))
		must(t, repo.EnrolVoice(ctx,
			&biz.SunoVoice{ID: voiceID, APIKeyID: keyID, SourceRecordingID: "rec-3", Name: "Third", Language: "en"},
			&biz.SunoVoiceInstance{ID: uuid.New(), AccountID: acc1, NativePersonaID: "persona-3", SourceRecordingID: "rec-3"}, ""))

		// Copied to the other account, by the other replica: both stay ready.
		second, err := other.PublishVoiceInstance(ctx, voiceID, acc2, "persona-4", "rec-4", now)
		must(t, err)
		if second.Status != biz.VoiceInstanceReady || second.Generation != 2 {
			t.Errorf("published = %+v; want it ready, generation 2", second)
		}
		first, err := repo.VoiceInstanceOnAccount(ctx, voiceID, acc1)
		must(t, err)
		if first.Status != biz.VoiceInstanceReady {
			t.Errorf("the first instance = %+v; want it kept", first)
		}
		ready, err := other.ReadyVoiceInstances(ctx, voiceID)
		must(t, err)
		if len(ready) != 2 {
			t.Fatalf("ready instances = %+v; want one on each account", ready)
		}

		// A new persona on the same account takes the place of the old one.
		replaced, err := repo.PublishVoiceInstance(ctx, voiceID, acc2, "persona-4b", "rec-4b", now)
		must(t, err)
		if replaced.Generation != 3 {
			t.Errorf("replaced = %+v; want generation 3", replaced)
		}
		all, err := repo.VoiceInstances(ctx, voiceID)
		must(t, err)
		superseded := 0
		for _, inst := range all {
			if inst.NativePersonaID == "persona-4" && inst.UnavailableReason == biz.VoiceInstanceSuperseded {
				superseded++
			}
		}
		if superseded != 1 || len(all) != 3 {
			t.Errorf("instances = %+v; want persona-4 superseded", all)
		}

		// The same persona published again on its account is the same row.
		again, err := repo.PublishVoiceInstance(ctx, voiceID, acc1, "persona-3", "rec-5", now)
		must(t, err)
		if again.ID != first.ID || again.Generation != 4 || again.SourceRecordingID != "rec-5" {
			t.Errorf("published again = %+v; want the first instance, generation 4", again)
		}
		// The database itself refuses a second ready instance on an account.
		_, err = d.db.SunoVoiceInstance.Create().
			SetID(uuid.New()).SetVoiceID(voiceID).SetAccountID(acc1).SetNativePersonaID("persona-x").
			SetSourceRecordingID("rec-x").SetStatus(biz.VoiceInstanceReady).Save(ctx)
		if err == nil {
			t.Error("the database took a second ready instance on one account")
		}
		// A persona on record for another voice is not taken over.
		otherVoice := uuid.New()
		must(t, enrolments.CreateVoiceRecording(ctx, &biz.SunoVoiceRecording{
			ID: "rec-6", AccountID: acc2, APIKeyID: keyID, Kind: biz.VoiceRecordingSource, ProcessedClipID: "clip-6", VocalEndS: 12,
		}))
		must(t, repo.EnrolVoice(ctx,
			&biz.SunoVoice{ID: otherVoice, APIKeyID: keyID, SourceRecordingID: "rec-6", Name: "Fourth", Language: "en"},
			&biz.SunoVoiceInstance{ID: uuid.New(), AccountID: acc2, NativePersonaID: "persona-6", SourceRecordingID: "rec-6"}, ""))
		if _, err := repo.PublishVoiceInstance(ctx, otherVoice, acc1, "persona-3", "rec-6", now); err == nil {
			t.Error("a voice was published with another voice's persona")
		}
		onAcc1, err := repo.ReadyVoiceInstancesOnAccount(ctx, acc1)
		must(t, err)
		found := false
		for _, inst := range onAcc1 {
			found = found || (inst.VoiceID == voiceID && inst.NativePersonaID == "persona-3")
			if inst.VoiceID == otherVoice {
				t.Errorf("the failed publish left %+v on the first account", inst)
			}
		}
		if !found {
			t.Errorf("instances on the first account = %+v; want persona-3", onAcc1)
		}
	})

	t.Run("an evicting instance becomes evicted, then is restored, or forgotten", func(t *testing.T) {
		now := time.Now().UTC()
		voiceID := uuid.New()
		must(t, enrolments.CreateVoiceRecording(ctx, &biz.SunoVoiceRecording{
			ID: "rec-ev", AccountID: acc1, APIKeyID: keyID, Kind: biz.VoiceRecordingSource, ProcessedClipID: "clip-ev", VocalEndS: 12,
		}))
		instID := uuid.New()
		must(t, repo.EnrolVoice(ctx,
			&biz.SunoVoice{ID: voiceID, APIKeyID: keyID, SourceRecordingID: "rec-ev", Name: "Evicted", Language: "en"},
			&biz.SunoVoiceInstance{ID: instID, AccountID: acc1, NativePersonaID: "persona-ev", SourceRecordingID: "rec-ev"}, ""))

		taken, err := repo.MarkVoiceInstanceUnavailable(ctx, instID, biz.VoiceInstanceEvicting, now)
		must(t, err)
		again, err := other.MarkVoiceInstanceUnavailable(ctx, instID, biz.VoiceInstanceEvicting, now)
		must(t, err)
		if !taken || again {
			t.Fatalf("marked = %v then %v; want only the first replica to take it", taken, again)
		}
		// While it is evicting, nothing restores it as evicted.
		if restored, err := other.RestoreVoiceInstance(ctx, instID, biz.VoiceInstanceEvicted, now); err != nil || restored != nil {
			t.Fatalf("restored while evicting = %+v, %v; want nothing", restored, err)
		}
		ok, err := repo.RetagVoiceInstance(ctx, instID, biz.VoiceInstanceEvicting, biz.VoiceInstanceEvicted, now)
		must(t, err)
		if !ok {
			t.Fatal("the eviction was not recorded")
		}
		if ok, err := other.RetagVoiceInstance(ctx, instID, biz.VoiceInstanceEvicting, biz.VoiceInstanceEvicted, now); err != nil || ok {
			t.Fatalf("retagged twice = %v, %v; want only once", ok, err)
		}
		restored, err := repo.RestoreVoiceInstance(ctx, instID, biz.VoiceInstanceEvicted, now)
		must(t, err)
		if restored == nil || restored.Status != biz.VoiceInstanceReady || restored.UnavailableReason != "" {
			t.Fatalf("restored = %+v; want it ready", restored)
		}
		if twice, err := other.RestoreVoiceInstance(ctx, instID, biz.VoiceInstanceEvicted, now); err != nil || twice != nil {
			t.Fatalf("restored twice = %+v, %v; want nothing the second time", twice, err)
		}

		_, err = repo.MarkVoiceInstanceUnavailable(ctx, instID, biz.VoiceInstanceEvicted, now)
		must(t, err)
		// Another persona of the voice was published on the account meanwhile:
		// the evicted one is not brought back next to it.
		_, err = repo.PublishVoiceInstance(ctx, voiceID, acc1, "persona-ev2", "rec-ev", now)
		must(t, err)
		if restored, err := repo.RestoreVoiceInstance(ctx, instID, biz.VoiceInstanceEvicted, now); err != nil || restored != nil {
			t.Fatalf("restored = %+v, %v; want nothing while the account has a ready one", restored, err)
		}
		ok, err = repo.RetagVoiceInstance(ctx, instID, biz.VoiceInstanceEvicted, biz.VoiceInstancePersonaMissing, now)
		must(t, err)
		inst, err := d.db.SunoVoiceInstance.Get(ctx, instID)
		must(t, err)
		if !ok || inst.UnavailableReason != biz.VoiceInstancePersonaMissing {
			t.Errorf("forgotten = %v, %+v; want persona_missing", ok, inst)
		}
	})

	t.Run("only an eviction left long enough is claimed", func(t *testing.T) {
		now := time.Now().UTC()
		voiceID, instID := uuid.New(), uuid.New()
		must(t, enrolments.CreateVoiceRecording(ctx, &biz.SunoVoiceRecording{
			ID: "rec-stale", AccountID: acc1, APIKeyID: keyID, Kind: biz.VoiceRecordingSource, ProcessedClipID: "clip-stale", VocalEndS: 12,
		}))
		must(t, repo.EnrolVoice(ctx,
			&biz.SunoVoice{ID: voiceID, APIKeyID: keyID, SourceRecordingID: "rec-stale", Name: "Stale", Language: "en"},
			&biz.SunoVoiceInstance{ID: instID, AccountID: acc1, NativePersonaID: "persona-stale", SourceRecordingID: "rec-stale"}, ""))
		marked := now.Add(-10 * time.Minute)
		_, err := repo.MarkVoiceInstanceUnavailable(ctx, instID, biz.VoiceInstanceEvicting, marked)
		must(t, err)

		if ok, err := repo.ClaimStaleEviction(ctx, instID, marked.Add(-time.Minute), now); err != nil || ok {
			t.Fatalf("claimed = %v, %v; want an eviction younger than the cutoff left alone", ok, err)
		}
		ok, err := repo.ClaimStaleEviction(ctx, instID, now.Add(-5*time.Minute), now)
		must(t, err)
		if again, err := other.ClaimStaleEviction(ctx, instID, now.Add(-5*time.Minute), now); err != nil || !ok || again {
			t.Fatalf("claimed = %v then %v, %v; want it claimed once", ok, again, err)
		}
		inst, err := d.db.SunoVoiceInstance.Get(ctx, instID)
		must(t, err)
		if inst.UnavailableReason != biz.VoiceInstanceEvicted {
			t.Fatalf("instance = %+v; want it evicted", inst)
		}
	})

	t.Run("restores and publishes of one voice do not deadlock", func(t *testing.T) {
		now := time.Now().UTC()
		voiceID := uuid.New()
		must(t, enrolments.CreateVoiceRecording(ctx, &biz.SunoVoiceRecording{
			ID: "rec-race", AccountID: acc1, APIKeyID: keyID, Kind: biz.VoiceRecordingSource, ProcessedClipID: "clip-race", VocalEndS: 12,
		}))
		instID := uuid.New()
		must(t, repo.EnrolVoice(ctx,
			&biz.SunoVoice{ID: voiceID, APIKeyID: keyID, SourceRecordingID: "rec-race", Name: "Race", Language: "en"},
			&biz.SunoVoiceInstance{ID: instID, AccountID: acc1, NativePersonaID: "persona-race", SourceRecordingID: "rec-race"}, ""))
		for i := 0; i < 20; i++ {
			// Put the one persona out of service, then bring it back from two
			// replicas at once: one restores it, the other publishes it.
			_, err := d.db.SunoVoiceInstance.UpdateOneID(instID).
				SetStatus(biz.VoiceInstanceUnavailable).SetUnavailableReason(biz.VoiceInstanceEvicted).Save(ctx)
			must(t, err)
			var wg sync.WaitGroup
			errs := make([]error, 2)
			wg.Add(2)
			go func() {
				defer wg.Done()
				_, errs[0] = repo.RestoreVoiceInstance(ctx, instID, biz.VoiceInstanceEvicted, now)
			}()
			go func() {
				defer wg.Done()
				_, errs[1] = other.PublishVoiceInstance(ctx, voiceID, acc1, "persona-race", "rec-race", now)
			}()
			wg.Wait()
			for _, err := range errs {
				if err != nil {
					t.Fatalf("round %d: %v", i, err)
				}
			}
			ready, err := repo.ReadyVoiceInstances(ctx, voiceID)
			must(t, err)
			if len(ready) != 1 || ready[0].ID != instID {
				t.Fatalf("round %d: ready = %+v; want the one persona back", i, ready)
			}
		}
	})

	t.Run("idle voices are evicted least recently used first", func(t *testing.T) {
		now := time.Now().UTC().Truncate(time.Microsecond)
		acc := uuid.New()
		mk := func(name string, used time.Time) uuid.UUID {
			id := uuid.New()
			must(t, enrolments.CreateVoiceRecording(ctx, &biz.SunoVoiceRecording{
				ID: "rec-lru-" + name, AccountID: acc, APIKeyID: keyID, Kind: biz.VoiceRecordingSource, ProcessedClipID: "clip-lru-" + name, VocalEndS: 12,
			}))
			must(t, repo.EnrolVoice(ctx,
				&biz.SunoVoice{ID: id, APIKeyID: keyID, SourceRecordingID: "rec-lru-" + name, Name: name, Language: "en"},
				&biz.SunoVoiceInstance{ID: uuid.New(), AccountID: acc, NativePersonaID: "persona-lru-" + name, SourceRecordingID: "rec-lru-" + name}, ""))
			_, err := d.db.SunoVoice.UpdateOneID(id).SetLastUsedAt(used).Save(ctx)
			must(t, err)
			return id
		}
		oldest := mk("oldest", now.Add(-60*24*time.Hour))
		older := mk("older", now.Add(-10*24*time.Hour))
		active := mk("active", now.Add(-time.Hour))
		// A voice with NULL last_used_at created recently must NOT be treated as idle.
		freshNull := mk("fresh-null", now)
		_, err := d.db.SunoVoice.UpdateOneID(freshNull).ClearLastUsedAt().Save(ctx)
		must(t, err)

		got, err := repo.EvictionCandidatesOnAccount(ctx, acc, now.Add(-7*24*time.Hour), 10)
		must(t, err)
		if len(got) != 2 || got[0].VoiceID != oldest || got[1].VoiceID != older {
			t.Fatalf("eviction candidates = %+v; want the two idle voices, oldest first (excluding fresh NULL)", got)
		}
		dormant, err := repo.DormantVoiceInstances(ctx, now.Add(-30*24*time.Hour), now, 10)
		must(t, err)
		for _, inst := range dormant {
			if inst.VoiceID == older || inst.VoiceID == active {
				t.Errorf("dormant = %+v; only voices unused for 30 days are dormant", dormant)
			}
		}

		// A use is written at most once an interval.
		must(t, repo.TouchVoiceUsed(ctx, active, now, time.Hour))
		v, err := repo.GetVoice(ctx, active)
		must(t, err)
		if !v.LastUsedAt.Equal(now.Add(-time.Hour)) && !v.LastUsedAt.Equal(now) {
			t.Fatalf("last used = %v", v.LastUsedAt)
		}
		must(t, repo.TouchVoiceUsed(ctx, older, now, time.Hour))
		v, err = repo.GetVoice(ctx, older)
		must(t, err)
		if v.LastUsedAt == nil || !v.LastUsedAt.Equal(now) {
			t.Fatalf("last used = %v; want it touched", v.LastUsedAt)
		}
		must(t, repo.TouchVoiceUsed(ctx, older, now.Add(time.Minute), time.Hour))
		v, err = repo.GetVoice(ctx, older)
		must(t, err)
		if !v.LastUsedAt.Equal(now) {
			t.Fatalf("last used = %v; want it left within the interval", v.LastUsedAt)
		}
	})

	t.Run("dormant copies on unusable accounts never fill the sweep batch", func(t *testing.T) {
		now := time.Now().UTC().Truncate(time.Microsecond)
		accounts := NewSunoAccountRepo(d)
		mkAccount := func(name, status string, cooldown *time.Time) uuid.UUID {
			a, err := accounts.Create(ctx, &biz.SunoAccount{
				Name: name, AuthType: biz.SunoAuthTypeOAuth, Status: status,
				Tier: biz.SunoTierPremier, CredentialsEncrypted: "sealed", Weight: 1,
			})
			must(t, err)
			if cooldown != nil {
				_, err = d.db.SunoAccount.UpdateOneID(a.ID).SetCooldownUntil(*cooldown).SetCooldownReason("rate_limited").Save(ctx)
				must(t, err)
			}
			return a.ID
		}
		disabled := mkAccount("dormant-disabled", biz.SunoAccountStatusDisabled, nil)
		cooling := mkAccount("dormant-cooling", biz.SunoAccountStatusActive, new(now.Add(time.Hour)))
		usable := mkAccount("dormant-usable", biz.SunoAccountStatusActive, new(now.Add(-time.Hour)))
		mk := func(name string, acc uuid.UUID, used time.Time) uuid.UUID {
			id := uuid.New()
			must(t, enrolments.CreateVoiceRecording(ctx, &biz.SunoVoiceRecording{
				ID: "rec-dormant-" + name, AccountID: acc, APIKeyID: keyID, Kind: biz.VoiceRecordingSource, ProcessedClipID: "clip-dormant-" + name, VocalEndS: 12,
			}))
			must(t, repo.EnrolVoice(ctx,
				&biz.SunoVoice{ID: id, APIKeyID: keyID, SourceRecordingID: "rec-dormant-" + name, Name: name, Language: "en"},
				&biz.SunoVoiceInstance{ID: uuid.New(), AccountID: acc, NativePersonaID: "persona-dormant-" + name, SourceRecordingID: "rec-dormant-" + name}, ""))
			_, err := d.db.SunoVoice.UpdateOneID(id).SetLastUsedAt(used).Save(ctx)
			must(t, err)
			return id
		}
		// More stuck copies than a batch holds, all older than the usable one.
		ancient := now.Add(-20 * 365 * 24 * time.Hour)
		for i := range 25 {
			mk(fmt.Sprintf("disabled-%d", i), disabled, ancient.Add(time.Duration(i)*time.Minute))
		}
		mk("cooling", cooling, ancient.Add(time.Hour))
		want := mk("usable", usable, ancient.Add(2*time.Hour))

		got, err := repo.DormantVoiceInstances(ctx, now.Add(-30*24*time.Hour), now, 20)
		must(t, err)
		found := false
		for _, inst := range got {
			if inst.AccountID != usable {
				t.Fatalf("dormant = %+v; want only copies on usable accounts", got)
			}
			if inst.VoiceID == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("dormant = %+v; want the usable account's copy", got)
		}
	})

	t.Run("a failed rebuild holds the lease on as its back-off", func(t *testing.T) {
		voiceID := firstVoiceID
		now := time.Now().UTC().Truncate(time.Microsecond)
		held := now.Add(time.Minute)
		ok, err := repo.AcquireBindLease(ctx, voiceID, now, held)
		must(t, err)
		if !ok {
			t.Fatal("the lease was not taken")
		}
		// Only the holder can turn its lease into a back-off.
		ok, err = other.DeferBindLease(ctx, voiceID, now.Add(2*time.Minute), now.Add(time.Hour))
		must(t, err)
		if ok {
			t.Fatal("a replica deferred a lease it does not hold")
		}
		retryAt := now.Add(30 * time.Second)
		ok, err = repo.DeferBindLease(ctx, voiceID, held, retryAt)
		must(t, err)
		if !ok {
			t.Fatal("the holder could not defer its lease")
		}
		stored, err := repo.GetVoice(ctx, voiceID)
		must(t, err)
		if stored.BindLeaseUntil == nil || !stored.BindLeaseUntil.Equal(retryAt) || stored.BindFailureCount != 1 {
			t.Fatalf("voice = lease %v, failures %d; want the back-off and one failure", stored.BindLeaseUntil, stored.BindFailureCount)
		}
		// No replica starts a rebuild before the back-off runs out.
		ok, err = other.AcquireBindLease(ctx, voiceID, now.Add(10*time.Second), now.Add(2*time.Minute))
		must(t, err)
		if ok {
			t.Fatal("a rebuild started during the back-off")
		}
		ok, err = other.AcquireBindLease(ctx, voiceID, retryAt.Add(time.Second), retryAt.Add(time.Minute))
		must(t, err)
		if !ok {
			t.Fatal("the lease was not retaken after the back-off")
		}
		must(t, other.ReleaseBindLease(ctx, voiceID, retryAt.Add(time.Minute)))
		must(t, other.ResetBindFailures(ctx, voiceID))
		stored, err = repo.GetVoice(ctx, voiceID)
		must(t, err)
		if stored.BindLeaseUntil != nil || stored.BindFailureCount != 0 {
			t.Fatalf("voice = lease %v, failures %d; want both cleared", stored.BindLeaseUntil, stored.BindFailureCount)
		}
	})

	t.Run("a rebuild that could not start holds the lease on without counting a failure", func(t *testing.T) {
		now := time.Now().UTC().Truncate(time.Microsecond)
		held, until := now.Add(time.Minute), now.Add(5*time.Minute)
		ok, err := repo.AcquireBindLease(ctx, firstVoiceID, now, held)
		must(t, err)
		if !ok {
			t.Fatal("the lease was not taken")
		}
		// Only the holder can hold its own lease on.
		ok, err = other.HoldBindLease(ctx, firstVoiceID, now.Add(2*time.Minute), until)
		must(t, err)
		if ok {
			t.Fatal("a replica held on a lease it does not hold")
		}
		ok, err = repo.HoldBindLease(ctx, firstVoiceID, held, until)
		must(t, err)
		if !ok {
			t.Fatal("the holder could not hold its lease on")
		}
		stored, err := repo.GetVoice(ctx, firstVoiceID)
		must(t, err)
		if stored.BindLeaseUntil == nil || !stored.BindLeaseUntil.Equal(until) || stored.BindFailureCount != 0 {
			t.Fatalf("voice = lease %v, failures %d; want the lease held on and no failure counted", stored.BindLeaseUntil, stored.BindFailureCount)
		}
		ok, err = other.AcquireBindLease(ctx, firstVoiceID, now.Add(time.Second), until)
		must(t, err)
		if ok {
			t.Fatal("a rebuild started while the lease was held on")
		}
		must(t, repo.ReleaseBindLease(ctx, firstVoiceID, until))
	})

	t.Run("the rebuild lease is held by one replica at a time", func(t *testing.T) {
		voiceID := firstVoiceID
		// Postgres keeps a timestamp to the microsecond, and Linux gives
		// time.Now() more; the lease is compared with what was stored.
		now := time.Now().UTC().Truncate(time.Microsecond)

		ok, err := repo.AcquireBindLease(ctx, voiceID, now, now.Add(time.Minute))
		must(t, err)
		if !ok {
			t.Fatal("the first replica did not get the lease")
		}
		ok, err = other.AcquireBindLease(ctx, voiceID, now.Add(time.Second), now.Add(2*time.Minute))
		must(t, err)
		if ok {
			t.Fatal("the second replica got a lease that is held")
		}
		// Once it has run out it is free again.
		ok, err = other.AcquireBindLease(ctx, voiceID, now.Add(2*time.Minute), now.Add(3*time.Minute))
		must(t, err)
		if !ok {
			t.Fatal("the lease was not retaken after it ran out")
		}
		// Only the holder's release frees it.
		must(t, repo.ReleaseBindLease(ctx, voiceID, now.Add(time.Minute)))
		stored, err := repo.GetVoice(ctx, voiceID)
		must(t, err)
		if stored.BindLeaseUntil == nil || !stored.BindLeaseUntil.Equal(now.Add(3*time.Minute)) {
			t.Errorf("lease = %v; want the holder's", stored.BindLeaseUntil)
		}
		must(t, other.ReleaseBindLease(ctx, voiceID, now.Add(3*time.Minute)))
		stored, err = repo.GetVoice(ctx, voiceID)
		must(t, err)
		if stored.BindLeaseUntil != nil {
			t.Errorf("lease = %v; want none", stored.BindLeaseUntil)
		}

		// Whatever the timing, one of many replicas gets it.
		var got atomic.Int32
		var wg sync.WaitGroup
		for i := range 12 {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				r := NewSunoVoiceRepo(d)
				at := now.Add(time.Duration(i) * time.Millisecond)
				if ok, err := r.AcquireBindLease(ctx, voiceID, at, at.Add(time.Minute)); err != nil {
					t.Errorf("replica %d: %v", i, err)
				} else if ok {
					got.Add(1)
				}
			}(i)
		}
		wg.Wait()
		if got.Load() != 1 {
			t.Errorf("%d replicas hold the lease, want 1", got.Load())
		}
	})

	t.Run("a voice that cannot be rebuilt is an error, and frees its lease", func(t *testing.T) {
		voice, err := repo.GetVoice(ctx, firstVoiceID)
		must(t, err)
		now := time.Now().UTC()
		ok, err := repo.AcquireBindLease(ctx, voice.ID, now.Add(time.Hour), now.Add(2*time.Hour))
		must(t, err)
		if !ok {
			t.Fatal("the lease was not taken")
		}
		must(t, other.SetVoiceError(ctx, voice.ID, "voiceprint check not passed"))
		stored, err := repo.GetVoice(ctx, voice.ID)
		must(t, err)
		if stored.State != biz.VoiceStateError || stored.ErrorMessage != "voiceprint check not passed" || stored.BindLeaseUntil != nil {
			t.Errorf("voice = %+v; want it in error with no lease", stored)
		}
	})

	t.Run("enrolling a generated_clip voice persists clip metadata and sample key", func(t *testing.T) {
		clipVoiceID := uuid.New()
		sampleKey := biz.VoiceClipSampleKey(clipVoiceID, uuid.New())
		voice := &biz.SunoVoice{
			ID:              clipVoiceID,
			APIKeyID:        keyID,
			Source:          biz.VoiceSourceGeneratedClip,
			RootClipID:      "clip-root-99",
			SampleObjectKey: sampleKey,
			SampleDurationS: 14.5,
			ImageURL:        "https://cdn2.suno.ai/image_clip-root-99.jpeg",
			Name:            "Clip Voice",
			Description:     "Extracted dry vocal",
			Language:        "en",
			State:           biz.VoiceStateReady,
		}
		inst := &biz.SunoVoiceInstance{
			ID:              uuid.New(),
			VoiceID:         clipVoiceID,
			AccountID:       acc1,
			NativePersonaID: "native-clip-vox-99",
			Status:          biz.VoiceInstanceReady,
			Generation:      1,
		}
		must(t, repo.EnrolClipVoice(ctx, voice, inst))

		got, err := repo.GetVoice(ctx, clipVoiceID)
		must(t, err)
		if got.Source != biz.VoiceSourceGeneratedClip ||
			got.RootClipID != "clip-root-99" ||
			got.SampleObjectKey != sampleKey ||
			got.SampleDurationS != 14.5 ||
			got.ImageURL != "https://cdn2.suno.ai/image_clip-root-99.jpeg" {
			t.Fatalf("GetVoice clip voice = %+v", got)
		}
		ready, err := repo.ReadyVoiceInstances(ctx, clipVoiceID)
		must(t, err)
		if len(ready) != 1 || ready[0].AccountID != acc1 || ready[0].NativePersonaID != "native-clip-vox-99" {
			t.Fatalf("ReadyVoiceInstances = %+v", ready)
		}
	})

	t.Run("a phrase issued again replaces the one on record", func(t *testing.T) {
		must(t, enrolments.CreateVoicePhrase(ctx, &biz.SunoVoicePhraseRecord{ID: "phrase-9", AccountID: acc1, APIKeyID: keyID, Language: "en"}))
		got, err := enrolments.GetVoicePhrase(ctx, "phrase-9")
		must(t, err)
		if got == nil || got.ID != "phrase-9" || got.AccountID != acc1 {
			t.Fatalf("phrase = %+v", got)
		}
		issued := got.CreatedAt
		time.Sleep(2 * time.Millisecond)
		must(t, enrolments.CreateVoicePhrase(ctx, &biz.SunoVoicePhraseRecord{ID: "phrase-9", AccountID: acc2, APIKeyID: keyID, Language: "ja", PhraseText: "読み上げて"}))
		got, err = enrolments.GetVoicePhrase(ctx, "phrase-9")
		must(t, err)
		if got == nil || got.AccountID != acc2 || got.Language != "ja" || got.PhraseText != "読み上げて" {
			t.Errorf("phrase = %+v; want the one issued again, by the other account", got)
		}
		if !got.CreatedAt.After(issued) {
			t.Errorf("the phrase issued again kept the old issue time %v", issued)
		}
	})

	t.Run("only recordings that never became a voice are orphans", func(t *testing.T) {
		must(t, enrolments.CreateVoiceRecording(ctx, &biz.SunoVoiceRecording{
			ID: "rec-old", AccountID: acc1, APIKeyID: keyID, Kind: biz.VoiceRecordingSource, SampleObjectKey: "voices/recordings/rec-old/sample.wav",
		}))
		must(t, enrolments.CreateVoiceRecording(ctx, &biz.SunoVoiceRecording{
			ID: "rec-older", AccountID: acc1, APIKeyID: keyID, Kind: biz.VoiceRecordingSource, SampleObjectKey: "voices/recordings/rec-older/sample.wav",
		}))
		// A verification is never an orphan, whatever became of it.
		must(t, enrolments.CreateVoiceRecording(ctx, &biz.SunoVoiceRecording{ID: "ver-rec", AccountID: acc1, APIKeyID: keyID, Kind: biz.VoiceRecordingVerification}))
		backdate(t, d, time.Now().UTC().Add(-2*time.Hour), "rec-old", "rec-older", "ver-rec")

		// "rec-2" is open too, but was uploaded just now.
		before := time.Now().UTC().Add(-time.Hour)
		orphans, err := enrolments.OrphanVoiceRecordings(ctx, before, 10)
		must(t, err)
		ids := make([]string, len(orphans))
		for i, o := range orphans {
			ids[i] = o.ID
		}
		if strings.Join(ids, ",") != "rec-old,rec-older" {
			t.Fatalf("orphans = %v; want the two abandoned source recordings, oldest first", ids)
		}
		if limited, err := enrolments.OrphanVoiceRecordings(ctx, before, 1); err != nil || len(limited) != 1 {
			t.Errorf("orphans with a limit of 1 = %+v, %v", limited, err)
		}
		deleted, err := enrolments.DeleteVoiceRecording(ctx, "rec-old")
		must(t, err)
		if !deleted {
			t.Fatal("DeleteVoiceRecording(rec-old) = false, want true")
		}
		if _, err := enrolments.GetVoiceRecording(ctx, "rec-old"); !errors.Is(err, biz.ErrVoiceRecordingNotFound) {
			t.Errorf("the recording is still there: %v", err)
		}
		// A recording already attached to a voice must NOT be deleted.
		deletedAttached, err := enrolments.DeleteVoiceRecording(ctx, "rec-1")
		must(t, err)
		if deletedAttached {
			t.Fatal("DeleteVoiceRecording deleted a recording already attached to a voice")
		}
	})
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// backdate makes recordings look as if they were uploaded at at. The
// column is immutable to ent, so it is written the direct way.
func backdate(t *testing.T, d *Data, at time.Time, ids ...string) {
	t.Helper()
	_, err := d.db.SunoVoiceRecording.Update().
		Where(sunovoicerecording.IDIn(ids...)).
		Modify(func(u *sql.UpdateBuilder) { u.Set(sunovoicerecording.FieldCreatedAt, at) }).
		Save(context.Background())
	must(t, err)
}
