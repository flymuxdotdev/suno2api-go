package data

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/conf"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/role"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/sunovoiceinstance"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/user"
	"github.com/google/uuid"
)

func TestSQLiteConnection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "test #1.db")
	db := sqlitePool(t, path+"?cache=private&_pragma=cache_size(1234)")
	if db.Stats().MaxOpenConnections != 1 {
		t.Fatal(db.Stats())
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(filepath.Dir(path)); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0700 {
		t.Fatalf("directory: %v %v", info, err)
	}
	for range 2 {
		for pragma, want := range map[string]string{"journal_mode": "wal", "foreign_keys": "1", "busy_timeout": "10000", "synchronous": "1", "cache_size": "1234"} {
			var got string
			if err := db.QueryRow("PRAGMA " + pragma).Scan(&got); err != nil || got != want {
				t.Fatalf("%s=%s err=%v", pragma, got, err)
			}
		}
		db.SetMaxIdleConns(0)
		db.SetMaxIdleConns(1)
	}
	for _, q := range []string{
		"_pragma=foreign_keys(0)", "_pragma=journal_mode(DELETE)", "_pragma=cache_size(100)%3BATTACH",
		"_sync=OFF", "_fk=off", "_txlock=deferred", "_timezone=Local", "_time_integer_format=unix", "nolock=1",
		"_query_only=1", "_QUERY_ONLY=0", "mode=ro", "mode=memory", "mode=", "mode=invalid", "mode=rw&mode=rwc",
	} {
		if _, _, err := sqliteDSN(path + "?" + q); err == nil {
			t.Error("accepted", q)
		}
	}
}

func TestSQLiteWritableURIs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "MixedCase.db")
	db := sqlitePool(t, "FILE:"+filepath.ToSlash(path)+"?mode=rwc")
	if _, err := db.Exec("CREATE TABLE probe (id INTEGER)"); err != nil {
		t.Fatal(err)
	}
	reopened := sqlitePool(t, "SQLITE:"+filepath.ToSlash(path)+"?mode=rw")
	if _, err := reopened.Exec("INSERT INTO probe VALUES (1)"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}

func TestSQLiteRoleCode(t *testing.T) {
	db := sqliteData(t, ":memory:").db
	for _, s := range []string{"aa", "a0", "a_", strings.Repeat("z", 64)} {
		db.Role.Create().SetCode(s).SetName(s).ExecX(t.Context())
	}
	for _, s := range []string{"", "a", strings.Repeat("z", 65), "aa\x00b", "_a", "0a", "Aa", "aA", "a中", "aa\n", "ab-", "a$"} {
		if err := db.Role.Create().SetCode(s).SetName("test").Exec(t.Context()); !ent.IsConstraintError(err) {
			t.Errorf("code %q: %v", s, err)
		}
	}
}

func TestSQLiteTimeSearchAndUpsert(t *testing.T) {
	ctx := t.Context()
	db := sqliteData(t, ":memory:").db
	base := time.Date(2026, 12, 1, 12, 0, 0, 0, time.FixedZone("east", 8*3600))
	offsets := []time.Duration{0, 1, 100000000, 100000001, 999999999, time.Second}
	for i := len(offsets) - 1; i >= 0; i-- {
		db.Role.Create().SetName("Operator").SetCode(fmt.Sprintf("r%d", i)).SetCreatedAt(base.Add(offsets[i])).ExecX(ctx)
	}
	rows := db.Role.Query().Where(role.NameContainsFold("eRa")).Order(role.ByCreatedAt()).AllX(ctx)
	if len(rows) != len(offsets) {
		t.Fatal(len(rows))
	}
	for i, row := range rows {
		if !row.CreatedAt.Equal(base.Add(offsets[i])) || row.CreatedAt.Location() != time.UTC {
			t.Errorf("row %d: %v", i, row.CreatedAt)
		}
	}
	db.Role.Create().SetCode("r0").SetName("new").SetPermissions([]string{"read"}).OnConflictColumns(role.FieldCode).UpdateNewValues().ExecX(ctx)
	if r := db.Role.Query().Where(role.CodeEQ("r0")).OnlyX(ctx); r.Name != "new" || len(r.Permissions) != 1 {
		t.Fatal(r)
	}
}

func checkSQLiteIntegrity(t *testing.T, d *Data) {
	t.Helper()
	var result string
	if err := d.sqlDB.QueryRow("PRAGMA integrity_check").Scan(&result); err != nil || result != "ok" {
		t.Fatalf("integrity: %s %v", result, err)
	}
	var n int
	if err := d.sqlDB.QueryRow("SELECT count(*) FROM pragma_foreign_key_check").Scan(&n); err != nil || n != 0 {
		t.Fatalf("foreign keys: %d %v", n, err)
	}
}

func TestSQLiteEntities(t *testing.T) {
	d := sqliteData(t, ":memory:")
	db, ctx := d.db, t.Context()
	u := db.User.Create().SetEmail("test@example.org").SetPasswordHash("hash").SaveX(ctx)
	r := db.Role.Create().SetName("operator").SetCode("op").SaveX(ctx)
	u.Update().AddRoles(r).SetDisplayName("tester").ExecX(ctx)
	r.Update().SetPermissions([]string{"read"}).ExecX(ctx)
	if u.QueryRoles().OnlyX(ctx).Permissions[0] != "read" || db.User.GetX(ctx, u.ID).DisplayName != "tester" {
		t.Fatal("user roles")
	}
	db.AdminAPIKey.Create().SetUserID(u.ID).SetKeyHash("hash").SetName("admin").SetMaskedKey("***").ExecX(ctx)
	db.TotpRecoveryCode.Create().SetUserID(u.ID).SetCodeHash("code").ExecX(ctx)
	db.UserIdentity.Create().SetUserID(u.ID).SetIssuer("local").SetSubject("subject").ExecX(ctx)
	db.AdminAPIKey.Query().OnlyX(ctx).Update().SetName("updated").ExecX(ctx)
	db.TotpRecoveryCode.Query().OnlyX(ctx).Update().SetUsedAt(time.Now()).ExecX(ctx)
	db.UserIdentity.Query().OnlyX(ctx).Update().SetEmail(u.Email).ExecX(ctx)
	db.User.DeleteOne(u).ExecX(ctx)
	if db.AdminAPIKey.Query().CountX(ctx)+db.TotpRecoveryCode.Query().CountX(ctx)+db.UserIdentity.Query().CountX(ctx)+r.QueryUsers().CountX(ctx) != 0 {
		t.Fatal("missing cascade")
	}
	db.Role.DeleteOne(r).ExecX(ctx)

	key, account := uuid.New(), uuid.New()
	db.SunoAPIKey.Create().SetName("client").SetKeyHash("hash").SetMaskedKey("***").ExecX(ctx)
	db.SunoAccount.Create().SetName("account").SetCredentialsEncrypted("sealed").ExecX(ctx)
	db.SunoClip.Create().SetClipID("clip").SetAccountID(account).SetAPIKeyID(key).ExecX(ctx)
	db.SunoFile.Create().SetCreatedByKeyID(key).SetStatus("ready").SetSource("upload").SetObjectKey("object").ExecX(ctx)
	db.SunoGroup.Create().SetName("group").ExecX(ctx)
	db.SunoProxy.Create().SetName("proxy").SetHost("localhost").SetPort(8080).ExecX(ctx)
	db.SunoResource.Create().SetResourceType("clip").SetResourceID("clip").SetAccountID(account).SetAPIKeyID(key).ExecX(ctx)
	db.SunoTask.Create().SetRequestID("request").SetAPIKeyID(key).ExecX(ctx)
	db.SunoUsageLog.Create().SetRequestID("request").SetAPIKeyID(key).SetAPIKeyName("client").SetOperation("generate").SetEndpoint("endpoint").SetStatus("running").ExecX(ctx)
	db.SunoVoice.Create().SetAPIKeyID(key).ExecX(ctx)
	db.SunoVoiceInstance.Create().SetVoiceID(uuid.New()).SetAccountID(account).ExecX(ctx)
	db.SunoVoicePhrase.Create().SetID("phrase").SetAPIKeyID(key).SetAccountID(account).ExecX(ctx)
	db.SunoVoiceRecording.Create().SetID("recording").SetAPIKeyID(key).SetAccountID(account).ExecX(ctx)
	db.SunoVoiceVerification.Create().SetID("verification").SetAPIKeyID(key).SetAccountID(account).ExecX(ctx)
	db.SystemSetting.Create().SetID("setting").SetValue([]byte(`{}`)).ExecX(ctx)
	db.SunoAPIKey.Query().OnlyX(ctx).Update().SetName("changed").ExecX(ctx)
	db.SunoAccount.Query().OnlyX(ctx).Update().SetName("changed").ExecX(ctx)
	db.SunoClip.Query().OnlyX(ctx).Update().SetTitle("changed").ExecX(ctx)
	db.SunoFile.Query().OnlyX(ctx).Update().SetFilename("changed").ExecX(ctx)
	db.SunoGroup.Query().OnlyX(ctx).Update().SetName("changed").ExecX(ctx)
	db.SunoProxy.Query().OnlyX(ctx).Update().SetName("changed").ExecX(ctx)
	db.SunoResource.Query().OnlyX(ctx).Update().SetResourceID("changed").ExecX(ctx)
	db.SunoTask.Query().OnlyX(ctx).Update().SetModel("changed").ExecX(ctx)
	db.SunoUsageLog.Query().OnlyX(ctx).Update().SetModel("changed").ExecX(ctx)
	db.SunoVoice.Query().OnlyX(ctx).Update().SetName("changed").ExecX(ctx)
	db.SunoVoiceInstance.Query().OnlyX(ctx).Update().SetNativePersonaID("changed").ExecX(ctx)
	db.SunoVoicePhrase.Query().OnlyX(ctx).Update().SetPhraseText("changed").ExecX(ctx)
	db.SunoVoiceRecording.Query().OnlyX(ctx).Update().SetProcessedClipID("changed").ExecX(ctx)
	db.SunoVoiceVerification.Query().OnlyX(ctx).Update().SetPhraseText("changed").ExecX(ctx)
	db.SystemSetting.Query().OnlyX(ctx).Update().SetValue([]byte(`{"changed":true}`)).ExecX(ctx)
	checkSQLiteIntegrity(t, d)
	for _, remove := range []func(context.Context) int{
		db.SunoAPIKey.Delete().ExecX,
		db.SunoAccount.Delete().ExecX,
		db.SunoClip.Delete().ExecX,
		db.SunoFile.Delete().ExecX,
		db.SunoGroup.Delete().ExecX,
		db.SunoProxy.Delete().ExecX,
		db.SunoResource.Delete().ExecX,
		db.SunoTask.Delete().ExecX,
		db.SunoUsageLog.Delete().ExecX,
		db.SunoVoice.Delete().ExecX,
		db.SunoVoiceInstance.Delete().ExecX,
		db.SunoVoicePhrase.Delete().ExecX,
		db.SunoVoiceRecording.Delete().ExecX,
		db.SunoVoiceVerification.Delete().ExecX,
		db.SystemSetting.Delete().ExecX,
	} {
		if remove(ctx) != 1 {
			t.Fatal("expected to delete one entity")
		}
	}
}

// Run each operation through two independent pools on the same WAL file.
// A per-pool connection limit alone cannot serialize these transactions.
func TestSQLiteLockRows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "locks.db")
	pools := []*Data{sqliteData(t, path), sqliteData(t, path)}
	db := pools[0].db
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	compete := func(fn func(*Data, int) error) {
		t.Helper()
		start := make(chan struct{})
		results := make(chan error, 2)
		for i, d := range pools {
			go func() { <-start; results <- fn(d, i) }()
		}
		close(start)
		for range pools {
			if err := <-results; err != nil {
				t.Error(err)
			}
		}
	}
	proxy := db.SunoProxy.Create().SetName("parent").SetHost("localhost").SetPort(8080).SaveX(ctx)
	input := biz.SunoProxyInput{Name: "child", Protocol: "http", Host: "localhost", Port: 8081, Fallback: "none", UpstreamProxyID: &proxy.ID}
	compete(func(d *Data, i int) error {
		_, err := NewSunoProxyRepo(d).CreateMany(ctx, []biz.SunoProxyInput{input})
		return err
	})
	children := proxy.QueryDownstreamProxies().AllX(ctx)
	if len(children) != 2 {
		t.Fatal("missing downstream proxies")
	}
	if err := db.SunoProxy.DeleteOne(proxy).Exec(ctx); !ent.IsConstraintError(err) {
		t.Fatalf("expected RESTRICT: %v", err)
	}
	compete(func(d *Data, i int) error {
		in := input
		in.Name = fmt.Sprintf("update-%d", i)
		_, err := NewSunoProxyRepo(d).Update(ctx, children[0].ID, in)
		return err
	})
	compete(func(d *Data, i int) error {
		_, err := NewSunoProxyRepo(d).Delete(ctx, []uuid.UUID{proxy.ID, children[i].ID})
		return err
	})
	if db.SunoProxy.Query().CountX(ctx) != 0 {
		t.Fatal("proxies remain")
	}

	db.SunoUsageLog.Create().SetRequestID("req").SetAPIKeyID(uuid.New()).SetAPIKeyName("client").SetOperation("generate").SetEndpoint("endpoint").SetStatus("running").ExecX(ctx)
	compete(func(d *Data, i int) error {
		return NewSunoUsageLogRepo(d).SyncClipByRequestID(ctx, "req", biz.SunoUsageClip{ID: fmt.Sprint(i)}, "model", 1)
	})
	if row := db.SunoUsageLog.Query().OnlyX(ctx); row.Credits != 2 || len(row.Clips) != 2 {
		t.Fatal("lost clip or credit update")
	}

	voice := db.SunoVoice.Create().SetAPIKeyID(uuid.New()).SaveX(ctx)
	account := uuid.New()
	ids := make([]uuid.UUID, 2)
	for i := range ids {
		ids[i] = db.SunoVoiceInstance.Create().SetVoiceID(voice.ID).SetAccountID(account).SetNativePersonaID(fmt.Sprint(i)).SetStatus("unavailable").SetUnavailableReason("test").SaveX(ctx).ID
	}
	compete(func(d *Data, i int) error {
		_, err := NewSunoVoiceRepo(d).RestoreVoiceInstance(ctx, ids[i], "test", time.Now())
		return err
	})
	if db.SunoVoiceInstance.Query().Where(sunovoiceinstance.StatusEQ("ready")).CountX(ctx) != 1 {
		t.Fatal("expected one restored instance")
	}
	if err := db.SunoVoiceInstance.Create().SetVoiceID(voice.ID).SetAccountID(account).SetNativePersonaID("third").Exec(ctx); !ent.IsConstraintError(err) {
		t.Fatalf("partial unique index: %v", err)
	}

	super := db.Role.Create().SetCode("super").SetName("super").SetIsSuper(true).SaveX(ctx)
	for i := range ids {
		ids[i] = db.User.Create().SetEmail(fmt.Sprintf("user%d@example.org", i)).SetPasswordHash("hash").AddRoles(super).SaveX(ctx).ID
	}
	compete(func(d *Data, i int) error {
		status := biz.UserDisabled
		_, err := NewUserRepo(d).Update(ctx, ids[i], biz.UserChanges{Status: &status})
		if errors.Is(err, biz.ErrLastSuperadmin) {
			return nil
		}
		return err
	})
	if super.QueryUsers().Where(user.StatusEQ(biz.UserActive)).CountX(ctx) != 1 {
		t.Fatal("expected one active superadmin")
	}
	checkSQLiteIntegrity(t, pools[0])
}

func TestSQLiteRedisS3Integration(t *testing.T) {
	requireIntegration(t)
	d, cleanup, err := NewData(&conf.Data{
		Database: &conf.Data_Database{Driver: "sqlite", Source: filepath.Join(t.TempDir(), "integration.db"), AutoMigrate: true},
		Redis:    &conf.Data_Redis{Addr: "127.0.0.1:26379", Db: testRedisDB},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	ctx := t.Context()
	if d.db.Role.Query().Where(role.IsSuper(true)).CountX(ctx) != 1 {
		t.Fatal("missing built-in super role")
	}
	if err := d.rdb.Ping(ctx).Err(); err != nil {
		t.Fatal(err)
	}
	backend, err := buildS3Backend(ctx, devObjectStorageConfig(), true)
	if err != nil {
		t.Fatal(err)
	}
	store := &objectStore{staticBackend: backend}
	file := d.db.SunoFile.Create().SetCreatedByKeyID(uuid.New()).SetStatus("ready").SetSource("upload").SetObjectKey("files/" + uuid.NewString()).SaveX(ctx)
	if _, err := store.Put(ctx, file.ObjectKey, strings.NewReader("hello"), 5, "text/plain"); err != nil {
		t.Fatal(err)
	}
	defer store.Delete(ctx, file.ObjectKey)
	info, err := store.Stat(ctx, d.db.SunoFile.GetX(ctx, file.ID).ObjectKey)
	if err != nil || info.Size != 5 {
		t.Fatalf("object: %+v %v", info, err)
	}
}

func TestSunoClipRepoUpdateMediaBackfillsEmptyTitleOnly(t *testing.T) {
	d, cleanup, err := NewData(&conf.Data{
		Database: &conf.Data_Database{
			Driver:      "sqlite",
			Source:      filepath.Join(t.TempDir(), "clip-title.db"),
			AutoMigrate: true,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()

	ctx := t.Context()
	repo := NewSunoClipRepo(d)
	accID := uuid.New()
	keyID := uuid.New()

	// 1. Empty title is backfilled when UpdateMedia marks ready.
	if err := repo.UpsertSubmitted(ctx, &biz.SunoClip{
		ClipID:         "c-empty-title",
		AccountID:      accID,
		APIKeyID:       keyID,
		Operation:      "generate",
		UpstreamStatus: biz.ClipUpstreamComplete,
		MediaStatus:    biz.ClipMediaProcessing,
		Title:          "",
	}); err != nil {
		t.Fatal(err)
	}
	ready := biz.ClipMediaReady
	backfilled := "  Auto Generated Title  "
	updated, applied, err := repo.UpdateMedia(ctx, "c-empty-title", biz.SunoClipMediaUpdate{
		MediaStatus: &ready,
		Title:       &backfilled,
	})
	if err != nil || !applied || updated == nil || updated.Title != "Auto Generated Title" {
		t.Fatalf("UpdateMedia empty title = (%+v, applied=%v, err=%v); want applied with Auto Generated Title", updated, applied, err)
	}

	// 2. Existing non-empty title is never overwritten by UpdateMedia.
	if err := repo.UpsertSubmitted(ctx, &biz.SunoClip{
		ClipID:         "c-keep-title",
		AccountID:      accID,
		APIKeyID:       keyID,
		Operation:      "generate",
		UpstreamStatus: biz.ClipUpstreamComplete,
		MediaStatus:    biz.ClipMediaProcessing,
		Title:          "Existing Title",
	}); err != nil {
		t.Fatal(err)
	}
	other := "Different Title"
	updated2, applied2, err := repo.UpdateMedia(ctx, "c-keep-title", biz.SunoClipMediaUpdate{
		MediaStatus: &ready,
		Title:       &other,
	})
	if err != nil || !applied2 || updated2 == nil || updated2.Title != "Existing Title" {
		t.Fatalf("UpdateMedia existing title = (%+v, applied=%v, err=%v); want Existing Title preserved", updated2, applied2, err)
	}
}
