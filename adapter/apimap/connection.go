package apimap

import (
	"strings"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/domain/provider"
)

// Connection projects connection metadata for REST. The base URL and any
// URL-valued extra (including opaque/userinfo forms) pass through RedactURLCredentials;
// credential-looking extra keys are masked before values are projected; ConfigRevision and key
// material are never projected.
func Connection(c provider.Connection) apidto.Connection {
	return apidto.Connection{
		Name:     c.Name,
		Provider: c.Provider,
		BaseURL:  RedactURLCredentials(c.BaseURL),
		Extras:   connectionExtras(c.Extras),
	}
}

func connectionExtras(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		if secretLookingKey(k) {
			v = RedactedURLValue
		} else if strings.Contains(v, "://") || strings.Contains(v, "@") {
			v = RedactURLCredentials(v)
		}
		out[k] = v
	}
	return out
}

// Connections projects a list; the result is never nil.
func Connections(cs []provider.Connection) []apidto.Connection {
	out := make([]apidto.Connection, 0, len(cs))
	for _, c := range cs {
		out = append(out, Connection(c))
	}
	return out
}

// DiscoveryView projects a discovery result with camelCase keys. Models and
// every EffortView.Levels are never nil.
func DiscoveryView(v provider.DiscoveryView) apidto.DiscoveryView {
	models := make([]apidto.DiscoveredModel, 0, len(v.Models))
	for _, m := range v.Models {
		models = append(models, apidto.DiscoveredModel{
			ID:              m.ID,
			Family:          m.Family,
			Tasks:           discoveryFacts(m.Tasks),
			Backends:        discoveryFacts(m.Backends),
			ContextTokens:   discoveryLimit(m.ContextTokens),
			OutputTokens:    discoveryLimit(m.OutputTokens),
			Efforts:         discoveryEfforts(m.Efforts),
			Reasoning:       discoveryFact(m.Reasoning),
			RequestSettings: discoveryFacts(m.RequestSettings),
		})
	}
	return apidto.DiscoveryView{
		Connection:       v.Connection,
		Provider:         v.Provider,
		ListingSupported: v.ListingSupported,
		Note:             v.Note,
		Models:           models,
	}
}

func discoveryFact(f provider.FactView) apidto.FactView {
	return apidto.FactView{Support: f.Support, Evidence: f.Evidence}
}

func discoveryFacts(m map[string]provider.FactView) map[string]apidto.FactView {
	if m == nil {
		return nil
	}
	out := make(map[string]apidto.FactView, len(m))
	for k, f := range m {
		out[k] = discoveryFact(f)
	}
	return out
}

func discoveryLimit(l provider.LimitView) apidto.LimitView {
	return apidto.LimitView{Known: l.Known, Tokens: l.Tokens, Evidence: l.Evidence}
}

func discoveryEfforts(m map[string]provider.EffortView) map[string]apidto.EffortView {
	if m == nil {
		return nil
	}
	out := make(map[string]apidto.EffortView, len(m))
	for k, e := range m {
		levels := make([]string, 0, len(e.Levels))
		levels = append(levels, e.Levels...)
		out[k] = apidto.EffortView{Known: e.Known, Levels: levels, Evidence: e.Evidence}
	}
	return out
}
