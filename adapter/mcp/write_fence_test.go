package mcp_test

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/filesystem"
	adaptmcp "github.com/arbitron/arbitron/adapter/mcp"
	"github.com/arbitron/arbitron/domain/config"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/workflow"
)

// mcpFence is the adapter/mcp test double for workflow.WriteFence: one fixed
// answer the test flips between held (naming a token) and clear.
type mcpFence struct {
	held  bool
	token uuid.UUID
}

func (f *mcpFence) FenceWriter(context.Context) (bool, uuid.UUID) { return f.held, f.token }

// mcpZeroCounter is an ActiveInstanceCounter that always answers zero.
type mcpZeroCounter struct{}

func (mcpZeroCounter) CountActiveByWorkflowID(context.Context, uuid.UUID) (int, error) {
	return 0, nil
}

// mcpMemRegistry is an in-memory workflow.Registry with the same
// UNIQUE(name) semantics as the SQLite implementation.
type mcpMemRegistry struct {
	mu     sync.Mutex
	byName map[string]workflow.RegistryEntry
	byID   map[uuid.UUID]workflow.RegistryEntry
}

func newMCPMemRegistry() *mcpMemRegistry {
	return &mcpMemRegistry{
		byName: map[string]workflow.RegistryEntry{},
		byID:   map[uuid.UUID]workflow.RegistryEntry{},
	}
}

func (r *mcpMemRegistry) Register(_ context.Context, e workflow.RegistryEntry) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.byName[e.Name]; ok {
		return workflow.ErrAlreadyExists
	}
	r.byName[e.Name] = e
	r.byID[e.ID] = e
	return nil
}

func (r *mcpMemRegistry) Resolve(_ context.Context, name string) (workflow.RegistryEntry, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.byName[name]
	if !ok {
		return workflow.RegistryEntry{}, workflow.ErrNotFound
	}
	return e, nil
}

func (r *mcpMemRegistry) ResolveID(ctx context.Context, name string) (uuid.UUID, error) {
	e, err := r.Resolve(ctx, name)
	if err != nil {
		return uuid.Nil, err
	}
	return e.ID, nil
}

func (r *mcpMemRegistry) ResolveName(_ context.Context, id uuid.UUID) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.byID[id]
	if !ok {
		return "", workflow.ErrNotFound
	}
	return e.Name, nil
}

func (r *mcpMemRegistry) Rename(_ context.Context, id uuid.UUID, newName string) error {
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

func (r *mcpMemRegistry) SetArchived(_ context.Context, id uuid.UUID, archived bool) error {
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

func (r *mcpMemRegistry) SetOwner(_ context.Context, id uuid.UUID, owner uuid.UUID) error {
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

func (r *mcpMemRegistry) Delete(_ context.Context, id uuid.UUID) error {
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

func (r *mcpMemRegistry) List(context.Context) ([]workflow.RegistryEntry, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]workflow.RegistryEntry, 0, len(r.byName))
	for _, e := range r.byName {
		out = append(out, e)
	}
	return out, nil
}

// mcpFenceNewOwner is the distinct non-nil UUID the transfer tool names.
var mcpFenceNewOwner = uuid.MustParse("77777777-7777-7777-7777-777777777777")

// mcpFenceFixture is a server from NewServerWithDeps and RegisterAllTools
// over a real workflow.Service (with a library store) behind a held fake
// fence, seeded while the fence is clear. Both callers are admins and differ
// only in TokenID.
type mcpFenceFixture struct {
	srv        *adaptmcp.Server
	repo       *filesystem.WorkflowRepo
	svc        *workflow.Service
	reg        *mcpMemRegistry
	store      *fakePublishedStore
	fence      *mcpFence
	root       string
	token      uuid.UUID
	admin      identity.Identity
	tokenAdmin identity.Identity
}

func newMCPFenceFixture(t *testing.T) *mcpFenceFixture {
	t.Helper()
	root := t.TempDir()
	repo := filesystem.NewWorkflowRepo(root)
	reader := filesystem.NewFileReader(root)
	reg := newMCPMemRegistry()
	store := &fakePublishedStore{pub: map[string]workflow.Publication{}}
	svc := workflow.NewWorkflowService(repo, store)
	svc.SetRegistry(reg)
	svc.SetActiveInstanceCounter(mcpZeroCounter{})
	svc.SetLibraryStore(filesystem.NewLibraryStore(root))
	svc.SetScopedFileReader(reader)
	svc.SetGroupCheckers(gtProfiles, reader)
	token := uuid.New()
	fence := &mcpFence{}
	svc.SetWriteFence(fence)
	srv := adaptmcp.NewServerWithDeps("test", "0.0.0", &adaptmcp.Deps{
		Workflows:      repo,
		WorkflowSvc:    svc,
		FileReader:     reader,
		ProfileChecker: gtProfiles,
		Config:         &config.Config{},
	})
	adaptmcp.RegisterAllTools(srv)
	admin := identity.Identity{
		UserID:      mcpTestUserID,
		Username:    "fence-admin",
		Role:        identity.RoleAdmin,
		Departments: []string{"default"},
	}
	tokenAdmin := admin
	tokenAdmin.TokenID = token
	f := &mcpFenceFixture{
		srv: srv, repo: repo, svc: svc, reg: reg, store: store,
		fence: fence, root: root, token: token, admin: admin, tokenAdmin: tokenAdmin,
	}
	f.seed(t)
	return f
}

func (f *mcpFenceFixture) adminCtx() context.Context {
	return identity.WithIdentity(context.Background(), f.admin)
}

func (f *mcpFenceFixture) hold() {
	f.fence.held = true
	f.fence.token = f.token
}

// fenceToolManifest is a minimal valid workflow manifest.
func fenceToolManifest(name string, nodeIDs ...string) *workflow.Workflow {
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

func fenceToolManifestJSON(name string, nodeIDs ...string) string {
	data, err := json.Marshal(fenceToolManifest(name, nodeIDs...))
	if err != nil {
		panic(err)
	}
	return string(data)
}

// fenceToolBranches mirrors gtBaseManifest: four transform body nodes.
func fenceToolBranches(name string) *workflow.Workflow {
	return &workflow.Workflow{
		Name:        name,
		Description: "base",
		Author:      "t",
		Nodes: []workflow.Node{
			{ID: "a1", Type: workflow.NodeTypeTransform, Config: workflow.NodeConfig{Operations: []workflow.Operation{{Variable: "a", Operation: "set", Value: 1}}}},
			{ID: "b1", Type: workflow.NodeTypeTransform, Config: workflow.NodeConfig{Operations: []workflow.Operation{{Variable: "b", Operation: "set", Value: 1}}}},
			{ID: "done", Type: workflow.NodeTypeTransform, Config: workflow.NodeConfig{Operations: []workflow.Operation{{Variable: "ok", Operation: "set", Value: true}}}},
			{ID: "failed", Type: workflow.NodeTypeTransform, Config: workflow.NodeConfig{Operations: []workflow.Operation{{Variable: "ok", Operation: "set", Value: false}}}},
		},
		Edges: []workflow.Edge{},
	}
}

// seed builds the fixture's workflows and library files while the fence is
// clear, so every refusal and read targets real state.
func (f *mcpFenceFixture) seed(t *testing.T) {
	t.Helper()
	ctx := f.adminCtx()
	create := func(name string, wf *workflow.Workflow) {
		require.NoError(t, f.svc.Create(ctx, name, wf))
	}
	create("wf", fenceToolManifest("wf"))
	require.NoError(t, f.svc.WriteFile(ctx, "wf", "keep.md", []byte("keep-notes")))
	require.NoError(t, f.svc.WriteFile(ctx, "wf", "gone.md", []byte("gone-notes")))
	for _, name := range []string{"del", "ren", "dup", "arch", "xfer"} {
		create(name, fenceToolManifest(name))
	}
	create("unarch", fenceToolManifest("unarch"))
	require.NoError(t, f.svc.Archive(ctx, "unarch"))
	create("pub-src", fenceToolManifest("pub-src"))
	require.NoError(t, f.svc.Publish(ctx, "pub-src", "pub-a", workflow.VisibilityPublic, ""))
	create("pub-src2", fenceToolManifest("pub-src2"))
	require.NoError(t, f.svc.Publish(ctx, "pub-src2", "pub-b", workflow.VisibilityPublic, ""))
	create("grouped", fenceToolBranches("grouped"))
	require.NoError(t, f.svc.LibraryWrite(ctx, workflow.Private(mcpTestUserID), "seed-priv.md", []byte("private seed bytes")))
	require.NoError(t, f.svc.LibraryWrite(ctx, workflow.Shared(), "seed-shared.md", []byte("shared seed bytes")))
}

// treeSnapshot records every file under the workspace root with its bytes.
func (f *mcpFenceFixture) treeSnapshot(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(f.root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(f.root, path)
		if err != nil {
			return err
		}
		out[rel] = string(data)
		return nil
	})
	require.NoError(t, err)
	return out
}

func (f *mcpFenceFixture) storedPrivate(t *testing.T, name string) *workflow.Workflow {
	t.Helper()
	wf, err := f.repo.Load(context.Background(), workflow.Private(mcpTestUserID), name)
	require.NoError(t, err)
	return wf
}

func (f *mcpFenceFixture) exists(t *testing.T, sc workflow.Scope, name string) bool {
	t.Helper()
	ok, err := f.repo.Exists(context.Background(), sc, name)
	require.NoError(t, err)
	return ok
}

func (f *mcpFenceFixture) privateFile(t *testing.T, rel string) ([]byte, bool) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(f.root, "users", mcpTestUserID.String(), filepath.FromSlash(rel)))
	if os.IsNotExist(err) {
		return nil, false
	}
	require.NoError(t, err)
	return data, true
}

func (f *mcpFenceFixture) libFile(t *testing.T, sc workflow.Scope, rel string) ([]byte, bool) {
	t.Helper()
	base := filepath.Join(f.root, "shared")
	if sc.Kind == workflow.ScopePrivate {
		base = filepath.Join(f.root, "users", sc.OwnerID.String())
	}
	data, err := os.ReadFile(filepath.Join(base, "_lib", filepath.FromSlash(rel)))
	if os.IsNotExist(err) {
		return nil, false
	}
	require.NoError(t, err)
	return data, true
}

func (f *mcpFenceFixture) registryEntry(t *testing.T, name string) workflow.RegistryEntry {
	t.Helper()
	e, err := f.reg.Resolve(context.Background(), name)
	require.NoError(t, err)
	return e
}

// fenceAssertAuthored compares the authored manifest fields of got against
// want, never the stamped id or stored bytes.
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

func (f *mcpFenceFixture) call(t *testing.T, tool string, args map[string]any, caller identity.Identity) string {
	t.Helper()
	result := callToolWithIdentity(t, f.srv, tool, args, caller)
	return extractText(t, result)
}

func (f *mcpFenceFixture) callResult(t *testing.T, tool string, args map[string]any, caller identity.Identity) (bool, string) {
	t.Helper()
	result := callToolWithIdentity(t, f.srv, tool, args, caller)
	return result.IsError, extractText(t, result)
}

// TestWriteFence_Tools pins the MCP answer of every workflow and library write
// tool while the maintenance write fence is held: a tool error whose text
// carries the service sentinel for a caller without the named token (the
// sanitised lib texts for the @lib tools), nothing written, the same calls
// succeeding for the token's caller, and reads unaffected.
func TestWriteFence_Tools(t *testing.T) {
	refusals := []struct {
		tool string
		args map[string]any
	}{
		{"workflow_create", map[string]any{"manifest": fenceToolManifestJSON("refused-create")}},
		{"workflow_update", map[string]any{"name": "wf", "manifest": fenceToolManifestJSON("wf")}},
		{"workflow_delete", map[string]any{"name": "del"}},
		{"workflow_write_file", map[string]any{"name": "wf", "path": "refused.md", "content": "nope"}},
		{"workflow_delete_file", map[string]any{"name": "wf", "path": "keep.md"}},
		{"workflow_publish", map[string]any{"name": "pub-src", "publishedName": "pub-refused"}},
		{"workflow_set_visibility", map[string]any{"name": "pub-a", "visibility": "department", "department": "default"}},
		{"workflow_copy", map[string]any{"name": "pub-a", "newName": "refused-copy"}},
		{"workflow_rename", map[string]any{"name": "ren", "newName": "ren2"}},
		{"workflow_unpublish", map[string]any{"name": "pub-b"}},
		{"workflow_duplicate", map[string]any{"name": "dup", "newName": "dup2"}},
		{"workflow_archive", map[string]any{"name": "arch"}},
		{"workflow_unarchive", map[string]any{"name": "unarch"}},
		{"workflow_transfer_ownership", map[string]any{"name": "xfer", "newOwner": mcpFenceNewOwner.String()}},
		{"workflow_group_upsert", map[string]any{"name": "grouped", "group": gtBranchesGroup}},
		{"workflow_group_delete", map[string]any{"name": "grouped", "nodeId": "fanout"}},
	}
	libRefusals := []struct {
		tool string
		args map[string]any
		text string
	}{
		{"workflow_write_file", map[string]any{"name": "@lib", "scope": "private", "path": "new.md", "content": "nope"}, "failed to write library file"},
		{"workflow_write_file", map[string]any{"name": "@lib", "scope": "shared", "path": "new.md", "content": "nope"}, "failed to write library file"},
		{"workflow_delete_file", map[string]any{"name": "@lib", "scope": "private", "path": "seed-priv.md"}, "failed to delete library file"},
		{"workflow_delete_file", map[string]any{"name": "@lib", "scope": "shared", "path": "seed-shared.md"}, "failed to delete library file"},
	}

	t.Run("refused without the token, nothing written", func(t *testing.T) {
		f := newMCPFenceFixture(t)
		f.hold()
		before := f.treeSnapshot(t)

		for _, call := range refusals {
			t.Run(call.tool, func(t *testing.T) {
				isErr, text := f.callResult(t, call.tool, call.args, f.admin)
				assert.True(t, isErr, "the tool call is an error")
				assert.Contains(t, text, workflow.ErrWriteFenced.Error(), "the text carries the sentinel")
			})
		}
		for _, call := range libRefusals {
			t.Run(call.tool+" "+call.args["scope"].(string)+" "+call.args["path"].(string), func(t *testing.T) {
				isErr, text := f.callResult(t, call.tool, call.args, f.admin)
				assert.True(t, isErr, "the tool call is an error")
				assert.Equal(t, call.text, text, "the sanitised library text, without the code")
			})
		}

		after := f.treeSnapshot(t)
		assert.Equal(t, before, after, "nothing was written anywhere in the workspace")
		if b, ok := f.libFile(t, workflow.Private(mcpTestUserID), "seed-priv.md"); ok {
			assert.Equal(t, "private seed bytes", string(b), "the private library seed is byte-identical")
		}
		if b, ok := f.libFile(t, workflow.Shared(), "seed-shared.md"); ok {
			assert.Equal(t, "shared seed bytes", string(b), "the shared library seed is byte-identical")
		}
		_, added := f.libFile(t, workflow.Private(mcpTestUserID), "new.md")
		assert.False(t, added, "no file was added to the private library")
		_, added = f.libFile(t, workflow.Shared(), "new.md")
		assert.False(t, added, "no file was added to the shared library")
	})

	t.Run("the named token writes", func(t *testing.T) {
		f := newMCPFenceFixture(t)
		f.hold()
		steps := []struct {
			tool   string
			args   map[string]any
			verify func(t *testing.T, f *mcpFenceFixture)
		}{
			{"workflow_create", map[string]any{"manifest": fenceToolManifestJSON("created")}, func(t *testing.T, f *mcpFenceFixture) {
				fenceAssertAuthored(t, f.storedPrivate(t, "created"), fenceToolManifest("created"))
			}},
			{"workflow_update", map[string]any{"name": "wf", "manifest": fenceToolManifestJSON("wf", "n1", "n2")}, func(t *testing.T, f *mcpFenceFixture) {
				fenceAssertAuthored(t, f.storedPrivate(t, "wf"), fenceToolManifest("wf", "n1", "n2"))
			}},
			{"workflow_write_file", map[string]any{"name": "wf", "path": "new.md", "content": "token-bytes"}, func(t *testing.T, f *mcpFenceFixture) {
				b, ok := f.privateFile(t, "wf/new.md")
				require.True(t, ok)
				assert.Equal(t, "token-bytes", string(b), "the file is byte-identical to what was sent")
			}},
			{"workflow_delete_file", map[string]any{"name": "wf", "path": "gone.md"}, func(t *testing.T, f *mcpFenceFixture) {
				_, ok := f.privateFile(t, "wf/gone.md")
				assert.False(t, ok, "the file is absent")
			}},
			{"workflow_delete", map[string]any{"name": "del"}, func(t *testing.T, f *mcpFenceFixture) {
				assert.False(t, f.exists(t, workflow.Private(mcpTestUserID), "del"), "the workflow is absent")
			}},
			{"workflow_publish", map[string]any{"name": "pub-src", "publishedName": "pub-c"}, func(t *testing.T, f *mcpFenceFixture) {
				assert.True(t, f.exists(t, workflow.Shared(), "pub-c"), "the shared copy exists")
			}},
			{"workflow_set_visibility", map[string]any{"name": "pub-a", "visibility": "department", "department": "default"}, func(t *testing.T, f *mcpFenceFixture) {
				pub, ok := f.store.pub["pub-a"]
				require.True(t, ok)
				assert.Equal(t, workflow.VisibilityDepartment, pub.Visibility)
			}},
			{"workflow_copy", map[string]any{"name": "pub-a", "newName": "copied"}, func(t *testing.T, f *mcpFenceFixture) {
				assert.True(t, f.exists(t, workflow.Private(mcpTestUserID), "copied"), "the private copy exists")
			}},
			{"workflow_rename", map[string]any{"name": "ren", "newName": "ren2"}, func(t *testing.T, f *mcpFenceFixture) {
				assert.True(t, f.exists(t, workflow.Private(mcpTestUserID), "ren2"), "the new name exists")
				assert.False(t, f.exists(t, workflow.Private(mcpTestUserID), "ren"), "the old name is gone")
			}},
			{"workflow_unpublish", map[string]any{"name": "pub-b"}, func(t *testing.T, f *mcpFenceFixture) {
				assert.False(t, f.exists(t, workflow.Shared(), "pub-b"), "the shared copy is gone")
				_, ok := f.store.pub["pub-b"]
				assert.False(t, ok, "the publication is gone")
			}},
			{"workflow_duplicate", map[string]any{"name": "dup", "newName": "dup2"}, func(t *testing.T, f *mcpFenceFixture) {
				assert.True(t, f.exists(t, workflow.Private(mcpTestUserID), "dup2"), "the copy exists")
				assert.True(t, f.exists(t, workflow.Private(mcpTestUserID), "dup"), "the source is unchanged")
			}},
			{"workflow_archive", map[string]any{"name": "arch"}, func(t *testing.T, f *mcpFenceFixture) {
				assert.True(t, f.registryEntry(t, "arch").Archived, "the state changed")
			}},
			{"workflow_unarchive", map[string]any{"name": "unarch"}, func(t *testing.T, f *mcpFenceFixture) {
				assert.False(t, f.registryEntry(t, "unarch").Archived, "the state changed")
			}},
			{"workflow_transfer_ownership", map[string]any{"name": "xfer", "newOwner": mcpFenceNewOwner.String()}, func(t *testing.T, f *mcpFenceFixture) {
				e := f.registryEntry(t, "xfer")
				assert.Equal(t, mcpFenceNewOwner, e.OwnerID, "the registry owner is the new UUID")
				assert.True(t, f.exists(t, workflow.Private(mcpFenceNewOwner), "xfer"), "the workflow is in the new owner's folder")
			}},
			{"workflow_group_upsert", map[string]any{"name": "grouped", "group": gtBranchesGroup}, func(t *testing.T, f *mcpFenceFixture) {
				stored := f.storedPrivate(t, "grouped")
				found := false
				for _, n := range stored.Nodes {
					if n.ID == "fanout" {
						found = true
					}
				}
				assert.True(t, found, "the group is written in the stored manifest")
			}},
			{"workflow_group_delete", map[string]any{"name": "grouped", "nodeId": "fanout"}, func(t *testing.T, f *mcpFenceFixture) {
				stored := f.storedPrivate(t, "grouped")
				for _, n := range stored.Nodes {
					assert.NotEqual(t, "fanout", n.ID, "the group is gone from the stored manifest")
				}
			}},
			{"workflow_write_file", map[string]any{"name": "@lib", "scope": "private", "path": "new.md", "content": "lib-new-priv"}, func(t *testing.T, f *mcpFenceFixture) {
				b, ok := f.libFile(t, workflow.Private(mcpTestUserID), "new.md")
				require.True(t, ok)
				assert.Equal(t, "lib-new-priv", string(b), "the private library file is byte-identical")
			}},
			{"workflow_write_file", map[string]any{"name": "@lib", "scope": "shared", "path": "new.md", "content": "lib-new-shared"}, func(t *testing.T, f *mcpFenceFixture) {
				b, ok := f.libFile(t, workflow.Shared(), "new.md")
				require.True(t, ok)
				assert.Equal(t, "lib-new-shared", string(b), "the shared library file is byte-identical")
			}},
			{"workflow_delete_file", map[string]any{"name": "@lib", "scope": "private", "path": "seed-priv.md"}, func(t *testing.T, f *mcpFenceFixture) {
				_, ok := f.libFile(t, workflow.Private(mcpTestUserID), "seed-priv.md")
				assert.False(t, ok, "the private library file is absent")
			}},
			{"workflow_delete_file", map[string]any{"name": "@lib", "scope": "shared", "path": "seed-shared.md"}, func(t *testing.T, f *mcpFenceFixture) {
				_, ok := f.libFile(t, workflow.Shared(), "seed-shared.md")
				assert.False(t, ok, "the shared library file is absent")
			}},
		}
		for _, step := range steps {
			t.Run(step.tool+" "+toolArgsLabel(step.args), func(t *testing.T) {
				isErr, text := f.callResult(t, step.tool, step.args, f.tokenAdmin)
				assert.False(t, isErr, "the token's call succeeds: %s", text)
				step.verify(t, f)
			})
		}
	})

	t.Run("reads succeed without the token while held", func(t *testing.T) {
		f := newMCPFenceFixture(t)
		f.hold()

		isErr, text := f.callResult(t, "workflow_list", nil, f.admin)
		assert.False(t, isErr)
		assert.Contains(t, text, "wf", "the list names the workflow")

		isErr, text = f.callResult(t, "workflow_get", map[string]any{"name": "wf"}, f.admin)
		assert.False(t, isErr)
		var got workflow.Workflow
		require.NoError(t, json.Unmarshal([]byte(text), &got))
		fenceAssertAuthored(t, &got, fenceToolManifest("wf"))

		isErr, text = f.callResult(t, "workflow_list_files", map[string]any{"name": "wf"}, f.admin)
		assert.False(t, isErr)
		var files []string
		require.NoError(t, json.Unmarshal([]byte(text), &files))
		assert.Contains(t, files, "keep.md")

		isErr, text = f.callResult(t, "workflow_read_file", map[string]any{"name": "wf", "path": "keep.md"}, f.admin)
		assert.False(t, isErr)
		assert.Equal(t, "keep-notes", text, "the workflow file read is byte for byte")

		isErr, text = f.callResult(t, "workflow_read_file", map[string]any{"name": "@lib", "path": "seed-shared.md", "scope": "shared"}, f.admin)
		assert.False(t, isErr)
		assert.Equal(t, "shared seed bytes", text, "the library file read is byte for byte")

		isErr, text = f.callResult(t, "workflow_validate", map[string]any{"name": "wf"}, f.admin)
		assert.False(t, isErr)
		var vr struct {
			Valid  bool `json:"valid"`
			Errors []struct {
				Code     string `json:"code"`
				Severity string `json:"severity"`
			} `json:"errors"`
		}
		require.NoError(t, json.Unmarshal([]byte(text), &vr))
		assert.True(t, vr.Valid)
		for _, e := range vr.Errors {
			assert.Equal(t, "warning", e.Severity, "no hard finding in errors: %s", e.Code)
		}
	})
}

// toolArgsLabel names a step's target for the subtest title.
func toolArgsLabel(args map[string]any) string {
	if args == nil {
		return ""
	}
	if s, ok := args["scope"].(string); ok {
		if p, ok := args["path"].(string); ok {
			return s + " " + p
		}
		return s
	}
	if n, ok := args["name"].(string); ok {
		return n
	}
	return ""
}
