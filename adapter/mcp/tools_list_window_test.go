package mcp_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	adaptmcp "github.com/arbitron/arbitron/adapter/mcp"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/modelcatalog"
	"github.com/arbitron/arbitron/domain/provider"
)

// windowCatalog is a ModelCatalogAdmin with three entries and one report.
type windowCatalog struct{ refreshCalls int }

func (c *windowCatalog) List(ctx context.Context) (modelcatalog.PublicCatalogView, error) {
	if _, ok := identity.FromContext(ctx); !ok {
		return modelcatalog.PublicCatalogView{}, identity.ErrUnauthenticated
	}
	return modelcatalog.PublicCatalogView{
		Entries: []modelcatalog.PublicCatalogEntry{
			{CanonicalID: "vendor/a"}, {CanonicalID: "vendor/b"}, {CanonicalID: "vendor/c"},
		},
		Reports: []modelcatalog.PublicRefreshReport{{ID: "r1"}},
	}, nil
}

func (c *windowCatalog) RefreshNow(context.Context) (modelcatalog.PublicRefreshReport, error) {
	c.refreshCalls++
	return modelcatalog.PublicRefreshReport{ID: "r2"}, nil
}

func catalogEntryIDs(t *testing.T, text string) ([]string, int) {
	t.Helper()
	var view struct {
		Entries []struct {
			CanonicalID string `json:"canonicalId"`
		} `json:"entries"`
		Reports []json.RawMessage `json:"reports"`
	}
	require.NoError(t, json.Unmarshal([]byte(text), &view), text)
	ids := make([]string, 0, len(view.Entries))
	for _, e := range view.Entries {
		ids = append(ids, e.CanonicalID)
	}
	return ids, len(view.Reports)
}

func TestModelCatalogList_WindowSlicesEntriesOnly(t *testing.T) {
	srv := adaptmcp.NewServerWithDeps("catalog", "test", &adaptmcp.Deps{ModelCatalog: &windowCatalog{}})
	adaptmcp.RegisterModelCatalogTools(srv)
	admin := adminIdentityCtx(uuid.New())

	res := callToolCtx(t, srv, admin, "model_catalog_list", nil)
	require.False(t, res.IsError, policyToolText(t, res))
	ids, reports := catalogEntryIDs(t, policyToolText(t, res))
	assert.Equal(t, []string{"vendor/a", "vendor/b", "vendor/c"}, ids)
	assert.Equal(t, 1, reports)

	res = callToolCtx(t, srv, admin, "model_catalog_list", map[string]any{"limit": 1, "offset": 1})
	require.False(t, res.IsError, policyToolText(t, res))
	ids, reports = catalogEntryIDs(t, policyToolText(t, res))
	assert.Equal(t, []string{"vendor/b"}, ids)
	assert.Equal(t, 1, reports, "only entries are windowed; reports and unmatched targets are unchanged")

	res = callToolCtx(t, srv, admin, "model_catalog_list", map[string]any{"limit": 0})
	require.True(t, res.IsError)
	assert.Equal(t, "invalid list window: limit must be an integer >= 1", requireToolErrorCode(t, res, "BAD_REQUEST"))
}

func TestModelCatalogList_RejectsUnknownArgsAlongsideWindow(t *testing.T) {
	srv := adaptmcp.NewServerWithDeps("catalog", "test", &adaptmcp.Deps{ModelCatalog: &windowCatalog{}})
	adaptmcp.RegisterModelCatalogTools(srv)
	res := callToolCtx(t, srv, adminIdentityCtx(uuid.New()), "model_catalog_list", map[string]any{"limit": 1, "url": "https://evil.example.invalid"})
	require.True(t, res.IsError)
	assert.Equal(t, "model catalog tools take no arguments", requireToolErrorCode(t, res, "BAD_REQUEST"))
}

func TestModelCatalogRefresh_StillRejectsWindowArgs(t *testing.T) {
	fake := &windowCatalog{}
	srv := adaptmcp.NewServerWithDeps("catalog", "test", &adaptmcp.Deps{ModelCatalog: fake})
	adaptmcp.RegisterModelCatalogTools(srv)
	res := callToolCtx(t, srv, adminIdentityCtx(uuid.New()), "model_catalog_refresh", map[string]any{"limit": 1})
	require.True(t, res.IsError)
	assert.Equal(t, "model catalog tools take no arguments", requireToolErrorCode(t, res, "BAD_REQUEST"))
	assert.Zero(t, fake.refreshCalls)
}

// windowProbes returns models only for the connection the fixture persisted.
type windowProbes struct{ models []string }

func (p windowProbes) ProbeFor(binding provider.ResolvedBinding) (provider.ConnectionProbe, error) {
	if binding.Provider != "openrouter" || binding.BaseURL != "https://example.invalid/v1" {
		return nil, fmt.Errorf("unexpected discovery binding")
	}
	return windowProbe(p), nil
}

type windowProbe struct{ models []string }

func (p windowProbe) Probe(ctx context.Context, binding provider.ResolvedBinding) (provider.ProbeResult, error) {
	if err := ctx.Err(); err != nil {
		return provider.ProbeResult{}, err
	}
	if binding.Provider != "openrouter" || binding.BaseURL != "https://example.invalid/v1" {
		return provider.ProbeResult{}, fmt.Errorf("unexpected probe binding")
	}
	return provider.ProbeResult{Reachable: true, Models: p.models}, nil
}

func discoveryServer(t *testing.T, models []string) *adaptmcp.Server {
	t.Helper()
	store := newFakeConnStore()
	store.conns["c1"] = provider.Connection{Name: "c1", Provider: "openrouter", BaseURL: "https://example.invalid/v1"}
	discovery := provider.NewModelDiscoveryService(store, windowProbes{models: models}, provider.CapabilityRules{})
	srv := adaptmcp.NewServerWithDeps("discovery", "test", &adaptmcp.Deps{ModelDiscovery: discovery})
	adaptmcp.RegisterConnectionTools(srv)
	return srv
}

func modelIDs(t *testing.T, text string) []string {
	t.Helper()
	var view struct {
		Models []struct {
			ID string `json:"id"`
		} `json:"models"`
	}
	require.NoError(t, json.Unmarshal([]byte(text), &view), text)
	ids := make([]string, 0, len(view.Models))
	for _, m := range view.Models {
		ids = append(ids, m.ID)
	}
	return ids
}

func TestConnectionModels_WindowSlicesSortedModels(t *testing.T) {
	srv := discoveryServer(t, []string{"m-c", "m-a", "m-b"})
	admin := adminIdentityCtx(uuid.New())

	res := callToolCtx(t, srv, admin, "connection_models", map[string]any{"name": "c1"})
	require.False(t, res.IsError, policyToolText(t, res))
	assert.Equal(t, []string{"m-a", "m-b", "m-c"}, modelIDs(t, policyToolText(t, res)))

	res = callToolCtx(t, srv, admin, "connection_models", map[string]any{"name": "c1", "limit": 2, "offset": 1})
	require.False(t, res.IsError, policyToolText(t, res))
	assert.Equal(t, []string{"m-b", "m-c"}, modelIDs(t, policyToolText(t, res)))

	res = callToolCtx(t, srv, admin, "connection_models", map[string]any{"name": "c1", "offset": "1"})
	require.True(t, res.IsError)
	assert.Equal(t, "invalid list window: offset must be an integer >= 0", requireToolErrorCode(t, res, "BAD_REQUEST"))

	res = callToolCtx(t, srv, nonAdminIdentityCtx(uuid.New()), "connection_models", map[string]any{"name": "c1", "limit": 1})
	require.True(t, res.IsError)
	assert.Equal(t, "forbidden: admin only", requireToolErrorCode(t, res, "FORBIDDEN"), "the discovery service refuses regular users")
}
