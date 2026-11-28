// domain/runner/turn_stop_evidence_test.go
package runner_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/runner"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type seRegistry struct {
	runner.Registry
	runners map[runner.RunnerID]runner.Runner
}

func (r *seRegistry) GetRunner(_ context.Context, id runner.RunnerID) (runner.Runner, []runner.Source, error) {
	x, ok := r.runners[id]
	if !ok {
		return runner.Runner{}, nil, runner.ErrRunnerNotFound
	}
	return x, nil, nil
}

type sePresence struct{ connected, revoked map[runner.RunnerID]bool }

func (p sePresence) Connected(id runner.RunnerID) bool { return p.connected[id] }
func (p sePresence) Revoked(id runner.RunnerID) bool   { return p.revoked[id] }

type seLedger struct {
	runner.Ledger
	failed []runner.Fence
	err    error
}

func (l *seLedger) Fail(_ context.Context, f runner.Fence, _ runner.OutcomeClass) error {
	if l.err != nil {
		return l.err
	}
	l.failed = append(l.failed, f)
	return nil
}

type seStopper struct {
	stopped    []runner.Fence
	err        error
	beforeStop func(runner.Fence)
}

func (s *seStopper) StopAndWait(_ context.Context, f runner.Fence) error {
	if s.beforeStop != nil {
		s.beforeStop(f)
	}
	if s.err != nil {
		return s.err
	}
	s.stopped = append(s.stopped, f)
	return nil
}

func newSE(t *testing.T, now time.Time, runners map[runner.RunnerID]runner.Runner, p sePresence) (runner.TurnStopEvidence, *seLedger, *seStopper) {
	t.Helper()
	l, s := &seLedger{}, &seStopper{}
	ev, err := runner.NewTurnStopEvidence(runner.TurnStopEvidenceDeps{Registry: &seRegistry{runners: runners}, Presence: p,
		Ledger: l, Stopper: s, Grace: 3 * time.Minute, Started: now.Add(-5 * time.Minute), Clock: func() time.Time { return now }})
	require.NoError(t, err)
	return ev, l, s
}

func seJob(r runner.RunnerID, st runner.JobState, gen int64) runner.Job {
	return runner.Job{ID: uuid.New(), RunnerID: r, Generation: gen, State: st}
}

func TestTurnStopEvidence_ConfirmedLossFencesAndProves(t *testing.T) {
	now := time.Now()
	ev, ledger, _ := newSE(t, now, map[runner.RunnerID]runner.Runner{"mac-b": {ID: "mac-b", Liveness: runner.LivenessLost}}, sePresence{})
	live, done := seJob("mac-b", runner.JobRunning, 4), seJob("mac-b", runner.JobFailed, 3)
	proof, err := ev.CanReplayTurn(context.Background(), engine.TurnIntent{ID: uuid.New()}, []runner.Job{live, done})
	require.NoError(t, err)
	assert.Equal(t, []runner.Fence{live.Fence()}, ledger.failed, "the live owner is fenced before the proof is returned")
	assert.ElementsMatch(t, []engine.JobFenceRef{
		{JobID: live.ID, RunnerID: "mac-b", Generation: 4}, {JobID: done.ID, RunnerID: "mac-b", Generation: 3}}, proof.Jobs)
}

func TestTurnStopEvidence_RevokedOrRemovedRunnerIsConfirmedLoss(t *testing.T) {
	now := time.Now()
	ev, ledger, _ := newSE(t, now, map[runner.RunnerID]runner.Runner{"mac-b": {ID: "mac-b", Liveness: runner.LivenessOffline}},
		sePresence{revoked: map[runner.RunnerID]bool{"mac-b": true}})
	_, err := ev.CanReplayTurn(context.Background(), engine.TurnIntent{}, []runner.Job{seJob("mac-b", runner.JobRunning, 1), seJob("gone", runner.JobOffered, 1)})
	require.NoError(t, err)
	assert.Len(t, ledger.failed, 2)
}

func TestTurnStopEvidence_LiveOrUnconfirmedOwnerIsNotReady(t *testing.T) {
	now := time.Now()
	for name, tc := range map[string]struct {
		r runner.Runner
		p sePresence
	}{
		"connected":             {runner.Runner{ID: "mac-b", Liveness: runner.LivenessOnline}, sePresence{connected: map[runner.RunnerID]bool{"mac-b": true}}},
		"offline, not yet lost": {runner.Runner{ID: "mac-b", Liveness: runner.LivenessOffline}, sePresence{}},
		"suspect after a gap":   {runner.Runner{ID: "mac-b", Liveness: runner.LivenessSuspect}, sePresence{}},
	} {
		ev, ledger, _ := newSE(t, now, map[runner.RunnerID]runner.Runner{"mac-b": tc.r}, tc.p)
		_, err := ev.CanReplayTurn(context.Background(), engine.TurnIntent{}, []runner.Job{seJob("mac-b", runner.JobRunning, 1)})
		require.ErrorIs(t, err, runner.ErrTurnRecoveryNotReady, name)
		assert.Empty(t, ledger.failed, name)
	}
}

func TestTurnStopEvidence_LostBeforeRestartWaitsForReconnectGrace(t *testing.T) {
	now := time.Now()
	l, s := &seLedger{}, &seStopper{}
	ev, err := runner.NewTurnStopEvidence(runner.TurnStopEvidenceDeps{
		Registry: &seRegistry{runners: map[runner.RunnerID]runner.Runner{"mac-b": {ID: "mac-b", Liveness: runner.LivenessLost}}},
		Presence: sePresence{}, Ledger: l, Stopper: s, Grace: 3 * time.Minute, Started: now.Add(-time.Minute), Clock: func() time.Time { return now }})
	require.NoError(t, err)
	_, err = ev.CanReplayTurn(context.Background(), engine.TurnIntent{}, []runner.Job{seJob("mac-b", runner.JobRunning, 1)})
	require.ErrorIs(t, err, runner.ErrTurnRecoveryNotReady, "a persisted lost state may still reconnect within the restart grace")
	assert.Empty(t, l.failed)
}

func TestTurnStopEvidence_BuiltInRequiresStopAcknowledgement(t *testing.T) {
	now := time.Now()
	ev, ledger, stopper := newSE(t, now, nil, sePresence{})
	j := seJob(runner.BuiltInRunnerID, runner.JobRunning, 2)
	_, err := ev.CanReplayTurn(context.Background(), engine.TurnIntent{}, []runner.Job{j})
	require.NoError(t, err)
	assert.Equal(t, []runner.Fence{j.Fence()}, stopper.stopped)
	assert.Equal(t, []runner.Fence{j.Fence()}, ledger.failed)

	stopper.err = errors.New("descendant survived")
	ledger.failed = nil
	unconfirmed := seJob(runner.BuiltInRunnerID, runner.JobRunning, 3)
	proof, err := ev.CanReplayTurn(context.Background(), engine.TurnIntent{}, []runner.Job{unconfirmed})
	require.ErrorIs(t, err, runner.ErrTurnRecoveryNotReady, "same-directory reuse needs a stop acknowledgement")
	assert.Equal(t, []runner.Fence{unconfirmed.Fence()}, ledger.failed, "fence prevents relaunch even when stopping fails")
	assert.Empty(t, proof.Jobs, "no replay proof without confirmed stop")
}

func TestTurnStopEvidence_AlreadyFencedIsProofAndFailIsPropagated(t *testing.T) {
	now := time.Now()
	ev, ledger, _ := newSE(t, now, map[runner.RunnerID]runner.Runner{"mac-b": {ID: "mac-b", Liveness: runner.LivenessLost}}, sePresence{})
	ledger.err = runner.ErrFenced // fenced concurrently: still proven
	proof, err := ev.CanReplayTurn(context.Background(), engine.TurnIntent{}, []runner.Job{seJob("mac-b", runner.JobRunning, 1)})
	require.NoError(t, err)
	assert.Len(t, proof.Jobs, 1)
	ledger.err = errors.New("database is locked")
	_, err = ev.CanReplayTurn(context.Background(), engine.TurnIntent{}, []runner.Job{seJob("mac-b", runner.JobRunning, 1)})
	require.Error(t, err)
	assert.NotErrorIs(t, err, runner.ErrTurnRecoveryNotReady)
}

func TestTurnStopEvidence_BuiltInFencesBeforeStopAndRetriesUnconfirmedTerminalProcess(t *testing.T) {
	ev, ledger, stopper := newSE(t, time.Now(), nil, sePresence{})
	j := seJob(runner.BuiltInRunnerID, runner.JobRunning, 1)
	stopper.beforeStop = func(f runner.Fence) {
		assert.Equal(t, []runner.Fence{f}, ledger.failed, "the launch permit must already be fenced")
	}
	_, err := ev.CanReplayTurn(context.Background(), engine.TurnIntent{}, []runner.Job{j})
	require.NoError(t, err)
	stopper.beforeStop = nil
	stopper.stopped = nil
	j.State = runner.JobFailed
	stopper.err = errors.New("process still alive")
	proof, err := ev.CanReplayTurn(context.Background(), engine.TurnIntent{}, []runner.Job{j})
	require.ErrorIs(t, err, runner.ErrTurnRecoveryNotReady, "a terminal ledger row alone cannot prove local process exit")
	assert.Empty(t, proof.Jobs)
	stopper.err = nil
	_, err = ev.CanReplayTurn(context.Background(), engine.TurnIntent{}, []runner.Job{j})
	require.NoError(t, err)
	assert.Equal(t, []runner.Fence{j.Fence()}, stopper.stopped)
}

func TestNewTurnStopEvidence_RequiresDeps(t *testing.T) {
	_, err := runner.NewTurnStopEvidence(runner.TurnStopEvidenceDeps{})
	require.Error(t, err)
}
