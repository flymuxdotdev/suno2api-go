package biz

import (
	"fmt"
	"sort"
	"strings"

	"github.com/google/uuid"
)

// Studio's names for the models the /v0/ API offers (its "mv"). An
// account's billing lists the models it may use by these names.
const (
	StudioModelV61     = "chirp-junco"
	StudioModelV61Wild = "chirp-junco-wild"
	StudioModelV6      = "chirp-hawk"
	StudioModelV6Mini  = "chirp-goose"
	StudioModelV6Wild  = "chirp-hawk-wild"
)

// IsWildStudioModel reports whether mv is a Suno "-wild" model (such as
// chirp-hawk-wild / v6-wild or chirp-junco-wild / v6.1-wild).
//
// Live-verified against Suno Studio: native `user_uploaded_midi_id` only works
// on `-wild` models; non-`-wild` models return HTTP 200 but ignore the MIDI.
func IsWildStudioModel(mv string) bool {
	m := strings.ToLower(strings.TrimSpace(mv))
	if m == "" {
		return false
	}
	return m == StudioModelV6Wild || m == StudioModelV61Wild || strings.HasSuffix(m, "-wild")
}

// StudioModelFor names the Studio model a /v0/ model name stands for. Only ""
// and "auto" default to v6 (chirp-hawk); known preset /v0/ aliases and their 5
// preset chirp-* MVs normalize to their canonical Studio MV, and any unknown
// model name (such as v6.2, v7, or an unknown chirp-*) is preserved verbatim
// without silently falling back to v6.
func StudioModelFor(model string) string {
	trimmed := strings.TrimSpace(model)
	switch strings.ToLower(trimmed) {
	case "", "auto", "v6", StudioModelV6:
		return StudioModelV6
	case "v6.1", StudioModelV61:
		return StudioModelV61
	case "v6.1-wild", StudioModelV61Wild:
		return StudioModelV61Wild
	case "v6-mini", StudioModelV6Mini:
		return StudioModelV6Mini
	case "v6-wild", StudioModelV6Wild:
		return StudioModelV6Wild
	default:
		return trimmed
	}
}

// studioModelForMappingTarget resolves the right-hand side of a model mapping.
// Known /v0/ aliases normalize to their Studio MV, while any custom or
// unknown target is passed through verbatim without falling back to v6.
func studioModelForMappingTarget(target string) string {
	return StudioModelFor(target)
}

func isPresetStudioMV(mv string) bool {
	switch strings.ToLower(strings.TrimSpace(mv)) {
	case StudioModelV6, StudioModelV61, StudioModelV61Wild, StudioModelV6Mini, StudioModelV6Wild:
		return true
	default:
		return false
	}
}

func isPresetModelOrMV(model string) bool {
	switch strings.ToLower(strings.TrimSpace(model)) {
	case "", "auto", "v6", "v6.1", "v6.1-wild", "v6-mini", "v6-wild",
		StudioModelV6, StudioModelV61, StudioModelV61Wild, StudioModelV6Mini, StudioModelV6Wild:
		return true
	default:
		return false
	}
}

// V0ModelAlias converts a known Studio MV (e.g. "chirp-hawk") back to its
// public /v0/ alias ("v6"), passing unknown or custom model names through
// verbatim.
func V0ModelAlias(mv string) string {
	if alias := v0AliasForStudioModel(mv); alias != "" {
		return alias
	}
	return strings.TrimSpace(mv)
}

// KnownStudioMV returns the canonical Suno Studio MV when model is a known
// preset /v0/ alias (v6, v6.1, v6.1-wild, v6-mini, v6-wild) or a "chirp-*"
// Studio identifier, and "" for unknown custom model names.
func KnownStudioMV(model string) string {
	trimmed := strings.TrimSpace(model)
	if trimmed == "" || strings.EqualFold(trimmed, "auto") {
		return ""
	}
	if isPresetModelOrMV(trimmed) {
		return StudioModelFor(trimmed)
	}
	if strings.HasPrefix(strings.ToLower(trimmed), "chirp-") {
		return trimmed
	}
	return ""
}

// V0Model represents one publicly discoverable generation model served by
// GET /v0/models and GET /v1/models.
type V0Model struct {
	ID          string
	MV          string
	DisplayName string
	IsDefault   bool
}

// AggregateV0Models computes the effective public model catalog for a client
// API key scoped to groupID (or the entire pool when groupID is nil) from all
// active accounts and any active global model mapping.
//
// Account status filtering and global model mapping resolution follow the same
// rules as live scheduling (selectCandidates + ResolveAccountModel): disabled
// and error accounts are excluded while temporarily cooled-down active accounts
// remain listed; account-level model_mapping takes precedence over whitelist
// entries for the same model ID; and a global mapping source is exposed if and
// only if at least one candidate account can actually serve its target via
// ResolveAccountModel.
func AggregateV0Models(accounts []*SunoAccount, groupID *uuid.UUID, globalMapping map[string]string) []V0Model {
	byKey := make(map[string]*V0Model)
	eligible := make([]*SunoAccount, 0, len(accounts))

	for _, a := range accounts {
		if a == nil || a.Status != SunoAccountStatusActive {
			continue
		}
		if groupID != nil && *groupID != uuid.Nil {
			if a.GroupID == nil || *a.GroupID != *groupID {
				continue
			}
		}
		eligible = append(eligible, a)

		if len(a.Models) == 0 && len(a.ModelMapping) == 0 {
			for _, m := range DefaultV0AccountModels() {
				mergeV0Model(byKey, V0Model{
					ID:          m.Name,
					MV:          m.MV,
					DisplayName: m.Label,
					IsDefault:   m.IsDefault,
				})
			}
			continue
		}

		accModels := make(map[string]*V0Model)
		accountModelMV := make(map[string]string, len(a.Models))
		for _, m := range a.Models {
			id := strings.TrimSpace(m.Name)
			mv := strings.TrimSpace(m.MV)
			if id == "" && mv != "" {
				id = V0ModelAlias(mv)
			}
			if id == "" {
				continue
			}
			if mv == "" {
				mv = KnownStudioMV(id)
			}
			if mv != "" {
				accountModelMV[strings.ToLower(id)] = mv
			}
			mergeV0Model(accModels, V0Model{
				ID:          id,
				MV:          mv,
				DisplayName: strings.TrimSpace(m.Label),
				IsDefault:   m.IsDefault,
			})
		}

		if len(a.ModelMapping) > 0 {
			keys := make([]string, 0, len(a.ModelMapping))
			for from := range a.ModelMapping {
				keys = append(keys, from)
			}
			sort.Strings(keys)
			for _, rawFrom := range keys {
				from := strings.TrimSpace(rawFrom)
				to := strings.TrimSpace(a.ModelMapping[rawFrom])
				if from == "" {
					continue
				}
				mappedMV := resolveMappedTargetMV(to, accountModelMV)
				key := strings.ToLower(from)
				if existing, ok := accModels[key]; ok {
					// Account model_mapping takes precedence over whitelist entries
					// for the same model ID, matching ResolveAccountModel.
					existing.MV = mappedMV
				} else {
					accModels[key] = &V0Model{
						ID:          from,
						MV:          mappedMV,
						DisplayName: from,
					}
				}
			}
		}

		accKeys := make([]string, 0, len(accModels))
		for k := range accModels {
			accKeys = append(accKeys, k)
		}
		sort.Strings(accKeys)
		for _, k := range accKeys {
			mergeV0Model(byKey, *accModels[k])
		}
	}

	if len(globalMapping) > 0 && len(eligible) > 0 {
		keys := make([]string, 0, len(globalMapping))
		for from := range globalMapping {
			keys = append(keys, from)
		}
		sort.Strings(keys)
		for _, rawFrom := range keys {
			from := strings.TrimSpace(rawFrom)
			to := strings.TrimSpace(globalMapping[rawFrom])
			if from == "" || to == "" {
				continue
			}
			targetMV := StudioModelFor(to)
			matched := false
			resolvedMV := ""
			for _, acct := range eligible {
				actualMV, allowed := ResolveAccountModel(acct, to, targetMV)
				if !allowed {
					continue
				}
				matched = true
				if kmv := KnownStudioMV(actualMV); kmv != "" {
					resolvedMV = kmv
					break
				}
			}
			if !matched {
				// ApplyGlobalModelMapping rewrites any request for `from` to `to`
				// before account scheduling; if no active candidate can serve `to`,
				// `from` itself is unreachable even if accounts originally listed it.
				delete(byKey, strings.ToLower(from))
				continue
			}
			key := strings.ToLower(from)
			if existing, ok := byKey[key]; ok {
				existing.MV = resolvedMV
			} else {
				byKey[key] = &V0Model{
					ID:          from,
					MV:          resolvedMV,
					DisplayName: from,
				}
			}
		}
	}

	out := make([]V0Model, 0, len(byKey))
	for _, m := range byKey {
		out = append(out, *m)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsDefault != out[j].IsDefault {
			return out[i].IsDefault
		}
		ri, rj := presetV0ModelRank(out[i].ID), presetV0ModelRank(out[j].ID)
		if ri != rj {
			return ri < rj
		}
		li, lj := strings.ToLower(out[i].ID), strings.ToLower(out[j].ID)
		if li != lj {
			return li < lj
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func mergeV0Model(byKey map[string]*V0Model, m V0Model) {
	id := strings.TrimSpace(m.ID)
	if id == "" {
		return
	}
	mv := strings.TrimSpace(m.MV)
	displayName := strings.TrimSpace(m.DisplayName)
	if displayName == "" {
		displayName = id
	}
	key := strings.ToLower(id)
	if existing, ok := byKey[key]; ok {
		if existing.MV == "" && mv != "" {
			existing.MV = mv
		}
		if (existing.DisplayName == "" || strings.EqualFold(existing.DisplayName, existing.ID)) &&
			displayName != "" && !strings.EqualFold(displayName, id) {
			existing.DisplayName = displayName
		}
		if m.IsDefault {
			existing.IsDefault = true
		}
		return
	}
	byKey[key] = &V0Model{
		ID:          id,
		MV:          mv,
		DisplayName: displayName,
		IsDefault:   m.IsDefault,
	}
}

func resolveMappedTargetMV(to string, accountModelMV map[string]string) string {
	to = strings.TrimSpace(to)
	if to == "" {
		return ""
	}
	if strings.EqualFold(to, "auto") {
		return StudioModelV6
	}
	if mv := KnownStudioMV(to); mv != "" {
		return mv
	}
	if accountModelMV != nil {
		if mv, ok := accountModelMV[strings.ToLower(to)]; ok && mv != "" {
			return mv
		}
	}
	return ""
}

func presetV0ModelRank(id string) int {
	switch strings.ToLower(strings.TrimSpace(id)) {
	case "v6":
		return 0
	case "v6.1":
		return 1
	case "v6.1-wild":
		return 2
	case "v6-mini":
		return 3
	case "v6-wild":
		return 4
	default:
		return 5
	}
}

// DefaultV0AccountModels returns the standard preset /v0/ model catalog.
func DefaultV0AccountModels() []SunoAccountModel {
	return []SunoAccountModel{
		{Name: "v6", MV: StudioModelV6, Label: "Suno v6", IsDefault: true},
		{Name: "v6.1", MV: StudioModelV61, Label: "Suno v6.1"},
		{Name: "v6.1-wild", MV: StudioModelV61Wild, Label: "Suno v6.1 Wild"},
		{Name: "v6-mini", MV: StudioModelV6Mini, Label: "Suno v6 Mini"},
		{Name: "v6-wild", MV: StudioModelV6Wild, Label: "Suno v6 Wild"},
	}
}

func v0AliasForStudioModel(mv string) string {
	switch strings.ToLower(strings.TrimSpace(mv)) {
	case StudioModelV61:
		return "v6.1"
	case StudioModelV61Wild:
		return "v6.1-wild"
	case StudioModelV6:
		return "v6"
	case StudioModelV6Mini:
		return "v6-mini"
	case StudioModelV6Wild:
		return "v6-wild"
	default:
		return ""
	}
}

func mappingLookupCandidates(req, defMV string) []string {
	var out []string
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" {
			return
		}
		for _, existing := range out {
			if strings.EqualFold(existing, s) {
				return
			}
		}
		out = append(out, s)
	}
	if req != "" {
		add(req)
		if isPresetModelOrMV(req) {
			add(defMV)
			add(v0AliasForStudioModel(defMV))
		}
		return out
	}
	add(v0AliasForStudioModel(defMV))
	add(defMV)
	return out
}

// ValidateAndNormalizeModelMapping trims keys/values, rejects '*' (model names
// match exactly) and duplicate case-insensitive sources, and returns nil for
// empty maps.
func ValidateAndNormalizeModelMapping(in map[string]string) (map[string]string, error) {
	if len(in) == 0 {
		return nil, nil
	}
	// Iterate in sorted order for deterministic duplicate detection.
	keys := make([]string, 0, len(in))
	for k := range in {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	out := make(map[string]string, len(in))
	seenLower := make(map[string]string, len(in))
	for _, rawFrom := range keys {
		from := strings.TrimSpace(rawFrom)
		to := strings.TrimSpace(in[rawFrom])
		if from == "" && to == "" {
			continue
		}
		if from == "" || to == "" {
			return nil, Invalid("model_mapping entry must specify both source and target model")
		}
		if strings.ContainsRune(from, '*') || strings.ContainsRune(to, '*') {
			return nil, Invalid(fmt.Sprintf("invalid model_mapping entry %q -> %q: model names must be exact, '*' is not supported", from, to))
		}
		lower := strings.ToLower(from)
		if prev, dup := seenLower[lower]; dup {
			return nil, Invalid(fmt.Sprintf("duplicate model_mapping source %q (conflicts with %q)", from, prev))
		}
		seenLower[lower] = from
		out[from] = to
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// matchModelMapping finds the target for candidate in mapping by exact,
// case-insensitive model name.
func matchModelMapping(mapping map[string]string, candidate string) (string, bool) {
	cand := strings.TrimSpace(candidate)
	if cand == "" || len(mapping) == 0 {
		return "", false
	}
	for from, to := range mapping {
		if strings.EqualFold(strings.TrimSpace(from), cand) {
			return to, true
		}
	}
	return "", false
}

// ResolveAccountModel determines whether acc can serve a route's requested
// model and returns the actual Studio MV to send upstream.
// Non-generation routes (both requestedModel and defaultStudioMV empty) are
// always allowed without rewriting.
//
// Resolution order:
//  1. Account ModelMapping: if matched, allow and return mapped target (known
//     aliases normalized, custom targets passed through verbatim).
//  2. Account Models whitelist: if matched, allow and return entry's MV.
//     If either Models or ModelMapping is non-empty, unmatched models are
//     strictly rejected.
//  3. Empty account (both Models and ModelMapping empty): allow only preset
//     models (including "" / "auto" defaulting to v6 / chirp-hawk). Unknown
//     models (e.g. v6.2, v7, unknown chirp-*) are rejected.
func ResolveAccountModel(acc *SunoAccount, requestedModel, defaultStudioMV string) (actualMV string, allowed bool) {
	req := strings.TrimSpace(requestedModel)
	defMV := strings.TrimSpace(defaultStudioMV)
	if req == "" && defMV == "" {
		return "", true
	}
	if defMV == "" {
		defMV = StudioModelFor(req)
	}
	if acc == nil {
		if isPresetModelOrMV(req) && isPresetStudioMV(defMV) {
			return defMV, true
		}
		return "", false
	}
	if len(acc.ModelMapping) > 0 {
		for _, cand := range mappingLookupCandidates(req, defMV) {
			if target, ok := matchModelMapping(acc.ModelMapping, cand); ok {
				return studioModelForMappingTarget(target), true
			}
		}
	}
	if len(acc.Models) > 0 {
		if mv, ok := matchAccountModel(acc, req, defMV); ok {
			return mv, true
		}
	}
	if len(acc.Models) > 0 || len(acc.ModelMapping) > 0 {
		return "", false
	}
	if isPresetModelOrMV(req) && isPresetStudioMV(defMV) {
		return defMV, true
	}
	return "", false
}

// EffectiveAccountDisplayModel returns the user-facing target model name after
// applying any account-level model_mapping rule on acc. When no account-level
// rewrite matches, it returns routeModel unchanged (never replacing a /v0/
// alias such as "v6" with its internal Studio MV "chirp-hawk").
func EffectiveAccountDisplayModel(acc *SunoAccount, routeModel, requiredStudioMV string) string {
	base := strings.TrimSpace(routeModel)
	if acc == nil || len(acc.ModelMapping) == 0 {
		return base
	}
	defMV := strings.TrimSpace(requiredStudioMV)
	if defMV == "" && base != "" {
		defMV = StudioModelFor(base)
	}
	for _, cand := range mappingLookupCandidates(base, defMV) {
		if target, ok := matchModelMapping(acc.ModelMapping, cand); ok {
			if alias := v0AliasForStudioModel(target); alias != "" {
				return alias
			}
			return strings.TrimSpace(target)
		}
	}
	return base
}

// ResolveUpstreamMV returns the Studio MV to submit upstream for acc given
// the client's requested model name, honoring account-level model_mapping and
// custom whitelist entries.
func ResolveUpstreamMV(acc *SunoAccount, requestedModel string) string {
	req := strings.TrimSpace(requestedModel)
	defMV := StudioModelFor(req)
	if acc != nil && len(acc.ModelMapping) > 0 {
		for _, cand := range mappingLookupCandidates(req, defMV) {
			if target, ok := matchModelMapping(acc.ModelMapping, cand); ok {
				return studioModelForMappingTarget(target)
			}
		}
	}
	if acc != nil && len(acc.Models) > 0 {
		if mv, ok := matchAccountModel(acc, req, defMV); ok {
			return mv
		}
	}
	return defMV
}

// matchAccountModel checks whether acc.Models explicitly lists the requested or
// default Studio model, returning the matched entry's Studio MV so custom model
// names preserve their configured MV instead of falling back to the default MV.
func matchAccountModel(acc *SunoAccount, requestedModel, defaultStudioMV string) (string, bool) {
	if acc == nil || len(acc.Models) == 0 {
		return "", false
	}
	req := strings.TrimSpace(requestedModel)
	if req != "" && !isPresetModelOrMV(req) {
		for _, m := range acc.Models {
			mv := strings.TrimSpace(m.MV)
			name := strings.TrimSpace(m.Name)
			if strings.EqualFold(mv, req) || strings.EqualFold(name, req) {
				if mv != "" {
					return mv, true
				}
				return req, true
			}
		}
		return "", false
	}
	target := strings.ToLower(strings.TrimSpace(defaultStudioMV))
	if target == "" {
		return "", false
	}
	for _, m := range acc.Models {
		mvRaw := strings.TrimSpace(m.MV)
		name := strings.TrimSpace(m.Name)
		if strings.ToLower(mvRaw) == target {
			return mvRaw, true
		}
		if req != "" && strings.EqualFold(name, req) {
			if mvRaw != "" {
				return mvRaw, true
			}
			return defaultStudioMV, true
		}
		if mvRaw == "" && name != "" && strings.EqualFold(StudioModelFor(name), target) {
			return defaultStudioMV, true
		}
	}
	return "", false
}

// normalizeAccountModels trims, fills missing MV/Name/Label from canonical
// aliases, and deduplicates by Studio MV while preserving order.
func normalizeAccountModels(in []SunoAccountModel) []SunoAccountModel {
	if len(in) == 0 {
		return nil
	}
	out := make([]SunoAccountModel, 0, len(in))
	seen := make(map[string]struct{}, len(in))
	for _, m := range in {
		mv := strings.TrimSpace(m.MV)
		name := strings.TrimSpace(m.Name)
		if mv == "" && name == "" {
			continue
		}
		if mv == "" {
			mv = studioModelForMappingTarget(name)
		}
		if name == "" {
			name = mv
		}
		key := strings.ToLower(mv)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		label := strings.TrimSpace(m.Label)
		if label == "" {
			label = name
		}
		out = append(out, SunoAccountModel{
			Name:        name,
			MV:          mv,
			Label:       label,
			Description: strings.TrimSpace(m.Description),
			IsDefault:   m.IsDefault,
		})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
