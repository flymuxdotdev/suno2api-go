package data

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/schema"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/sunoaccount"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/sunogroup"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/sunoproxy"

	"entgo.io/ent/dialect/sql"
	"github.com/google/uuid"
)

type sunoAccountRepo struct {
	data *Data
}

// NewSunoAccountRepo creates a biz.SunoAccountRepo backed by PostgreSQL (ent).
func NewSunoAccountRepo(d *Data) biz.SunoAccountRepo {
	return &sunoAccountRepo{data: d}
}

func (r *sunoAccountRepo) List(ctx context.Context) ([]*biz.SunoAccount, error) {
	rows, err := r.data.db.SunoAccount.Query().
		Order(
			sunoaccount.ByPosition(sql.OrderAsc()),
			sunoaccount.ByCreatedAt(sql.OrderDesc()),
			sunoaccount.ByID(sql.OrderDesc()),
		).
		All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*biz.SunoAccount, len(rows))
	for i, row := range rows {
		out[i] = sunoAccountToBiz(row)
	}
	if err := r.attachGroupNames(ctx, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *sunoAccountRepo) Get(ctx context.Context, id uuid.UUID) (*biz.SunoAccount, error) {
	row, err := r.data.db.SunoAccount.Get(ctx, id)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, biz.ErrSunoAccountNotFound
		}
		return nil, err
	}
	out := sunoAccountToBiz(row)
	if err := r.attachGroupNames(ctx, []*biz.SunoAccount{out}); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *sunoAccountRepo) Create(ctx context.Context, a *biz.SunoAccount) (*biz.SunoAccount, error) {
	if a.GroupID != nil {
		if err := r.ensureGroupExists(ctx, *a.GroupID); err != nil {
			return nil, err
		}
	}
	if a.ProxyID != nil {
		if err := r.ensureProxyCapacity(ctx, *a.ProxyID, nil); err != nil {
			return nil, err
		}
	}
	// Place new accounts after existing ones by default.
	count, err := r.data.db.SunoAccount.Query().Count(ctx)
	if err != nil {
		return nil, err
	}
	pos := a.Position
	if pos == 0 {
		pos = count
	}

	b := r.data.db.SunoAccount.Create().
		SetName(a.Name).
		SetNote(a.Note).
		SetAuthType(a.AuthType).
		SetBaseURL(a.BaseURL).
		SetStatus(a.Status).
		SetTier(a.Tier).
		SetPlanID(a.PlanID).
		SetCredentialsEncrypted(a.CredentialsEncrypted).
		SetPriority(a.Priority).
		SetWeight(a.Weight).
		SetMaxConcurrency(a.MaxConcurrency).
		SetPosition(pos).
		SetNillableTokenExpiresAt(a.TokenExpiresAt).
		SetNillableCooldownUntil(a.CooldownUntil).
		SetNillableGroupID(a.GroupID).
		SetNillableProxyID(a.ProxyID)

	if len(a.Models) > 0 {
		b.SetModels(accountModelsToPO(a.Models))
	}
	if len(a.ModelMapping) > 0 {
		b.SetModelMapping(maps.Clone(a.ModelMapping))
	}
	if a.StatusMessage != "" {
		b.SetStatusMessage(a.StatusMessage)
	}
	if a.CooldownReason != "" {
		b.SetCooldownReason(a.CooldownReason)
	}

	row, err := b.Save(ctx)
	if err != nil {
		return nil, err
	}
	out := sunoAccountToBiz(row)
	if err := r.attachGroupNames(ctx, []*biz.SunoAccount{out}); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *sunoAccountRepo) Update(ctx context.Context, id uuid.UUID, in biz.SunoAccountUpdateInput) (*biz.SunoAccount, error) {
	if in.GroupID != nil {
		if err := r.ensureGroupExists(ctx, *in.GroupID); err != nil {
			return nil, err
		}
	}
	if in.ProxyID != nil {
		if err := r.ensureProxyCapacity(ctx, *in.ProxyID, &id); err != nil {
			return nil, err
		}
	}
	if in.ExpectedBaseURL != nil {
		b := r.data.db.SunoAccount.Update().
			Where(
				sunoaccount.IDEQ(id),
				sunoaccount.BaseURLEQ(*in.ExpectedBaseURL),
			).
			SetName(in.Name).
			SetNote(in.Note).
			SetPriority(in.Priority).
			SetWeight(in.Weight)
		if in.MaxConcurrency != nil {
			b.SetMaxConcurrency(*in.MaxConcurrency)
		}
		if in.Tier != "" {
			b.SetTier(in.Tier)
		}
		if in.BaseURL != "" {
			b.SetBaseURL(in.BaseURL)
		}
		if in.CredentialsEncrypted != nil {
			b.SetCredentialsEncrypted(*in.CredentialsEncrypted)
		}
		if in.GroupID != nil {
			b.SetGroupID(*in.GroupID)
		} else {
			b.ClearGroupID()
		}
		if in.ProxyID != nil {
			b.SetProxyID(*in.ProxyID)
		} else {
			b.ClearProxyID()
		}
		if len(in.Models) > 0 {
			b.SetModels(accountModelsToPO(in.Models))
		} else {
			b.ClearModels()
		}
		if len(in.ModelMapping) > 0 {
			b.SetModelMapping(maps.Clone(in.ModelMapping))
		} else {
			b.ClearModelMapping()
		}
		n, err := b.Save(ctx)
		if err != nil {
			return nil, err
		}
		if n == 0 {
			exists, eerr := r.data.db.SunoAccount.Query().Where(sunoaccount.IDEQ(id)).Exist(ctx)
			if eerr != nil {
				return nil, eerr
			}
			if !exists {
				return nil, biz.ErrSunoAccountNotFound
			}
			return nil, biz.ErrSunoAccountConflict
		}
		return r.Get(ctx, id)
	}
	b := r.data.db.SunoAccount.UpdateOneID(id).
		SetName(in.Name).
		SetNote(in.Note).
		SetPriority(in.Priority).
		SetWeight(in.Weight)
	if in.MaxConcurrency != nil {
		b.SetMaxConcurrency(*in.MaxConcurrency)
	}
	if in.Tier != "" {
		b.SetTier(in.Tier)
	}
	if in.BaseURL != "" {
		b.SetBaseURL(in.BaseURL)
	}
	if in.CredentialsEncrypted != nil {
		b.SetCredentialsEncrypted(*in.CredentialsEncrypted)
	}

	if in.GroupID != nil {
		b.SetGroupID(*in.GroupID)
	} else {
		b.ClearGroupID()
	}
	if in.ProxyID != nil {
		b.SetProxyID(*in.ProxyID)
	} else {
		b.ClearProxyID()
	}
	if len(in.Models) > 0 {
		b.SetModels(accountModelsToPO(in.Models))
	} else {
		b.ClearModels()
	}
	if len(in.ModelMapping) > 0 {
		b.SetModelMapping(maps.Clone(in.ModelMapping))
	} else {
		b.ClearModelMapping()
	}

	row, err := b.Save(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, biz.ErrSunoAccountNotFound
		}
		return nil, err
	}
	out := sunoAccountToBiz(row)
	if err := r.attachGroupNames(ctx, []*biz.SunoAccount{out}); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *sunoAccountRepo) UpdateTokens(ctx context.Context, id uuid.UUID, upd biz.SunoAccountTokenUpdate) (*biz.SunoAccount, error) {
	if upd.ExpectedBaseURL != nil {
		n, err := updateTokens(
			r.data.db.SunoAccount.Update().Where(
				sunoaccount.IDEQ(id),
				sunoaccount.BaseURLEQ(*upd.ExpectedBaseURL),
			),
			upd,
		).Save(ctx)
		if err != nil {
			return nil, err
		}
		if n == 0 {
			exists, eerr := r.data.db.SunoAccount.Query().Where(sunoaccount.IDEQ(id)).Exist(ctx)
			if eerr != nil {
				return nil, eerr
			}
			if !exists {
				return nil, biz.ErrSunoAccountNotFound
			}
			return nil, biz.ErrSunoAccountConflict
		}
		return r.Get(ctx, id)
	}
	row, err := updateTokens(r.data.db.SunoAccount.UpdateOneID(id), upd).Save(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, biz.ErrSunoAccountNotFound
		}
		return nil, err
	}
	return sunoAccountToBiz(row), nil
}

// updateTokens applies a token update through any update builder.
func updateTokens[U interface {
	SetCredentialsEncrypted(string) U
	SetBaseURL(string) U
	SetTokenExpiresAt(time.Time) U
	SetTier(string) U
	SetPlanID(string) U
	SetStatus(string) U
	SetStatusMessage(string) U
	ClearStatusMessage() U
	SetRefreshFailureCount(int) U
}](b U, upd biz.SunoAccountTokenUpdate) U {
	b = b.SetCredentialsEncrypted(upd.CredentialsEncrypted)
	if upd.BaseURL != nil {
		b = b.SetBaseURL(*upd.BaseURL)
	}
	if upd.TokenExpiresAt != nil {
		b = b.SetTokenExpiresAt(*upd.TokenExpiresAt)
	}
	if upd.Tier != nil {
		b = b.SetTier(*upd.Tier)
	}
	if upd.PlanID != nil {
		b = b.SetPlanID(*upd.PlanID)
	}
	if upd.Status != nil {
		b = b.SetStatus(*upd.Status)
	}
	if upd.StatusMessage != nil {
		if *upd.StatusMessage == "" {
			b = b.ClearStatusMessage()
		} else {
			b = b.SetStatusMessage(*upd.StatusMessage)
		}
	}
	if upd.RefreshFailureCount != nil {
		b = b.SetRefreshFailureCount(*upd.RefreshFailureCount)
	}
	return b
}

// RecoverTokens takes an account in error back once its session works again.
// The write is guarded on the account still holding expectedSealed credentials
// and not being disabled, so concurrent call-result or cooldown writes do not
// cause false supersession while admin re-imports or disables win.
func (r *sunoAccountRepo) RecoverTokens(ctx context.Context, id uuid.UUID, upd biz.SunoAccountTokenUpdate, expectedSealed string) (bool, *biz.SunoAccount, error) {
	b := updateTokens(r.data.db.SunoAccount.Update().
		Where(
			sunoaccount.ID(id),
			sunoaccount.CredentialsEncryptedEQ(expectedSealed),
			sunoaccount.StatusNEQ(biz.SunoAccountStatusDisabled),
		), upd)
	// Only an account in error is taken back; an active one stays active.
	// The placeholders go through the builder so that they come out in the
	// database's own syntax.
	b.Modify(func(u *sql.UpdateBuilder) {
		u.Set("status", sql.ExprFunc(func(b *sql.Builder) {
			b.WriteString("CASE WHEN status = ")
			b.Arg(biz.SunoAccountStatusError)
			b.WriteString(" THEN ")
			b.Arg(biz.SunoAccountStatusActive)
			b.WriteString(" ELSE status END")
		}))
	})
	n, err := b.Save(ctx)
	if err != nil || n == 0 {
		return false, nil, err
	}
	row, err := r.data.db.SunoAccount.Get(ctx, id)
	if err != nil {
		if ent.IsNotFound(err) {
			return false, nil, biz.ErrSunoAccountNotFound
		}
		return false, nil, err
	}
	return true, sunoAccountToBiz(row), nil
}

func (r *sunoAccountRepo) UpdateProfile(ctx context.Context, id uuid.UUID, tier, planID string) (*biz.SunoAccount, error) {
	b := r.data.db.SunoAccount.UpdateOneID(id).
		SetTier(tier).
		SetPlanID(planID)
	row, err := b.Save(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, biz.ErrSunoAccountNotFound
		}
		return nil, err
	}
	return sunoAccountToBiz(row), nil
}

func (r *sunoAccountRepo) UpdateModels(ctx context.Context, id uuid.UUID, models []biz.SunoAccountModel) (*biz.SunoAccount, error) {
	row, err := r.data.db.SunoAccount.UpdateOneID(id).
		SetModels(accountModelsToPO(models)).
		Save(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, biz.ErrSunoAccountNotFound
		}
		return nil, err
	}
	return sunoAccountToBiz(row), nil
}

func (r *sunoAccountRepo) SetStatus(ctx context.Context, id uuid.UUID, status, message string) error {
	b := r.data.db.SunoAccount.UpdateOneID(id).SetStatus(status)
	if message == "" {
		b.ClearStatusMessage()
	} else {
		b.SetStatusMessage(message)
	}
	if err := b.Exec(ctx); err != nil {
		if ent.IsNotFound(err) {
			return biz.ErrSunoAccountNotFound
		}
		return err
	}
	return nil
}

// SetCooldown leaves the account alone until until. A cooldown already set
// for longer is kept: a short one arriving late must not cut it short.
func (r *sunoAccountRepo) SetCooldown(ctx context.Context, id uuid.UUID, until time.Time, reason string) error {
	b := r.data.db.SunoAccount.Update().
		Where(
			sunoaccount.ID(id),
			sunoaccount.Or(sunoaccount.CooldownUntilIsNil(), sunoaccount.CooldownUntilLT(until)),
		).
		SetCooldownUntil(until)
	if reason == "" {
		b.ClearCooldownReason()
	} else {
		if len(reason) > 256 {
			reason = reason[:256]
		}
		b.SetCooldownReason(reason)
	}
	_, err := b.Save(ctx)
	return err
}

// MarkError sets an active account to error. One the administrator disabled
// stays disabled, whatever was about to be written over it.
func (r *sunoAccountRepo) MarkError(ctx context.Context, id uuid.UUID, message string) (bool, error) {
	if len(message) > 512 {
		message = message[:512]
	}
	n, err := r.data.db.SunoAccount.Update().
		Where(
			sunoaccount.ID(id),
			sunoaccount.StatusEQ(biz.SunoAccountStatusActive),
		).
		SetStatus(biz.SunoAccountStatusError).
		SetStatusMessage(message).
		Save(ctx)
	return n > 0, err
}

func (r *sunoAccountRepo) ClearCooldown(ctx context.Context, id uuid.UUID) error {
	err := r.data.db.SunoAccount.UpdateOneID(id).
		ClearCooldownUntil().
		ClearCooldownReason().
		Exec(ctx)
	if ent.IsNotFound(err) {
		return biz.ErrSunoAccountNotFound
	}
	return err
}

func (r *sunoAccountRepo) ClearCooldownIfReason(ctx context.Context, id uuid.UUID, reasons ...string) (bool, error) {
	if len(reasons) == 0 {
		return false, nil
	}
	n, err := r.data.db.SunoAccount.Update().
		Where(
			sunoaccount.ID(id),
			sunoaccount.CooldownUntilNotNil(),
			sunoaccount.CooldownReasonIn(reasons...),
		).
		ClearCooldownUntil().
		ClearCooldownReason().
		Save(ctx)
	return n > 0, err
}

func (r *sunoAccountRepo) RecordCallResult(ctx context.Context, id uuid.UUID, success bool, at time.Time) error {
	b := r.data.db.SunoAccount.UpdateOneID(id).SetLastUsedAt(at)
	if success {
		b.AddSuccessCount(1)
	} else {
		b.AddFailureCount(1)
	}
	err := b.Exec(ctx)
	if ent.IsNotFound(err) {
		return biz.ErrSunoAccountNotFound
	}
	return err
}

func (r *sunoAccountRepo) ResetSuccess(ctx context.Context, id uuid.UUID) error {
	err := r.data.db.SunoAccount.UpdateOneID(id).
		SetSuccessCount(0).
		Exec(ctx)
	if ent.IsNotFound(err) {
		return biz.ErrSunoAccountNotFound
	}
	return err
}

func (r *sunoAccountRepo) ResetFailures(ctx context.Context, id uuid.UUID) error {
	err := r.data.db.SunoAccount.UpdateOneID(id).
		SetFailureCount(0).
		SetRefreshFailureCount(0).
		Exec(ctx)
	if ent.IsNotFound(err) {
		return biz.ErrSunoAccountNotFound
	}
	return err
}

func (r *sunoAccountRepo) RecordRefreshFailure(ctx context.Context, id uuid.UUID, markError bool, message string) error {
	if len(message) > 512 {
		message = message[:512]
	}
	b := r.data.db.SunoAccount.Update().
		Where(
			sunoaccount.ID(id),
			sunoaccount.StatusNEQ(biz.SunoAccountStatusDisabled),
		).
		AddRefreshFailureCount(1)
	if message != "" {
		// Preserve the original status_message when the account is already in error.
		b.Modify(func(u *sql.UpdateBuilder) {
			u.Set("status_message", sql.ExprFunc(func(sb *sql.Builder) {
				sb.WriteString("CASE WHEN status = ")
				sb.Arg(biz.SunoAccountStatusError)
				sb.WriteString(" THEN status_message ELSE ")
				sb.Arg(message)
				sb.WriteString(" END")
			}))
		})
	}
	if _, err := b.Save(ctx); err != nil {
		return err
	}
	if !markError {
		return nil
	}
	_, err := r.MarkError(ctx, id, message)
	return err
}

func (r *sunoAccountRepo) Reorder(ctx context.Context, ids []uuid.UUID) error {
	tx, err := r.data.db.Tx(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.SunoAccount.Query().
		Where(sunoaccount.IDIn(ids...)).
		All(ctx)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}

	// Reuse the sorted positions already held by this subset so paging stays stable.
	positions := make([]int, len(rows))
	for i, row := range rows {
		positions[i] = row.Position
	}
	slices.Sort(positions)

	byID := make(map[uuid.UUID]*ent.SunoAccount, len(rows))
	for _, row := range rows {
		byID[row.ID] = row
	}

	idx := 0
	for _, id := range ids {
		if _, ok := byID[id]; !ok {
			continue
		}
		pos := idx
		if idx < len(positions) {
			pos = positions[idx]
		}
		if err := tx.SunoAccount.UpdateOneID(id).SetPosition(pos).Exec(ctx); err != nil {
			return fmt.Errorf("reorder %s: %w", id, err)
		}
		idx++
	}
	return tx.Commit()
}

func (r *sunoAccountRepo) Delete(ctx context.Context, id uuid.UUID) error {
	err := r.data.db.SunoAccount.DeleteOneID(id).Exec(ctx)
	if ent.IsNotFound(err) {
		return biz.ErrSunoAccountNotFound
	}
	return err
}

func (r *sunoAccountRepo) ensureGroupExists(ctx context.Context, id uuid.UUID) error {
	exists, err := r.data.db.SunoGroup.Query().Where(sunogroup.IDEQ(id)).Exist(ctx)
	if err != nil {
		return err
	}
	if !exists {
		return biz.ErrSunoGroupNotFound
	}
	return nil
}

func (r *sunoAccountRepo) ensureProxyCapacity(ctx context.Context, proxyID uuid.UUID, excludeAccountID *uuid.UUID) error {
	p, err := r.data.db.SunoProxy.Get(ctx, proxyID)
	if err != nil {
		if ent.IsNotFound(err) {
			return biz.ErrSunoProxyNotFound
		}
		return err
	}
	if p.MaxAccounts != nil {
		q := r.data.db.SunoAccount.Query().Where(sunoaccount.ProxyIDEQ(proxyID))
		if excludeAccountID != nil {
			q = q.Where(sunoaccount.IDNEQ(*excludeAccountID))
		}
		count, err := q.Count(ctx)
		if err != nil {
			return err
		}
		if count >= *p.MaxAccounts {
			return biz.ErrSunoProxyCapacityExceeded
		}
	}
	return nil
}

func (r *sunoAccountRepo) attachGroupNames(ctx context.Context, accounts []*biz.SunoAccount) error {
	groupIDs := make([]uuid.UUID, 0, len(accounts))
	proxyIDs := make([]uuid.UUID, 0, len(accounts))
	for _, a := range accounts {
		if a.GroupID != nil && !slices.Contains(groupIDs, *a.GroupID) {
			groupIDs = append(groupIDs, *a.GroupID)
		}
		if a.ProxyID != nil && !slices.Contains(proxyIDs, *a.ProxyID) {
			proxyIDs = append(proxyIDs, *a.ProxyID)
		}
	}
	if len(groupIDs) > 0 {
		groups, err := r.data.db.SunoGroup.Query().Where(sunogroup.IDIn(groupIDs...)).All(ctx)
		if err != nil {
			return err
		}
		names := make(map[uuid.UUID]string, len(groups))
		for _, g := range groups {
			names[g.ID] = g.Name
		}
		for _, a := range accounts {
			if a.GroupID != nil {
				a.GroupName = names[*a.GroupID]
			}
		}
	}
	if len(proxyIDs) > 0 {
		proxies, err := r.data.db.SunoProxy.Query().Where(sunoproxy.IDIn(proxyIDs...)).All(ctx)
		if err != nil {
			return err
		}
		byID := make(map[uuid.UUID]*ent.SunoProxy, len(proxies))
		for _, p := range proxies {
			byID[p.ID] = p
		}
		for _, a := range accounts {
			if a.ProxyID != nil {
				if p := byID[*a.ProxyID]; p != nil {
					a.ProxyName = p.Name
					a.ProxyDisplay = biz.FormatProxyDisplay(p.Protocol, p.Host, p.Port)
				}
			}
		}
	}
	return nil
}

func sunoAccountToBiz(row *ent.SunoAccount) *biz.SunoAccount {
	a := &biz.SunoAccount{
		ID:                   row.ID,
		Name:                 row.Name,
		Note:                 row.Note,
		AuthType:             row.AuthType,
		BaseURL:              row.BaseURL,
		Status:               row.Status,
		Tier:                 row.Tier,
		PlanID:               row.PlanID,
		Models:               accountModelsToBiz(row.Models),
		ModelMapping:         cloneStringMap(row.ModelMapping),
		CredentialsEncrypted: row.CredentialsEncrypted,
		Priority:             row.Priority,
		Weight:               row.Weight,
		MaxConcurrency:       row.MaxConcurrency,
		Position:             row.Position,
		GroupID:              row.GroupID,
		ProxyID:              row.ProxyID,
		TokenExpiresAt:       row.TokenExpiresAt,
		CooldownUntil:        row.CooldownUntil,
		LastUsedAt:           row.LastUsedAt,
		CreatedAt:            row.CreatedAt,
		UpdatedAt:            row.UpdatedAt,
		SuccessCount:         row.SuccessCount,
		FailureCount:         row.FailureCount,
		RefreshFailureCount:  row.RefreshFailureCount,
	}
	if row.StatusMessage != nil {
		a.StatusMessage = *row.StatusMessage
	}
	if row.CooldownReason != nil {
		a.CooldownReason = *row.CooldownReason
	}
	return a
}

func accountModelsToPO(in []biz.SunoAccountModel) []schema.SunoAccountModelJSON {
	if len(in) == 0 {
		return nil
	}
	out := make([]schema.SunoAccountModelJSON, len(in))
	for i, m := range in {
		out[i] = schema.SunoAccountModelJSON{
			Name:        m.Name,
			MV:          m.MV,
			Label:       m.Label,
			Description: m.Description,
			IsDefault:   m.IsDefault,
		}
	}
	return out
}

func accountModelsToBiz(in []schema.SunoAccountModelJSON) []biz.SunoAccountModel {
	if len(in) == 0 {
		return nil
	}
	out := make([]biz.SunoAccountModel, len(in))
	for i, m := range in {
		out[i] = biz.SunoAccountModel{
			Name:        m.Name,
			MV:          m.MV,
			Label:       m.Label,
			Description: m.Description,
			IsDefault:   m.IsDefault,
		}
	}
	return out
}

func cloneStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	return maps.Clone(in)
}
