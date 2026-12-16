package http_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/adapter/filesystem"
	adapthttp "github.com/arbitron/arbitron/adapter/http"
	"github.com/arbitron/arbitron/domain/audit"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/workflow"
)

// restAuditStore is an audit.EventStore honouring target/actor filters and
// newest-first order; listCalls proves whether the service reached the store.
type restAuditStore struct {
	mu        sync.Mutex
	events    []audit.Event
	listCalls int
}

func (s *restAuditStore) Append(_ context.Context, ev audit.Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, ev)
	return nil
}

func (s *restAuditStore) ListByActor(_ context.Context, actorID string, limit int) ([]audit.Event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []audit.Event{}
	for i := len(s.events) - 1; i >= 0; i-- {
		if s.events[i].ActorID == actorID {
			out = append(out, s.events[i])
			if limit > 0 && len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

func (s *restAuditStore) ListByTarget(_ context.Context, target string) ([]audit.Event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.listCalls++
	out := []audit.Event{}
	for i := len(s.events) - 1; i >= 0; i-- {
		if s.events[i].Target == target {
			out = append(out, s.events[i])
		}
	}
	return out, nil
}

type workflowAdminFixture struct {
	repo  *filesystem.WorkflowRepo
	svc   *workflow.Service
	store *restAuditStore
	h     *adapthttp.WorkflowAdminHandler
}

func newWorkflowAdminFixture(t *testing.T) *workflowAdminFixture {
	t.Helper()
	repo := filesystem.NewWorkflowRepo(t.TempDir())
	svc := workflow.NewWorkflowService(repo, nil)
	svc.SetGroupCheckers(stubProfileChecker{"agent-p": "agent", "chat-p": "chat"}, newMockFileReader())
	store := &restAuditStore{}
	auditSvc := audit.NewService(store)
	svc.SetAudit(auditSvc)
	return &workflowAdminFixture{repo: repo, svc: svc, store: store, h: adapthttp.NewWorkflowAdminHandler(svc, auditSvc)}
}

func workflowAdminMux(h *adapthttp.WorkflowAdminHandler) chi.Router {
	r := chi.NewRouter()
	r.Route("/workflows", func(r chi.Router) {
		r.Post("/{name}/rename", h.Rename)
		r.Post("/{name}/duplicate", h.Duplicate)
		r.Post("/{name}/unpublish", h.Unpublish)
		r.Post("/{name}/archive", h.Archive)
		r.Post("/{name}/unarchive", h.Unarchive)
		r.Post("/{name}/transfer", h.Transfer)
		r.Get("/{name}/audit", h.Audit)
		r.Get("/{name}/groups", h.ListGroups)
		r.Get("/{name}/groups/{nodeId}", h.GetGroup)
		r.Put("/{name}/groups/{nodeId}", h.UpsertGroup)
		r.Delete("/{name}/groups/{nodeId}", h.DeleteGroup)
	})
	return r
}

func adminTransform(id string) workflow.Node {
	return workflow.Node{ID: id, Type: workflow.NodeTypeTransform, Config: workflow.NodeConfig{
		Operations: []workflow.Operation{{Variable: id + "_ran", Operation: "set", Value: true}},
	}}
}

func adminBranchesWorkflow(name string) *workflow.Workflow {
	return &workflow.Workflow{Name: name, Description: "branches", Author: "t", Nodes: []workflow.Node{
		adminTransform("a1"), adminTransform("b1"), adminTransform("done"), adminTransform("failed"),
	}}
}

// adminChainedWorkflow: group "first" continues on success into group "second";
// deleting "second" would leave "first" without its success edge.
func adminChainedWorkflow() *workflow.Workflow {
	branches := func(tasks ...workflow.GroupTask) *workflow.GroupConfig {
		return &workflow.GroupConfig{Form: workflow.GroupFormBranches, Tasks: tasks, CompletionRule: workflow.GroupRuleAllSucceed,
			UnfinishedBehavior: workflow.GroupUnfinishedWaitForRemaining, GatherMode: workflow.GroupGatherResults}
	}
	return &workflow.Workflow{
		Name: "chained", Description: "sequential groups", Author: "t",
		Nodes: []workflow.Node{
			{ID: "first", Type: workflow.NodeTypeParallelGroup, Entrypoint: true, Config: workflow.NodeConfig{Group: branches(workflow.GroupTask{Key: "a", Entry: "a1"}, workflow.GroupTask{Key: "b", Entry: "b1"})}},
			{ID: "second", Type: workflow.NodeTypeParallelGroup, Config: workflow.NodeConfig{Group: branches(workflow.GroupTask{Key: "x", Entry: "x1"}, workflow.GroupTask{Key: "y", Entry: "y1"})}},
			adminTransform("a1"), adminTransform("b1"), adminTransform("x1"), adminTransform("y1"), adminTransform("done"), adminTransform("failed"),
		},
		Edges: []workflow.Edge{
			{Source: "first", Target: "a1", Output: workflow.GroupPortTask, Label: "a"},
			{Source: "first", Target: "b1", Output: workflow.GroupPortTask, Label: "b"},
			{Source: "first", Target: "second", Output: workflow.GroupPortSuccess},
			{Source: "first", Target: "failed", Output: workflow.GroupPortFailure},
			{Source: "second", Target: "x1", Output: workflow.GroupPortTask, Label: "x"},
			{Source: "second", Target: "y1", Output: workflow.GroupPortTask, Label: "y"},
			{Source: "second", Target: "done", Output: workflow.GroupPortSuccess},
			{Source: "second", Target: "failed", Output: workflow.GroupPortFailure},
		},
	}
}

const adminFanoutGroup = `{"label":"Fan out","entrypoint":true,
 "config":{"form":"branches","tasks":[{"key":"second","entry":"b1"},{"key":"first","entry":"a1"}],
   "completionRule":"first_success","unfinishedBehavior":"cancel_unfinished","gatherMode":"results"},
 "successTarget":"done","failureTarget":"failed"}`

func storedHasNode(t *testing.T, repo *filesystem.WorkflowRepo, owner uuid.UUID, name, nodeID string) bool {
	t.Helper()
	wf, err := repo.Load(context.Background(), workflow.Private(owner), name)
	require.NoError(t, err)
	for _, n := range wf.Nodes {
		if n.ID == nodeID {
			return true
		}
	}
	return false
}

func TestWorkflowAdminHandler_LifecycleRejectsBadInput(t *testing.T) {
	cases := []struct {
		name   string
		target string
		body   string
		status int
		msg    string
	}{
		{"unsafe name", "/workflows/..%2Fx/rename", `{"newName":"y"}`, http.StatusNotFound, "workflow not found: ../x"},
		{"rename without newName", "/workflows/wf/rename", `{}`, http.StatusBadRequest, "newName is required"},
		{"rename unsafe newName", "/workflows/wf/rename", `{"newName":"a/b"}`, http.StatusBadRequest, "invalid new name: a/b"},
		{"rename unknown key", "/workflows/wf/rename", `{"newName":"ok","extra":1}`, http.StatusBadRequest, ""},
		{"duplicate without newName", "/workflows/wf/duplicate", `{}`, http.StatusBadRequest, "newName is required"},
		{"duplicate dot-dot", "/workflows/wf/duplicate", `{"newName":".."}`, http.StatusBadRequest, "invalid new name: .."},
		{"transfer without newOwner", "/workflows/wf/transfer", `{}`, http.StatusBadRequest, "newOwner is required"},
		{"transfer bad uuid", "/workflows/wf/transfer", `{"newOwner":"nope"}`, http.StatusBadRequest, "invalid newOwner: nope is not a valid user id"},
		{"archive with args", "/workflows/wf/archive", `{"x":1}`, http.StatusBadRequest, ""},
		{"unpublish non-object", "/workflows/wf/unpublish", `[1]`, http.StatusBadRequest, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newWorkflowAdminFixture(t)
			require.NoError(t, f.repo.Create(context.Background(), workflow.Private(restAdmin.UserID), "wf", adminBranchesWorkflow("wf")))
			rec := restDo(t, restAs(workflowAdminMux(f.h), restAdmin), http.MethodPost, tc.target, []byte(tc.body))
			assert.Equal(t, tc.status, rec.Code, rec.Body.String())
			if tc.msg != "" {
				assert.Equal(t, tc.msg, restJSON[adapthttp.ErrorResponse](t, rec).Error)
			}
			assert.True(t, storedHasNode(t, f.repo, restAdmin.UserID, "wf", "a1"), "the workflow is untouched")
		})
	}
}

func TestWorkflowAdminHandler_LifecycleForbiddenForRegularUser(t *testing.T) {
	ops := []struct{ target, body string }{
		{"/workflows/wf/rename", `{"newName":"wf2"}`},
		{"/workflows/wf/duplicate", `{"newName":"wf3"}`},
		{"/workflows/wf/unpublish", ``},
		{"/workflows/wf/archive", ``},
		{"/workflows/wf/unarchive", ``},
		{"/workflows/wf/transfer", `{"newOwner":"` + restOther.UserID.String() + `"}`},
	}
	for _, op := range ops {
		t.Run(op.target, func(t *testing.T) {
			f := newWorkflowAdminFixture(t)
			require.NoError(t, f.repo.Create(context.Background(), workflow.Private(restUser.UserID), "wf", adminBranchesWorkflow("wf")))
			var body []byte
			if op.body != "" {
				body = []byte(op.body)
			}
			rec := restDo(t, restAs(workflowAdminMux(f.h), restUser), http.MethodPost, op.target, body)
			assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
			assert.Equal(t, "FORBIDDEN", restErrCode(t, rec))
			assert.True(t, storedHasNode(t, f.repo, restUser.UserID, "wf", "a1"), "SINK: the owner's definition is untouched")
			assert.Empty(t, f.store.events, "no lifecycle audit was recorded")
		})
	}
}

// Every lifecycle op is admin-only in the service; the refusal precedes any lookup.
func TestWorkflowLifecycle_AuthorizationAtService(t *testing.T) {
	f := newWorkflowAdminFixture(t)
	regular := identity.WithIdentity(context.Background(), restUser)
	assert.ErrorIs(t, f.svc.Rename(regular, "wf", "wf2"), workflow.ErrForbidden)
	assert.ErrorIs(t, f.svc.Duplicate(regular, "wf", "wf2"), workflow.ErrForbidden)
	assert.ErrorIs(t, f.svc.Unpublish(regular, "wf"), workflow.ErrForbidden)
	assert.ErrorIs(t, f.svc.Archive(regular, "wf"), workflow.ErrForbidden)
	assert.ErrorIs(t, f.svc.Unarchive(regular, "wf"), workflow.ErrForbidden)
	assert.ErrorIs(t, f.svc.TransferOwnership(regular, "wf", restOther.UserID), workflow.ErrForbidden)
}

func seedAuditEvents(store *restAuditStore) {
	at := time.Date(2026, 6, 1, 12, 0, 0, 0, time.FixedZone("UTC+2", 2*60*60))
	store.events = []audit.Event{
		{ID: uuid.MustParse("00000000-0000-0000-0000-0000000000e1"), OccurredAt: at, ActorID: "system", Action: "workflow.create", Target: "wf-a", Detail: ""},
		{ID: uuid.MustParse("00000000-0000-0000-0000-0000000000e2"), OccurredAt: at.Add(time.Minute), ActorID: "u1", Action: "workflow.archive", Target: "wf-b", Detail: "{}"},
		{ID: uuid.MustParse("00000000-0000-0000-0000-0000000000e3"), OccurredAt: at.Add(2 * time.Minute), ActorID: "u1", Action: "workflow.rename", Target: "wf-a", Detail: `{"from":"x","to":"wf-a"}`},
		{ID: uuid.MustParse("00000000-0000-0000-0000-0000000000e4"), OccurredAt: at.Add(3 * time.Minute), ActorID: "u1", Action: "workflow.edit_shared", Target: "wf-a", Detail: "not-json"},
	}
}

func TestWorkflowAdminHandler_AuditAdminSeesEventsNewestFirst(t *testing.T) {
	f := newWorkflowAdminFixture(t)
	seedAuditEvents(f.store)
	rec := restDo(t, restAs(workflowAdminMux(f.h), restAdmin), http.MethodGet, "/workflows/wf-a/audit", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `[
		{"id":"00000000-0000-0000-0000-0000000000e4","occurredAt":"2026-06-01T10:03:00Z","actorId":"u1","action":"workflow.edit_shared","target":"wf-a","detail":"not-json"},
		{"id":"00000000-0000-0000-0000-0000000000e3","occurredAt":"2026-06-01T10:02:00Z","actorId":"u1","action":"workflow.rename","target":"wf-a","detail":{"from":"x","to":"wf-a"}},
		{"id":"00000000-0000-0000-0000-0000000000e1","occurredAt":"2026-06-01T10:00:00Z","actorId":"system","action":"workflow.create","target":"wf-a","detail":{}}]`, rec.Body.String())
}

func TestWorkflowAdminHandler_AuditWindow(t *testing.T) {
	f := newWorkflowAdminFixture(t)
	seedAuditEvents(f.store)
	rec := restDo(t, restAs(workflowAdminMux(f.h), restAdmin), http.MethodGet, "/workflows/wf-a/audit?limit=1&offset=1", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	got := restJSON[[]apidto.AuditEvent](t, rec)
	require.Len(t, got, 1)
	assert.Equal(t, "workflow.rename", got[0].Action)
	rec = restDo(t, restAs(workflowAdminMux(f.h), restAdmin), http.MethodGet, "/workflows/wf-a/audit?limit=1&offset=9", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.JSONEq(t, `[]`, rec.Body.String())
}

func TestWorkflowAdminHandler_AuditForbiddenForRegularUser(t *testing.T) {
	f := newWorkflowAdminFixture(t)
	seedAuditEvents(f.store)
	rec := restDo(t, restAs(workflowAdminMux(f.h), restUser), http.MethodGet, "/workflows/wf-a/audit", nil)
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Equal(t, "FORBIDDEN", restErrCode(t, rec))
	assert.Zero(t, f.store.listCalls, "the service refuses before reading the store")
}

func TestAuditService_AuthorizationAtService(t *testing.T) {
	store := &restAuditStore{}
	_, err := audit.NewService(store).ListByTarget(identity.WithIdentity(context.Background(), restUser), "wf-a")
	assert.ErrorIs(t, err, identity.ErrForbidden)
	assert.Zero(t, store.listCalls)
}

func TestWorkflowAdminHandler_AuditUnavailableWithoutService(t *testing.T) {
	f := newWorkflowAdminFixture(t)
	h := adapthttp.NewWorkflowAdminHandler(f.svc, nil)
	rec := restDo(t, restAs(workflowAdminMux(h), restAdmin), http.MethodGet, "/workflows/wf-a/audit", nil)
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	got := restJSON[adapthttp.ErrorResponse](t, rec)
	assert.Equal(t, "UNAVAILABLE", got.Code)
	assert.Equal(t, "audit trail is not available", got.Error)
}

// A service without a store has nothing recorded and (pre-existing behaviour,
// domain/audit/service.go:74-76) answers [] without a gate.
func TestWorkflowAdminHandler_AuditNilStoreReturnsEmptyList(t *testing.T) {
	f := newWorkflowAdminFixture(t)
	h := adapthttp.NewWorkflowAdminHandler(f.svc, audit.NewService(nil))
	for _, id := range []identity.Identity{restAdmin, restUser} {
		rec := restDo(t, restAs(workflowAdminMux(h), id), http.MethodGet, "/workflows/wf-a/audit", nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.JSONEq(t, `[]`, rec.Body.String())
	}
}

func TestWorkflowAdminHandler_GroupLifecycleForOwner(t *testing.T) {
	for _, owner := range []identity.Identity{restAdmin, restUser} {
		t.Run(string(owner.Role), func(t *testing.T) {
			f := newWorkflowAdminFixture(t)
			require.NoError(t, f.repo.Create(context.Background(), workflow.Private(owner.UserID), "branches", adminBranchesWorkflow("branches")))
			h := restAs(workflowAdminMux(f.h), owner)

			rec := restDo(t, h, http.MethodPut, "/workflows/branches/groups/fan%2Dout", []byte(adminFanoutGroup))
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			view := restJSON[apidto.GroupView](t, rec)
			assert.Equal(t, "fan-out", view.NodeID, "nodeId defaults to the unescaped path value")
			assert.True(t, view.Entrypoint)
			assert.Equal(t, map[string][]string{"second": {"b1"}, "first": {"a1"}}, view.Bodies)
			assert.Contains(t, string(view.Config), `"first_success"`)
			assert.True(t, storedHasNode(t, f.repo, owner.UserID, "branches", "fan-out"), "SINK: the group node is persisted")

			rec = restDo(t, h, http.MethodGet, "/workflows/branches/groups", nil)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			list := restJSON[[]apidto.GroupView](t, rec)
			require.Len(t, list, 1)
			assert.Equal(t, "fan-out", list[0].NodeID)

			rec = restDo(t, h, http.MethodGet, "/workflows/branches/groups/fan%2Dout", nil)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			assert.Equal(t, "fan-out", restJSON[apidto.GroupView](t, rec).NodeID)

			rec = restDo(t, h, http.MethodDelete, "/workflows/branches/groups/fan%2Dout", nil)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			res := restJSON[apidto.GroupDeleteResult](t, rec)
			assert.Equal(t, "fan-out", res.NodeID)
			assert.Equal(t, []string{"b1", "a1", "done", "failed"}, res.RetainedNodes, "body nodes in task order, then the targets")
			assert.False(t, storedHasNode(t, f.repo, owner.UserID, "branches", "fan-out"), "SINK: the group node is removed")
		})
	}
}

func TestWorkflowAdminHandler_GroupListWindow(t *testing.T) {
	f := newWorkflowAdminFixture(t)
	require.NoError(t, f.repo.Create(context.Background(), workflow.Private(restAdmin.UserID), "chained", adminChainedWorkflow()))
	h := restAs(workflowAdminMux(f.h), restAdmin)
	rec := restDo(t, h, http.MethodGet, "/workflows/chained/groups?limit=1&offset=1", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	list := restJSON[[]apidto.GroupView](t, rec)
	require.Len(t, list, 1)
	assert.Equal(t, "second", list[0].NodeID, "groups come in definition order before the window applies")
	rec = restDo(t, h, http.MethodGet, "/workflows/chained/groups?limit=5&offset=5", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.JSONEq(t, `[]`, rec.Body.String())
}

func TestWorkflowAdminHandler_GroupUpsertRejectsBadBodies(t *testing.T) {
	cases := []struct {
		name string
		body string
		msg  string
	}{
		{"unknown field", `{"bogus":1}`, "invalid group JSON: "},
		{"trailing data", `{"successTarget":"done"} {}`, "invalid group JSON: unexpected data after the group object"},
		{"empty body", ``, "invalid group JSON: "},
		{"node id mismatch", `{"nodeId":"other","successTarget":"done","failureTarget":"failed"}`, `group nodeId "other" does not match the path node id "fan-out"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newWorkflowAdminFixture(t)
			require.NoError(t, f.repo.Create(context.Background(), workflow.Private(restAdmin.UserID), "branches", adminBranchesWorkflow("branches")))
			rec := restDo(t, restAs(workflowAdminMux(f.h), restAdmin), http.MethodPut, "/workflows/branches/groups/fan-out", []byte(tc.body))
			assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
			assert.True(t, strings.HasPrefix(restJSON[adapthttp.ErrorResponse](t, rec).Error, tc.msg), rec.Body.String())
			assert.False(t, storedHasNode(t, f.repo, restAdmin.UserID, "branches", "fan-out"))
		})
	}
}

func TestWorkflowAdminHandler_GroupUpsertOntoNonGroupNodeIs400(t *testing.T) {
	f := newWorkflowAdminFixture(t)
	require.NoError(t, f.repo.Create(context.Background(), workflow.Private(restAdmin.UserID), "branches", adminBranchesWorkflow("branches")))
	rec := restDo(t, restAs(workflowAdminMux(f.h), restAdmin), http.MethodPut, "/workflows/branches/groups/a1", []byte(adminFanoutGroup))
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	assert.Equal(t, "BAD_REQUEST", restErrCode(t, rec))
	assert.True(t, strings.HasPrefix(restJSON[adapthttp.ErrorResponse](t, rec).Error, "invalid group: "))
}

func storedAdminDefinition(t *testing.T, f *workflowAdminFixture, name string) []byte {
	t.Helper()
	wf, err := f.repo.Load(context.Background(), workflow.Private(restAdmin.UserID), name)
	require.NoError(t, err)
	data, err := json.Marshal(wf)
	require.NoError(t, err)
	return data
}

func TestWorkflowAdminHandler_GroupUpsertValidationIs422(t *testing.T) {
	f := newWorkflowAdminFixture(t)
	require.NoError(t, f.repo.Create(context.Background(), workflow.Private(restAdmin.UserID), "branches", adminBranchesWorkflow("branches")))
	before := storedAdminDefinition(t, f, "branches")
	body := `{"entrypoint":true,"config":{"form":"workflows","tasks":[{"key":"a","workflow":"ghost-child"}],
		"completionRule":"all_succeed","unfinishedBehavior":"cancel_unfinished","gatherMode":"results"},
		"successTarget":"done","failureTarget":"failed"}`
	rec := restDo(t, restAs(workflowAdminMux(f.h), restAdmin), http.MethodPut, "/workflows/branches/groups/fan-out", []byte(body))
	require.Equal(t, http.StatusUnprocessableEntity, rec.Code, rec.Body.String())
	v := restJSON[hgValidation](t, rec)
	assert.Equal(t, "GROUP_VALIDATION_FAILED", v.Code)
	assert.False(t, v.Valid)
	assert.Contains(t, hgCodes(v.Errors), "GROUP_UNKNOWN_CHILD_WORKFLOW")
	assert.False(t, storedHasNode(t, f.repo, restAdmin.UserID, "branches", "fan-out"), "SINK: nothing persisted")
	assert.Equal(t, before, storedAdminDefinition(t, f, "branches"), "SINK: the entire definition is unchanged")
}

func TestWorkflowAdminHandler_GroupDeleteLeavingInvalidGroupIs422(t *testing.T) {
	f := newWorkflowAdminFixture(t)
	require.NoError(t, f.repo.Create(context.Background(), workflow.Private(restAdmin.UserID), "chained", adminChainedWorkflow()))
	before := storedAdminDefinition(t, f, "chained")
	rec := restDo(t, restAs(workflowAdminMux(f.h), restAdmin), http.MethodDelete, "/workflows/chained/groups/second", nil)
	require.Equal(t, http.StatusUnprocessableEntity, rec.Code, rec.Body.String())
	v := restJSON[hgValidation](t, rec)
	assert.Equal(t, "GROUP_VALIDATION_FAILED", v.Code)
	assert.Contains(t, hgCodes(v.Errors), "GROUP_MISSING_PORT")
	assert.True(t, storedHasNode(t, f.repo, restAdmin.UserID, "chained", "second"), "SINK: nothing persisted")
	assert.Equal(t, before, storedAdminDefinition(t, f, "chained"), "SINK: the entire definition is unchanged")
}

func TestWorkflowAdminHandler_GroupMissingIs404(t *testing.T) {
	f := newWorkflowAdminFixture(t)
	require.NoError(t, f.repo.Create(context.Background(), workflow.Private(restAdmin.UserID), "branches", adminBranchesWorkflow("branches")))
	rec := restDo(t, restAs(workflowAdminMux(f.h), restAdmin), http.MethodGet, "/workflows/branches/groups/ghost", nil)
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Equal(t, "parallel group not found: ghost", restJSON[adapthttp.ErrorResponse](t, rec).Error)
}

func TestWorkflowAdminHandler_GroupsInvisibleToOtherUser(t *testing.T) {
	f := newWorkflowAdminFixture(t)
	require.NoError(t, f.repo.Create(context.Background(), workflow.Private(restUser.UserID), "user-branches", adminBranchesWorkflow("user-branches")))
	h := restAs(workflowAdminMux(f.h), restOther)
	for _, call := range []struct{ method, target, body string }{
		{http.MethodGet, "/workflows/user-branches/groups", ""},
		{http.MethodPut, "/workflows/user-branches/groups/fan-out", adminFanoutGroup},
		{http.MethodDelete, "/workflows/user-branches/groups/fan-out", ""},
	} {
		var body []byte
		if call.body != "" {
			body = []byte(call.body)
		}
		rec := restDo(t, h, call.method, call.target, body)
		assert.Equal(t, http.StatusNotFound, rec.Code, "%s %s: %s", call.method, call.target, rec.Body.String())
		assert.Equal(t, "NOT_FOUND", restErrCode(t, rec))
	}
	assert.False(t, storedHasNode(t, f.repo, restUser.UserID, "user-branches", "fan-out"), "SINK: the owner's definition is untouched")
	_, err := f.svc.ListGroups(identity.WithIdentity(context.Background(), restOther), "user-branches")
	assert.ErrorIs(t, err, workflow.ErrNotFound, "visibility is enforced by the service")
}
