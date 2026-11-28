package runner_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/runner"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type rrGit struct {
	exports, imports [][2]string
	importErr        error
}

func (g *rrGit) ExportResolution(_ context.Context, src, dst string) error {
	g.exports = append(g.exports, [2]string{src, dst})
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return err
	}
	b, err := os.ReadFile(filepath.Join(src, "c.txt"))
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dst, "c.txt"), b, 0o600)
}
func (g *rrGit) ImportResolution(_ context.Context, src, staging string) error {
	g.imports = append(g.imports, [2]string{src, staging})
	if g.importErr != nil {
		return g.importErr
	}
	b, err := os.ReadFile(filepath.Join(src, "c.txt"))
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(staging, "c.txt"), b, 0o600)
}

type rrRegistry struct {
	rows   map[uuid.UUID]engine.ResolutionResource
	refs   map[uuid.UUID]string
	closed map[uuid.UUID]bool
}

func newRRRegistry() *rrRegistry {
	return &rrRegistry{rows: map[uuid.UUID]engine.ResolutionResource{}, refs: map[uuid.UUID]string{}, closed: map[uuid.UUID]bool{}}
}
func (r *rrRegistry) EnsureResolution(_ context.Context, res engine.ResolutionResource) error {
	if old, ok := r.rows[res.ID]; ok && old != res {
		return runner.ErrResolutionResourceConflict
	}
	r.rows[res.ID] = res
	return nil
}
func (r *rrRegistry) GetResolution(_ context.Context, id uuid.UUID) (engine.ResolutionResource, error) {
	res, ok := r.rows[id]
	if !ok {
		return res, instance.ErrNotFound
	}
	res.Identity.Open = !r.closed[id]
	return res, nil
}
func (r *rrRegistry) MarkMaterialized(_ context.Context, id uuid.UUID, c engine.WorkspaceCompletion) error {
	if r.closed[id] {
		return runner.ErrResolutionClosed
	}
	r.refs[id] = c.Ref
	return nil
}
func (r *rrRegistry) MaterializedRef(_ context.Context, id uuid.UUID) (string, error) {
	return r.refs[id], nil
}
func (r *rrRegistry) CloseResolution(_ context.Context, id uuid.UUID) error {
	r.closed[id] = true
	return nil
}

// Only the three checkpoint operations used by the coordinator are implemented.
type rrCheckpoints struct {
	runner.CheckpointStore
	latest            map[uuid.UUID]runner.CheckpointRef
	content           map[runner.CheckpointRef]string
	commits, restores []string
}

func (c *rrCheckpoints) Commit(_ context.Context, runID uuid.UUID, src string) (runner.CheckpointRef, runner.Manifest, error) {
	c.commits = append(c.commits, src)
	b, err := os.ReadFile(filepath.Join(src, "c.txt"))
	if err != nil {
		return runner.CheckpointRef{}, runner.Manifest{}, err
	}
	ref := runner.CheckpointRef{RunID: runID, Version: 1, ManifestHash: fmt.Sprintf("%064d", 1)}
	c.latest[runID], c.content[ref] = ref, string(b)
	return ref, runner.Manifest{}, nil
}
func (c *rrCheckpoints) Latest(_ context.Context, runID uuid.UUID) (runner.CheckpointRef, bool, error) {
	ref, ok := c.latest[runID]
	return ref, ok, nil
}
func (c *rrCheckpoints) Restore(_ context.Context, ref runner.CheckpointRef, dst string) error {
	c.restores = append(c.restores, dst)
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return err
	}
	content, ok := c.content[ref]
	if !ok {
		return runner.ErrCheckpointNotFound
	}
	return os.WriteFile(filepath.Join(dst, "c.txt"), []byte(content), 0o600)
}

type rrLeases struct {
	runner.ResourceLeaseStore
	claims   []string
	released int
	claimErr error
	onClaim  func(holder string)
}

func (l *rrLeases) Claim(_ context.Context, key, holder string, owner runner.RunnerID) (engine.ResourceFenceRef, error) {
	if l.claimErr != nil {
		return engine.ResourceFenceRef{}, l.claimErr
	}
	if l.onClaim != nil {
		l.onClaim(holder)
	}
	l.claims = append(l.claims, key+"|"+holder+"|"+string(owner))
	return engine.ResourceFenceRef{Key: key, Owner: string(owner), Generation: 1, Token: uuid.New()}, nil
}
func (l *rrLeases) Release(context.Context, engine.ResourceFenceRef) error { l.released++; return nil }

type rrFixture struct {
	git           *rrGit
	reg           *rrRegistry
	ckpts         *rrCheckpoints
	leases        *rrLeases
	port          engine.ResolutionResourcePort
	root, staging string
	identity      engine.GroupResolutionIdentity
}

func newRRFixture(t *testing.T) *rrFixture {
	t.Helper()
	f := &rrFixture{git: &rrGit{}, reg: newRRRegistry(), leases: &rrLeases{}, ckpts: &rrCheckpoints{latest: map[uuid.UUID]runner.CheckpointRef{}, content: map[runner.CheckpointRef]string{}}}
	f.root = t.TempDir()
	f.staging = filepath.Join(t.TempDir(), "x-gather-1")
	require.NoError(t, os.MkdirAll(f.staging, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(f.staging, "c.txt"), []byte("CONFLICTED"), 0o600))
	f.identity = engine.GroupResolutionIdentity{GroupRunID: uuid.New(), MergeIndex: 1, Attempt: 1, TaskKey: "b", Open: true}
	port, err := runner.NewResolutionResources(runner.ResolutionResourceDeps{Git: f.git, Registry: f.reg, Checkpoints: f.ckpts, Resources: f.leases, Root: f.root})
	require.NoError(t, err)
	f.port = port
	return f
}

// commitTurn simulates the turn transaction promoting version 2.
func (f *rrFixture) commitTurn(res engine.ResolutionResource, content string) engine.WorkspaceCompletion {
	ref := runner.CheckpointRef{RunID: res.ID, Version: 2, ManifestHash: fmt.Sprintf("%064d", 2)}
	f.ckpts.latest[res.ID], f.ckpts.content[ref] = ref, content
	return engine.WorkspaceCompletion{Ref: ref.String(), Resource: engine.ResourceFenceRef{Key: engine.ResolutionResourceKey(res.ID)}}
}

func TestResolutionResources_PrepareExportsRegistersAndBootstrapsBaseline(t *testing.T) {
	f := newRRFixture(t)
	res, err := f.port.PrepareResolution(context.Background(), f.identity, f.staging)
	require.NoError(t, err)
	assert.Equal(t, engine.ResolutionResourceID(f.identity), res.ID)
	assert.Equal(t, filepath.Join(f.root, ".runner-resources", "resolutions", res.ID.String()), res.WorkDir)
	assert.Equal(t, f.staging, res.SourceDir)
	assert.Equal(t, [][2]string{{f.staging, res.WorkDir}}, f.git.exports)
	assert.Equal(t, []string{res.WorkDir}, f.ckpts.commits, "baseline comes from the private copy, never parent/task")
	assert.Equal(t, res, f.reg.rows[res.ID])
	again, err := f.port.PrepareResolution(context.Background(), f.identity, f.staging)
	require.NoError(t, err)
	assert.Equal(t, res, again)
	assert.Len(t, f.git.exports, 1, "an existing committed baseline is reused")
	assert.Len(t, f.ckpts.commits, 1)
}
func TestResolutionResources_MaterializeRestoresCommittedIntoStagingOnce(t *testing.T) {
	f := newRRFixture(t)
	ctx := context.Background()
	res, err := f.port.PrepareResolution(ctx, f.identity, f.staging)
	require.NoError(t, err)
	committed := f.commitTurn(res, "RESOLVED REMOTELY")
	require.NoError(t, f.port.MaterializeResolution(ctx, res, committed))
	b, err := os.ReadFile(filepath.Join(f.staging, "c.txt"))
	require.NoError(t, err)
	assert.Equal(t, "RESOLVED REMOTELY", string(b))
	assert.Equal(t, committed.Ref, f.reg.refs[res.ID])
	assert.Equal(t, []string{engine.ResolutionResourceKey(res.ID) + "|materialize|builtin"}, f.leases.claims)
	assert.Equal(t, 1, f.leases.released)
	require.NoError(t, f.port.MaterializeResolution(ctx, res, committed))
	assert.Len(t, f.git.imports, 1)
}
func TestResolutionResources_RefusesUncommittedOrForeignRef(t *testing.T) {
	f := newRRFixture(t)
	ctx := context.Background()
	res, err := f.port.PrepareResolution(ctx, f.identity, f.staging)
	require.NoError(t, err)
	committed := f.commitTurn(res, "RESOLVED")
	stale := runner.CheckpointRef{RunID: res.ID, Version: 1, ManifestHash: fmt.Sprintf("%064d", 1)}
	for name, c := range map[string]engine.WorkspaceCompletion{
		"older than committed": {Ref: stale.String(), Resource: committed.Resource},
		"another resource":     {Ref: runner.CheckpointRef{RunID: uuid.New(), Version: 2, ManifestHash: fmt.Sprintf("%064d", 2)}.String(), Resource: committed.Resource},
		"wrong resource key":   {Ref: committed.Ref, Resource: engine.ResourceFenceRef{Key: "run:" + res.ID.String()}},
		"unparsable ref":       {Ref: "latest", Resource: committed.Resource},
	} {
		require.Error(t, f.port.MaterializeResolution(ctx, res, c), name)
	}
	forged := res
	forged.SourceDir = "/ws/parent"
	require.ErrorIs(t, f.port.MaterializeResolution(ctx, forged, committed), runner.ErrResolutionResourceConflict)
	assert.Empty(t, f.git.imports)
	assert.Empty(t, f.reg.refs)
}
func TestResolutionResources_ImportFailureLeavesItUnmaterializedAndRetries(t *testing.T) {
	f := newRRFixture(t)
	ctx := context.Background()
	res, err := f.port.PrepareResolution(ctx, f.identity, f.staging)
	require.NoError(t, err)
	committed := f.commitTurn(res, "RESOLVED")
	f.git.importErr = errors.New("disk full")
	require.Error(t, f.port.MaterializeResolution(ctx, res, committed))
	assert.Empty(t, f.reg.refs[res.ID])
	assert.Equal(t, 1, f.leases.released)
	f.git.importErr = nil
	require.NoError(t, f.port.MaterializeResolution(ctx, res, committed))
	assert.Equal(t, committed.Ref, f.reg.refs[res.ID])
	f.leases.claimErr = errors.New("resource busy")
	committed2 := f.commitTurn(res, "AGAIN")
	committed2.Ref = runner.CheckpointRef{RunID: res.ID, Version: 2, ManifestHash: fmt.Sprintf("%064d", 2)}.String()
	f.reg.refs[res.ID] = ""
	require.Error(t, f.port.MaterializeResolution(ctx, res, committed2))
}
func TestResolutionResources_RestoreOnlyIntoTheResourceAndClosedFencesMaterialization(t *testing.T) {
	f := newRRFixture(t)
	ctx := context.Background()
	res, err := f.port.PrepareResolution(ctx, f.identity, f.staging)
	require.NoError(t, err)
	for _, dir := range []string{f.staging, "/ws/parent", filepath.Join(f.root, "other")} {
		require.Error(t, f.port.RestoreBuiltIn(ctx, res.ID, dir), "never restore into %s", dir)
	}
	require.NoError(t, f.port.RestoreBuiltIn(ctx, res.ID, res.WorkDir))
	assert.Equal(t, []string{res.WorkDir}, f.ckpts.restores)
	committed := f.commitTurn(res, "LATE")
	require.NoError(t, f.port.CloseResolution(ctx, res.ID))
	require.ErrorIs(t, f.port.MaterializeResolution(ctx, res, committed), runner.ErrResolutionClosed)
	b, _ := os.ReadFile(filepath.Join(f.staging, "c.txt"))
	assert.Equal(t, "CONFLICTED", string(b))
	assert.Empty(t, f.git.imports)
	assert.Empty(t, f.reg.refs[res.ID])
	assert.Equal(t, []string{engine.ResolutionResourceKey(res.ID) + "|close|builtin"}, f.leases.claims)
	_, err = f.port.PrepareResolution(ctx, f.identity, f.staging)
	assert.ErrorIs(t, err, runner.ErrResolutionClosed)
}
func TestResolutionResources_CloseSerializesWithMaterialization(t *testing.T) {
	f := newRRFixture(t)
	ctx := context.Background()
	res, err := f.port.PrepareResolution(ctx, f.identity, f.staging)
	require.NoError(t, err)
	committed := f.commitTurn(res, "LATE")
	f.leases.claimErr = runner.ErrResourceBusy
	require.ErrorIs(t, f.port.CloseResolution(ctx, res.ID), runner.ErrResourceBusy)
	assert.False(t, f.reg.closed[res.ID])
	f.leases.claimErr = nil
	f.leases.onClaim = func(holder string) {
		if holder == "materialize" {
			f.reg.closed[res.ID] = true
		}
	}
	require.ErrorIs(t, f.port.MaterializeResolution(ctx, res, committed), runner.ErrResolutionClosed)
	assert.Empty(t, f.git.imports)
	assert.Equal(t, 1, f.leases.released)
}
func TestNewResolutionResources_RequiresEveryCollaborator(t *testing.T) {
	f := newRRFixture(t)
	for name, d := range map[string]runner.ResolutionResourceDeps{
		"git":      {Registry: f.reg, Checkpoints: f.ckpts, Resources: f.leases, Root: f.root},
		"registry": {Git: f.git, Checkpoints: f.ckpts, Resources: f.leases, Root: f.root},
		"ckpts":    {Git: f.git, Registry: f.reg, Resources: f.leases, Root: f.root},
		"leases":   {Git: f.git, Registry: f.reg, Checkpoints: f.ckpts, Root: f.root},
		"root":     {Git: f.git, Registry: f.reg, Checkpoints: f.ckpts, Resources: f.leases, Root: "relative"},
	} {
		_, err := runner.NewResolutionResources(d)
		assert.Error(t, err, name)
	}
}
