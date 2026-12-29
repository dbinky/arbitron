package mcp_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	gomcp "github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	adaptmcp "github.com/arbitron/arbitron/adapter/mcp"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/workflow"
)

// --- Instance Mocks ---

type stubInstanceRepo struct {
	getFn  func(ctx context.Context, id uuid.UUID) (*instance.Instance, error)
	listFn func(ctx context.Context, filters instance.ListFilters) ([]instance.InstanceSummary, error)
}

func (s *stubInstanceRepo) Get(ctx context.Context, id uuid.UUID) (*instance.Instance, error) {
	if s.getFn != nil {
		return s.getFn(ctx, id)
	}
	return nil, nil
}

func (s *stubInstanceRepo) List(ctx context.Context, filters instance.ListFilters) ([]instance.InstanceSummary, error) {
	if s.listFn != nil {
		return s.listFn(ctx, filters)
	}
	return nil, nil
}

// Implement remaining interface methods as no-ops.
func (s *stubInstanceRepo) Create(_ context.Context, _ *instance.Instance) error { return nil }
func (s *stubInstanceRepo) UpdateState(_ context.Context, _ uuid.UUID, _ instance.State) error {
	return nil
}
func (s *stubInstanceRepo) UpdateVariables(_ context.Context, _ uuid.UUID, _ map[string]any) error {
	return nil
}
func (s *stubInstanceRepo) UpdateCurrentNode(_ context.Context, _ uuid.UUID, _ string) error {
	return nil
}
func (s *stubInstanceRepo) SetFailed(_ context.Context, _ uuid.UUID, _ string) error { return nil }
func (s *stubInstanceRepo) SetCompleted(_ context.Context, _ uuid.UUID) error        { return nil }
func (s *stubInstanceRepo) ListRunning(_ context.Context) ([]instance.Instance, error) {
	return nil, nil
}
func (s *stubInstanceRepo) UpdatePriority(_ context.Context, _ uuid.UUID, _ instance.Priority) error {
	return nil
}

func (s *stubInstanceRepo) SetWaiting(_ context.Context, _ uuid.UUID, _ *time.Time) error {
	return nil
}

func (s *stubInstanceRepo) SetWebhookFields(_ context.Context, _ uuid.UUID, _ *string, _ *string) error {
	return nil
}

func (s *stubInstanceRepo) SetWebhookReceived(_ context.Context, _ uuid.UUID, _ time.Time) error {
	return nil
}

func (s *stubInstanceRepo) Stats(_ context.Context, _ string, _ time.Time, _ time.Time) (*instance.WorkflowStats, error) {
	return nil, nil
}

type stubEngine struct {
	triggerFn          func(wfName string, vars map[string]any, priority string) (uuid.UUID, bool, error)
	capturedTriggerCtx context.Context
	capturedDepartment string
	listFn             func(ctx context.Context, filters instance.ListFilters) ([]instance.InstanceSummary, error)
	capturedListCtx    context.Context
	listEnrichedFn     func(ctx context.Context, filters instance.ListFilters) ([]instance.EnrichedInstanceSummary, error)
	getFn              func(ctx context.Context, id uuid.UUID) (*instance.Instance, error)
	traceFn            func(ctx context.Context, id uuid.UUID) ([]instance.NodeExecution, error)
	nodeTraceFn        func(ctx context.Context, id uuid.UUID, nodeID string) (*instance.NodeExecution, error)
	variablesFn        func(ctx context.Context, id uuid.UUID) (map[string]any, error)
	varHistFn          func(ctx context.Context, id uuid.UUID) ([]instance.VariableSnapshot, error)
	interventionsFn    func(ctx context.Context, id uuid.UUID) ([]instance.Intervention, error)
	pauseFn            func(id uuid.UUID) error
	pauseHoldFn        func(id uuid.UUID, key string) error
	resumeFn           func(id uuid.UUID) error
	resumeHoldFn       func(id uuid.UUID, key string) error
	cancelFn           func(id uuid.UUID) error
	retryFn            func(id uuid.UUID, vars map[string]any) error
	rerunFn            func(id uuid.UUID) (uuid.UUID, error)
	setPriorityFn      func(id uuid.UUID, priority string) error
}

func (s *stubEngine) TriggerWithDepartment(ctx context.Context, wfName string, vars map[string]any, priority string, department string) (uuid.UUID, bool, error) {
	s.capturedTriggerCtx = ctx
	s.capturedDepartment = department
	if s.triggerFn != nil {
		return s.triggerFn(wfName, vars, priority)
	}
	return uuid.New(), false, nil
}

func (s *stubEngine) ListInstances(ctx context.Context, filters instance.ListFilters) ([]instance.InstanceSummary, error) {
	s.capturedListCtx = ctx
	if s.listFn != nil {
		return s.listFn(ctx, filters)
	}
	return nil, nil
}

func (s *stubEngine) ListEnriched(ctx context.Context, filters instance.ListFilters) ([]instance.EnrichedInstanceSummary, error) {
	if s.listEnrichedFn != nil {
		return s.listEnrichedFn(ctx, filters)
	}
	summaries, err := s.ListInstances(ctx, filters)
	if err != nil {
		return nil, err
	}
	out := make([]instance.EnrichedInstanceSummary, len(summaries))
	for i, sm := range summaries {
		out[i] = instance.EnrichedInstanceSummary{InstanceSummary: sm}
	}
	return out, nil
}

func (s *stubEngine) GetInstance(ctx context.Context, id uuid.UUID) (*instance.Instance, error) {
	if s.getFn != nil {
		return s.getFn(ctx, id)
	}
	return nil, instance.ErrNotFound
}

func (s *stubEngine) GetTrace(ctx context.Context, id uuid.UUID) ([]instance.NodeExecution, error) {
	if s.traceFn != nil {
		return s.traceFn(ctx, id)
	}
	return nil, nil
}

func (s *stubEngine) GetNodeTrace(ctx context.Context, id uuid.UUID, nodeID string) (*instance.NodeExecution, error) {
	if s.nodeTraceFn != nil {
		return s.nodeTraceFn(ctx, id, nodeID)
	}
	return nil, instance.ErrNotFound
}

func (s *stubEngine) GetVariables(ctx context.Context, id uuid.UUID) (map[string]any, error) {
	if s.variablesFn != nil {
		return s.variablesFn(ctx, id)
	}
	return nil, instance.ErrNotFound
}

func (s *stubEngine) GetVariableHistory(ctx context.Context, id uuid.UUID) ([]instance.VariableSnapshot, error) {
	if s.varHistFn != nil {
		return s.varHistFn(ctx, id)
	}
	return nil, nil
}

func (s *stubEngine) GetInterventions(ctx context.Context, id uuid.UUID) ([]instance.Intervention, error) {
	if s.interventionsFn != nil {
		return s.interventionsFn(ctx, id)
	}
	return nil, nil
}

func (s *stubEngine) Pause(_ context.Context, id uuid.UUID) error {
	if s.pauseFn != nil {
		return s.pauseFn(id)
	}
	return nil
}

func (s *stubEngine) PauseHold(_ context.Context, id uuid.UUID, key string) error {
	if s.pauseHoldFn != nil {
		return s.pauseHoldFn(id, key)
	}
	return nil
}

func (s *stubEngine) Resume(_ context.Context, id uuid.UUID) error {
	if s.resumeFn != nil {
		return s.resumeFn(id)
	}
	return nil
}

func (s *stubEngine) ResumeHold(_ context.Context, id uuid.UUID, key string) error {
	if s.resumeHoldFn != nil {
		return s.resumeHoldFn(id, key)
	}
	return nil
}

func (s *stubEngine) Cancel(_ context.Context, id uuid.UUID) error {
	if s.cancelFn != nil {
		return s.cancelFn(id)
	}
	return nil
}

func (s *stubEngine) Retry(_ context.Context, id uuid.UUID, vars map[string]any) error {
	if s.retryFn != nil {
		return s.retryFn(id, vars)
	}
	return nil
}

func (s *stubEngine) Rerun(_ context.Context, id uuid.UUID) (uuid.UUID, error) {
	if s.rerunFn != nil {
		return s.rerunFn(id)
	}
	return uuid.New(), nil
}

func (s *stubEngine) SetPriority(_ context.Context, id uuid.UUID, priority string) error {
	if s.setPriorityFn != nil {
		return s.setPriorityFn(id, priority)
	}
	return nil
}

// --- Helpers ---

func newInstanceServer(instRepo *stubInstanceRepo, eng *stubEngine) *adaptmcp.Server {
	if eng.getFn == nil && instRepo != nil {
		eng.getFn = func(ctx context.Context, id uuid.UUID) (*instance.Instance, error) {
			return instRepo.Get(ctx, id)
		}
	}
	deps := &adaptmcp.Deps{
		Instances: instRepo,
		Engine:    eng,
	}
	srv := adaptmcp.NewServerWithDeps("test", "0.0.0", deps)
	adaptmcp.RegisterInstanceTools(srv)
	return srv
}

// --- Tests ---

func TestInstanceList_UnavailableWithoutInstanceListQuery(t *testing.T) {
	// instance_list reads through the shared REST list query; without it the
	// tool reports UNAVAILABLE instead of falling back to a different list.
	srv := newInstanceServer(&stubInstanceRepo{}, &stubEngine{})
	msg := requireToolErrorCode(t, callTool(t, srv, "instance_list", map[string]any{}), "UNAVAILABLE")
	assert.Equal(t, "instance list not available", msg)
}

func TestInstanceGet(t *testing.T) {
	t.Run("happy path returns instance", func(t *testing.T) {
		expectedID := uuid.New()
		repo := &stubInstanceRepo{
			getFn: func(_ context.Context, id uuid.UUID) (*instance.Instance, error) {
				return &instance.Instance{ID: id, WorkflowName: "wf1"}, nil
			},
		}
		srv := newInstanceServer(repo, &stubEngine{})
		result := callTool(t, srv, "instance_get", map[string]any{"id": expectedID.String()})

		assert.False(t, result.IsError)
		text := extractText(t, result)
		assert.Contains(t, text, "wf1")
	})

	t.Run("invalid UUID returns error", func(t *testing.T) {
		srv := newInstanceServer(&stubInstanceRepo{}, &stubEngine{})
		result := callTool(t, srv, "instance_get", map[string]any{"id": "not-uuid"})

		assert.True(t, result.IsError)
		text := extractText(t, result)
		assert.Contains(t, text, "invalid id")
	})

	t.Run("missing id returns error", func(t *testing.T) {
		srv := newInstanceServer(&stubInstanceRepo{}, &stubEngine{})
		result := callTool(t, srv, "instance_get", map[string]any{})

		assert.True(t, result.IsError)
		text := extractText(t, result)
		assert.Contains(t, text, "id is required")
	})

	t.Run("domain error returned as tool error", func(t *testing.T) {
		repo := &stubInstanceRepo{
			getFn: func(_ context.Context, id uuid.UUID) (*instance.Instance, error) {
				return nil, fmt.Errorf("load %s: %w", id, instance.ErrNotFound)
			},
		}
		srv := newInstanceServer(repo, &stubEngine{})
		result := callTool(t, srv, "instance_get", map[string]any{"id": uuid.New().String()})

		msg := requireToolErrorCode(t, result, "NOT_FOUND")
		assert.Contains(t, msg, "not found")
	})

	t.Run("nil instance without error returns not found", func(t *testing.T) {
		// stubInstanceRepo.Get returns (nil, nil) by default — handler must guard against
		// nil inst before marshaling, otherwise it returns confusing JSON null.
		srv := newInstanceServer(&stubInstanceRepo{}, &stubEngine{})
		result := callTool(t, srv, "instance_get", map[string]any{"id": uuid.New().String()})

		msg := requireToolErrorCode(t, result, "NOT_FOUND")
		assert.Contains(t, msg, "not found")
	})
}

func TestInstanceTrigger(t *testing.T) {
	t.Run("happy path triggers workflow", func(t *testing.T) {
		expectedID := uuid.New()
		eng := &stubEngine{
			triggerFn: func(wfName string, _ map[string]any, _ string) (uuid.UUID, bool, error) {
				assert.Equal(t, "my-wf", wfName)
				return expectedID, false, nil
			},
		}
		srv := newInstanceServer(&stubInstanceRepo{}, eng)
		result := callTool(t, srv, "instance_trigger", map[string]any{"workflowName": "my-wf"})

		assert.False(t, result.IsError)
		text := extractText(t, result)
		assert.Contains(t, text, expectedID.String())
	})

	t.Run("parses variables and priority", func(t *testing.T) {
		var capturedVars map[string]any
		var capturedPriority string
		eng := &stubEngine{
			triggerFn: func(_ string, vars map[string]any, priority string) (uuid.UUID, bool, error) {
				capturedVars = vars
				capturedPriority = priority
				return uuid.New(), true, nil
			},
		}
		srv := newInstanceServer(&stubInstanceRepo{}, eng)
		result := callTool(t, srv, "instance_trigger", map[string]any{
			"workflowName": "wf",
			"variables":    `{"key":"value"}`,
			"priority":     "high",
		})

		assert.False(t, result.IsError)
		assert.Equal(t, "value", capturedVars["key"])
		assert.Equal(t, "high", capturedPriority)
	})

	t.Run("missing workflowName returns error", func(t *testing.T) {
		srv := newInstanceServer(&stubInstanceRepo{}, &stubEngine{})
		result := callTool(t, srv, "instance_trigger", map[string]any{})

		assert.True(t, result.IsError)
		text := extractText(t, result)
		assert.Contains(t, text, "workflowName is required")
	})

	t.Run("invalid variables JSON returns error", func(t *testing.T) {
		srv := newInstanceServer(&stubInstanceRepo{}, &stubEngine{})
		result := callTool(t, srv, "instance_trigger", map[string]any{
			"workflowName": "wf",
			"variables":    "not-json",
		})

		assert.True(t, result.IsError)
		text := extractText(t, result)
		assert.Contains(t, text, "invalid variables JSON")
	})

	t.Run("engine error returned as tool error", func(t *testing.T) {
		eng := &stubEngine{
			triggerFn: func(_ string, _ map[string]any, _ string) (uuid.UUID, bool, error) {
				return uuid.Nil, false, fmt.Errorf("failed to load workflow: %w", workflow.ErrNotFound)
			},
		}
		srv := newInstanceServer(&stubInstanceRepo{}, eng)
		result := callTool(t, srv, "instance_trigger", map[string]any{"workflowName": "missing"})

		msg := requireToolErrorCode(t, result, "NOT_FOUND")
		assert.Contains(t, msg, "workflow not found")
	})

	t.Run("whitespace-only priority is the default, as on REST and in the engine", func(t *testing.T) {
		// Engine.TriggerWithDepartment treats a whitespace-only priority as absent
		// and REST POST /workflows/{name}/trigger forwards it untouched, so MCP
		// must not answer 400 for an input the other transports accept.
		var capturedPriority string
		eng := &stubEngine{
			triggerFn: func(_ string, _ map[string]any, priority string) (uuid.UUID, bool, error) {
				capturedPriority = priority
				return uuid.New(), true, nil
			},
		}
		srv := newInstanceServer(&stubInstanceRepo{}, eng)
		result := callTool(t, srv, "instance_trigger", map[string]any{
			"workflowName": "wf",
			"priority":     "  ",
		})

		assert.False(t, result.IsError, "whitespace-only priority must behave like an omitted one")
		assert.Equal(t, "normal", capturedPriority)
	})

	t.Run("invalid priority value returns error", func(t *testing.T) {
		// Edge case: priority string not in {high, normal, low} must be rejected
		// before reaching the engine; otherwise the invalid value is persisted to DB.
		srv := newInstanceServer(&stubInstanceRepo{}, &stubEngine{})
		result := callTool(t, srv, "instance_trigger", map[string]any{
			"workflowName": "wf",
			"priority":     "urgent",
		})

		assert.True(t, result.IsError)
		text := extractText(t, result)
		assert.Contains(t, text, "invalid priority")
	})

	t.Run("caller identity context is forwarded to engine", func(t *testing.T) {
		// Verifies the MCP tool passes its call context (which carries the auth
		// identity injected by callTool) through to the engine, so triggerOwner
		// resolves the authenticated user rather than falling back to the default user.
		eng := &stubEngine{}
		srv := newInstanceServer(&stubInstanceRepo{}, eng)

		result := callTool(t, srv, "instance_trigger", map[string]any{"workflowName": "wf"})
		assert.False(t, result.IsError, extractText(t, result))

		require.NotNil(t, eng.capturedTriggerCtx, "engine Trigger must receive the MCP call context")
		id, ok := identity.FromContext(eng.capturedTriggerCtx)
		require.True(t, ok, "engine context must carry the caller identity")
		assert.Equal(t, mcpTestUserID, id.UserID, "forwarded identity must be the authenticated caller")
	})
}

func TestInstancePause(t *testing.T) {
	t.Run("happy path pauses instance", func(t *testing.T) {
		expectedID := uuid.New()
		var capturedID uuid.UUID
		eng := &stubEngine{
			pauseFn: func(id uuid.UUID) error {
				capturedID = id
				return nil
			},
		}
		srv := newInstanceServer(&stubInstanceRepo{}, eng)
		result := callTool(t, srv, "instance_pause", map[string]any{"id": expectedID.String()})

		assert.False(t, result.IsError)
		assert.Equal(t, expectedID, capturedID)
	})

	t.Run("engine error returned as tool error", func(t *testing.T) {
		eng := &stubEngine{
			pauseFn: func(_ uuid.UUID) error {
				return fmt.Errorf("pause: %w", instance.ErrNotRunning)
			},
		}
		srv := newInstanceServer(&stubInstanceRepo{}, eng)
		result := callTool(t, srv, "instance_pause", map[string]any{"id": uuid.New().String()})

		msg := requireToolErrorCode(t, result, "CONFLICT")
		assert.Contains(t, msg, "not running")
	})

	t.Run("invalid id returns error", func(t *testing.T) {
		srv := newInstanceServer(&stubInstanceRepo{}, &stubEngine{})
		result := callTool(t, srv, "instance_pause", map[string]any{"id": "not-uuid"})

		assert.True(t, result.IsError)
		text := extractText(t, result)
		assert.Contains(t, text, "invalid id")
	})

	t.Run("missing id returns error", func(t *testing.T) {
		srv := newInstanceServer(&stubInstanceRepo{}, &stubEngine{})
		result := callTool(t, srv, "instance_pause", map[string]any{})

		assert.True(t, result.IsError)
		text := extractText(t, result)
		assert.Contains(t, text, "id is required")
	})

	t.Run("non-owner gets the not-found tool error (gate enforced in the service)", func(t *testing.T) {
		// The engine's authorizeIntervention returns ErrNotFound for a non-owner;
		// the MCP tool surfaces it identically to a missing instance (existence not leaked).
		eng := &stubEngine{
			pauseFn: func(id uuid.UUID) error {
				return fmt.Errorf("instance %s: %w", id, instance.ErrNotFound)
			},
		}
		srv := newInstanceServer(&stubInstanceRepo{}, eng)
		result := callTool(t, srv, "instance_pause", map[string]any{"id": uuid.New().String()})

		assert.True(t, result.IsError)
		assert.Contains(t, extractText(t, result), "not found")
	})
}

func TestInstanceResume(t *testing.T) {
	t.Run("happy path resumes instance", func(t *testing.T) {
		eng := &stubEngine{
			resumeFn: func(_ uuid.UUID) error { return nil },
		}
		srv := newInstanceServer(&stubInstanceRepo{}, eng)
		result := callTool(t, srv, "instance_resume", map[string]any{"id": uuid.New().String()})

		assert.False(t, result.IsError)
		text := extractText(t, result)
		assert.Contains(t, text, "resumed")
	})

	t.Run("engine error returned as tool error", func(t *testing.T) {
		eng := &stubEngine{
			resumeFn: func(_ uuid.UUID) error {
				return fmt.Errorf("resume: %w", instance.ErrNotPaused)
			},
		}
		srv := newInstanceServer(&stubInstanceRepo{}, eng)
		result := callTool(t, srv, "instance_resume", map[string]any{"id": uuid.New().String()})

		msg := requireToolErrorCode(t, result, "CONFLICT")
		assert.Contains(t, msg, "not paused")
	})

	t.Run("invalid id returns error", func(t *testing.T) {
		srv := newInstanceServer(&stubInstanceRepo{}, &stubEngine{})
		result := callTool(t, srv, "instance_resume", map[string]any{"id": "not-uuid"})

		assert.True(t, result.IsError)
		text := extractText(t, result)
		assert.Contains(t, text, "invalid id")
	})

	t.Run("missing id returns error", func(t *testing.T) {
		srv := newInstanceServer(&stubInstanceRepo{}, &stubEngine{})
		result := callTool(t, srv, "instance_resume", map[string]any{})

		assert.True(t, result.IsError)
		text := extractText(t, result)
		assert.Contains(t, text, "id is required")
	})

	t.Run("non-owner gets the not-found tool error (gate enforced in the service)", func(t *testing.T) {
		// The engine's authorizeIntervention returns ErrNotFound for a non-owner;
		// the MCP tool surfaces it identically to a missing instance (existence not leaked).
		eng := &stubEngine{
			resumeFn: func(id uuid.UUID) error {
				return fmt.Errorf("instance %s: %w", id, instance.ErrNotFound)
			},
		}
		srv := newInstanceServer(&stubInstanceRepo{}, eng)
		result := callTool(t, srv, "instance_resume", map[string]any{"id": uuid.New().String()})

		assert.True(t, result.IsError)
		assert.Contains(t, extractText(t, result), "not found")
	})
}

func TestInstancePauseResume_HoldArg(t *testing.T) {
	t.Run("pause with hold calls PauseHold", func(t *testing.T) {
		id := uuid.New()
		var got []string
		eng := &stubEngine{
			pauseFn: func(uuid.UUID) error { got = append(got, "Pause"); return nil },
			pauseHoldFn: func(gotID uuid.UUID, key string) error {
				assert.Equal(t, id, gotID)
				got = append(got, "PauseHold:"+key)
				return nil
			},
		}
		srv := newInstanceServer(&stubInstanceRepo{}, eng)
		res := callTool(t, srv, "instance_pause", map[string]any{"id": id.String(), "hold": "h1"})
		require.False(t, res.IsError, extractText(t, res))
		assert.Equal(t, []string{"PauseHold:h1"}, got)
	})
	t.Run("resume with hold calls ResumeHold", func(t *testing.T) {
		id := uuid.New()
		var got []string
		eng := &stubEngine{
			resumeFn: func(uuid.UUID) error { got = append(got, "Resume"); return nil },
			resumeHoldFn: func(gotID uuid.UUID, key string) error {
				assert.Equal(t, id, gotID)
				got = append(got, "ResumeHold:"+key)
				return nil
			},
		}
		srv := newInstanceServer(&stubInstanceRepo{}, eng)
		res := callTool(t, srv, "instance_resume", map[string]any{"id": id.String(), "hold": "h1"})
		require.False(t, res.IsError, extractText(t, res))
		assert.Equal(t, []string{"ResumeHold:h1"}, got)
	})
	t.Run("omitted hold calls plain operations", func(t *testing.T) {
		id := uuid.New()
		var got []string
		eng := &stubEngine{
			pauseFn:      func(uuid.UUID) error { got = append(got, "Pause"); return nil },
			pauseHoldFn:  func(uuid.UUID, string) error { got = append(got, "PauseHold"); return nil },
			resumeFn:     func(uuid.UUID) error { got = append(got, "Resume"); return nil },
			resumeHoldFn: func(uuid.UUID, string) error { got = append(got, "ResumeHold"); return nil },
		}
		srv := newInstanceServer(&stubInstanceRepo{}, eng)
		res := callTool(t, srv, "instance_pause", map[string]any{"id": id.String()})
		require.False(t, res.IsError, extractText(t, res))
		res = callTool(t, srv, "instance_resume", map[string]any{"id": id.String()})
		require.False(t, res.IsError, extractText(t, res))
		assert.Equal(t, []string{"Pause", "Resume"}, got)
	})
	for _, tc := range []struct {
		name string
		tool string
	}{
		{"pause empty hold refused", "instance_pause"},
		{"resume empty hold refused", "instance_resume"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			eng := &stubEngine{
				pauseFn:      func(uuid.UUID) error { calls++; return nil },
				pauseHoldFn:  func(uuid.UUID, string) error { calls++; return nil },
				resumeFn:     func(uuid.UUID) error { calls++; return nil },
				resumeHoldFn: func(uuid.UUID, string) error { calls++; return nil },
			}
			srv := newInstanceServer(&stubInstanceRepo{}, eng)
			res := callTool(t, srv, tc.tool, map[string]any{"id": uuid.New().String(), "hold": ""})
			requireToolErrorCode(t, res, "BAD_REQUEST")
			assert.Zero(t, calls)
		})
	}
	t.Run("replaced hold maps to conflict", func(t *testing.T) {
		id := uuid.New()
		eng := &stubEngine{
			resumeHoldFn: func(gotID uuid.UUID, key string) error {
				assert.Equal(t, id, gotID)
				assert.Equal(t, "old", key)
				return fmt.Errorf("instance %s: %w", gotID, engine.ErrPauseHoldReplaced)
			},
		}
		srv := newInstanceServer(&stubInstanceRepo{}, eng)
		res := callTool(t, srv, "instance_resume", map[string]any{"id": id.String(), "hold": "old"})
		msg := requireToolErrorCode(t, res, "CONFLICT")
		assert.Contains(t, msg, "hold was replaced")
	})
	for _, tool := range []string{"instance_pause", "instance_resume"} {
		t.Run(tool+" non-string hold refused", func(t *testing.T) {
			calls := 0
			eng := &stubEngine{
				pauseFn:      func(uuid.UUID) error { calls++; return nil },
				pauseHoldFn:  func(uuid.UUID, string) error { calls++; return nil },
				resumeFn:     func(uuid.UUID) error { calls++; return nil },
				resumeHoldFn: func(uuid.UUID, string) error { calls++; return nil },
			}
			srv := newInstanceServer(&stubInstanceRepo{}, eng)
			for _, hold := range []any{42, true, nil, []any{"h1"}} {
				res := callTool(t, srv, tool, map[string]any{"id": uuid.New().String(), "hold": hold})
				msg := requireToolErrorCode(t, res, "BAD_REQUEST")
				assert.Contains(t, msg, "hold")
			}
			assert.Zero(t, calls)
		})
	}
	t.Run("hold engine failures map like the plain operations", func(t *testing.T) {
		failureCases := []struct {
			name     string
			tool     string
			err      error
			wantCode string
			wantMsg  string
		}{
			{"pause hold not running", "instance_pause", fmt.Errorf("instance is not running: %w", instance.ErrNotRunning), "CONFLICT", "not running"},
			{"pause hold not found", "instance_pause", fmt.Errorf("instance: %w", instance.ErrNotFound), "NOT_FOUND", "not found"},
			{"pause hold forbidden", "instance_pause", fmt.Errorf("instance: %w", instance.ErrForbidden), "FORBIDDEN", "forbidden"},
			{"pause hold internal error", "instance_pause", fmt.Errorf("synthetic db failure"), "INTERNAL_ERROR", "internal server error"},
			{"resume hold not paused", "instance_resume", fmt.Errorf("instance is not paused: %w", instance.ErrNotPaused), "CONFLICT", "not paused"},
			{"resume hold not found", "instance_resume", fmt.Errorf("instance: %w", instance.ErrNotFound), "NOT_FOUND", "not found"},
			{"resume hold forbidden", "instance_resume", fmt.Errorf("instance: %w", instance.ErrForbidden), "FORBIDDEN", "forbidden"},
			{"resume hold internal error", "instance_resume", fmt.Errorf("synthetic db failure"), "INTERNAL_ERROR", "internal server error"},
		}
		for _, tc := range failureCases {
			t.Run(tc.name, func(t *testing.T) {
				id := uuid.New()
				eng := &stubEngine{}
				if tc.tool == "instance_pause" {
					eng.pauseHoldFn = func(gotID uuid.UUID, key string) error {
						assert.Equal(t, id, gotID)
						assert.Equal(t, "k", key)
						return tc.err
					}
				} else {
					eng.resumeHoldFn = func(gotID uuid.UUID, key string) error {
						assert.Equal(t, id, gotID)
						assert.Equal(t, "k", key)
						return tc.err
					}
				}
				srv := newInstanceServer(&stubInstanceRepo{}, eng)
				res := callTool(t, srv, tc.tool, map[string]any{"id": id.String(), "hold": "k"})
				msg := requireToolErrorCode(t, res, tc.wantCode)
				if tc.wantCode == "INTERNAL_ERROR" {
					assert.Equal(t, "internal server error", msg)
					assert.NotContains(t, msg, "synthetic")
				} else {
					assert.Contains(t, msg, tc.wantMsg)
				}
			})
		}
	})
}

type stubListDismissals struct {
	instance.DismissalRepository
	dismissed map[uuid.UUID]bool
	err       error
}

func (s *stubListDismissals) DismissedIDs(context.Context, uuid.UUID) (map[uuid.UUID]bool, error) {
	return s.dismissed, s.err
}

func TestInstanceList_IncludeDismissedArg(t *testing.T) {
	kept, dismissed, acting := uuid.New(), uuid.New(), uuid.New()
	eng := &stubEngine{
		listEnrichedFn: func(context.Context, instance.ListFilters) ([]instance.EnrichedInstanceSummary, error) {
			return []instance.EnrichedInstanceSummary{
				{InstanceSummary: instance.InstanceSummary{ID: kept, WorkflowName: "wf", State: instance.StateCompleted}},
				{InstanceSummary: instance.InstanceSummary{ID: dismissed, WorkflowName: "wf", State: instance.StateCompleted}},
			}, nil
		},
	}
	q := engine.NewInstanceListQueryFor(eng, &stubListDismissals{dismissed: map[uuid.UUID]bool{dismissed: true}},
		func(context.Context) (uuid.UUID, error) { return acting, nil })
	srv := adaptmcp.NewServerWithDeps("test", "0.0.0", &adaptmcp.Deps{Engine: eng, InstanceList: q})
	adaptmcp.RegisterInstanceTools(srv)

	idsOf := func(t *testing.T, res *gomcp.CallToolResult) map[string]bool {
		t.Helper()
		var rows []struct {
			ID string `json:"id"`
		}
		require.NoError(t, json.Unmarshal([]byte(extractText(t, res)), &rows))
		out := map[string]bool{}
		for _, row := range rows {
			out[row.ID] = true
		}
		return out
	}

	res := callTool(t, srv, "instance_list", map[string]any{})
	require.False(t, res.IsError, extractText(t, res))
	require.True(t, idsOf(t, res)[kept.String()])
	require.False(t, idsOf(t, res)[dismissed.String()])

	res = callTool(t, srv, "instance_list", map[string]any{"includeDismissed": true})
	require.False(t, res.IsError, extractText(t, res))
	require.True(t, idsOf(t, res)[dismissed.String()])

	res = callTool(t, srv, "instance_list", map[string]any{"includeDismissed": false})
	require.False(t, res.IsError, extractText(t, res))
	require.True(t, idsOf(t, res)[kept.String()])
	require.False(t, idsOf(t, res)[dismissed.String()])

	t.Run("paging with includeDismissed keeps dismissed rows in the page", func(t *testing.T) {
		rowA, rowB, rowC := uuid.New(), uuid.New(), uuid.New()
		rows := []instance.EnrichedInstanceSummary{
			{InstanceSummary: instance.InstanceSummary{ID: rowA, WorkflowName: "wf", State: instance.StateCompleted}},
			{InstanceSummary: instance.InstanceSummary{ID: rowB, WorkflowName: "wf", State: instance.StateCompleted}},
			{InstanceSummary: instance.InstanceSummary{ID: rowC, WorkflowName: "wf", State: instance.StateCompleted}},
		}
		pagedEng := &stubEngine{
			listEnrichedFn: func(_ context.Context, filters instance.ListFilters) ([]instance.EnrichedInstanceSummary, error) {
				if filters.Offset >= len(rows) {
					return nil, nil
				}
				out := rows[filters.Offset:]
				if filters.Limit > 0 && filters.Limit < len(out) {
					out = out[:filters.Limit]
				}
				return out, nil
			},
		}
		pagedQ := engine.NewInstanceListQueryFor(pagedEng, &stubListDismissals{dismissed: map[uuid.UUID]bool{rowB: true}},
			func(context.Context) (uuid.UUID, error) { return acting, nil })
		pagedSrv := adaptmcp.NewServerWithDeps("test", "0.0.0", &adaptmcp.Deps{Engine: pagedEng, InstanceList: pagedQ})
		adaptmcp.RegisterInstanceTools(pagedSrv)

		res := callTool(t, pagedSrv, "instance_list", map[string]any{
			"includeDismissed": true, "limit": float64(1), "offset": float64(1),
		})
		require.False(t, res.IsError, extractText(t, res))
		got := idsOf(t, res)
		require.True(t, got[rowB.String()], "the dismissed middle row must stay on its exact page")
		require.False(t, got[rowA.String()])
		require.False(t, got[rowC.String()])
	})

	t.Run("list dependency failure is a sanitized internal error", func(t *testing.T) {
		failingEng := &stubEngine{
			listEnrichedFn: func(context.Context, instance.ListFilters) ([]instance.EnrichedInstanceSummary, error) {
				return nil, fmt.Errorf("synthetic list failure")
			},
		}
		failingQ := engine.NewInstanceListQueryFor(failingEng, &stubListDismissals{dismissed: map[uuid.UUID]bool{}},
			func(context.Context) (uuid.UUID, error) { return acting, nil })
		failingSrv := adaptmcp.NewServerWithDeps("test", "0.0.0", &adaptmcp.Deps{Engine: failingEng, InstanceList: failingQ})
		adaptmcp.RegisterInstanceTools(failingSrv)

		res := callTool(t, failingSrv, "instance_list", map[string]any{"includeDismissed": true})
		msg := requireToolErrorCode(t, res, "INTERNAL_ERROR")
		assert.Equal(t, "internal server error", msg)
		assert.NotContains(t, msg, "synthetic")
	})

	t.Run("dismissal repository failure is a sanitized internal error", func(t *testing.T) {
		failingQ := engine.NewInstanceListQueryFor(eng, &stubListDismissals{err: fmt.Errorf("synthetic dismissal failure")},
			func(context.Context) (uuid.UUID, error) { return acting, nil })
		failingSrv := adaptmcp.NewServerWithDeps("test", "0.0.0", &adaptmcp.Deps{Engine: eng, InstanceList: failingQ})
		adaptmcp.RegisterInstanceTools(failingSrv)

		res := callTool(t, failingSrv, "instance_list", map[string]any{"includeDismissed": true})
		msg := requireToolErrorCode(t, res, "INTERNAL_ERROR")
		assert.Equal(t, "internal server error", msg)
		assert.NotContains(t, msg, "synthetic")
	})
}

func TestInstanceCancel(t *testing.T) {
	t.Run("happy path cancels instance", func(t *testing.T) {
		eng := &stubEngine{
			cancelFn: func(_ uuid.UUID) error { return nil },
		}
		srv := newInstanceServer(&stubInstanceRepo{}, eng)
		result := callTool(t, srv, "instance_cancel", map[string]any{"id": uuid.New().String()})

		assert.False(t, result.IsError)
		text := extractText(t, result)
		assert.Contains(t, text, "cancel_requested", "state unreadable: must not claim the instance is cancelled")
	})

	for _, tc := range []struct {
		state      instance.State
		wantStatus string
	}{
		{instance.StateCancelled, "cancelled"},
		{instance.StateCompleted, "cancel_requested"},
	} {
		t.Run("body reports the "+string(tc.state)+" instance truthfully", func(t *testing.T) {
			eng := &stubEngine{
				cancelFn: func(_ uuid.UUID) error { return nil },
				getFn: func(_ context.Context, id uuid.UUID) (*instance.Instance, error) {
					return &instance.Instance{ID: id, State: tc.state}, nil
				},
			}
			srv := newInstanceServer(&stubInstanceRepo{}, eng)
			result := callTool(t, srv, "instance_cancel", map[string]any{"id": uuid.New().String()})

			require.False(t, result.IsError)
			var body map[string]string
			require.NoError(t, json.Unmarshal([]byte(extractText(t, result)), &body))
			assert.Equal(t, tc.wantStatus, body["status"])
			assert.Equal(t, string(tc.state), body["state"])
		})
	}

	t.Run("engine error returned as tool error", func(t *testing.T) {
		eng := &stubEngine{
			cancelFn: func(_ uuid.UUID) error {
				return fmt.Errorf("cancel: %w", instance.ErrCannotCancel)
			},
		}
		srv := newInstanceServer(&stubInstanceRepo{}, eng)
		result := callTool(t, srv, "instance_cancel", map[string]any{"id": uuid.New().String()})

		msg := requireToolErrorCode(t, result, "CONFLICT")
		assert.Contains(t, msg, "cannot be cancelled")
	})

	t.Run("non-owner gets the not-found tool error (gate enforced in the service)", func(t *testing.T) {
		// The engine's authorizeIntervention returns ErrNotFound for a non-owner;
		// the MCP tool surfaces it identically to a missing instance.
		eng := &stubEngine{
			cancelFn: func(id uuid.UUID) error {
				return fmt.Errorf("instance %s: %w", id, instance.ErrNotFound)
			},
		}
		srv := newInstanceServer(&stubInstanceRepo{}, eng)
		result := callTool(t, srv, "instance_cancel", map[string]any{"id": uuid.New().String()})

		assert.True(t, result.IsError)
		assert.Contains(t, extractText(t, result), "not found")
	})

	t.Run("invalid id returns error", func(t *testing.T) {
		srv := newInstanceServer(&stubInstanceRepo{}, &stubEngine{})
		result := callTool(t, srv, "instance_cancel", map[string]any{"id": "not-uuid"})

		assert.True(t, result.IsError)
		text := extractText(t, result)
		assert.Contains(t, text, "invalid id")
	})

	t.Run("missing id returns error", func(t *testing.T) {
		srv := newInstanceServer(&stubInstanceRepo{}, &stubEngine{})
		result := callTool(t, srv, "instance_cancel", map[string]any{})

		assert.True(t, result.IsError)
		text := extractText(t, result)
		assert.Contains(t, text, "id is required")
	})
}

func TestInstanceRetry(t *testing.T) {
	t.Run("happy path retries with variable edits", func(t *testing.T) {
		var capturedVars map[string]any
		eng := &stubEngine{
			retryFn: func(_ uuid.UUID, vars map[string]any) error {
				capturedVars = vars
				return nil
			},
		}
		srv := newInstanceServer(&stubInstanceRepo{}, eng)
		result := callTool(t, srv, "instance_retry", map[string]any{
			"id":        uuid.New().String(),
			"variables": `{"fix":"value"}`,
		})

		assert.False(t, result.IsError)
		assert.Equal(t, "value", capturedVars["fix"])
	})

	t.Run("retries without variables", func(t *testing.T) {
		eng := &stubEngine{
			retryFn: func(_ uuid.UUID, vars map[string]any) error {
				assert.Nil(t, vars)
				return nil
			},
		}
		srv := newInstanceServer(&stubInstanceRepo{}, eng)
		result := callTool(t, srv, "instance_retry", map[string]any{"id": uuid.New().String()})

		assert.False(t, result.IsError)
	})

	t.Run("invalid id returns error", func(t *testing.T) {
		srv := newInstanceServer(&stubInstanceRepo{}, &stubEngine{})
		result := callTool(t, srv, "instance_retry", map[string]any{"id": "not-uuid"})

		assert.True(t, result.IsError)
		text := extractText(t, result)
		assert.Contains(t, text, "invalid id")
	})

	t.Run("invalid variables JSON returns error", func(t *testing.T) {
		srv := newInstanceServer(&stubInstanceRepo{}, &stubEngine{})
		result := callTool(t, srv, "instance_retry", map[string]any{
			"id":        uuid.New().String(),
			"variables": "not-json",
		})

		assert.True(t, result.IsError)
		text := extractText(t, result)
		assert.Contains(t, text, "invalid variables JSON")
	})

	t.Run("engine error returned as tool error", func(t *testing.T) {
		eng := &stubEngine{
			retryFn: func(_ uuid.UUID, _ map[string]any) error {
				return fmt.Errorf("retry: %w", instance.ErrNotFailed)
			},
		}
		srv := newInstanceServer(&stubInstanceRepo{}, eng)
		result := callTool(t, srv, "instance_retry", map[string]any{"id": uuid.New().String()})

		msg := requireToolErrorCode(t, result, "CONFLICT")
		assert.Contains(t, msg, "not failed")
	})

	t.Run("expired workspace has its own code", func(t *testing.T) {
		eng := &stubEngine{
			retryFn: func(id uuid.UUID, _ map[string]any) error {
				return fmt.Errorf("instance %s: %w", id, instance.ErrWorkspaceExpired)
			},
		}
		srv := newInstanceServer(&stubInstanceRepo{}, eng)
		result := callTool(t, srv, "instance_retry", map[string]any{"id": uuid.New().String()})

		msg := requireToolErrorCode(t, result, "WORKSPACE_EXPIRED")
		assert.Contains(t, msg, "workspace expired; use rerun")
	})
}

func TestInstanceRerun(t *testing.T) {
	t.Run("happy path reruns and returns new ID", func(t *testing.T) {
		newID := uuid.New()
		eng := &stubEngine{
			rerunFn: func(_ uuid.UUID) (uuid.UUID, error) {
				return newID, nil
			},
		}
		srv := newInstanceServer(&stubInstanceRepo{}, eng)
		result := callTool(t, srv, "instance_rerun", map[string]any{"id": uuid.New().String()})

		assert.False(t, result.IsError)
		text := extractText(t, result)
		assert.Contains(t, text, newID.String())
	})

	t.Run("engine error returned as tool error", func(t *testing.T) {
		eng := &stubEngine{
			rerunFn: func(_ uuid.UUID) (uuid.UUID, error) {
				return uuid.Nil, fmt.Errorf("rerun: %w", instance.ErrCannotRerun)
			},
		}
		srv := newInstanceServer(&stubInstanceRepo{}, eng)
		result := callTool(t, srv, "instance_rerun", map[string]any{"id": uuid.New().String()})

		msg := requireToolErrorCode(t, result, "CONFLICT")
		assert.Contains(t, msg, "cannot be rerun")
	})

	t.Run("invalid id returns error", func(t *testing.T) {
		srv := newInstanceServer(&stubInstanceRepo{}, &stubEngine{})
		result := callTool(t, srv, "instance_rerun", map[string]any{"id": "not-uuid"})

		assert.True(t, result.IsError)
		text := extractText(t, result)
		assert.Contains(t, text, "invalid id")
	})

	t.Run("missing id returns error", func(t *testing.T) {
		srv := newInstanceServer(&stubInstanceRepo{}, &stubEngine{})
		result := callTool(t, srv, "instance_rerun", map[string]any{})

		assert.True(t, result.IsError)
		text := extractText(t, result)
		assert.Contains(t, text, "id is required")
	})
}

func TestInstanceSetPriority(t *testing.T) {
	t.Run("happy path sets priority", func(t *testing.T) {
		var capturedPriority string
		eng := &stubEngine{
			setPriorityFn: func(_ uuid.UUID, p string) error {
				capturedPriority = p
				return nil
			},
		}
		srv := newInstanceServer(&stubInstanceRepo{}, eng)
		result := callTool(t, srv, "instance_set_priority", map[string]any{
			"id":       uuid.New().String(),
			"priority": "high",
		})

		assert.False(t, result.IsError)
		assert.Equal(t, "high", capturedPriority)
	})

	t.Run("missing id returns error", func(t *testing.T) {
		srv := newInstanceServer(&stubInstanceRepo{}, &stubEngine{})
		result := callTool(t, srv, "instance_set_priority", map[string]any{
			"priority": "high",
		})

		assert.True(t, result.IsError)
		text := extractText(t, result)
		assert.Contains(t, text, "id is required")
	})

	t.Run("missing priority returns error", func(t *testing.T) {
		srv := newInstanceServer(&stubInstanceRepo{}, &stubEngine{})
		result := callTool(t, srv, "instance_set_priority", map[string]any{
			"id": uuid.New().String(),
		})

		assert.True(t, result.IsError)
		text := extractText(t, result)
		assert.Contains(t, text, "priority is required")
	})

	t.Run("invalid id returns error", func(t *testing.T) {
		srv := newInstanceServer(&stubInstanceRepo{}, &stubEngine{})
		result := callTool(t, srv, "instance_set_priority", map[string]any{
			"id":       "not-uuid",
			"priority": "high",
		})

		assert.True(t, result.IsError)
		text := extractText(t, result)
		assert.Contains(t, text, "invalid id")
	})

	t.Run("engine error returned as tool error", func(t *testing.T) {
		eng := &stubEngine{
			setPriorityFn: func(id uuid.UUID, _ string) error {
				return fmt.Errorf("instance %s: %w", id, instance.ErrNotFound)
			},
		}
		srv := newInstanceServer(&stubInstanceRepo{}, eng)
		result := callTool(t, srv, "instance_set_priority", map[string]any{
			"id":       uuid.New().String(),
			"priority": "low",
		})

		msg := requireToolErrorCode(t, result, "NOT_FOUND")
		assert.Contains(t, msg, "not found")
	})

	t.Run("invalid priority value returns error", func(t *testing.T) {
		// Edge case: priority not in {high, normal, low} must be rejected at the
		// MCP layer before reaching the engine; otherwise invalid string is persisted.
		srv := newInstanceServer(&stubInstanceRepo{}, &stubEngine{})
		result := callTool(t, srv, "instance_set_priority", map[string]any{
			"id":       uuid.New().String(),
			"priority": "critical",
		})

		assert.True(t, result.IsError)
		text := extractText(t, result)
		assert.Contains(t, text, "invalid priority")
	})
}

// ---------------------------------------------------------------------------
// FA #19: Instance adapter surface — MCP department trigger field
// ---------------------------------------------------------------------------

// Success: the optional department field on instance_trigger is forwarded to
// TriggerWithDepartment — the stubEngine captures it and the test asserts it.
func TestInstanceTrigger_DepartmentForwarded(t *testing.T) {
	eng := &stubEngine{}
	srv := newInstanceServer(&stubInstanceRepo{}, eng)
	result := callTool(t, srv, "instance_trigger", map[string]any{
		"workflowName": "wf",
		"department":   "engineering",
	})

	assert.False(t, result.IsError)
	assert.Equal(t, "engineering", eng.capturedDepartment,
		"department field must be threaded through to TriggerWithDepartment")
}

// Success: instance_get response includes department and visibility when the
// instance carries those fields. This ensures the MCP layer surfaces both
// columns added in migration 012.
func TestInstanceGet_DepartmentAndVisibilityInResponse(t *testing.T) {
	id := uuid.New()
	repo := &stubInstanceRepo{
		getFn: func(_ context.Context, _ uuid.UUID) (*instance.Instance, error) {
			return &instance.Instance{
				ID:           id,
				WorkflowName: "wf",
				Department:   "engineering",
				Visibility:   instance.VisibilityDepartment,
			}, nil
		},
	}
	srv := newInstanceServer(repo, &stubEngine{})
	result := callTool(t, srv, "instance_get", map[string]any{"id": id.String()})

	assert.False(t, result.IsError)
	text := extractText(t, result)
	assert.Contains(t, text, "engineering",
		"department must appear in the instance_get response")
	assert.Contains(t, text, "department",
		"visibility value 'department' must appear in the instance_get response")
}

// ---------------------------------------------------------------------------
// FA #30: ErrForbidden on intervention paths (404-vs-403 MCP adapter mapping)
// ---------------------------------------------------------------------------

// TestInstancePause_ErrForbidden_IsError verifies that when the engine returns
// ErrForbidden (department peer — canView=true, canIntervene=false), the MCP
// tool surfaces it as an error result. The MCP protocol has no HTTP status
// analog, but the tool must not silently succeed and must include the error
// message so the caller can distinguish it from ErrNotFound.
func TestInstancePause_ErrForbidden_IsError(t *testing.T) {
	eng := &stubEngine{
		pauseFn: func(id uuid.UUID) error {
			return fmt.Errorf("instance %s: %w", id, instance.ErrForbidden)
		},
	}
	srv := newInstanceServer(&stubInstanceRepo{}, eng)
	result := callTool(t, srv, "instance_pause", map[string]any{"id": uuid.New().String()})

	assert.True(t, result.IsError,
		"ErrForbidden must produce an error result — a dept peer cannot pause the run")
	requireToolErrorCode(t, result, "FORBIDDEN")
	// The error message must contain distinguishing content from ErrForbidden,
	// not silently succeed or return a generic "not found".
	text := extractText(t, result)
	assert.NotContains(t, text, "not found",
		"ErrForbidden must not be presented as ErrNotFound — existence is NOT hidden from a dept peer")
}

// TestInstanceCancel_ErrForbidden_IsError mirrors the pause case for Cancel.
func TestInstanceCancel_ErrForbidden_IsError(t *testing.T) {
	eng := &stubEngine{
		cancelFn: func(id uuid.UUID) error {
			return fmt.Errorf("instance %s: %w", id, instance.ErrForbidden)
		},
	}
	srv := newInstanceServer(&stubInstanceRepo{}, eng)
	result := callTool(t, srv, "instance_cancel", map[string]any{"id": uuid.New().String()})

	assert.True(t, result.IsError,
		"ErrForbidden must produce an error result on Cancel — dept peer cannot intervene")
	requireToolErrorCode(t, result, "FORBIDDEN")
	text := extractText(t, result)
	assert.NotContains(t, text, "not found",
		"ErrForbidden must not be collapsed to ErrNotFound at the MCP adapter")
}

func (s *stubInstanceRepo) RestorePaused(context.Context, uuid.UUID, instance.PauseRestore) error {
	return nil
}

func TestInstanceGetTool_Parent(t *testing.T) {
	parent, child := uuid.New(), uuid.New()
	childInst := &instance.Instance{ID: child, WorkflowName: "child-wf", ParentInstanceID: &parent}
	withParent := func(parentErr error) *adaptmcp.Server {
		eng := &stubEngine{getFn: func(_ context.Context, id uuid.UUID) (*instance.Instance, error) {
			switch id {
			case child:
				return childInst, nil
			case parent:
				if parentErr != nil {
					return nil, parentErr
				}
				return &instance.Instance{ID: parent, WorkflowName: "parent-wf"}, nil
			}
			return nil, fmt.Errorf("instance %s: %w", id, instance.ErrNotFound)
		}}
		return newInstanceServer(&stubInstanceRepo{}, eng)
	}
	call := func(t *testing.T, srv *adaptmcp.Server) map[string]any {
		t.Helper()
		result := callTool(t, srv, "instance_get", map[string]any{"id": child.String()})
		text := extractText(t, result)
		require.False(t, result.IsError, text)
		var body map[string]any
		require.NoError(t, json.Unmarshal([]byte(text), &body))
		return body
	}

	t.Run("visible parent is included", func(t *testing.T) {
		assert.Equal(t, parent.String(), call(t, withParent(nil))["parentInstanceId"])
	})

	t.Run("missing parent is omitted", func(t *testing.T) {
		assert.NotContains(t, call(t, withParent(fmt.Errorf("instance %s: %w", parent, instance.ErrNotFound))), "parentInstanceId")
	})

	t.Run("other lookup failure is an internal tool error", func(t *testing.T) {
		result := callTool(t, withParent(fmt.Errorf("parent store unavailable")), "instance_get", map[string]any{"id": child.String()})
		msg := requireToolErrorCode(t, result, "INTERNAL_ERROR")
		assert.Equal(t, "internal server error", msg)
	})
}

func TestInstanceGetTool_ParentEdges(t *testing.T) {
	t.Run("root run does not look up a parent", func(t *testing.T) {
		id := uuid.New()
		calls := 0
		eng := &stubEngine{getFn: func(_ context.Context, gotID uuid.UUID) (*instance.Instance, error) {
			calls++
			require.Equal(t, id, gotID)
			return &instance.Instance{ID: gotID, WorkflowName: "root-wf"}, nil
		}}
		srv := newInstanceServer(&stubInstanceRepo{}, eng)
		result := callTool(t, srv, "instance_get", map[string]any{"id": id.String()})
		require.False(t, result.IsError, extractText(t, result))

		var body map[string]any
		require.NoError(t, json.Unmarshal([]byte(extractText(t, result)), &body))
		assert.NotContains(t, body, "parentInstanceId")
		assert.Equal(t, 1, calls, "a root run must not perform a second read")
	})

	t.Run("lookup returning no instance is an internal tool error", func(t *testing.T) {
		parent, child := uuid.New(), uuid.New()
		childInst := &instance.Instance{ID: child, WorkflowName: "child-wf", ParentInstanceID: &parent}
		eng := &stubEngine{getFn: func(_ context.Context, id uuid.UUID) (*instance.Instance, error) {
			if id == child {
				return childInst, nil
			}
			return nil, nil
		}}
		srv := newInstanceServer(&stubInstanceRepo{}, eng)
		result := callTool(t, srv, "instance_get", map[string]any{"id": child.String()})
		msg := requireToolErrorCode(t, result, "INTERNAL_ERROR")
		assert.Equal(t, "internal server error", msg)
	})

	t.Run("lookup failure leaks neither the run nor the cause", func(t *testing.T) {
		parent, child := uuid.New(), uuid.New()
		childInst := &instance.Instance{ID: child, WorkflowName: "child-wf", ParentInstanceID: &parent}
		secret := "storage unavailable: credential=do-not-leak"
		eng := &stubEngine{getFn: func(_ context.Context, id uuid.UUID) (*instance.Instance, error) {
			if id == child {
				return childInst, nil
			}
			return nil, fmt.Errorf("%s", secret)
		}}
		srv := newInstanceServer(&stubInstanceRepo{}, eng)
		result := callTool(t, srv, "instance_get", map[string]any{"id": child.String()})
		msg := requireToolErrorCode(t, result, "INTERNAL_ERROR")
		assert.Equal(t, "internal server error", msg)
		text := extractText(t, result)
		assert.NotContains(t, text, secret)
		assert.NotContains(t, text, child.String())
	})
}
