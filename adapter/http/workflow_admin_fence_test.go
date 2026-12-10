package http_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	adaptersfs "github.com/arbitron/arbitron/adapter/filesystem"
	adapthttp "github.com/arbitron/arbitron/adapter/http"
	"github.com/arbitron/arbitron/domain/config"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/workflow"
)

// fenceZeroCounter is an ActiveInstanceCounter that always answers zero.
type fenceZeroCounter struct{}

func (fenceZeroCounter) CountActiveByWorkflowID(context.Context, uuid.UUID) (int, error) {
	return 0, nil
}

// adminFenceFixture is the admin surface of the fence: the fenced
// workflow.Service injected through RouterDeps.WorkflowSvc, with a writable
// registry, a publication store, a library store and an active-instance
// counter answering zero, driven through the root router. Both callers are
// admins and differ only in TokenID.
type adminFenceFixture struct {
	root     string
	repo     *adaptersfs.WorkflowRepo
	svc      *workflow.Service
	reg      *fenceMemRegistry
	store    *fakePublishedStore
	fence    *fenceHeld
	token    uuid.UUID
	newOwner uuid.UUID
	router   http.Handler
}

func newAdminFenceFixture(t *testing.T) *adminFenceFixture {
	t.Helper()
	root := t.TempDir()
	repo := adaptersfs.NewWorkflowRepo(root)
	reg := newFenceMemRegistry()
	store := newFakePublishedStore()
	svc := workflow.NewWorkflowService(repo, store)
	svc.SetRegistry(reg)
	svc.SetActiveInstanceCounter(fenceZeroCounter{})
	svc.SetLibraryStore(adaptersfs.NewLibraryStore(root))
	reader := adaptersfs.NewFileReader(root)
	svc.SetScopedFileReader(reader)
	svc.SetGroupCheckers(stubProfileChecker{"agent-p": "agent", "chat-p": "chat"}, newMockFileReader())
	fence := &fenceHeld{}
	svc.SetWriteFence(fence)
	router := adapthttp.NewRouterFromDeps(adapthttp.RouterDeps{
		Config:      &config.Config{},
		Workflows:   repo,
		WorkflowSvc: svc,
		FileReader:  reader,
	})
	return &adminFenceFixture{
		root:     root,
		repo:     repo,
		svc:      svc,
		reg:      reg,
		store:    store,
		fence:    fence,
		token:    uuid.New(),
		newOwner: uuid.New(),
		router:   router,
	}
}

func (f *adminFenceFixture) adminCtx() context.Context {
	return identity.WithIdentity(context.Background(), restAdmin)
}

// fenceAdminCtx is kept for symmetry with the handler fixture; both callers
// are the same admin and differ only in TokenID (fenceTokenIdentity).

func (f *adminFenceFixture) hold() {
	f.fence.held = true
	f.fence.token = f.token
}

func (f *adminFenceFixture) seedPrivate(t *testing.T, name string, wf *workflow.Workflow) {
	t.Helper()
	require.NoError(t, f.svc.Create(f.adminCtx(), name, wf))
}

func (f *adminFenceFixture) seedPublished(t *testing.T, srcName, pubName string) {
	t.Helper()
	f.seedPrivate(t, srcName, fenceManifest(srcName))
	require.NoError(t, f.svc.Publish(f.adminCtx(), srcName, pubName, workflow.VisibilityPublic, ""))
}

func (f *adminFenceFixture) seedArchived(t *testing.T, name string) {
	t.Helper()
	f.seedPrivate(t, name, fenceManifest(name))
	require.NoError(t, f.svc.Archive(f.adminCtx(), name))
}

// seedLib writes a distinct seeded file into each library scope.
func (f *adminFenceFixture) seedLib(t *testing.T) {
	t.Helper()
	require.NoError(t, f.svc.LibraryWrite(f.adminCtx(), workflow.Private(restAdmin.UserID), "seed.md", []byte("seed-priv")))
	require.NoError(t, f.svc.LibraryWrite(f.adminCtx(), workflow.Shared(), "seed.md", []byte("seed-shared")))
}

func (f *adminFenceFixture) registryEntry(t *testing.T, name string) workflow.RegistryEntry {
	t.Helper()
	e, err := f.reg.Resolve(context.Background(), name)
	require.NoError(t, err)
	return e
}

func (f *adminFenceFixture) assertRegistryAbsent(t *testing.T, name string) {
	t.Helper()
	_, err := f.reg.ResolveID(context.Background(), name)
	assert.ErrorIs(t, err, workflow.ErrNotFound, "the registry holds no row for %q", name)
}

func (f *adminFenceFixture) exists(t *testing.T, sc workflow.Scope, name string) bool {
	t.Helper()
	ok, err := f.repo.Exists(context.Background(), sc, name)
	require.NoError(t, err)
	return ok
}

func (f *adminFenceFixture) storedPrivate(t *testing.T, name string) *workflow.Workflow {
	t.Helper()
	wf, err := f.repo.Load(context.Background(), workflow.Private(restAdmin.UserID), name)
	require.NoError(t, err)
	return wf
}

func (f *adminFenceFixture) libBytes(t *testing.T, sc workflow.Scope, rel string) ([]byte, bool) {
	t.Helper()
	b, err := f.svc.LibraryRead(f.adminCtx(), &sc, rel)
	if err == nil {
		return b, true
	}
	require.ErrorIs(t, err, workflow.ErrFileNotFound, "unexpected library read error for %s", rel)
	return nil, false
}

func (f *adminFenceFixture) assertLibUnchanged(t *testing.T) {
	t.Helper()
	b, ok := f.libBytes(t, workflow.Private(restAdmin.UserID), "seed.md")
	require.True(t, ok, "the private library seed is still there")
	assert.Equal(t, "seed-priv", string(b), "the private library seed is byte-identical")
	b, ok = f.libBytes(t, workflow.Shared(), "seed.md")
	require.True(t, ok, "the shared library seed is still there")
	assert.Equal(t, "seed-shared", string(b), "the shared library seed is byte-identical")
}

// fenceAssertManifestUnchanged pins the stored manifest, edges included,
// against the authored workflow the seed created.
func fenceAssertManifestUnchanged(t *testing.T, f *adminFenceFixture, name string, want *workflow.Workflow) {
	t.Helper()
	got := f.storedPrivate(t, name)
	assert.Equal(t, want.Name, got.Name)
	require.Len(t, got.Nodes, len(want.Nodes))
	for i := range want.Nodes {
		assert.Equal(t, want.Nodes[i].ID, got.Nodes[i].ID)
		assert.Equal(t, want.Nodes[i].Type, got.Nodes[i].Type)
		assert.Equal(t, want.Nodes[i].Entrypoint, got.Nodes[i].Entrypoint)
	}
	assert.Equal(t, want.Edges, got.Edges, "the stored manifest's edges are unchanged")
}

// adminFenceRoute is one admin write route with its seed and the proofs for
// the refused and the token caller.
type adminFenceRoute struct {
	name         string
	method       string
	target       string
	body         func(f *adminFenceFixture) []byte
	seed         func(t *testing.T, f *adminFenceFixture)
	wantStatus   int
	jsonVariant  bool // the ?result=json form of the same route answers 200
	verifyChange func(t *testing.T, f *adminFenceFixture)
	verifySame   func(t *testing.T, f *adminFenceFixture)
}

func withQuery(target, q string) string {
	if strings.Contains(target, "?") {
		return target + "&" + q
	}
	return target + "?" + q
}

func adminFenceRoutes() []adminFenceRoute {
	seedWF := func(name string) func(t *testing.T, f *adminFenceFixture) {
		return func(t *testing.T, f *adminFenceFixture) {
			f.seedPrivate(t, name, fenceManifest(name))
		}
	}
	seedBranches := func(t *testing.T, f *adminFenceFixture) {
		f.seedPrivate(t, "branches", adminBranchesWorkflow("branches"))
	}
	seedChained := func(t *testing.T, f *adminFenceFixture) {
		f.seedPrivate(t, "chained", adminChainedWorkflow())
	}
	return []adminFenceRoute{
		{
			name:       "rename",
			method:     http.MethodPost,
			target:     "/api/v1/workflows/wf/rename",
			wantStatus: http.StatusOK,
			body:       func(*adminFenceFixture) []byte { return []byte(`{"newName":"wf-r"}`) },
			seed:       seedWF("wf"),
			verifyChange: func(t *testing.T, f *adminFenceFixture) {
				e := f.registryEntry(t, "wf-r")
				assert.Equal(t, restAdmin.UserID, e.OwnerID)
				assert.True(t, f.exists(t, workflow.Private(restAdmin.UserID), "wf-r"), "the new name exists on disk")
				f.assertRegistryAbsent(t, "wf")
				assert.False(t, f.exists(t, workflow.Private(restAdmin.UserID), "wf"), "the old folder is gone")
			},
			verifySame: func(t *testing.T, f *adminFenceFixture) {
				e := f.registryEntry(t, "wf")
				assert.Equal(t, restAdmin.UserID, e.OwnerID)
				assert.True(t, f.exists(t, workflow.Private(restAdmin.UserID), "wf"))
				f.assertRegistryAbsent(t, "wf-r")
				assert.False(t, f.exists(t, workflow.Private(restAdmin.UserID), "wf-r"))
			},
		},
		{
			name:       "duplicate",
			method:     http.MethodPost,
			target:     "/api/v1/workflows/wf/duplicate",
			wantStatus: http.StatusOK,
			body:       func(*adminFenceFixture) []byte { return []byte(`{"newName":"wf-dup"}`) },
			seed:       seedWF("wf"),
			verifyChange: func(t *testing.T, f *adminFenceFixture) {
				f.registryEntry(t, "wf-dup")
				assert.True(t, f.exists(t, workflow.Private(restAdmin.UserID), "wf-dup"), "the copy exists")
				assert.True(t, f.exists(t, workflow.Private(restAdmin.UserID), "wf"), "the source is unchanged")
			},
			verifySame: func(t *testing.T, f *adminFenceFixture) {
				f.assertRegistryAbsent(t, "wf-dup")
				assert.False(t, f.exists(t, workflow.Private(restAdmin.UserID), "wf-dup"))
				assert.True(t, f.exists(t, workflow.Private(restAdmin.UserID), "wf"))
			},
		},
		{
			name:       "unpublish",
			method:     http.MethodPost,
			target:     "/api/v1/workflows/pub-wf/unpublish",
			wantStatus: http.StatusOK,
			seed: func(t *testing.T, f *adminFenceFixture) {
				f.seedPublished(t, "src", "pub-wf")
			},
			verifyChange: func(t *testing.T, f *adminFenceFixture) {
				assert.False(t, f.exists(t, workflow.Shared(), "pub-wf"), "the shared copy is gone")
				_, ok := f.store.pub["pub-wf"]
				assert.False(t, ok, "the publication record is gone")
			},
			verifySame: func(t *testing.T, f *adminFenceFixture) {
				assert.True(t, f.exists(t, workflow.Shared(), "pub-wf"), "the shared copy stays")
				pub, ok := f.store.pub["pub-wf"]
				require.True(t, ok)
				assert.Equal(t, restAdmin.UserID, pub.Publisher, "the publication keeps its publisher")
				assert.Equal(t, workflow.VisibilityPublic, pub.Visibility, "the publication keeps its level")
			},
		},
		{
			name:       "archive",
			method:     http.MethodPost,
			target:     "/api/v1/workflows/wf/archive",
			wantStatus: http.StatusOK,
			seed:       seedWF("wf"),
			verifyChange: func(t *testing.T, f *adminFenceFixture) {
				assert.True(t, f.registryEntry(t, "wf").Archived, "the archive state changed")
			},
			verifySame: func(t *testing.T, f *adminFenceFixture) {
				assert.False(t, f.registryEntry(t, "wf").Archived, "the archive state is unchanged")
			},
		},
		{
			name:       "unarchive",
			method:     http.MethodPost,
			target:     "/api/v1/workflows/arch-wf/unarchive",
			wantStatus: http.StatusOK,
			seed: func(t *testing.T, f *adminFenceFixture) {
				f.seedArchived(t, "arch-wf")
			},
			verifyChange: func(t *testing.T, f *adminFenceFixture) {
				assert.False(t, f.registryEntry(t, "arch-wf").Archived, "the archive state changed")
			},
			verifySame: func(t *testing.T, f *adminFenceFixture) {
				assert.True(t, f.registryEntry(t, "arch-wf").Archived, "the archive state is unchanged")
			},
		},
		{
			name:       "transfer",
			method:     http.MethodPost,
			target:     "/api/v1/workflows/wf/transfer",
			wantStatus: http.StatusOK,
			body: func(f *adminFenceFixture) []byte {
				return fenceJSON(map[string]string{"newOwner": f.newOwner.String()})
			},
			seed: seedWF("wf"),
			verifyChange: func(t *testing.T, f *adminFenceFixture) {
				e := f.registryEntry(t, "wf")
				assert.Equal(t, f.newOwner, e.OwnerID, "the registry owner is the new UUID")
				assert.True(t, f.exists(t, workflow.Private(f.newOwner), "wf"), "the workflow is in the new owner's folder")
				assert.False(t, f.exists(t, workflow.Private(restAdmin.UserID), "wf"), "the old owner's folder no longer holds it")
			},
			verifySame: func(t *testing.T, f *adminFenceFixture) {
				e := f.registryEntry(t, "wf")
				assert.Equal(t, restAdmin.UserID, e.OwnerID, "the owner is unchanged")
				assert.True(t, f.exists(t, workflow.Private(restAdmin.UserID), "wf"))
				assert.False(t, f.exists(t, workflow.Private(f.newOwner), "wf"))
			},
		},
		{
			name:       "group upsert",
			method:     http.MethodPut,
			target:     "/api/v1/workflows/branches/groups/fan-out",
			wantStatus: http.StatusOK,
			body:       func(*adminFenceFixture) []byte { return []byte(adminFanoutGroup) },
			seed:       seedBranches,
			verifyChange: func(t *testing.T, f *adminFenceFixture) {
				stored := f.storedPrivate(t, "branches")
				for _, n := range stored.Nodes {
					if n.ID == "fan-out" {
						return
					}
				}
				t.Fatal("the group is written in the stored manifest")
			},
			verifySame: func(t *testing.T, f *adminFenceFixture) {
				fenceAssertManifestUnchanged(t, f, "branches", adminBranchesWorkflow("branches"))
			},
		},
		{
			name:       "group delete",
			method:     http.MethodDelete,
			target:     "/api/v1/workflows/chained/groups/first",
			wantStatus: http.StatusOK,
			seed:       seedChained,
			verifyChange: func(t *testing.T, f *adminFenceFixture) {
				stored := f.storedPrivate(t, "chained")
				for _, n := range stored.Nodes {
					assert.NotEqual(t, "first", n.ID, "the group is gone from the stored manifest")
				}
			},
			verifySame: func(t *testing.T, f *adminFenceFixture) {
				fenceAssertManifestUnchanged(t, f, "chained", adminChainedWorkflow())
			},
		},
		{
			name:   "lib put private",
			method: http.MethodPut,
			target: "/api/v1/workflows/@lib/files/new.md?scope=private",
			body:   func(*adminFenceFixture) []byte { return []byte("lib-new-priv") },
			seed: func(t *testing.T, f *adminFenceFixture) {
				f.seedLib(t)
			},
			wantStatus:  http.StatusOK,
			jsonVariant: true,
			verifyChange: func(t *testing.T, f *adminFenceFixture) {
				b, ok := f.libBytes(t, workflow.Private(restAdmin.UserID), "new.md")
				require.True(t, ok)
				assert.Equal(t, "lib-new-priv", string(b), "the library file is byte-identical to what was sent")
			},
			verifySame: func(t *testing.T, f *adminFenceFixture) {
				f.assertLibUnchanged(t)
				_, ok := f.libBytes(t, workflow.Private(restAdmin.UserID), "new.md")
				assert.False(t, ok, "no file was added")
			},
		},
		{
			name:   "lib put shared",
			method: http.MethodPut,
			target: "/api/v1/workflows/@lib/files/new.md?scope=shared",
			body:   func(*adminFenceFixture) []byte { return []byte("lib-new-shared") },
			seed: func(t *testing.T, f *adminFenceFixture) {
				f.seedLib(t)
			},
			wantStatus:  http.StatusOK,
			jsonVariant: true,
			verifyChange: func(t *testing.T, f *adminFenceFixture) {
				b, ok := f.libBytes(t, workflow.Shared(), "new.md")
				require.True(t, ok)
				assert.Equal(t, "lib-new-shared", string(b), "the library file is byte-identical to what was sent")
			},
			verifySame: func(t *testing.T, f *adminFenceFixture) {
				f.assertLibUnchanged(t)
				_, ok := f.libBytes(t, workflow.Shared(), "new.md")
				assert.False(t, ok, "no file was added")
			},
		},
		{
			name:   "lib delete private",
			method: http.MethodDelete,
			target: "/api/v1/workflows/@lib/files/seed.md?scope=private",
			seed: func(t *testing.T, f *adminFenceFixture) {
				f.seedLib(t)
			},
			wantStatus:  http.StatusNoContent,
			jsonVariant: true,
			verifyChange: func(t *testing.T, f *adminFenceFixture) {
				_, ok := f.libBytes(t, workflow.Private(restAdmin.UserID), "seed.md")
				assert.False(t, ok, "the library file is absent")
			},
			verifySame: func(t *testing.T, f *adminFenceFixture) {
				f.assertLibUnchanged(t)
			},
		},
		{
			name:   "lib delete shared",
			method: http.MethodDelete,
			target: "/api/v1/workflows/@lib/files/seed.md?scope=shared",
			seed: func(t *testing.T, f *adminFenceFixture) {
				f.seedLib(t)
			},
			wantStatus:  http.StatusNoContent,
			jsonVariant: true,
			verifyChange: func(t *testing.T, f *adminFenceFixture) {
				_, ok := f.libBytes(t, workflow.Shared(), "seed.md")
				assert.False(t, ok, "the library file is absent")
			},
			verifySame: func(t *testing.T, f *adminFenceFixture) {
				f.assertLibUnchanged(t)
			},
		},
	}
}

// TestWorkflowAdminHandler_WriteFenced pins the REST answer of the lifecycle,
// group and @lib write routes while the fence is held: 503 MAINTENANCE_HOLD
// with nothing changed for a caller without the token, the route's exact
// success status and the change in the store for the token's caller.
func TestWorkflowAdminHandler_WriteFenced(t *testing.T) {
	for _, route := range adminFenceRoutes() {
		t.Run(route.name, func(t *testing.T) {
			// Refused while held: 503, the fixed code and message, nothing
			// changed. The body is rebuilt per fixture: the transfer body
			// names THIS fixture's new owner.
			f := newAdminFenceFixture(t)
			route.seed(t, f)
			f.hold()
			rec := restDo(t, restAs(f.router, restAdmin), route.method, route.target, fenceBody(route, f))
			require.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
			env := restJSON[adapthttp.ErrorResponse](t, rec)
			assert.Equal(t, "MAINTENANCE_HOLD", env.Code)
			assert.Equal(t, "workflow and library writes are held for maintenance", env.Error)
			route.verifySame(t, f)

			// The token's caller gets the route's exact success status and
			// the change is in the store.
			f = newAdminFenceFixture(t)
			route.seed(t, f)
			f.hold()
			rec = restDo(t, restAs(f.router, fenceTokenIdentity(restAdmin, f.token)), route.method, route.target, fenceBody(route, f))
			require.Equal(t, route.wantStatus, rec.Code, rec.Body.String())
			route.verifyChange(t, f)

			if route.jsonVariant {
				// The ?result=json form of the same route answers 200.
				f = newAdminFenceFixture(t)
				route.seed(t, f)
				f.hold()
				rec = restDo(t, restAs(f.router, fenceTokenIdentity(restAdmin, f.token)), route.method, withQuery(route.target, "result=json"), fenceBody(route, f))
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
				route.verifyChange(t, f)
			}
		})
	}
}

// fenceBody builds the route's request body against f (nil when the route
// sends none).
func fenceBody(route adminFenceRoute, f *adminFenceFixture) []byte {
	if route.body == nil {
		return nil
	}
	return route.body(f)
}
