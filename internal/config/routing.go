package config

import "strings"

// baselineRoutes maps a cheaper model prefix to the frontier model it
// displaces. The baseline is the counterfactual used for the live
// dollars-saved estimate until Phase 2's router records explicit decisions.
var baselineRoutes = []struct {
	prefix   string
	baseline string
}{
	{"claude-haiku", "claude-sonnet-4"},
	{"claude-3-5-haiku", "claude-sonnet-4"},
	{"claude-3-haiku", "claude-sonnet-4"},
	{"gpt-4o-mini", "gpt-4o"},
	{"o4-mini", "o3"},
}

// BaselineModel returns the frontier model a cheaper model displaces, or an
// empty string when the model is not a known down-route. The longest matching
// prefix wins, so aliases such as claude-haiku-4 resolve deterministically.
func BaselineModel(model string) string {
	m := strings.ToLower(strings.TrimSpace(model))
	matched := ""
	baseline := ""
	for _, route := range baselineRoutes {
		if strings.HasPrefix(m, route.prefix) && len(route.prefix) > len(matched) {
			matched = route.prefix
			baseline = route.baseline
		}
	}
	return baseline
}
