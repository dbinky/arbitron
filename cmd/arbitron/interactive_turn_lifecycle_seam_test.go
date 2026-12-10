package main

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// lostInterrupt stands in for an interrupt that loses the race with a turn
// already past its last cancellation check, isolating the completion guard.
type lostInterrupt struct{}

func (lostInterrupt) InterruptTurn(uuid.UUID) {}

// Paired seam 1 (Area 1 turns ↔ Area 4 lifecycle): an accepted turn whose
// provider completes the session after an operator cancelled or paused the
// run must not move that run back to queued (which the queue manager would
// then admit and walk to the downstream sink). The interrupt is disabled here
// so the late completion actually reaches the conditional wait completer.
func TestInteractiveTurnLifecycleSeam_LateSessionCompletionCannotReviveRun(t *testing.T) {
	for _, tc := range []struct {
		action string
		want   instance.State
	}{
		{"cancel", instance.StateCancelled},
		{"pause", instance.StatePaused},
	} {
		t.Run(tc.action, func(t *testing.T) {
			s := bootTurnE2EWorkflow(t, turnDownstreamManifest)
			s.ds.eng.SetTurnInterrupter(lostInterrupt{})
			ctx := adminCtxForLocalUser(t, s.ds)
			rows, err := s.ds.nodeExecRepo.ListByInstance(ctx, s.id)
			require.NoError(t, err)
			require.Len(t, rows, 1)
			nonce, ok := rows[0].LLMConversation[engine.ConversationKeyNonce].(string)
			require.True(t, ok)
			preTurn := rows[0]
			s.up.set("block", fmt.Sprintf(`<arbitron:result:%s>{"summary":"late"}</arbitron:result:%s>`, nonce, nonce))

			turnID := s.accept(t, "finish late")
			s.up.waitEntered(t)

			resp, body := turnHTTP(t, http.MethodPost, s.base+"/api/v1/instances/"+s.id.String()+"/"+tc.action, "")
			require.Less(t, resp.StatusCode, 300, "lifecycle %s accepted: %s", tc.action, body)
			inst, err := s.ds.instanceRepo.Get(ctx, s.id)
			require.NoError(t, err)
			require.Equal(t, tc.want, inst.State)

			s.up.unblock()
			res := waitTurnTerminal(t, s, turnID)
			require.Equal(t, string(instance.TurnFailed), res, "a refused late completion is stored as a failed turn, never a success")
			code, body := s.turn(t, turnID)
			require.Equal(t, http.StatusOK, code, string(body))
			assert.Contains(t, string(body), `"code":"NOT_INTERACTIVE_WAIT"`)

			// Give a revived run time to be admitted and walked downstream.
			require.Never(t, func() bool {
				got, err := s.ds.instanceRepo.Get(ctx, s.id)
				return err != nil || got.State != tc.want
			}, 2*time.Second, 50*time.Millisecond, "late completion moved the %s run out of %s", tc.action, tc.want)
			got, err := s.ds.instanceRepo.Get(ctx, s.id)
			require.NoError(t, err)
			assert.Nil(t, got.Variables["observed"], "downstream sink must not run")
			assert.Nil(t, got.Variables["work"], "late completion must not write the session output into the %s run", tc.action)

			// The session record is the sink an operator reads after resume:
			// the refused turn's output and history must not be stored there.
			after, err := s.ds.nodeExecRepo.ListByInstance(ctx, s.id)
			require.NoError(t, err)
			require.Len(t, after, 1)
			assert.Nil(t, after[0].Output, "the refused session output must not be persisted on the node execution")
			assert.Equal(t, preTurn.LLMConversation, after[0].LLMConversation, "the pre-turn history must be intact")
			assert.NotContains(t, fmt.Sprint(after[0].LLMConversation), "late")
		})
	}
}

// A paused run that refused a late completion, once resumed, must behave as if
// that turn never happened: history shows no late reply, and ending the session
// yields the pre-turn (empty) output that downstream nodes then consume — never
// the output the operator was told was refused.
func TestInteractiveTurnLifecycleSeam_RefusedLateCompletionDoesNotSurviveResume(t *testing.T) {
	s := bootTurnE2EWorkflow(t, turnDownstreamManifest)
	s.ds.eng.SetTurnInterrupter(lostInterrupt{})
	ctx := adminCtxForLocalUser(t, s.ds)
	rows, err := s.ds.nodeExecRepo.ListByInstance(ctx, s.id)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	preTurn := rows[0]
	nonce, ok := preTurn.LLMConversation[engine.ConversationKeyNonce].(string)
	require.True(t, ok)
	s.up.set("block", fmt.Sprintf(`<arbitron:result:%s>{"summary":"late"}</arbitron:result:%s>`, nonce, nonce))

	turnID := s.accept(t, "finish late")
	s.up.waitEntered(t)
	resp, body := turnHTTP(t, http.MethodPost, s.base+"/api/v1/instances/"+s.id.String()+"/pause", "")
	require.Less(t, resp.StatusCode, 300, "pause accepted: %s", body)
	s.up.unblock()
	require.Equal(t, string(instance.TurnFailed), waitTurnTerminal(t, s, turnID))

	resp, body = turnHTTP(t, http.MethodPost, s.base+"/api/v1/instances/"+s.id.String()+"/resume", "")
	require.Less(t, resp.StatusCode, 300, "resume accepted: %s", body)
	require.Eventually(t, func() bool {
		got, err := s.ds.instanceRepo.Get(ctx, s.id)
		return err == nil && got.State == instance.StateWaiting
	}, 10*time.Second, 25*time.Millisecond, "a resumed interactive run waits at its session again")

	code, history := turnHTTP(t, http.MethodGet, s.base+"/api/v1/instances/"+s.id.String()+"/interact/history", "")
	require.Less(t, code.StatusCode, 300, string(history))
	assert.NotContains(t, string(history), "late", "history must not show the refused reply")

	resp, body = turnHTTP(t, http.MethodPost, s.base+"/api/v1/instances/"+s.id.String()+"/interact/end", "")
	require.Less(t, resp.StatusCode, 300, "end session accepted: %s", body)
	assert.NotContains(t, string(body), "late", "EndSession must not return the refused output")

	final := waitTerminal(t, s.ds, s.id)
	assert.NotEqual(t, "late", final.Variables["observed"], "downstream must not consume the refused output")
	assert.NotEqual(t, map[string]any{"summary": "late"}, final.Variables["work"])
	after, err := s.ds.nodeExecRepo.ListByInstance(ctx, s.id)
	require.NoError(t, err)
	for _, row := range after {
		assert.NotEqual(t, map[string]any{"summary": "late"}, row.Output, "node %s stored the refused output", row.NodeID)
	}
	_ = preTurn
}

func waitTurnTerminal(t *testing.T, s *turnE2EStack, turnID uuid.UUID) string {
	t.Helper()
	var status string
	require.Eventually(t, func() bool {
		turn, err := s.ds.turnRepo.Get(adminCtxForLocalUser(t, s.ds), s.id, turnID)
		if err != nil {
			return false
		}
		status = string(turn.Status)
		return turn.Status != instance.TurnPending
	}, 20*time.Second, 50*time.Millisecond, "turn %s never left pending", turnID)
	return status
}

// Paired seam 1, turn-runner direction: a committed REST cancel must reach an
// accepted turn whose provider never answers. The turn is durably failed
// TURN_INTERRUPTED promptly (the upstream is never released), the run stays
// cancelled, and the session's node execution is not written. Pause is the
// opposite (owner decision G-37): see
// TestInteractiveTurnLifecycleSeam_PauseLetsHeldTurnFinish.
func TestInteractiveTurnLifecycleSeam_CancelInterruptsHeldTurn(t *testing.T) {
	for _, tc := range []struct {
		action string
		want   instance.State
	}{
		{"cancel", instance.StateCancelled},
	} {
		t.Run(tc.action, func(t *testing.T) {
			s := bootTurnE2EWorkflow(t, turnDownstreamManifest)
			ctx := adminCtxForLocalUser(t, s.ds)
			before, err := s.ds.nodeExecRepo.ListByInstance(ctx, s.id)
			require.NoError(t, err)
			require.Len(t, before, 1)
			s.up.set("block", "late reply after "+tc.action)

			turnID := s.accept(t, "hold the provider")
			s.up.waitEntered(t)

			resp, body := turnHTTP(t, http.MethodPost, s.base+"/api/v1/instances/"+s.id.String()+"/"+tc.action, "")
			require.Less(t, resp.StatusCode, 300, "lifecycle %s accepted: %s", tc.action, body)

			var status string
			require.Eventually(t, func() bool {
				turn, err := s.ds.turnRepo.Get(ctx, s.id, turnID)
				if err != nil {
					return false
				}
				status = string(turn.Status)
				return turn.Status != instance.TurnPending
			}, 5*time.Second, 25*time.Millisecond, "%s did not interrupt the held turn; it stays pending until restart", tc.action)
			require.Equal(t, string(instance.TurnFailed), status)
			code, tb := s.turn(t, turnID)
			require.Equal(t, http.StatusOK, code, string(tb))
			assert.Contains(t, string(tb), `"code":"TURN_INTERRUPTED"`)

			// Releasing the upstream afterwards must not produce a late write.
			s.up.unblock()
			require.Never(t, func() bool {
				got, err := s.ds.instanceRepo.Get(ctx, s.id)
				return err != nil || got.State != tc.want
			}, time.Second, 50*time.Millisecond, "the %s run left %s", tc.action, tc.want)
			after, err := s.ds.nodeExecRepo.ListByInstance(ctx, s.id)
			require.NoError(t, err)
			require.Len(t, after, 1)
			assert.Equal(t, before[0].LLMConversation, after[0].LLMConversation, "interrupted turn wrote the session's conversation")
			assert.Equal(t, before[0].Output, after[0].Output, "interrupted turn wrote the session's output")
			got, err := s.ds.turnRepo.Get(ctx, s.id, turnID)
			require.NoError(t, err)
			assert.Equal(t, instance.TurnFailed, got.Status, "a released upstream must not overwrite the interrupted receipt")
		})
	}
}

// Owner decision G-37: a committed REST pause lets an accepted turn finish, the
// same as pause on agent steps (the deploy drain relies on it). The turn
// completes with the provider's reply, the reply is recorded in the session's
// conversation, and the run stays paused.
func TestInteractiveTurnLifecycleSeam_PauseLetsHeldTurnFinish(t *testing.T) {
	s := bootTurnE2EWorkflow(t, turnDownstreamManifest)
	ctx := adminCtxForLocalUser(t, s.ds)
	before, err := s.ds.nodeExecRepo.ListByInstance(ctx, s.id)
	require.NoError(t, err)
	require.Len(t, before, 1)
	const reply = "reply finished after pause"
	s.up.set("block", reply)

	turnID := s.accept(t, "hold the provider")
	s.up.waitEntered(t)

	resp, body := turnHTTP(t, http.MethodPost, s.base+"/api/v1/instances/"+s.id.String()+"/pause", "")
	require.Less(t, resp.StatusCode, 300, "pause accepted: %s", body)
	inst, err := s.ds.instanceRepo.Get(ctx, s.id)
	require.NoError(t, err)
	require.Equal(t, instance.StatePaused, inst.State)

	// The pause must not interrupt: the turn stays pending while the provider works.
	require.Never(t, func() bool {
		turn, err := s.ds.turnRepo.Get(ctx, s.id, turnID)
		return err != nil || turn.Status != instance.TurnPending
	}, 500*time.Millisecond, 25*time.Millisecond, "pause ended the held turn")

	s.up.unblock()
	require.Equal(t, string(instance.TurnCompleted), waitTurnTerminal(t, s, turnID))
	code, tb := s.turn(t, turnID)
	require.Equal(t, http.StatusOK, code, string(tb))
	assert.Contains(t, string(tb), reply)

	after, err := s.ds.nodeExecRepo.ListByInstance(ctx, s.id)
	require.NoError(t, err)
	require.Len(t, after, 1)
	assert.Contains(t, fmt.Sprint(after[0].LLMConversation), reply, "the finished turn's reply was not recorded")
	got, err := s.ds.instanceRepo.Get(ctx, s.id)
	require.NoError(t, err)
	assert.Equal(t, instance.StatePaused, got.State, "a finished turn must not move the paused run")
}
