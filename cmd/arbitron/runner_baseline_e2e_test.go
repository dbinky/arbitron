package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/runneragent"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Observe the real Reserve transaction, not a read made after BeginAttempt
// could already have claimed the workspace or taken a later snapshot.
func TestPhase3E2E_FirstWorkspaceStepHasBaselineBeforeReserve(t *testing.T) {
	st := bootP3Stack(t, map[string]p3Workflow{"p3-adopt": {manifest: p3AdoptManifest, files: p3Files(nil)}}, "")
	_, err := st.ds.db.Exec(`CREATE TABLE p3_baseline_at_reserve(version INTEGER, state TEXT, writers INTEGER);
		CREATE TRIGGER p3_capture_baseline AFTER UPDATE OF state ON runner_jobs
		WHEN NEW.state = 'offered' AND OLD.state = 'queued'
		BEGIN
		 INSERT INTO p3_baseline_at_reserve
		 SELECT COALESCE(h.checkpoint_version, 0), COALESCE(c.state, ''),
		  (SELECT COUNT(*) FROM workspace_leases WHERE resource_key = 'run:' || NEW.run_id AND active = 1)
		 FROM runner_jobs j LEFT JOIN workspace_homes h ON h.run_id = j.run_id
		 LEFT JOIN workspace_checkpoints c ON c.run_id = h.run_id AND c.version = h.checkpoint_version
		 WHERE j.id = NEW.id;
		END`)
	require.NoError(t, err)
	mac := startWorkspaceRunner(t, st, "baseline-mac", runneragent.OpAgent)
	id, _, err := st.ds.eng.Trigger(adminCtxForLocalUser(t, st.ds), "p3-adopt", nil, "normal")
	require.NoError(t, err)
	p3CancelRetryOnCleanup(t, st, id)
	st.awaitFile(t, "hold.started", 30*time.Second)

	var version int64
	var state string
	var writers int
	require.NoError(t, st.ds.db.QueryRow(`SELECT version, state, writers FROM p3_baseline_at_reserve`).Scan(&version, &state, &writers))
	assert.Positive(t, version, "the first reservation already has a committed recovery base")
	assert.Equal(t, "committed", state)
	assert.Zero(t, writers, "bootstrap precedes the first writer claim")
	ref, ok, err := st.ds.mobility.Checkpoints.Latest(context.Background(), id)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, version, ref.Version)
	dst := filepath.Join(t.TempDir(), "restored")
	require.NoError(t, st.ds.mobility.Checkpoints.Restore(context.Background(), ref, dst))
	assert.NoFileExists(t, filepath.Join(dst, "partial.txt"), "the running native edit is not the baseline")
	st.release(t, "hold")
	p3RequireCompleted(t, st.ds, id, 60*time.Second)
	assert.Equal(t, []string{mac.id}, p3CompletedOn(t, st.ds, id, "hold"))
	assert.Contains(t, p3Output(t, st.ds, id, "hold"), "step2,|", "the real remote launch and push complete")
}

// ForkTask supplies nonempty files and Git metadata before the child engine
// creates its baseline. Both the immutable baseline and the remote native
// process must see that data, not a baseline of the pre-fork empty directory.
func TestPhase3E2E_BranchBaselineIncludesForkedFiles(t *testing.T) {
	requireHostGit(t)
	st := bootP3Stack(t, map[string]p3Workflow{"p3-branches": {manifest: p3BranchesManifest, files: p3Files(nil)}}, "")
	script, err := os.ReadFile(st.runnerClaude)
	require.NoError(t, err)
	script = []byte(strings.Replace(string(script), "case \"$tag\" in\n", `case "$tag" in
  P3-STEP-ONE)
    git init -q . || exit 80
    printf 'forked repository bytes' > baseline-seed.txt
    git add baseline-seed.txt || exit 80
    git -c user.name=Baseline -c user.email=baseline@example.invalid commit -qm seed || exit 80 ;;
  P3-BRANCH-*)
    test "$(cat agent.log)" = step1 || exit 81
    test "$(git -c protocol.allow=never show HEAD:baseline-seed.txt)" = 'forked repository bytes' || exit 82
    touch "$gate/baseline-$tag.started"
    wait_for "$gate/baseline.release" ;;
esac
case "$tag" in
`, 1))
	require.NoError(t, os.WriteFile(st.runnerClaude, script, 0o700))
	t.Cleanup(func() { st.release(t, "baseline") })
	startWorkspaceRunner(t, st, "baseline-a", runneragent.OpAgent)
	startWorkspaceRunner(t, st, "baseline-b", runneragent.OpAgent)
	id, _, err := st.ds.eng.Trigger(adminCtxForLocalUser(t, st.ds), "p3-branches", nil, "normal")
	require.NoError(t, err)
	p3CancelRetryOnCleanup(t, st, id)
	st.awaitFile(t, "baseline-P3-BRANCH-A.started", 60*time.Second)
	st.awaitFile(t, "baseline-P3-BRANCH-B.started", 60*time.Second)
	run := groupRunOf(t, st.ds, id, "g")
	require.Len(t, run.Tasks, 2)
	for _, task := range run.Tasks {
		ref, ok, err := st.ds.mobility.Checkpoints.Latest(context.Background(), task.ChildInstanceID)
		require.NoError(t, err)
		require.True(t, ok)
		dst := filepath.Join(t.TempDir(), "branch")
		require.NoError(t, st.ds.mobility.Checkpoints.Restore(context.Background(), ref, dst))
		data, err := os.ReadFile(filepath.Join(dst, "agent.log"))
		require.NoError(t, err)
		assert.Equal(t, "step1\n", string(data), "the child baseline includes its parent's committed files")
		cmd := exec.Command("git", "-c", "protocol.allow=never", "-C", dst, "show", "HEAD:baseline-seed.txt")
		cmd.Env = append(os.Environ(), "GIT_NO_LAZY_FETCH=1")
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", out)
		assert.Equal(t, "forked repository bytes", string(out), "restored Git objects contain the parent's original committed bytes")
	}
	st.release(t, "baseline")
	p3RequireCompleted(t, st.ds, id, 90*time.Second)
	out := p3Output(t, st.ds, id, "two")
	assert.Contains(t, out, "branch-a.txt", "the actual remote branch bytes reach the gather")
	assert.Contains(t, out, "branch-b.txt")
	assert.Contains(t, out, "step1,step2,")
}

func TestPhase3E2E_BaselineFailurePreventsRemoteOffer(t *testing.T) {
	st := bootP3Stack(t, map[string]p3Workflow{"p3-adopt": {manifest: p3AdoptManifest, files: p3Files(nil)}}, "")
	startWorkspaceRunner(t, st, "baseline-failure", runneragent.OpAgent)
	// Make the configured artifact root unwritable even when tests run as root:
	// an ordinary file cannot contain run directories. Keep the actual store.
	root := st.ds.cfg.Runners.CheckpointDir
	require.NoError(t, os.MkdirAll(filepath.Dir(root), 0o700))
	require.NoError(t, os.RemoveAll(root))
	require.NoError(t, os.WriteFile(root, []byte("checkpoint disk unavailable"), 0o600))
	id, _, err := st.ds.eng.Trigger(adminCtxForLocalUser(t, st.ds), "p3-adopt", nil, "normal")
	require.NoError(t, err)
	p3CancelRetryOnCleanup(t, st, id)
	require.Eventually(t, func() bool {
		i, err := st.ds.instanceRepo.Get(context.Background(), id)
		return err == nil && i.State == instance.StateFailed
	}, 30*time.Second, 20*time.Millisecond)
	i, err := st.ds.instanceRepo.Get(context.Background(), id)
	require.NoError(t, err)
	require.NotNil(t, i.FailedNodeID)
	assert.Equal(t, "hold", *i.FailedNodeID)
	jobs, err := st.ds.runners.ledger.ListByRun(context.Background(), id)
	require.NoError(t, err)
	assert.Empty(t, jobs, "no intent or remote offer is created after failed bootstrap")
	assert.Zero(t, st.tagCount(t, "P3-HOLD"), "no native process accepts the unprepared workspace")
	var checkpoints int
	require.NoError(t, st.ds.db.QueryRow(`SELECT COUNT(*) FROM workspace_checkpoints WHERE run_id = ?`, id.String()).Scan(&checkpoints))
	assert.Zero(t, checkpoints)
	assert.Empty(t, rrStrings(t, st.ds, `SELECT a.job_id FROM runner_job_attempts a JOIN runner_jobs j ON j.id = a.job_id WHERE j.run_id = ?`, id.String()), "no runner reservation is made")
}
