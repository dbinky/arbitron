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

// Paired seam 1 (Area 1 turns ↔ Area 4 lifecycle): an accepted turn whose
// provider completes the session after an operator cancelled or paused the
// run must not move that run back to queued (which the queue manager would
// then admit and walk to the downstream sink).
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
			ctx := adminCtxForLocalUser(t, s.ds)
			rows, err := s.ds.nodeExecRepo.ListByInstance(ctx, s.id)
			require.NoError(t, err)
			require.Len(t, rows, 1)
			nonce, ok := rows[0].LLMConversation[engine.ConversationKeyNonce].(string)
			require.True(t, ok)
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
		})
	}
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
