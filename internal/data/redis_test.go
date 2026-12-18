package data

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/conf"
	"github.com/flymuxdotdev/suno2api-go/internal/pkg/secure"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"
	"github.com/redis/go-redis/v9"
)

func TestNewRedisRejectsBadConfig(t *testing.T) {
	cases := map[string]*conf.Data_Redis{
		"unknown mode":                {Mode: "replicated", Addr: "x:1"},
		"standalone without addr":     {Mode: "standalone", Addrs: []string{"x:1"}},
		"sentinel without master":     {Mode: "sentinel", Addrs: []string{"x:1"}},
		"sentinel without sentinels":  {Mode: "sentinel", MasterName: "m", Addrs: []string{""}},
		"cluster without nodes":       {Mode: "cluster"},
		"cluster with a database num": {Mode: "cluster", Addrs: []string{"x:1"}, Db: 2},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := newRedis(context.Background(), c); err == nil {
				t.Fatal("newRedis accepted an invalid config")
			}
		})
	}
}

func TestOptionalRedis(t *testing.T) {
	for _, cfg := range []*conf.Data_Redis{nil, {}, {Mode: redisStandalone, Addrs: []string{"", ", "}}} {
		if client, err := newRedis(t.Context(), cfg); err != nil || client != nil {
			t.Fatalf("optional redis = %v, %v", client, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if client, err := newRedis(ctx, &conf.Data_Redis{Addr: "127.0.0.1:1"}); err == nil || client != nil {
		t.Fatal("failed ping must abort startup")
	}
}
func TestSplitAddrs(t *testing.T) {
	// One environment variable can carry the whole list; an unset
	// placeholder leaves an empty entry.
	got := splitAddrs([]string{"a:1, b:2", "", "c:3"})
	if !slices.Equal(got, []string{"a:1", "b:2", "c:3"}) {
		t.Fatalf("splitAddrs = %v", got)
	}
}

// TestAuthStateInEveryRedisMode runs against the compose Redis services:
// `make redis-modes-up`, then SUNO2API_REDIS_MODES=1. In cluster mode a
// session key and its user's index live in different slots, so a MULTI
// over both fails with CROSSSLOT; this catches that.
func TestAuthStateInEveryRedisMode(t *testing.T) {
	if os.Getenv("SUNO2API_REDIS_MODES") != "1" {
		t.Skip("set SUNO2API_REDIS_MODES=1 after `make redis-modes-up`")
	}
	modes := map[string]*conf.Data_Redis{
		"standalone": {Mode: "standalone", Addr: "127.0.0.1:26379", Db: testRedisDB},
		"sentinel":   {Mode: "sentinel", Addrs: []string{"127.0.0.1:26392"}, MasterName: "suno2api"},
		"cluster":    {Mode: "cluster", Addrs: []string{"127.0.0.1:27001,127.0.0.1:27002"}},
	}
	for name, c := range modes {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			rdb, err := newRedis(ctx, c)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { rdb.Close() })
			exerciseAuthState(t, NewAuthStateRepo(&Data{rdb: rdb}))
			exerciseSunoAccountState(t, NewSunoAccountStateRepo(&Data{rdb: rdb}))
			exerciseSystemUpdateStore(t, NewSystemUpdateStore(&Data{rdb: rdb}))
			exercisePruneAndQueue(t, rdb)
		})
	}
}

func exerciseSystemUpdateStore(t *testing.T, s biz.SystemUpdateStore) {
	t.Helper()
	ctx := context.Background()
	entry := &biz.SystemUpdateCacheEntry{
		Release:   biz.ReleaseInfo{TagName: "v0.2.0", Name: "v0.2.0"},
		CheckedAt: time.Now().UTC().Truncate(time.Second),
	}
	if err := s.SetCachedRelease(ctx, entry, time.Minute); err != nil {
		t.Fatal("SetCachedRelease:", err)
	}
	got, err := s.GetCachedRelease(ctx)
	if err != nil || got == nil || got.Release.TagName != "v0.2.0" {
		t.Fatalf("GetCachedRelease = %+v, %v", got, err)
	}
	tok, ok, err := s.AcquireUpdateLock(ctx, time.Minute)
	if err != nil || !ok || tok == "" {
		t.Fatalf("AcquireUpdateLock = (%q, %v, %v)", tok, ok, err)
	}
	if _, ok2, err := s.AcquireUpdateLock(ctx, time.Minute); err != nil || ok2 {
		t.Fatalf("second AcquireUpdateLock = (%v, %v); want false", ok2, err)
	}
	if err := s.ReleaseUpdateLock(ctx, tok); err != nil {
		t.Fatal("ReleaseUpdateLock:", err)
	}
}

func exerciseAuthState(t *testing.T, s biz.AuthStateRepo) {
	t.Helper()
	ctx := context.Background()
	user := uuid.New()

	tokens := make([]string, 5)
	for i := range tokens {
		tok, err := s.CreateSession(ctx, user, "127.0.0.1", "test", time.Hour)
		if err != nil {
			t.Fatal("CreateSession:", err)
		}
		tokens[i] = tok
	}
	keep, err := s.GetSession(ctx, tokens[0], time.Hour)
	if err != nil || keep == nil {
		t.Fatalf("GetSession = %v, %v", keep, err)
	}
	if err := s.RevokeSessions(ctx, user, keep.TokenHash); err != nil {
		t.Fatal("RevokeSessions:", err)
	}
	for _, tok := range tokens[1:] {
		if got, _ := s.GetSession(ctx, tok, time.Hour); got != nil {
			t.Fatal("a revoked session survived")
		}
	}
	if err := s.RevokeSession(ctx, keep); err != nil {
		t.Fatal("RevokeSession:", err)
	}
	if got, _ := s.GetSession(ctx, tokens[0], time.Hour); got != nil {
		t.Fatal("RevokeSession left the session")
	}

	ident := uuid.NewString()
	for range 2 {
		if ok, err := s.Hit(ctx, "modes", ident, 2, time.Minute); !ok || err != nil {
			t.Fatalf("Hit = %v, %v", ok, err)
		}
	}
	if ok, _ := s.Hit(ctx, "modes", ident, 2, time.Minute); ok {
		t.Fatal("the limit did not hold")
	}
	_ = s.ResetHits(ctx, "modes", ident)

	tok, _ := s.IssueEmailToken(ctx, biz.EmailVerifyToken, user, time.Minute)
	if id, err := s.ConsumeEmailToken(ctx, biz.EmailVerifyToken, tok); id != user || err != nil {
		t.Fatalf("ConsumeEmailToken = %v, %v", id, err)
	}
	_, ver, err := s.CachedAccess(ctx, user)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CacheAccess(ctx, user, ver, &biz.Access{Permissions: []string{biz.PermUserRead}}); err != nil {
		t.Fatal(err)
	}
	if err := s.InvalidateAccess(ctx, user); err != nil {
		t.Fatal(err)
	}
	// Stale version write after per-user invalidation must not poison cache.
	if err := s.CacheAccess(ctx, user, ver, &biz.Access{Permissions: []string{biz.PermUserRead}}); err != nil {
		t.Fatal(err)
	}
	if a, _, err := s.CachedAccess(ctx, user); a != nil || err != nil {
		t.Fatalf("CachedAccess after per-user invalidation = %v, %v", a, err)
	}
	_, ver2, err := s.CachedAccess(ctx, user)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CacheAccess(ctx, user, ver2, &biz.Access{Permissions: []string{biz.PermUserRead}}); err != nil {
		t.Fatal(err)
	}
	// The version key lapsing must not bring back a version whose entry is
	// still cached: the next invalidation has to miss it.
	if st, ok := s.(*authState); ok {
		if err := st.rdb().Del(ctx, st.userAccessVerKey(user)).Err(); err != nil {
			t.Fatal(err)
		}
		if err := s.InvalidateAccess(ctx, user); err != nil {
			t.Fatal(err)
		}
		if a, _, err := s.CachedAccess(ctx, user); a != nil || err != nil {
			t.Fatalf("CachedAccess after a lapsed version = %v, %v", a, err)
		}
		_, ver2, _ = s.CachedAccess(ctx, user)
		if err := s.CacheAccess(ctx, user, ver2, &biz.Access{Permissions: []string{biz.PermUserRead}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.InvalidateAllAccess(ctx); err != nil {
		t.Fatal(err)
	}
	if a, _, err := s.CachedAccess(ctx, user); a != nil || err != nil {
		t.Fatalf("CachedAccess after invalidation = %v, %v", a, err)
	}
}

// exercisePruneAndQueue checks the background-task storage paths: pruning
// scans every node (in a cluster each master holds some indexes), and the
// mail queue enqueues where the worker reads.
func exercisePruneAndQueue(t *testing.T, rdb redis.UniversalClient) {
	t.Helper()
	ctx := context.Background()
	d := &Data{rdb: rdb}
	s := NewAuthStateRepo(d)

	// Several users, so their indexes spread over the cluster's nodes.
	var expired []*biz.Session
	for range 6 {
		user := uuid.New()
		live, _ := s.CreateSession(ctx, user, "", "", time.Hour)
		dead, _ := s.CreateSession(ctx, user, "", "", time.Hour)
		gone, _ := s.GetSession(ctx, dead, time.Hour)
		// The session key expiring is what leaves a dead index entry.
		rdb.Del(ctx, redisKey("session", gone.TokenHash))
		expired = append(expired, gone)
		t.Cleanup(func() {
			kept, _ := s.GetSession(ctx, live, time.Hour)
			if kept != nil {
				_ = s.RevokeSession(ctx, kept)
			}
		})
	}
	removed, err := s.PruneSessionIndexes(ctx)
	if err != nil {
		t.Fatal("PruneSessionIndexes:", err)
	}
	if removed < len(expired) {
		t.Fatalf("removed %d entries, want at least %d", removed, len(expired))
	}
	for _, e := range expired {
		if ok, _ := rdb.SIsMember(ctx, redisKey("user_sessions", e.UserID.String()), e.TokenHash).Result(); ok {
			t.Fatal("a dead session is still indexed")
		}
	}

	box, err := secure.NewBox("0123456789abcdef0123456789abcdef", "mail-test")
	if err != nil {
		t.Fatal(err)
	}
	q := NewMailQueue(d, box)
	if err := q.EnqueueEmail(ctx, &biz.Email{To: []string{"x@example.com"}, Subject: "s", Text: "reset: TOKEN-123"}); err != nil {
		t.Fatal("EnqueueEmail:", err)
	}
	inspector := asynq.NewInspectorFromRedisClient(rdb)
	tasks, err := inspector.ListPendingTasks("default")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, task := range tasks {
		if task.Type == biz.TaskSendEmail && task.MaxRetry == mailMaxRetry {
			found = true
			if strings.Contains(string(task.Payload), "TOKEN-123") {
				t.Fatal("the queued email is readable in Redis")
			}
			if e, err := biz.OpenEmail(box, task.Payload); err != nil || e.Text != "reset: TOKEN-123" {
				t.Fatalf("OpenEmail = %+v, %v", e, err)
			}
			_ = inspector.DeleteTask("default", task.ID)
		}
	}
	if !found {
		t.Fatal("the email task is not in the default queue")
	}
}

func exerciseSunoAccountState(t *testing.T, s biz.SunoAccountStateRepo) {
	t.Helper()
	ctx := context.Background()
	accID := uuid.New()

	// Billing cache.
	wantBilling := &biz.SunoAccountCachedBilling{
		Tier:    biz.SunoTierPremier,
		Billing: &biz.SunoAccountBilling{Credits: 5000, FetchedAt: time.Now().UTC().Truncate(time.Second)},
	}
	if err := s.SetBillingCache(ctx, accID, wantBilling, time.Minute); err != nil {
		t.Fatal("SetBillingCache:", err)
	}
	gotBilling, err := s.GetBillingCache(ctx, accID)
	if err != nil || gotBilling == nil || gotBilling.Billing == nil || gotBilling.Billing.Credits != 5000 {
		t.Fatalf("GetBillingCache = %+v, %v", gotBilling, err)
	}
	// Many at once: the keys sit in different slots of a cluster.
	otherID := uuid.New()
	if err := s.SetBillingCache(ctx, otherID, &biz.SunoAccountCachedBilling{Tier: biz.SunoTierFree, Billing: &biz.SunoAccountBilling{Credits: 0}}, time.Minute); err != nil {
		t.Fatal("SetBillingCache:", err)
	}
	caches, err := s.GetBillingCaches(ctx, []uuid.UUID{accID, otherID, uuid.New()})
	if err != nil || len(caches) != 2 || caches[accID] == nil || caches[accID].Billing.Credits != 5000 || caches[otherID].Billing.Credits != 0 {
		t.Fatalf("GetBillingCaches = %+v, %v; want the two that were set", caches, err)
	}
	_ = s.DeleteBillingCache(ctx, otherID)
	if err := s.DeleteBillingCache(ctx, accID); err != nil {
		t.Fatal("DeleteBillingCache:", err)
	}
	if gotAfter, err := s.GetBillingCache(ctx, accID); err != nil || gotAfter != nil {
		t.Fatalf("GetBillingCache after delete = %+v, %v; want nil", gotAfter, err)
	}

	// Short-lived OAuth JWT cache (single-key, cluster-safe).
	wantExp := time.Now().Add(2 * time.Minute).UTC().Truncate(time.Second)
	if err := s.SetOAuthJWT(ctx, accID, "jwt.payload.sig", wantExp, time.Minute); err != nil {
		t.Fatal("SetOAuthJWT:", err)
	}
	gotJWT, gotExp, err := s.GetOAuthJWT(ctx, accID)
	if err != nil || gotJWT != "jwt.payload.sig" || !gotExp.Equal(wantExp) {
		t.Fatalf("GetOAuthJWT = %q, %v, %v; want jwt.payload.sig, %v", gotJWT, gotExp, err, wantExp)
	}
	if err := s.DeleteOAuthJWT(ctx, accID); err != nil {
		t.Fatal("DeleteOAuthJWT:", err)
	}
	if gotJWT2, _, err := s.GetOAuthJWT(ctx, accID); err != nil || gotJWT2 != "" {
		t.Fatalf("GetOAuthJWT after delete = %q, %v; want empty", gotJWT2, err)
	}

	// Refused tokens are counted, and forgotten when the account works.
	for want := 1; want <= 3; want++ {
		if n, err := s.CountAuthFailure(ctx, accID, time.Hour); err != nil || n != want {
			t.Fatalf("CountAuthFailure = %d, %v; want %d", n, err, want)
		}
	}
	if err := s.ClearAuthFailure(ctx, accID); err != nil {
		t.Fatal("ClearAuthFailure:", err)
	}
	if n, err := s.CountAuthFailure(ctx, accID, time.Hour); err != nil || n != 1 {
		t.Fatalf("CountAuthFailure after clear = %d, %v; want 1", n, err)
	}

	// Operations an account's plan does not offer.
	if err := s.MarkOperationUnsupported(ctx, accID, "infill"); err != nil {
		t.Fatal("MarkOperationUnsupported:", err)
	}
	if err := s.MarkOperationUnsupported(ctx, accID, "stems"); err != nil {
		t.Fatal("MarkOperationUnsupported:", err)
	}
	if ops, err := s.UnsupportedOperations(ctx, accID); err != nil || len(ops) != 2 {
		t.Fatalf("UnsupportedOperations = %v, %v; want infill and stems", ops, err)
	}

	// Models an account's plan refused at runtime.
	if err := s.MarkModelUnsupported(ctx, accID, biz.StudioModelV6); err != nil {
		t.Fatal("MarkModelUnsupported:", err)
	}
	if err := s.MarkModelUnsupported(ctx, accID, biz.StudioModelV6Wild); err != nil {
		t.Fatal("MarkModelUnsupported:", err)
	}
	if models, err := s.UnsupportedModels(ctx, accID); err != nil || len(models) != 2 {
		t.Fatalf("UnsupportedModels = %v, %v; want v6 and v6-wild", models, err)
	}
	if err := s.ClearUnsupportedModels(ctx, accID); err != nil {
		t.Fatal("ClearUnsupportedModels:", err)
	}
	if models, err := s.UnsupportedModels(ctx, accID); err != nil || len(models) != 0 {
		t.Fatalf("UnsupportedModels after clear = %v, %v; want empty", models, err)
	}

	// The right to refresh a session: one holder at a time, and only the
	// holder's own word gives it back.
	holder, err := s.AcquireRefreshLock(ctx, accID, time.Minute)
	if err != nil || holder == "" {
		t.Fatalf("AcquireRefreshLock = %q, %v; want the right taken", holder, err)
	}
	if second, err := s.AcquireRefreshLock(ctx, accID, time.Minute); err != nil || second != "" {
		t.Fatalf("AcquireRefreshLock again = %q, %v; the right was taken twice", second, err)
	}
	if err := s.ReleaseRefreshLock(ctx, accID, "a-right-that-ran-out"); err != nil {
		t.Fatal("ReleaseRefreshLock:", err)
	}
	if third, err := s.AcquireRefreshLock(ctx, accID, time.Minute); err != nil || third != "" {
		t.Fatalf("AcquireRefreshLock = %q, %v; a holder whose right ran out took the next holder's away", third, err)
	}
	if err := s.ReleaseRefreshLock(ctx, accID, holder); err != nil {
		t.Fatal("ReleaseRefreshLock:", err)
	}
	fourth, err := s.AcquireRefreshLock(ctx, accID, time.Minute)
	if err != nil || fourth == "" {
		t.Fatalf("AcquireRefreshLock = %q, %v; want the right given back", fourth, err)
	}
	if err := s.ReleaseRefreshLock(ctx, accID, fourth); err != nil {
		t.Fatal("ReleaseRefreshLock:", err)
	}

	// Independent WAV download cooldown.
	if cooled, _, err := s.IsWAVDownloadCooledDown(ctx, accID); err != nil || cooled {
		t.Fatalf("IsWAVDownloadCooledDown initial = %v, %v; want false", cooled, err)
	}
	if err := s.SetWAVDownloadCooldown(ctx, accID, time.Minute, "wav_quota_exhausted"); err != nil {
		t.Fatal("SetWAVDownloadCooldown:", err)
	}
	if cooled, reason, err := s.IsWAVDownloadCooledDown(ctx, accID); err != nil || !cooled || reason != "wav_quota_exhausted" {
		t.Fatalf("IsWAVDownloadCooledDown = %v, %q, %v; want true, wav_quota_exhausted", cooled, reason, err)
	}
	// Per-clip mark that the owner's lossless export failed definitively.
	clipID := "clip-" + uuid.NewString()
	if marked, err := s.IsWAVLosslessUnavailable(ctx, clipID); err != nil || marked {
		t.Fatalf("IsWAVLosslessUnavailable initial = %v, %v; want false", marked, err)
	}
	if err := s.MarkWAVLosslessUnavailable(ctx, clipID, time.Minute); err != nil {
		t.Fatal("MarkWAVLosslessUnavailable:", err)
	}
	if marked, err := s.IsWAVLosslessUnavailable(ctx, clipID); err != nil || !marked {
		t.Fatalf("IsWAVLosslessUnavailable = %v, %v; want true", marked, err)
	}
	// One-shot WAV export terminal error (SET + GETDEL, cluster-safe single key).
	errKey := "clip-" + uuid.NewString()
	if got, err := s.TakeWAVExportError(ctx, errKey); err != nil || got != nil {
		t.Fatalf("TakeWAVExportError initial = %+v, %v; want nil", got, err)
	}
	wantErr := &biz.SunoWAVExportError{StatusCode: 404, Code: "not_found", Message: "Audio clip not found"}
	if err := s.SetWAVExportError(ctx, errKey, wantErr, time.Minute); err != nil {
		t.Fatal("SetWAVExportError:", err)
	}
	if got, err := s.TakeWAVExportError(ctx, errKey); err != nil || got == nil || got.StatusCode != 404 || got.Code != "not_found" {
		t.Fatalf("TakeWAVExportError first = %+v, %v; want 404 not_found", got, err)
	}
	if got, err := s.TakeWAVExportError(ctx, errKey); err != nil || got != nil {
		t.Fatalf("TakeWAVExportError second = %+v, %v; want nil (GETDEL consumed)", got, err)
	}
	// One-shot MP3 export terminal error (SET + GETDEL, cluster-safe single key).
	mp3ErrKey := "clip-mp3-" + uuid.NewString()
	if got, err := s.TakeMP3ExportError(ctx, mp3ErrKey); err != nil || got != nil {
		t.Fatalf("TakeMP3ExportError initial = %+v, %v; want nil", got, err)
	}
	wantMP3Err := &biz.SunoWAVExportError{StatusCode: 500, Code: "mp3_transcode_failed", Message: "Failed to convert audio to MP3"}
	if err := s.SetMP3ExportError(ctx, mp3ErrKey, wantMP3Err, time.Minute); err != nil {
		t.Fatal("SetMP3ExportError:", err)
	}
	if got, err := s.TakeMP3ExportError(ctx, mp3ErrKey); err != nil || got == nil || got.StatusCode != 500 || got.Code != "mp3_transcode_failed" {
		t.Fatalf("TakeMP3ExportError first = %+v, %v; want 500 mp3_transcode_failed", got, err)
	}
	if got, err := s.TakeMP3ExportError(ctx, mp3ErrKey); err != nil || got != nil {
		t.Fatalf("TakeMP3ExportError second = %+v, %v; want nil (GETDEL consumed)", got, err)
	}

	// Per-account concurrency slots, task submit claim fencing, and wait sets (cluster-safe).
	otherAcc := uuid.New()
	if ok, err := s.AcquireAccountSlot(ctx, accID, 2, "slot-1", 5*time.Minute); err != nil || !ok {
		t.Fatalf("AcquireAccountSlot #1 = %v, %v; want true", ok, err)
	}
	// Duplicate live slotID must be refused (fencing overlapping duplicate deliveries).
	if ok, err := s.AcquireAccountSlot(ctx, accID, 2, "slot-1", 5*time.Minute); err != nil || ok {
		t.Fatalf("AcquireAccountSlot duplicate live slotID = %v, %v; want false", ok, err)
	}
	// AcquireOrResumeAccountSlot resumes its own live slot without exceeding cap.
	if ok, err := s.AcquireOrResumeAccountSlot(ctx, accID, 2, "slot-1", 5*time.Minute); err != nil || !ok {
		t.Fatalf("AcquireOrResumeAccountSlot own live slotID = %v, %v; want true", ok, err)
	}
	// A shorter lease must not evict or shorten the longer existing slot-1 lease.
	if ok, err := s.AcquireAccountSlot(ctx, accID, 2, "slot-2", 2*time.Second); err != nil || !ok {
		t.Fatalf("AcquireAccountSlot #2 = %v, %v; want true", ok, err)
	}
	if ok, err := s.AcquireAccountSlot(ctx, accID, 2, "slot-3", time.Minute); err != nil || ok {
		t.Fatalf("AcquireAccountSlot over cap = %v, %v; want false", ok, err)
	}
	// maxConcurrency <= 0 allows unlimited tracking.
	if ok, err := s.AcquireAccountSlot(ctx, otherAcc, 0, "u-1", time.Minute); err != nil || !ok {
		t.Fatalf("AcquireAccountSlot unlimited = %v, %v; want true", ok, err)
	}
	slotCounts, err := s.GetAccountSlotCounts(ctx, []uuid.UUID{accID, otherAcc, uuid.New()})
	if err != nil || slotCounts[accID] != 2 || slotCounts[otherAcc] != 1 {
		t.Fatalf("GetAccountSlotCounts = %+v, %v; want accID=2 otherAcc=1", slotCounts, err)
	}
	members, err := s.ListAccountSlotMembers(ctx, []uuid.UUID{accID, otherAcc}, 1)
	if err != nil || len(members[accID]) != 1 || len(members[otherAcc]) != 1 {
		t.Fatalf("ListAccountSlotMembers(limit=1) = %+v, %v; want accID=1 otherAcc=1", members, err)
	}
	membersAll, err := s.ListAccountSlotMembers(ctx, []uuid.UUID{accID, otherAcc}, 10)
	if err != nil || len(membersAll[accID]) != 2 || len(membersAll[otherAcc]) != 1 {
		t.Fatalf("ListAccountSlotMembers(limit=10) = %+v, %v; want accID=2 otherAcc=1", membersAll, err)
	}
	if err := s.ReleaseAccountSlot(ctx, accID, "slot-1"); err != nil {
		t.Fatal("ReleaseAccountSlot:", err)
	}
	if err := s.ReleaseAccountSlot(ctx, accID, "slot-2"); err != nil {
		t.Fatal("ReleaseAccountSlot:", err)
	}
	if err := s.ReleaseAccountSlot(ctx, otherAcc, "u-1"); err != nil {
		t.Fatal("ReleaseAccountSlot:", err)
	}

	// Task submit claim fencing (single-key SET NX + owner-checked refresh/release).
	claimTaskID := uuid.New()
	if ok, err := s.AcquireTaskSubmitClaim(ctx, claimTaskID, "owner-a", time.Minute); err != nil || !ok {
		t.Fatalf("AcquireTaskSubmitClaim #1 = %v, %v; want true", ok, err)
	}
	if ok, err := s.AcquireTaskSubmitClaim(ctx, claimTaskID, "owner-b", time.Minute); err != nil || ok {
		t.Fatalf("AcquireTaskSubmitClaim competing owner = %v, %v; want false", ok, err)
	}
	if ok, err := s.RefreshTaskSubmitClaim(ctx, claimTaskID, "owner-a", 2*time.Minute); err != nil || !ok {
		t.Fatalf("RefreshTaskSubmitClaim owner-a = %v, %v; want true", ok, err)
	}
	if ok, err := s.RefreshTaskSubmitClaim(ctx, claimTaskID, "owner-b", 2*time.Minute); err != nil || ok {
		t.Fatalf("RefreshTaskSubmitClaim wrong owner = %v, %v; want false", ok, err)
	}
	// Wrong owner cannot release.
	if err := s.ReleaseTaskSubmitClaim(ctx, claimTaskID, "owner-b"); err != nil {
		t.Fatal("ReleaseTaskSubmitClaim wrong owner:", err)
	}
	if ok, err := s.AcquireTaskSubmitClaim(ctx, claimTaskID, "owner-c", time.Minute); err != nil || ok {
		t.Fatalf("AcquireTaskSubmitClaim after wrong-owner release = %v, %v; want false", ok, err)
	}
	if err := s.ReleaseTaskSubmitClaim(ctx, claimTaskID, "owner-a"); err != nil {
		t.Fatal("ReleaseTaskSubmitClaim owner-a:", err)
	}
	if ok, err := s.AcquireTaskSubmitClaim(ctx, claimTaskID, "owner-c", time.Minute); err != nil || !ok {
		t.Fatalf("AcquireTaskSubmitClaim after valid release = %v, %v; want true", ok, err)
	}
	_ = s.ReleaseTaskSubmitClaim(ctx, claimTaskID, "owner-c")

	if err := s.EnterAccountWait(ctx, accID, "w-acc-1", time.Minute); err != nil {
		t.Fatal("EnterAccountWait:", err)
	}
	accWaits, err := s.GetAccountWaitCounts(ctx, []uuid.UUID{accID, otherAcc})
	if err != nil || accWaits[accID] != 1 || accWaits[otherAcc] != 0 {
		t.Fatalf("GetAccountWaitCounts = %+v, %v; want accID=1 otherAcc=0", accWaits, err)
	}
	if err := s.LeaveAccountWait(ctx, accID, "w-acc-1"); err != nil {
		t.Fatal("LeaveAccountWait:", err)
	}

	grpKey := "grp-" + uuid.NewString()
	if err := s.EnterPoolWait(ctx, grpKey, "w-pool-1", time.Minute); err != nil {
		t.Fatal("EnterPoolWait:", err)
	}
	poolWaits, err := s.GetPoolWaitCounts(ctx, []string{grpKey, biz.PoolWaitKeyDefault})
	if err != nil || poolWaits[grpKey] != 1 {
		t.Fatalf("GetPoolWaitCounts = %+v, %v; want grpKey=1", poolWaits, err)
	}
	if err := s.LeavePoolWait(ctx, grpKey, "w-pool-1"); err != nil {
		t.Fatal("LeavePoolWait:", err)
	}
}
