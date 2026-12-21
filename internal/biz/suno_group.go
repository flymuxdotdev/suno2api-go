package biz

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"time"

	sunov1 "github.com/flymuxdotdev/suno2api-go/api/suno/v1"

	kerrors "github.com/go-kratos/kratos/v3/errors"
	"github.com/google/uuid"
)

const (
	SunoGroupDispatchInherit  = "inherit"
	SunoGroupDispatchPriority = "priority"
	SunoGroupDispatchBalanced = "balanced"

	SunoGroupPriorityInherit = "inherit"
	SunoGroupPriorityHigh    = "high"
	SunoGroupPriorityLow     = "low"
)

var (
	ErrSunoGroupNotFound  = kerrors.NotFound(sunov1.SunoErrorReason_SUNO_GROUP_NOT_FOUND.String(), "Suno group not found")
	ErrSunoGroupNameTaken = kerrors.Conflict(sunov1.SunoErrorReason_SUNO_GROUP_NAME_TAKEN.String(), "A group with this name already exists")
)

// SunoGroup is an upstream account group with dispatch policy and allowed models.
type SunoGroup struct {
	ID            uuid.UUID
	Name          string
	Description   string
	Dispatch      string
	PriorityOrder string
	Models        []string
	AllowedTiers  []string
	CreatedAt     time.Time
	UpdatedAt     time.Time
	AccountCount  int
	KeyCount      int
	WaitingTasks  int
}

// SunoGroupListResult pairs all groups with the ungrouped pool waiting count
// (requests from API keys not bound to any group).
type SunoGroupListResult struct {
	Groups                []*SunoGroup
	UngroupedWaitingTasks int
}

// SunoGroupInput is the payload for creating or updating a group.
type SunoGroupInput struct {
	Name          string
	Description   string
	Dispatch      string
	PriorityOrder string
	Models        []string
	AllowedTiers  []string
}

// SunoGroupRepo persists Suno groups in Postgres.
type SunoGroupRepo interface {
	List(ctx context.Context) ([]*SunoGroup, error)
	Get(ctx context.Context, id uuid.UUID) (*SunoGroup, error)
	Create(ctx context.Context, in SunoGroupInput) (*SunoGroup, error)
	Update(ctx context.Context, id uuid.UUID, in SunoGroupInput) (*SunoGroup, error)
	// Delete removes the given groups and unbinds any accounts pointing to them.
	Delete(ctx context.Context, ids []uuid.UUID) (int, error)
}

// SunoGroupUsecase manages account groups.
type SunoGroupUsecase struct {
	repo  SunoGroupRepo
	state SunoAccountStateRepo
}

// NewSunoGroupUsecase creates a SunoGroupUsecase.
func NewSunoGroupUsecase(repo SunoGroupRepo) *SunoGroupUsecase {
	return &SunoGroupUsecase{repo: repo}
}

// UseState attaches the shared Redis state repo so group listings include
// live pool-level waiting task counts.
func (uc *SunoGroupUsecase) UseState(state SunoAccountStateRepo) {
	uc.state = state
}

func (uc *SunoGroupUsecase) List(ctx context.Context) ([]*SunoGroup, error) {
	res, err := uc.ListWithQueue(ctx)
	if err != nil {
		return nil, err
	}
	return res.Groups, nil
}

// ListWithQueue returns every group enriched with its live unassigned waiting
// task count plus the count of waiting tasks from ungrouped API keys.
func (uc *SunoGroupUsecase) ListWithQueue(ctx context.Context) (*SunoGroupListResult, error) {
	if _, err := Require(ctx, PermGroupRead); err != nil {
		return nil, err
	}
	groups, err := uc.repo.List(ctx)
	if err != nil {
		return nil, err
	}
	ungrouped := 0
	if uc.state != nil {
		keys := make([]string, 0, len(groups)+1)
		keys = append(keys, PoolWaitKeyDefault)
		for _, g := range groups {
			if g != nil {
				keys = append(keys, g.ID.String())
			}
		}
		if counts, cerr := uc.state.GetPoolWaitCounts(ctx, keys); cerr == nil {
			ungrouped = counts[PoolWaitKeyDefault]
			for _, g := range groups {
				if g != nil {
					g.WaitingTasks = counts[g.ID.String()]
				}
			}
		} else {
			slog.Warn("suno list groups read pool wait counts failed", "err", cerr)
		}
	}
	return &SunoGroupListResult{
		Groups:                groups,
		UngroupedWaitingTasks: ungrouped,
	}, nil
}

func (uc *SunoGroupUsecase) Create(ctx context.Context, in SunoGroupInput) (*SunoGroup, error) {
	if _, err := Require(ctx, PermGroupCreate); err != nil {
		return nil, err
	}
	clean, err := sanitizeSunoGroupInput(in)
	if err != nil {
		return nil, err
	}
	return uc.repo.Create(ctx, clean)
}

func (uc *SunoGroupUsecase) Update(ctx context.Context, id uuid.UUID, in SunoGroupInput) (*SunoGroup, error) {
	if _, err := Require(ctx, PermGroupUpdate); err != nil {
		return nil, err
	}
	clean, err := sanitizeSunoGroupInput(in)
	if err != nil {
		return nil, err
	}
	return uc.repo.Update(ctx, id, clean)
}

func (uc *SunoGroupUsecase) Delete(ctx context.Context, ids []uuid.UUID) (int, error) {
	if _, err := Require(ctx, PermGroupDelete); err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, Invalid("ids must not be empty")
	}
	return uc.repo.Delete(ctx, ids)
}

func sanitizeSunoGroupInput(in SunoGroupInput) (SunoGroupInput, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return SunoGroupInput{}, Invalid("name is required")
	}
	if len(name) > 100 {
		return SunoGroupInput{}, Invalid("name is too long")
	}
	dispatch := strings.TrimSpace(in.Dispatch)
	if dispatch == "" {
		dispatch = SunoGroupDispatchInherit
	}
	switch dispatch {
	case SunoGroupDispatchInherit, SunoGroupDispatchPriority, SunoGroupDispatchBalanced:
	default:
		return SunoGroupInput{}, Invalid("dispatch must be inherit, priority or balanced")
	}

	priorityOrder := strings.TrimSpace(in.PriorityOrder)
	if priorityOrder == "" {
		priorityOrder = SunoGroupPriorityInherit
	}
	switch priorityOrder {
	case SunoGroupPriorityInherit, SunoGroupPriorityHigh, SunoGroupPriorityLow:
	default:
		return SunoGroupInput{}, Invalid("priority_order must be inherit, high or low")
	}

	models := make([]string, 0, len(in.Models))
	for _, m := range in.Models {
		m = strings.TrimSpace(m)
		if m != "" && !slices.Contains(models, m) {
			models = append(models, m)
		}
	}

	allowedTiers := make([]string, 0, len(in.AllowedTiers))
	for _, raw := range in.AllowedTiers {
		t := strings.ToLower(strings.TrimSpace(raw))
		if t == "" {
			continue
		}
		switch t {
		case SunoTierFree, SunoTierPro, SunoTierPremier, SunoTierPlatinum, SunoTierPaid:
		default:
			return SunoGroupInput{}, Invalid("allowed_tiers must contain only free, pro, premier, platinum, or paid")
		}
		if !slices.Contains(allowedTiers, t) {
			allowedTiers = append(allowedTiers, t)
		}
	}

	return SunoGroupInput{
		Name:          name,
		Description:   strings.TrimSpace(in.Description),
		Dispatch:      dispatch,
		PriorityOrder: priorityOrder,
		Models:        models,
		AllowedTiers:  allowedTiers,
	}, nil
}

// isPaidTier reports whether the account's normalized plan tier is paid
// (anything other than "free" / empty).
func isPaidTier(tier string) bool {
	return normalizeTier(tier) != SunoTierFree
}

// groupAllowsTier reports whether an account's normalized plan tier is
// permitted by a group's AllowedTiers list. An empty list is unrestricted.
// Including "paid" in AllowedTiers permits any non-free tier as well as the
// generic "paid" tier.
func groupAllowsTier(allowedTiers []string, accountTier string) bool {
	if len(allowedTiers) == 0 {
		return true
	}
	norm := normalizeTier(accountTier)
	for _, raw := range allowedTiers {
		t := strings.ToLower(strings.TrimSpace(raw))
		if t == "" {
			continue
		}
		if t == norm {
			return true
		}
		if t == SunoTierPaid && norm != SunoTierFree {
			return true
		}
	}
	return false
}

// loadGroup fetches the group record once for scheduling decisions. Returns
// nil when groups is nil, groupID is nil, or the lookup fails.
func loadGroup(ctx context.Context, groups SunoGroupRepo, groupID *uuid.UUID) *SunoGroup {
	if groups == nil || groupID == nil {
		return nil
	}
	g, err := groups.Get(ctx, *groupID)
	if err != nil {
		return nil
	}
	return g
}

// accountMatchesPlanAndGroup checks whether acc satisfies both the route's
// paid-plan requirement and the group's AllowedTiers allowlist (when set).
func accountMatchesPlanAndGroup(acc *SunoAccount, group *SunoGroup, requiresPaid bool) bool {
	if acc == nil {
		return false
	}
	if requiresPaid && !isPaidTier(acc.Tier) {
		return false
	}
	if group != nil && len(group.AllowedTiers) > 0 && !groupAllowsTier(group.AllowedTiers, acc.Tier) {
		return false
	}
	return true
}
