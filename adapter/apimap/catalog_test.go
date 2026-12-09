package apimap_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/modelcatalog"
	"github.com/arbitron/arbitron/domain/modelidentity"
	"github.com/arbitron/arbitron/domain/provider"
)

func catalogJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return string(b)
}

func TestCatalogView_EmptyViewHasNonNilCollections(t *testing.T) {
	assert.JSONEq(t, `{"entries":[],"unmatchedTargets":[],"reports":[]}`,
		catalogJSON(t, apimap.CatalogView(modelcatalog.PublicCatalogView{})))
}

func TestCatalogView_ProjectsEntriesTargetsAndReportsInUTC(t *testing.T) {
	at := time.Date(2026, 6, 1, 12, 0, 0, 0, time.FixedZone("UTC+2", 2*60*60))
	view := modelcatalog.PublicCatalogView{
		Entries: []modelcatalog.PublicCatalogEntry{
			{CanonicalID: "openrouter/deepseek-v4.1-flash", Provider: "openrouter", NativeID: "deepseek/deepseek-v4.1-flash", Tier: "flash",
				PolicyRevision: 2, SpecificModel: "deepseek/deepseek-v4.1-flash", Usability: modelcatalog.UsabilityConfirmed,
				Paths: []modelcatalog.PublicPath{{PathKey: "p1", ConfigRevision: "c1", State: "confirmed", CheckedAt: at}}},
			{CanonicalID: "openrouter/deepseek-v4-flash", Provider: "openrouter", NativeID: "deepseek/deepseek-v4-flash", Tier: "flash",
				PolicyRevision: 2, SpecificModel: "deepseek/deepseek-v4-flash", Usability: modelcatalog.UsabilityUnknown},
		},
		UnmatchedTargets: []provider.FollowTarget{{Provider: "anthropic", Tier: "opus"}},
		Reports: []modelcatalog.PublicRefreshReport{{
			ID: "r1", At: at, SliceStatus: map[string]string{"openrouter": "ok"},
			Changes: []provider.Advancement{{ID: "a1", RefreshID: "r1", Alias: "worker", FromModel: "old", ToModel: "new", CanonicalID: "c", Revision: 3, At: at}},
		}},
	}
	assert.JSONEq(t, `{
		"entries":[
			{"canonicalId":"openrouter/deepseek-v4.1-flash","provider":"openrouter","nativeId":"deepseek/deepseek-v4.1-flash","tier":"flash",
			 "policyRevision":2,"specificModel":"deepseek/deepseek-v4.1-flash","usability":"confirmed",
			 "paths":[{"pathKey":"p1","configRevision":"c1","state":"confirmed","checkedAt":"2026-06-01T10:00:00Z"}]},
			{"canonicalId":"openrouter/deepseek-v4-flash","provider":"openrouter","nativeId":"deepseek/deepseek-v4-flash","tier":"flash",
			 "policyRevision":2,"specificModel":"deepseek/deepseek-v4-flash","usability":"unknown","paths":[]}],
		"unmatchedTargets":[{"provider":"anthropic","tier":"opus"}],
		"reports":[{"id":"r1","at":"2026-06-01T10:00:00Z","sliceStatus":{"openrouter":"ok"},"pathStatus":{},
			"changes":[{"id":"a1","refreshId":"r1","alias":"worker","fromModel":"old","toModel":"new","canonicalId":"c","revision":3,"at":"2026-06-01T10:00:00Z"}],
			"publicationPending":false}]}`, catalogJSON(t, apimap.CatalogView(view)))
}

func TestRefreshReport_PendingPublicationAndAnnouncementError(t *testing.T) {
	got := apimap.RefreshReport(modelcatalog.PublicRefreshReport{
		ID: "r2", At: time.Date(2026, 6, 2, 0, 0, 0, 0, time.UTC), PublicationPending: true, AnnouncementError: "announcement_error",
	})
	assert.JSONEq(t, `{"id":"r2","at":"2026-06-02T00:00:00Z","sliceStatus":{},"pathStatus":{},"changes":[],
		"publicationPending":true,"announcementError":"announcement_error"}`, catalogJSON(t, got))
}

func TestIdentityPolicy_NilListsBecomeEmptyArrays(t *testing.T) {
	assert.JSONEq(t, `{"revision":0,"rules":[]}`, catalogJSON(t, apimap.IdentityPolicy(modelidentity.IdentityPolicy{})))
	got := apimap.IdentityPolicy(modelidentity.IdentityPolicy{Revision: 4, Rules: []modelidentity.PatternRule{
		{Providers: []string{"anthropic"}, Tier: "opus", Pattern: `claude-opus-(\d+)`, VersionGroups: []int{1}},
		{Tier: "flash", Pattern: "x"},
	}})
	assert.JSONEq(t, `{"revision":4,"rules":[
		{"providers":["anthropic"],"tier":"opus","pattern":"claude-opus-(\\d+)","versionGroups":[1]},
		{"providers":[],"tier":"flash","pattern":"x","versionGroups":[]}]}`, catalogJSON(t, got))
}
