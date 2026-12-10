package workflow_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/arbitron/arbitron/domain/workflow"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// backfillRepo augments the in-memory fakeRepo with the two things the held
// backfill must not do silently: it records every Update call (the manifest
// rewrite) and keeps the serialized bytes of every stored manifest, the way the
// filesystem store keeps workflow.json bytes.
type backfillRepo struct {
	*fakeRepo
	mu      sync.Mutex
	stored  map[string][]byte
	updates []string
}

func newBackfillRepo() *backfillRepo {
	return &backfillRepo{fakeRepo: newFakeRepo(), stored: map[string][]byte{}}
}

func backfillKey(s workflow.Scope, name string) string {
	return scopeKey(s) + "\x00" + name
}

func marshalWorkflow(w *workflow.Workflow) []byte {
	data, err := json.Marshal(w)
	if err != nil {
		panic(err) // test fixture: a Workflow always marshals
	}
	return data
}

// seed stores a manifest directly (bypassing the counters, as seeding does) and
// records its bytes as stored.
func (r *backfillRepo) seed(s workflow.Scope, name string, w *workflow.Workflow) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.fakeRepo.bucket(s)[name] = w
	r.stored[backfillKey(s, name)] = marshalWorkflow(w)
}

func (r *backfillRepo) Update(ctx context.Context, s workflow.Scope, name string, w *workflow.Workflow) error {
	r.mu.Lock()
	r.updates = append(r.updates, scopeKey(s)+"/"+name)
	r.mu.Unlock()
	if err := r.fakeRepo.Update(ctx, s, name, w); err != nil {
		return err
	}
	r.mu.Lock()
	r.stored[backfillKey(s, name)] = marshalWorkflow(w)
	r.mu.Unlock()
	return nil
}

func (r *backfillRepo) updateCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.updates)
}

func (r *backfillRepo) updateCountFor(name string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, u := range r.updates {
		if strings.HasSuffix(u, "/"+name) {
			n++
		}
	}
	return n
}

func (r *backfillRepo) manifestBytes(s workflow.Scope, name string) []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stored[backfillKey(s, name)]
}

func manifestID(t *testing.T, data []byte) uuid.UUID {
	t.Helper()
	var w workflow.Workflow
	require.NoError(t, json.Unmarshal(data, &w))
	return w.ID
}

// backfillFixture is one service composition for the held-backfill contract.
type backfillFixture struct {
	t     *testing.T
	owner uuid.UUID
	repo  *backfillRepo
	reg   *fakeRegistry
	fence *scriptedFence
	svc   *workflow.Service
	ctx   context.Context
}

func newBackfillFixture(t *testing.T) *backfillFixture {
	t.Helper()
	owner := uuid.New()
	repo := newBackfillRepo()
	reg := newFakeRegistry()
	svc := workflow.NewWorkflowService(repo, nil)
	svc.SetRegistry(reg)
	return &backfillFixture{
		t: t, owner: owner, repo: repo, reg: reg,
		fence: &scriptedFence{}, svc: svc,
		ctx: ctxWith(owner, false),
	}
}

// seedNoID seeds an id-less manifest in the owner's private scope and returns
// its stored bytes.
func (f *backfillFixture) seedNoID(name string) []byte {
	f.t.Helper()
	w := wf(name)
	w.ID = uuid.Nil
	f.repo.seed(workflow.Private(f.owner), name, w)
	return f.repo.manifestBytes(workflow.Private(f.owner), name)
}

// assertRegisteredRow asserts the registry holds one row for name with a
// non-nil id in the given scope and owner, and returns the id.
func (f *backfillFixture) assertRegisteredRow(scope workflow.Scope, name string) uuid.UUID {
	f.t.Helper()
	id, err := f.reg.ResolveID(f.ctx, name)
	require.NoError(f.t, err)
	require.NotEqual(f.t, uuid.Nil, id)
	entry, err := f.reg.Resolve(f.ctx, name)
	require.NoError(f.t, err)
	assert.Equal(f.t, scope.Kind, entry.Scope, "row scope")
	assert.Equal(f.t, scope.OwnerID, entry.OwnerID, "row owner")
	return id
}

// TestBackfillRegistry_Held pins the held backfill: while the write fence holds,
// an unregistered workflow still gets its registry row (the manifest's id when
// it has one, else a new one) but its manifest is not rewritten; the first clear
// start stores the registered id into a private manifest of the same scope and
// owner, and a shared manifest whose name already has a row is left as it is
// (decision 0045).
func TestBackfillRegistry_Held(t *testing.T) {
	t.Run("held, no id in the manifest: registers without rewriting", func(t *testing.T) {
		f := newBackfillFixture(t)
		before := f.seedNoID("p")
		f.svc.SetWriteFence(f.fence)
		f.fence.set(true, uuid.New())

		require.NoError(t, f.svc.BackfillRegistry(f.ctx))

		f.assertRegisteredRow(workflow.Private(f.owner), "p")
		assert.Zero(t, f.repo.updateCount(), "no manifest write while held")
		assert.Equal(t, before, f.repo.manifestBytes(workflow.Private(f.owner), "p"),
			"the stored manifest is byte-identical")

		loaded, err := f.svc.Load(f.ctx, "p")
		require.NoError(t, err)
		id, err := f.reg.ResolveID(f.ctx, "p")
		require.NoError(t, err)
		assert.Equal(t, id, loaded.ID, "a read adopts the registered id without writing")
	})

	t.Run("held, an id in the manifest: the row carries it", func(t *testing.T) {
		f := newBackfillFixture(t)
		mid := uuid.New()
		w := wf("p")
		w.ID = mid
		f.repo.seed(workflow.Private(f.owner), "p", w)
		before := f.repo.manifestBytes(workflow.Private(f.owner), "p")
		f.svc.SetWriteFence(f.fence)
		f.fence.set(true, uuid.New())

		require.NoError(t, f.svc.BackfillRegistry(f.ctx))

		id, err := f.reg.ResolveID(f.ctx, "p")
		require.NoError(t, err)
		assert.Equal(t, mid, id, "the row carries the manifest's id")
		assert.Zero(t, f.repo.updateCount(), "no manifest write while held")
		assert.Equal(t, before, f.repo.manifestBytes(workflow.Private(f.owner), "p"))
	})

	t.Run("held twice: no second row, no rewrite", func(t *testing.T) {
		f := newBackfillFixture(t)
		before := f.seedNoID("p")
		f.svc.SetWriteFence(f.fence)
		f.fence.set(true, uuid.New())

		require.NoError(t, f.svc.BackfillRegistry(f.ctx))
		id := f.assertRegisteredRow(workflow.Private(f.owner), "p")

		require.NoError(t, f.svc.BackfillRegistry(f.ctx))

		assert.Equal(t, 1, f.reg.count(), "no second row")
		id2, err := f.reg.ResolveID(f.ctx, "p")
		require.NoError(t, err)
		assert.Equal(t, id, id2, "the id is unchanged")
		assert.Zero(t, f.repo.updateCount(), "no manifest write on either held run")
		assert.Equal(t, before, f.repo.manifestBytes(workflow.Private(f.owner), "p"))
	})

	t.Run("held with a nil writer and held naming a token: the same result", func(t *testing.T) {
		for _, variant := range []struct {
			name  string
			token uuid.UUID
		}{
			{"nil writer", uuid.Nil},
			{"a named token", uuid.New()},
		} {
			t.Run(variant.name, func(t *testing.T) {
				f := newBackfillFixture(t)
				before := f.seedNoID("p")
				f.svc.SetWriteFence(f.fence)
				f.fence.set(true, variant.token)

				require.NoError(t, f.svc.BackfillRegistry(f.ctx))

				// The backfill has no caller token, so only the hold matters.
				f.assertRegisteredRow(workflow.Private(f.owner), "p")
				assert.Zero(t, f.repo.updateCount(), "no manifest write while held")
				assert.Equal(t, before, f.repo.manifestBytes(workflow.Private(f.owner), "p"))
			})
		}
	})

	t.Run("held then clear, a private-scope workflow", func(t *testing.T) {
		f := newBackfillFixture(t)
		before := f.seedNoID("p")
		f.svc.SetWriteFence(f.fence)
		f.fence.set(true, uuid.New())

		require.NoError(t, f.svc.BackfillRegistry(f.ctx))
		registered := f.assertRegisteredRow(workflow.Private(f.owner), "p")
		assert.Zero(t, f.repo.updateCount(), "no manifest write while held")
		assert.Equal(t, before, f.repo.manifestBytes(workflow.Private(f.owner), "p"))

		// A clear run finishes the held registration.
		f.fence.set(false, uuid.Nil)
		require.NoError(t, f.svc.BackfillRegistry(f.ctx))
		assert.Equal(t, 1, f.repo.updateCountFor("p"),
			"exactly one manifest write on the clear run")
		assert.Equal(t, registered, manifestID(t, f.repo.manifestBytes(workflow.Private(f.owner), "p")),
			"the stored manifest now carries the id the held run registered")
		assert.Equal(t, registered, f.repo.bucket(workflow.Private(f.owner))["p"].ID)

		// A third run rewrites nothing.
		require.NoError(t, f.svc.BackfillRegistry(f.ctx))
		assert.Equal(t, 1, f.repo.updateCountFor("p"), "a third run makes zero further writes")
	})

	t.Run("clear, a private manifest that already has a differing id", func(t *testing.T) {
		f := newBackfillFixture(t)
		mid, rid := uuid.New(), uuid.New()
		w := wf("p")
		w.ID = mid
		f.repo.seed(workflow.Private(f.owner), "p", w)
		before := f.repo.manifestBytes(workflow.Private(f.owner), "p")
		require.NoError(t, f.reg.Register(f.ctx, workflow.RegistryEntry{
			ID: rid, Name: "p", Scope: workflow.ScopePrivate, OwnerID: f.owner,
		}))
		f.svc.SetWriteFence(f.fence)
		f.fence.set(false, uuid.Nil)

		require.NoError(t, f.svc.BackfillRegistry(f.ctx))

		assert.Zero(t, f.repo.updateCountFor("p"), "a manifest that already has an id is never rewritten")
		assert.Equal(t, before, f.repo.manifestBytes(workflow.Private(f.owner), "p"),
			"the stored manifest is byte-identical")
		assert.Equal(t, mid, manifestID(t, f.repo.manifestBytes(workflow.Private(f.owner), "p")),
			"the manifest keeps its own id")
		id, err := f.reg.ResolveID(f.ctx, "p")
		require.NoError(t, err)
		assert.Equal(t, rid, id, "the row keeps its id")
	})

	t.Run("clear, the row belongs to another owner's private scope", func(t *testing.T) {
		f := newBackfillFixture(t)
		before := f.seedNoID("p")
		other, rid := uuid.New(), uuid.New()
		require.NoError(t, f.reg.Register(f.ctx, workflow.RegistryEntry{
			ID: rid, Name: "p", Scope: workflow.ScopePrivate, OwnerID: other,
		}))
		f.svc.SetWriteFence(f.fence)
		f.fence.set(false, uuid.Nil)

		require.NoError(t, f.svc.BackfillRegistry(f.ctx))

		assert.Zero(t, f.repo.updateCountFor("p"), "a row of another owner is left alone")
		assert.Equal(t, before, f.repo.manifestBytes(workflow.Private(f.owner), "p"))
		entry, err := f.reg.Resolve(f.ctx, "p")
		require.NoError(t, err)
		assert.Equal(t, other, entry.OwnerID, "the row is untouched")
		assert.Equal(t, rid, entry.ID)
	})

	t.Run("clear, a shared workflow whose name already has a row (decision 0045)", func(t *testing.T) {
		f := newBackfillFixture(t)
		w := wf("s")
		w.ID = uuid.Nil
		f.repo.seed(workflow.Shared(), "s", w)
		before := f.repo.manifestBytes(workflow.Shared(), "s")
		rid := uuid.New()
		require.NoError(t, f.reg.Register(f.ctx, workflow.RegistryEntry{
			ID: rid, Name: "s", Scope: workflow.ScopeShared, OwnerID: uuid.Nil,
		}))
		f.svc.SetWriteFence(f.fence)
		f.fence.set(false, uuid.Nil)

		require.NoError(t, f.svc.BackfillRegistry(f.ctx))

		assert.Zero(t, f.repo.updateCountFor("s"), "a shared manifest whose name has a row is left as it is")
		assert.Equal(t, before, f.repo.manifestBytes(workflow.Shared(), "s"),
			"the stored manifest is byte-identical")
		id, err := f.reg.ResolveID(f.ctx, "s")
		require.NoError(t, err)
		assert.Equal(t, rid, id, "the row keeps its id")
		loaded, err := f.svc.Load(f.ctx, "s")
		require.NoError(t, err)
		assert.Equal(t, rid, loaded.ID, "the workflow resolves by its registry row")
	})

	t.Run("held then clear, a shared workflow", func(t *testing.T) {
		f := newBackfillFixture(t)
		w := wf("s")
		w.ID = uuid.Nil
		f.repo.seed(workflow.Shared(), "s", w)
		before := f.repo.manifestBytes(workflow.Shared(), "s")
		f.svc.SetWriteFence(f.fence)
		f.fence.set(true, uuid.New())

		require.NoError(t, f.svc.BackfillRegistry(f.ctx))
		registered := f.assertRegisteredRow(workflow.Shared(), "s")
		assert.Zero(t, f.repo.updateCount(), "no manifest write while held")
		assert.Equal(t, before, f.repo.manifestBytes(workflow.Shared(), "s"))

		f.fence.set(false, uuid.Nil)
		require.NoError(t, f.svc.BackfillRegistry(f.ctx))

		assert.Zero(t, f.repo.updateCountFor("s"), "a shared manifest whose name has a row is left as it is")
		assert.Equal(t, before, f.repo.manifestBytes(workflow.Shared(), "s"),
			"the stored manifest is byte-identical")
		id, err := f.reg.ResolveID(f.ctx, "s")
		require.NoError(t, err)
		assert.Equal(t, registered, id, "the row still has the recorded id")
		loaded, err := f.svc.Load(f.ctx, "s")
		require.NoError(t, err)
		assert.Equal(t, registered, loaded.ID)
	})

	t.Run("live read: the fence is read before each manifest write", func(t *testing.T) {
		f := newBackfillFixture(t)
		first := f.seedNoID("w1")
		second := f.seedNoID("w2")
		f.svc.SetWriteFence(f.fence)
		// Not held for the first read, held from the second on.
		f.fence.set(true, uuid.Nil)
		f.fence.queue(fenceAnswer{held: false}, fenceAnswer{held: true})

		require.NoError(t, f.svc.BackfillRegistry(f.ctx))

		assert.Equal(t, 2, f.fence.readCount(), "one fence read per workflow that would write")
		assert.Equal(t, 1, f.repo.updateCount(), "exactly one manifest is rewritten")
		require.Len(t, f.repo.updates, 1)
		updated, untouched := "w1", "w2"
		if f.repo.updates[0] == scopeKey(workflow.Private(f.owner))+"/w2" {
			updated, untouched = "w2", "w1"
			first, second = second, first
		}
		idUpdated, err := f.reg.ResolveID(f.ctx, updated)
		require.NoError(t, err)
		assert.Equal(t, idUpdated, manifestID(t, f.repo.manifestBytes(workflow.Private(f.owner), updated)),
			"the first manifest is rewritten with its registered id")
		idUntouched, err := f.reg.ResolveID(f.ctx, untouched)
		require.NoError(t, err)
		assert.NotEqual(t, uuid.Nil, idUntouched, "the second workflow has a row")
		assert.Equal(t, second, f.repo.manifestBytes(workflow.Private(f.owner), untouched),
			"the second manifest is not rewritten")
	})
}

// flakyBackfillRepo makes one repository call fail while the matching error
// field is set, so a test can probe the held backfill's failing-dependency
// paths without changing what the counters and the stored bytes record.
type flakyBackfillRepo struct {
	*backfillRepo
	failLoad error
	failUpd  error
}

func (r *flakyBackfillRepo) Load(ctx context.Context, s workflow.Scope, name string) (*workflow.Workflow, error) {
	if r.failLoad != nil {
		return nil, r.failLoad
	}
	return r.backfillRepo.Load(ctx, s, name)
}

// recordUpdate records one attempted Update without performing it, so a
// deliberately failed persist is still counted as the attempt it was.
func (r *backfillRepo) recordUpdate(s workflow.Scope, name string) {
	r.mu.Lock()
	r.updates = append(r.updates, scopeKey(s)+"/"+name)
	r.mu.Unlock()
}

func (r *flakyBackfillRepo) Update(ctx context.Context, s workflow.Scope, name string, w *workflow.Workflow) error {
	if r.failUpd != nil {
		r.backfillRepo.recordUpdate(s, name)
		return r.failUpd
	}
	return r.backfillRepo.Update(ctx, s, name, w)
}

// TestBackfillRegistry_HeldFailurePaths pins the unhappy paths of the held
// backfill: every failing dependency (loading the manifest, resolving the
// name, registering the row, persisting the id) propagates as a wrapped error
// instead of being swallowed, none of the read-side failures reads the fence or
// rewrites a manifest, and the row a held start did register survives a
// failed clear-start persist and is finished by the next clear run.
func TestBackfillRegistry_HeldFailurePaths(t *testing.T) {
	newHeldSvc := func(repo workflow.Repository, reg *fakeRegistry, fence *scriptedFence) *workflow.Service {
		svc := workflow.NewWorkflowService(repo, nil)
		svc.SetRegistry(reg)
		svc.SetWriteFence(fence)
		return svc
	}

	t.Run("a repository load failure propagates without reading the fence", func(t *testing.T) {
		owner := uuid.New()
		repo := &flakyBackfillRepo{backfillRepo: newBackfillRepo(), failLoad: errors.New("disk unavailable")}
		repo.seed(workflow.Private(owner), "p", wf("p"))
		reg := newFakeRegistry()
		fence := &scriptedFence{}
		fence.set(true, uuid.Nil)
		svc := newHeldSvc(repo, reg, fence)

		err := svc.BackfillRegistry(ctxWith(owner, false))

		require.ErrorContains(t, err, "backfill: loading")
		require.ErrorIs(t, err, repo.failLoad)
		assert.Zero(t, repo.updateCount(), "a failing load writes no manifest")
		assert.Zero(t, fence.readCount(), "a failing load never reads the fence")
		assert.Zero(t, reg.count(), "a failing load registers no row")
	})

	t.Run("a registry resolve failure propagates without reading the fence", func(t *testing.T) {
		owner := uuid.New()
		repo := &flakyBackfillRepo{backfillRepo: newBackfillRepo()}
		before := func() []byte {
			w := wf("p")
			w.ID = uuid.Nil
			repo.seed(workflow.Private(owner), "p", w)
			return repo.manifestBytes(workflow.Private(owner), "p")
		}()
		reg := newFakeRegistry()
		reg.failResolve = errors.New("registry down")
		fence := &scriptedFence{}
		fence.set(true, uuid.Nil)
		svc := newHeldSvc(repo, reg, fence)

		err := svc.BackfillRegistry(ctxWith(owner, false))

		require.ErrorContains(t, err, "backfill: resolving")
		assert.Zero(t, repo.updateCount(), "a failing resolve writes no manifest")
		assert.Zero(t, fence.readCount(), "a failing resolve never reads the fence")
		assert.Equal(t, before, repo.manifestBytes(workflow.Private(owner), "p"),
			"the stored manifest is byte-identical")
	})

	t.Run("a register failure while held propagates", func(t *testing.T) {
		owner := uuid.New()
		repo := &flakyBackfillRepo{backfillRepo: newBackfillRepo()}
		before := func() []byte {
			w := wf("p")
			w.ID = uuid.Nil
			repo.seed(workflow.Private(owner), "p", w)
			return repo.manifestBytes(workflow.Private(owner), "p")
		}()
		reg := newFakeRegistry()
		reg.failReg = errors.New("register refused")
		fence := &scriptedFence{}
		fence.set(true, uuid.New())
		svc := newHeldSvc(repo, reg, fence)

		err := svc.BackfillRegistry(ctxWith(owner, false))

		require.ErrorContains(t, err, "backfill: registering")
		assert.Zero(t, reg.count(), "a failed register leaves no row")
		assert.Zero(t, repo.updateCount(), "a failed register writes no manifest")
		assert.Zero(t, fence.readCount(), "a failed register never reads the fence")
		assert.Equal(t, before, repo.manifestBytes(workflow.Private(owner), "p"),
			"the stored manifest is byte-identical")
	})

	t.Run("a failed clear-start persist keeps the row and the next run finishes it", func(t *testing.T) {
		owner := uuid.New()
		repo := &flakyBackfillRepo{backfillRepo: newBackfillRepo()}
		before := func() []byte {
			w := wf("p")
			w.ID = uuid.Nil
			repo.seed(workflow.Private(owner), "p", w)
			return repo.manifestBytes(workflow.Private(owner), "p")
		}()
		reg := newFakeRegistry()
		fence := &scriptedFence{}
		svc := newHeldSvc(repo, reg, fence)
		ctx := ctxWith(owner, false)

		// The held run registers the row without rewriting the manifest.
		fence.set(true, uuid.New())
		require.NoError(t, svc.BackfillRegistry(ctx))
		registered, err := reg.ResolveID(ctx, "p")
		require.NoError(t, err)
		require.NotEqual(t, uuid.Nil, registered)
		assert.Zero(t, repo.updateCount())

		// The clear run's manifest persist fails: the error propagates and the
		// row the held start registered survives with its id.
		fence.set(false, uuid.Nil)
		repo.failUpd = errors.New("write refused")
		err = svc.BackfillRegistry(ctx)
		require.ErrorContains(t, err, "backfill: persisting id")
		require.ErrorIs(t, err, repo.failUpd)
		assert.Equal(t, 1, repo.updateCountFor("p"), "exactly the failed persist was attempted")
		id, err := reg.ResolveID(ctx, "p")
		require.NoError(t, err)
		assert.Equal(t, registered, id, "the row survives the failed persist")
		assert.Equal(t, before, repo.manifestBytes(workflow.Private(owner), "p"),
			"the stored manifest is byte-identical after the failed persist")

		// The next clear run finishes the held registration.
		repo.failUpd = nil
		require.NoError(t, svc.BackfillRegistry(ctx))
		assert.Equal(t, 2, repo.updateCountFor("p"))
		assert.Equal(t, registered, manifestID(t, repo.manifestBytes(workflow.Private(owner), "p")),
			"the stored manifest now carries the id the held run registered")
	})
}
