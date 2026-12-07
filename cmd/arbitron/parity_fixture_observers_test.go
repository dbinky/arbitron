package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func parityFixtureNamed(t *testing.T, name string) parityCase {
	t.Helper()
	for _, c := range parityCases() {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("missing source-backed success fixture %s", name)
	return parityCase{}
}

func TestParityFixtures_ValidatesObserversAndExpectations(t *testing.T) {
	pinParityWorldEnv(t)
	for _, c := range parityCases() {
		t.Run(c.Name, func(t *testing.T) {
			require.NotNil(t, c.Expected, "fixture requires source-authored status and differences")
			require.NotZero(t, c.Expected.Status)
			if c.Expected.Status >= 400 {
				require.NotEmpty(t, c.Expected.Code)
			}
			if !c.Mutates {
				return
			}
			factory := c.NewWorld
			if factory == nil {
				factory = bootParityWorld
			}
			in := c.Build(t, factory(t))
			require.NotNil(t, in.Observe, "all mutation requests require durable observers")
		})
	}
}

func TestParityFixtures_RequiredSuccessesAndSinks(t *testing.T) {
	pinParityWorldEnv(t)
	for _, name := range []string{"workflow_layout_retry/retry-success", "instance_layout_retry/retry-success", "interactive_abandon_session/resolution-success"} {
		t.Run(name, func(t *testing.T) {
			c := parityFixtureNamed(t, name)
			require.True(t, c.Mutates)
			factory := c.NewWorld
			if factory == nil {
				factory = bootParityWorld
			}
			mw, rw := factory(t), factory(t)
			require.NotSame(t, mw, rw)
			in, cp := runParityCase(t, c, mw, rw)
			require.NotNil(t, in.Observe, "success requires durable observer")
			require.False(t, cp.MCPError)
			assert.Less(t, cp.RESTStatus, 300)
			assert.GreaterOrEqual(t, cp.RESTStatus, 200)
		})
	}
}

func TestParityFixtures_RefusedMutationPreservesSink(t *testing.T) {
	pinParityWorldEnv(t)
	for _, name := range []string{"workflow_layout_retry/stale-revision", "instance_layout_retry/stale-revision", "system_settings_update/as-user-forbidden", "interactive_abandon_session/not-resolution-session"} {
		t.Run(name, func(t *testing.T) {
			c := parityFixtureNamed(t, name)
			require.True(t, c.Mutates, "refused mutation must be isolated too")
			mw, rw := bootParityWorld(t), bootParityWorld(t)
			in, cp := runParityCase(t, c, mw, rw)
			require.NotNil(t, in.Observe, "refusal requires unchanged-sink assertion")
			require.True(t, cp.MCPError)
			assert.GreaterOrEqual(t, cp.RESTStatus, 400)
		})
	}
}

func TestParityFixtures_ObserverCatchesFalseSuccess(t *testing.T) {
	pinParityWorldEnv(t)
	c := parityFixtureNamed(t, "connection_create/success")
	w := bootParityWorld(t)
	in := c.Build(t, w)
	require.NotNil(t, in.Observe, "connection creation requires a persisted connection observer")
	// The observer's evaluator must reject the real pre-request store. A
	// success-shaped response with no mutation cannot satisfy the sink contract.
	require.NotEmpty(t, parityMutationProblems(t, c, in, w), "no-op success passed the durable observer")
	in, cp := runParityCase(t, c, w, bootParityWorld(t))
	require.False(t, cp.MCPError)
	require.Empty(t, parityMutationProblems(t, c, in, w))
}
