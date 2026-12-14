package main

import (
	"fmt"
	"testing"
	"time"

	adaptsqlite "github.com/arbitron/arbitron/adapter/sqlite"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/workflow"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// records seeds distinguishable, durable records without racing a live run.
// This follows TestRecordListWindows_TraceHistoryInterventions's repositories.
func (w *parityWorld) records() string {
	return w.memoize("record-window", func() string {
		id := uuid.New()
		run := &instance.Instance{ID: id, OwnerID: localDefaultUser, WorkflowName: "fx-records", State: instance.StateCompleted, Priority: instance.PriorityNormal, WorkflowSnapshot: map[string]any{}, Variables: map[string]any{}, OriginalVariables: map[string]any{}, ModelPins: map[string]string{}, ModelPinsVersion: instance.ModelPinsVersionSnapshot}
		require.NoError(w.t, w.ds.instanceRepo.Create(w.admin, run))
		at := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
		repo := adaptsqlite.NewInterventionRepo(w.ds.db)
		for i := 1; i <= 3; i++ {
			recordID := uuid.New()
			node := fmt.Sprintf("record-%d", i)
			when := at.Add(time.Duration(i) * time.Second)
			require.NoError(w.t, w.ds.nodeExecRepo.Create(w.admin, &instance.NodeExecution{ID: recordID, InstanceID: id, NodeID: node, Attempt: 1, Status: instance.NodeStatusSucceeded, Output: map[string]any{"value": node}, StartedAt: when}))
			require.NoError(w.t, w.ds.snapshotRepo.Create(w.admin, &instance.VariableSnapshot{ID: recordID, InstanceID: id, NodeID: node, Variables: map[string]any{"value": node}}))
			_, err := w.ds.db.Exec("UPDATE variable_snapshots SET captured_at = ? WHERE id = ?", when.Format(time.RFC3339), recordID.String())
			require.NoError(w.t, err)
			require.NoError(w.t, repo.Create(w.admin, &instance.Intervention{ID: recordID, InstanceID: id, ActorUserID: localDefaultUser, Action: node, CreatedAt: when}))
			_, err = w.ds.db.Exec("UPDATE instance_interventions SET created_at = ? WHERE id = ?", when.Format(time.RFC3339), recordID.String())
			require.NoError(w.t, err)
		}
		return id.String()
	})
}

func parityWindowCases() []parityCase {
	var cases []parityCase
	for _, tool := range []string{"trace_get", "variables_history", "trace_interventions", "workflow_list_files"} {
		for _, pastEnd := range []bool{false, true} {
			label, offset := "populated-window", 1
			if pastEnd {
				label, offset = "past-end-window", 99
			}
			cases = append(cases, parityRead(tool, label, func(t *testing.T, w *parityWorld) caseInput {
				args := map[string]any{"limit": 1, "offset": offset}
				path := map[string]string{}
				consumed := []string{"limit", "offset"}
				if tool == "workflow_list_files" {
					w.memoize("library-windows", func() string {
						for _, scope := range []workflow.Scope{workflow.Private(localDefaultUser), workflow.Shared()} {
							for _, file := range []string{"00-window-a.md", "00-window-b.md", "00-window-c.md"} {
								require.NoError(t, w.ds.workflowSvc.LibraryWrite(w.admin, scope, file, []byte(file)))
							}
						}
						return "seeded"
					})
					args["name"], path["name"] = "@lib", "@lib"
					consumed = append(consumed, "name")
				} else {
					id := w.records()
					args["id"], path["id"] = id, id
					consumed = append(consumed, "id")
				}
				return caseInput{Args: args, Path: path, Query: window("1", fmt.Sprint(offset)), Consumed: consumed, Check: func(t *testing.T, cp parityCapture) {
					require.False(t, cp.MCPError)
					require.Equal(t, 200, cp.RESTStatus)
					for _, raw := range [][]byte{[]byte(cp.MCPText), cp.RESTBody} {
						if tool == "workflow_list_files" {
							var got struct{ Private, Shared []string }
							require.NoError(t, decodeParityValue(raw, &got))
							want := []string{"00-window-b.md"}
							if pastEnd {
								want = []string{}
							}
							require.Equal(t, want, got.Private)
							require.Equal(t, want, got.Shared)
							continue
						}
						var got []struct {
							NodeID, Action    string
							Output, Variables map[string]any
						}
						require.NoError(t, decodeParityValue(raw, &got))
						if pastEnd {
							require.Empty(t, got)
							continue
						}
						require.Len(t, got, 1)
						if tool == "trace_interventions" {
							require.Equal(t, "record-2", got[0].Action)
						} else {
							require.Equal(t, "record-2", got[0].NodeID)
							values := got[0].Output
							if tool == "variables_history" {
								values = got[0].Variables
							}
							require.Equal(t, "record-2", values["value"])
						}
					}
				}}
			}))
		}
	}
	return cases
}
