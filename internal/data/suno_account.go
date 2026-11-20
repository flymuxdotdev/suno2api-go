package data

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/aapeli/suno2api-go/internal/biz"
	"github.com/aapeli/suno2api-go/internal/data/ent"
	"github.com/aapeli/suno2api-go/internal/data/ent/sunoaccount"
	"github.com/aapeli/suno2api-go/internal/data/ent/sunogroup"
	"github.com/aapeli/suno2api-go/internal/data/ent/sunoproxy"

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
		SetStatus(a.Status).
		SetTier(a.Tier).
		SetCredentialsEncrypted(a.CredentialsEncrypted).
		SetPriority(a.Priority).
		SetWeight(a.Weight).
		SetPosition(pos).
		SetNillableTokenExpiresAt(a.TokenExpiresAt).
		SetNillableCooldownUntil(a.CooldownUntil).
		SetNillableGroupID(a.GroupID).
		SetNillableProxyID(a.ProxyID)

	if a.StatusMessage != "" {
		b.SetStatusMessage(a.StatusMessage)
	}
	if a.CooldownReason != "" {
		b.SetCooldownReason(a.CooldownReason)
	}
	if a.MCP != nil {
		if a.MCP.ClientID != "" {
			b.SetMcpClientID(a.MCP.ClientID)
		}
		if len(a.MCP.Scopes) > 0 {
			b.SetMcpScopes(slices.Clone(a.MCP.Scopes))
		}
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
	b := r.data.db.SunoAccount.UpdateOneID(id).
		SetName(in.Name).
		SetNote(in.Note).
		SetPriority(in.Priority).
		SetWeight(in.Weight)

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
	b := r.data.db.SunoAccount.UpdateOneID(id).
		SetCredentialsEncrypted(upd.CredentialsEncrypted)

	if upd.MCPClientID != nil {
		b.SetMcpClientID(*upd.MCPClientID)
	}
	if upd.MCPScopes != nil {
		b.SetMcpScopes(slices.Clone(upd.MCPScopes))
	}
	if upd.TokenExpiresAt != nil {
		b.SetTokenExpiresAt(*upd.TokenExpiresAt)
	}
	if upd.Tier != nil {
		b.SetTier(*upd.Tier)
	}
	if upd.Status != nil {
		b.SetStatus(*upd.Status)
	}
	if upd.StatusMessage != nil {
		if *upd.StatusMessage == "" {
			b.ClearStatusMessage()
		} else {
			b.SetStatusMessage(*upd.StatusMessage)
		}
	}
	if upd.RefreshFailureCount != nil {
		b.SetRefreshFailureCount(*upd.RefreshFailureCount)
	}

	row, err := b.Save(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, biz.ErrSunoAccountNotFound
		}
		return nil, err
	}
	return sunoAccountToBiz(row), nil
}

func (r *sunoAccountRepo) UpdateTier(ctx context.Context, id uuid.UUID, tier string) (*biz.SunoAccount, error) {
	row, err := r.data.db.SunoAccount.UpdateOneID(id).
		SetTier(tier).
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

func (r *sunoAccountRepo) SetCooldown(ctx context.Context, id uuid.UUID, until time.Time, reason string) error {
	b := r.data.db.SunoAccount.UpdateOneID(id).SetCooldownUntil(until)
	if reason == "" {
		b.ClearCooldownReason()
	} else {
		if len(reason) > 256 {
			reason = reason[:256]
		}
		b.SetCooldownReason(reason)
	}
	err := b.Exec(ctx)
	if ent.IsNotFound(err) {
		return biz.ErrSunoAccountNotFound
	}
	return err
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
	b := r.data.db.SunoAccount.UpdateOneID(id).
		AddRefreshFailureCount(1)
	if markError {
		b.SetStatus(biz.SunoAccountStatusError)
	}
	if message != "" {
		if len(message) > 512 {
			message = message[:512]
		}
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
		Status:               row.Status,
		Tier:                 row.Tier,
		CredentialsEncrypted: row.CredentialsEncrypted,
		Priority:             row.Priority,
		Weight:               row.Weight,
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
	if row.AuthType == biz.SunoAuthTypeMCP {
		clientID := ""
		if row.McpClientID != nil {
			clientID = *row.McpClientID
		}
		scopes := row.McpScopes
		if scopes == nil {
			scopes = []string{}
		}
		a.MCP = &biz.SunoMCPGrant{
			ClientID: clientID,
			Scopes:   slices.Clone(scopes),
		}
	}
	return a
}
