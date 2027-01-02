package mcp_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/adapter/apimap"
	adaptmcp "github.com/arbitron/arbitron/adapter/mcp"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/workflow"
)

// pinnedWorkflowSchemas is the argument contract of the 25 re-pointed tools.
// The rewrite in this task must not drop or rename an argument.
var pinnedWorkflowSchemas = map[string]string{
	"workflow_list":               "props=limit,offset required=",
	"workflow_get":                "props=name required=name",
	"workflow_create":             "props=manifest required=manifest",
	"workflow_update":             "props=manifest,name required=manifest,name",
	"workflow_delete":             "props=name required=name",
	"workflow_validate":           "props=name required=name",
	"workflow_list_files":         "props=limit,name,offset,scope required=name",
	"workflow_read_file":          "props=name,path,scope required=name,path",
	"workflow_write_file":         "props=content,name,path,scope required=content,name,path",
	"workflow_delete_file":        "props=name,path,scope required=name,path",
	"workflow_publish":            "props=department,name,publishedName,visibility required=name,publishedName",
	"workflow_set_visibility":     "props=department,name,visibility required=name,visibility",
	"workflow_copy":               "props=name,newName required=name,newName",
	"workflow_rename":             "props=name,newName required=name,newName",
	"workflow_unpublish":          "props=name required=name",
	"workflow_duplicate":          "props=name,newName required=name,newName",
	"workflow_archive":            "props=name required=name",
	"workflow_unarchive":          "props=name required=name",
	"workflow_transfer_ownership": "props=name,newOwner required=name,newOwner",
	"workflow_audit":              "props=limit,name,offset required=name",
	"workflow_group_upsert":       "props=group,name required=group,name",
	"workflow_group_get":          "props=limit,name,nodeId,offset required=name",
	"workflow_group_delete":       "props=name,nodeId required=name,nodeId",
	"workflow_layout_retry":       "props=expectedRevision,name required=expectedRevision,name",
	"instance_layout_retry":       "props=expectedRevision,id required=expectedRevision,id",
}

func TestWorkflowToolSchemas_Pinned(t *testing.T) {
	srv := adaptmcp.NewServerWithDeps("test", "0.0.0", &adaptmcp.Deps{})
	adaptmcp.RegisterAllTools(srv)
	got := map[string]string{}
	for _, tool := range srv.ListTools() {
		if _, ok := pinnedWorkflowSchemas[tool.Name]; !ok {
			continue
		}
		props := make([]string, 0, len(tool.InputSchema.Properties))
		for k := range tool.InputSchema.Properties {
			props = append(props, k)
		}
		sort.Strings(props)
		required := append([]string(nil), tool.InputSchema.Required...)
		sort.Strings(required)
		got[tool.Name] = "props=" + strings.Join(props, ",") + " required=" + strings.Join(required, ",")
	}
	assert.Equal(t, pinnedWorkflowSchemas, got)
}

const pendingText = "workflow destination is awaiting durable mutation recovery; retry shortly"

func TestWorkflowTools_InputErrorsAreCoded(t *testing.T) {
	srv := newWorkflowServer(&stubWorkflowRepo{}, &stubFileReader{})
	cases := []struct {
		tool          string
		args          map[string]any
		code, message string
	}{
		{"workflow_get", map[string]any{}, "BAD_REQUEST", "name is required"},
		{"workflow_get", map[string]any{"name": "../x"}, "NOT_FOUND", "invalid workflow name: ../x"},
		{"workflow_create", map[string]any{}, "BAD_REQUEST", "manifest is required"},
		{"workflow_create", map[string]any{"manifest": `{"name":".."}`}, "BAD_REQUEST", "invalid workflow name: .."},
		{"workflow_update", map[string]any{"name": "wf"}, "BAD_REQUEST", "manifest is required"},
		{"workflow_read_file", map[string]any{"name": "wf"}, "BAD_REQUEST", "path is required"},
		{"workflow_write_file", map[string]any{"name": "wf", "path": "a.txt"}, "BAD_REQUEST", "content is required"},
		{"workflow_publish", map[string]any{"name": "wf"}, "BAD_REQUEST", "publishedName is required"},
		{"workflow_publish", map[string]any{"name": "wf", "publishedName": "."}, "BAD_REQUEST", "invalid published name: ."},
		{"workflow_copy", map[string]any{"name": "wf", "newName": "a/b"}, "BAD_REQUEST", "invalid new name: a/b"},
		{"workflow_transfer_ownership", map[string]any{"name": "wf", "newOwner": "nope"}, "BAD_REQUEST", "invalid newOwner: nope is not a valid user id"},
		{"workflow_group_upsert", map[string]any{"name": "wf"}, "BAD_REQUEST", "group is required"},
		{"workflow_group_delete", map[string]any{"name": "wf"}, "BAD_REQUEST", "nodeId is required"},
	}
	for _, tc := range cases {
		t.Run(tc.tool+"/"+tc.message, func(t *testing.T) {
			assert.Equal(t, tc.message, requireToolErrorCode(t, callToolAdmin(t, srv, tc.tool, tc.args), tc.code))
		})
	}
}

func TestWorkflowTools_UnexpectedErrorsAreSanitized(t *testing.T) {
	boom := errors.New("open /var/secret/arbitron.db: api_key=sk-test-SYNTHETIC-0001")
	seeded := repoWithWorkflows("wf") // workflow_read_file serves only real workflows
	repo := &stubWorkflowRepo{
		existsFn: seeded.existsFn,
		loadFn:   seeded.loadFn,
		listFn: func(ctx context.Context) ([]workflow.WorkflowSummary, error) {
			require.Equal(t, mcpTestUserID, identity.MustFromContext(ctx).UserID)
			return nil, boom
		},
		updateFn: func(_ context.Context, name string, wf *workflow.Workflow) error {
			require.Equal(t, "wf", name)
			require.Equal(t, name, wf.Name)
			return boom
		},
		writeFileFn: func(_ context.Context, name, path string, content []byte) error {
			require.Equal(t, "wf", name)
			require.Equal(t, "a.txt", path)
			require.Equal(t, "x", string(content))
			return boom
		},
	}
	fr := &stubFileReader{readFileFn: func(name, path string) ([]byte, error) {
		require.Equal(t, "wf", name)
		require.Equal(t, "a.txt", path)
		return nil, boom
	}}
	srv := newWorkflowServer(repo, fr)
	for tool, args := range map[string]map[string]any{
		"workflow_list":       {},
		"workflow_update":     {"name": "wf", "manifest": `{"name":"wf"}`},
		"workflow_write_file": {"name": "wf", "path": "a.txt", "content": "x"},
		"workflow_read_file":  {"name": "wf", "path": "a.txt"},
	} {
		res := callTool(t, srv, tool, args)
		assert.Equal(t, "internal server error", requireToolErrorCode(t, res, "INTERNAL_ERROR"), tool)
		assert.NotContains(t, extractText(t, res), "SYNTHETIC", tool)
		assert.NotContains(t, extractText(t, res), "/var/secret", tool)
	}
}

func TestWorkflowTools_MutationPendingIsUnavailable(t *testing.T) {
	pending := fmt.Errorf("/private/registry/row-7: %w", workflow.ErrMutationPending)
	repo := &stubWorkflowRepo{
		loadFn: func(_ context.Context, name string) (*workflow.Workflow, error) {
			require.Equal(t, "wf", name)
			return nil, pending
		},
		updateFn: func(_ context.Context, name string, wf *workflow.Workflow) error {
			require.Equal(t, "wf", name)
			require.Equal(t, name, wf.Name)
			return pending
		},
		writeFileFn: func(_ context.Context, name, path string, content []byte) error {
			require.Equal(t, "wf", name)
			require.Equal(t, "a.txt", path)
			require.Equal(t, "x", string(content))
			return pending
		},
		deleteFileFn: func(_ context.Context, name, path string) error {
			require.Equal(t, "wf", name)
			require.Equal(t, "a.txt", path)
			return pending
		},
	}
	fr := &stubFileReader{readFileFn: func(name, path string) ([]byte, error) {
		require.Equal(t, "wf", name)
		require.Equal(t, "a.txt", path)
		return nil, pending
	}}
	srv := newWorkflowServer(repo, fr)
	for tool, args := range map[string]map[string]any{
		"workflow_get":         {"name": "wf"},
		"workflow_validate":    {"name": "wf"},
		"workflow_update":      {"name": "wf", "manifest": `{"name":"wf"}`},
		"workflow_write_file":  {"name": "wf", "path": "a.txt", "content": "x"},
		"workflow_delete_file": {"name": "wf", "path": "a.txt"},
		"workflow_read_file":   {"name": "wf", "path": "a.txt"},
	} {
		res := callTool(t, srv, tool, args)
		assert.Equal(t, pendingText, requireToolErrorCode(t, res, "UNAVAILABLE"), tool)
		assert.NotContains(t, extractText(t, res), "/private/", tool)
	}
}

func TestWorkflowTools_ReturnCanonicalResults(t *testing.T) {
	t.Run("create returns the saved definition", func(t *testing.T) {
		called := false
		repo := &stubWorkflowRepo{createFn: func(_ context.Context, name string, wf *workflow.Workflow) error {
			called = true
			require.Equal(t, "new-wf", name)
			require.Equal(t, name, wf.Name)
			require.Equal(t, "test", wf.Description)
			return nil
		}}
		res := callTool(t, newWorkflowServer(repo, &stubFileReader{}), "workflow_create",
			map[string]any{"manifest": `{"name":"new-wf","description":"test"}`})
		require.False(t, res.IsError, extractText(t, res))
		var def map[string]any
		require.NoError(t, json.Unmarshal([]byte(extractText(t, res)), &def))
		assert.Equal(t, "new-wf", def["name"])
		assert.Equal(t, "test", def["description"])
		assert.NotContains(t, def, "status", "POST /workflows returns the definition, not a status")
		require.True(t, called, "must persist before reporting success")
	})
	t.Run("update returns the saved definition", func(t *testing.T) {
		called := false
		repo := &stubWorkflowRepo{updateFn: func(_ context.Context, name string, wf *workflow.Workflow) error {
			called = true
			require.Equal(t, "my-wf", name)
			require.Equal(t, name, wf.Name)
			require.Equal(t, "v2", wf.Description)
			return nil
		}}
		res := callTool(t, newWorkflowServer(repo, &stubFileReader{}), "workflow_update",
			map[string]any{"name": "my-wf", "manifest": `{"name":"ignored","description":"v2"}`})
		require.False(t, res.IsError, extractText(t, res))
		var def map[string]any
		require.NoError(t, json.Unmarshal([]byte(extractText(t, res)), &def))
		assert.Equal(t, "my-wf", def["name"])
		assert.Equal(t, "v2", def["description"])
		require.True(t, called, "must persist the authoritative path name")
	})
	t.Run("delete returns the status result", func(t *testing.T) {
		called := false
		repo := &stubWorkflowRepo{
			existsFn: func(scope workflow.Scope, name string) bool {
				return scope.Kind == workflow.ScopePrivate && name == "to-delete"
			},
			deleteFn: func(_ context.Context, name string) error {
				called = true
				require.Equal(t, "to-delete", name)
				return nil
			},
		}
		res := callToolAdmin(t, newWorkflowServer(repo, &stubFileReader{}), "workflow_delete", map[string]any{"name": "to-delete"})
		require.False(t, res.IsError, extractText(t, res))
		assert.JSONEq(t, `{"status":"deleted","name":"to-delete"}`, extractText(t, res))
		require.True(t, called)
	})
	t.Run("read returns file content", func(t *testing.T) {
		called := false
		fr := &stubFileReader{readFileFn: func(name, path string) ([]byte, error) {
			called = true
			require.Equal(t, "wf1", name)
			require.Equal(t, "readme.txt", path)
			return []byte("hello world"), nil
		}}
		res := callTool(t, newWorkflowServer(repoWithWorkflows("wf1"), fr), "workflow_read_file", map[string]any{"name": "wf1", "path": "readme.txt"})
		require.False(t, res.IsError, extractText(t, res))
		assert.JSONEq(t, `{"workflow":"wf1","path":"readme.txt","content":"hello world"}`, extractText(t, res))
		require.True(t, called)
		require.Equal(t, mcpTestUserID, fr.capturedOwner)
	})
	t.Run("write returns the REST status", func(t *testing.T) {
		called := false
		repo := &stubWorkflowRepo{writeFileFn: func(_ context.Context, name, path string, content []byte) error {
			called = true
			require.Equal(t, "wf1", name)
			require.Equal(t, "a.txt", path)
			require.Equal(t, "x", string(content))
			return nil
		}}
		res := callTool(t, newWorkflowServer(repo, &stubFileReader{}), "workflow_write_file",
			map[string]any{"name": "wf1", "path": "a.txt", "content": "x"})
		require.False(t, res.IsError, extractText(t, res))
		assert.JSONEq(t, `{"status":"written"}`, extractText(t, res))
		require.True(t, called)
	})
	t.Run("delete file returns the REST status", func(t *testing.T) {
		called := false
		repo := &stubWorkflowRepo{deleteFileFn: func(_ context.Context, name, path string) error {
			called = true
			require.Equal(t, "wf1", name)
			require.Equal(t, "a.txt", path)
			return nil
		}}
		res := callTool(t, newWorkflowServer(repo, &stubFileReader{}), "workflow_delete_file", map[string]any{"name": "wf1", "path": "a.txt"})
		require.False(t, res.IsError, extractText(t, res))
		assert.JSONEq(t, `{"status":"deleted","name":"wf1","path":"a.txt"}`, extractText(t, res))
		require.True(t, called)
	})
}

func TestWorkflowListTools_InvalidWindowIsCoded(t *testing.T) {
	srv := newWorkflowServer(&stubWorkflowRepo{}, &stubFileReader{})
	want := apimap.Classify(apimap.ErrInvalidWindow).Code
	requireToolErrorCode(t, callTool(t, srv, "workflow_list", map[string]any{"limit": -1}), want)
	requireToolErrorCode(t, callTool(t, srv, "workflow_list_files", map[string]any{"name": "wf", "limit": -1}), want)
	// Invalid library windows use the same parser; valid windows are exercised
	// with both nonempty scopes in TestParityFixtures (cmd/arbitron).
	requireToolErrorCode(t, callTool(t, srv, "workflow_list_files", map[string]any{"name": "@lib", "limit": -1}), want)
	requireToolErrorCode(t, callToolAdmin(t, srv, "workflow_audit", map[string]any{"name": "wf", "limit": 0}), want)
	requireToolErrorCode(t, callTool(t, srv, "workflow_group_get", map[string]any{"name": "wf", "offset": -1}), want)
	assert.Equal(t, "limit and offset apply only when nodeId is omitted",
		requireToolErrorCode(t, callTool(t, srv, "workflow_group_get", map[string]any{"name": "wf", "nodeId": "g", "offset": 1}), "BAD_REQUEST"))
}

func TestWorkflowAudit_CanonicalEventsAndServiceGate(t *testing.T) {
	f := newLifecycleServer(t)
	f.seedRegisteredPrivate(t, mcpTestUserID, "alpha")
	require.False(t, callToolAdmin(t, f.srv, "workflow_archive", map[string]any{"name": "alpha"}).IsError)

	res := callToolAdmin(t, f.srv, "workflow_audit", map[string]any{"name": "alpha"})
	require.False(t, res.IsError, extractText(t, res))
	var events []apidto.AuditEvent
	require.NoError(t, json.Unmarshal([]byte(extractText(t, res)), &events))
	require.Len(t, events, 1)
	assert.NotContains(t, extractText(t, res), `"OccurredAt"`, "audit events use the canonical camelCase DTO")

	denied := callTool(t, f.srv, "workflow_audit", map[string]any{"name": "alpha"})
	assert.Equal(t, "not authorized: workflow audit trail is admin-only", requireToolErrorCode(t, denied, "FORBIDDEN"))
}
