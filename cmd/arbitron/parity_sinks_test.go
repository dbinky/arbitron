package main

import (
	"bytes"
	"fmt"
	"testing"

	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/layout"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func parityMutationProblems(t *testing.T, c parityCase, in caseInput, w *parityWorld) []string {
	t.Helper()
	if in.Sink == nil {
		return []string{c.Name + ": missing durable sink evaluator"}
	}
	return in.Sink(w)
}

func paritySinkFor(t *testing.T, tool, label string, in caseInput, w *parityWorld) func(*parityWorld) []string {
	t.Helper()
	if label != "stale-revision" && label != "not-resolution-session" && label != "as-user-forbidden" {
		return paritySuccessSink(t, tool, in, w)
	}
	switch tool {
	case "workflow_layout_retry", "instance_layout_retry", "interactive_abandon_session", "system_settings_update":
		// Refusal cases assert the exact target rows did not change. The success
		// variants provide their own generation/gather observers instead.
		tables := []string{"system_settings"}
		if tool == "workflow_layout_retry" || tool == "instance_layout_retry" {
			tables = []string{"layout_revisions", "instances"}
		}
		if tool == "interactive_abandon_session" {
			tables = []string{"instances", "node_executions"}
		}
		before := parityTableSnapshot(t, w, tables)
		return func(w *parityWorld) []string {
			if after := parityTableSnapshot(t, w, tables); !bytes.Equal(before, after) {
				return []string{"refused mutation changed its durable rows"}
			}
			return nil
		}
	}
	return nil
}

func parityTableSnapshot(t *testing.T, w *parityWorld, tables []string) []byte {
	t.Helper()
	var buf bytes.Buffer
	for _, table := range tables {
		rows, err := w.ds.db.Query("SELECT * FROM " + table + " ORDER BY rowid")
		require.NoError(t, err)
		cols, err := rows.Columns()
		require.NoError(t, err)
		for rows.Next() {
			values := make([]any, len(cols))
			dest := make([]any, len(cols))
			for i := range values {
				dest[i] = &values[i]
			}
			require.NoError(t, rows.Scan(dest...))
			fmt.Fprintf(&buf, "%s:%#v\n", table, values)
		}
		require.NoError(t, rows.Err())
		require.NoError(t, rows.Close())
	}
	return buf.Bytes()
}

func paritySuccessCases() []parityCase {
	var cases []parityCase
	for _, tool := range []string{"workflow_layout_retry", "instance_layout_retry"} {
		tool := tool
		cases = append(cases, parityMut(tool, "retry-success", func(t *testing.T, w *parityWorld) caseInput {
			rev := w.retryRevision()
			path := map[string]string{"name": "fx-basic"}
			args := map[string]any{"name": "fx-basic", "expectedRevision": rev}
			consumed := []string{"name"}
			if tool == "instance_layout_retry" {
				id := w.instance("done")
				require.Equal(t, rev, snapshotRevision(t, w.ds, uuid.MustParse(id)))
				path = map[string]string{"id": id}
				args = map[string]any{"id": id, "expectedRevision": rev}
				consumed = []string{"id"}
			}
			before, err := w.ds.layout.store.Get(w.admin, rev)
			require.NoError(t, err)
			return caseInput{Args: args, Path: path, Consumed: consumed, Body: map[string]any{"expectedRevision": rev}, Sink: func(w *parityWorld) []string {
				after, err := w.ds.layout.store.Get(w.admin, rev)
				if err != nil {
					return []string{err.Error()}
				}
				if after.JobGeneration != before.JobGeneration+1 || after.Revision != rev || !bytes.Equal(after.Manifest, before.Manifest) || after.Destination != before.Destination {
					return []string{"retry did not persist the next generation for the exact saved revision"}
				}
				if after.State != layout.StatePending && after.State != layout.StateInProgress && after.State != layout.StateFailed {
					return []string{"retry has no persisted queued/processed request"}
				}
				return nil
			}}
		}))
	}
	c := parityMut("interactive_abandon_session", "resolution-success", func(t *testing.T, w *parityWorld) caseInput {
		id := triggerGroupWorkflow(t, w.ds, "grp-files-conflict")
		waitForOpenResolution(t, w.ds, id)
		return caseInput{Args: map[string]any{"instanceId": id.String()}, Path: map[string]string{"id": id.String()}, Consumed: []string{"instanceId"}, Sink: func(w *parityWorld) []string {
			if waitForTerminalState(t, w.ds, id) != instance.StateCompleted {
				return []string{"parent did not complete"}
			}
			run := groupRunOf(t, w.ds, id, "group-1")
			check := checkOutput(t, w.ds, id, "check-fail")
			rows := groupSessionRows(t, w.ds, id)
			if branchVariable(t, w.ds, id) != "failure" || run.ContinuationPort != "failure" || run.Gather.State != "rolled_back" || run.Gather.RollbackStatus != "rolled_back" || len(run.Gather.Attempts) != 1 || run.Gather.Attempts[0].Outcome != "abandoned" || len(rows) != 1 || rows[0].LLMConversation["endReason"] != "abandoned" || check["shared"] != "base" || check["aPresent"] != false {
				return []string{"abandonment did not durably roll back and route failure"}
			}
			return nil
		}}
	})
	c.NewWorld = bootParityResolutionWorld
	return append(cases, c)
}
