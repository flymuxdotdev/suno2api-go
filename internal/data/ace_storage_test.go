package data

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/conf"

	"github.com/google/uuid"
)

func openTestSQLiteData(t *testing.T) *Data {
	t.Helper()
	d, cleanup, err := NewData(&conf.Data{
		Database: &conf.Data_Database{
			Driver:      "sqlite",
			Source:      ":memory:",
			AutoMigrate: true,
		},
	})
	if err != nil {
		t.Fatalf("NewData(sqlite): %v", err)
	}
	t.Cleanup(cleanup)
	return d
}

func TestAceReposStateAndQueueOnSQLite(t *testing.T) {
	ctx := context.Background()
	d := openTestSQLiteData(t)

	// Create a group and proxy to verify ref attachment on AceAccountRepo.
	groupRepo := NewSunoGroupRepo(d)
	grp, err := groupRepo.Create(ctx, biz.SunoGroupInput{
		Name:          "ace-vip",
		Dispatch:      biz.SunoGroupDispatchBalanced,
		PriorityOrder: biz.SunoGroupPriorityHigh,
	})
	if err != nil {
		t.Fatalf("create group: %v", err)
	}
	proxyRepo := NewSunoProxyRepo(d)
	if _, err := proxyRepo.CreateMany(ctx, []biz.SunoProxyInput{{
		Name:     "ace-proxy-1",
		Protocol: "http",
		Host:     "127.0.0.1",
		Port:     8080,
		Fallback: biz.SunoProxyFallbackNone,
	}}); err != nil {
		t.Fatalf("create proxy: %v", err)
	}
	proxies, err := proxyRepo.List(ctx)
	if err != nil || len(proxies) != 1 {
		t.Fatalf("list proxies: err=%v len=%d", err, len(proxies))
	}
	prx := proxies[0]

	// 1. AceAccountRepo full CRUD + ref attachment + status/cooldown/reorder/counters.
	accRepo := NewAceAccountRepo(d)
	exp := time.Now().Add(24 * time.Hour).UTC().Truncate(time.Second)
	a1, err := accRepo.Create(ctx, &biz.AceAccount{
		Name:                 "ace-one",
		Note:                 "first",
		Status:               biz.AceAccountStatusActive,
		Tier:                 biz.AceTierCreator,
		PlanID:               "creator",
		CredentialsEncrypted: "sealed-1",
		TokenExpiresAt:       &exp,
		Priority:             10,
		Weight:               2,
		GroupID:              &grp.ID,
		ProxyID:              &prx.ID,
		Models: []biz.AceAccountModel{
			{ID: "acemusic-v1.1", Name: "ACE v1.1", Reads: true, IsDefault: true},
		},
		ModelMapping: map[string]string{"default": "acemusic-v1.1"},
	})
	if err != nil {
		t.Fatalf("create ace account 1: %v", err)
	}
	if a1.GroupName != "ace-vip" || a1.ProxyName != "ace-proxy-1" {
		t.Fatalf("attached refs mismatch: group=%q proxy=%q", a1.GroupName, a1.ProxyName)
	}

	a2, err := accRepo.Create(ctx, &biz.AceAccount{
		Name:                 "ace-two",
		Status:               biz.AceAccountStatusActive,
		Tier:                 biz.AceTierFree,
		CredentialsEncrypted: "sealed-2",
		Weight:               1,
	})
	if err != nil {
		t.Fatalf("create ace account 2: %v", err)
	}

	// Reorder puts a2 before a1.
	if err := accRepo.Reorder(ctx, []uuid.UUID{a2.ID, a1.ID}); err != nil {
		t.Fatalf("reorder: %v", err)
	}
	list, err := accRepo.List(ctx)
	if err != nil || len(list) != 2 || list[0].ID != a2.ID || list[1].ID != a1.ID {
		t.Fatalf("list after reorder: err=%v list=%+v", err, list)
	}

	// Update + UpdateToken + Cooldown + Usage + ResetCounters.
	updated, err := accRepo.Update(ctx, a1.ID, biz.AceAccountUpdateInput{
		Name:     "ace-one-renamed",
		Note:     "updated",
		Priority: 20,
		Weight:   3,
		GroupID:  &grp.ID,
		ProxyID:  &prx.ID,
	})
	if err != nil || updated.Name != "ace-one-renamed" || updated.Priority != 20 {
		t.Fatalf("update: %v %+v", err, updated)
	}
	newTier := biz.AceTierArtist
	newFail := 0
	if _, err := accRepo.UpdateToken(ctx, a1.ID, biz.AceAccountTokenUpdate{
		CredentialsEncrypted: "sealed-1-rotated",
		Tier:                 &newTier,
		RefreshFailureCount:  &newFail,
	}); err != nil {
		t.Fatalf("update token: %v", err)
	}
	cdUntil := time.Now().Add(5 * time.Minute)
	if err := accRepo.SetCooldown(ctx, a1.ID, &cdUntil, "rate_limited"); err != nil {
		t.Fatalf("set cooldown: %v", err)
	}
	if n, err := accRepo.ClearCooldown(ctx, []uuid.UUID{a1.ID}); err != nil || n != 1 {
		t.Fatalf("clear cooldown: n=%d err=%v", n, err)
	}
	if err := accRepo.RecordUsage(ctx, a1.ID, true, time.Now()); err != nil {
		t.Fatalf("record usage success: %v", err)
	}
	if err := accRepo.RecordUsage(ctx, a1.ID, false, time.Now()); err != nil {
		t.Fatalf("record usage failure: %v", err)
	}
	got, err := accRepo.Get(ctx, a1.ID)
	if err != nil || got.SuccessCount != 1 || got.FailureCount != 1 || got.Tier != biz.AceTierArtist {
		t.Fatalf("get after usage: err=%v acc=%+v", err, got)
	}
	if n, err := accRepo.ResetCounters(ctx, []uuid.UUID{a1.ID}, true, true); err != nil || n != 1 {
		t.Fatalf("reset counters: n=%d err=%v", n, err)
	}
	if n, err := accRepo.SetStatus(ctx, []uuid.UUID{a2.ID}, biz.AceAccountStatusDisabled, "manual"); err != nil || n != 1 {
		t.Fatalf("set status: n=%d err=%v", n, err)
	}

	// 2. AceTaskRepo: Create, MarkSubmitted idempotency, UpdateStatus terminal guard, ListStaleSubmitted.
	taskRepo := NewAceTaskRepo(d)
	apiKeyID := uuid.New()
	pastDeadline := time.Now().Add(-time.Minute)
	task := &biz.AceTask{
		ID:               uuid.New(),
		RequestID:        "req-ace-1",
		APIKeyID:         apiKeyID,
		Operation:        "generate",
		Model:            "acemusic-v1.1",
		Status:           biz.ClipUpstreamSubmitted,
		SubmitDeadlineAt: &pastDeadline,
	}
	if err := taskRepo.Create(ctx, task); err != nil {
		t.Fatalf("create task: %v", err)
	}
	stale, err := taskRepo.ListStaleSubmitted(ctx, time.Now(), 10)
	if err != nil || len(stale) != 1 || stale[0].ID != task.ID {
		t.Fatalf("list stale submitted: err=%v stale=%+v", err, stale)
	}
	t1, applied, err := taskRepo.MarkSubmitted(ctx, task.ID, a1.ID, 5)
	if err != nil || !applied || t1.Status != biz.ClipUpstreamQueued {
		t.Fatalf("mark submitted 1: applied=%v err=%v task=%+v", applied, err, t1)
	}
	_, applied2, err := taskRepo.MarkSubmitted(ctx, task.ID, a1.ID, 5)
	if err != nil || applied2 {
		t.Fatalf("mark submitted 2 should be no-op: applied=%v err=%v", applied2, err)
	}
	dur := 120.5
	tDone, applied, err := taskRepo.UpdateStatus(ctx, task.ID, biz.AceTaskUpdate{
		Status: biz.ClipUpstreamComplete,
		Result: &biz.AceTaskResult{
			Stems: &biz.AceTaskStemsResult{
				SourceAudioID: "so_123",
				Mode:          "0",
				Tracks:        []biz.AceTaskStemTrack{{ID: "st_1", Type: "vocals", ObjectKey: "ace/stems/st_1.mp3", Duration: &dur}},
			},
		},
	})
	if err != nil || !applied || tDone.Result == nil || tDone.Result.Stems == nil || len(tDone.Result.Stems.Tracks) != 1 {
		t.Fatalf("update status complete: applied=%v err=%v task=%+v", applied, err, tDone)
	}
	// Terminal state guard: further updates must not apply.
	_, appliedAfterDone, err := taskRepo.UpdateStatus(ctx, task.ID, biz.AceTaskUpdate{Status: biz.ClipUpstreamError})
	if err != nil || appliedAfterDone {
		t.Fatalf("update after terminal should be ignored: applied=%v err=%v", appliedAfterDone, err)
	}

	// 3. AceClipRepo: UpsertSubmitted (conflict ignore on SQLite), ListByTaskID, UpdateUpstream, UpdateMedia.
	clipRepo := NewAceClipRepo(d)
	clip := &biz.AceClip{
		ClipID:         "so_clip_1",
		TaskID:         &task.ID,
		AccountID:      a1.ID,
		APIKeyID:       apiKeyID,
		RequestID:      "req-ace-1",
		Operation:      "generate",
		UpstreamStatus: biz.ClipUpstreamQueued,
		MediaStatus:    biz.ClipMediaPending,
		Model:          "acemusic-v1.1",
	}
	if err := clipRepo.UpsertSubmitted(ctx, clip); err != nil {
		t.Fatalf("upsert clip 1: %v", err)
	}
	// Second upsert with same clip_id must succeed silently (ON CONFLICT DO NOTHING).
	if err := clipRepo.UpsertSubmitted(ctx, clip); err != nil {
		t.Fatalf("upsert clip 2 (duplicate): %v", err)
	}
	clips, err := clipRepo.ListByTaskID(ctx, task.ID)
	if err != nil || len(clips) != 1 || clips[0].ClipID != "so_clip_1" {
		t.Fatalf("list by task: err=%v clips=%+v", err, clips)
	}
	title := "Night Drive"
	audioKey := "ace/clips/so_clip_1/audio.mp3"
	cUp, applied, err := clipRepo.UpdateUpstream(ctx, "so_clip_1", biz.AceClipUpstreamUpdate{
		UpstreamStatus: biz.ClipUpstreamComplete,
		Title:          &title,
		Duration:       &dur,
	})
	if err != nil || !applied || cUp.Title != "Night Drive" {
		t.Fatalf("update upstream: applied=%v err=%v clip=%+v", applied, err, cUp)
	}
	cMed, applied, err := clipRepo.UpdateMedia(ctx, "so_clip_1", biz.AceClipMediaUpdate{
		MediaStatus:    biz.ClipMediaReady,
		AudioObjectKey: &audioKey,
	})
	if err != nil || !applied || cMed.AudioObjectKey != audioKey || cMed.ClientVisibleStatus() != biz.ClipUpstreamComplete {
		t.Fatalf("update media: applied=%v err=%v clip=%+v", applied, err, cMed)
	}

	// 4. AceUploadRepo: Create, Get, GetByUpstreamID, Update.
	upRepo := NewAceUploadRepo(d)
	up := &biz.AceUpload{
		ID:          uuid.New(),
		APIKeyID:    apiKeyID,
		AccountID:   a1.ID,
		Kind:        biz.AceUploadKindAudio,
		Status:      biz.AceUploadStatusProcessing,
		Filename:    "demo.mp3",
		ContentType: "audio/mpeg",
		Size:        1024,
		UpstreamID:  "ctx_999",
	}
	if err := upRepo.Create(ctx, up); err != nil {
		t.Fatalf("create upload: %v", err)
	}
	gotUp, err := upRepo.GetByUpstreamID(ctx, "ctx_999")
	if err != nil || gotUp.ID != up.ID {
		t.Fatalf("get upload by upstream id: err=%v up=%+v", err, gotUp)
	}
	lyrics := "hello world"
	if upd, err := upRepo.Update(ctx, up.ID, biz.AceUploadUpdate{
		Status: biz.AceUploadStatusReady,
		Lyrics: &lyrics,
	}); err != nil || upd.Status != biz.AceUploadStatusReady || upd.Lyrics != lyrics {
		t.Fatalf("update upload: err=%v up=%+v", err, upd)
	}

	// 5. memoryAce (NewAceAccountStateRepo when Redis is disabled).
	stateRepo := NewAceAccountStateRepo(d)
	if err := stateRepo.SetAccessToken(ctx, a1.ID, "jwt-abc", exp, time.Minute); err != nil {
		t.Fatalf("set access token: %v", err)
	}
	tok, gotExp, err := stateRepo.GetAccessToken(ctx, a1.ID)
	if err != nil || tok != "jwt-abc" || !gotExp.Equal(exp) {
		t.Fatalf("get access token: tok=%q exp=%v err=%v", tok, gotExp, err)
	}
	if err := stateRepo.DeleteAccessToken(ctx, a1.ID); err != nil {
		t.Fatalf("delete access token: %v", err)
	}
	if tok, _, err := stateRepo.GetAccessToken(ctx, a1.ID); err != nil || tok != "" {
		t.Fatalf("expected empty token after delete, got %q err=%v", tok, err)
	}

	billing := &biz.AceAccountCachedBilling{
		Tier:    biz.AceTierCreator,
		Billing: &biz.AceAccountBilling{Credits: 420, PlanName: "Creator", FetchedAt: time.Now().UTC()},
	}
	if err := stateRepo.SetBillingCache(ctx, a1.ID, billing, time.Minute); err != nil {
		t.Fatalf("set billing cache: %v", err)
	}
	caches, err := stateRepo.GetBillingCaches(ctx, []uuid.UUID{a1.ID, a2.ID})
	if err != nil || len(caches) != 1 || caches[a1.ID].Billing.Credits != 420 {
		t.Fatalf("get billing caches: err=%v caches=%+v", err, caches)
	}
	if err := stateRepo.DeleteBillingCache(ctx, a1.ID); err != nil {
		t.Fatalf("delete billing cache: %v", err)
	}

	ok1, err := stateRepo.AcquireRefreshLock(ctx, a1.ID, "holder-1", time.Minute)
	if err != nil || !ok1 {
		t.Fatalf("acquire lock 1: ok=%v err=%v", ok1, err)
	}
	ok2, err := stateRepo.AcquireRefreshLock(ctx, a1.ID, "holder-2", time.Minute)
	if err != nil || ok2 {
		t.Fatalf("acquire lock 2 should fail while held: ok=%v err=%v", ok2, err)
	}
	// Wrong token must NOT release holder-1's lock.
	if err := stateRepo.ReleaseRefreshLock(ctx, a1.ID, "holder-2"); err != nil {
		t.Fatalf("release lock wrong token: %v", err)
	}
	if ok3, _ := stateRepo.AcquireRefreshLock(ctx, a1.ID, "holder-2", time.Minute); ok3 {
		t.Fatalf("lock was released by wrong token")
	}
	if err := stateRepo.ReleaseRefreshLock(ctx, a1.ID, "holder-1"); err != nil {
		t.Fatalf("release lock holder-1: %v", err)
	}
	if ok4, err := stateRepo.AcquireRefreshLock(ctx, a1.ID, "holder-2", time.Minute); err != nil || !ok4 {
		t.Fatalf("acquire lock after release: ok=%v err=%v", ok4, err)
	}

	// 6. AceClipQueue backed by DBQueue (no Redis).
	q := NewAceClipQueue(d)
	sub := biz.AceSubmitClipPayload{TaskID: task.ID, RequestID: "req-dbq-1", APIKeyID: apiKeyID}
	if err := q.EnqueueSubmit(ctx, sub); err != nil {
		t.Fatalf("enqueue submit 1: %v", err)
	}
	// Duplicate TaskID must be silently ignored.
	if err := q.EnqueueSubmit(ctx, sub); err != nil {
		t.Fatalf("enqueue submit duplicate: %v", err)
	}
	if err := q.EnqueuePoll(ctx, biz.AcePollClipPayload{ClipID: "so_clip_1", Attempt: 1}, 0); err != nil {
		t.Fatalf("enqueue poll: %v", err)
	}
	if err := q.EnqueueMediaIngest(ctx, biz.AceMediaIngestPayload{ClipID: "so_clip_1"}); err != nil {
		t.Fatalf("enqueue ingest: %v", err)
	}
	if err := q.EnqueuePollUpload(ctx, biz.AcePollUploadPayload{UploadID: up.ID, Attempt: 1}, 0); err != nil {
		t.Fatalf("enqueue poll upload: %v", err)
	}
	if err := q.EnqueuePollStems(ctx, biz.AcePollStemsPayload{TaskID: task.ID, ClipID: "so_clip_1", Attempt: 1}, 0); err != nil {
		t.Fatalf("enqueue poll stems: %v", err)
	}
	if err := q.EnqueuePollTranscribe(ctx, biz.AcePollTranscribePayload{TaskID: task.ID, ClipID: "so_clip_1", Attempt: 1}, 0); err != nil {
		t.Fatalf("enqueue poll transcribe: %v", err)
	}
	if err := q.EnqueueExportMIDI(ctx, biz.AceExportMIDIPayload{TaskID: task.ID, ClipID: "so_clip_1", Format: "midi", Attempt: 1}, 0); err != nil {
		t.Fatalf("enqueue export midi: %v", err)
	}

	seenTypes := map[string]bool{}
	for range 7 {
		j, err := d.Jobs().Claim(ctx, "default", time.Minute)
		if err != nil || j == nil {
			t.Fatalf("claim job: job=%v err=%v", j, err)
		}
		seenTypes[j.Type] = true
		if err := d.Jobs().Complete(ctx, j); err != nil {
			t.Fatalf("complete job %s: %v", j.Type, err)
		}
	}
	for _, want := range []string{
		biz.TaskAceSubmitClip,
		biz.TaskAcePollClip,
		biz.TaskAceMediaIngest,
		biz.TaskAcePollUpload,
		biz.TaskAcePollStems,
		biz.TaskAcePollTranscribe,
		biz.TaskAceExportMIDI,
	} {
		if !seenTypes[want] {
			t.Fatalf("expected job %q in DBQueue, got %v", want, seenTypes)
		}
	}
	if extra, err := d.Jobs().Claim(ctx, "default", time.Minute); err != nil || extra != nil {
		t.Fatalf("expected no duplicate job in DBQueue, got %+v err=%v", extra, err)
	}

	// Delete accounts cleanly.
	if n, err := accRepo.Delete(ctx, []uuid.UUID{a1.ID, a2.ID}); err != nil || n != 2 {
		t.Fatalf("delete accounts: n=%d err=%v", n, err)
	}
}

func TestAceClientTwoHopProxyChain(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/status" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"user": map[string]any{
				"id":      "u-proxy",
				"plan":    "creator",
				"credits": 250,
			},
			"costs": map[string]any{"song": 5},
			"models": []map[string]any{
				{"id": "acemusic-v1.1", "name": "ACE v1.1", "reads": true, "default": true},
			},
		})
	}))
	defer upstream.Close()

	hop1Addr, hop1Hits := startMockHTTPConnectProxy(t, "u1", "p1", nil)
	hop2Addr, hop2Hits := startMockSOCKS5Proxy(t, "u2", "p2")

	hop1URL, _ := url.Parse("http://u1:p1@" + hop1Addr)
	hop2URL, _ := url.Parse("socks5://u2:p2@" + hop2Addr)

	client := newAceUpstreamClient(upstream.URL, true)
	status, err := client.GetStatus(context.Background(), biz.ProxyChain{hop1URL, hop2URL}, "jwt-token")
	if err != nil {
		t.Fatalf("GetStatus via 2-hop chain: %v", err)
	}
	if status.Tier != "creator" || status.Billing.Credits != 250 {
		t.Fatalf("unexpected status: %+v", status)
	}
	if hop1Hits.Load() < 1 || hop2Hits.Load() < 1 {
		t.Fatalf("expected traffic through both proxy hops, got hop1=%d hop2=%d", hop1Hits.Load(), hop2Hits.Load())
	}
}
