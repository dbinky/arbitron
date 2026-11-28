package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/runner"
	"github.com/arbitron/arbitron/domain/runneragent"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Hold only the second successful push RESPONSE. The actual HTTP handler has
// already persisted the candidate; the runner cannot send its result yet.
func TestPhase3E2E_CrashAfterPushBeforeEngineCommitRestoresPriorFiles(t *testing.T) {
	st := bootP3Stack(t, map[string]p3Workflow{
		"p3-hold": {manifest: p3HoldManifest, files: p3Files(nil)},
	}, "  restartgraceseconds: 30\n")
	original := *st.handler.Load()
	pushed, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	var pushes atomic.Int32
	var handler http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/push/commit") {
			original.ServeHTTP(w, r)
			return
		}
		rec := httptest.NewRecorder()
		original.ServeHTTP(rec, r)
		if rec.Code == http.StatusOK && pushes.Add(1) == 2 {
			close(pushed)
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		for key, values := range rec.Header() {
			w.Header()[key] = values
		}
		w.WriteHeader(rec.Code)
		_, _ = w.Write(rec.Body.Bytes())
	})
	st.handler.Store(&handler)
	mac1 := startWorkspaceRunner(t, st, "push-source", runneragent.OpAgent)
	id, _, err := st.ds.eng.Trigger(adminCtxForLocalUser(t, st.ds), "p3-hold", map[string]any{}, "normal")
	require.NoError(t, err)
	p3CancelRetryOnCleanup(t, st, id)
	st.awaitFile(t, "hold.started", 30*time.Second)
	base, ok, err := st.ds.mobility.Checkpoints.Latest(context.Background(), id)
	require.NoError(t, err)
	require.True(t, ok)
	require.False(t, base.IsZero())
	st.release(t, "hold")
	select {
	case <-pushed:
	case <-time.After(30 * time.Second):
		t.Fatal("second step never prepared its real HTTP push")
	}

	var candidate runner.CheckpointRef
	var state, baseRef, jobID string
	candidate.RunID = id
	require.NoError(t, st.ds.db.QueryRow(`SELECT c.version, c.manifest_hash, c.state, c.base_ref, j.id
		FROM workspace_checkpoints c JOIN runner_jobs j ON j.id = c.job_id
		WHERE j.run_id = ? AND j.node_id = 'two'`, id.String()).Scan(
		&candidate.Version, &candidate.ManifestHash, &state, &baseRef, &jobID))
	require.Equal(t, "prepared", state)
	require.Equal(t, base.String(), baseRef)
	require.Greater(t, candidate.Version, base.Version)
	assert.Empty(t, rrStrings(t, st.ds, `SELECT invocation_id FROM step_commits WHERE run_id = ? AND node_id = 'two'`, id.String()))
	assert.Equal(t, []string{"running"}, rrStrings(t, st.ds, `SELECT state FROM runner_jobs WHERE id = ?`, jobID))
	bytes, err := os.ReadFile(filepath.Join(mac1.localCopy(id), "agent.log"))
	require.NoError(t, err)
	require.Equal(t, "step1\nstep2\n", string(bytes), "the uploaded candidate really differs from its base")

	mac1.conn.cut() // the abandoned runner must not deliver a result to either boot
	st.crashAndRestart(t)
	p3CancelRetryOnCleanup(t, st, id)
	latest, ok, err := st.ds.mobility.Checkpoints.Latest(context.Background(), id)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, base, latest, "durable push alone cannot change the recovery pointer")
	dst := filepath.Join(t.TempDir(), "recovery")
	require.NoError(t, st.ds.mobility.Checkpoints.Restore(context.Background(), latest, dst))
	bytes, err = os.ReadFile(filepath.Join(dst, "agent.log"))
	require.NoError(t, err)
	assert.Equal(t, "step1\n", string(bytes), "restart restores committed bytes, not the prepared push")
	assert.NoFileExists(t, filepath.Join(dst, "partial.txt"))
	assert.ErrorIs(t, st.ds.mobility.Checkpoints.Restore(context.Background(), candidate, filepath.Join(t.TempDir(), "uncommitted")), runner.ErrCheckpointNotFound)

	// Leave the source disconnected through the restart grace. Recovery must
	// prove it lost before assigning the interrupted operation elsewhere.
	mac2 := startWorkspaceRunner(t, st, "push-recovery", runneragent.OpAgent)
	p3RequireCompleted(t, st.ds, id, 60*time.Second)
	assert.Equal(t, []string{mac2.id}, p3CompletedOn(t, st.ds, id, "two"))
	assert.Equal(t, 1, st.tagCount(t, "P3-STEP-ONE"), "the committed operation is not repeated")
	assert.Equal(t, 2, st.tagCount(t, "P3-HOLD"), "only the uncommitted operation repeats")
	out := p3Output(t, st.ds, id, "two")
	assert.Contains(t, out, "step1,step2,|", "the real replacement process consumes the restored base exactly once")
	assert.NotContains(t, out, "step1,step2,step2,|", "prepared bytes must never leak into the repeat")
	assert.NotContains(t, out, "partial.txt")
	assert.Positive(t, p3NoticeCount(t, st.ds, id, "two"))
}
