package main

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParityFixtures_ReadObserverCatchesWrites(t *testing.T) {
	pinParityWorldEnv(t)
	w := bootParityWorld(t)
	c := parityFixtureNamed(t, "connection_list/defaults")
	c.Build(t, w)
	check := parityReadObserver(t, c, w)
	require.Empty(t, check())
	w.mcpOK("connection_create", map[string]any{"name": "read-observer-probe", "provider": "openrouter", "base_url": parityCloudURL, "api_key": paritySyntheticKey})
	require.NotEmpty(t, check(), "a supposedly read-only request wrote to the real store")
}

func TestParityFixtures_ReadObserverCatchesLayoutWrites(t *testing.T) {
	pinParityWorldEnv(t)
	w := bootParityWorld(t)
	revision := w.retryRevision()
	c := parityFixtureNamed(t, "workflow_get/success")
	check := parityReadObserver(t, c, w)
	require.Empty(t, check())
	w.mcpOK("workflow_layout_retry", map[string]any{"name": "fx-basic", "expectedRevision": revision})
	require.NotEmpty(t, check(), "read-only classification must detect a layout request/generation write too")
}
