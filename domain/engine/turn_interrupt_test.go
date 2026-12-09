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

// Committed cancel and pause of a waiting run reach the turn interrupter.
func TestEngine_CancelPauseWaiting_InterruptsTurn(t *testing.T) {
	for _, action := range []string{"cancel", "pause"} {
		t.Run(action, func(t *testing.T) {
			f := newTestFixtures()
			eng := buildTimerEngine(t, f, &mockTimerScheduler{})
			rec := &recordingInterrupter{}
			eng.SetTurnInterrupter(rec)
			f.workflowRepo.add(timerWorkflow("60"))
			id, _, err := eng.Trigger(context.Background(), "timer-ops-wf", nil, "normal")
			require.NoError(t, err)
			waitForInstance(t, f.instanceRepo, id, 5*time.Second, instance.StateWaiting)

			if action == "cancel" {
				require.NoError(t, eng.Cancel(bgAdmin(), id))
			} else {
				require.NoError(t, eng.Pause(bgAdmin(), id))
			}
			assert.Contains(t, rec.calls(), id)
		})
	}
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
