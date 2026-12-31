package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/conf"
	"github.com/flymuxdotdev/suno2api-go/internal/data"
	"github.com/flymuxdotdev/suno2api-go/internal/pkg/filelock"
	"github.com/flymuxdotdev/suno2api-go/internal/pkg/secure"
	"github.com/google/uuid"
)

type memSettingRepo struct {
	mu   sync.Mutex
	data map[string][]byte
}

func newMemSettingRepo() *memSettingRepo {
	return &memSettingRepo{data: map[string][]byte{}}
}

func (r *memSettingRepo) Load(_ context.Context, key string, v any) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	raw, ok := r.data[key]
	if !ok {
		return false, nil
	}
	return true, json.Unmarshal(raw, v)
}

func (r *memSettingRepo) Save(_ context.Context, key string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.data[key] = raw
	return nil
}

func TestResolveAuthSecretExplicitDoesNotTouchDiskOrMarker(t *testing.T) {
	settings := newMemSettingRepo()
	unwritable := filepath.Join(t.TempDir(), "does-not-exist", "secret.key")
	explicitKey := strings.Repeat("e", 40)

	resolved, src, err := resolveAndVerifyAuthSecret(context.Background(), &conf.Auth{
		SecretKey:     explicitKey,
		SecretKeyFile: unwritable,
	}, settings, func(context.Context) (bool, error) { return true, nil })
	if err != nil {
		t.Fatalf("resolveAndVerifyAuthSecret explicit: %v", err)
	}
	if src != "explicit" || resolved.GetSecretKey() != explicitKey {
		t.Fatalf("got src=%q key=%q", src, resolved.GetSecretKey())
	}
	if _, err := os.Stat(unwritable); !os.IsNotExist(err) {
		t.Fatalf("explicit secret must not create secret_key_file: err=%v", err)
	}
	if _, ok := settings.data[autoSecretKeySettingKey]; ok {
		t.Fatal("explicit secret must not register auto-key DB marker")
	}
}

func TestResolveAuthSecretEmptyKeyAndEmptyFileFails(t *testing.T) {
	if _, _, err := resolveAndVerifyAuthSecret(context.Background(), &conf.Auth{}, newMemSettingRepo(), nil); err == nil {
		t.Fatal("expected error when both secret_key and secret_key_file are empty")
	}
}

func TestResolveAuthSecretAutoGeneratePersistReloadAndVerify(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "nested", "secret.key")
	settings := newMemSettingRepo()
	noEnc := func(context.Context) (bool, error) { return false, nil }

	// 1. First startup generates key (0600), creates parent dir (0700), writes marker.
	first, src, err := resolveAndVerifyAuthSecret(ctx, &conf.Auth{SecretKeyFile: keyPath}, settings, noEnc)
	if err != nil {
		t.Fatalf("first resolve: %v", err)
	}
	if src != keyPath || len(first.GetSecretKey()) < 32 {
		t.Fatalf("first resolved src=%q len=%d", src, len(first.GetSecretKey()))
	}
	if runtime.GOOS != "windows" {
		if info, err := os.Stat(keyPath); err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("key file mode = %v, err=%v; want 0600", info.Mode().Perm(), err)
		}
		if dinfo, err := os.Stat(filepath.Dir(keyPath)); err != nil || dinfo.Mode().Perm() != 0o700 {
			t.Fatalf("parent dir mode = %v, err=%v; want 0700", dinfo.Mode().Perm(), err)
		}
	}
	if _, ok := settings.data[autoSecretKeySettingKey]; !ok {
		t.Fatal("expected auto_secret_key_check marker saved in DB")
	}

	// 2. Second startup reloads identical key and passes DB verification.
	second, _, err := resolveAndVerifyAuthSecret(ctx, &conf.Auth{SecretKeyFile: keyPath}, settings, noEnc)
	if err != nil {
		t.Fatalf("second resolve: %v", err)
	}
	if second.GetSecretKey() != first.GetSecretKey() {
		t.Fatal("reloaded key differs from generated key")
	}

	// 3. Mismatched key file is rejected against DB marker.
	otherKeyPath := filepath.Join(dir, "other.key")
	if err := os.WriteFile(otherKeyPath, []byte(strings.Repeat("x", 43)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := resolveAndVerifyAuthSecret(ctx, &conf.Auth{SecretKeyFile: otherKeyPath}, settings, noEnc); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("mismatched key err = %v; want mismatch error", err)
	}

	// 4. Missing key file when DB already has auto-key marker fails and does NOT create a new file.
	missingPath := filepath.Join(dir, "missing.key")
	if _, _, err := resolveAndVerifyAuthSecret(ctx, &conf.Auth{SecretKeyFile: missingPath}, settings, noEnc); err == nil || !strings.Contains(err.Error(), "AUTH_SECRET_KEY") {
		t.Fatalf("missing key with marker err = %v; want recovery hint", err)
	}
	if _, err := os.Lstat(missingPath); !os.IsNotExist(err) {
		t.Fatalf("must not create new secret.key when DB marker already exists: err=%v", err)
	}
}

func TestResolveAuthSecretRefusesNewKeyWhenDBHasPreExistingSecrets(t *testing.T) {
	ctx := context.Background()
	keyPath := filepath.Join(t.TempDir(), "secret.key")
	settings := newMemSettingRepo()
	hasEnc := func(context.Context) (bool, error) { return true, nil }

	_, _, err := resolveAndVerifyAuthSecret(ctx, &conf.Auth{SecretKeyFile: keyPath}, settings, hasEnc)
	if err == nil || !strings.Contains(err.Error(), "already contains encrypted") {
		t.Fatalf("err = %v; want refusal for existing encrypted DB", err)
	}
	if _, statErr := os.Lstat(keyPath); !os.IsNotExist(statErr) {
		t.Fatalf("must not write secret.key for existing encrypted DB: statErr=%v", statErr)
	}
}

func TestResolveAuthSecretRejectsSymlinkAndCorruptFilesWithoutOverwriting(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	settings := newMemSettingRepo()
	noEnc := func(context.Context) (bool, error) { return false, nil }

	// Corrupted short file must be refused and left untouched.
	corruptPath := filepath.Join(dir, "corrupt.key")
	if err := os.WriteFile(corruptPath, []byte("too-short"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := resolveAndVerifyAuthSecret(ctx, &conf.Auth{SecretKeyFile: corruptPath}, settings, noEnc); err == nil {
		t.Fatal("expected error for corrupted short secret.key")
	}
	after, err := os.ReadFile(corruptPath)
	if err != nil || string(after) != "too-short" {
		t.Fatalf("corrupt file was modified: %q, %v", string(after), err)
	}

	// Symlink must be refused.
	if runtime.GOOS != "windows" {
		target := filepath.Join(dir, "real.key")
		if err := os.WriteFile(target, []byte(strings.Repeat("a", 43)+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(dir, "link.key")
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		if _, _, err := resolveAndVerifyAuthSecret(ctx, &conf.Auth{SecretKeyFile: link}, settings, noEnc); err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Fatalf("symlink err = %v; want symlink refusal", err)
		}
	}
}

func TestResolveAuthSecretConcurrentCreationConverges(t *testing.T) {
	ctx := context.Background()
	keyPath := filepath.Join(t.TempDir(), "concurrent", "secret.key")
	settings := newMemSettingRepo()
	noEnc := func(context.Context) (bool, error) { return false, nil }

	const workers = 8
	keys := make([]string, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(idx int) {
			defer wg.Done()
			res, _, err := resolveAndVerifyAuthSecret(ctx, &conf.Auth{SecretKeyFile: keyPath}, settings, noEnc)
			errs[idx] = err
			if res != nil {
				keys[idx] = res.GetSecretKey()
			}
		}(i)
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("worker %d failed: %v", i, err)
		}
		if keys[i] == "" || keys[i] != keys[0] {
			t.Fatalf("worker %d got key %q; want %q", i, keys[i], keys[0])
		}
	}
}

// Simulates two processes starting concurrently on a fresh dir: Process A holds
// the file lock, writes secret.key and registers the DB marker while Process B
// already observed ErrNotExist and waits for the lock. Process B must re-check
// under the lock and adopt Process A's key without falsely reporting a missing key.
func TestResolveAuthSecretConcurrentFirstStartDoesNotFalseError(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "secret.key")
	lockPath := keyPath + ".lock"
	settings := newMemSettingRepo()
	noEnc := func(context.Context) (bool, error) { return false, nil }

	// Hold the lock as Peer A before Peer B starts.
	lockA, err := filelock.Acquire(ctx, lockPath)
	if err != nil {
		t.Fatalf("acquire peer A lock: %v", err)
	}

	type result struct {
		key string
		err error
	}
	peerB := make(chan result, 1)
	go func() {
		res, _, rerr := resolveAndVerifyAuthSecret(ctx, &conf.Auth{SecretKeyFile: keyPath}, settings, noEnc)
		var k string
		if res != nil {
			k = res.GetSecretKey()
		}
		peerB <- result{key: k, err: rerr}
	}()

	// Peer A publishes secret.key and writes the DB marker while holding the lock.
	keyA, err := generateAutoSecretKey()
	if err != nil {
		_ = lockA.Close()
		t.Fatal(err)
	}
	if err := writeSecretKeyAtomically(keyPath, keyA); err != nil {
		_ = lockA.Close()
		t.Fatal(err)
	}
	if err := verifyOrRegisterAutoKeyMarker(ctx, keyPath, keyA, settings, noEnc, true); err != nil {
		_ = lockA.Close()
		t.Fatal(err)
	}
	_ = lockA.Close()

	gotB := <-peerB
	if gotB.err != nil {
		t.Fatalf("peer B failed during concurrent first start: %v", gotB.err)
	}
	if gotB.key != keyA {
		t.Fatalf("peer B got key %q; want peer A key %q", gotB.key, keyA)
	}
}

func TestResolveAuthSecretRefusesNewKeyWithPendingSealedMailJobOrTOTP(t *testing.T) {
	ctx := context.Background()

	t.Run("pending email:send background job", func(t *testing.T) {
		dir := t.TempDir()
		dbPath := filepath.Join(dir, "mail.db")
		d, cleanup, err := data.NewData(&conf.Data{
			Database: &conf.Data_Database{Driver: "sqlite", Source: dbPath, AutoMigrate: true},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer cleanup()

		mailBox, err := biz.NewMailBox(&conf.Auth{SecretKey: strings.Repeat("m", 32)})
		if err != nil {
			t.Fatal(err)
		}
		if err := data.NewMailQueue(d, mailBox).EnqueueEmail(ctx, &biz.Email{
			To:      []string{"u@example.com"},
			Subject: "Verify",
			HTML:    "<p>hello</p>",
		}); err != nil {
			t.Fatalf("EnqueueEmail: %v", err)
		}

		has, err := d.HasEncryptedSecrets(ctx)
		if err != nil || !has {
			t.Fatalf("HasEncryptedSecrets with email:send job = (%v, %v); want (true, nil)", has, err)
		}

		keyPath := filepath.Join(dir, "secret.key")
		_, _, err = resolveAndVerifyAuthSecret(ctx, &conf.Auth{SecretKeyFile: keyPath}, data.NewSettingRepo(d), d.HasEncryptedSecrets)
		if err == nil || !strings.Contains(err.Error(), "already contains encrypted") {
			t.Fatalf("resolve with pending email:send = %v; want refusal", err)
		}
		if _, statErr := os.Lstat(keyPath); !os.IsNotExist(statErr) {
			t.Fatalf("must not create secret.key when pending sealed email job exists: %v", statErr)
		}
	})

	t.Run("user with totp_secret_encrypted", func(t *testing.T) {
		dir := t.TempDir()
		dbPath := filepath.Join(dir, "totp.db")
		d, cleanup, err := data.NewData(&conf.Data{
			Database: &conf.Data_Database{Driver: "sqlite", Source: dbPath, AutoMigrate: true},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer cleanup()

		box, err := secure.NewBox(strings.Repeat("t", 32), "suno2api:settings")
		if err != nil {
			t.Fatal(err)
		}
		u, err := data.NewUserRepo(d).Create(ctx, &biz.User{
			ID:           uuid.New(),
			Email:        "totp@example.com",
			PasswordHash: "hash",
			DisplayName:  "TOTP",
			Status:       "active",
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
		// Seed legacy totp_secret_encrypted directly on the SQLite DB.
		sqlDB, err := data.OpenDB(&conf.Data_Database{Driver: "sqlite", Source: dbPath})
		if err != nil {
			t.Fatal(err)
		}
		defer sqlDB.Close()
		if _, err := sqlDB.ExecContext(ctx, `UPDATE users SET totp_secret_encrypted = ? WHERE id = ?`, box.Seal("JBSWY3DPEHPK3PXP"), u.ID.String()); err != nil {
			t.Fatalf("seed totp_secret_encrypted: %v", err)
		}

		has, err := d.HasEncryptedSecrets(ctx)
		if err != nil || !has {
			t.Fatalf("HasEncryptedSecrets with totp_secret_encrypted = (%v, %v); want (true, nil)", has, err)
		}

		keyPath := filepath.Join(dir, "secret.key")
		_, _, err = resolveAndVerifyAuthSecret(ctx, &conf.Auth{SecretKeyFile: keyPath}, data.NewSettingRepo(d), d.HasEncryptedSecrets)
		if err == nil || !strings.Contains(err.Error(), "already contains encrypted") {
			t.Fatalf("resolve with totp_secret_encrypted = %v; want refusal", err)
		}
		if _, statErr := os.Lstat(keyPath); !os.IsNotExist(statErr) {
			t.Fatalf("must not create secret.key when totp_secret_encrypted exists: %v", statErr)
		}
	})
}
