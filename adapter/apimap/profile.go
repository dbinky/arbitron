package apimap

import (
	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/domain/provider"
)

// Profile projects a stored profile. An empty selection mode reads as pinned,
// exactly as the MCP profile tools report it (adapter/mcp/tools_profile.go:profileMetaOf).
func Profile(p provider.Profile) apidto.Profile {
	mode := string(p.SelectionMode)
	if mode == "" {
		mode = string(provider.SelectionPinned)
	}
	var target *apidto.FollowTarget
	if p.FollowTarget != nil {
		target = &apidto.FollowTarget{Provider: p.FollowTarget.Provider, Tier: p.FollowTarget.Tier}
	}
	return apidto.Profile{
		Alias:         p.Alias,
		SelectionMode: mode,
		FollowTarget:  target,
		Revision:      p.Revision,
		Kind:          string(p.Kind),
		ConnectionRef: p.ConnectionRef,
		Model:         p.Model,
		Backend:       p.Backend,
		AllowedTools:  p.AllowedTools,
		ContextWindow: string(p.ContextWindow),
		Effort:        string(p.Effort),
	}
}

// Profiles projects a list; the result is never nil.
func Profiles(ps []provider.Profile) []apidto.Profile {
	out := make([]apidto.Profile, 0, len(ps))
	for _, p := range ps {
		out = append(out, Profile(p))
	}
	return out
}

// ProfileMutation is the {status, profile, effective} echo of a write.
func ProfileMutation(status string, p provider.Profile, e provider.Effective) apidto.ProfileMutation {
	return apidto.ProfileMutation{
		Status:    status,
		Profile:   Profile(p),
		Effective: apidto.ProfileEffective{ContextWindow: string(e.ContextWindow), Effort: string(e.Effort)},
	}
}

// CapabilityRules projects the ruleset with the same nil-handling as the MCP
// provider_capabilities tool: nil tier/effort lists stay nil (omitted), model
// overrides and effort floors appear only when non-empty.
func CapabilityRules(r provider.CapabilityRules) apidto.CapabilityRules {
	desc := r.Describe()
	out := make(apidto.CapabilityRules, len(desc))
	for name, bc := range desc {
		body := apidto.BackendCapability{
			Backend:      bc.Backend,
			ContextTiers: profileTierStrings(bc.ContextTiers),
			EffortLevels: profileEffortStrings(bc.EffortLevels),
		}
		if len(bc.ModelOverrides) > 0 {
			body.ModelOverrides = make(map[string]apidto.ModelCapability, len(bc.ModelOverrides))
			for model, mc := range bc.ModelOverrides {
				mb := apidto.ModelCapability{
					ContextTiers: profileTierStrings(mc.ContextTiers),
					EffortLevels: profileEffortStrings(mc.EffortLevels),
				}
				if len(mc.EffortFloor) > 0 {
					mb.EffortFloor = make(map[string]string, len(mc.EffortFloor))
					for from, to := range mc.EffortFloor {
						mb.EffortFloor[string(from)] = string(to)
					}
				}
				body.ModelOverrides[model] = mb
			}
		}
		out[name] = body
	}
	return out
}

func profileTierStrings(tiers []provider.ContextWindow) []string {
	if tiers == nil {
		return nil
	}
	out := make([]string, len(tiers))
	for i, t := range tiers {
		out[i] = string(t)
	}
	return out
}

func profileEffortStrings(levels []provider.Effort) []string {
	if levels == nil {
		return nil
	}
	out := make([]string, len(levels))
	for i, e := range levels {
		out[i] = string(e)
	}
	return out
}
