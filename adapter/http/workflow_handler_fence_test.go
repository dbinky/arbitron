package http_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/adapter/filesystem"
	adapthttp "github.com/arbitron/arbitron/adapter/http"
	"github.com/arbitron/arbitron/domain/config"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/workflow"
)

// fenceHeld is the adapter/http test double for workflow.WriteFence: one
// fixed answer the test flips between held (naming a token) and clear.
type fenceHeld struct {
	held  bool
	token uuid.UUID
}

func (f *fenceHeld) FenceWriter(context.Context) (bool, uuid.UUID) { return f.held, f.token }

// fenceTokenIdentity copies base, carrying the given token id: the identity
// the auth middleware attaches to a request the fence's token authenticated.
func fenceTokenIdentity(base identity.Identity, token uuid.UUID) identity.Identity {
	id := base
	id.TokenID = token
	return id
}

// fenceMemRegistry is an in-memory workflow.Registry with the same
// UNIQUE(name) semantics as the SQLite implementation: Register rejects a
// duplicate name with ErrAlreadyExists; the id-targeted operations report
// ErrNotFound for an unknown id.
type fenceMemRegistry struct {
	mu     sync.Mutex
	byName map[string]workflow.RegistryEntry
	byID   map[uuid.UUID]workflow.RegistryEntry
}

func newFenceMemRegistry() *fenceMemRegistry {
	return &fenceMemRegistry{
		byName: map[string]workflow.RegistryEntry{},
		byID:   map[uuid.UUID]workflow.RegistryEntry{},
	}
}

func (r *fenceMemRegistry) Register(_ context.Context, e workflow.RegistryEntry) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.byName[e.Name]; ok {
		return workflow.ErrAlreadyExists
	}
	r.byName[e.Name] = e
	r.byID[e.ID] = e
	return nil
}

func (r *fenceMemRegistry) Resolve(_ context.Context, name string) (workflow.RegistryEntry, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.byName[name]
	if !ok {
		return workflow.RegistryEntry{}, workflow.ErrNotFound
	}
	return e, nil
}

func (r *fenceMemRegistry) ResolveID(ctx context.Context, name string) (uuid.UUID, error) {
	e, err := r.Resolve(ctx, name)
	if err != nil {
		return uuid.Nil, err
	}
	return e.ID, nil
}

func (r *fenceMemRegistry) ResolveName(_ context.Context, id uuid.UUID) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.byID[id]
	if !ok {
		return "", workflow.ErrNotFound
	}
	return e.Name, nil
}

func (r *fenceMemRegistry) Rename(_ context.Context, id uuid.UUID, newName string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.byID[id]
	if !ok {
		return workflow.ErrNotFound
	}
	if other, exists := r.byName[newName]; exists && other.ID != id {
		return workflow.ErrAlreadyExists
	}
	delete(r.byName, e.Name)
	e.Name = newName
	r.byName[newName] = e
	r.byID[id] = e
	return nil
}

func (r *fenceMemRegistry) SetArchived(_ context.Context, id uuid.UUID, archived bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.byID[id]
	if !ok {
		return workflow.ErrNotFound
	}
	e.Archived = archived
	r.byName[e.Name] = e
	r.byID[id] = e
	return nil
}

func (r *fenceMemRegistry) SetOwner(_ context.Context, id uuid.UUID, owner uuid.UUID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.byID[id]
	if !ok {
		return workflow.ErrNotFound
	}
	e.OwnerID = owner
	r.byName[e.Name] = e
	r.byID[id] = e
	return nil
}

func (r *fenceMemRegistry) Delete(_ context.Context, id uuid.UUID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.byID[id]
	if !ok {
		return workflow.ErrNotFound
	}
	delete(r.byID, id)
	delete(r.byName, e.Name)
	return nil
}

func (r *fenceMemRegistry) List(context.Context) ([]workflow.RegistryEntry, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]workflow.RegistryEntry, 0, len(r.byName))
	for _, e := range r.byName {
		out = append(out, e)
	}
	return out, nil
}

// fenceCountingRepo counts the repository's mutating calls so a refused write
// can be proven to have written nothing.
type fenceCountingRepo struct {
	workflow.Repository
	mu     sync.Mutex
	writes int
}

func (r *fenceCountingRepo) noteWrite() {
	r.mu.Lock()
	r.writes++
	r.mu.Unlock()
}

func (r *fenceCountingRepo) writeCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.writes
}

func (r *fenceCountingRepo) Create(ctx context.Context, sc workflow.Scope, name string, wf *workflow.Workflow) error {
	r.noteWrite()
	return r.Repository.Create(ctx, sc, name, wf)
}

func (r *fenceCountingRepo) Update(ctx context.Context, sc workflow.Scope, name string, wf *workflow.Workflow) error {
	r.noteWrite()
	return r.Repository.Update(ctx, sc, name, wf)
}

func (r *fenceCountingRepo) Delete(ctx context.Context, sc workflow.Scope, name string) error {
	r.noteWrite()
	return r.Repository.Delete(ctx, sc, name)
}

func (r *fenceCountingRepo) WriteFile(ctx context.Context, sc workflow.Scope, name, rel string, content []byte) error {
	r.noteWrite()
	return r.Repository.WriteFile(ctx, sc, name, rel, content)
}

func (r *fenceCountingRepo) DeleteFile(ctx context.Context, sc workflow.Scope, name, rel string) error {
	r.noteWrite()
	return r.Repository.DeleteFile(ctx, sc, name, rel)
}

func (r *fenceCountingRepo) CopyTree(ctx context.Context, src workflow.Scope, srcName string, dst workflow.Scope, dstName string, overwrite bool) error {
	r.noteWrite()
	return r.Repository.CopyTree(ctx, src, srcName, dst, dstName, overwrite)
}

func (r *fenceCountingRepo) CopyTreeStamped(ctx context.Context, src workflow.Scope, srcName string, dst workflow.Scope, dstName string, overwrite bool, stamp func(*workflow.Workflow) error) error {
	r.noteWrite()
	return r.Repository.CopyTreeStamped(ctx, src, srcName, dst, dstName, overwrite, stamp)
}

// fenceHTTPFixture is a real workflow.Service behind a held fence, driven
// through the production router over a real filesystem workspace.
type fenceHTTPFixture struct {
	root   string
	repo   *fenceCountingRepo
	svc    *workflow.Service
	reg    *fenceMemRegistry
	store  *fakePublishedStore
	fence  *fenceHeld
	token  uuid.UUID
	router http.Handler
}

func newFenceHTTPFixture(t *testing.T) *fenceHTTPFixture {
	t.Helper()
	root := t.TempDir()
	repo := &fenceCountingRepo{Repository: filesystem.NewWorkflowRepo(root)}
	reg := newFenceMemRegistry()
	store := newFakePublishedStore()
	svc := workflow.NewWorkflowService(repo, store)
	svc.SetRegistry(reg)
	svc.SetActiveInstanceCounter(fenceZeroCounter{})
	reader := filesystem.NewFileReader(root)
	svc.SetScopedFileReader(reader)
	svc.SetLibraryStore(filesystem.NewLibraryStore(root))
	fence := &fenceHeld{}
	svc.SetWriteFence(fence)
	router := adapthttp.NewRouterFromDeps(adapthttp.RouterDeps{
		Config:      &config.Config{},
		Workflows:   repo,
		WorkflowSvc: svc,
		FileReader:  reader,
	})
	return &fenceHTTPFixture{
		root:   root,
		repo:   repo,
		svc:    svc,
		reg:    reg,
		store:  store,
		fence:  fence,
		token:  uuid.New(),
		router: router,
	}
}

func (f *fenceHTTPFixture) adminCtx() context.Context {
	return identity.WithIdentity(context.Background(), restAdmin)
}

// hold turns the fence on, naming this fixture's token.
func (f *fenceHTTPFixture) hold() {
	f.fence.held = true
	f.fence.token = f.token
}

// fenceManifest is a minimal valid workflow manifest with the given node ids
// (the first is the entrypoint).
func fenceManifest(name string, nodeIDs ...string) *workflow.Workflow {
	ids := nodeIDs
	if len(ids) == 0 {
		ids = []string{"n1"}
	}
	nodes := make([]workflow.Node, 0, len(ids))
	for i, id := range ids {
		nodes = append(nodes, workflow.Node{ID: id, Type: workflow.NodeTypeTransform, Entrypoint: i == 0})
	}
	return &workflow.Workflow{
		Name:        name,
		Description: "fence fixture",
		Author:      "t",
		Inputs:      []workflow.InputField{{Name: "text", Type: "string", Required: true}},
		Nodes:       nodes,
		Edges:       []workflow.Edge{},
	}
}

func fenceJSON(v any) []byte {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return data
}

// fenceAssertAuthored compares the authored manifest fields (name, node ids
// and types, edge count) of got against want, never the stamped id or bytes.
func fenceAssertAuthored(t *testing.T, got, want *workflow.Workflow) {
	t.Helper()
	require.NotNil(t, got)
	assert.Equal(t, want.Name, got.Name)
	require.Len(t, got.Nodes, len(want.Nodes))
	for i := range want.Nodes {
		assert.Equal(t, want.Nodes[i].ID, got.Nodes[i].ID)
		assert.Equal(t, want.Nodes[i].Type, got.Nodes[i].Type)
	}
	assert.Equal(t, len(want.Edges), len(got.Edges))
}

// storedPrivate loads the caller's private manifest straight from the repo.
func (f *fenceHTTPFixture) storedPrivate(t *testing.T, name string) *workflow.Workflow {
	t.Helper()
	wf, err := f.repo.Load(context.Background(), workflow.Private(restAdmin.UserID), name)
	require.NoError(t, err)
	return wf
}

func (f *fenceHTTPFixture) existsPrivate(t *testing.T, name string) bool {
	t.Helper()
	ok, err := f.repo.Exists(context.Background(), workflow.Private(restAdmin.UserID), name)
	require.NoError(t, err)
	return ok
}

func (f *fenceHTTPFixture) existsShared(t *testing.T, name string) bool {
	t.Helper()
	ok, err := f.repo.Exists(context.Background(), workflow.Shared(), name)
	require.NoError(t, err)
	return ok
}

func (f *fenceHTTPFixture) privateFile(t *testing.T, name, rel string) ([]byte, bool) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(f.root, "users", restAdmin.UserID.String(), name, filepath.FromSlash(rel)))
	if os.IsNotExist(err) {
		return nil, false
	}
	require.NoError(t, err)
	return data, true
}

// fenceWriteRoute is one of the eight workflow write routes with its fixture
// seed and the proof its successful call writes.
type fenceWriteRoute struct {
	name   string
	method string
	target string
	body   func() []byte
	want   int
	is2xx  bool
	seed   func(t *testing.T, f *fenceHTTPFixture)
	verify func(t *testing.T, f *fenceHTTPFixture)
}

func fenceWriteRoutes() []fenceWriteRoute {
	seedWF := func(t *testing.T, f *fenceHTTPFixture) {
		require.NoError(t, f.svc.Create(f.adminCtx(), "wf", fenceManifest("wf")))
	}
	seedPublished := func(t *testing.T, f *fenceHTTPFixture) {
		seedWF(t, f)
		require.NoError(t, f.svc.Publish(f.adminCtx(), "wf", "pub-wf", workflow.VisibilityPublic, ""))
	}
	return []fenceWriteRoute{
		{
			name:   "create",
			method: http.MethodPost,
			target: "/api/v1/workflows",
			body:   func() []byte { return fenceJSON(fenceManifest("created")) },
			want:   http.StatusCreated,
			is2xx:  true,
			verify: func(t *testing.T, f *fenceHTTPFixture) {
				fenceAssertAuthored(t, f.storedPrivate(t, "created"), fenceManifest("created"))
			},
		},
		{
			name:   "update",
			method: http.MethodPut,
			target: "/api/v1/workflows/wf",
			body:   func() []byte { return fenceJSON(fenceManifest("wf", "n1", "n2")) },
			want:   http.StatusOK,
			is2xx:  true,
			seed:   seedWF,
			verify: func(t *testing.T, f *fenceHTTPFixture) {
				fenceAssertAuthored(t, f.storedPrivate(t, "wf"), fenceManifest("wf", "n1", "n2"))
			},
		},
		{
			name:   "delete",
			method: http.MethodDelete,
			target: "/api/v1/workflows/wf",
			want:   http.StatusNoContent,
			is2xx:  true,
			seed:   seedWF,
			verify: func(t *testing.T, f *fenceHTTPFixture) {
				assert.False(t, f.existsPrivate(t, "wf"), "the workflow folder is gone")
				_, err := f.reg.ResolveID(context.Background(), "wf")
				assert.ErrorIs(t, err, workflow.ErrNotFound, "the registry row is gone")
			},
		},
		{
			name:   "publish",
			method: http.MethodPost,
			target: "/api/v1/workflows/wf/publish",
			body:   func() []byte { return []byte(`{"publishedName":"pub-wf"}`) },
			want:   http.StatusOK,
			seed:   seedWF,
			verify: func(t *testing.T, f *fenceHTTPFixture) {
				assert.True(t, f.existsShared(t, "pub-wf"), "the shared copy exists")
			},
		},
		{
			name:   "visibility",
			method: http.MethodPut,
			target: "/api/v1/workflows/pub-wf/visibility",
			body:   func() []byte { return []byte(`{"visibility":"department","department":"default"}`) },
			want:   http.StatusOK,
			seed:   seedPublished,
			verify: func(t *testing.T, f *fenceHTTPFixture) {
				pub, ok := f.store.pub["pub-wf"]
				require.True(t, ok, "the publication record survives the level change")
				assert.Equal(t, workflow.VisibilityDepartment, pub.Visibility)
			},
		},
		{
			name:   "copy",
			method: http.MethodPost,
			target: "/api/v1/workflows/pub-wf/copy",
			body:   func() []byte { return []byte(`{"newName":"mine"}`) },
			want:   http.StatusOK,
			seed:   seedPublished,
			verify: func(t *testing.T, f *fenceHTTPFixture) {
				assert.True(t, f.existsPrivate(t, "mine"), "the private copy exists")
			},
		},
		{
			name:   "file write",
			method: http.MethodPut,
			target: "/api/v1/workflows/wf/files/notes.md",
			body:   func() []byte { return []byte("v2") },
			want:   http.StatusOK,
			is2xx:  true,
			seed:   seedWF,
			verify: func(t *testing.T, f *fenceHTTPFixture) {
				data, ok := f.privateFile(t, "wf", "notes.md")
				require.True(t, ok, "the file was written")
				assert.Equal(t, "v2", string(data), "the file is byte-identical to what was sent")
			},
		},
		{
			name:   "file delete",
			method: http.MethodDelete,
			target: "/api/v1/workflows/wf/files/notes.md",
			want:   http.StatusNoContent,
			is2xx:  true,
			seed: func(t *testing.T, f *fenceHTTPFixture) {
				seedWF(t, f)
				require.NoError(t, f.svc.WriteFile(f.adminCtx(), "wf", "notes.md", []byte("v1")))
			},
			verify: func(t *testing.T, f *fenceHTTPFixture) {
				_, ok := f.privateFile(t, "wf", "notes.md")
				assert.False(t, ok, "the file is absent")
			},
		},
	}
}

// TestWorkflowHandler_WriteFenced pins the REST answer of every workflow
// write route while the maintenance write fence is held: 503 MAINTENANCE_HOLD
// for a caller without the named token, the route's normal answer while not
// held, and that same answer for the token's caller while held.
func TestWorkflowHandler_WriteFenced(t *testing.T) {
	for _, route := range fenceWriteRoutes() {
		t.Run(route.name, func(t *testing.T) {
			var body []byte
			if route.body != nil {
				body = route.body()
			}
			// Refused while held: 503, the fixed code and message, no write.
			f := newFenceHTTPFixture(t)
			if route.seed != nil {
				route.seed(t, f)
			}
			f.hold()
			before := f.repo.writeCount()
			rec := restDo(t, restAs(f.router, restAdmin), route.method, route.target, body)
			require.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
			env := restJSON[adapthttp.ErrorResponse](t, rec)
			assert.Equal(t, "MAINTENANCE_HOLD", env.Code)
			assert.Equal(t, "workflow and library writes are held for maintenance", env.Error)
			assert.Equal(t, before, f.repo.writeCount(), "a refused write reaches no repository write")

			// The same request while not held gets its normal status.
			f = newFenceHTTPFixture(t)
			if route.seed != nil {
				route.seed(t, f)
			}
			rec = restDo(t, restAs(f.router, restAdmin), route.method, route.target, body)
			require.Equal(t, route.want, rec.Code, rec.Body.String())
			if route.is2xx {
				assert.GreaterOrEqual(t, rec.Code, 200)
				assert.Less(t, rec.Code, 300)
			}
			route.verify(t, f)

			// While held, the caller whose identity carries the named token
			// gets that same status and the write lands.
			f = newFenceHTTPFixture(t)
			if route.seed != nil {
				route.seed(t, f)
			}
			f.hold()
			rec = restDo(t, restAs(f.router, fenceTokenIdentity(restAdmin, f.token)), route.method, route.target, body)
			require.Equal(t, route.want, rec.Code, rec.Body.String())
			route.verify(t, f)
		})
	}

	t.Run("reads answer 200 while held", func(t *testing.T) {
		f := newFenceHTTPFixture(t)
		require.NoError(t, f.svc.Create(f.adminCtx(), "wf", fenceManifest("wf")))
		require.NoError(t, f.svc.WriteFile(f.adminCtx(), "wf", "notes.md", []byte("seed-notes")))
		f.hold()
		h := restAs(f.router, restAdmin)

		rec := restDo(t, h, http.MethodGet, "/api/v1/workflows", nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		names := []string{}
		for _, s := range restJSON[[]apidto.WorkflowSummary](t, rec) {
			names = append(names, s.Name)
		}
		assert.Contains(t, names, "wf")

		rec = restDo(t, h, http.MethodGet, "/api/v1/workflows/wf", nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var got workflow.Workflow
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
		fenceAssertAuthored(t, &got, fenceManifest("wf"))
		assert.NotEqual(t, uuid.Nil, got.ID, "create stamped the workflow id")

		rec = restDo(t, h, http.MethodGet, "/api/v1/workflows/wf/files", nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.Contains(t, restJSON[[]string](t, rec), "notes.md")

		rec = restDo(t, h, http.MethodGet, "/api/v1/workflows/wf/files/notes.md", nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.Equal(t, "seed-notes", rec.Body.String(), "the file read is byte-identical")

		rec = restDo(t, h, http.MethodPost, "/api/v1/workflows/wf/validate", nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		vr := restJSON[apidto.ValidationResult](t, rec)
		assert.True(t, vr.Valid)
		for _, e := range vr.Errors {
			assert.Equal(t, "warning", e.Severity, "no hard finding in errors: %s", e.Code)
		}
	})

	t.Run("missing workflow: fenced 503, token 404", func(t *testing.T) {
		f := newFenceHTTPFixture(t)
		f.hold()
		body := fenceJSON(fenceManifest("ghost"))

		rec := restDo(t, restAs(f.router, restAdmin), http.MethodPut, "/api/v1/workflows/ghost", body)
		require.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
		assert.Equal(t, "MAINTENANCE_HOLD", restErrCode(t, rec))

		rec = restDo(t, restAs(f.router, fenceTokenIdentity(restAdmin, f.token)), http.MethodPut, "/api/v1/workflows/ghost", body)
		require.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
	})
}
