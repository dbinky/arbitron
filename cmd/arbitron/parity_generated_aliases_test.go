package main

import (
	"testing"

	"github.com/arbitron/arbitron/adapter/apiparity"
	"github.com/stretchr/testify/require"
)

func TestParityFixtures_GeneratedAliasesUseDurableProducers(t *testing.T) {
	pinParityWorldEnv(t)
	for _, name := range []string{"schedule_create/success", "schedule_update/success", "token_create/success", "workflow_layout_retry/retry-success", "instance_layout_retry/retry-success", "interactive_abandon_session/resolution-success", "model_catalog_refresh/offline"} {
		t.Run(name, func(t *testing.T) {
			c := parityFixtureNamed(t, name)
			factory := c.NewWorld
			if factory == nil {
				factory = bootParityWorld
			}
			mw, rw := factory(t), factory(t)
			in, cp := runParityCase(t, c, mw, rw)
			require.Empty(t, validateParityExpected(c, in, cp))
			rules, problems := deriveRules(c.Tool, in, cp)
			require.Empty(t, problems)
			for _, rule := range rules {
				if c.Tool == "model_catalog_refresh" && rule.Path == "$.changes" {
					continue // apimap.RefreshReport allocates [] where MCP emits null
				}
				require.NotEqual(t, apiparity.KindChangedValue, rule.Kind, "generated values must alias from their producer, not become compatibility rules: %+v", rule)
			}
		})
	}
}
