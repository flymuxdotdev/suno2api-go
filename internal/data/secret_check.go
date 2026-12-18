package data

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/backgroundjob"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/sunoaccount"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/sunoproxy"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/user"
)

var encryptedSettingFields = []string{
	"client_secret_sealed",
	"smtp_password_box",
	"secret_key_box",
	"client_key_box",
	"api_key_box",
}

// HasEncryptedSecrets reports whether the database already stores any
// ciphertext encrypted under auth.secret_key (in system_settings,
// suno_accounts, suno_proxies, users.totp_secret_encrypted, or pending/stored
// email:send background_jobs payloads). Used to prevent auto-generating a
// brand-new secret.key against an existing database whose original key is missing.
func (d *Data) HasEncryptedSecrets(ctx context.Context) (bool, error) {
	if d == nil || d.db == nil {
		return false, nil
	}
	hasAcc, err := d.db.SunoAccount.Query().
		Where(sunoaccount.CredentialsEncryptedNEQ("")).
		Exist(ctx)
	if err != nil {
		return false, err
	}
	if hasAcc {
		return true, nil
	}
	hasProxy, err := d.db.SunoProxy.Query().
		Where(sunoproxy.PasswordEncryptedNotNil(), sunoproxy.PasswordEncryptedNEQ("")).
		Exist(ctx)
	if err != nil {
		return false, err
	}
	if hasProxy {
		return true, nil
	}
	hasTOTP, err := d.db.User.Query().
		Where(user.TotpSecretEncryptedNotNil(), user.TotpSecretEncryptedNEQ("")).
		Exist(ctx)
	if err != nil {
		return false, err
	}
	if hasTOTP {
		return true, nil
	}
	mailJobs, err := d.db.BackgroundJob.Query().
		Where(backgroundjob.TypeEQ(biz.TaskSendEmail)).
		Select(backgroundjob.FieldPayload).
		All(ctx)
	if err != nil {
		return false, err
	}
	for _, job := range mailJobs {
		if len(job.Payload) > 0 {
			return true, nil
		}
	}
	rows, err := d.db.SystemSetting.Query().All(ctx)
	if err != nil {
		return false, err
	}
	for _, row := range rows {
		var obj map[string]any
		if json.Unmarshal(row.Value, &obj) != nil {
			continue
		}
		for _, field := range encryptedSettingFields {
			if raw, ok := obj[field].(string); ok && strings.TrimSpace(raw) != "" {
				return true, nil
			}
		}
	}
	return false, nil
}

// Dialect returns the active Ent database dialect ("sqlite3" or "postgres").
func (d *Data) Dialect() string {
	if d == nil {
		return ""
	}
	return d.dialect
}
