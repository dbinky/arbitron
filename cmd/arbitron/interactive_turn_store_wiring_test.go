package main

import (
	"context"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/instance"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The composed stack owns one turn store bound to its own database: a turn
// written through ds.turnRepo is the row read back from ds.db (the sink).
func TestInteractiveTurnStoreWiring_ComposedRepoWritesStackDatabase(t *testing.T) {
	ds, _ := bootGroupAuthoringStack(t)
	require.NotNil(t, ds.turnRepo, "initDomain must construct the interactive turn store")
	ctx := context.Background()

	instID := uuid.New()
	_, err := ds.db.ExecContext(ctx,
		`INSERT INTO instances (id, owner_id, workflow_name, workflow_snapshot, state) VALUES (?, ?, 'wf', '{}', 'waiting')`,
		instID.String(), localDefaultUser.String())
	require.NoError(t, err)

	turn := &instance.InteractiveTurn{
		ID: uuid.New(), InstanceID: instID, NodeID: "talk", NodeExecutionID: uuid.New(),
		Status: instance.TurnPending, CreatedAt: time.Now().UTC().Truncate(time.Second),
	}
	require.NoError(t, ds.turnRepo.Create(ctx, turn))

	var status, nodeID string
	require.NoError(t, ds.db.QueryRowContext(ctx,
		`SELECT status, node_id FROM interactive_turns WHERE id = ? AND instance_id = ?`,
		turn.ID.String(), instID.String()).Scan(&status, &nodeID))
	assert.Equal(t, "pending", status)
	assert.Equal(t, "talk", nodeID)
}
