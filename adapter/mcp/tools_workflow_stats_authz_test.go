package mcp_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	adaptmcp "github.com/arbitron/arbitron/adapter/mcp"
	"github.com/arbitron/arbitron/domain/config"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/workflow"
)

// newStatsServer wires workflow_stats the way the composition root does: a
// workflow Service (the authorization boundary) with the instance repository as
// its stats reader. visible names load from the caller's private scope; every
// other name is ErrNotFound in every scope.
func newStatsServer(t *testing.T, visible map[string]bool, instRepo *stubInstanceRepoWithStats) *adaptmcp.Server {
	t.Helper()
	repo := &stubWorkflowRepo{
		loadFn: func(_ context.Context, name string) (*workflow.Workflow, error) {
			if visible[name] {
				return &workflow.Workflow{}, nil
			}
			return nil, workflow.ErrNotFound
		},
	}
	svc := workflow.NewWorkflowService(repo, nil)
	svc.SetStatsReader(instRepo)
	cfg := &config.Config{}
	deps := &adaptmcp.Deps{
		Config:      cfg,
		Settings:    config.NewSettingsStore(&cfg.Notifications.Teams),
		Workflows:   repo,
		WorkflowSvc: svc,
		Instances:   instRepo,
	}
	srv := adaptmcp.NewServerWithDeps("test", "0.0.0", deps)
	adaptmcp.RegisterSystemTools(srv)
	return srv
}

// A workflow the caller cannot see must not reach the stats reader: the tool
// goes through the workflow Service, which answers "not found" (not
// "forbidden", so the tool is not an existence oracle).
func TestWorkflowStats_InvisibleWorkflow_NotFoundAndNeverRead(t *testing.T) {
	read := false
	instRepo := &stubInstanceRepoWithStats{
		statsFn: func(_ context.Context, _ string, _, _ time.Time) (*instance.WorkflowStats, error) {
			read = true
			return &instance.WorkflowStats{TotalRuns: 99}, nil
		},
	}
	srv := newStatsServer(t, map[string]bool{"mine": true}, instRepo)

	result := callTool(t, srv, "workflow_stats", map[string]any{"name": "someone-elses"})

	require.True(t, result.IsError)
	assert.Contains(t, extractText(t, result), "not found")
	assert.False(t, read, "stats for an invisible workflow must never be read")
}

// A visible workflow still returns its stats through the service.
func TestWorkflowStats_VisibleWorkflow_ReturnsStats(t *testing.T) {
	instRepo := &stubInstanceRepoWithStats{
		statsFn: func(_ context.Context, name string, _, _ time.Time) (*instance.WorkflowStats, error) {
			return &instance.WorkflowStats{TotalRuns: 7}, nil
		},
	}
	srv := newStatsServer(t, map[string]bool{"mine": true}, instRepo)

	result := callTool(t, srv, "workflow_stats", map[string]any{"name": "mine"})

	require.False(t, result.IsError, extractText(t, result))
	assert.Contains(t, extractText(t, result), "7")
}

// With no from/to the window defaults to the last 30 days, matching REST. The
// old default (from = zero time) is wider than the service's maximum window
// and would be rejected.
func TestWorkflowStats_DefaultWindow_Last30Days(t *testing.T) {
	var gotFrom, gotTo time.Time
	instRepo := &stubInstanceRepoWithStats{
		statsFn: func(_ context.Context, _ string, from, to time.Time) (*instance.WorkflowStats, error) {
			gotFrom, gotTo = from, to
			return &instance.WorkflowStats{}, nil
		},
	}
	srv := newStatsServer(t, map[string]bool{"mine": true}, instRepo)

	result := callTool(t, srv, "workflow_stats", map[string]any{"name": "mine"})

	require.False(t, result.IsError, extractText(t, result))
	assert.WithinDuration(t, time.Now(), gotTo, time.Minute)
	assert.WithinDuration(t, gotTo.AddDate(0, 0, -30), gotFrom, time.Minute)
}

// An inverted range is the caller's error, reported as such.
func TestWorkflowStats_InvertedRange_Rejected(t *testing.T) {
	read := false
	instRepo := &stubInstanceRepoWithStats{
		statsFn: func(_ context.Context, _ string, _, _ time.Time) (*instance.WorkflowStats, error) {
			read = true
			return &instance.WorkflowStats{}, nil
		},
	}
	srv := newStatsServer(t, map[string]bool{"mine": true}, instRepo)

	result := callTool(t, srv, "workflow_stats", map[string]any{
		"name": "mine",
		"from": "2026-06-01T00:00:00Z",
		"to":   "2026-01-01T00:00:00Z",
	})

	require.True(t, result.IsError)
	assert.False(t, read)
}
