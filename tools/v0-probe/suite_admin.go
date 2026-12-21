package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
)

type adminGroupModel struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Description   string   `json:"description"`
	Dispatch      string   `json:"dispatch"`
	PriorityOrder string   `json:"priorityOrder"`
	Models        []string `json:"models"`
	AllowedTiers  []string `json:"allowedTiers"`
}

type adminListGroupsResp struct {
	Groups []adminGroupModel `json:"groups"`
}

type adminAccountModelItem struct {
	Name        string `json:"name"`
	MV          string `json:"mv"`
	Label       string `json:"label"`
	Description string `json:"description"`
	IsDefault   bool   `json:"isDefault"`
}

type adminAccountRef struct {
	ID string `json:"id"`
}

type adminAccountModel struct {
	ID             string                  `json:"id"`
	Name           string                  `json:"name"`
	Note           string                  `json:"note"`
	Tier           string                  `json:"tier"`
	Priority       int                     `json:"priority"`
	Weight         int                     `json:"weight"`
	MaxConcurrency int                     `json:"maxConcurrency"`
	Group          *adminAccountRef        `json:"group"`
	Proxy          *adminAccountRef        `json:"proxy"`
	Models         []adminAccountModelItem `json:"models"`
	ModelMapping   map[string]string       `json:"modelMapping"`
}

type adminListAccountsResp struct {
	Accounts []adminAccountModel `json:"accounts"`
}

var validSunoTiers = map[string]bool{
	"free":     true,
	"pro":      true,
	"premier":  true,
	"platinum": true,
	"paid":     true,
}

func buildAdminCases(st *probeState) []probeCase {
	return []probeCase{
		{
			Suite: "admin", Name: "admin_groups_allowed_tiers", Endpoint: "GET/PATCH /api/admin/suno/groups (allowedTiers)",
			Run: func(ctx context.Context, c *probeClient) (detail string, retErr error) {
				if st.adminToken == "" {
					return "", errSkipCase("no --admin-token or SUNO2API_ADMIN_TOKEN supplied")
				}
				groups, err := adminListGroups(ctx, c, st.adminToken)
				if err != nil {
					return "", err
				}
				for _, g := range groups {
					for _, tier := range g.AllowedTiers {
						if !validSunoTiers[strings.ToLower(strings.TrimSpace(tier))] {
							return "", fmt.Errorf("group %s has unrecognized allowed_tier %q", g.ID, tier)
						}
					}
				}
				if st.adminGroupID == "" {
					return fmt.Sprintf("readonly groups=%d (pass --admin-group-id for write+restore check)", len(groups)), nil
				}

				var target *adminGroupModel
				for i := range groups {
					if groups[i].ID == st.adminGroupID {
						g := groups[i]
						target = &g
						break
					}
				}
				if target == nil {
					return "", fmt.Errorf("group %s not found in /api/admin/suno/groups", st.adminGroupID)
				}

				origTiers := slices.Clone(target.AllowedTiers)
				nextTiers := []string{"pro", "premier"}
				if slices.Equal(origTiers, nextTiers) {
					nextTiers = []string{"pro"}
				}

				patchGroup := func(tiers []string) (*adminGroupModel, error) {
					if tiers == nil {
						tiers = []string{}
					}
					models := target.Models
					if models == nil {
						models = []string{}
					}
					payload := map[string]any{
						"name":          target.Name,
						"description":   target.Description,
						"dispatch":      target.Dispatch,
						"priorityOrder": target.PriorityOrder,
						"models":        models,
						"allowedTiers":  tiers,
					}
					resp, err := c.do(ctx, http.MethodPatch, "/api/admin/suno/groups/"+target.ID, payload, &st.adminToken)
					if err != nil {
						return nil, err
					}
					if resp.Status != http.StatusOK {
						return nil, fmt.Errorf("PATCH group %s HTTP %d: %s", target.ID, resp.Status, compactBody(resp.Body))
					}
					var updated adminGroupModel
					if err := json.Unmarshal(resp.Body, &updated); err != nil {
						return nil, fmt.Errorf("decode updated group: %w", err)
					}
					return &updated, nil
				}

				// Always restore original group allowedTiers before returning.
				mutated := false
				defer func() {
					if !mutated {
						return
					}
					restored, rerr := patchGroup(origTiers)
					if rerr != nil {
						retErr = errors.Join(retErr, fmt.Errorf("restore group %s allowedTiers=%v: %w", target.ID, origTiers, rerr))
						return
					}
					if !slices.Equal(restored.AllowedTiers, origTiers) {
						retErr = errors.Join(retErr, fmt.Errorf("restore group %s mismatch: got %v, want %v", target.ID, restored.AllowedTiers, origTiers))
					}
				}()

				updated, err := patchGroup(nextTiers)
				if err != nil {
					return "", err
				}
				mutated = true
				if !slices.Equal(updated.AllowedTiers, nextTiers) {
					return "", fmt.Errorf("PATCH allowedTiers=%v returned %v", nextTiers, updated.AllowedTiers)
				}

				// Verify persistence via follow-up GET.
				afterList, err := adminListGroups(ctx, c, st.adminToken)
				if err != nil {
					return "", fmt.Errorf("verify GET groups: %w", err)
				}
				found := false
				for _, g := range afterList {
					if g.ID == target.ID {
						found = true
						if !slices.Equal(g.AllowedTiers, nextTiers) {
							return "", fmt.Errorf("GET after PATCH allowedTiers=%v; want %v", g.AllowedTiers, nextTiers)
						}
						break
					}
				}
				if !found {
					return "", fmt.Errorf("group %s missing in follow-up GET", target.ID)
				}
				return fmt.Sprintf("group=%s roundtrip %v -> %v -> restored", shortID(target.ID), origTiers, nextTiers), nil
			},
		},
		{
			Suite: "admin", Name: "admin_account_tier", Endpoint: "GET/PATCH /api/admin/suno/accounts (tier)",
			Run: func(ctx context.Context, c *probeClient) (detail string, retErr error) {
				if st.adminToken == "" {
					return "", errSkipCase("no --admin-token or SUNO2API_ADMIN_TOKEN supplied")
				}
				accounts, err := adminListAccounts(ctx, c, st.adminToken)
				if err != nil {
					return "", err
				}
				for _, a := range accounts {
					if t := strings.ToLower(strings.TrimSpace(a.Tier)); t != "" && !validSunoTiers[t] {
						return "", fmt.Errorf("account %s has unrecognized tier %q", a.ID, a.Tier)
					}
				}
				if st.adminAccountID == "" {
					return fmt.Sprintf("readonly accounts=%d (pass --admin-account-id for write+restore check)", len(accounts)), nil
				}

				var target *adminAccountModel
				for i := range accounts {
					if accounts[i].ID == st.adminAccountID {
						a := accounts[i]
						target = &a
						break
					}
				}
				if target == nil {
					return "", fmt.Errorf("account %s not found in /api/admin/suno/accounts", st.adminAccountID)
				}
				origTier := strings.ToLower(strings.TrimSpace(target.Tier))
				if !validSunoTiers[origTier] {
					return "", fmt.Errorf("account %s has empty/unrestorable tier %q; refusing to mutate", target.ID, target.Tier)
				}
				nextTier := "pro"
				if origTier == "pro" {
					nextTier = "premier"
				}

				patchAccount := func(tier string) (*adminAccountModel, error) {
					groupID := ""
					if target.Group != nil {
						groupID = target.Group.ID
					}
					proxyID := ""
					if target.Proxy != nil {
						proxyID = target.Proxy.ID
					}
					models := target.Models
					if models == nil {
						models = []adminAccountModelItem{}
					}
					mapping := target.ModelMapping
					if mapping == nil {
						mapping = map[string]string{}
					}
					payload := map[string]any{
						"name":           target.Name,
						"note":           target.Note,
						"priority":       target.Priority,
						"weight":         target.Weight,
						"groupId":        groupID,
						"proxyId":        proxyID,
						"models":         models,
						"modelMapping":   mapping,
						"maxConcurrency": target.MaxConcurrency,
						"tier":           tier,
					}
					resp, err := c.do(ctx, http.MethodPatch, "/api/admin/suno/accounts/"+target.ID, payload, &st.adminToken)
					if err != nil {
						return nil, err
					}
					if resp.Status != http.StatusOK {
						return nil, fmt.Errorf("PATCH account %s HTTP %d: %s", target.ID, resp.Status, compactBody(resp.Body))
					}
					var updated adminAccountModel
					if err := json.Unmarshal(resp.Body, &updated); err != nil {
						return nil, fmt.Errorf("decode updated account: %w", err)
					}
					return &updated, nil
				}

				// Always restore original account tier before returning.
				mutated := false
				defer func() {
					if !mutated {
						return
					}
					restored, rerr := patchAccount(origTier)
					if rerr != nil {
						retErr = errors.Join(retErr, fmt.Errorf("restore account %s tier=%q: %w", target.ID, origTier, rerr))
						return
					}
					if strings.ToLower(strings.TrimSpace(restored.Tier)) != origTier {
						retErr = errors.Join(retErr, fmt.Errorf("restore account %s tier mismatch: got %q, want %q", target.ID, restored.Tier, origTier))
					}
				}()

				updated, err := patchAccount(nextTier)
				if err != nil {
					return "", err
				}
				mutated = true
				if strings.ToLower(strings.TrimSpace(updated.Tier)) != nextTier {
					return "", fmt.Errorf("PATCH tier=%q returned %q", nextTier, updated.Tier)
				}

				// Verify persistence via follow-up GET.
				afterList, err := adminListAccounts(ctx, c, st.adminToken)
				if err != nil {
					return "", fmt.Errorf("verify GET accounts: %w", err)
				}
				found := false
				for _, a := range afterList {
					if a.ID == target.ID {
						found = true
						if strings.ToLower(strings.TrimSpace(a.Tier)) != nextTier {
							return "", fmt.Errorf("GET after PATCH tier=%q; want %q", a.Tier, nextTier)
						}
						break
					}
				}
				if !found {
					return "", fmt.Errorf("account %s missing in follow-up GET", target.ID)
				}
				return fmt.Sprintf("account=%s roundtrip %s -> %s -> restored", shortID(target.ID), origTier, nextTier), nil
			},
		},
	}
}

func adminListGroups(ctx context.Context, c *probeClient, token string) ([]adminGroupModel, error) {
	resp, err := c.do(ctx, http.MethodGet, "/api/admin/suno/groups", nil, &token)
	if err != nil {
		return nil, err
	}
	if resp.Status != http.StatusOK {
		return nil, fmt.Errorf("GET /api/admin/suno/groups HTTP %d: %s", resp.Status, compactBody(resp.Body))
	}
	var out adminListGroupsResp
	if err := json.Unmarshal(resp.Body, &out); err != nil {
		return nil, fmt.Errorf("decode groups: %w", err)
	}
	return out.Groups, nil
}

func adminListAccounts(ctx context.Context, c *probeClient, token string) ([]adminAccountModel, error) {
	resp, err := c.do(ctx, http.MethodGet, "/api/admin/suno/accounts", nil, &token)
	if err != nil {
		return nil, err
	}
	if resp.Status != http.StatusOK {
		return nil, fmt.Errorf("GET /api/admin/suno/accounts HTTP %d: %s", resp.Status, compactBody(resp.Body))
	}
	var out adminListAccountsResp
	if err := json.Unmarshal(resp.Body, &out); err != nil {
		return nil, fmt.Errorf("decode accounts: %w", err)
	}
	return out.Accounts, nil
}

func shortID(id string) string {
	if len(id) <= 8 {
		return id
	}
	return id[:8]
}
