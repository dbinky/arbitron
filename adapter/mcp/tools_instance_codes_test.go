package mcp_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	adaptmcp "github.com/arbitron/arbitron/adapter/mcp"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/workflow"
)

// REST POST /workflows/{name}/trigger maps errors locally (not through the
// shared classifier); instance_trigger must return the same code for each.
func TestInstanceTrigger_ErrorCodesMirrorREST(t *testing.T) {
	cases := []struct {
		name     string
		err      error
		wantCode string
		wantMsg  string // empty: only the code is pinned
	}{
		{"mutation pending is 503", fmt.Errorf("load: %w", workflow.ErrMutationPending), "UNAVAILABLE",
			"workflow destination is awaiting durable mutation recovery; retry shortly"},
		{"workflow missing is 404", fmt.Errorf("failed to load workflow: %w", workflow.ErrNotFound), "NOT_FOUND", "workflow not found"},
		{"foreign department is 400", fmt.Errorf("stamp: %w", engine.ErrInvalidDepartmentOverride), "BAD_REQUEST", ""},
		{"parallel group is 422", fmt.Errorf("node g: %w", engine.ErrGroupExecutionUnsupported), "UNSUPPORTED_NODE_TYPE", ""},
		{"missing required input is 400", errors.New("missing required input: topic"), "BAD_REQUEST", "missing required input: topic"},
		{"classified sentinel REST does not special-case is 500", fmt.Errorf("x: %w", instance.ErrForbidden), "INTERNAL_ERROR", "internal server error"},
		{"unknown error is sanitized", errors.New("dial https://user:SYNTHETIC-PW@example.invalid/x"), "INTERNAL_ERROR", "internal server error"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			eng := &stubEngine{
				triggerFn: func(string, map[string]any, string) (uuid.UUID, bool, error) { return uuid.Nil, false, tc.err },
			}
			srv := newInstanceServer(&stubInstanceRepo{}, eng)
			msg := requireToolErrorCode(t, callTool(t, srv, "instance_trigger", map[string]any{"workflowName": "wf"}), tc.wantCode)
			if tc.wantMsg != "" {
				assert.Equal(t, tc.wantMsg, msg)
			}
			assert.NotContains(t, msg, "SYNTHETIC-PW")
		})
	}
}

func TestInstanceTrigger_UnsafeNameIsNotFound(t *testing.T) {
	called := false
	eng := &stubEngine{
		triggerFn: func(string, map[string]any, string) (uuid.UUID, bool, error) {
			called = true
			return uuid.New(), true, nil
		},
	}
	srv := newInstanceServer(&stubInstanceRepo{}, eng)
	requireToolErrorCode(t, callTool(t, srv, "instance_trigger", map[string]any{"workflowName": "../escape"}), "NOT_FOUND")
	assert.False(t, called, "an unsafe name never reaches the engine, as in REST")
}

func TestInstanceTrigger_CanonicalResult(t *testing.T) {
	for _, tc := range []struct {
		started bool
		want    string
	}{{true, "running"}, {false, "queued"}} {
		t.Run(tc.want, func(t *testing.T) {
			id := uuid.New()
			var gotPriority string
			eng := &stubEngine{
				triggerFn: func(_ string, _ map[string]any, priority string) (uuid.UUID, bool, error) {
					gotPriority = priority
					return id, tc.started, nil
				},
			}
			srv := newInstanceServer(&stubInstanceRepo{}, eng)
			res := callTool(t, srv, "instance_trigger", map[string]any{"workflowName": "wf"})
			require.False(t, res.IsError, extractText(t, res))
			assert.JSONEq(t, `{"instanceId":"`+id.String()+`","state":"`+tc.want+`"}`, extractText(t, res))
			assert.Equal(t, "normal", gotPriority, "an omitted priority defaults to normal, as REST does")
		})
	}
}

func TestInstanceActions_CanonicalBodies(t *testing.T) {
	newID := uuid.New()
	eng := &stubEngine{rerunFn: func(uuid.UUID) (uuid.UUID, error) { return newID, nil }}
	srv := newInstanceServer(&stubInstanceRepo{}, eng)
	id := uuid.New().String()
	for _, tc := range []struct {
		tool string
		args map[string]any
		want string
	}{
		{"instance_pause", map[string]any{"id": id}, `{"status":"paused"}`},
		{"instance_resume", map[string]any{"id": id}, `{"status":"resumed"}`},
		{"instance_retry", map[string]any{"id": id}, `{"status":"retrying"}`},
		{"instance_cancel", map[string]any{"id": id}, `{"status":"cancel_requested"}`},
		{"instance_rerun", map[string]any{"id": id}, `{"instanceId":"` + newID.String() + `","state":"running"}`},
		{"instance_set_priority", map[string]any{"id": id, "priority": "high"}, `{"status":"priority_updated"}`},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			res := callTool(t, srv, tc.tool, tc.args)
			require.False(t, res.IsError, extractText(t, res))
			assert.JSONEq(t, tc.want, extractText(t, res))
		})
	}
}

// REST single-instance reads answer 404 NOT_FOUND for instance.ErrNotFound and
// 500 INTERNAL_ERROR for anything else, whatever the sentinel.
func TestInstanceReads_ErrorCodesMirrorREST(t *testing.T) {
	reads := []struct {
		tool string
		args func(id uuid.UUID) map[string]any
	}{
		{"instance_get", func(id uuid.UUID) map[string]any { return map[string]any{"id": id.String()} }},
		{"trace_get", func(id uuid.UUID) map[string]any { return map[string]any{"id": id.String()} }},
		{"trace_get_node", func(id uuid.UUID) map[string]any { return map[string]any{"instanceId": id.String(), "nodeId": "step1"} }},
		{"variables_get", func(id uuid.UUID) map[string]any { return map[string]any{"id": id.String()} }},
		{"variables_history", func(id uuid.UUID) map[string]any { return map[string]any{"id": id.String()} }},
		{"trace_interventions", func(id uuid.UUID) map[string]any { return map[string]any{"id": id.String()} }},
	}
	newSrv := func(sentinel error) *adaptmcp.Server {
		fail := func(id uuid.UUID) error { return fmt.Errorf("instance %s: %w", id, sentinel) }
		eng := &stubEngine{
			getFn:   func(_ context.Context, id uuid.UUID) (*instance.Instance, error) { return nil, fail(id) },
			traceFn: func(_ context.Context, id uuid.UUID) ([]instance.NodeExecution, error) { return nil, fail(id) },
			nodeTraceFn: func(_ context.Context, id uuid.UUID, _ string) (*instance.NodeExecution, error) {
				return nil, fail(id)
			},
			variablesFn:     func(_ context.Context, id uuid.UUID) (map[string]any, error) { return nil, fail(id) },
			varHistFn:       func(_ context.Context, id uuid.UUID) ([]instance.VariableSnapshot, error) { return nil, fail(id) },
			interventionsFn: func(_ context.Context, id uuid.UUID) ([]instance.Intervention, error) { return nil, fail(id) },
		}
		srv := adaptmcp.NewServerWithDeps("test", "0.0.0", &adaptmcp.Deps{Engine: eng})
		adaptmcp.RegisterInstanceTools(srv)
		adaptmcp.RegisterTraceTools(srv)
		return srv
	}
	notFound, forbidden := newSrv(instance.ErrNotFound), newSrv(instance.ErrForbidden)
	for _, r := range reads {
		t.Run(r.tool+"/not found is 404", func(t *testing.T) {
			msg := requireToolErrorCode(t, callTool(t, notFound, r.tool, r.args(uuid.New())), "NOT_FOUND")
			assert.Contains(t, msg, "not found")
		})
		t.Run(r.tool+"/any other sentinel is 500", func(t *testing.T) {
			msg := requireToolErrorCode(t, callTool(t, forbidden, r.tool, r.args(uuid.New())), "INTERNAL_ERROR")
			assert.Equal(t, "internal server error", msg)
		})
	}
}

func TestInstanceGet_CanonicalShape(t *testing.T) {
	id := uuid.New()
	node := "t1"
	eng := &stubEngine{
		getFn: func(_ context.Context, _ uuid.UUID) (*instance.Instance, error) {
			return &instance.Instance{ID: id, WorkflowName: "wf", State: instance.StateRunning, Priority: instance.PriorityNormal, CurrentNodeID: &node}, nil
		},
	}
	srv := newInstanceServer(&stubInstanceRepo{}, eng)
	res := callTool(t, srv, "instance_get", map[string]any{"id": id.String()})
	require.False(t, res.IsError, extractText(t, res))
	var got map[string]any
	require.NoError(t, json.Unmarshal([]byte(extractText(t, res)), &got))
	assert.Equal(t, id.String(), got["id"])
	assert.Equal(t, "wf", got["workflowName"])
	assert.Equal(t, "t1", got["currentNodeId"])
	assert.IsType(t, map[string]any{}, got["layout"], "instance_get carries the REST layout view")
	assert.NotContains(t, got, "WorkflowName", "domain PascalCase keys are gone")
}
