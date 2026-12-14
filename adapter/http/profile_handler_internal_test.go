package http

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/domain/provider"
)

func patchFields(t *testing.T, body string) map[string]json.RawMessage {
	t.Helper()
	var fields map[string]json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(body), &fields))
	return fields
}

func TestPatchFromBody_PresenceSemantics(t *testing.T) {
	patch, err := patchFromBody(patchFields(t, `{}`))
	require.NoError(t, err)
	assert.Equal(t, provider.ProfilePatch{}, patch, "absent keys leave every field untouched")

	patch, err = patchFromBody(patchFields(t, `{"followTarget":null,"allowedTools":null,"revision":null,"contextWindow":"","model":"m"}`))
	require.NoError(t, err)
	require.NotNil(t, patch.FollowTarget, "null followTarget is present")
	assert.Nil(t, *patch.FollowTarget, "and clears the target")
	require.NotNil(t, patch.AllowedTools)
	assert.Equal(t, []string{}, *patch.AllowedTools, "null allowedTools becomes an explicit empty list")
	assert.Nil(t, patch.ExpectedRevision, "null revision is treated as absent")
	require.NotNil(t, patch.ContextWindow)
	assert.Equal(t, "", *patch.ContextWindow)
	require.NotNil(t, patch.Model)
	assert.Equal(t, "m", *patch.Model)
	assert.Nil(t, patch.Kind)

	patch, err = patchFromBody(patchFields(t, `{"revision":4,"selectionMode":"following","followTarget":{"provider":"openrouter","tier":"flash"}}`))
	require.NoError(t, err)
	require.NotNil(t, patch.ExpectedRevision)
	assert.Equal(t, int64(4), *patch.ExpectedRevision)
	require.NotNil(t, patch.FollowTarget)
	assert.Equal(t, &provider.FollowTarget{Provider: "openrouter", Tier: "flash"}, *patch.FollowTarget)
	assert.Equal(t, "following", *patch.SelectionMode)

	_, err = patchFromBody(patchFields(t, `{"selectionMode":null}`))
	assert.EqualError(t, err, "selectionMode must be a string")
}

func TestProfileFromBody_ParsesAxesAndDefaults(t *testing.T) {
	p, err := profileFromBody(patchFields(t, `{"alias":"x","kind":"agent","allowedTools":["Read"],"backend":"codex"}`))
	require.NoError(t, err)
	assert.Equal(t, provider.ContextDefault, p.ContextWindow, "empty axis normalizes to the default sentinel")
	assert.Equal(t, provider.EffortDefault, p.Effort)
	assert.Equal(t, []string{"Read"}, p.AllowedTools)
	assert.Nil(t, p.FollowTarget)

	_, err = profileFromBody(patchFields(t, `{"alias":"x","kind":"chat","contextWindow":"huge"}`))
	assert.ErrorIs(t, err, provider.ErrInvalidContextWindow)
}
