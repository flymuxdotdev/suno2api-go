package biz

import "strings"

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

// accountLacksModel says whether an account's billing shows it cannot use
// a Studio model. An account whose billing was never read, or which lists
// no models, is not held to lack one: the scheduler would otherwise refuse
// every account while the cache is cold.
func accountLacksModel(cached *SunoAccountCachedBilling, studioModel string) bool {
	if studioModel == "" || cached == nil || len(cached.Models) == 0 {
		return false
	}
	for _, m := range cached.Models {
		if strings.EqualFold(strings.TrimSpace(m.MV), studioModel) {
			return false
		}
	}
	return true
}
