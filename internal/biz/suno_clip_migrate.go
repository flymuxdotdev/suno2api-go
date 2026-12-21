package biz

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/go-kratos/kratos/v3/log"
	"github.com/google/uuid"
)

const (
	sunoMigrateCoverAudioInfluence = 0.95
	sunoMigrateCoverPollInterval   = 2 * time.Second
	sunoMigrateCoverPollTimeout    = 90 * time.Second
	sunoMigrateLockTTL             = 2 * time.Minute
	sunoMigrateLockWaitPoll        = 150 * time.Millisecond
	sunoMigrateLockMaxWait         = 30 * time.Second
)

type clipMigrateLockEntry struct {
	ch      chan struct{}
	waiters int
}

// SunoClipMigrationTarget describes the paid-account clip selected to execute
// an owner-only operation (either reused from shadow_clip_id cache or freshly
// migrated via Upload / Cover).
type SunoClipMigrationTarget struct {
	Account   *SunoAccount
	ClipID    string
	FromCache bool
	Method    string // "cache", "upload", "cover"
}

// SunoClipMigrator migrates an existing clip to an eligible paid account
// (checking shadow_clip_id cache, then Upload, then high-fidelity Cover) and
// runs exec against the migrated clip.
type SunoClipMigrator interface {
	HasPaidMigrationCandidate(ctx context.Context, groupID *uuid.UUID, route SunoGatewayRoute, excludeAccountID uuid.UUID) bool
	RunWithClipMigration(
		ctx context.Context,
		sourceClipID string,
		apiKeyID uuid.UUID,
		groupID *uuid.UUID,
		route SunoGatewayRoute,
		excludeAccountID uuid.UUID,
		exec func(ctx context.Context, acc *SunoAccount, clipID string) (ok bool, rejectClip bool, fe *SunoFailoverError, err error),
	) (target *SunoClipMigrationTarget, lastFE *SunoFailoverError, lastErr error)
}

// isMigratableClipRoute reports whether a route is an owner-bound paid clip
// operation eligible for transparent cross-account migration when its original
// owner is deleted, disabled, free, or hits 403 planLacksFeature.
func isMigratableClipRoute(route SunoGatewayRoute) bool {
	if route.AffinityType != SunoResourceClip || strings.TrimSpace(route.AffinityID) == "" {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(route.Operation)) {
	case "stems", "midi":
		return true
	default:
		return false
	}
}

// HasPaidMigrationCandidate reports whether there is either a valid cached
// shadow clip or at least one eligible paid account in the pool that can
// accept a migrated clip for route.
func (uc *SunoGatewayUsecase) HasPaidMigrationCandidate(
	ctx context.Context,
	groupID *uuid.UUID,
	route SunoGatewayRoute,
	excludeAccountID uuid.UUID,
) bool {
	if uc == nil {
		return false
	}
	var exclude []uuid.UUID
	if excludeAccountID != uuid.Nil {
		exclude = []uuid.UUID{excludeAccountID}
	}
	if sourceClipID := strings.TrimSpace(route.AffinityID); sourceClipID != "" {
		if _, _, ok := uc.resolveCachedShadowClip(ctx, sourceClipID, groupID, route, exclude); ok {
			return true
		}
	}
	return len(uc.selectPaidMigrationCandidates(ctx, groupID, route, exclude)) > 0
}

func (uc *SunoGatewayUsecase) selectPaidMigrationCandidates(
	ctx context.Context,
	groupID *uuid.UUID,
	route SunoGatewayRoute,
	excludeAccountIDs []uuid.UUID,
) []*SunoAccount {
	if uc == nil || uc.accounts == nil {
		return nil
	}
	all, err := uc.accounts.List(ctx)
	if err != nil {
		return nil
	}
	poolRoute := SunoGatewayRoute{
		Operation:        route.Operation,
		FeatureKey:       route.FeatureKey,
		Capability:       route.Capability,
		AffinityMode:     AffinityNone,
		RequiresPaidPlan: true,
		StemMode:         route.StemMode,
		StemName:         route.StemName,
	}
	if poolRoute.Capability == "" {
		poolRoute.Capability = SunoCapAudio
	}
	pool := uc.selectCandidates(ctx, all, groupID, poolRoute, uc.now())
	if len(excludeAccountIDs) == 0 {
		return pool
	}
	filtered := make([]*SunoAccount, 0, len(pool))
	for _, a := range pool {
		if !slices.Contains(excludeAccountIDs, a.ID) {
			filtered = append(filtered, a)
		}
	}
	return filtered
}

func (uc *SunoGatewayUsecase) resolveCachedShadowClip(
	ctx context.Context,
	sourceClipID string,
	groupID *uuid.UUID,
	route SunoGatewayRoute,
	excludeAccountIDs []uuid.UUID,
) (*SunoAccount, string, bool) {
	if uc == nil || uc.pipeline == nil || uc.accounts == nil {
		return nil, "", false
	}
	sourceClip, err := uc.pipeline.GetClip(ctx, sourceClipID)
	if err != nil || sourceClip == nil {
		return nil, "", false
	}
	shadowID := strings.TrimSpace(sourceClip.ShadowClipID)
	if shadowID == "" || shadowID == sourceClipID {
		return nil, "", false
	}
	res, err := uc.resourceOwner(ctx, SunoResourceClip, shadowID)
	if err != nil || res == nil || res.AccountID == uuid.Nil || slices.Contains(excludeAccountIDs, res.AccountID) {
		return nil, "", false
	}
	acc, err := uc.accounts.Get(ctx, res.AccountID)
	if err != nil || acc == nil || acc.Status != SunoAccountStatusActive {
		return nil, "", false
	}
	if !accountInGroup(acc, groupID) {
		return nil, "", false
	}
	grp := loadGroup(ctx, uc.groups, groupID)
	if !accountMatchesPlanAndGroup(acc, grp, true) {
		return nil, "", false
	}
	now := uc.now()
	if acc.CooldownUntil != nil && acc.CooldownUntil.After(now) {
		if !route.FreeCredits || !isCreditsOnlyCooldown(acc) {
			return nil, "", false
		}
	}
	capNeed := route.Capability
	if capNeed == "" {
		capNeed = SunoCapAudio
	}
	if drv := uc.drivers[acc.AuthType]; drv == nil || !drv.Supports(capNeed) {
		return nil, "", false
	}
	if uc.state != nil {
		if ops, oerr := uc.state.UnsupportedOperations(ctx, acc.ID); oerr == nil && hasAnyUnsupportedFeature(ops, route.RequiredFeatures()) {
			return nil, "", false
		}
	}
	return acc, shadowID, true
}

// acquireClipMigrateLock serializes concurrent migrations for the same
// sourceClipID within this replica (in-process channel lock) and across
// replicas (cluster-safe Redis SET NX lock) so concurrent stems/midi/voice
// requests do not run duplicate Uploads or paid Covers.
func (uc *SunoGatewayUsecase) acquireClipMigrateLock(ctx context.Context, sourceClipID string) (func(), error) {
	// 1. In-process per-clip lock.
	uc.migrateLockMu.Lock()
	if uc.migrateLocks == nil {
		uc.migrateLocks = map[string]*clipMigrateLockEntry{}
	}
	entry := uc.migrateLocks[sourceClipID]
	if entry == nil {
		entry = &clipMigrateLockEntry{ch: make(chan struct{}, 1)}
		uc.migrateLocks[sourceClipID] = entry
	}
	entry.waiters++
	uc.migrateLockMu.Unlock()

	releaseLocal := func() {
		uc.migrateLockMu.Lock()
		entry.waiters--
		if entry.waiters <= 0 {
			delete(uc.migrateLocks, sourceClipID)
		}
		uc.migrateLockMu.Unlock()
	}

	select {
	case entry.ch <- struct{}{}:
	case <-ctx.Done():
		releaseLocal()
		return nil, ctx.Err()
	}

	// 2. Cross-replica Redis lock (bounded wait so another replica finishing
	// migration can populate shadow_clip_id before we proceed).
	var redisTok string
	if uc.state != nil {
		waitDeadline := time.Now().Add(sunoMigrateLockMaxWait)
		for {
			tok, err := uc.state.AcquireClipMigrateLock(ctx, sourceClipID, sunoMigrateLockTTL)
			if err != nil {
				// Redis degraded: proceed with local serialization rather than hard-failing.
				break
			}
			if tok != "" {
				redisTok = tok
				break
			}
			if time.Now().After(waitDeadline) {
				break
			}
			select {
			case <-ctx.Done():
				<-entry.ch
				releaseLocal()
				return nil, ctx.Err()
			case <-time.After(sunoMigrateLockWaitPoll):
			}
		}
	}

	return func() {
		if redisTok != "" && uc.state != nil {
			rctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = uc.state.ReleaseClipMigrateLock(rctx, sourceClipID, redisTok)
		}
		<-entry.ch
		releaseLocal()
	}, nil
}

// isCachedShadowClipGone reports whether an error against a cached shadow clip
// indicates the shadow clip itself no longer exists upstream (404 / not found),
// warranting fresh migration. Business/content/parameter rejections return
// false so we never burn another 10-credit Cover on a business refusal.
func isCachedShadowClipGone(fe *SunoFailoverError, err error) bool {
	if fe != nil {
		if fe.StatusCode == http.StatusNotFound {
			return true
		}
		lower := strings.ToLower(fe.Message)
		if strings.Contains(lower, "not found") || strings.Contains(lower, "does not exist") {
			return true
		}
	}
	if err != nil {
		lower := strings.ToLower(err.Error())
		if strings.Contains(lower, "not found") || strings.Contains(lower, "does not exist") {
			return true
		}
	}
	return false
}

// RunWithClipMigration executes an owner-bound paid operation on a migrated
// copy of sourceClipID:
//  1. Reuse cached shadow_clip_id if its paid owner is still eligible.
//  2. Serialize concurrent migrations per sourceClipID (in-process + Redis)
//     and re-check shadow_clip_id cache under the lock.
//  3. Try Tier 1 (0-credit audio Upload) on a paid candidate.
//  4. If Upload fails (e.g. copyright/duplicate check) or upstream explicitly
//     refuses the uploaded clip for the target op, fall back to Tier 2
//     (high-fidelity cross-account Cover with audio_influence=0.95).
//
// Once Cover completes, shadow_clip_id is persisted immediately before running
// exec so retries never spend Cover credits twice.
func (uc *SunoGatewayUsecase) RunWithClipMigration(
	ctx context.Context,
	sourceClipID string,
	apiKeyID uuid.UUID,
	groupID *uuid.UUID,
	route SunoGatewayRoute,
	excludeAccountID uuid.UUID,
	exec func(ctx context.Context, acc *SunoAccount, clipID string) (ok bool, rejectClip bool, fe *SunoFailoverError, err error),
) (*SunoClipMigrationTarget, *SunoFailoverError, error) {
	sourceClipID = strings.TrimSpace(sourceClipID)
	if sourceClipID == "" || exec == nil {
		return nil, nil, nil
	}

	var (
		excludeIDs []uuid.UUID
		lastFE     *SunoFailoverError
		lastErr    error
	)
	if excludeAccountID != uuid.Nil {
		excludeIDs = append(excludeIDs, excludeAccountID)
	}

	tryCachedShadow := func() (*SunoClipMigrationTarget, bool, *SunoFailoverError, error) {
		shadowAcc, shadowID, hit := uc.resolveCachedShadowClip(ctx, sourceClipID, groupID, route, excludeIDs)
		if !hit {
			return nil, false, nil, nil
		}
		ok, _, fe, err := exec(ctx, shadowAcc, shadowID)
		if ok {
			return &SunoClipMigrationTarget{
				Account:   shadowAcc,
				ClipID:    shadowID,
				FromCache: true,
				Method:    "cache",
			}, true, nil, nil
		}
		lastFE, lastErr = fe, err
		if ctx.Err() != nil {
			return nil, true, fe, ctx.Err()
		}
		if fe != nil && fe.ShouldFailover() {
			if fe.CountsAgainstAccount() && uc.accounts != nil {
				_ = uc.accounts.RecordCallResult(ctx, shadowAcc.ID, false, uc.now())
			}
			uc.applyAccountEffect(ctx, shadowAcc, route, fe)
			// Exclude the failed shadow account so Step 2 picks another paid account.
			excludeIDs = append(excludeIDs, shadowAcc.ID)
			return nil, false, fe, err
		}
		if isCachedShadowClipGone(fe, err) {
			// Cached shadow clip is gone upstream; fall through to fresh migration.
			return nil, false, fe, err
		}
		// Business / content / client rejection on an existing valid shadow clip:
		// never re-run Upload or burn Cover credits again.
		return nil, true, fe, err
	}

	// 1. Fast-path cache check before taking the migration lock.
	if target, stop, fe, err := tryCachedShadow(); stop {
		return target, fe, err
	}

	// 2. Acquire per-sourceClipID migration lock (in-process + Redis) to
	// deduplicate concurrent Upload/Cover attempts for the same clip.
	unlock, lerr := uc.acquireClipMigrateLock(ctx, sourceClipID)
	if lerr != nil {
		return nil, lastFE, lerr
	}
	defer unlock()

	// Re-check cache under the lock: a concurrent request may have just
	// completed migration and persisted shadow_clip_id.
	if target, stop, fe, err := tryCachedShadow(); stop {
		return target, fe, err
	}

	var sourceClip *SunoClip
	if uc.pipeline != nil {
		if c, err := uc.pipeline.GetClip(ctx, sourceClipID); err == nil && c != nil {
			sourceClip = c
		}
	}

	candidates := uc.selectPaidMigrationCandidates(ctx, groupID, route, excludeIDs)
	if len(candidates) == 0 {
		return nil, lastFE, lastErr
	}

	failoverLimit := uc.currentTuning(ctx).FailoverAttempts
	if failoverLimit <= 0 {
		failoverLimit = DefaultSunoTuning().FailoverAttempts
	}

	// 3. Tier 1 (0 credits, lossless fidelity): upload original audio stream.
	if objKey, title, hasAudio := uc.ensureSourceAudioObjectKey(ctx, groupID, sourceClipID, sourceClip); hasAudio {
		uploadAccountFailures := 0
		for _, acc := range candidates {
			if ctx.Err() != nil {
				return nil, lastFE, ctx.Err()
			}
			drv := uc.drivers[acc.AuthType]
			if drv == nil || !drv.Supports(SunoCapUpload) {
				continue
			}
			uploadedID, ufe := uc.uploadClipToPaidAccount(ctx, acc, apiKeyID, objKey, title)
			if ufe != nil {
				lastFE = ufe
				if ufe.ShouldFailover() {
					if ufe.CountsAgainstAccount() && uc.accounts != nil {
						_ = uc.accounts.RecordCallResult(ctx, acc.ID, false, uc.now())
						uploadAccountFailures++
					}
					uc.applyAccountEffect(ctx, acc, SunoGatewayRoute{Operation: SunoOperationUpload, Capability: SunoCapUpload}, ufe)
					if uploadAccountFailures >= failoverLimit {
						break
					}
					continue
				}
				// Upload refused for this audio (e.g. copyright/fingerprint duplicate):
				// fall through directly to Tier 2 (high-fidelity Cover).
				log.Info("suno clip migration upload rejected; falling back to cover",
					"source_clip_id", sourceClipID, "account_id", acc.ID, "err", ufe.Message)
				break
			}

			ok, rejectClip, fe, err := exec(ctx, acc, uploadedID)
			if ok {
				uc.persistShadowClip(ctx, sourceClipID, uploadedID)
				return &SunoClipMigrationTarget{
					Account: acc,
					ClipID:  uploadedID,
					Method:  "upload",
				}, nil, nil
			}
			lastFE, lastErr = fe, err
			if ctx.Err() != nil {
				return nil, fe, ctx.Err()
			}
			if rejectClip {
				// Uploaded clip was explicitly refused for the target operation:
				// fall through to Tier 2 (high-fidelity Cover).
				log.Info("suno clip migration uploaded clip rejected by target op; falling back to cover",
					"source_clip_id", sourceClipID, "uploaded_clip_id", uploadedID, "op", route.Operation)
				break
			}
			if fe != nil && fe.ShouldFailover() {
				if fe.CountsAgainstAccount() && uc.accounts != nil {
					_ = uc.accounts.RecordCallResult(ctx, acc.ID, false, uc.now())
					uploadAccountFailures++
				}
				uc.applyAccountEffect(ctx, acc, route, fe)
				if uploadAccountFailures >= failoverLimit {
					break
				}
				continue
			}
			// Non-failover business error (e.g. client invalid param, moderation,
			// no vocals, transcription failed): stop immediately without burning
			// Cover credits.
			return nil, fe, err
		}
	}

	// 4. Tier 2 (fallback): cross-account high-fidelity Cover.
	coverCandidates := uc.selectPaidMigrationCandidates(ctx, groupID, route, excludeIDs)
	coverAccountFailures := 0
	for _, acc := range coverCandidates {
		if ctx.Err() != nil {
			return nil, lastFE, ctx.Err()
		}
		coverID, cfe := uc.coverClipOnPaidAccount(ctx, acc, apiKeyID, sourceClipID, sourceClip)
		if cfe != nil {
			lastFE = cfe
			// Once Cover was submitted and charged credits (e.g. poll timeout ->
			// SunoCodeSubmitUnknown / ActionStop), NEVER fail over to another
			// account and spend Cover credits again.
			if cfe.ShouldFailover() && !chargedFailureCode(cfe.UpstreamCode) {
				if cfe.CountsAgainstAccount() && uc.accounts != nil {
					_ = uc.accounts.RecordCallResult(ctx, acc.ID, false, uc.now())
					coverAccountFailures++
				}
				uc.applyAccountEffect(ctx, acc, SunoGatewayRoute{Operation: "cover", Capability: SunoCapAudio}, cfe)
				if coverAccountFailures >= failoverLimit {
					break
				}
				continue
			}
			return nil, cfe, nil
		}

		// Persist shadow_clip_id immediately once Cover is complete so any
		// downstream error or retry reuses this paid cover clip without ever
		// spending Cover credits a second time.
		uc.persistShadowClip(ctx, sourceClipID, coverID)

		ok, _, fe, err := exec(ctx, acc, coverID)
		if ok {
			return &SunoClipMigrationTarget{
				Account: acc,
				ClipID:  coverID,
				Method:  "cover",
			}, nil, nil
		}
		lastFE, lastErr = fe, err
		if ctx.Err() != nil {
			return nil, fe, ctx.Err()
		}
		if fe != nil && fe.ShouldFailover() {
			if fe.CountsAgainstAccount() && uc.accounts != nil {
				_ = uc.accounts.RecordCallResult(ctx, acc.ID, false, uc.now())
			}
			uc.applyAccountEffect(ctx, acc, route, fe)
		}
		// Cover already spent credits and is persisted in shadow_clip_id; do not
		// loop to submit a second paid Cover on another account.
		return nil, fe, err
	}

	return nil, lastFE, lastErr
}

func (uc *SunoGatewayUsecase) persistShadowClip(ctx context.Context, sourceClipID, shadowClipID string) {
	if uc == nil || uc.pipeline == nil || sourceClipID == "" || shadowClipID == "" {
		return
	}
	sctx, cancel := settleCtx(ctx)
	defer cancel()
	if err := uc.pipeline.SetShadowClipID(sctx, sourceClipID, shadowClipID); err != nil {
		log.Warn("suno clip migration persist shadow_clip_id failed",
			"source_clip_id", sourceClipID, "shadow_clip_id", shadowClipID, "err", err)
	}
}

func (uc *SunoGatewayUsecase) ensureSourceAudioObjectKey(
	ctx context.Context,
	groupID *uuid.UUID,
	sourceClipID string,
	sourceClip *SunoClip,
) (objKey string, title string, ok bool) {
	store := uc.objectStore()
	if store == nil {
		return "", "", false
	}
	if sourceClip != nil {
		title = strings.TrimSpace(sourceClip.Title)
	}
	if sourceClip != nil && strings.TrimSpace(sourceClip.AudioObjectKey) != "" {
		if info, err := store.Stat(ctx, sourceClip.AudioObjectKey); err == nil && info != nil && info.Size > 0 {
			return sourceClip.AudioObjectKey, firstNonEmpty(title, sourceClipID), true
		}
	}
	if cachedKey, _ := uc.findCachedSourceAudioKey(ctx, store, sourceClipID); cachedKey != "" {
		return cachedKey, firstNonEmpty(title, sourceClipID), true
	}
	extRes, fetchErr := uc.fetchExternalAudioByGroup(ctx, "", groupID, sourceClipID)
	if fetchErr != nil || extRes == nil || extRes.Status != "complete" || len(extRes.Audio) == 0 {
		return "", title, false
	}
	storedKey, ct := audioObjectKey(sourceClipID, extRes.ContentType)
	if _, err := store.Put(ctx, storedKey, bytes.NewReader(extRes.Audio), int64(len(extRes.Audio)), ct); err != nil {
		log.Warn("suno clip migration store fetched source audio failed", "clip_id", sourceClipID, "err", err)
		return "", title, false
	}
	if title == "" {
		title = strings.TrimSpace(extRes.Title)
	}
	return storedKey, firstNonEmpty(title, sourceClipID), true
}

func (uc *SunoGatewayUsecase) uploadClipToPaidAccount(
	ctx context.Context,
	acc *SunoAccount,
	apiKeyID uuid.UUID,
	objKey, title string,
) (string, *SunoFailoverError) {
	drv := uc.drivers[acc.AuthType]
	if drv == nil || !drv.Supports(SunoCapUpload) {
		return "", &SunoFailoverError{
			Stage:   StageGateway,
			Scope:   ScopeAccountCapability,
			Action:  ActionFailover,
			ErrType: UsageErrNoAccount,
			Message: "Upstream driver does not support audio upload",
		}
	}
	uploadRoute := SunoGatewayRoute{
		Operation:   SunoOperationUpload,
		Capability:  SunoCapUpload,
		FreeCredits: true,
	}
	resp, _, fe := uc.executeAttempt(ctx, drv, acc, SunoGatewayRequest{
		Method:          http.MethodPost,
		Path:            "/v0/audio/uploads",
		ContentType:     "application/json",
		UploadObjectKey: objKey,
		UploadTitle:     title,
		Route:           &uploadRoute,
	})
	if fe != nil {
		return "", fe
	}
	if resp == nil {
		return "", &SunoFailoverError{
			Stage:   StageUpstream,
			Scope:   ScopeAccount,
			Action:  ActionFailover,
			ErrType: UsageErrUpstreamError,
			Message: "Empty audio upload response",
		}
	}
	var parsed struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(resp.Body, &parsed); err != nil || strings.TrimSpace(parsed.ID) == "" {
		return "", &SunoFailoverError{
			Stage:   StageUpstream,
			Scope:   ScopeRequest,
			Action:  ActionStop,
			ErrType: UsageErrUpstreamError,
			Message: "Audio upload response missing clip id",
		}
	}
	uploadedID := strings.TrimSpace(parsed.ID)
	uc.recordMigratedClipOwnership(ctx, uploadedID, acc.ID, apiKeyID, "upload", title, ClipUpstreamComplete, ClipMediaReady)
	return uploadedID, nil
}

func (uc *SunoGatewayUsecase) coverClipOnPaidAccount(
	ctx context.Context,
	acc *SunoAccount,
	apiKeyID uuid.UUID,
	sourceClipID string,
	sourceClip *SunoClip,
) (string, *SunoFailoverError) {
	drv := uc.drivers[acc.AuthType]
	if drv == nil || !drv.Supports(SunoCapAudio) {
		return "", &SunoFailoverError{
			Stage:   StageGateway,
			Scope:   ScopeAccountCapability,
			Action:  ActionFailover,
			ErrType: UsageErrNoAccount,
			Message: "Upstream driver does not support cover generation",
		}
	}
	audioWeight := sunoMigrateCoverAudioInfluence
	// Explicitly set instrumental=false so empty lyrics on the source clip
	// never cause handleCreateCover to strip vocals from the original track.
	coverPayload := map[string]any{
		"instrumental": false,
		"controls": map[string]any{
			"audio_influence": audioWeight,
		},
	}
	var title string
	if sourceClip != nil {
		title = strings.TrimSpace(sourceClip.Title)
		if title != "" {
			coverPayload["title"] = title
		}
		if style := strings.TrimSpace(sourceClip.Style); style != "" {
			coverPayload["style"] = style
		}
		if lyrics := strings.TrimSpace(sourceClip.Lyrics); lyrics != "" {
			coverPayload["lyrics"] = lyrics
		}
	}
	bodyBytes, _ := json.Marshal(coverPayload)
	coverRoute := SunoGatewayRoute{
		Operation:    "cover",
		Capability:   SunoCapAudio,
		AffinityMode: AffinityNone,
		EmitsType:    SunoResourceClip,
	}
	resp, _, fe := uc.executeAttempt(ctx, drv, acc, SunoGatewayRequest{
		Method:      http.MethodPost,
		Path:        "/v0/audio/" + url.PathEscape(sourceClipID) + "/covers",
		ContentType: "application/json",
		Body:        bodyBytes,
		Route:       &coverRoute,
	})
	if fe != nil {
		return "", fe
	}
	if resp == nil {
		return "", &SunoFailoverError{
			Stage:   StageUpstream,
			Scope:   ScopeAccount,
			Action:  ActionFailover,
			ErrType: UsageErrUpstreamError,
			Message: "Empty cover response",
		}
	}
	_, clips := extractV0ResourcesAndClips(coverRoute, resp.Body)
	if len(clips) == 0 || strings.TrimSpace(clips[0].ID) == "" {
		return "", &SunoFailoverError{
			Stage:        StageUpstream,
			Scope:        ScopeGateway,
			Action:       ActionStop,
			UpstreamCode: SunoCodeSubmitUnknown,
			ErrType:      UsageErrUpstreamError,
			Message:      "Cover response contained no clip IDs",
		}
	}
	coverClipID := strings.TrimSpace(clips[0].ID)
	coverTitle := firstNonEmpty(strings.TrimSpace(clips[0].Title), title)
	uc.recordMigratedClipOwnership(ctx, coverClipID, acc.ID, apiKeyID, "cover", coverTitle, ClipUpstreamSubmitted, ClipMediaPending)

	// Poll the cover clip on the paid account until Suno finishes generating it.
	if wfe := uc.waitMigratedCoverReady(ctx, drv, acc, coverClipID); wfe != nil {
		return "", wfe
	}
	// Mark the migrated cover clip complete in suno_clips.
	uc.markMigratedClipComplete(ctx, coverClipID)
	return coverClipID, nil
}

func (uc *SunoGatewayUsecase) waitMigratedCoverReady(
	ctx context.Context,
	drv SunoDriver,
	acc *SunoAccount,
	clipID string,
) *SunoFailoverError {
	interval := uc.migrateCoverPollInterval
	if interval <= 0 {
		interval = sunoMigrateCoverPollInterval
	}
	timeout := uc.migrateCoverPollTimeout
	if timeout <= 0 {
		timeout = sunoMigrateCoverPollTimeout
	}
	deadline := uc.now().Add(timeout)
	pollRoute := SunoGatewayRoute{Operation: "generate", Capability: SunoCapAudio}
	for {
		resp, _, fe := uc.executeAttempt(ctx, drv, acc, SunoGatewayRequest{
			Method: http.MethodGet,
			Path:   "/v0/audio/" + url.PathEscape(clipID),
			Route:  &pollRoute,
		})
		if fe == nil && resp != nil {
			var parsed struct {
				Status string  `json:"status"`
				Error  *string `json:"error"`
			}
			if json.Unmarshal(resp.Body, &parsed) == nil {
				switch strings.ToLower(strings.TrimSpace(parsed.Status)) {
				case "complete":
					return nil
				case "error":
					msg := "migrated cover clip failed upstream"
					if parsed.Error != nil && strings.TrimSpace(*parsed.Error) != "" {
						msg = strings.TrimSpace(*parsed.Error)
					}
					return &SunoFailoverError{
						Stage:        StageUpstream,
						Scope:        ScopeGateway,
						Action:       ActionStop,
						UpstreamCode: SunoCodeSubmitUnknown,
						ErrType:      UsageErrUpstreamError,
						Message:      msg,
					}
				}
			}
		} else if fe != nil && fe.Action == ActionStop {
			fe.UpstreamCode = firstNonEmpty(fe.UpstreamCode, SunoCodeSubmitUnknown)
			return fe
		}

		if uc.now().After(deadline) {
			// Cover already spent credits upstream; stop with SunoCodeSubmitUnknown
			// so neither RunWithClipMigration nor SubmitClip retries and charges
			// another paid Cover.
			return &SunoFailoverError{
				Stage:          StageUpstream,
				Scope:          ScopeGateway,
				Action:         ActionStop,
				UpstreamCode:   SunoCodeSubmitUnknown,
				ErrType:        UsageErrUpstreamError,
				Message:        "timed out waiting for migrated cover clip to complete",
				RetryableLater: false,
			}
		}
		select {
		case <-ctx.Done():
			return &SunoFailoverError{
				Stage:        StageGateway,
				Scope:        ScopeGateway,
				Action:       ActionStop,
				UpstreamCode: SunoCodeSubmitUnknown,
				ErrType:      UsageErrUpstreamError,
				Message:      ctx.Err().Error(),
			}
		case <-time.After(interval):
		}
	}
}

func (uc *SunoGatewayUsecase) recordMigratedClipOwnership(
	ctx context.Context,
	clipID string,
	accountID, apiKeyID uuid.UUID,
	operation, title, upstreamStatus, mediaStatus string,
) {
	sctx, cancel := settleCtx(ctx)
	defer cancel()
	if uc.pipeline != nil {
		_ = uc.pipeline.PersistSubmitted(sctx, &SunoClip{
			ClipID:         clipID,
			AccountID:      accountID,
			APIKeyID:       apiKeyID,
			Operation:      operation,
			UpstreamStatus: upstreamStatus,
			MediaStatus:    mediaStatus,
			Title:          title,
		})
	}
	if uc.resources != nil {
		_ = uc.resources.UpsertMany(sctx, []SunoResource{{
			ResourceType: SunoResourceClip,
			ResourceID:   clipID,
			AccountID:    accountID,
			APIKeyID:     apiKeyID,
		}})
	}
}

func (uc *SunoGatewayUsecase) markMigratedClipComplete(ctx context.Context, clipID string) {
	if uc == nil || uc.pipeline == nil || uc.pipeline.clips == nil || clipID == "" {
		return
	}
	sctx, cancel := settleCtx(ctx)
	defer cancel()
	_, _, _ = uc.pipeline.clips.UpdateUpstream(sctx, clipID, SunoClipUpstreamUpdate{
		UpstreamStatus: ClipUpstreamComplete,
	})
}

// isUploadedClipRejected reports whether an error returned when executing a
// target operation (stems/midi/voices/from-audio) on a freshly uploaded clip
// indicates Suno specifically refused that uploaded clip (warranting fallback
// to Cover), as opposed to a client parameter error, moderation refusal,
// missing-vocals rejection, or general transcription failure.
func isUploadedClipRejected(fe *SunoFailoverError, err error) bool {
	if fe != nil && fe.ShouldFailover() {
		return false
	}
	if fe == nil && err != nil {
		fe = classifySunoError(err)
		if fe != nil && fe.ShouldFailover() {
			return false
		}
	}
	var status int
	var msg string
	if fe != nil {
		status = fe.StatusCode
		msg = fe.Message
	} else if err != nil {
		msg = err.Error()
	}
	if status != 0 && status != http.StatusBadRequest && status != http.StatusForbidden &&
		status != http.StatusNotFound && status != http.StatusUnprocessableEntity {
		return false
	}
	lower := strings.ToLower(strings.TrimSpace(msg))
	// Never treat client-param validation, moderation, vocal-absence, or generic
	// MIDI transcription failures as an uploaded-clip incompatibility.
	for _, businessPhrase := range []string{
		"moderation", "flagged", "artist", "no vocal", "no vocals", "instrumental",
		"too short", "invalid_request", "invalid mode", "stem_name",
		"midi transcription failed", "vocal extraction did not complete",
		"did not contain vocals", "contains no vocals",
	} {
		if strings.Contains(lower, businessPhrase) {
			return false
		}
	}
	// Explicit uploaded-clip / source-clip restriction signals.
	for _, uploadPhrase := range []string{
		"upload", "uploaded", "not supported", "unsupported",
		"cannot create stems", "cannot split", "cannot transcribe",
		"cannot extract", "not allowed for this clip", "not eligible",
		"clip not eligible", "clip is not", "source clip",
	} {
		if strings.Contains(lower, uploadPhrase) {
			return true
		}
	}
	// Non-planLacksFeature 403 or 404 on a freshly uploaded clip also indicates
	// the uploaded clip is restricted/ineligible for this operation.
	return status == http.StatusForbidden || status == http.StatusNotFound
}

// rewriteClipActionPath replaces the source clip ID segment in /v0/audio/{id}/{action}
// with targetClipID when executing a migrated clip operation.
func rewriteClipActionPath(origPath, sourceClipID, targetClipID string) string {
	escapedSrc := url.PathEscape(strings.TrimSpace(sourceClipID))
	escapedDst := url.PathEscape(strings.TrimSpace(targetClipID))
	if escapedSrc != "" && escapedDst != "" {
		prefix := "/v0/audio/" + escapedSrc + "/"
		if strings.HasPrefix(origPath, prefix) {
			return "/v0/audio/" + escapedDst + "/" + strings.TrimPrefix(origPath, prefix)
		}
		rawPrefix := "/v0/audio/" + strings.TrimSpace(sourceClipID) + "/"
		if strings.HasPrefix(origPath, rawPrefix) {
			return "/v0/audio/" + escapedDst + "/" + strings.TrimPrefix(origPath, rawPrefix)
		}
	}
	return origPath
}

// executeMigratedSyncRequest runs a synchronous migratable clip route (e.g.
// stems/midi when async pipeline is disabled) through RunWithClipMigration.
func (uc *SunoGatewayUsecase) executeMigratedSyncRequest(
	ctx context.Context,
	key *SunoAPIKey,
	route SunoGatewayRoute,
	req SunoGatewayRequest,
	excludeOwnerID uuid.UUID,
	priorAttempts []SunoUsageAttempt,
) failoverResult[*SunoUpstreamResponse] {
	return uc.executeMigratedRequest(ctx, key.ID, key.GroupID, route, req, excludeOwnerID, priorAttempts, nil)
}

func (uc *SunoGatewayUsecase) executeMigratedRequest(
	ctx context.Context,
	apiKeyID uuid.UUID,
	groupID *uuid.UUID,
	route SunoGatewayRoute,
	req SunoGatewayRequest,
	excludeOwnerID uuid.UUID,
	priorAttempts []SunoUsageAttempt,
	onAttempt func(acc *SunoAccount, attempts []SunoUsageAttempt),
) failoverResult[*SunoUpstreamResponse] {
	attempts := make([]SunoUsageAttempt, len(priorAttempts))
	copy(attempts, priorAttempts)
	var (
		succeededResp *SunoUpstreamResponse
		succeededAcc  *SunoAccount
		lastAcc       *SunoAccount
	)
	target, lastFE, _ := uc.RunWithClipMigration(
		ctx,
		route.AffinityID,
		apiKeyID,
		groupID,
		route,
		excludeOwnerID,
		func(ctx context.Context, acc *SunoAccount, targetClipID string) (bool, bool, *SunoFailoverError, error) {
			lastAcc = acc
			drv := uc.drivers[acc.AuthType]
			if drv == nil {
				return false, false, &SunoFailoverError{
					Stage:   StageGateway,
					Scope:   ScopeAccountCapability,
					Action:  ActionFailover,
					ErrType: UsageErrNoAccount,
					Message: "No upstream driver supports this operation",
				}, nil
			}
			migratedReq := req
			migratedReq.Path = rewriteClipActionPath(req.Path, route.AffinityID, targetClipID)
			migratedRoute := route
			migratedRoute.AffinityID = targetClipID
			migratedReq.Route = &migratedRoute

			attemptStart := uc.now()
			resp, statusCode, fe := uc.executeAttempt(ctx, drv, acc, migratedReq)
			durMs := uc.now().Sub(attemptStart).Milliseconds()

			var httpStatusPtr *int
			if statusCode > 0 {
				sc := statusCode
				httpStatusPtr = &sc
			}
			outcome := UsageStatusSuccess
			errMsg := ""
			if fe != nil {
				outcome = fe.ErrType
				if outcome == "" {
					outcome = UsageErrUpstreamError
				}
				errMsg = fe.Message
			}
			attempts = append(attempts, SunoUsageAttempt{
				N:           len(attempts) + 1,
				AccountID:   acc.ID.String(),
				AccountName: acc.Name,
				Outcome:     outcome,
				HTTPStatus:  httpStatusPtr,
				DurationMs:  durMs,
				Error:       trimErr(errMsg),
			})
			if onAttempt != nil {
				onAttempt(acc, attempts)
			}
			if fe == nil && resp != nil {
				succeededResp = resp
				succeededAcc = acc
				return true, false, nil, nil
			}
			return false, isUploadedClipRejected(fe, nil), fe, nil
		},
	)
	if target != nil && succeededResp != nil && succeededAcc != nil {
		return failoverResult[*SunoUpstreamResponse]{
			Value:     succeededResp,
			Account:   succeededAcc,
			Attempts:  attempts,
			Succeeded: true,
		}
	}
	if lastFE == nil {
		lastFE = &SunoFailoverError{
			Stage:      StageGateway,
			Scope:      ScopeAccountCapability,
			Action:     ActionStop,
			StatusCode: http.StatusServiceUnavailable,
			ErrType:    UsageErrNoAccount,
			Message:    "No eligible paid upstream Suno account available for clip migration",
		}
	}
	sawCharged := chargedFailureCode(lastFE.UpstreamCode)
	return failoverResult[*SunoUpstreamResponse]{
		Account:           lastAcc,
		Attempts:          attempts,
		LastErr:           lastFE,
		SawChargedFailure: sawCharged,
		SawSubmitUnknown:  lastFE.UpstreamCode == SunoCodeSubmitUnknown,
	}
}
