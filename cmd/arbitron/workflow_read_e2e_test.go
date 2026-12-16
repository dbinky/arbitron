package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/layout"
	"github.com/arbitron/arbitron/domain/layout/layouttest"
	"github.com/arbitron/arbitron/domain/workflow"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Boot the real root without starting background workers: saves and query/store
// operations are real, while the test can supply deterministic durable outcomes.
func bootWorkflowReadRoot(t *testing.T) *domainStack {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	cfg := fmt.Sprintf("auth:\n  mode: local\ndatabase:\n  path: %s\nworkspace:\n  path: %s\nsamples:\n  seed: false\nlogging:\n  level: error\n  file: %s\n", yamlQuote(filepath.Join(dir, "arbitron.db")), yamlQuote(filepath.Join(dir, "workspaces")), yamlQuote(filepath.Join(dir, "arbitron.log")))
	require.NoError(t, os.WriteFile(p, []byte(cfg), 0600))
	ds, err := initDomainWithModelDependencies(context.Background(), p, offlineModelDependencies())
	require.NoError(t, err)
	t.Cleanup(func() { ds.Close(context.Background()) })
	return ds
}
func saveWorkflowRead(t *testing.T, ds *domainStack, name string) *workflow.Workflow {
	t.Helper()
	ctx := adminCtxForLocalUser(t, ds)
	wf := queryE2EWorkflow(name, "Start")
	wf.Nodes[0].Config.Operations[0].Value = json.Number("9007199254740993")
	require.NoError(t, ds.workflowSvc.Create(ctx, name, wf))
	saved, err := ds.workflowSvc.Load(ctx, name)
	require.NoError(t, err)
	require.NotEmpty(t, saved.SavedRevision())
	return saved
}
func finishWorkflowRead(t *testing.T, ds *domainStack, wf *workflow.Workflow, evidence string, stale bool) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	row, err := ds.layout.store.Claim(ctx, wf.SavedRevision(), "workflow-read-test", now, now.Add(time.Minute))
	require.NoError(t, err)
	graph, err := layout.BuildGraph(wf)
	require.NoError(t, err)
	contract := layout.DefaultContract()
	if stale {
		contract = layout.PreviousContracts()[0]
	}
	geo, err := layout.Arrange(ctx, graph, layouttest.Measurements(graph, contract), contract, layout.DefaultOptions())
	require.NoError(t, err)
	findings := []layout.Finding{{Criterion: layout.Criterion("spacing"), Severity: layout.SeverityAdvisory, Source: layout.SourceReview, Evidence: evidence}}
	verdict, state := layout.VerdictFailed, layout.StateFailed
	if stale {
		findings = []layout.Finding{}
		verdict = layout.VerdictPassed
		state = layout.StatePassed
	}
	result := layout.StoredResult{Revision: wf.SavedRevision(), Generation: row.JobGeneration, Geometry: geo, Verdict: verdict, Review: &layout.Review{Rendered: true, Findings: findings, Evidence: layout.Evidence{GeometryDigest: layout.GeometryDigest(geo), RendererVersion: contract.Version, Contract: contract, FontsReady: true, Zoom: contract.PracticalZoom, Tiles: 1, Artifacts: layouttest.Artifacts(geo), ReviewedAt: now}}, Score: layout.ScoreOf(1, findings, len(geo.Crossings)), CreatedAt: now}
	completion := layout.Completion{State: state, AttemptsUsed: 1, Result: &result, ReplaceBest: true}
	if !stale {
		completion.FailureStage = layout.StageRendering
		completion.FailureReason = "renderer unavailable"
	}
	require.NoError(t, ds.layout.store.Complete(ctx, layout.Fence{Revision: wf.SavedRevision(), Generation: row.JobGeneration}, completion, now))
}
func workflowReadBody(t *testing.T, ds *domainStack, target string) map[string]any {
	t.Helper()
	rec := apiCall(t, apiRouterLocal(t, ds), http.MethodGet, target, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	return apiJSON[map[string]any](t, rec)
}
func TestWorkflowRead_CanonicalIncludesRetainedArrangement(t *testing.T) {
	ds := bootWorkflowReadRoot(t)
	wf := saveWorkflowRead(t, ds, "read-wf")
	finishWorkflowRead(t, ds, wf, "real stored finding", false)
	body := workflowReadBody(t, ds, "/api/v1/workflows/read-wf?result=json")
	a, ok := body["arrangement"].(map[string]any)
	require.True(t, ok, "canonical read must include retained arrangement")
	assert.Equal(t, wf.SavedRevision(), a["savedRevision"])
	assert.Equal(t, "failed", a["displayStatus"])
	assert.Equal(t, "failed", a["state"])
	assert.Equal(t, "rendering", a["failureStage"])
	assert.Equal(t, "renderer unavailable", a["failureReason"])
	assert.Equal(t, true, a["retryEligible"])
	assert.Equal(t, true, a["available"])
	assert.Equal(t, float64(1), a["attemptsUsed"])
	require.Len(t, a, 13, "pin retained summary fields, not dashboard geometry")
	findings := a["findings"].([]any)
	require.Len(t, findings, 1)
	assert.Equal(t, map[string]any{"criterion": "spacing", "severity": "advisory", "source": "review", "evidence": "real stored finding"}, findings[0])
	for _, key := range []string{"geometry", "contract", "evidence", "retained"} {
		assert.NotContains(t, a, key)
	}
	rec := apiCall(t, apiRouterLocal(t, ds), http.MethodGet, "/api/v1/workflows/read-wf?result=xml", nil)
	require.Equal(t, http.StatusBadRequest, rec.Code)
}
func TestWorkflowRead_LegacyManifestBytesUnchanged(t *testing.T) {
	ds := bootWorkflowReadRoot(t)
	wf := saveWorkflowRead(t, ds, "read-wf")
	rec := apiCall(t, apiRouterLocal(t, ds), http.MethodGet, "/api/v1/workflows/read-wf", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	want, err := json.Marshal(wf)
	require.NoError(t, err)
	assert.Equal(t, string(want)+"\n", rec.Body.String())
	assert.NotContains(t, rec.Body.String(), `"arrangement"`)
}
func TestWorkflowRead_PreservesManifestNumbers(t *testing.T) {
	ds := bootWorkflowReadRoot(t)
	saveWorkflowRead(t, ds, "numbers")
	rec := apiCall(t, apiRouterLocal(t, ds), http.MethodGet, "/api/v1/workflows/numbers?result=json", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "9007199254740993")
	assert.Contains(t, rec.Body.String(), `"arrangement"`)
}
func TestWorkflowRead_NonViewerNeverQueriesLayout(t *testing.T) {
	ds := bootWorkflowReadRoot(t)
	saveWorkflowRead(t, ds, "private-wf")
	// A query would refresh this stale row. An outsider must leave its generation intact.
	wf, err := ds.workflowSvc.Load(adminCtxForLocalUser(t, ds), "private-wf")
	require.NoError(t, err)
	finishWorkflowRead(t, ds, wf, "", true)
	before, err := ds.layout.store.Get(context.Background(), wf.SavedRevision())
	require.NoError(t, err)
	rec := apiCall(t, apiRouterAs(t, ds, apiRegular(apiRegularUser)), http.MethodGet, "/api/v1/workflows/private-wf?result=json", nil)
	require.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), wf.SavedRevision())
	after, err := ds.layout.store.Get(context.Background(), wf.SavedRevision())
	require.NoError(t, err)
	assert.Equal(t, before, after)
}
func shadowWorkflowRead(t *testing.T, ds *domainStack) (*workflow.Workflow, *workflow.Workflow) {
	t.Helper()
	ctx := adminCtxForLocalUser(t, ds)
	saveWorkflowRead(t, ds, "dup")
	// The checker must read historical same-name scopes even though current
	// publishing refuses new global name collisions. Seed the shared saved
	// revision through the production stamper, journal and filesystem repo.
	sharedInput := queryE2EWorkflow("dup", "Shared")
	sharedInput.ID = uuid.New()
	req, err := ds.layout.stamper.Stamp(ctx, workflow.Shared(), "dup", sharedInput, nil, workflow.SaveReasonCreate)
	require.NoError(t, err)
	require.NoError(t, ds.workflowRepo.Create(ctx, workflow.Shared(), "dup", sharedInput))
	ds.layout.stamper.Committed(ctx, req)
	shared, err := ds.workflowSvc.LoadExact(ctx, workflow.Shared(), "dup")
	require.NoError(t, err)
	private, err := ds.workflowSvc.LoadExact(ctx, workflow.Private(localDefaultUser), "dup")
	require.NoError(t, err)
	private.Description = "private shadow"
	require.NoError(t, ds.workflowSvc.Update(ctx, "dup", private))
	private, err = ds.workflowSvc.LoadExact(ctx, workflow.Private(localDefaultUser), "dup")
	require.NoError(t, err)
	require.NotEqual(t, private.SavedRevision(), shared.SavedRevision())
	return private, shared
}
func TestWorkflowRead_ExactSharedNeverFallsBackToPrivate(t *testing.T) {
	ds := bootWorkflowReadRoot(t)
	private, shared := shadowWorkflowRead(t, ds)
	finishWorkflowRead(t, ds, private, "private finding", false)
	finishWorkflowRead(t, ds, shared, "shared finding", false)
	body := workflowReadBody(t, ds, "/api/v1/workflows/dup?result=json&workflowScope=shared")
	a, ok := body["arrangement"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, shared.SavedRevision(), a["savedRevision"])
	assert.NotEqual(t, "private shadow", body["description"])
	f := a["findings"].([]any)
	require.Len(t, f, 1)
	assert.Equal(t, "shared finding", f[0].(map[string]any)["evidence"])
	body = workflowReadBody(t, ds, "/api/v1/workflows/dup?result=json&workflowScope=private")
	a = body["arrangement"].(map[string]any)
	assert.Equal(t, private.SavedRevision(), a["savedRevision"])
}
func TestWorkflowRead_ExactSharedStaleRefreshReloadsSharedUnderLock(t *testing.T) {
	ds := bootWorkflowReadRoot(t)
	private, shared := shadowWorkflowRead(t, ds)
	finishWorkflowRead(t, ds, private, "private finding", false)
	finishWorkflowRead(t, ds, shared, "", true)
	before, err := ds.layout.store.Get(context.Background(), private.SavedRevision())
	require.NoError(t, err)
	oldShared, err := ds.layout.store.Get(context.Background(), shared.SavedRevision())
	require.NoError(t, err)
	body := workflowReadBody(t, ds, "/api/v1/workflows/dup?result=json&workflowScope=shared")
	a, ok := body["arrangement"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, shared.SavedRevision(), a["savedRevision"])
	assert.Equal(t, "pending", a["state"])
	after, err := ds.layout.store.Get(context.Background(), shared.SavedRevision())
	require.NoError(t, err)
	assert.Equal(t, oldShared.JobGeneration+1, after.JobGeneration)
	assert.Equal(t, workflow.Shared(), after.Destination.Scope)
	actualPrivate, err := ds.layout.store.Get(context.Background(), private.SavedRevision())
	require.NoError(t, err)
	assert.Equal(t, before, actualPrivate)
}

// saveOnLayoutRead injects an ordinary concurrent save at the layout-query
// boundary, then delegates to the real query/store using the requested name.
type saveOnLayoutRead struct {
	query  *layout.QueryService
	before func(context.Context, string)
}

func (s saveOnLayoutRead) WorkflowLayout(ctx context.Context, name string) (layout.View, error) {
	s.before(ctx, name)
	return s.query.WorkflowLayout(ctx, name)
}

func (s saveOnLayoutRead) WorkflowLayoutExact(ctx context.Context, scope workflow.Scope, name string) (layout.View, error) {
	s.before(ctx, name)
	return s.query.WorkflowLayoutExact(ctx, scope, name)
}

func TestWorkflowRead_RevisionRaceReloadsOnce(t *testing.T) {
	ds := bootWorkflowReadRoot(t)
	first := saveWorkflowRead(t, ds, "racing")
	ctx := adminCtxForLocalUser(t, ds)
	queries := 0
	var revision string
	// Only the fault boundary is wrapped; both saves, all authorized loads,
	// arrangement reads and the final HTTP projection use production services.
	ds.workflowRead = layout.NewWorkflowReadService(ds.workflowSvc, saveOnLayoutRead{
		query: ds.layoutQuery(),
		before: func(callCtx context.Context, name string) {
			require.Equal(t, "racing", name)
			queries++
			if queries != 1 {
				return
			}
			current, err := ds.workflowSvc.Load(callCtx, name)
			require.NoError(t, err)
			current.Description = "concurrently saved"
			require.NoError(t, ds.workflowSvc.Update(callCtx, name, current))
			updated, err := ds.workflowSvc.Load(ctx, name)
			require.NoError(t, err)
			revision = updated.SavedRevision()
			finishWorkflowRead(t, ds, updated, "new revision finding", false)
		},
	})
	body := workflowReadBody(t, ds, "/api/v1/workflows/racing?result=json")
	require.NotEqual(t, first.SavedRevision(), revision)
	assert.Equal(t, 2, queries)
	assert.Equal(t, "concurrently saved", body["description"])
	assert.Equal(t, revision, body["presentation"].(map[string]any)["revision"])
	a := body["arrangement"].(map[string]any)
	assert.Equal(t, revision, a["savedRevision"])
	assert.Equal(t, "new revision finding", a["findings"].([]any)[0].(map[string]any)["evidence"])
}

func TestWorkflowRead_QueryFailureConcealsCause(t *testing.T) {
	ds := bootWorkflowReadRoot(t)
	wf := saveWorkflowRead(t, ds, "unavailable")
	// An authoritative read error must not make the manifest disappear or expose SQL.
	_, err := ds.db.Exec(`UPDATE layout_revisions SET findings = 'SYNTHETIC-SECRET' WHERE revision = ?`, wf.SavedRevision())
	require.NoError(t, err)
	body := workflowReadBody(t, ds, "/api/v1/workflows/unavailable?result=json")
	a, ok := body["arrangement"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, wf.SavedRevision(), a["savedRevision"])
	assert.Equal(t, false, a["available"])
	assert.Equal(t, "stored status is corrupt", a["availabilityError"])
	assert.NotContains(t, fmt.Sprint(body), "SYNTHETIC-SECRET")
	assert.Equal(t, true, a["retryEligible"])
}
