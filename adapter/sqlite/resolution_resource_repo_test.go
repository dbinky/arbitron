package sqlite

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/arbitron/arbitron/adapter/checkpoint"
	adaptgit "github.com/arbitron/arbitron/adapter/git"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/runner"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testResolution(attempt int) engine.ResolutionResource {
	id := engine.GroupResolutionIdentity{GroupRunID: uuid.MustParse("11111111-2222-3333-4444-555555555555"), MergeIndex: 1, Attempt: attempt, TaskKey: "b", Open: true}
	rid := engine.ResolutionResourceID(id)
	return engine.ResolutionResource{ID: rid, Identity: id, SourceDir: "/ws/.group-backing/x-gather-1", WorkDir: filepath.Join("/ws/.runner-resources/resolutions", rid.String())}
}

func committedAt(r engine.ResolutionResource, v int) engine.WorkspaceCompletion {
	return engine.WorkspaceCompletion{Ref: r.ID.String() + "@" + strconv.Itoa(v) + ":ab", Resource: engine.ResourceFenceRef{Key: engine.ResolutionResourceKey(r.ID), Owner: "builtin", Generation: 1, Token: uuid.New()}}
}

// Exercise the coordinator through real Git, immutable checkpoints and shared
// SQLite claims; the committed baseline, not mutable private files, feeds staging.
func TestResolutionResources_RealStoresRestoreAndSerializeClosure(t *testing.T) {
	db := setupTestDB(t)
	ctx := context.Background()
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	area, err := adaptgit.NewWorkingArea(root, adaptgit.WithPortableGit(checkpoint.MaterializePortableGit))
	require.NoError(t, err)
	parent := filepath.Join(root, "instances", uuid.NewString())
	require.NoError(t, os.MkdirAll(parent, 0o700))
	const baseline = "committed gather baseline\n"
	require.NoError(t, os.WriteFile(filepath.Join(parent, "c.txt"), []byte(baseline), 0o600))
	groupID := uuid.New()
	snapshot, err := area.SnapshotParent(ctx, groupID, parent)
	require.NoError(t, err)
	gather, err := area.BeginGather(ctx, snapshot, uuid.New(), parent)
	require.NoError(t, err)
	store := checkpoint.NewStore(t.TempDir(), checkpoint.WithCatalog(NewCheckpointCatalogRepo(db.DB)))
	leases := NewResourceLeaseRepo(db.DB, "resolution-test-boot")
	deps := runner.ResolutionResourceDeps{Git: area, Registry: NewResolutionResourceRepo(db.DB), Checkpoints: store, Resources: leases, Root: root}
	port, err := runner.NewResolutionResources(deps)
	require.NoError(t, err)
	identity := engine.GroupResolutionIdentity{GroupRunID: groupID, MergeIndex: 1, Attempt: 1, TaskKey: "b", Open: true}
	res, err := port.PrepareResolution(ctx, identity, gather.StagingDir)
	require.NoError(t, err)
	ref, ok, err := store.Latest(ctx, res.ID)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, os.WriteFile(filepath.Join(res.WorkDir, "c.txt"), []byte("uncommitted private edit"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(gather.StagingDir, "c.txt"), []byte("uncommitted staging edit"), 0o600))
	claim, err := leases.Claim(ctx, engine.ResolutionResourceKey(res.ID), "turn", runner.BuiltInRunnerID)
	require.NoError(t, err)
	// A separate repo/coordinator shares the same durable claim, not a local lock.
	deps.Registry = NewResolutionResourceRepo(db.DB)
	deps.Resources = NewResourceLeaseRepo(db.DB, "resolution-test-boot")
	restarted, err := runner.NewResolutionResources(deps)
	require.NoError(t, err)
	require.ErrorIs(t, restarted.CloseResolution(ctx, res.ID), runner.ErrResourceBusy)
	completion := engine.WorkspaceCompletion{Ref: ref.String(), Resource: claim}
	require.ErrorIs(t, restarted.MaterializeResolution(ctx, res, completion), runner.ErrResourceBusy)
	require.NoError(t, leases.Release(ctx, claim))
	require.NoError(t, restarted.MaterializeResolution(ctx, res, completion))
	got, err := os.ReadFile(filepath.Join(gather.StagingDir, "c.txt"))
	require.NoError(t, err)
	assert.Equal(t, baseline, string(got), "SINK: exact immutable committed bytes reach gather staging")
	got, err = os.ReadFile(filepath.Join(parent, "c.txt"))
	require.NoError(t, err)
	assert.Equal(t, baseline, string(got), "parent is untouched")
	materialized, err := NewResolutionResourceRepo(db.DB).MaterializedRef(ctx, res.ID)
	require.NoError(t, err)
	assert.Equal(t, ref.String(), materialized, "SINK: durable materialization receipt")
	require.NoError(t, restarted.CloseResolution(ctx, res.ID))
	require.NoError(t, os.WriteFile(filepath.Join(gather.StagingDir, "c.txt"), []byte("new attempt staging"), 0o600))
	require.ErrorIs(t, port.MaterializeResolution(ctx, res, completion), runner.ErrResolutionClosed)
	got, err = os.ReadFile(filepath.Join(gather.StagingDir, "c.txt"))
	require.NoError(t, err)
	assert.Equal(t, "new attempt staging", string(got), "closed attempt cannot overwrite staging")
}

func TestResolutionResourceRepo_GetReportsDurableClosedState(t *testing.T) {
	db := setupTestDB(t)
	ctx := context.Background()
	r := testResolution(1)
	require.NoError(t, NewResolutionResourceRepo(db.DB).EnsureResolution(ctx, r))
	require.NoError(t, NewResolutionResourceRepo(db.DB).CloseResolution(ctx, r.ID))
	got, err := NewResolutionResourceRepo(db.DB).GetResolution(ctx, r.ID)
	require.NoError(t, err)
	assert.False(t, got.Identity.Open, "another repository instance sees the close")
	want := r
	want.Identity.Open = false
	assert.Equal(t, want, got, "everything else is unchanged")
	require.ErrorIs(t, NewResolutionResourceRepo(db.DB).EnsureResolution(ctx, r), runner.ErrResolutionClosed)
}

func TestResolutionResourceRepo_EnsureAndGetRoundTrip(t *testing.T) {
	db := setupTestDB(t)
	repo := NewResolutionResourceRepo(db.DB)
	r := testResolution(1)
	require.NoError(t, repo.EnsureResolution(context.Background(), r))
	got, err := NewResolutionResourceRepo(db.DB).GetResolution(context.Background(), r.ID)
	require.NoError(t, err)
	assert.Equal(t, r, got, "identity, trusted source dir and canonical workdir persist")
	ref, err := repo.MaterializedRef(context.Background(), r.ID)
	require.NoError(t, err)
	assert.Empty(t, ref, "nothing materialized yet")
}

func TestResolutionResourceRepo_IdempotentEnsureAndMaterialize(t *testing.T) {
	db := setupTestDB(t)
	ctx := context.Background()
	repo := NewResolutionResourceRepo(db.DB)
	r := testResolution(1)
	require.NoError(t, repo.EnsureResolution(ctx, r))
	require.NoError(t, repo.EnsureResolution(ctx, r), "a retried prepare is idempotent")
	c := committedAt(r, 2)
	require.NoError(t, repo.MarkMaterialized(ctx, r.ID, c))
	require.NoError(t, repo.MarkMaterialized(ctx, r.ID, c), "a retried materialization is idempotent")
	ref, err := repo.MaterializedRef(ctx, r.ID)
	require.NoError(t, err)
	assert.Equal(t, c.Ref, ref)
}

func TestResolutionResourceRepo_RejectsChangedIdentityOrDirs(t *testing.T) {
	db := setupTestDB(t)
	ctx := context.Background()
	repo := NewResolutionResourceRepo(db.DB)
	r := testResolution(1)
	require.NoError(t, repo.EnsureResolution(ctx, r))
	moved := r
	moved.SourceDir = "/ws/parent"
	require.ErrorIs(t, repo.EnsureResolution(ctx, moved), runner.ErrResolutionResourceConflict, "no client may change the source dir")
	forged := r
	forged.ID = uuid.New()
	require.Error(t, repo.EnsureResolution(ctx, forged), "an id not derived from the identity is rejected")
	got, err := repo.GetResolution(ctx, r.ID)
	require.NoError(t, err)
	assert.Equal(t, r, got, "the stored resource is unchanged")
}

func TestResolutionResourceRepo_DatabaseErrorsPropagate(t *testing.T) {
	db := setupTestDB(t)
	repo := NewResolutionResourceRepo(db.DB)
	_, err := repo.GetResolution(context.Background(), uuid.New())
	require.ErrorIs(t, err, instance.ErrNotFound)
	require.NoError(t, db.DB.Close())
	require.Error(t, repo.EnsureResolution(context.Background(), testResolution(1)))
	_, err = repo.GetResolution(context.Background(), testResolution(1).ID)
	require.Error(t, err)
	assert.NotErrorIs(t, err, instance.ErrNotFound, "a closed DB is not reported as a missing row")
}

func TestResolutionResourceRepo_ClosedAttemptRefusesMaterializationAndNewAttemptIsDistinct(t *testing.T) {
	db := setupTestDB(t)
	ctx := context.Background()
	repo := NewResolutionResourceRepo(db.DB)
	old, next := testResolution(1), testResolution(2)
	require.NoError(t, repo.EnsureResolution(ctx, old))
	require.NoError(t, repo.CloseResolution(ctx, old.ID))
	require.NoError(t, repo.CloseResolution(ctx, old.ID), "close is idempotent")
	require.ErrorIs(t, repo.MarkMaterialized(ctx, old.ID, committedAt(old, 2)), runner.ErrResolutionClosed)
	ref, err := repo.MaterializedRef(ctx, old.ID)
	require.NoError(t, err)
	assert.Empty(t, ref)
	require.NoError(t, repo.EnsureResolution(ctx, next))
	require.NoError(t, repo.MarkMaterialized(ctx, next.ID, committedAt(next, 2)), "the next attempt is its own open resource")
	require.ErrorIs(t, repo.MarkMaterialized(ctx, uuid.New(), committedAt(next, 2)), instance.ErrNotFound)
}
