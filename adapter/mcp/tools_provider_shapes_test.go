package mcp_test

import (
	"encoding/json"
	"strings"
	"testing"

	gomcp "github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/provider"
)

// canonicalJSON is the encoding REST writes for v.
func canonicalJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return string(b)
}

// decodeExact decodes text into T, rejecting unknown keys, and requires the
// text to be exactly T's canonical encoding: no missing or renamed keys.
func decodeExact[T any](t *testing.T, text string) T {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(text))
	dec.DisallowUnknownFields()
	var v T
	require.NoError(t, dec.Decode(&v), text)
	assert.JSONEq(t, canonicalJSON(t, v), text, "the tool result must be exactly the canonical DTO encoding")
	return v
}

// requireCodedToolError asserts the REST code for err and returns the message;
// a 5xx carries the sanitized text, a client error must contain want.
func requireCodedToolError(t *testing.T, res *gomcp.CallToolResult, err error, want string) string {
	t.Helper()
	class := apimap.Classify(err)
	msg := requireToolErrorCode(t, res, class.Code)
	if class.Status >= 500 {
		assert.Equal(t, "internal server error", msg)
		return msg
	}
	assert.Contains(t, msg, want)
	return msg
}

func TestConnectionTools_ReturnCanonicalShapes(t *testing.T) {
	const credURL = "https://user:SYNTHETIC-PW@example.invalid/x"
	const altURL = "https://user:SYNTHETIC-PW@example.invalid/y"
	const key = "sk-test-SYNTHETIC-0001"
	srv := newConnServer(t, newFakeConnStore(), nil)
	noSecrets := func(text string) {
		t.Helper()
		assert.NotContains(t, text, "SYNTHETIC-PW")
		assert.NotContains(t, text, key)
	}
	ok := func(res *gomcp.CallToolResult) string {
		t.Helper()
		require.False(t, res.IsError, extractText(t, res))
		text := extractText(t, res)
		noSecrets(text)
		return text
	}

	assert.JSONEq(t, `[]`, ok(callToolAdmin(t, srv, "connection_list", nil)), "an empty store lists [] not null")

	req := provider.Connection{Name: "shape", Provider: "openrouter", BaseURL: credURL, Extras: map[string]string{"team": "shape"}}
	created := ok(callToolAdmin(t, srv, "connection_create", map[string]any{
		"name": "shape", "provider": "openrouter", "base_url": credURL, "api_key": key, "extras": map[string]any{"team": "shape"},
	}))
	assert.JSONEq(t, canonicalJSON(t, apidto.ConnectionMutation{Status: "created", Connection: apimap.Connection(req)}), created)
	assert.Equal(t, "created", decodeExact[apidto.ConnectionMutation](t, created).Status)

	assert.JSONEq(t, canonicalJSON(t, apimap.Connection(req)), ok(callToolAdmin(t, srv, "connection_get", map[string]any{"name": "shape"})))
	assert.JSONEq(t, canonicalJSON(t, apimap.Connections([]provider.Connection{req})), ok(callToolAdmin(t, srv, "connection_list", nil)))

	// Update echoes the stored row: omitted extras are preserved.
	updated := ok(callToolAdmin(t, srv, "connection_update", map[string]any{"name": "shape", "provider": "openrouter", "base_url": altURL}))
	stored := provider.Connection{Name: "shape", Provider: "openrouter", BaseURL: altURL, Extras: map[string]string{"team": "shape"}}
	assert.JSONEq(t, canonicalJSON(t, apidto.ConnectionMutation{Status: "updated", Connection: apimap.Connection(stored)}), updated)

	deleted := ok(callToolAdmin(t, srv, "connection_delete", map[string]any{"name": "shape"}))
	assert.JSONEq(t, canonicalJSON(t, apidto.ConnectionDeleteResult{Status: "deleted", Connection: "shape"}), deleted)
	assert.JSONEq(t, `[]`, ok(callToolAdmin(t, srv, "connection_list", nil)))
}

func TestProfileTools_ReturnCanonicalShapes(t *testing.T) {
	srv := newProfileServer(t, newMemProfileStore(), &noopReloader{})
	ok := func(res *gomcp.CallToolResult) string {
		t.Helper()
		require.False(t, res.IsError, extractText(t, res))
		return extractText(t, res)
	}

	assert.JSONEq(t, `[]`, ok(callTool(t, srv, "profile_list", nil)), "an empty store lists [] not null")

	created := decodeExact[apidto.ProfileMutation](t, ok(callToolAdmin(t, srv, "profile_create", map[string]any{
		"alias": "shape", "kind": "agent", "backend": "claude-code", "model": "sonnet-4.6", "effort": "xhigh",
	})))
	assert.Equal(t, "created", created.Status)
	assert.Equal(t, "shape", created.Profile.Alias)
	assert.Equal(t, "pinned", created.Profile.SelectionMode)
	assert.Equal(t, "xhigh", created.Profile.Effort, "profile carries the requested axis")
	assert.Equal(t, "high", created.Effective.Effort, "effective carries the floored axis")

	got := decodeExact[apidto.Profile](t, ok(callTool(t, srv, "profile_get", map[string]any{"alias": "shape"})))
	assert.Equal(t, created.Profile, got)
	list := decodeExact[[]apidto.Profile](t, ok(callTool(t, srv, "profile_list", nil)))
	assert.Equal(t, []apidto.Profile{created.Profile}, list)

	updated := decodeExact[apidto.ProfileMutation](t, ok(callToolAdmin(t, srv, "profile_update", map[string]any{
		"alias": "shape", "allowed_tools": []any{"Read"}, "revision": 1,
	})))
	assert.Equal(t, "updated", updated.Status)
	assert.Equal(t, []string{"Read"}, updated.Profile.AllowedTools)
	assert.EqualValues(t, 2, updated.Profile.Revision)

	assert.JSONEq(t, canonicalJSON(t, apimap.CapabilityRules(profileRules())), ok(callTool(t, srv, "provider_capabilities", nil)))

	assert.JSONEq(t, canonicalJSON(t, apidto.ProfileDeleteResult{Status: "deleted", Alias: "shape"}), ok(callToolAdmin(t, srv, "profile_delete", map[string]any{"alias": "shape"})))
	assert.JSONEq(t, `[]`, ok(callTool(t, srv, "profile_list", nil)))
}
