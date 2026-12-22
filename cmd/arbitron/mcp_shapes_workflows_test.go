package main

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	gomcp "github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/adapter/apimap"
	adaptsqlite "github.com/arbitron/arbitron/adapter/sqlite"
	"github.com/arbitron/arbitron/domain/audit"
	"github.com/arbitron/arbitron/domain/workflow"
)

func init() {
	registerShapeCases(workflowShapeCases()...)
	registerShapeCases(workflowWindowShapeCases()...)
}

// workflowShapeTools are the parity rows re-pointed by phase 5 task 3.
var workflowShapeTools = []string{
	"workflow_list", "workflow_get", "workflow_create", "workflow_update", "workflow_delete",
	"workflow_validate", "workflow_list_files", "workflow_read_file", "workflow_write_file",
	"workflow_delete_file", "workflow_publish", "workflow_set_visibility", "workflow_copy",
	"workflow_rename", "workflow_unpublish", "workflow_duplicate", "workflow_archive",
	"workflow_unarchive", "workflow_transfer_ownership", "workflow_audit",
	"workflow_group_upsert", "workflow_group_get", "workflow_group_delete",
	"workflow_layout_retry", "instance_layout_retry",
}

func TestMCPShapes_Workflows(t *testing.T) {
	t.Setenv("ARBITRON_LAYOUT_BROWSERPATH", filepath.Join(t.TempDir(), "missing-browser"))
	runShapeGroup(t, workflowShapeTools...)
}

// shapeSavedVolatile are the values each stack's revision stamper generates.
var shapeSavedVolatile = []string{"/id", "/presentation/revision", "/presentation/savedAt"}

const shapeBranchesManifest = `{"name":"shape-branches","description":"group host","author":"e2e","inputs":[],
 "nodes":[
  {"id":"a1","type":"transform","config":{"operations":[{"variable":"a","operation":"set","value":1}]}},
  {"id":"b1","type":"transform","config":{"operations":[{"variable":"b","operation":"set","value":2}]}},
  {"id":"done","type":"transform","config":{"operations":[{"variable":"ok","operation":"set","value":true}]}},
  {"id":"failed","type":"transform","config":{"operations":[{"variable":"ok","operation":"set","value":false}]}}
 ],"edges":[]}`

const shapeFanoutGroup = `{"nodeId":"fanout","label":"Fan out","entrypoint":true,
 "config":{"form":"branches","tasks":[{"key":"second","entry":"b1"},{"key":"first","entry":"a1"}],
   "completionRule":"first_success","unfinishedBehavior":"cancel_unfinished","gatherMode":"results"},
 "successTarget":"done","failureTarget":"failed"}`

const shapeInvalidRuleGroup = `{"nodeId":"fanout","entrypoint":true,"config":{"form":"branches","tasks":[{"key":"a","entry":"a1"}],
 "completionRule":"quorum","unfinishedBehavior":"wait_for_remaining","gatherMode":"results"},
 "successTarget":"done","failureTarget":"failed"}`

func mustShapeJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func shapeAsUser(*testing.T, *domainStack) context.Context { return shapeUserCtx() }

func shapeArgs(kv ...any) func(shapeState) map[string]any {
	return func(shapeState) map[string]any {
		m := map[string]any{}
		for i := 0; i+1 < len(kv); i += 2 {
			m[kv[i].(string)] = kv[i+1]
		}
		return m
	}
}

func shapeCall(method, target string, body any) func(shapeState) shapeREST {
	return func(shapeState) shapeREST { return shapeREST{Method: method, Target: target, Body: body} }
}

type shapeStep func(t *testing.T, ds *domainStack)

func seedShapes(steps ...shapeStep) func(*testing.T, *domainStack) shapeState {
	return func(t *testing.T, ds *domainStack) shapeState {
		t.Helper()
		for _, step := range steps {
			step(t, ds)
		}
		return shapeState{}
	}
}

func withWorkflow(name string) shapeStep {
	return func(t *testing.T, ds *domainStack) {
		t.Helper()
		require.NoError(t, ds.workflowSvc.Create(adminCtxForLocalUser(t, ds), name, queryE2EWorkflow(name, "Start")))
	}
}

// withPublished publishes the existing private source under published.
func withPublished(source, published string) shapeStep {
	return func(t *testing.T, ds *domainStack) {
		t.Helper()
		require.NoError(t, ds.workflowSvc.Publish(adminCtxForLocalUser(t, ds), source, published, workflow.Visibility("public"), ""))
	}
}

func withFile(name, path, content string) shapeStep {
	return func(t *testing.T, ds *domainStack) {
		t.Helper()
		require.NoError(t, ds.workflowSvc.WriteFile(adminCtxForLocalUser(t, ds), name, path, []byte(content)))
	}
}

func withLibrary(shared bool, path, content string) shapeStep {
	return func(t *testing.T, ds *domainStack) {
		t.Helper()
		scope := workflow.Private(localDefaultUser)
		if shared {
			scope = workflow.Shared()
		}
		require.NoError(t, ds.workflowSvc.LibraryWrite(adminCtxForLocalUser(t, ds), scope, path, []byte(content)))
	}
}

func withArchived(name string) shapeStep {
	return func(t *testing.T, ds *domainStack) {
		t.Helper()
		require.NoError(t, ds.workflowSvc.Archive(adminCtxForLocalUser(t, ds), name))
	}
}

func withUnarchived(name string) shapeStep {
	return func(t *testing.T, ds *domainStack) {
		t.Helper()
		require.NoError(t, ds.workflowSvc.Unarchive(adminCtxForLocalUser(t, ds), name))
	}
}

func withGroupHost() shapeStep {
	return func(t *testing.T, ds *domainStack) {
		t.Helper()
		var wf workflow.Workflow
		require.NoError(t, json.Unmarshal([]byte(shapeBranchesManifest), &wf))
		require.NoError(t, ds.workflowSvc.Create(adminCtxForLocalUser(t, ds), wf.Name, &wf))
	}
}

func withFanoutGroup() shapeStep {
	return func(t *testing.T, ds *domainStack) {
		t.Helper()
		var up workflow.GroupUpsert
		require.NoError(t, json.Unmarshal([]byte(shapeFanoutGroup), &up))
		_, err := ds.workflowSvc.UpsertGroup(adminCtxForLocalUser(t, ds), "shape-branches", up)
		require.NoError(t, err)
	}
}

// withShadowedLibrary puts the same library path in both scopes.
func withShadowedLibrary() shapeStep {
	return func(t *testing.T, ds *domainStack) {
		t.Helper()
		withLibrary(true, "prompts/x.md", "SHARED")(t, ds)
		withLibrary(false, "prompts/x.md", "PRIVATE")(t, ds)
	}
}

// withDualWorkflow leaves a private and a shared workflow both named "dual".
func withDualWorkflow() shapeStep {
	return func(t *testing.T, ds *domainStack) {
		t.Helper()
		ctx := adminCtxForLocalUser(t, ds)
		withWorkflow("dual")(t, ds)
		// Current publishing rejects global collisions; historical same-name
		// scopes remain readable. Seed that supported state through the real
		// stamper/journal/repository, as in shadowWorkflowRead.
		shared := queryE2EWorkflow("dual", "Shared graph")
		shared.ID = uuid.New()
		req, err := ds.layout.stamper.Stamp(ctx, workflow.Shared(), "dual", shared, nil, workflow.SaveReasonCreate)
		require.NoError(t, err)
		require.NoError(t, ds.workflowRepo.Create(ctx, workflow.Shared(), "dual", shared))
		ds.layout.stamper.Committed(ctx, req)
		layoutE2EWaitTerminal(t, ds, shared.SavedRevision())
		layoutE2EWaitTerminal(t, ds, manifestRevisionOnDisk(t, ds, "dual"))
	}
}

// waitShapeRetryEligible waits until the saved revision's arrangement has
// failed (bootQueryStack: one attempt, no renderer) and returns the revision.
func waitShapeRetryEligible(t *testing.T, ds *domainStack, name string) string {
	t.Helper()
	ctx := adminCtxForLocalUser(t, ds)
	var revision string
	require.Eventually(t, func() bool {
		v, err := ds.layout.query.WorkflowLayout(ctx, name)
		if err != nil || !v.RetryEligible {
			return false
		}
		revision = v.SavedRevision
		return true
	}, 30*time.Second, 20*time.Millisecond, "the saved revision's arrangement must become retry-eligible")
	return revision
}

func prepareWorkflowRetry(t *testing.T, ds *domainStack, _ shapeState) shapeState {
	t.Helper()
	revision := waitShapeRetryEligible(t, ds, "shape-layout")
	wf, err := ds.workflowSvc.Load(adminCtxForLocalUser(t, ds), "shape-layout")
	require.NoError(t, err)
	return retryShapeState(t, ds, revision, shapeState{"name": "shape-layout"}, wf)
}

func prepareInstanceRetry(t *testing.T, ds *domainStack, _ shapeState) shapeState {
	t.Helper()
	waitShapeRetryEligible(t, ds, "shape-layout")
	id, _, err := ds.eng.Trigger(adminCtxForLocalUser(t, ds), "shape-layout", map[string]any{}, "normal")
	require.NoError(t, err)
	inst, err := ds.instanceRepo.Get(context.Background(), id)
	require.NoError(t, err)
	return retryShapeState(t, ds, snapshotRevision(t, ds, id), shapeState{"id": id.String()}, inst.WorkflowSnapshot)
}

// seedTriggeredInstance is the single-stack seed for the stale instance retry.
func seedTriggeredInstance(t *testing.T, ds *domainStack) shapeState {
	t.Helper()
	withWorkflow("shape-layout")(t, ds)
	id, _, err := ds.eng.Trigger(adminCtxForLocalUser(t, ds), "shape-layout", map[string]any{}, "normal")
	require.NoError(t, err)
	return shapeState{"id": id.String()}
}

func workflowShapeCases() []shapeCase {
	get, post, put, del := http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete
	created := queryE2EWorkflow("shape-new", "Created")
	updated := queryE2EWorkflow("shape-wf", "Updated")
	return []shapeCase{
		// --- workflow_list ---
		{Tool: "workflow_list", Name: "empty list", MCPArgs: shapeArgs(), REST: shapeCall(get, "/workflows", nil)},
		{Tool: "workflow_list", Name: "private and shared", Seed: seedShapes(withWorkflow("shape-a"), withWorkflow("shape-b"), withPublished("shape-b", "shape-pub")),
			MCPArgs: shapeArgs(), REST: shapeCall(get, "/workflows", nil)},
		{Tool: "workflow_list", Name: "explicit window", Seed: seedShapes(withWorkflow("shape-a"), withWorkflow("shape-b"), withWorkflow("shape-c")),
			MCPArgs: shapeArgs("limit", 1, "offset", 1), REST: shapeCall(get, "/workflows?limit=1&offset=1", nil),
			Check: func(t *testing.T, mcp, _ any) { require.Len(t, mcp, 1) }},
		{Tool: "workflow_list", Name: "negative limit", Failure: true,
			MCPArgs: shapeArgs("limit", -1), REST: shapeCall(get, "/workflows?limit=-1", nil)},

		// --- workflow_get ---
		{Tool: "workflow_get", Name: "private", Seed: seedShapes(withWorkflow("shape-wf"), func(t *testing.T, ds *domainStack) {
			layoutE2EWaitTerminal(t, ds, manifestRevisionOnDisk(t, ds, "shape-wf"))
		}),
			MCPArgs: shapeArgs("name", "shape-wf"), REST: shapeCall(get, "/workflows/shape-wf?result=json", nil)},
		{Tool: "workflow_get", Name: "same-name private and shared", Seed: seedShapes(withDualWorkflow()),
			MCPArgs: shapeArgs("name", "dual"), REST: shapeCall(get, "/workflows/dual?result=json", nil),
			Check: func(t *testing.T, mcp, _ any) {
				requireSameJSON(t, graphShape(t, queryE2EWorkflow("dual", "Start")), graphShape(t, mcp), "effective read chooses the private graph")
			}},
		{Tool: "workflow_get", Name: "missing", Failure: true,
			MCPArgs: shapeArgs("name", "ghost"), REST: shapeCall(get, "/workflows/ghost?result=json", nil)},

		// --- workflow_create / workflow_update / workflow_delete ---
		{Tool: "workflow_create", Name: "saved definition", Mutates: true, Volatile: shapeSavedVolatile, RawCheck: checkSavedWorkflowRaw,
			MCPArgs: shapeArgs("manifest", mustShapeJSON(created)), REST: shapeCall(post, "/workflows", created)},
		{Tool: "workflow_create", Name: "duplicate name", Failure: true, Seed: seedShapes(withWorkflow("shape-new")),
			MCPArgs: shapeArgs("manifest", mustShapeJSON(created)), REST: shapeCall(post, "/workflows", created)},
		{Tool: "workflow_update", Name: "saved definition", Mutates: true, Volatile: shapeSavedVolatile, RawCheck: checkSavedWorkflowRaw, Seed: seedShapes(withWorkflow("shape-wf")),
			MCPArgs: shapeArgs("name", "shape-wf", "manifest", mustShapeJSON(updated)), REST: shapeCall(put, "/workflows/shape-wf", updated)},
		{Tool: "workflow_update", Name: "missing", Failure: true,
			MCPArgs: shapeArgs("name", "ghost", "manifest", mustShapeJSON(updated)), REST: shapeCall(put, "/workflows/ghost", updated)},
		{Tool: "workflow_delete", Name: "status result", Mutates: true, Seed: seedShapes(withWorkflow("shape-wf")),
			MCPArgs: shapeArgs("name", "shape-wf"), REST: shapeCall(del, "/workflows/shape-wf?result=json", nil)},
		{Tool: "workflow_delete", Name: "missing", Failure: true,
			MCPArgs: shapeArgs("name", "ghost"), REST: shapeCall(del, "/workflows/ghost?result=json", nil)},

		// --- workflow_validate ---
		{Tool: "workflow_validate", Name: "valid", Seed: seedShapes(withWorkflow("shape-wf")),
			MCPArgs: shapeArgs("name", "shape-wf"), REST: shapeCall(post, "/workflows/shape-wf/validate", nil)},
		{Tool: "workflow_validate", Name: "missing", Failure: true,
			MCPArgs: shapeArgs("name", "ghost"), REST: shapeCall(post, "/workflows/ghost/validate", nil)},

		// --- workflow_list_files ---
		{Tool: "workflow_list_files", Name: "workflow files", Seed: seedShapes(withWorkflow("shape-wf"), withFile("shape-wf", "a.txt", "a"), withFile("shape-wf", "b.txt", "b")),
			MCPArgs: shapeArgs("name", "shape-wf"), REST: shapeCall(get, "/workflows/shape-wf/files", nil)},
		{Tool: "workflow_list_files", Name: "explicit window", Seed: seedShapes(withWorkflow("shape-wf"), withFile("shape-wf", "a.txt", "a"), withFile("shape-wf", "b.txt", "b")),
			MCPArgs: shapeArgs("name", "shape-wf", "limit", 1, "offset", 1), REST: shapeCall(get, "/workflows/shape-wf/files?limit=1&offset=1", nil),
			Check: func(t *testing.T, mcp, _ any) { require.Len(t, mcp, 1) }},
		{Tool: "workflow_list_files", Name: "library both scopes", Seed: seedShapes(withShadowedLibrary(), withLibrary(true, "prompts/only-shared.md", "S")),
			MCPArgs: shapeArgs("name", "@lib"), REST: shapeCall(get, "/workflows/@lib/files", nil)},
		{Tool: "workflow_list_files", Name: "empty library",
			MCPArgs: shapeArgs("name", "@lib"), REST: shapeCall(get, "/workflows/@lib/files", nil)},
		{Tool: "workflow_list_files", Name: "missing", Failure: true,
			MCPArgs: shapeArgs("name", "ghost"), REST: shapeCall(get, "/workflows/ghost/files", nil)},

		// --- workflow_read_file ---
		{Tool: "workflow_read_file", Name: "workflow file", Seed: seedShapes(withWorkflow("shape-wf"), withFile("shape-wf", "prompts/review.md", "Review {{topic}}.\n")),
			MCPArgs: shapeArgs("name", "shape-wf", "path", "prompts/review.md"), REST: shapeCall(get, "/workflows/shape-wf/files/prompts/review.md?result=json", nil)},
		{Tool: "workflow_read_file", Name: "same-name private and shared", Seed: seedShapes(withDualWorkflow()),
			MCPArgs: shapeArgs("name", "dual", "path", "workflow.json"), REST: shapeCall(get, "/workflows/dual/files/workflow.json?result=json", nil),
			Check: func(t *testing.T, mcp, _ any) {
				content := mcp.(map[string]any)["content"].(string)
				requireSameJSON(t, graphShape(t, queryE2EWorkflow("dual", "Start")), graphShape(t, decodeShapeJSON(t, []byte(content))), "file reader chooses the private graph")
			}},
		{Tool: "workflow_read_file", Name: "library effective read prefers private", Seed: seedShapes(withShadowedLibrary()),
			MCPArgs: shapeArgs("name", "@lib", "path", "prompts/x.md"), REST: shapeCall(get, "/workflows/@lib/files/prompts/x.md?result=json", nil)},
		{Tool: "workflow_read_file", Name: "library shared scope", Seed: seedShapes(withShadowedLibrary()),
			MCPArgs: shapeArgs("name", "@lib", "path", "prompts/x.md", "scope", "shared"), REST: shapeCall(get, "/workflows/@lib/files/prompts/x.md?result=json&scope=shared", nil)},
		{Tool: "workflow_read_file", Name: "library private scope", Seed: seedShapes(withShadowedLibrary()),
			MCPArgs: shapeArgs("name", "@lib", "path", "prompts/x.md", "scope", "private"), REST: shapeCall(get, "/workflows/@lib/files/prompts/x.md?result=json&scope=private", nil)},
		{Tool: "workflow_read_file", Name: "missing file", Failure: true, Seed: seedShapes(withWorkflow("shape-wf")),
			MCPArgs: shapeArgs("name", "shape-wf", "path", "nope.md"), REST: shapeCall(get, "/workflows/shape-wf/files/nope.md?result=json", nil)},
		{Tool: "workflow_read_file", Name: "reserved spelling @LIB", Failure: true,
			MCPArgs: shapeArgs("name", "@LIB", "path", "x.md"), REST: shapeCall(get, "/workflows/@LIB/files/x.md?result=json", nil)},
		{Tool: "workflow_read_file", Name: "scope on an ordinary workflow", Failure: true, Seed: seedShapes(withWorkflow("shape-wf")),
			MCPArgs: shapeArgs("name", "shape-wf", "path", "workflow.json", "scope", "shared"), REST: shapeCall(get, "/workflows/shape-wf/files/workflow.json?result=json&scope=shared", nil)},

		// --- workflow_write_file / workflow_delete_file ---
		{Tool: "workflow_write_file", Name: "workflow file", Mutates: true, Seed: seedShapes(withWorkflow("shape-wf")),
			MCPArgs: shapeArgs("name", "shape-wf", "path", "notes.md", "content", "hello"), REST: shapeCall(put, "/workflows/shape-wf/files/notes.md", "hello")},
		{Tool: "workflow_write_file", Name: "library private", Mutates: true,
			MCPArgs: shapeArgs("name", "@lib", "path", "prompts/new.md", "content", "x", "scope", "private"), REST: shapeCall(put, "/workflows/@lib/files/prompts/new.md?scope=private", "x")},
		{Tool: "workflow_write_file", Name: "invalid library path", Failure: true,
			MCPArgs: shapeArgs("name", "@lib", "path", "workflow.json", "content", "x"), REST: shapeCall(put, "/workflows/@lib/files/workflow.json", "x")},
		{Tool: "workflow_write_file", Name: "shared library needs admin", Failure: true, Ctx: shapeAsUser,
			MCPArgs: shapeArgs("name", "@lib", "path", "prompts/s.md", "content", "x", "scope", "shared"), REST: shapeCall(put, "/workflows/@lib/files/prompts/s.md?scope=shared", "x")},
		{Tool: "workflow_delete_file", Name: "workflow file", Mutates: true, Seed: seedShapes(withWorkflow("shape-wf"), withFile("shape-wf", "notes.md", "n")),
			MCPArgs: shapeArgs("name", "shape-wf", "path", "notes.md"), REST: shapeCall(del, "/workflows/shape-wf/files/notes.md?result=json", nil)},
		{Tool: "workflow_delete_file", Name: "library private", Mutates: true, Seed: seedShapes(withLibrary(false, "prompts/x.md", "P")),
			MCPArgs: shapeArgs("name", "@lib", "path", "prompts/x.md", "scope", "private"), REST: shapeCall(del, "/workflows/@lib/files/prompts/x.md?scope=private&result=json", nil)},
		{Tool: "workflow_delete_file", Name: "missing file", Failure: true, Seed: seedShapes(withWorkflow("shape-wf")),
			MCPArgs: shapeArgs("name", "shape-wf", "path", "nope.md"), REST: shapeCall(del, "/workflows/shape-wf/files/nope.md?result=json", nil)},

		// --- visibility changes: publish / set_visibility / copy ---
		{Tool: "workflow_publish", Name: "public", Mutates: true, Seed: seedShapes(withWorkflow("shape-wf")),
			MCPArgs: shapeArgs("name", "shape-wf", "publishedName", "shape-pub", "visibility", "public"),
			REST:    shapeCall(post, "/workflows/shape-wf/publish", map[string]any{"publishedName": "shape-pub", "visibility": "public"})},
		{Tool: "workflow_publish", Name: "department", Mutates: true, Seed: seedShapes(withWorkflow("shape-wf")),
			MCPArgs: shapeArgs("name", "shape-wf", "publishedName", "shape-pub", "visibility", "department", "department", "default"),
			REST:    shapeCall(post, "/workflows/shape-wf/publish", map[string]any{"publishedName": "shape-pub", "visibility": "department", "department": "default"})},
		{Tool: "workflow_publish", Name: "invalid visibility", Failure: true, Seed: seedShapes(withWorkflow("shape-wf")),
			MCPArgs: shapeArgs("name", "shape-wf", "publishedName", "shape-pub", "visibility", "galaxy"),
			REST:    shapeCall(post, "/workflows/shape-wf/publish", map[string]any{"publishedName": "shape-pub", "visibility": "galaxy"})},
		{Tool: "workflow_set_visibility", Name: "public to department", Mutates: true, Seed: seedShapes(withWorkflow("shape-wf"), withPublished("shape-wf", "shape-pub")),
			MCPArgs: shapeArgs("name", "shape-pub", "visibility", "department", "department", "default"),
			REST:    shapeCall(put, "/workflows/shape-pub/visibility", map[string]any{"visibility": "department", "department": "default"})},
		{Tool: "workflow_set_visibility", Name: "missing", Failure: true,
			MCPArgs: shapeArgs("name", "ghost", "visibility", "public"), REST: shapeCall(put, "/workflows/ghost/visibility", map[string]any{"visibility": "public"})},
		{Tool: "workflow_copy", Name: "shared to private", Mutates: true, Seed: seedShapes(withWorkflow("shape-wf"), withPublished("shape-wf", "shape-pub")),
			MCPArgs: shapeArgs("name", "shape-pub", "newName", "shape-copy"), REST: shapeCall(post, "/workflows/shape-pub/copy", map[string]any{"newName": "shape-copy"})},
		{Tool: "workflow_copy", Name: "missing", Failure: true,
			MCPArgs: shapeArgs("name", "ghost", "newName", "shape-copy"), REST: shapeCall(post, "/workflows/ghost/copy", map[string]any{"newName": "shape-copy"})},

		// --- admin lifecycle ---
		{Tool: "workflow_rename", Name: "renamed", Mutates: true, Seed: seedShapes(withWorkflow("shape-wf")),
			MCPArgs: shapeArgs("name", "shape-wf", "newName", "shape-renamed"), REST: shapeCall(post, "/workflows/shape-wf/rename", map[string]any{"newName": "shape-renamed"})},
		{Tool: "workflow_rename", Name: "non-admin", Failure: true, Ctx: shapeAsUser, Seed: seedShapes(withWorkflow("shape-wf")),
			MCPArgs: shapeArgs("name", "shape-wf", "newName", "shape-renamed"), REST: shapeCall(post, "/workflows/shape-wf/rename", map[string]any{"newName": "shape-renamed"})},
		{Tool: "workflow_unpublish", Name: "unpublished", Mutates: true, Seed: seedShapes(withWorkflow("shape-wf"), withPublished("shape-wf", "shape-pub")),
			MCPArgs: shapeArgs("name", "shape-pub"), REST: shapeCall(post, "/workflows/shape-pub/unpublish", nil)},
		{Tool: "workflow_unpublish", Name: "non-admin", Failure: true, Ctx: shapeAsUser, Seed: seedShapes(withWorkflow("shape-wf"), withPublished("shape-wf", "shape-pub")),
			MCPArgs: shapeArgs("name", "shape-pub"), REST: shapeCall(post, "/workflows/shape-pub/unpublish", nil)},
		{Tool: "workflow_duplicate", Name: "duplicated", Mutates: true, Seed: seedShapes(withWorkflow("shape-wf")),
			MCPArgs: shapeArgs("name", "shape-wf", "newName", "shape-dup"), REST: shapeCall(post, "/workflows/shape-wf/duplicate", map[string]any{"newName": "shape-dup"})},
		{Tool: "workflow_duplicate", Name: "non-admin", Failure: true, Ctx: shapeAsUser, Seed: seedShapes(withWorkflow("shape-wf")),
			MCPArgs: shapeArgs("name", "shape-wf", "newName", "shape-dup"), REST: shapeCall(post, "/workflows/shape-wf/duplicate", map[string]any{"newName": "shape-dup"})},
		{Tool: "workflow_archive", Name: "archived", Mutates: true, Seed: seedShapes(withWorkflow("shape-wf")),
			MCPArgs: shapeArgs("name", "shape-wf"), REST: shapeCall(post, "/workflows/shape-wf/archive", nil)},
		{Tool: "workflow_archive", Name: "missing", Failure: true,
			MCPArgs: shapeArgs("name", "ghost"), REST: shapeCall(post, "/workflows/ghost/archive", nil)},
		{Tool: "workflow_unarchive", Name: "unarchived", Mutates: true, Seed: seedShapes(withWorkflow("shape-wf"), withArchived("shape-wf")),
			MCPArgs: shapeArgs("name", "shape-wf"), REST: shapeCall(post, "/workflows/shape-wf/unarchive", nil)},
		{Tool: "workflow_unarchive", Name: "non-admin", Failure: true, Ctx: shapeAsUser, Seed: seedShapes(withWorkflow("shape-wf"), withArchived("shape-wf")),
			MCPArgs: shapeArgs("name", "shape-wf"), REST: shapeCall(post, "/workflows/shape-wf/unarchive", nil)},
		{Tool: "workflow_transfer_ownership", Name: "transferred", Mutates: true, Seed: seedShapes(withWorkflow("shape-wf")),
			MCPArgs: shapeArgs("name", "shape-wf", "newOwner", localDefaultUser.String()),
			REST:    shapeCall(post, "/workflows/shape-wf/transfer", map[string]any{"newOwner": localDefaultUser.String()})},
		{Tool: "workflow_transfer_ownership", Name: "invalid owner id", Failure: true, Seed: seedShapes(withWorkflow("shape-wf")),
			MCPArgs: shapeArgs("name", "shape-wf", "newOwner", "not-a-uuid"), REST: shapeCall(post, "/workflows/shape-wf/transfer", map[string]any{"newOwner": "not-a-uuid"})},
		{Tool: "workflow_audit", Name: "trail", Seed: seedShapes(withWorkflow("shape-wf"), withArchived("shape-wf"), withUnarchived("shape-wf")),
			MCPArgs: shapeArgs("name", "shape-wf"), REST: shapeCall(get, "/workflows/shape-wf/audit", nil)},
		{Tool: "workflow_audit", Name: "empty trail",
			MCPArgs: shapeArgs("name", "ghost"), REST: shapeCall(get, "/workflows/ghost/audit", nil)},
		{Tool: "workflow_audit", Name: "non-admin", Failure: true, Ctx: shapeAsUser, Seed: seedShapes(withWorkflow("shape-wf")),
			MCPArgs: shapeArgs("name", "shape-wf"), REST: shapeCall(get, "/workflows/shape-wf/audit", nil)},

		// --- parallel groups ---
		{Tool: "workflow_group_upsert", Name: "fan-out", Mutates: true, Seed: seedShapes(withGroupHost()),
			MCPArgs: shapeArgs("name", "shape-branches", "group", shapeFanoutGroup), REST: shapeCall(put, "/workflows/shape-branches/groups/fanout", shapeFanoutGroup)},
		{Tool: "workflow_group_upsert", Name: "invalid rule", Failure: true, Seed: seedShapes(withGroupHost()),
			MCPArgs: shapeArgs("name", "shape-branches", "group", shapeInvalidRuleGroup), REST: shapeCall(put, "/workflows/shape-branches/groups/fanout", shapeInvalidRuleGroup)},
		{Tool: "workflow_group_get", Name: "single", Seed: seedShapes(withGroupHost(), withFanoutGroup()),
			MCPArgs: shapeArgs("name", "shape-branches", "nodeId", "fanout"), REST: shapeCall(get, "/workflows/shape-branches/groups/fanout", nil)},
		{Tool: "workflow_group_get", Name: "list", Seed: seedShapes(withGroupHost(), withFanoutGroup()),
			MCPArgs: shapeArgs("name", "shape-branches"), REST: shapeCall(get, "/workflows/shape-branches/groups", nil)},
		{Tool: "workflow_group_get", Name: "empty list", Seed: seedShapes(withGroupHost()),
			MCPArgs: shapeArgs("name", "shape-branches"), REST: shapeCall(get, "/workflows/shape-branches/groups", nil)},
		{Tool: "workflow_group_get", Name: "unknown node", Failure: true, Seed: seedShapes(withGroupHost()),
			MCPArgs: shapeArgs("name", "shape-branches", "nodeId", "nope"), REST: shapeCall(get, "/workflows/shape-branches/groups/nope", nil)},
		{Tool: "workflow_group_delete", Name: "deleted", Mutates: true, Seed: seedShapes(withGroupHost(), withFanoutGroup()),
			MCPArgs: shapeArgs("name", "shape-branches", "nodeId", "fanout"), REST: shapeCall(del, "/workflows/shape-branches/groups/fanout", nil)},
		{Tool: "workflow_group_delete", Name: "unknown node", Failure: true, Seed: seedShapes(withGroupHost()),
			MCPArgs: shapeArgs("name", "shape-branches", "nodeId", "nope"), REST: shapeCall(del, "/workflows/shape-branches/groups/nope", nil)},

		// --- both automatic layout retries ---
		{Tool: "workflow_layout_retry", Name: "accepted", Mutates: true, Boot: bootQueryStack,
			Seed: seedShapes(withWorkflow("shape-layout")), Prepare: prepareWorkflowRetry, Volatile: []string{"/savedRevision"}, RawCheck: checkWorkflowRetryRaw,
			MCPArgs: func(st shapeState) map[string]any {
				return map[string]any{"name": st["name"], "expectedRevision": st["revision"]}
			},
			REST: func(st shapeState) shapeREST {
				return shapeREST{Method: post, Target: "/workflows/" + st["name"] + "/layout/retry", Body: map[string]any{"expectedRevision": st["revision"]}}
			}},
		{Tool: "workflow_layout_retry", Name: "stale revision", Failure: true, Boot: bootQueryStack, Seed: seedShapes(withWorkflow("shape-layout")),
			MCPArgs: shapeArgs("name", "shape-layout", "expectedRevision", "stale-revision"),
			REST:    shapeCall(post, "/workflows/shape-layout/layout/retry", map[string]any{"expectedRevision": "stale-revision"})},
		{Tool: "instance_layout_retry", Name: "accepted", Mutates: true, Boot: bootQueryStack,
			Seed: seedShapes(withWorkflow("shape-layout")), Prepare: prepareInstanceRetry, Volatile: []string{"/savedRevision"}, RawCheck: checkInstanceRetryRaw,
			MCPArgs: func(st shapeState) map[string]any {
				return map[string]any{"id": st["id"], "expectedRevision": st["revision"]}
			},
			REST: func(st shapeState) shapeREST {
				return shapeREST{Method: post, Target: "/instances/" + st["id"] + "/layout/retry", Body: map[string]any{"expectedRevision": st["revision"]}}
			}},
		{Tool: "instance_layout_retry", Name: "stale revision", Failure: true, Boot: bootQueryStack, Seed: seedTriggeredInstance,
			MCPArgs: func(st shapeState) map[string]any {
				return map[string]any{"id": st["id"], "expectedRevision": "stale-revision"}
			},
			REST: func(st shapeState) shapeREST {
				return shapeREST{Method: post, Target: "/instances/" + st["id"] + "/layout/retry", Body: map[string]any{"expectedRevision": "stale-revision"}}
			}},
	}
}

func TestShapeHarness_PrepareRequiresTwoStacks(t *testing.T) {
	t.Parallel()
	c := shapeCase{
		Tool: "workflow_layout_retry", Name: "prepare on one stack",
		Prepare: func(_ *testing.T, _ *domainStack, st shapeState) shapeState { return st },
		MCPArgs: shapeArgs(), REST: shapeCall(http.MethodGet, "/workflows", nil),
	}
	require.Error(t, validateShapeCase(c))
	c.Mutates = true
	require.NoError(t, validateShapeCase(c))
}

func TestMCPShapes_GroupValidationFindingsMatchREST(t *testing.T) {
	ds, _ := bootShapeStack(t)
	ctx := adminCtxForLocalUser(t, ds)
	withGroupHost()(t, ds)

	status, raw := restDo(t, shapeRouter(ds), ctx, shapeREST{Method: http.MethodPut, Target: "/workflows/shape-branches/groups/fanout", Body: shapeInvalidRuleGroup})
	require.Equal(t, http.StatusUnprocessableEntity, status, string(raw))
	var rest struct {
		Code   string          `json:"code"`
		Valid  bool            `json:"valid"`
		Errors json.RawMessage `json:"errors"`
	}
	require.NoError(t, json.Unmarshal(raw, &rest))
	require.Equal(t, "GROUP_VALIDATION_FAILED", rest.Code)
	require.False(t, rest.Valid)

	res := callMCPTool(t, newMCPServer(ds), ctx, "workflow_group_upsert", map[string]any{"name": "shape-branches", "group": shapeInvalidRuleGroup})
	findings := mcpGroupFindings(t, res)
	require.NotEmpty(t, findings.Errors)
	got, err := json.Marshal(findings.Errors)
	require.NoError(t, err)
	require.JSONEq(t, string(rest.Errors), string(got), "MCP findings equal the REST 422 findings")
}

// requireMCPCodedError asserts res is the coded MCP tool error code/message.
func requireMCPCodedError(t *testing.T, res *gomcp.CallToolResult, code, message string, msgAndArgs ...any) {
	t.Helper()
	require.NotNil(t, res)
	require.True(t, res.IsError, msgAndArgs...)
	got := decodeToolErrorText(t, mcpText(t, res))
	require.Equal(t, code, got.Code, msgAndArgs...)
	require.Equal(t, message, got.Message, msgAndArgs...)
}

// mcpGroupFindings decodes a rejected group write: Content[0] is the coded
// GROUP_VALIDATION_FAILED envelope, Content[1] the REST-equal findings.
func mcpGroupFindings(t *testing.T, res *gomcp.CallToolResult) groupValidation {
	t.Helper()
	require.True(t, res.IsError, "a rejected group write is a tool error")
	require.Len(t, res.Content, 2, "coded envelope plus findings")
	require.Equal(t, "GROUP_VALIDATION_FAILED", decodeToolErrorText(t, mcpText(t, res)).Code)
	body, ok := res.Content[1].(gomcp.TextContent)
	require.True(t, ok, "findings must be text, got %T", res.Content[1])
	v := decodeGroupValidation(t, body.Text)
	require.False(t, v.Valid)
	return v
}

// mcpFileContent decodes a successful workflow_read_file result.
func mcpFileContent(t *testing.T, res *gomcp.CallToolResult) apidto.FileContent {
	t.Helper()
	require.False(t, res.IsError, mcpText(t, res))
	var fc apidto.FileContent
	require.NoError(t, json.Unmarshal([]byte(mcpText(t, res)), &fc))
	return fc
}

// graphShape copies graph JSON at the boundary; expected graphs never alias
// mutable repository or response values.
func graphShape(t *testing.T, v any) any {
	t.Helper()
	m := decodeShapeJSON(t, []byte(mustShapeJSON(v))).(map[string]any)
	return map[string]any{"nodes": m["nodes"], "edges": m["edges"]}
}

func retryShapeState(t *testing.T, ds *domainStack, revision string, st shapeState, graph any) shapeState {
	t.Helper()
	record, err := ds.layout.store.Get(context.Background(), revision)
	require.NoError(t, err)
	st["revision"] = revision
	st["generation"] = strconv.FormatInt(record.JobGeneration, 10)
	st["graph"] = mustShapeJSON(graphShape(t, graph))
	return st
}

func checkSavedWorkflowRaw(t *testing.T, mcp, rest shapeObservation) {
	t.Helper()
	for _, o := range []shapeObservation{mcp, rest} {
		out := o.Value.(map[string]any)
		id, err := uuid.Parse(out["id"].(string))
		require.NoError(t, err)
		require.NotEqual(t, uuid.Nil, id)
		pres := out["presentation"].(map[string]any)
		_, err = time.Parse(time.RFC3339, pres["savedAt"].(string))
		require.NoError(t, err)
		name := out["name"].(string)
		saved, err := o.Stack.workflowSvc.Load(o.Context, name)
		require.NoError(t, err)
		definition, err := apimap.WorkflowDefinition(saved)
		require.NoError(t, err)
		requireSameJSON(t, decodeShapeJSON(t, definition), out)
		require.Equal(t, manifestRevisionOnDisk(t, o.Stack, name), pres["revision"])
		label := "Created"
		if name == "shape-wf" {
			label = "Updated"
		}
		requireSameJSON(t, graphShape(t, queryE2EWorkflow(name, label)), graphShape(t, saved), "authored graph is saved unchanged")
	}
}

func checkRetryGeneration(t *testing.T, o shapeObservation, revision string, graph any) {
	t.Helper()
	out := o.Value.(map[string]any)
	require.Equal(t, o.State["revision"], out["savedRevision"])
	require.Equal(t, revision, out["savedRevision"])
	record, err := o.Stack.layout.store.Get(o.Context, revision)
	require.NoError(t, err)
	generation, err := out["jobGeneration"].(json.Number).Int64()
	require.NoError(t, err)
	before, err := strconv.ParseInt(o.State["generation"], 10, 64)
	require.NoError(t, err)
	require.Equal(t, record.JobGeneration, generation)
	require.Greater(t, generation, before)
	expectedGraph := decodeShapeJSON(t, []byte(o.State["graph"]))
	requireSameJSON(t, expectedGraph, graphShape(t, graph), "retry preserves persisted graph")
	requireSameJSON(t, expectedGraph, graphShape(t, decodeShapeJSON(t, record.Manifest)), "retry preserves its immutable arrangement input")
}

func checkWorkflowRetryRaw(t *testing.T, mcp, rest shapeObservation) {
	t.Helper()
	for _, o := range []shapeObservation{mcp, rest} {
		wf, err := o.Stack.workflowSvc.Load(o.Context, o.State["name"])
		require.NoError(t, err)
		checkRetryGeneration(t, o, manifestRevisionOnDisk(t, o.Stack, o.State["name"]), wf)
	}
}

func checkInstanceRetryRaw(t *testing.T, mcp, rest shapeObservation) {
	t.Helper()
	for _, o := range []shapeObservation{mcp, rest} {
		id := uuid.MustParse(o.State["id"])
		inst, err := o.Stack.instanceRepo.Get(o.Context, id)
		require.NoError(t, err)
		checkRetryGeneration(t, o, snapshotRevision(t, o.Stack, id), inst.WorkflowSnapshot)
	}
}

func workflowWindowShapeCases() []shapeCase {
	librarySeed := seedShapes(withLibrary(false, "a.md", "A"), withLibrary(false, "c.md", "C"), withLibrary(false, "e.md", "E"), withLibrary(true, "b.md", "B"), withLibrary(true, "d.md", "D"))
	libraryCheck := func(private, shared []string) func(*testing.T, any, any) {
		return func(t *testing.T, mcp, _ any) {
			requireSameJSON(t, map[string]any{"private": private, "shared": shared}, mcp)
		}
	}
	auditSeed := func(t *testing.T, ds *domainStack) shapeState {
		t.Helper()
		store := adaptsqlite.NewAuditRepo(ds.db)
		// Deliberately scrambled insertion and tied times: expected order is
		// independently authored, not computed with the window helper.
		for _, n := range []int{3, 1, 4, 2} {
			at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
			if n == 4 {
				at = at.Add(-time.Hour)
			}
			require.NoError(t, store.Append(context.Background(), audit.Event{ID: uuid.MustParse("00000000-0000-0000-0000-00000000000" + strconv.Itoa(n)), OccurredAt: at, ActorID: localDefaultUser.String(), Action: audit.ActionWorkflowPublish, Target: "shape-audit", Detail: `{}`}))
		}
		return shapeState{}
	}
	return []shapeCase{
		{Tool: "workflow_list_files", Name: "library explicit window", Seed: librarySeed,
			MCPArgs: shapeArgs("name", "@lib", "limit", 1, "offset", 1), REST: shapeCall(http.MethodGet, "/workflows/@lib/files?limit=1&offset=1", nil), Check: libraryCheck([]string{"c.md"}, []string{"d.md"})},
		{Tool: "workflow_list_files", Name: "library offset past end", Seed: librarySeed,
			MCPArgs: shapeArgs("name", "@lib", "offset", 9), REST: shapeCall(http.MethodGet, "/workflows/@lib/files?offset=9", nil), Check: libraryCheck([]string{}, []string{})},
		{Tool: "workflow_list_files", Name: "library omitted window", Seed: librarySeed,
			MCPArgs: shapeArgs("name", "@lib"), REST: shapeCall(http.MethodGet, "/workflows/@lib/files", nil), Check: libraryCheck([]string{"a.md", "c.md", "e.md"}, []string{"b.md", "d.md"})},
		{Tool: "workflow_list_files", Name: "library invalid window", Failure: true,
			MCPArgs: shapeArgs("name", "@lib", "limit", -1), REST: shapeCall(http.MethodGet, "/workflows/@lib/files?limit=-1", nil)},
		{Tool: "workflow_audit", Name: "explicit tied-time page", Seed: auditSeed,
			MCPArgs: shapeArgs("name", "shape-audit", "limit", 2, "offset", 1), REST: shapeCall(http.MethodGet, "/workflows/shape-audit/audit?limit=2&offset=1", nil), Check: func(t *testing.T, mcp, _ any) {
				items := mcp.([]any)
				require.Len(t, items, 2)
				require.Equal(t, "00000000-0000-0000-0000-000000000002", items[0].(map[string]any)["id"])
				require.Equal(t, "00000000-0000-0000-0000-000000000003", items[1].(map[string]any)["id"])
			}},
		{Tool: "workflow_audit", Name: "explicit offset past end", Seed: auditSeed,
			MCPArgs: shapeArgs("name", "shape-audit", "offset", 9), REST: shapeCall(http.MethodGet, "/workflows/shape-audit/audit?offset=9", nil), Check: func(t *testing.T, mcp, _ any) { require.Equal(t, []any{}, mcp) }},
	}
}
