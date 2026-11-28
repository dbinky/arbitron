package runner_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/runner"
)

func TestSessionBlobs_BoundsReplaceAndFence(t *testing.T) {
	b := runner.NewSessionBlobs(10, 15)
	f1 := runner.Fence{JobID: uuid.New(), RunnerID: "mac-a", Generation: 1}
	f2 := runner.Fence{JobID: uuid.New(), RunnerID: "mac-a", Generation: 1}

	require.NoError(t, b.Put(f1, []byte("0123456789")))
	assert.ErrorIs(t, b.Put(f2, []byte("01234567890")), runner.ErrSessionBlobTooLarge, "per-bundle cap")
	assert.ErrorIs(t, b.Put(f2, []byte("0123456")), runner.ErrSessionBlobsFull, "total cap")
	require.NoError(t, b.Put(f1, []byte("ab")), "replacing a fence's bytes frees the old ones")
	require.NoError(t, b.Put(f2, []byte("0123456")))

	got, ok := b.Get(f1)
	require.True(t, ok)
	assert.Equal(t, []byte("ab"), got)
	_, ok = b.Get(runner.Fence{JobID: f1.JobID, RunnerID: "mac-a", Generation: 2})
	assert.False(t, ok, "keyed by the full fence: another generation sees nothing")

	b.Delete(f1)
	_, ok = b.Get(f1)
	assert.False(t, ok)
	require.NoError(t, b.Put(f1, []byte("01234567")), "deleting frees capacity")
	assert.Panics(t, func() { runner.NewSessionBlobs(0, 10) })
	assert.Panics(t, func() { runner.NewSessionBlobs(20, 10) })
}

func TestSessionBlobs_MemorySealAndOpen(t *testing.T) {
	var _ runner.SessionStaging = (*runner.SessionBlobs)(nil)
	b := runner.NewSessionBlobs(64, 256)
	f := runner.Fence{JobID: uuid.New(), RunnerID: "mac-a", Generation: 1}
	require.NoError(t, b.Put(f, []byte("abc")))
	ref, err := b.Seal(f, engine.BundleChecksum([]byte("abc")), 3)
	require.NoError(t, err)
	got, err := b.Open(ref)
	require.NoError(t, err)
	assert.Equal(t, []byte("abc"), got)
	_, err = b.Seal(f, engine.BundleChecksum([]byte("abc")), 3)
	require.NoError(t, err, "idempotent")
}

// A session token requires the exact job fence and live resource claim, but
// pins no checkpoint base or bundle hash: the checksum travels with the upload.
func TestTransferTokens_IssueSessionDirection(t *testing.T) {
	ctx := context.Background()
	svc, _, _, _, _, pull := newTokenService(t) // P3 T7 test helper (domain/runner/transfer_test.go)
	scope := runner.TransferScope{Fence: pull.Fence, RunID: pull.RunID, Direction: runner.TransferSessionData, Resource: pull.Resource}
	tok, err := svc.Issue(ctx, scope, time.Minute)
	require.NoError(t, err)
	assert.Equal(t, "session", tok.Direction)
	assert.Equal(t, pull.Fence.JobID, tok.JobID)
	assert.Equal(t, pull.Resource, tok.Resource, "the exact live claim is carried, never a wildcard")

	withBase, withHash, maintenance, noClaim := scope, scope, scope, scope
	withBase.BaseRef = pull.BaseRef
	withHash.BundleHash = strings.Repeat("a", 64)
	maintenance.Fence = runner.Fence{RunnerID: pull.Fence.RunnerID}
	maintenance.MaintenanceOperationID = "op-1"
	noClaim.Resource = engine.ResourceFenceRef{}
	for name, bad := range map[string]runner.TransferScope{
		"pinned base": withBase, "pinned bundle hash": withHash, "maintenance operation": maintenance, "no resource claim": noClaim,
	} {
		_, err := svc.Issue(ctx, bad, time.Minute)
		assert.ErrorIs(t, err, runner.ErrTransferScope, name)
	}
}
