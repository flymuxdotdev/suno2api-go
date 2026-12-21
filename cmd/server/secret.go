package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/conf"
	"github.com/flymuxdotdev/suno2api-go/internal/pkg/filelock"
	"github.com/flymuxdotdev/suno2api-go/internal/pkg/secure"

	"github.com/go-kratos/kratos/v3/log"
	"google.golang.org/protobuf/proto"
)

const (
	autoSecretKeySettingKey   = "auto_secret_key_check"
	autoSecretKeyCheckPurpose = "suno2api:auto-secret-key-check:v1"
	autoSecretKeyCheckValue   = "suno2api-auto-key-v1"
	autoSecretKeyMaxBytes     = 4096
	autoSecretKeyLockTimeout  = 30 * time.Second
)

type autoSecretKeyMarker struct {
	Version    int    `json:"version"`
	Ciphertext string `json:"ciphertext"`
}

// resolveAndVerifyAuthSecret resolves auth.secret_key for server startup.
//
//   - When auth.secret_key is explicitly set, it is returned unchanged without
//     touching auth.secret_key_file or writing any DB verification marker
//     (preserving read-only container and multi-replica deployments).
//   - When auth.secret_key is empty, auth.secret_key_file is used (never a
//     hardcoded path). If missing, a 32-byte random key (RawURL Base64) is
//     atomically persisted under a cross-process file lock only after verifying
//     the database has neither an existing auto-key marker nor pre-existing
//     encrypted secrets. Symlinks, corrupted, or unreadable files are refused
//     and never silently overwritten.
func resolveAndVerifyAuthSecret(
	ctx context.Context,
	auth *conf.Auth,
	settings biz.SettingRepo,
	hasEncrypted func(context.Context) (bool, error),
) (*conf.Auth, string, error) {
	resolved := &conf.Auth{}
	if auth != nil {
		resolved = proto.Clone(auth).(*conf.Auth)
	}
	if resolved.GetSecretKey() != "" {
		return resolved, "explicit", nil
	}

	keyFile := strings.TrimSpace(resolved.GetSecretKeyFile())
	if keyFile == "" {
		return nil, "", errors.New("auth.secret_key is empty and auth.secret_key_file is not configured (set SUNO2API_AUTH_SECRET_KEY or auth.secret_key_file)")
	}
	absPath, err := filepath.Abs(keyFile)
	if err != nil {
		return nil, "", fmt.Errorf("resolve auth.secret_key_file %q: %w", keyFile, err)
	}

	// Fast path: if the key file already exists, read and validate it without
	// requiring the parent directory to be writable.
	if key, ok, err := tryLoadExistingSecretKey(ctx, absPath, settings, hasEncrypted); err != nil {
		return nil, "", err
	} else if ok {
		resolved.SecretKey = key
		return resolved, absPath, nil
	}

	// Acquire the cross-process lock BEFORE inspecting the DB auto-key marker
	// for a missing file, so a concurrent first-start peer that creates
	// secret.key and writes the marker never causes this process to falsely
	// report a missing key file.
	if err := os.MkdirAll(filepath.Dir(absPath), 0o700); err != nil {
		if dbErr := ensureDatabaseAllowsNewAutoKey(ctx, absPath, settings, hasEncrypted); dbErr != nil {
			return nil, "", dbErr
		}
		return nil, "", fmt.Errorf("create directory for auth.secret_key_file %q: %w", absPath, err)
	}

	lockCtx, cancel := context.WithTimeout(ctx, autoSecretKeyLockTimeout)
	defer cancel()
	lock, err := filelock.Acquire(lockCtx, absPath+".lock")
	if err != nil {
		if dbErr := ensureDatabaseAllowsNewAutoKey(ctx, absPath, settings, hasEncrypted); dbErr != nil {
			return nil, "", dbErr
		}
		return nil, "", fmt.Errorf("lock auth.secret_key_file %q: %w", absPath, err)
	}
	defer func() { _ = lock.Close() }()

	// Double-check under the lock: a peer may have created secret.key while we waited.
	if key, ok, err := tryLoadExistingSecretKey(ctx, absPath, settings, hasEncrypted); err != nil {
		return nil, "", err
	} else if ok {
		resolved.SecretKey = key
		return resolved, absPath, nil
	}

	// Only after confirming secret.key still does not exist under the lock,
	// check the DB before writing any file on disk.
	if err := ensureDatabaseAllowsNewAutoKey(ctx, absPath, settings, hasEncrypted); err != nil {
		return nil, "", err
	}

	key, err := generateAutoSecretKey()
	if err != nil {
		return nil, "", fmt.Errorf("generate auth secret key: %w", err)
	}
	if err := writeSecretKeyAtomically(absPath, key); err != nil {
		return nil, "", err
	}
	if err := verifyOrRegisterAutoKeyMarker(ctx, absPath, key, settings, hasEncrypted, true); err != nil {
		return nil, "", err
	}
	log.Info("generated persistent auth secret key", "path", absPath)
	resolved.SecretKey = key
	return resolved, absPath, nil
}

func tryLoadExistingSecretKey(
	ctx context.Context,
	absPath string,
	settings biz.SettingRepo,
	hasEncrypted func(context.Context) (bool, error),
) (string, bool, error) {
	info, err := os.Lstat(absPath)
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("inspect auth.secret_key_file %q: %w", absPath, err)
	}
	key, err := readValidatedSecretKeyFile(absPath, info)
	if err != nil {
		return "", false, err
	}
	if err := verifyOrRegisterAutoKeyMarker(ctx, absPath, key, settings, hasEncrypted, false); err != nil {
		return "", false, err
	}
	return key, true, nil
}

func generateAutoSecretKey() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func readValidatedSecretKeyFile(path string, linfo os.FileInfo) (string, error) {
	if linfo.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("auth.secret_key_file %q must not be a symlink", path)
	}
	if !linfo.Mode().IsRegular() {
		return "", fmt.Errorf("auth.secret_key_file %q must be a regular file", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("read auth.secret_key_file %q: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, autoSecretKeyMaxBytes+1))
	if err != nil {
		return "", fmt.Errorf("read auth.secret_key_file %q: %w", path, err)
	}
	if len(data) > autoSecretKeyMaxBytes {
		return "", fmt.Errorf("auth.secret_key_file %q is corrupted (exceeds %d bytes)", path, autoSecretKeyMaxBytes)
	}
	key := strings.TrimSpace(string(data))
	if len(key) < secure.MinSecretKeyLen {
		return "", fmt.Errorf("auth.secret_key_file %q is corrupted or shorter than %d bytes; restore a valid backup or set SUNO2API_AUTH_SECRET_KEY", path, secure.MinSecretKeyLen)
	}
	if _, err := secure.NewBox(key, autoSecretKeyCheckPurpose); err != nil {
		return "", fmt.Errorf("auth.secret_key_file %q is invalid: %w", path, err)
	}
	return key, nil
}

func writeSecretKeyAtomically(absPath, key string) error {
	f, err := os.CreateTemp(filepath.Dir(absPath), ".secret.key.tmp-*")
	if err != nil {
		return fmt.Errorf("create temp secret key file: %w", err)
	}
	tmpPath := f.Name()
	cleanup := func() { _ = os.Remove(tmpPath) }
	if _, err := f.WriteString(key + "\n"); err != nil {
		_ = f.Close()
		cleanup()
		return fmt.Errorf("write temp secret key file: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		cleanup()
		return fmt.Errorf("sync temp secret key file: %w", err)
	}
	if err := f.Close(); err != nil {
		cleanup()
		return fmt.Errorf("close temp secret key file: %w", err)
	}
	if err := os.Rename(tmpPath, absPath); err != nil {
		cleanup()
		return fmt.Errorf("publish auth.secret_key_file %q: %w", absPath, err)
	}
	return nil
}

func ensureDatabaseAllowsNewAutoKey(
	ctx context.Context,
	absPath string,
	settings biz.SettingRepo,
	hasEncrypted func(context.Context) (bool, error),
) error {
	if settings != nil {
		var marker autoSecretKeyMarker
		found, err := settings.Load(ctx, autoSecretKeySettingKey, &marker)
		if err != nil {
			return fmt.Errorf("read auto secret key marker: %w", err)
		}
		if found && strings.TrimSpace(marker.Ciphertext) != "" {
			return fmt.Errorf("auth.secret_key_file %q is missing, but this database was initialized with an auto-generated secret key; restore your secret.key backup or set SUNO2API_AUTH_SECRET_KEY", absPath)
		}
	}
	if hasEncrypted != nil {
		exists, err := hasEncrypted(ctx)
		if err != nil {
			return fmt.Errorf("inspect database encrypted settings: %w", err)
		}
		if exists {
			return fmt.Errorf("auth.secret_key_file %q is missing, but this database already contains encrypted settings or credentials; restore your original secret key or set SUNO2API_AUTH_SECRET_KEY", absPath)
		}
	}
	return nil
}

func verifyOrRegisterAutoKeyMarker(
	ctx context.Context,
	absPath, key string,
	settings biz.SettingRepo,
	hasEncrypted func(context.Context) (bool, error),
	justCreated bool,
) error {
	if settings == nil {
		return nil
	}
	box, err := secure.NewBox(key, autoSecretKeyCheckPurpose)
	if err != nil {
		return fmt.Errorf("init auto secret key verifier: %w", err)
	}
	var marker autoSecretKeyMarker
	found, err := settings.Load(ctx, autoSecretKeySettingKey, &marker)
	if err != nil {
		return fmt.Errorf("load auto secret key marker: %w", err)
	}
	if found && strings.TrimSpace(marker.Ciphertext) != "" {
		plain, oerr := box.Open(marker.Ciphertext)
		if oerr != nil || plain != autoSecretKeyCheckValue {
			return fmt.Errorf("auth secret key in %q does not match this database; restore your original secret.key backup or set SUNO2API_AUTH_SECRET_KEY", absPath)
		}
		return nil
	}
	if !justCreated && hasEncrypted != nil {
		exists, herr := hasEncrypted(ctx)
		if herr != nil {
			return fmt.Errorf("inspect database encrypted settings: %w", herr)
		}
		if exists {
			return errors.New("database already contains encrypted settings without an auto-key marker; verify your key and set SUNO2API_AUTH_SECRET_KEY explicitly")
		}
	}
	return settings.Save(ctx, autoSecretKeySettingKey, autoSecretKeyMarker{
		Version:    1,
		Ciphertext: box.Seal(autoSecretKeyCheckValue),
	})
}
