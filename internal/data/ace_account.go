package data

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/flymuxdotdev/suno2api-go/internal/biz"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/aceaccount"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/schema"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/sunogroup"
	"github.com/flymuxdotdev/suno2api-go/internal/data/ent/sunoproxy"

	"entgo.io/ent/dialect/sql"
	"github.com/google/uuid"
)

type aceAccountRepo struct {
	data *Data
}

// NewAceAccountRepo creates a biz.AceAccountRepo backed by PostgreSQL (ent).
func NewAceAccountRepo(d *Data) biz.AceAccountRepo {
	return &aceAccountRepo{data: d}
}

func (r *aceAccountRepo) List(ctx context.Context) ([]*biz.AceAccount, error) {
	rows, err := r.data.db.AceAccount.Query().
		Order(
			aceaccount.ByPosition(sql.OrderAsc()),
			aceaccount.ByCreatedAt(sql.OrderDesc()),
			aceaccount.ByID(sql.OrderDesc()),
		).
		All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*biz.AceAccount, len(rows))
	for i, row := range rows {
		out[i] = aceAccountToBiz(row)
	}
	if err := r.attachRefs(ctx, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *aceAccountRepo) Get(ctx context.Context, id uuid.UUID) (*biz.AceAccount, error) {
	row, err := r.data.db.AceAccount.Get(ctx, id)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, biz.ErrAceAccountNotFound
		}
		return nil, err
	}
	out := aceAccountToBiz(row)
	if err := r.attachRefs(ctx, []*biz.AceAccount{out}); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *aceAccountRepo) Create(ctx context.Context, a *biz.AceAccount) (*biz.AceAccount, error) {
	if a.GroupID != nil {
		ok, err := r.data.db.SunoGroup.Query().Where(sunogroup.IDEQ(*a.GroupID)).Exist(ctx)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, biz.ErrSunoGroupNotFound
		}
	}
	if a.ProxyID != nil {
		ok, err := r.data.db.SunoProxy.Query().Where(sunoproxy.IDEQ(*a.ProxyID)).Exist(ctx)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, biz.ErrSunoProxyNotFound
		}
	}
	count, err := r.data.db.AceAccount.Query().Count(ctx)
	if err != nil {
		return nil, err
	}
	q := r.data.db.AceAccount.Create().
		SetName(a.Name).
		SetNote(a.Note).
		SetStatus(a.Status).
		SetTier(a.Tier).
		SetPlanID(a.PlanID).
		SetCredentialsEncrypted(a.CredentialsEncrypted).
		SetPriority(a.Priority).
		SetWeight(max(a.Weight, 1)).
		SetPosition(count)
	if a.StatusMessage != "" {
		q.SetStatusMessage(a.StatusMessage)
	}
	if a.TokenExpiresAt != nil {
		q.SetTokenExpiresAt(*a.TokenExpiresAt)
	}
	if a.GroupID != nil {
		q.SetGroupID(*a.GroupID)
	}
	if a.ProxyID != nil {
		q.SetProxyID(*a.ProxyID)
	}
	if len(a.Models) > 0 {
		q.SetModels(aceModelsToSchema(a.Models))
	}
	if len(a.ModelMapping) > 0 {
		q.SetModelMapping(maps.Clone(a.ModelMapping))
	}
	row, err := q.Save(ctx)
	if err != nil {
		return nil, fmt.Errorf("create ace account: %w", err)
	}
	out := aceAccountToBiz(row)
	if err := r.attachRefs(ctx, []*biz.AceAccount{out}); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *aceAccountRepo) Update(ctx context.Context, id uuid.UUID, in biz.AceAccountUpdateInput) (*biz.AceAccount, error) {
	if in.GroupID != nil {
		ok, err := r.data.db.SunoGroup.Query().Where(sunogroup.IDEQ(*in.GroupID)).Exist(ctx)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, biz.ErrSunoGroupNotFound
		}
	}
	if in.ProxyID != nil {
		ok, err := r.data.db.SunoProxy.Query().Where(sunoproxy.IDEQ(*in.ProxyID)).Exist(ctx)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, biz.ErrSunoProxyNotFound
		}
	}
	q := r.data.db.AceAccount.UpdateOneID(id).
		SetName(in.Name).
		SetNote(in.Note).
		SetPriority(in.Priority).
		SetWeight(max(in.Weight, 1))
	if in.GroupID != nil {
		q.SetGroupID(*in.GroupID)
	} else {
		q.ClearGroupID()
	}
	if in.ProxyID != nil {
		q.SetProxyID(*in.ProxyID)
	} else {
		q.ClearProxyID()
	}
	if len(in.Models) > 0 {
		q.SetModels(aceModelsToSchema(in.Models))
	} else {
		q.ClearModels()
	}
	if len(in.ModelMapping) > 0 {
		q.SetModelMapping(maps.Clone(in.ModelMapping))
	} else {
		q.ClearModelMapping()
	}
	row, err := q.Save(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, biz.ErrAceAccountNotFound
		}
		return nil, err
	}
	out := aceAccountToBiz(row)
	if err := r.attachRefs(ctx, []*biz.AceAccount{out}); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *aceAccountRepo) UpdateToken(ctx context.Context, id uuid.UUID, upd biz.AceAccountTokenUpdate) (*biz.AceAccount, error) {
	q := r.data.db.AceAccount.UpdateOneID(id)
	if upd.CredentialsEncrypted != "" {
		q.SetCredentialsEncrypted(upd.CredentialsEncrypted)
	}
	if upd.TokenExpiresAt != nil {
		q.SetTokenExpiresAt(*upd.TokenExpiresAt)
	}
	if upd.Tier != nil {
		q.SetTier(*upd.Tier)
	}
	if upd.PlanID != nil {
		q.SetPlanID(*upd.PlanID)
	}
	if upd.Status != nil {
		q.SetStatus(*upd.Status)
	}
	if upd.StatusMessage != nil {
		if *upd.StatusMessage == "" {
			q.ClearStatusMessage()
		} else {
			q.SetStatusMessage(*upd.StatusMessage)
		}
	}
	if upd.RefreshFailureCount != nil {
		q.SetRefreshFailureCount(*upd.RefreshFailureCount)
	}
	row, err := q.Save(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, biz.ErrAceAccountNotFound
		}
		return nil, err
	}
	out := aceAccountToBiz(row)
	if err := r.attachRefs(ctx, []*biz.AceAccount{out}); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *aceAccountRepo) SetStatus(ctx context.Context, ids []uuid.UUID, status, statusMessage string) (int, error) {
	q := r.data.db.AceAccount.Update().
		Where(aceaccount.IDIn(ids...)).
		SetStatus(status)
	if statusMessage == "" {
		q.ClearStatusMessage()
	} else {
		q.SetStatusMessage(statusMessage)
	}
	return q.Save(ctx)
}

func (r *aceAccountRepo) SetCooldown(ctx context.Context, id uuid.UUID, until *time.Time, reason string) error {
	q := r.data.db.AceAccount.UpdateOneID(id)
	if until == nil {
		q.ClearCooldownUntil().ClearCooldownReason()
	} else {
		q.SetCooldownUntil(*until).SetCooldownReason(reason)
	}
	_, err := q.Save(ctx)
	if ent.IsNotFound(err) {
		return biz.ErrAceAccountNotFound
	}
	return err
}

func (r *aceAccountRepo) ClearCooldown(ctx context.Context, ids []uuid.UUID) (int, error) {
	return r.data.db.AceAccount.Update().
		Where(aceaccount.IDIn(ids...)).
		ClearCooldownUntil().
		ClearCooldownReason().
		Save(ctx)
}

func (r *aceAccountRepo) Reorder(ctx context.Context, ids []uuid.UUID) error {
	return withTx(ctx, r.data.db, func(tx *ent.Tx) error {
		for pos, id := range ids {
			if err := tx.AceAccount.UpdateOneID(id).SetPosition(pos).Exec(ctx); err != nil && !ent.IsNotFound(err) {
				return err
			}
		}
		return nil
	})
}

func (r *aceAccountRepo) RecordUsage(ctx context.Context, id uuid.UUID, success bool, at time.Time) error {
	q := r.data.db.AceAccount.UpdateOneID(id).SetLastUsedAt(at.UTC())
	if success {
		q.AddSuccessCount(1)
	} else {
		q.AddFailureCount(1)
	}
	_, err := q.Save(ctx)
	if ent.IsNotFound(err) {
		return nil
	}
	return err
}

func (r *aceAccountRepo) ResetCounters(ctx context.Context, ids []uuid.UUID, resetSuccess, resetFailure bool) (int, error) {
	q := r.data.db.AceAccount.Update().Where(aceaccount.IDIn(ids...))
	if resetSuccess {
		q.SetSuccessCount(0)
	}
	if resetFailure {
		q.SetFailureCount(0)
	}
	return q.Save(ctx)
}

func (r *aceAccountRepo) Delete(ctx context.Context, ids []uuid.UUID) (int, error) {
	return r.data.db.AceAccount.Delete().Where(aceaccount.IDIn(ids...)).Exec(ctx)
}

func (r *aceAccountRepo) attachRefs(ctx context.Context, accounts []*biz.AceAccount) error {
	if len(accounts) == 0 {
		return nil
	}
	var groupIDs, proxyIDs []uuid.UUID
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
		gmap := make(map[uuid.UUID]string, len(groups))
		for _, g := range groups {
			gmap[g.ID] = g.Name
		}
		for _, a := range accounts {
			if a.GroupID != nil {
				a.GroupName = gmap[*a.GroupID]
			}
		}
	}
	if len(proxyIDs) > 0 {
		proxies, err := r.data.db.SunoProxy.Query().Where(sunoproxy.IDIn(proxyIDs...)).All(ctx)
		if err != nil {
			return err
		}
		pmap := make(map[uuid.UUID]*ent.SunoProxy, len(proxies))
		for _, p := range proxies {
			pmap[p.ID] = p
		}
		for _, a := range accounts {
			if a.ProxyID != nil {
				if p, ok := pmap[*a.ProxyID]; ok {
					a.ProxyName = p.Name
					a.ProxyDisplay = biz.FormatProxyDisplay(p.Protocol, p.Host, p.Port)
				}
			}
		}
	}
	return nil
}

func aceModelsToSchema(in []biz.AceAccountModel) []schema.AceAccountModelJSON {
	out := make([]schema.AceAccountModelJSON, len(in))
	for i, m := range in {
		out[i] = schema.AceAccountModelJSON{
			ID:        m.ID,
			Name:      m.Name,
			Free:      m.Free,
			Reads:     m.Reads,
			Lossy:     m.Lossy,
			IsDefault: m.IsDefault,
		}
	}
	return out
}

func aceAccountToBiz(row *ent.AceAccount) *biz.AceAccount {
	out := &biz.AceAccount{
		ID:                   row.ID,
		Name:                 row.Name,
		Note:                 row.Note,
		Status:               row.Status,
		Tier:                 row.Tier,
		PlanID:               row.PlanID,
		CredentialsEncrypted: row.CredentialsEncrypted,
		TokenExpiresAt:       row.TokenExpiresAt,
		CooldownUntil:        row.CooldownUntil,
		Priority:             row.Priority,
		Weight:               row.Weight,
		GroupID:              row.GroupID,
		ProxyID:              row.ProxyID,
		LastUsedAt:           row.LastUsedAt,
		CreatedAt:            row.CreatedAt,
		UpdatedAt:            row.UpdatedAt,
		SuccessCount:         row.SuccessCount,
		FailureCount:         row.FailureCount,
		RefreshFailureCount:  row.RefreshFailureCount,
		Position:             row.Position,
		ModelMapping:         maps.Clone(row.ModelMapping),
	}
	if row.StatusMessage != nil {
		out.StatusMessage = *row.StatusMessage
	}
	if row.CooldownReason != nil {
		out.CooldownReason = *row.CooldownReason
	}
	if len(row.Models) > 0 {
		out.Models = make([]biz.AceAccountModel, len(row.Models))
		for i, m := range row.Models {
			out.Models[i] = biz.AceAccountModel{
				ID:        m.ID,
				Name:      m.Name,
				Free:      m.Free,
				Reads:     m.Reads,
				Lossy:     m.Lossy,
				IsDefault: m.IsDefault,
			}
		}
	}
	return out
}
