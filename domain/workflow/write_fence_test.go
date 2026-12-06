package workflow_test

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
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

// fenceAnswer is one scripted FenceWriter answer.
type fenceAnswer struct {
	held  bool
	token uuid.UUID
}

// scriptedFence is the test double for workflow.WriteFence. It answers from a
// script (or the current answer once the script is empty) and counts every read.
type scriptedFence struct {
	mu      sync.Mutex
	script  []fenceAnswer
	current fenceAnswer
	reads   int
}

func (f *scriptedFence) FenceWriter(context.Context) (bool, uuid.UUID) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	if len(f.script) > 0 {
		a := f.script[0]
		f.script = f.script[1:]
		return a.held, a.token
	}
	return f.current.held, f.current.token
}

func (f *scriptedFence) set(held bool, token uuid.UUID) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.current = fenceAnswer{held: held, token: token}
	f.script = nil
}

func (f *scriptedFence) queue(answers ...fenceAnswer) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.script = append(f.script, answers...)
}

func (f *scriptedFence) readCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reads
}

func (f *scriptedFence) resetReads() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads = 0
}

// fenceRegistry counts the Registry's mutating calls.
type fenceRegistry struct {
	*fakeRegistry
	writes int
}

func (r *fenceRegistry) Register(ctx context.Context, e workflow.RegistryEntry) error {
	r.writes++
	return r.fakeRegistry.Register(ctx, e)
}

func (r *fenceRegistry) Rename(ctx context.Context, id uuid.UUID, newName string) error {
	r.writes++
	return r.fakeRegistry.Rename(ctx, id, newName)
}

func (r *fenceRegistry) SetArchived(ctx context.Context, id uuid.UUID, archived bool) error {
	r.writes++
	return r.fakeRegistry.SetArchived(ctx, id, archived)
}

func (r *fenceRegistry) SetOwner(ctx context.Context, id, owner uuid.UUID) error {
	r.writes++
	return r.fakeRegistry.SetOwner(ctx, id, owner)
}

func (r *fenceRegistry) Delete(ctx context.Context, id uuid.UUID) error {
	r.writes++
	return r.fakeRegistry.Delete(ctx, id)
}

// fencePublishers counts the PublishedStore's mutating calls.
type fencePublishers struct {
	*fakePublishers
	writes int
}

func (p *fencePublishers) Upsert(ctx context.Context, name string, publisher uuid.UUID, sourceName string, visibility workflow.Visibility, department string) error {
	p.writes++
	return p.fakePublishers.Upsert(ctx, name, publisher, sourceName, visibility, department)
}

func (p *fencePublishers) Delete(ctx context.Context, name string) error {
	p.writes++
	return p.fakePublishers.Delete(ctx, name)
}

func (p *fencePublishers) SetWorkflowID(ctx context.Context, name string, id uuid.UUID) error {
	p.writes++
	return p.fakePublishers.SetWorkflowID(ctx, name, id)
}

// fenceLib counts the LibraryStore's mutating calls.
type fenceLib struct {
	*fakeLibStore
	writes int
}

func (l *fenceLib) WriteFile(ctx context.Context, s workflow.Scope, rel string, content []byte) error {
	l.writes++
	return l.fakeLibStore.WriteFile(ctx, s, rel, content)
}

func (l *fenceLib) DeleteFile(ctx context.Context, s workflow.Scope, rel string) error {
	l.writes++
	return l.fakeLibStore.DeleteFile(ctx, s, rel)
}

// fenceFixture is one independent service composition. All random ids are
// normalised by snapshot(), so two fixtures built the same way compare equal.
type fenceFixture struct {
	t          *testing.T
	owner      uuid.UUID
	tokenA     uuid.UUID
	tokenB     uuid.UUID
	repo       *writeCountingRepo
	reg        *fenceRegistry
	pubs       *fencePublishers
	lib        *fenceLib
	auditStore *recordingStore
	gate       *recordingGate
	svc        *workflow.Service
	fence      *scriptedFence
	adminCtx   context.Context
	tokenACtx  context.Context
	tokenBCtx  context.Context
}

func newFenceFixture(t *testing.T) *fenceFixture {
	t.Helper()
	return newFenceFixtureWithRepo(t, newWriteCountingRepo())
}

func newFenceFixtureWithRepo(t *testing.T, base *writeCountingRepo) *fenceFixture {
	t.Helper()
	owner, tokenA, tokenB := uuid.New(), uuid.New(), uuid.New()
	repo := base
	reg := &fenceRegistry{fakeRegistry: newFakeRegistry()}
	pubs := &fencePublishers{fakePublishers: newFakePublishers()}
	lib := &fenceLib{fakeLibStore: newFakeLibStore()}
	store := &recordingStore{}
	gate := &recordingGate{}
	svc := workflow.NewWorkflowService(repo, pubs)
	svc.SetRegistry(reg)
	svc.SetActiveInstanceCounter(newFakeActiveCounter())
	svc.SetLibraryStore(lib)
	svc.SetAudit(audit.NewService(store))
	svc.SetMutationGate(gate)
	f := &fenceFixture{
		t: t, owner: owner, tokenA: tokenA, tokenB: tokenB,
		repo: repo, reg: reg, pubs: pubs, lib: lib, auditStore: store,
		gate: gate, svc: svc, fence: &scriptedFence{},
		adminCtx:  fenceCtx(owner, true, uuid.Nil),
		tokenACtx: fenceCtx(owner, true, tokenA),
		tokenBCtx: fenceCtx(owner, true, tokenB),
	}
	return f
}

func fenceCtx(user uuid.UUID, admin bool, tokenID uuid.UUID) context.Context {
	role := identity.RoleUser
	if admin {
		role = identity.RoleAdmin
	}
	return identity.WithIdentity(context.Background(), identity.Identity{
		UserID: user, Username: "u", Role: role, TokenID: tokenID,
	})
}

func (f *fenceFixture) seedAlpha() {
	f.t.Helper()
	require.NoError(f.t, f.svc.Create(f.adminCtx, "alpha", wf("alpha")))
}

func (f *fenceFixture) seedShared(name string) {
	f.repo.bucket(workflow.Shared())[name] = wf(name)
}

func (f *fenceFixture) publishAlphaAs(name string) {
	f.t.Helper()
	require.NoError(f.t, f.svc.Publish(f.adminCtx, "alpha", name, workflow.VisibilityPublic, ""))
}

func (f *fenceFixture) resetCounters() {
	f.repo.writes = 0
	f.reg.writes = 0
	f.pubs.writes = 0
	f.lib.writes = 0
	f.gate.leases = 0
	f.auditStore.events = nil
	f.fence.resetReads()
}

var fenceUUIDPattern = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)

// snapshot is a deterministic, id-normalised view of every store the service
// can write, plus the counters the gate and the doubles keep.
func (f *fenceFixture) snapshot() string {
	var b strings.Builder

	scopeKeys := make([]string, 0, len(f.repo.store))
	for k := range f.repo.store {
		scopeKeys = append(scopeKeys, k)
	}
	sort.Strings(scopeKeys)
	for _, sk := range scopeKeys {
		names := make([]string, 0, len(f.repo.store[sk]))
		for n := range f.repo.store[sk] {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			data, err := json.Marshal(f.repo.store[sk][n])
			require.NoError(f.t, err)
			fmt.Fprintf(&b, "repo %s %s %s\n", sk, n, data)
		}
	}

	libScopes := make([]string, 0, len(f.lib.files))
	libByScope := map[string]map[string][]byte{}
	for s, files := range f.lib.files {
		k := scopeKey(s)
		libScopes = append(libScopes, k)
		libByScope[k] = files
	}
	sort.Strings(libScopes)
	for _, sk := range libScopes {
		rels := make([]string, 0, len(libByScope[sk]))
		for rel := range libByScope[sk] {
			rels = append(rels, rel)
		}
		sort.Strings(rels)
		for _, rel := range rels {
			fmt.Fprintf(&b, "lib %s %s %q\n", sk, rel, libByScope[sk][rel])
		}
	}

	entries, err := f.reg.List(context.Background())
	require.NoError(f.t, err)
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Name != entries[j].Name {
			return entries[i].Name < entries[j].Name
		}
		return entries[i].ID.String() < entries[j].ID.String()
	})
	for _, e := range entries {
		fmt.Fprintf(&b, "registry %s %s %d %s %t\n", e.Name, e.ID, e.Scope, e.OwnerID, e.Archived)
	}

	pubNames := make([]string, 0, len(f.pubs.pub))
	for n := range f.pubs.pub {
		pubNames = append(pubNames, n)
	}
	sort.Strings(pubNames)
	for _, n := range pubNames {
		p := f.pubs.pub[n]
		fmt.Fprintf(&b, "publication %s %s %s %s %s %s\n", n, p.Revision, p.WorkflowID, p.Publisher, p.SourceName, p.Visibility)
	}
	linkedNames := make([]string, 0, len(f.pubs.workflowIDs))
	for n := range f.pubs.workflowIDs {
		linkedNames = append(linkedNames, n)
	}
	sort.Strings(linkedNames)
	for _, n := range linkedNames {
		fmt.Fprintf(&b, "publication-id %s %s\n", n, f.pubs.workflowIDs[n])
	}

	for _, ev := range f.auditStore.events {
		fmt.Fprintf(&b, "audit %s %s %s\n", ev.Action, ev.Target, ev.Detail)
	}

	fmt.Fprintf(&b, "counts repo=%d registry=%d publications=%d library=%d leases=%d\n",
		f.repo.writes, f.reg.writes, f.pubs.writes, f.lib.writes, f.gate.leases)

	return fenceUUIDPattern.ReplaceAllString(b.String(), "<uuid>")
}

type fenceOp struct {
	name  string
	admin bool
	setup func(f *fenceFixture)
	do    func(f *fenceFixture, ctx context.Context) error
}

var fenceNewOwner = uuid.MustParse("00000000-0000-0000-0000-00000000f001")

func fenceOps() []fenceOp {
	return []fenceOp{
		{
			name: "Create",
			do: func(f *fenceFixture, ctx context.Context) error {
				return f.svc.Create(ctx, "new-workflow", wf("new-workflow"))
			},
		},
		{
			name:  "Update",
			admin: false,
			setup: func(f *fenceFixture) { f.seedAlpha() },
			do: func(f *fenceFixture, ctx context.Context) error {
				return f.svc.Update(ctx, "alpha", &workflow.Workflow{Name: "alpha", Description: "updated", Author: "a"})
			},
		},
		{
			name:  "WriteFile",
			setup: func(f *fenceFixture) { f.seedAlpha() },
			do: func(f *fenceFixture, ctx context.Context) error {
				return f.svc.WriteFile(ctx, "alpha", "notes.md", []byte("hello"))
			},
		},
		{
			name:  "DeleteFile",
			setup: func(f *fenceFixture) { f.seedAlpha() },
			do: func(f *fenceFixture, ctx context.Context) error {
				return f.svc.DeleteFile(ctx, "alpha", "notes.md")
			},
		},
		{
			name:  "Delete",
			admin: true,
			setup: func(f *fenceFixture) { f.seedAlpha() },
			do: func(f *fenceFixture, ctx context.Context) error {
				return f.svc.Delete(ctx, "alpha")
			},
		},
		{
			name:  "Publish",
			setup: func(f *fenceFixture) { f.seedAlpha() },
			do: func(f *fenceFixture, ctx context.Context) error {
				return f.svc.Publish(ctx, "alpha", "alpha-shared", workflow.VisibilityPublic, "")
			},
		},
		{
			name: "SetVisibility",
			setup: func(f *fenceFixture) {
				f.seedAlpha()
				f.publishAlphaAs("alpha-pub")
			},
			do: func(f *fenceFixture, ctx context.Context) error {
				return f.svc.SetVisibility(ctx, "alpha-pub", workflow.VisibilityPublic, "")
			},
		},
		{
			name:  "Copy",
			setup: func(f *fenceFixture) { f.seedShared("shared-src") },
			do: func(f *fenceFixture, ctx context.Context) error {
				return f.svc.Copy(ctx, "shared-src", "copied")
			},
		},
		{
			name:  "Rename",
			admin: true,
			setup: func(f *fenceFixture) { f.seedAlpha() },
			do: func(f *fenceFixture, ctx context.Context) error {
				return f.svc.Rename(ctx, "alpha", "alpha-renamed")
			},
		},
		{
			name:  "Unpublish",
			admin: true,
			setup: func(f *fenceFixture) {
				f.seedAlpha()
				f.publishAlphaAs("alpha-pub")
			},
			do: func(f *fenceFixture, ctx context.Context) error {
				return f.svc.Unpublish(ctx, "alpha-pub")
			},
		},
		{
			name:  "Duplicate",
			admin: true,
			setup: func(f *fenceFixture) { f.seedAlpha() },
			do: func(f *fenceFixture, ctx context.Context) error {
				return f.svc.Duplicate(ctx, "alpha", "alpha-copy")
			},
		},
		{
			name:  "Archive",
			admin: true,
			setup: func(f *fenceFixture) { f.seedAlpha() },
			do: func(f *fenceFixture, ctx context.Context) error {
				return f.svc.Archive(ctx, "alpha")
			},
		},
		{
			name:  "Unarchive",
			admin: true,
			setup: func(f *fenceFixture) {
				f.seedAlpha()
				require.NoError(f.t, f.svc.Archive(f.adminCtx, "alpha"))
			},
			do: func(f *fenceFixture, ctx context.Context) error {
				return f.svc.Unarchive(ctx, "alpha")
			},
		},
		{
			name:  "TransferOwnership",
			admin: true,
			setup: func(f *fenceFixture) { f.seedAlpha() },
			do: func(f *fenceFixture, ctx context.Context) error {
				return f.svc.TransferOwnership(ctx, "alpha", fenceNewOwner)
			},
		},
		{
			name: "LibraryWrite private",
			do: func(f *fenceFixture, ctx context.Context) error {
				return f.svc.LibraryWrite(ctx, workflow.Private(f.owner), "lib.md", []byte("private"))
			},
		},
		{
			name: "LibraryDelete private",
			setup: func(f *fenceFixture) {
				f.lib.bucket(workflow.Private(f.owner))["lib.md"] = []byte("private")
			},
			do: func(f *fenceFixture, ctx context.Context) error {
				return f.svc.LibraryDelete(ctx, workflow.Private(f.owner), "lib.md")
			},
		},
		{
			name: "LibraryWrite shared",
			do: func(f *fenceFixture, ctx context.Context) error {
				return f.svc.LibraryWrite(ctx, workflow.Shared(), "shared.md", []byte("shared"))
			},
		},
		{
			name: "LibraryDelete shared",
			setup: func(f *fenceFixture) {
				f.lib.bucket(workflow.Shared())["shared.md"] = []byte("shared")
			},
			do: func(f *fenceFixture, ctx context.Context) error {
				return f.svc.LibraryDelete(ctx, workflow.Shared(), "shared.md")
			},
		},
	}
}

func (f *fenceFixture) assertNoWrites() {
	f.t.Helper()
	assert.Zero(f.t, f.repo.writes, "no repository write")
	assert.Zero(f.t, f.reg.writes, "no registry write")
	assert.Zero(f.t, f.pubs.writes, "no publication write")
	assert.Zero(f.t, f.lib.writes, "no library write")
	assert.Zero(f.t, f.gate.leases, "no mutation lease")
	assert.Empty(f.t, f.auditStore.events, "no audit record")
}

func TestService_WriteFence(t *testing.T) {
	ops := fenceOps()

	t.Run("held for A, an admin with no token is refused without writing", func(t *testing.T) {
		for _, op := range ops {
			t.Run(op.name, func(t *testing.T) {
				f := newFenceFixture(t)
				if op.setup != nil {
					op.setup(f)
				}
				f.resetCounters()
				f.svc.SetWriteFence(f.fence)
				f.fence.set(true, f.tokenA)

				err := op.do(f, f.adminCtx)
				require.ErrorIs(t, err, workflow.ErrWriteFenced)
				f.assertNoWrites()
				assert.Equal(t, 1, f.fence.readCount(), "one fence read")
			})
		}
	})

	t.Run("held for A, a caller with token B is refused", func(t *testing.T) {
		for _, op := range ops {
			t.Run(op.name, func(t *testing.T) {
				f := newFenceFixture(t)
				if op.setup != nil {
					op.setup(f)
				}
				f.resetCounters()
				f.svc.SetWriteFence(f.fence)
				f.fence.set(true, f.tokenA)

				require.ErrorIs(t, op.do(f, f.tokenBCtx), workflow.ErrWriteFenced)
				f.assertNoWrites()
				assert.Equal(t, 1, f.fence.readCount(), "one fence read")
			})
		}
	})

	t.Run("held with a nil writer refuses nil and token callers", func(t *testing.T) {
		for _, op := range ops {
			for _, caller := range []struct {
				name string
				ctx  func(*fenceFixture) context.Context
			}{
				{"nil token", func(f *fenceFixture) context.Context { return f.adminCtx }},
				{"token A", func(f *fenceFixture) context.Context { return f.tokenACtx }},
			} {
				t.Run(op.name+"/"+caller.name, func(t *testing.T) {
					f := newFenceFixture(t)
					if op.setup != nil {
						op.setup(f)
					}
					f.resetCounters()
					f.svc.SetWriteFence(f.fence)
					f.fence.set(true, uuid.Nil)

					require.ErrorIs(t, op.do(f, caller.ctx(f)), workflow.ErrWriteFenced)
					f.assertNoWrites()
					assert.Equal(t, 1, f.fence.readCount(), "one fence read")
				})
			}
		}
	})

	t.Run("the named token gets exactly the no-fence result and write", func(t *testing.T) {
		for _, op := range ops {
			t.Run(op.name, func(t *testing.T) {
				base := newFenceFixture(t)
				if op.setup != nil {
					op.setup(base)
				}
				base.resetCounters()
				baseErr := op.do(base, base.adminCtx)

				held := newFenceFixture(t)
				if op.setup != nil {
					op.setup(held)
				}
				held.resetCounters()
				held.svc.SetWriteFence(held.fence)
				held.fence.set(true, held.tokenA)
				heldErr := op.do(held, held.tokenACtx)

				if baseErr == nil {
					require.NoError(t, heldErr)
				} else {
					require.Error(t, heldErr)
					assert.Equal(t, baseErr.Error(), heldErr.Error())
				}
				assert.Equal(t, base.snapshot(), held.snapshot())
				assert.Equal(t, 1, held.fence.readCount(), "one fence read")
				assert.Equal(t, base.gate.leases, held.gate.leases, "the same leases as today")
			})
		}
	})

	t.Run("no fence and a clear fence leave today's results alone", func(t *testing.T) {
		for _, op := range ops {
			t.Run(op.name, func(t *testing.T) {
				baseline := newFenceFixture(t)
				if op.setup != nil {
					op.setup(baseline)
				}
				baseline.resetCounters()
				baselineErr := op.do(baseline, baseline.adminCtx)
				want := baseline.snapshot()

				for _, variant := range []struct {
					name  string
					setup func(*fenceFixture)
					ctx   func(*fenceFixture) context.Context
				}{
					{"no fence, no token", func(*fenceFixture) {}, func(f *fenceFixture) context.Context { return f.adminCtx }},
					{"no fence, token A", func(*fenceFixture) {}, func(f *fenceFixture) context.Context { return f.tokenACtx }},
					{"clear fence, no token", func(f *fenceFixture) {
						f.svc.SetWriteFence(f.fence)
						f.fence.set(false, uuid.Nil)
					}, func(f *fenceFixture) context.Context { return f.adminCtx }},
					{"clear fence, token A", func(f *fenceFixture) {
						f.svc.SetWriteFence(f.fence)
						f.fence.set(false, uuid.Nil)
					}, func(f *fenceFixture) context.Context { return f.tokenACtx }},
				} {
					t.Run(variant.name, func(t *testing.T) {
						f := newFenceFixture(t)
						if op.setup != nil {
							op.setup(f)
						}
						f.resetCounters()
						variant.setup(f)
						err := op.do(f, variant.ctx(f))
						if baselineErr == nil {
							require.NoError(t, err)
						} else {
							require.Error(t, err)
							assert.Equal(t, baselineErr.Error(), err.Error())
						}
						assert.Equal(t, want, f.snapshot())
					})
				}
			})
		}
	})

	t.Run("no identity while held", func(t *testing.T) {
		for _, op := range ops {
			t.Run(op.name, func(t *testing.T) {
				f := newFenceFixture(t)
				if op.setup != nil {
					op.setup(f)
				}
				f.resetCounters()
				f.svc.SetWriteFence(f.fence)
				f.fence.set(true, f.tokenA)

				err := op.do(f, context.Background())
				if op.admin {
					require.ErrorIs(t, err, workflow.ErrForbidden)
					require.NotErrorIs(t, err, identity.ErrUnauthenticated)
				} else {
					require.ErrorIs(t, err, identity.ErrUnauthenticated)
				}
				f.assertNoWrites()
				assert.Zero(t, f.fence.readCount(), "no fence read")
			})
		}
	})

	t.Run("non-admin while held", func(t *testing.T) {
		for _, op := range ops {
			if !op.admin && op.name != "LibraryWrite shared" && op.name != "LibraryDelete shared" {
				continue
			}
			t.Run(op.name, func(t *testing.T) {
				f := newFenceFixture(t)
				if op.setup != nil {
					op.setup(f)
				}
				f.resetCounters()
				f.svc.SetWriteFence(f.fence)
				f.fence.set(true, f.tokenA)
				nonAdmin := fenceCtx(f.owner, false, f.tokenA)

				err := op.do(f, nonAdmin)
				if op.admin {
					require.ErrorIs(t, err, workflow.ErrForbidden)
				} else {
					require.ErrorIs(t, err, workflow.ErrUnauthorized)
					require.NotErrorIs(t, err, workflow.ErrWriteFenced)
				}
				f.assertNoWrites()
				assert.Zero(t, f.fence.readCount(), "no fence read")
			})
		}
	})

	t.Run("the fence comes before every other write error", func(t *testing.T) {
		checks := []struct {
			name  string
			setup func(*fenceFixture)
			do    func(*fenceFixture) error
		}{
			{
				name: "reserved name on Create",
				do: func(f *fenceFixture) error {
					return f.svc.Create(f.adminCtx, workflow.LibraryRefName, wf(workflow.LibraryRefName))
				},
			},
			{
				name: "missing workflow on Update",
				do: func(f *fenceFixture) error {
					return f.svc.Update(f.adminCtx, "missing", wf("missing"))
				},
			},
			{
				name:  "existing name on Create",
				setup: func(f *fenceFixture) { f.seedAlpha() },
				do: func(f *fenceFixture) error {
					return f.svc.Create(f.adminCtx, "alpha", wf("alpha"))
				},
			},
			{
				name: "invalid library path",
				do: func(f *fenceFixture) error {
					return f.svc.LibraryWrite(f.adminCtx, workflow.Private(f.owner), "a//b", []byte("x"))
				},
			},
			{
				name:  "shared-only workflow on Update",
				setup: func(f *fenceFixture) { f.seedShared("shared-only") },
				do: func(f *fenceFixture) error {
					return f.svc.Update(f.adminCtx, "shared-only", wf("shared-only"))
				},
			},
		}
		for _, c := range checks {
			t.Run(c.name, func(t *testing.T) {
				f := newFenceFixture(t)
				if c.setup != nil {
					c.setup(f)
				}
				f.resetCounters()
				f.svc.SetWriteFence(f.fence)
				f.fence.set(true, f.tokenA)

				require.ErrorIs(t, c.do(f), workflow.ErrWriteFenced)
				f.assertNoWrites()
				assert.Equal(t, 1, f.fence.readCount(), "one fence read")
			})
		}
	})

	t.Run("the fence only refuses", func(t *testing.T) {
		f := newFenceFixture(t)
		f.seedShared("shared-only")
		f.resetCounters()
		f.svc.SetWriteFence(f.fence)
		f.fence.set(true, f.tokenA)

		err := f.svc.Update(fenceCtx(f.owner, false, f.tokenA), "shared-only", wf("shared-only"))
		require.ErrorIs(t, err, workflow.ErrSharedReadOnly)
		require.NotErrorIs(t, err, workflow.ErrWriteFenced)
	})

	t.Run("reads never touch the fence", func(t *testing.T) {
		f := newFenceFixture(t)
		f.seedAlpha()
		f.repo.bucket(workflow.Private(f.owner))["grouped"] = sgBranches("grouped")
		f.lib.bucket(workflow.Private(f.owner))["read.md"] = []byte("read")
		f.resetCounters()
		f.svc.SetWriteFence(f.fence)
		f.fence.set(true, uuid.Nil)
		ctx := f.adminCtx

		reads := []struct {
			name string
			do   func() error
		}{
			{"Load", func() error { _, err := f.svc.Load(ctx, "alpha"); return err }},
			{"List", func() error { _, err := f.svc.List(ctx); return err }},
			{"ListFiles", func() error { _, err := f.svc.ListFiles(ctx, "alpha"); return err }},
			{"LoadForLayout", func() error { _, _, err := f.svc.LoadForLayout(ctx, "alpha"); return err }},
			{"AuthorizeLayoutRetry", func() error { _, _, err := f.svc.AuthorizeLayoutRetry(ctx, "alpha"); return err }},
			{"GetGroup", func() error { _, err := f.svc.GetGroup(ctx, "grouped", "fanout"); return err }},
			{"ListGroups", func() error { _, err := f.svc.ListGroups(ctx, "grouped"); return err }},
			{"LibraryList", func() error { _, err := f.svc.LibraryList(ctx); return err }},
			{"LibraryRead", func() error { _, err := f.svc.LibraryRead(ctx, nil, "read.md"); return err }},
		}
		for _, read := range reads {
			t.Run(read.name, func(t *testing.T) {
				require.NoError(t, read.do())
			})
		}
		assert.Zero(t, f.fence.readCount(), "reads never read the fence")
		f.assertNoWrites()
	})

	t.Run("ErrWriteFenced text is the contract", func(t *testing.T) {
		assert.Equal(t, "MAINTENANCE_HOLD: workflow and library writes are held for maintenance", workflow.ErrWriteFenced.Error())
		assert.NotErrorIs(t, workflow.ErrWriteFenced, workflow.ErrForbidden)
		assert.NotErrorIs(t, workflow.ErrWriteFenced, workflow.ErrUnauthorized)
		assert.NotErrorIs(t, workflow.ErrWriteFenced, workflow.ErrSharedReadOnly)
	})
}

// blockingUpdateRepo blocks one Update call between admission and the write, so
// a test can change the fence while an admitted write is in flight.
type blockingUpdateRepo struct {
	*writeCountingRepo
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (r *blockingUpdateRepo) Update(ctx context.Context, s workflow.Scope, name string, w *workflow.Workflow) error {
	r.once.Do(func() { close(r.entered) })
	<-r.release
	return r.writeCountingRepo.Update(ctx, s, name, w)
}

func TestService_WriteFence_AdmissionIsReadOnce(t *testing.T) {
	cases := []struct {
		name  string
		fence fenceAnswer
	}{
		{name: "admitted on A, then a nil writer", fence: fenceAnswer{held: true, token: uuid.New()}},
		{name: "admitted while clear, then held", fence: fenceAnswer{held: false}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFenceFixture(t)
			blocking := &blockingUpdateRepo{
				writeCountingRepo: f.repo,
				entered:           make(chan struct{}),
				release:           make(chan struct{}),
			}
			// Rebuild the service over the blocking repository, keeping the same
			// registry, gate, library and audit doubles.
			svc := workflow.NewWorkflowService(blocking, f.pubs)
			svc.SetRegistry(f.reg)
			svc.SetActiveInstanceCounter(newFakeActiveCounter())
			svc.SetLibraryStore(f.lib)
			svc.SetAudit(audit.NewService(f.auditStore))
			svc.SetMutationGate(f.gate)
			f.svc = svc

			f.seedAlpha()
			f.resetCounters()
			svc.SetWriteFence(f.fence)
			f.fence.set(c.fence.held, c.fence.token)

			ctx := f.adminCtx
			if c.fence.token != uuid.Nil {
				ctx = fenceCtx(f.owner, true, c.fence.token)
			}
			done := make(chan error, 1)
			go func() {
				done <- svc.Update(ctx, "alpha", &workflow.Workflow{Name: "alpha", Description: "blocked", Author: "a"})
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
}
