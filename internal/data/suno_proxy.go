package data

import (
	"context"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/schema"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/sunoaccount"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/sunoproxy"

	"entgo.io/ent/dialect/sql"
	"github.com/google/uuid"
)

type sunoProxyRepo struct {
	data *Data
}

// NewSunoProxyRepo creates a biz.SunoProxyRepo backed by PostgreSQL (ent).
func NewSunoProxyRepo(d *Data) biz.SunoProxyRepo {
	return &sunoProxyRepo{data: d}
}

func (r *sunoProxyRepo) List(ctx context.Context) ([]*biz.SunoProxy, error) {
	rows, err := r.data.db.SunoProxy.Query().
		Order(sunoproxy.ByCreatedAt(sql.OrderDesc()), sunoproxy.ByID(sql.OrderDesc())).
		All(ctx)
	if err != nil {
		return nil, err
	}
	counts, err := r.accountCounts(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*biz.SunoProxy, len(rows))
	for i, row := range rows {
		p := sunoProxyToBiz(row)
		p.AccountCount = counts[row.ID]
		out[i] = p
	}
	return out, nil
}

func (r *sunoProxyRepo) Get(ctx context.Context, id uuid.UUID) (*biz.SunoProxy, error) {
	row, err := r.data.db.SunoProxy.Get(ctx, id)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, biz.ErrSunoProxyNotFound
		}
		return nil, err
	}
	p := sunoProxyToBiz(row)
	if count, cerr := r.data.db.SunoAccount.Query().Where(sunoaccount.ProxyIDEQ(id)).Count(ctx); cerr == nil {
		p.AccountCount = count
	}
	return p, nil
}

func (r *sunoProxyRepo) ListAccounts(ctx context.Context, id uuid.UUID) ([]*biz.SunoProxyAccountRef, error) {
	exists, err := r.data.db.SunoProxy.Query().Where(sunoproxy.IDEQ(id)).Exist(ctx)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, biz.ErrSunoProxyNotFound
	}
	rows, err := r.data.db.SunoAccount.Query().
		Where(sunoaccount.ProxyIDEQ(id)).
		Order(sunoaccount.ByPosition(sql.OrderAsc()), sunoaccount.ByCreatedAt(sql.OrderDesc())).
		All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*biz.SunoProxyAccountRef, len(rows))
	for i, row := range rows {
		out[i] = &biz.SunoProxyAccountRef{
			ID:       row.ID,
			Name:     row.Name,
			AuthType: row.AuthType,
			Status:   row.Status,
			Note:     row.Note,
		}
	}
	return out, nil
}

func (r *sunoProxyRepo) CreateMany(ctx context.Context, inputs []biz.SunoProxyInput) (int, error) {
	tx, err := r.data.db.Tx(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	for _, in := range inputs {
		if in.BackupProxyID != nil {
			exists, err := tx.SunoProxy.Query().Where(sunoproxy.IDEQ(*in.BackupProxyID)).Exist(ctx)
			if err != nil {
				return 0, err
			}
			if !exists {
				return 0, biz.ErrSunoProxyNotFound
			}
		}
		b := tx.SunoProxy.Create().
			SetName(in.Name).
			SetProtocol(in.Protocol).
			SetHost(in.Host).
			SetPort(in.Port).
			SetStatus(biz.SunoProxyStatusActive).
			SetNillableMaxAccounts(in.MaxAccounts).
			SetNillableExpiresAt(in.ExpiresAt).
			SetFallback(in.Fallback).
			SetNillableBackupProxyID(in.BackupProxyID).
			SetNote(in.Note)
		if in.Username != "" {
			b.SetUsername(in.Username)
		}
		if in.PasswordEncrypted != nil && *in.PasswordEncrypted != "" {
			b.SetPasswordEncrypted(*in.PasswordEncrypted)
		}
		if _, err := b.Save(ctx); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return len(inputs), nil
}

func (r *sunoProxyRepo) Update(ctx context.Context, id uuid.UUID, in biz.SunoProxyInput) (*biz.SunoProxy, error) {
	if in.BackupProxyID != nil {
		exists, err := r.data.db.SunoProxy.Query().Where(sunoproxy.IDEQ(*in.BackupProxyID)).Exist(ctx)
		if err != nil {
			return nil, err
		}
		if !exists {
			return nil, biz.ErrSunoProxyNotFound
		}
	}

	b := r.data.db.SunoProxy.UpdateOneID(id).
		SetName(in.Name).
		SetProtocol(in.Protocol).
		SetHost(in.Host).
		SetPort(in.Port).
		SetFallback(in.Fallback).
		SetNote(in.Note)

	if in.Username != "" {
		b.SetUsername(in.Username)
	} else {
		b.ClearUsername()
	}
	if in.PasswordEncrypted != nil {
		if *in.PasswordEncrypted == "" {
			b.ClearPasswordEncrypted()
		} else {
			b.SetPasswordEncrypted(*in.PasswordEncrypted)
		}
	}
	if in.MaxAccounts != nil {
		b.SetMaxAccounts(*in.MaxAccounts)
	} else {
		b.ClearMaxAccounts()
	}
	if in.ExpiresAt != nil {
		b.SetExpiresAt(*in.ExpiresAt)
		// If extending a previously expired proxy into the future, re-activate it.
		if in.ExpiresAt.After(time.Now()) {
			if existing, err := r.data.db.SunoProxy.Get(ctx, id); err == nil && existing.Status == biz.SunoProxyStatusExpired {
				b.SetStatus(biz.SunoProxyStatusActive)
			}
		}
	} else {
		b.ClearExpiresAt()
	}
	if in.BackupProxyID != nil {
		b.SetBackupProxyID(*in.BackupProxyID)
	} else {
		b.ClearBackupProxyID()
	}

	row, err := b.Save(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, biz.ErrSunoProxyNotFound
		}
		return nil, err
	}
	p := sunoProxyToBiz(row)
	if count, cerr := r.data.db.SunoAccount.Query().Where(sunoaccount.ProxyIDEQ(id)).Count(ctx); cerr == nil {
		p.AccountCount = count
	}
	return p, nil
}

func (r *sunoProxyRepo) Delete(ctx context.Context, ids []uuid.UUID) (*biz.SunoProxyDeleteResult, error) {
	tx, err := r.data.db.Tx(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	res := &biz.SunoProxyDeleteResult{}
	for _, id := range ids {
		bound, err := tx.SunoAccount.Query().Where(sunoaccount.ProxyIDEQ(id)).Exist(ctx)
		if err != nil {
			return nil, err
		}
		referencedAsBackup, err := tx.SunoProxy.Query().Where(sunoproxy.BackupProxyIDEQ(id)).Exist(ctx)
		if err != nil {
			return nil, err
		}
		if bound || referencedAsBackup {
			res.Skipped++
			continue
		}
		if err := tx.SunoProxy.DeleteOneID(id).Exec(ctx); err != nil {
			if ent.IsNotFound(err) {
				continue
			}
			return nil, err
		}
		res.Deleted++
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return res, nil
}

func (r *sunoProxyRepo) SetStatus(ctx context.Context, ids []uuid.UUID, status string) error {
	return r.data.db.SunoProxy.Update().
		Where(sunoproxy.IDIn(ids...)).
		SetStatus(status).
		Exec(ctx)
}

func (r *sunoProxyRepo) SaveCheck(ctx context.Context, id uuid.UUID, check *biz.SunoProxyCheck) (*biz.SunoProxy, error) {
	var jc *schema.ProxyCheckJSON
	if check != nil {
		jc = &schema.ProxyCheckJSON{
			OK:        check.OK,
			LatencyMs: check.LatencyMs,
			ExitIP:    check.ExitIP,
			Country:   check.Country,
			City:      check.City,
			Suno:      check.Suno,
			Error:     check.Error,
			CheckedAt: check.CheckedAt,
		}
	}
	row, err := r.data.db.SunoProxy.UpdateOneID(id).
		SetLastCheck(jc).
		Save(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, biz.ErrSunoProxyNotFound
		}
		return nil, err
	}
	p := sunoProxyToBiz(row)
	if count, cerr := r.data.db.SunoAccount.Query().Where(sunoaccount.ProxyIDEQ(id)).Count(ctx); cerr == nil {
		p.AccountCount = count
	}
	return p, nil
}

func (r *sunoProxyRepo) SweepExpired(ctx context.Context, now time.Time) (int, error) {
	tx, err := r.data.db.Tx(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	expired, err := tx.SunoProxy.Query().
		Where(
			sunoproxy.StatusEQ(biz.SunoProxyStatusActive),
			sunoproxy.ExpiresAtNotNil(),
			sunoproxy.ExpiresAtLTE(now),
		).
		All(ctx)
	if err != nil {
		return 0, err
	}
	if len(expired) == 0 {
		return 0, nil
	}

	for _, p := range expired {
		if err := tx.SunoProxy.UpdateOneID(p.ID).
			SetStatus(biz.SunoProxyStatusExpired).
			Exec(ctx); err != nil {
			return 0, err
		}
		switch p.Fallback {
		case biz.SunoProxyFallbackDirect:
			if err := tx.SunoAccount.Update().
				Where(sunoaccount.ProxyIDEQ(p.ID)).
				ClearProxyID().
				Exec(ctx); err != nil {
				return 0, err
			}
		case biz.SunoProxyFallbackBackup:
			if p.BackupProxyID == nil {
				continue
			}
			backup, err := tx.SunoProxy.Get(ctx, *p.BackupProxyID)
			if err != nil || backup.Status != biz.SunoProxyStatusActive {
				continue
			}
			if backup.ExpiresAt != nil && !backup.ExpiresAt.After(now) {
				continue
			}
			if backup.MaxAccounts != nil {
				currentCount, err := tx.SunoAccount.Query().
					Where(sunoaccount.ProxyIDEQ(backup.ID)).
					Count(ctx)
				if err != nil {
					return 0, err
				}
				available := *backup.MaxAccounts - currentCount
				if available <= 0 {
					continue
				}
				toMove, err := tx.SunoAccount.Query().
					Where(sunoaccount.ProxyIDEQ(p.ID)).
					Order(
						sunoaccount.ByPosition(sql.OrderAsc()),
						sunoaccount.ByCreatedAt(sql.OrderAsc()),
						sunoaccount.ByID(sql.OrderAsc()),
					).
					Limit(available).
					IDs(ctx)
				if err != nil {
					return 0, err
				}
				if len(toMove) == 0 {
					continue
				}
				if err := tx.SunoAccount.Update().
					Where(sunoaccount.IDIn(toMove...)).
					SetProxyID(backup.ID).
					Exec(ctx); err != nil {
					return 0, err
				}
				continue
			}
			if err := tx.SunoAccount.Update().
				Where(sunoaccount.ProxyIDEQ(p.ID)).
				SetProxyID(backup.ID).
				Exec(ctx); err != nil {
				return 0, err
			}
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return len(expired), nil
}

func (r *sunoProxyRepo) accountCounts(ctx context.Context) (map[uuid.UUID]int, error) {
	var rows []struct {
		ProxyID *uuid.UUID `json:"proxy_id"`
		Count   int        `json:"count"`
	}
	err := r.data.db.SunoAccount.Query().
		Where(sunoaccount.ProxyIDNotNil()).
		GroupBy(sunoaccount.FieldProxyID).
		Aggregate(ent.Count()).
		Scan(ctx, &rows)
	if err != nil {
		return nil, err
	}
	out := make(map[uuid.UUID]int, len(rows))
	for _, row := range rows {
		if row.ProxyID != nil {
			out[*row.ProxyID] = row.Count
		}
	}
	return out, nil
}

func sunoProxyToBiz(row *ent.SunoProxy) *biz.SunoProxy {
	p := &biz.SunoProxy{
		ID:            row.ID,
		Name:          row.Name,
		Protocol:      row.Protocol,
		Host:          row.Host,
		Port:          row.Port,
		Status:        row.Status,
		MaxAccounts:   row.MaxAccounts,
		ExpiresAt:     row.ExpiresAt,
		Fallback:      row.Fallback,
		BackupProxyID: row.BackupProxyID,
		Note:          row.Note,
		CreatedAt:     row.CreatedAt,
		UpdatedAt:     row.UpdatedAt,
	}
	if row.Username != nil {
		p.Username = *row.Username
	}
	if row.PasswordEncrypted != nil {
		p.PasswordEncrypted = *row.PasswordEncrypted
	}
	p.HasAuth = p.Username != "" || p.PasswordEncrypted != ""
	if row.LastCheck != nil {
		p.Check = &biz.SunoProxyCheck{
			OK:        row.LastCheck.OK,
			LatencyMs: row.LastCheck.LatencyMs,
			ExitIP:    row.LastCheck.ExitIP,
			Country:   row.LastCheck.Country,
			City:      row.LastCheck.City,
			Suno:      row.LastCheck.Suno,
			Error:     row.LastCheck.Error,
			CheckedAt: row.LastCheck.CheckedAt,
		}
	}
	return p
}
