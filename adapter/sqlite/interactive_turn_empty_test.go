package sqlite

import (
	"context"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestInteractiveTurnRepo_EmptyReplyAndOutput(t *testing.T) {
	repo, db := newTurnRepo(t)
	ctx := context.Background()
	id := seedInstance(t, db, localUserID(t), "waiting")
	for _, output := range []map[string]any{nil, {}} {
		turn := pendingTurn(id, secondNow())
		require.NoError(t, repo.Create(ctx, turn))
		reply, done := "", secondNow()
		turn.Status, turn.Reply, turn.SessionCompleted, turn.Output, turn.CompletedAt = instance.TurnCompleted, &reply, true, output, &done
		require.NoError(t, repo.Complete(ctx, turn))
		got, err := repo.Get(ctx, id, turn.ID)
		require.NoError(t, err)
		require.NotNil(t, got.Reply)
		assert.Equal(t, "", *got.Reply)
		assert.Equal(t, output, got.Output)
		assert.Equal(t, instance.TurnCompleted, got.Status)
		assert.True(t, got.SessionCompleted)
	}
}
