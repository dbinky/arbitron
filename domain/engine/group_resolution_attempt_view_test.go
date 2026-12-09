package engine_test

import (
	"testing"

	"github.com/arbitron/arbitron/domain/instance"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
)

// executionsForNodeAttempt returns every execution recorded for nodeID at
// attempt. A restart re-runs the group node and writes a new attempt-1 row, so
// the resolution's row is not necessarily the newest one. Selection therefore
// uses the attempt identity, never repository order or recency.
func executionsForNodeAttempt(executions []instance.NodeExecution, nodeID string, attempt int) []instance.NodeExecution {
	var matched []instance.NodeExecution
	for _, execution := range executions {
		if execution.NodeID == nodeID && execution.Attempt == attempt {
			matched = append(matched, execution)
		}
	}
	return matched
}

func TestExecutionsForNodeAttempt(t *testing.T) {
	const node = "g1"
	older := instance.NodeExecution{ID: uuid.MustParse("00000000-0000-0000-0000-000000000001"), NodeID: node, Attempt: 1}
	resolved := instance.NodeExecution{ID: uuid.MustParse("00000000-0000-0000-0000-000000000002"), NodeID: node, Attempt: 2}
	duplicateResolution := instance.NodeExecution{ID: uuid.MustParse("00000000-0000-0000-0000-000000000003"), NodeID: node, Attempt: 2}
	newerRetry := instance.NodeExecution{ID: uuid.MustParse("00000000-0000-0000-0000-000000000004"), NodeID: node, Attempt: 1}
	otherNode := instance.NodeExecution{ID: uuid.MustParse("00000000-0000-0000-0000-000000000005"), NodeID: "g2", Attempt: 2}
	zeroAttempt := instance.NodeExecution{ID: uuid.MustParse("00000000-0000-0000-0000-000000000006"), NodeID: node, Attempt: 0}

	tests := []struct {
		name       string
		executions []instance.NodeExecution
		nodeID     string
		attempt    int
		want       []uuid.UUID
	}{
		{
			name:    "no executions",
			nodeID:  node,
			attempt: 2,
		},
		{
			name:       "missing resolution attempt",
			executions: []instance.NodeExecution{older, newerRetry},
			nodeID:     node,
			attempt:    2,
		},
		{
			name:       "a newer retry attempt does not shadow the resolution attempt",
			executions: []instance.NodeExecution{resolved, older, newerRetry},
			nodeID:     node,
			attempt:    2,
			want:       []uuid.UUID{resolved.ID},
		},
		{
			name:       "another node at the same attempt is excluded",
			executions: []instance.NodeExecution{otherNode, resolved},
			nodeID:     node,
			attempt:    2,
			want:       []uuid.UUID{resolved.ID},
		},
		{
			name:       "duplicate resolution rows are all returned so the caller can fail on the ambiguity",
			executions: []instance.NodeExecution{resolved, duplicateResolution},
			nodeID:     node,
			attempt:    2,
			want:       []uuid.UUID{resolved.ID, duplicateResolution.ID},
		},
		{
			name:       "an unset attempt number is never a resolution record",
			executions: []instance.NodeExecution{zeroAttempt},
			nodeID:     node,
			attempt:    2,
		},
		{
			name:       "a missing node never matches anything",
			executions: []instance.NodeExecution{resolved},
			nodeID:     "absent",
			attempt:    2,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			matched := executionsForNodeAttempt(tt.executions, tt.nodeID, tt.attempt)
			ids := make([]uuid.UUID, len(matched))
			for i := range matched {
				ids[i] = matched[i].ID
			}
			assert.ElementsMatch(t, tt.want, ids)
		})
	}
}
