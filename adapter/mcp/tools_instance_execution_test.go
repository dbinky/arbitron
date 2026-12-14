package mcp_test

import (
	"context"
	"encoding/json"
	adaptmcp "github.com/arbitron/arbitron/adapter/mcp"
	"github.com/arbitron/arbitron/domain/engine"
	"testing"

	"github.com/arbitron/arbitron/domain/instance"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
)

func TestInstanceList_CarriesExecutionStatus(t *testing.T) {
	id := uuid.New()
	eng := &stubEngine{listEnrichedFn: func(context.Context, instance.ListFilters) ([]instance.EnrichedInstanceSummary, error) {
		return []instance.EnrichedInstanceSummary{{
			InstanceSummary: instance.InstanceSummary{ID: id, WorkflowName: "wf", State: instance.StateRunning},
			Execution:       []instance.ExecutionStatus{{RunID: id, NodeID: "draft", State: instance.ExecQueuedSlot, Reason: "queued · slot"}},
		}}, nil
	}}
	// instance_list reads through the shared REST list query (main's
	// apidto/apimap move); the rows still carry the enricher's execution status.
	deps := &adaptmcp.Deps{Instances: &stubInstanceRepo{}, Engine: eng, InstanceList: engine.NewInstanceListQueryFor(eng, nil, nil)}
	srv := adaptmcp.NewServerWithDeps("test", "0.0.0", deps)
	adaptmcp.RegisterInstanceTools(srv)
	res := callTool(t, srv, "instance_list", nil)
	assert.False(t, res.IsError)
	text := extractText(t, res)
	var rows []instance.EnrichedInstanceSummary
	assert.NoError(t, json.Unmarshal([]byte(text), &rows))
	if assert.Len(t, rows, 1) && assert.Len(t, rows[0].Execution, 1) {
		assert.Equal(t, id, rows[0].Execution[0].RunID)
		assert.Equal(t, instance.ExecQueuedSlot, rows[0].Execution[0].State)
	}
}
