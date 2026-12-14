package engine_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/instance"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type recordingInterrupter struct {
	mu  sync.Mutex
	ids []uuid.UUID
}

func (r *recordingInterrupter) InterruptTurn(id uuid.UUID) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ids = append(r.ids, id)
}

func (r *recordingInterrupter) calls() []uuid.UUID {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]uuid.UUID(nil), r.ids...)
}

// A committed cancel of a waiting run reaches the turn interrupter (G-37).
func TestEngine_CancelWaiting_InterruptsTurn(t *testing.T) {
	f := newTestFixtures()
	eng := buildTimerEngine(t, f, &mockTimerScheduler{})
	rec := &recordingInterrupter{}
	eng.SetTurnInterrupter(rec)
	f.workflowRepo.add(timerWorkflow("60"))
	id, _, err := eng.Trigger(context.Background(), "timer-ops-wf", nil, "normal")
	require.NoError(t, err)
	waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateWaiting)

	require.NoError(t, eng.Cancel(bgAdmin(), id))
	assert.Contains(t, rec.calls(), id)
}

// Owner decision G-37: pause lets an in-flight turn finish and record its
// reply, as pause does for agent steps (the deploy drain relies on it), so a
// committed pause never reaches the turn interrupter.
func TestEngine_PauseWaiting_DoesNotInterruptTurn(t *testing.T) {
	f := newTestFixtures()
	eng := buildTimerEngine(t, f, &mockTimerScheduler{})
	rec := &recordingInterrupter{}
	eng.SetTurnInterrupter(rec)
	f.workflowRepo.add(timerWorkflow("60"))
	id, _, err := eng.Trigger(context.Background(), "timer-ops-wf", nil, "normal")
	require.NoError(t, err)
	waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateWaiting)

	require.NoError(t, eng.Pause(bgAdmin(), id))
	waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StatePaused)
	assert.Empty(t, rec.calls())
}

// A refused lifecycle action must not interrupt the turn.
func TestEngine_RefusedPause_DoesNotInterruptTurn(t *testing.T) {
	f := newTestFixtures()
	eng := buildTimerEngine(t, f, &mockTimerScheduler{})
	rec := &recordingInterrupter{}
	eng.SetTurnInterrupter(rec)
	f.workflowRepo.add(timerWorkflow("60"))
	id, _, err := eng.Trigger(context.Background(), "timer-ops-wf", nil, "normal")
	require.NoError(t, err)
	waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateWaiting)
	require.NoError(t, eng.Cancel(bgAdmin(), id))
	before := len(rec.calls())

	require.ErrorIs(t, eng.Pause(bgAdmin(), id), instance.ErrNotRunning)
	assert.Len(t, rec.calls(), before)
}
