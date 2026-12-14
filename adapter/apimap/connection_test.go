package apimap_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/provider"
)

func TestConnectionMapper_RedactsURLsAndCopiesMetadata(t *testing.T) {
	in := provider.Connection{
		ConfigRevision: 7,
		Name:           "c1",
		Provider:       "azure",
		BaseURL:        "https://user:SYNTHETIC-PW@example.invalid/x?token=sk-test-SYNTHETIC-0001",
		Extras: map[string]string{
			"api-version":   "2024-02-01",
			"session-token": "sk-test-SYNTHETIC-0001",
			"endpoint":      "user:SYNTHETIC-PW@example.invalid/x",
			"region":        "us-east-1",
			"proxy":         "https://user:SYNTHETIC-PW@proxy.example.invalid/p",
		},
	}
	got := apimap.Connection(in)
	assert.Equal(t, apidto.Connection{
		Name:     "c1",
		Provider: "azure",
		BaseURL:  "https://example.invalid/x?token=REDACTED",
		Extras:   map[string]string{"api-version": "2024-02-01", "proxy": "https://proxy.example.invalid/p", "session-token": "REDACTED", "endpoint": "REDACTED", "region": "us-east-1"},
	}, got)
	assert.Equal(t, "https://user:SYNTHETIC-PW@proxy.example.invalid/p", in.Extras["proxy"], "the input map is not mutated")

	b, err := json.Marshal(got)
	require.NoError(t, err)
	assert.NotContains(t, string(b), "SYNTHETIC-PW")
	assert.NotContains(t, string(b), "sk-test-SYNTHETIC-0001")
	assert.NotContains(t, string(b), "configRevision", "the revision is internal")
	got.Extras["region"] = "changed"
	assert.Equal(t, "us-east-1", in.Extras["region"], "projection must not alias the source map")
	assert.Equal(t, "sk-test-SYNTHETIC-0001", in.Extras["session-token"])
	assert.Equal(t, "user:SYNTHETIC-PW@example.invalid/x", in.Extras["endpoint"])
}

func TestConnectionMapper_EmptyExtrasAreOmitted(t *testing.T) {
	for _, extras := range []map[string]string{nil, {}} {
		b, err := json.Marshal(apimap.Connection(provider.Connection{Name: "c", Provider: "openrouter", BaseURL: "https://api.example.invalid", Extras: extras}))
		require.NoError(t, err)
		assert.JSONEq(t, `{"name":"c","provider":"openrouter","baseUrl":"https://api.example.invalid"}`, string(b))
		assert.Nil(t, apimap.Connection(provider.Connection{Extras: extras}).Extras)
	}
}

func TestConnectionsMapper_NeverNil(t *testing.T) {
	got := apimap.Connections(nil)
	require.NotNil(t, got)
	b, err := json.Marshal(got)
	require.NoError(t, err)
	assert.Equal(t, "[]", string(b))
	two := apimap.Connections([]provider.Connection{{Name: "a"}, {Name: "b"}})
	assert.Equal(t, []string{"a", "b"}, []string{two[0].Name, two[1].Name})
}

func TestDiscoveryViewMapper_CamelCaseAndNonNilSlices(t *testing.T) {
	in := provider.DiscoveryView{
		Connection: "c1", Provider: "openrouter", ListingSupported: true, Note: provider.DiscoveryNote,
		Models: []provider.DiscoveredModel{{
			ID: "m-a", Family: "openai",
			Tasks:           map[string]provider.FactView{"chat": {Support: "unknown"}},
			Backends:        map[string]provider.FactView{"codex": {Support: "supported", Evidence: "ev"}},
			ContextTokens:   provider.LimitView{Known: true, Tokens: 1000, Evidence: "ctx"},
			OutputTokens:    provider.LimitView{},
			Efforts:         map[string]provider.EffortView{"chat": {Levels: nil}},
			Reasoning:       provider.FactView{Support: "unknown"},
			RequestSettings: map[string]provider.FactView{"temperature": {Support: "unknown"}},
		}},
	}
	b, err := json.Marshal(apimap.DiscoveryView(in))
	require.NoError(t, err)
	assert.JSONEq(t, `{
	  "connection":"c1","provider":"openrouter","listingSupported":true,"note":`+mustJSON(t, provider.DiscoveryNote)+`,
	  "models":[{"id":"m-a","family":"openai",
	    "tasks":{"chat":{"support":"unknown"}},
	    "backends":{"codex":{"support":"supported","evidence":"ev"}},
	    "contextTokens":{"known":true,"tokens":1000,"evidence":"ctx"},
	    "outputTokens":{"known":false},
	    "efforts":{"chat":{"known":false,"levels":[]}},
	    "reasoning":{"support":"unknown"},
	    "requestSettings":{"temperature":{"support":"unknown"}}}]}`, string(b))

	empty, err := json.Marshal(apimap.DiscoveryView(provider.DiscoveryView{Connection: "c2"}))
	require.NoError(t, err)
	assert.Contains(t, string(empty), `"models":[]`)
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return string(b)
}
