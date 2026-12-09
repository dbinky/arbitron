package apimap

import (
	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/domain/modelidentity"
)

// IdentityPolicy projects the policy with camelCase keys and non-nil lists.
func IdentityPolicy(p modelidentity.IdentityPolicy) apidto.IdentityPolicy {
	out := apidto.IdentityPolicy{Revision: p.Revision, Rules: make([]apidto.PatternRule, 0, len(p.Rules))}
	for _, r := range p.Rules {
		out.Rules = append(out.Rules, apidto.PatternRule{
			Providers:     append([]string{}, r.Providers...),
			Tier:          r.Tier,
			Pattern:       r.Pattern,
			VersionGroups: append([]int{}, r.VersionGroups...),
		})
	}
	return out
}
