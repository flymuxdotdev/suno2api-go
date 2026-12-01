package biz

import (
	"fmt"
	"sort"
	"strings"
)

// Studio's names for the models the /v0/ API offers (its "mv"). An
// account's billing lists the models it may use by these names.
const (
	StudioModelV6     = "chirp-hawk"
	StudioModelV6Mini = "chirp-goose"
	StudioModelV6Wild = "chirp-hawk-wild"
)

// StudioModelFor names the Studio model a /v0/ model name stands for. A
// request that names none, or one the gateway does not know, is made with
// v6; a Studio name (chirp-*) is taken as it is.
func StudioModelFor(model string) string {
	m := strings.ToLower(strings.TrimSpace(model))
	switch m {
	case "", "auto", "v6":
		return StudioModelV6
	case "v6-mini":
		return StudioModelV6Mini
	case "v6-wild":
		return StudioModelV6Wild
	default:
		if strings.HasPrefix(m, "chirp-") {
			return m
		}
		return StudioModelV6
	}
}

// studioModelForMappingTarget resolves the right-hand side of a model mapping.
// Known /v0/ aliases normalize to their Studio MV, while any custom or
// chirp-* target is passed through verbatim without falling back to v6.
func studioModelForMappingTarget(target string) string {
	trimmed := strings.TrimSpace(target)
	switch strings.ToLower(trimmed) {
	case "", "auto", "v6":
		return StudioModelV6
	case "v6-mini":
		return StudioModelV6Mini
	case "v6-wild":
		return StudioModelV6Wild
	default:
		return trimmed
	}
}

func isKnownModelOrStudioMV(model string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	switch m {
	case "", "auto", "v6", "v6-mini", "v6-wild":
		return true
	default:
		return strings.HasPrefix(m, "chirp-")
	}
}

func v0AliasForStudioModel(mv string) string {
	switch strings.ToLower(strings.TrimSpace(mv)) {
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
		if isKnownModelOrStudioMV(req) {
			add(defMV)
			add(v0AliasForStudioModel(defMV))
		}
		return out
	}
	add(v0AliasForStudioModel(defMV))
	add(defMV)
	return out
}

// IsValidModelWildcard reports whether pattern has at most one '*' and only at
// the end.
func IsValidModelWildcard(pattern string) bool {
	idx := strings.IndexByte(pattern, '*')
	if idx == -1 {
		return true
	}
	return idx == len(pattern)-1 && strings.LastIndexByte(pattern, '*') == idx
}

// ValidateAndNormalizeModelMapping trims keys/values, rejects invalid wildcard
// patterns or duplicate case-insensitive sources, and returns nil for empty maps.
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
		if !IsValidModelWildcard(from) {
			return nil, Invalid(fmt.Sprintf("invalid model_mapping pattern %q: wildcard * is only allowed at the end", from))
		}
		if strings.ContainsRune(to, '*') {
			return nil, Invalid(fmt.Sprintf("invalid model_mapping target %q: wildcard * is not allowed in target", to))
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

// matchModelMapping finds the target for candidate in mapping: exact
// case-insensitive match first, then longest prefix wildcard ("prefix*").
func matchModelMapping(mapping map[string]string, candidate string) (string, bool) {
	cand := strings.ToLower(strings.TrimSpace(candidate))
	if cand == "" || len(mapping) == 0 {
		return "", false
	}
	var bestFrom string
	var bestTo string
	bestPrefixLen := -1
	for from, to := range mapping {
		f := strings.ToLower(strings.TrimSpace(from))
		if f == "" {
			continue
		}
		if !strings.HasSuffix(f, "*") {
			if f == cand {
				return to, true
			}
			continue
		}
		prefix := strings.TrimSuffix(f, "*")
		if strings.HasPrefix(cand, prefix) {
			if len(prefix) > bestPrefixLen || (len(prefix) == bestPrefixLen && f < bestFrom) {
				bestPrefixLen = len(prefix)
				bestFrom = f
				bestTo = to
			}
		}
	}
	if bestPrefixLen >= 0 {
		return bestTo, true
	}
	return "", false
}

// ResolveAccountModel determines whether acc can serve a route's requested
// model and returns the actual Studio MV to send upstream.
// Non-generation routes (both requestedModel and defaultStudioMV empty) are
// always allowed without rewriting.
func ResolveAccountModel(acc *SunoAccount, requestedModel, defaultStudioMV string) (actualMV string, allowed bool) {
	req := strings.TrimSpace(requestedModel)
	defMV := strings.TrimSpace(defaultStudioMV)
	if req == "" && defMV == "" {
		return "", true
	}
	if defMV == "" {
		defMV = StudioModelFor(req)
	}
	if acc == nil || (len(acc.Models) == 0 && len(acc.ModelMapping) == 0) {
		return defMV, true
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
	if req != "" && !isKnownModelOrStudioMV(req) {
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
		if strings.ToLower(mvRaw) == target {
			return mvRaw, true
		}
		if mvRaw == "" {
			if name := strings.TrimSpace(m.Name); name != "" && strings.EqualFold(StudioModelFor(name), target) {
				return defaultStudioMV, true
			}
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
