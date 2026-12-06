package workflow_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/audit"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/workflow"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// groupCountingPublishers counts every PublicationOf lookup on top of the
// package's fake publication store, so a refused group write can be proven to
// have done no publication lookup.
type groupCountingPublishers struct {
	*fakePublishers
	mu                 sync.Mutex
	publicationOfCalls int
}

func (p *groupCountingPublishers) PublicationOf(ctx context.Context, name string) (workflow.Publication, bool, error) {
	p.mu.Lock()
	p.publicationOfCalls++
	p.mu.Unlock()
	return p.fakePublishers.PublicationOf(ctx, name)
}

func (p *groupCountingPublishers) calls() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.publicationOfCalls
}

// groupFenceFixture is one service composition for the group write-fence tests:
// Task 2's scripted fence and recording gate, a repository that counts loads and
// writes, a publication lookup that counts PublicationOf calls, and a recording
// audit store.
type groupFenceFixture struct {
	t      *testing.T
	owner  uuid.UUID
	tokenA uuid.UUID
	tokenB uuid.UUID

	store      *sgRepo
	pubs       *groupCountingPublishers
	gate       *recordingGate
	auditStore *recordingStore
	svc        *workflow.Service
	fence      *scriptedFence

	adminCtx  context.Context
	tokenACtx context.Context
	tokenBCtx context.Context
}

func newGroupFenceFixture(t *testing.T) *groupFenceFixture {
	t.Helper()
	store := newSGRepo()
	return newGroupFenceFixtureWith(t, store, store)
}

// newGroupFenceFixtureWith builds the fixture over repo. store is the same
// recording repository when repo is it, or its embedded base when repo is a
// wrapper such as the blocking read-once repository.
func newGroupFenceFixtureWith(t *testing.T, repo workflow.Repository, store *sgRepo) *groupFenceFixture {
	t.Helper()
	owner, tokenA, tokenB := uuid.New(), uuid.New(), uuid.New()
	pubs := &groupCountingPublishers{fakePublishers: newFakePublishers()}
	reg := &sgRegistry{fakeRegistry: newFakeRegistry()}
	svc := workflow.NewWorkflowService(repo, pubs)
	svc.SetRegistry(reg)
	svc.SetGroupCheckers(sgProfiles{"chatty": "chat", "agenty": "agent"}, newSGFiles())
	auditStore := &recordingStore{}
	svc.SetAudit(audit.NewService(auditStore))
	gate := &recordingGate{}
	svc.SetMutationGate(gate)
	return &groupFenceFixture{
		t: t, owner: owner, tokenA: tokenA, tokenB: tokenB,
		store: store, pubs: pubs, gate: gate, auditStore: auditStore,
		svc: svc, fence: &scriptedFence{},
		adminCtx:  fenceCtx(owner, true, uuid.Nil),
		tokenACtx: fenceCtx(owner, true, tokenA),
		tokenBCtx: fenceCtx(owner, true, tokenB),
	}
}

var groupFenceID = uuid.MustParse("00000000-0000-0000-0000-0000000000f1")

// groupFenceBranches is sgBranches with a fixed id, so two independently built
// fixtures store byte-identical manifests.
func groupFenceBranches(name string) *workflow.Workflow {
	wf := sgBranches(name)
	wf.ID = groupFenceID
	return wf
}

func (f *groupFenceFixture) seedPrivateGroup(name string) {
	f.store.seed(workflow.Private(f.owner), groupFenceBranches(name))
}

func (f *groupFenceFixture) seedSharedGroup(name string) {
	f.store.seed(workflow.Shared(), groupFenceBranches(name))
}

// groupCounts snapshots every observable the fence must leave untouched.
type groupCounts struct {
	loads      int
	writes     int
	pubCalls   int
	audit      int
	leases     int
	fenceReads int
}

func (f *groupFenceFixture) counts(name string) groupCounts {
	return groupCounts{
		loads:      f.store.loadCount(name),
		writes:     f.store.writeCount(),
		pubCalls:   f.pubs.calls(),
		audit:      len(f.auditStore.events),
		leases:     f.gate.leases,
		fenceReads: f.fence.readCount(),
	}
}

func (f *groupFenceFixture) assertNoGroupWrites(before, after groupCounts) {
	f.t.Helper()
	assert.Equal(f.t, before.writes, after.writes, "no repository write")
	assert.Equal(f.t, before.audit, after.audit, "no audit record")
}

func groupFenceUpsert() workflow.GroupUpsert {
	return workflow.GroupUpsert{
		NodeID:        "fanout",
		Label:         "Fan out",
		Description:   "revised",
		Entrypoint:    opsBool(true),
		Config:        opsBranchesCfg(workflow.GroupTask{Key: "a", Entry: "a1"}, workflow.GroupTask{Key: "b", Entry: "b1"}),
		SuccessTarget: "done",
		FailureTarget: "failed",
	}
}

func groupFenceUpsertCall(f *groupFenceFixture, ctx context.Context) (*workflow.GroupView, error) {
	return f.svc.UpsertGroup(ctx, "grouped", groupFenceUpsert())
}

func groupFenceDeleteCall(f *groupFenceFixture, ctx context.Context) (*workflow.GroupDeleteResult, error) {
	return f.svc.DeleteGroup(ctx, "grouped", "fanout")
}

type groupFenceOp struct {
	name string
	do   func(f *groupFenceFixture, ctx context.Context) error
}

func groupFenceOps() []groupFenceOp {
	return []groupFenceOp{
		{
			name: "UpsertGroup",
			do: func(f *groupFenceFixture, ctx context.Context) error {
				_, err := groupFenceUpsertCall(f, ctx)
				return err
			},
		},
		{
			name: "DeleteGroup",
			do: func(f *groupFenceFixture, ctx context.Context) error {
				_, err := groupFenceDeleteCall(f, ctx)
				return err
			},
		},
	}
}

func hasAuditAction(events []audit.Event, action string) bool {
	for _, ev := range events {
		if ev.Action == action {
			return true
		}
	}
	return false
}

func TestService_WriteFence_Groups(t *testing.T) {
	t.Run("refused before any load or write", func(t *testing.T) {
		callers := []struct {
			name string
			ctx  func(*groupFenceFixture) context.Context
		}{
			{"no token", func(f *groupFenceFixture) context.Context { return f.adminCtx }},
			{"token B", func(f *groupFenceFixture) context.Context { return f.tokenBCtx }},
		}
		for _, op := range groupFenceOps() {
			for _, caller := range callers {
				t.Run(op.name+"/"+caller.name, func(t *testing.T) {
					f := newGroupFenceFixture(t)
					f.seedPrivateGroup("grouped")
					f.auditStore.events = nil
					f.svc.SetWriteFence(f.fence)
					f.fence.set(true, f.tokenA)
					before := f.counts("grouped")

					require.ErrorIs(t, op.do(f, caller.ctx(f)), workflow.ErrWriteFenced)

					after := f.counts("grouped")
					assert.Equal(t, before.loads, after.loads, "no repository load")
					assert.Equal(t, before.pubCalls, after.pubCalls, "no publication lookup")
					f.assertNoGroupWrites(before, after)
					assert.Equal(t, before.leases, after.leases, "no mutation lease")
					assert.Equal(t, before.fenceReads+1, after.fenceReads, "one fence read")
				})
			}
		}
	})

	t.Run("refused whatever the target", func(t *testing.T) {
		cases := []struct {
			name  string
			setup func(*groupFenceFixture)
			do    func(*groupFenceFixture) error
		}{
			{
				name: "missing workflow on UpsertGroup",
				do: func(f *groupFenceFixture) error {
					_, err := f.svc.UpsertGroup(f.adminCtx, "missing", groupFenceUpsert())
					return err
				},
			},
			{
				name: "missing workflow on DeleteGroup",
				do: func(f *groupFenceFixture) error {
					_, err := f.svc.DeleteGroup(f.adminCtx, "missing", "fanout")
					return err
				},
			},
			{
				name:  "missing group on DeleteGroup",
				setup: func(f *groupFenceFixture) { f.seedPrivateGroup("grouped") },
				do: func(f *groupFenceFixture) error {
					_, err := f.svc.DeleteGroup(f.adminCtx, "grouped", "missing")
					return err
				},
			},
			{
				name:  "empty node id on UpsertGroup",
				setup: func(f *groupFenceFixture) { f.seedPrivateGroup("grouped") },
				do: func(f *groupFenceFixture) error {
					up := groupFenceUpsert()
					up.NodeID = ""
					_, err := f.svc.UpsertGroup(f.adminCtx, "grouped", up)
					return err
				},
			},
			{
				name:  "unknown continuation target on UpsertGroup",
				setup: func(f *groupFenceFixture) { f.seedPrivateGroup("grouped") },
				do: func(f *groupFenceFixture) error {
					up := groupFenceUpsert()
					up.FailureTarget = "nowhere"
					_, err := f.svc.UpsertGroup(f.adminCtx, "grouped", up)
					return err
				},
			},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				f := newGroupFenceFixture(t)
				if c.setup != nil {
					c.setup(f)
				}
				f.auditStore.events = nil
				f.svc.SetWriteFence(f.fence)
				f.fence.set(true, f.tokenA)
				before := f.counts("grouped")

				err := c.do(f)
				require.ErrorIs(t, err, workflow.ErrWriteFenced)
				require.NotErrorIs(t, err, workflow.ErrNotFound)
				require.NotErrorIs(t, err, workflow.ErrGroupNotFound)
				require.NotErrorIs(t, err, workflow.ErrGroupUpsertInvalid)

				after := f.counts("grouped")
				f.assertNoGroupWrites(before, after)
				assert.Equal(t, before.leases, after.leases, "no mutation lease")
				assert.Equal(t, before.fenceReads+1, after.fenceReads, "one fence read")
			})
		}
	})

	t.Run("no override audit while held", func(t *testing.T) {
		ops := []struct {
			name string
			do   func(f *groupFenceFixture) error
		}{
			{
				name: "UpsertGroup",
				do: func(f *groupFenceFixture) error {
					_, err := groupFenceUpsertCall(f, f.adminCtx)
					return err
				},
			},
			{
				name: "DeleteGroup",
				do: func(f *groupFenceFixture) error {
					_, err := groupFenceDeleteCall(f, f.adminCtx)
					return err
				},
			},
		}
		for _, op := range ops {
			t.Run(op.name+"/held", func(t *testing.T) {
				f := newGroupFenceFixture(t)
				f.seedSharedGroup("grouped")
				f.pubs.pub["grouped"] = workflow.Publication{
					Publisher:  uuid.New(),
					Visibility: workflow.VisibilityDepartment,
					Department: "other-department",
				}
				f.auditStore.events = nil
				f.svc.SetWriteFence(f.fence)
				f.fence.set(true, f.tokenA)

				require.ErrorIs(t, op.do(f), workflow.ErrWriteFenced)
				assert.Empty(t, f.auditStore.events, "a refused write records no admin.override")
			})
			t.Run(op.name+"/clear proves the fixture bites", func(t *testing.T) {
				f := newGroupFenceFixture(t)
				f.seedSharedGroup("grouped")
				f.pubs.pub["grouped"] = workflow.Publication{
					Publisher:  uuid.New(),
					Visibility: workflow.VisibilityDepartment,
					Department: "other-department",
				}
				f.auditStore.events = nil

				require.NoError(t, op.do(f))
				assert.True(t, hasAuditAction(f.auditStore.events, audit.ActionAdminOverride),
					"the unheld call records admin.override: %+v", f.auditStore.events)
			})
		}
	})

	t.Run("the named token keeps every existing error", func(t *testing.T) {
		cases := []struct {
			name  string
			setup func(*groupFenceFixture)
			do    func(*groupFenceFixture) error
			want  error
		}{
			{
				name: "missing workflow on UpsertGroup",
				do: func(f *groupFenceFixture) error {
					_, err := f.svc.UpsertGroup(f.tokenACtx, "missing", groupFenceUpsert())
					return err
				},
				want: workflow.ErrNotFound,
			},
			{
				name: "missing workflow on DeleteGroup",
				do: func(f *groupFenceFixture) error {
					_, err := f.svc.DeleteGroup(f.tokenACtx, "missing", "fanout")
					return err
				},
				want: workflow.ErrNotFound,
			},
			{
				name:  "missing group on DeleteGroup",
				setup: func(f *groupFenceFixture) { f.seedPrivateGroup("grouped") },
				do: func(f *groupFenceFixture) error {
					_, err := f.svc.DeleteGroup(f.tokenACtx, "grouped", "missing")
					return err
				},
				want: workflow.ErrGroupNotFound,
			},
			{
				name:  "empty node id on UpsertGroup",
				setup: func(f *groupFenceFixture) { f.seedPrivateGroup("grouped") },
				do: func(f *groupFenceFixture) error {
					up := groupFenceUpsert()
					up.NodeID = ""
					_, err := f.svc.UpsertGroup(f.tokenACtx, "grouped", up)
					return err
				},
				want: workflow.ErrGroupUpsertInvalid,
			},
			{
				name:  "unknown continuation target on UpsertGroup",
				setup: func(f *groupFenceFixture) { f.seedPrivateGroup("grouped") },
				do: func(f *groupFenceFixture) error {
					up := groupFenceUpsert()
					up.FailureTarget = "nowhere"
					_, err := f.svc.UpsertGroup(f.tokenACtx, "grouped", up)
					return err
				},
				want: workflow.ErrGroupUpsertInvalid,
			},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				f := newGroupFenceFixture(t)
				if c.setup != nil {
					c.setup(f)
				}
				f.svc.SetWriteFence(f.fence)
				f.fence.set(true, f.tokenA)

				err := c.do(f)
				require.ErrorIs(t, err, c.want)
				require.NotErrorIs(t, err, workflow.ErrWriteFenced)
				assert.Equal(t, 1, f.fence.readCount(), "one fence read")
			})
		}
	})

	t.Run("the named token gets the no-fence result and exactly one lease", func(t *testing.T) {
		t.Run("UpsertGroup", func(t *testing.T) {
			base := newGroupFenceFixture(t)
			base.seedPrivateGroup("grouped")
			baseView, baseErr := groupFenceUpsertCall(base, base.adminCtx)
			require.NoError(t, baseErr)

			held := newGroupFenceFixture(t)
			held.seedPrivateGroup("grouped")
			held.svc.SetWriteFence(held.fence)
			held.fence.set(true, held.tokenA)
			heldView, heldErr := groupFenceUpsertCall(held, held.tokenACtx)
			require.NoError(t, heldErr)

			assert.Equal(t, baseView, heldView, "the same group view as with no fence set")
			assert.Equal(t, base.store.raw(workflow.Private(base.owner), "grouped"),
				held.store.raw(workflow.Private(held.owner), "grouped"),
				"the same stored workflow as with no fence set")
			assert.Equal(t, 1, held.fence.readCount(), "one fence read")
			assert.Equal(t, 1, held.gate.leases, "one mutation lease")
			assert.Equal(t, base.gate.leases, held.gate.leases)
		})

		t.Run("DeleteGroup", func(t *testing.T) {
			base := newGroupFenceFixture(t)
			base.seedPrivateGroup("grouped")
			baseResult, baseErr := groupFenceDeleteCall(base, base.adminCtx)
			require.NoError(t, baseErr)

			held := newGroupFenceFixture(t)
			held.seedPrivateGroup("grouped")
			held.svc.SetWriteFence(held.fence)
			held.fence.set(true, held.tokenA)
			heldResult, heldErr := groupFenceDeleteCall(held, held.tokenACtx)
			require.NoError(t, heldErr)

			assert.Equal(t, baseResult, heldResult, "the same delete result as with no fence set")
			assert.Equal(t, base.store.raw(workflow.Private(base.owner), "grouped"),
				held.store.raw(workflow.Private(held.owner), "grouped"),
				"the same stored workflow as with no fence set")
			assert.Equal(t, 1, held.fence.readCount(), "one fence read")
			assert.Equal(t, 1, held.gate.leases, "one mutation lease")
			assert.Equal(t, base.gate.leases, held.gate.leases)
		})
	})

	t.Run("no identity while held", func(t *testing.T) {
		for _, op := range groupFenceOps() {
			t.Run(op.name, func(t *testing.T) {
				f := newGroupFenceFixture(t)
				f.seedPrivateGroup("grouped")
				f.auditStore.events = nil
				f.svc.SetWriteFence(f.fence)
				f.fence.set(true, f.tokenA)
				before := f.counts("grouped")

				err := op.do(f, context.Background())
				require.ErrorIs(t, err, identity.ErrUnauthenticated)

				after := f.counts("grouped")
				assert.Equal(t, before.loads, after.loads, "no repository load")
				f.assertNoGroupWrites(before, after)
				assert.Equal(t, before.leases, after.leases, "no mutation lease")
				assert.Equal(t, before.fenceReads, after.fenceReads, "no fence read")
			})
		}
	})

	t.Run("admission is read once", func(t *testing.T) {
		store := newSGRepo()
		blocking := &blockingGroupRepo{
			sgRepo:  store,
			entered: make(chan struct{}),
			release: make(chan struct{}),
		}
		f := newGroupFenceFixtureWith(t, blocking, store)
		f.seedPrivateGroup("grouped")
		f.svc.SetWriteFence(f.fence)
		f.fence.set(true, f.tokenA)

		done := make(chan error, 1)
		go func() {
			_, err := groupFenceUpsertCall(f, f.tokenACtx)
			done <- err
		}()

		select {
		case <-blocking.entered:
		case <-time.After(2 * time.Second):
			t.Fatal("the admitted write never reached the repository")
		}
		// The flag changes after admission. The admitted write must still finish.
		f.fence.set(true, uuid.Nil)
		close(blocking.release)

		select {
		case err := <-done:
			require.NoError(t, err)
		case <-time.After(2 * time.Second):
			t.Fatal("the admitted write did not complete")
		}
		assert.Equal(t, 1, f.fence.readCount(), "admission reads the fence exactly once")
	})
}

// blockingGroupRepo blocks one Update call between admission and the write, so
// a test can change the fence while an admitted group write is in flight.
type blockingGroupRepo struct {
	*sgRepo
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (r *blockingGroupRepo) Update(ctx context.Context, s workflow.Scope, name string, wf *workflow.Workflow) error {
	r.once.Do(func() { close(r.entered) })
	<-r.release
	return r.sgRepo.Update(ctx, s, name, wf)
}
