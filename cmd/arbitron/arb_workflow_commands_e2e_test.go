package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/arbcli"
	"github.com/arbitron/arbitron/domain/workflow"
)

func cliManifest(name, description string) string {
	return fmt.Sprintf(`{"name":%q,"description":%q,"author":"e2e","inputs":[],
 "nodes":[{"id":"start","type":"transform","entrypoint":true,"config":{"operations":[{"variable":"ratio","operation":"set","value":1.5}]}}],
 "edges":[]}`, name, description)
}

// createWorkflowViaArb creates name through `arb workflow create --file` and
// requires success.
func createWorkflowViaArb(t *testing.T, srv *arbServer, name string) {
	t.Helper()
	path := writeArbTempFile(t, name+".json", cliManifest(name, "authored through arb"))
	_, stderr, code := runArb(t, srv.URL, "", nil, "workflow", "create", "--file", path)
	require.Equal(t, arbcli.ExitOK, code, stderr)
}

func TestArbWorkflowCreateFromFileStoresWorkflow(t *testing.T) {
	srv := startArbServer(t)
	manifest := cliManifest("cli-wf", "authored through arb")
	path := writeArbTempFile(t, "wf.json", manifest)

	stdout, stderr, code := runArb(t, srv.URL, "", nil, "workflow", "create", "--file", path)

	ex := srv.LastAPI(t)
	requireArbBinding(t, ex, "workflow_create", nil)
	require.JSONEq(t, manifest, string(ex.Body))
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	require.Equal(t, arbcli.ExitOK, code)
	wf, err := srv.DS.workflowSvc.Load(adminCtxForLocalUser(t, srv.DS), "cli-wf")
	require.NoError(t, err)
	require.Equal(t, "authored through arb", wf.Description)
	require.Equal(t, 1, registryRows(t, srv.DS, "cli-wf"))
	require.Equal(t, "/api/v1/health", srv.All()[0].Path, "the handshake precedes the first API request")
}

func TestArbWorkflowCreateQuietPrintsOnlyName(t *testing.T) {
	srv := startArbServer(t)
	path := writeArbTempFile(t, "wf.json", cliManifest("cli-quiet", "quiet"))

	stdout, stderr, code := runArb(t, srv.URL, "", nil, "workflow", "create", "--file", path, "--quiet")

	require.Equal(t, arbcli.ExitOK, code, stderr)
	require.Equal(t, "cli-quiet\n", stdout)
	_, err := srv.DS.workflowSvc.Load(adminCtxForLocalUser(t, srv.DS), "cli-quiet")
	require.NoError(t, err)
}

func TestArbWorkflowCreateFromStdin(t *testing.T) {
	srv := startArbServer(t)
	manifest := cliManifest("cli-stdin", "from stdin")

	stdout, stderr, code := runArb(t, srv.URL, manifest, nil, "workflow", "create", "--file", "-")

	ex := srv.LastAPI(t)
	require.JSONEq(t, manifest, string(ex.Body))
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	wf, err := srv.DS.workflowSvc.Load(adminCtxForLocalUser(t, srv.DS), "cli-stdin")
	require.NoError(t, err)
	require.Equal(t, "from stdin", wf.Description)
}

func TestArbWorkflowListAndGetPreserveRESTValues(t *testing.T) {
	srv := startArbServer(t)
	createWorkflowViaArb(t, srv, "cli-wf")

	srv.Reset()
	stdout, stderr, code := runArb(t, srv.URL, "", nil, "workflow", "list")
	ex := srv.LastAPI(t)
	requireArbBinding(t, ex, "workflow_list", nil)
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	require.Contains(t, stdout, `"cli-wf"`)

	srv.Reset()
	stdout, stderr, code = runArb(t, srv.URL, "", nil, "workflow", "get", "cli-wf")
	ex = srv.LastAPI(t)
	requireArbBinding(t, ex, "workflow_get", map[string]string{"name": "cli-wf"})
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	require.Contains(t, ex.RawQuery, "result=json", "workflow_get selects its canonical summary binding")
	var view map[string]json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(stdout), &view))
	require.Contains(t, view, "arrangement", "retained workflow_get derived information must reach CLI")
	require.Contains(t, stdout, `"value":1.5`, "the numeric lexeme REST returned is preserved")

	srv.Reset()
	stdout, stderr, code = runArbTerminal(t, srv.URL, "workflow", "get", "cli-wf")
	require.Equal(t, arbcli.ExitOK, code, stderr)
	require.Equal(t, arbIndentJSON(t, srv.LastAPI(t).RespBody)+"\n", stdout)
}

func TestArbWorkflowListWindowIsForwarded(t *testing.T) {
	srv := startArbServer(t)
	createWorkflowViaArb(t, srv, "cli-a")
	createWorkflowViaArb(t, srv, "cli-b")

	srv.Reset()
	stdout, stderr, code := runArb(t, srv.URL, "", nil, "workflow", "list", "--limit", "1", "--offset", "1")

	ex := srv.LastAPI(t)
	require.Equal(t, "limit=1&offset=1", ex.RawQuery)
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	var page []map[string]any
	require.NoError(t, json.Unmarshal([]byte(stdout), &page))
	require.Len(t, page, 1)
	require.Len(t, srv.API(), 1, "one page only: no automatic paging")
}

func TestArbWorkflowUpdateValidateDelete(t *testing.T) {
	srv := startArbServer(t)
	ctx := adminCtxForLocalUser(t, srv.DS)
	createWorkflowViaArb(t, srv, "cli-wf")

	updated := cliManifest("cli-wf", "revised through arb")
	srv.Reset()
	stdout, stderr, code := runArb(t, srv.URL, "", nil, "workflow", "update", "cli-wf", "--file", writeArbTempFile(t, "u.json", updated))
	ex := srv.LastAPI(t)
	requireArbBinding(t, ex, "workflow_update", map[string]string{"name": "cli-wf"})
	require.JSONEq(t, updated, string(ex.Body))
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	wf, err := srv.DS.workflowSvc.Load(ctx, "cli-wf")
	require.NoError(t, err)
	require.Equal(t, "revised through arb", wf.Description)

	srv.Reset()
	stdout, stderr, code = runArb(t, srv.URL, "", nil, "workflow", "validate", "cli-wf")
	ex = srv.LastAPI(t)
	requireArbBinding(t, ex, "workflow_validate", map[string]string{"name": "cli-wf"})
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	require.Contains(t, stdout, `"valid":true`)

	srv.Reset()
	stdout, stderr, code = runArb(t, srv.URL, "", nil, "workflow", "delete", "cli-wf")
	ex = srv.LastAPI(t)
	requireArbBinding(t, ex, "workflow_delete", map[string]string{"name": "cli-wf"})
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	require.Equal(t, arbcli.ExitOK, code)
	_, err = srv.DS.workflowSvc.Load(ctx, "cli-wf")
	require.ErrorIs(t, err, workflow.ErrNotFound)
}

func TestArbWorkflowFilesRoundTripNestedPath(t *testing.T) {
	srv := startArbServer(t)
	createWorkflowViaArb(t, srv, "cli-wf")
	params := map[string]string{"name": "cli-wf", "*": "prompts/review.md"}
	content := "Review {{topic}} carefully.\n"

	srv.Reset()
	stdout, stderr, code := runArb(t, srv.URL, content, nil, "workflow", "files", "write", "cli-wf", "prompts/review.md")
	ex := srv.LastAPI(t)
	requireArbBinding(t, ex, "workflow_write_file", params)
	require.Equal(t, content, string(ex.Body), "file content is the raw request body")
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	onDisk, err := os.ReadFile(filepath.Join(privateDir(srv.WorkspaceDir, "cli-wf"), "prompts", "review.md"))
	require.NoError(t, err)
	require.Equal(t, content, string(onDisk))

	srv.Reset()
	stdout, stderr, code = runArb(t, srv.URL, "", nil, "workflow", "files", "read", "cli-wf", "prompts/review.md")
	ex = srv.LastAPI(t)
	requireArbBinding(t, ex, "workflow_read_file", params)
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	var fc struct {
		Workflow string `json:"workflow"`
		Path     string `json:"path"`
		Content  string `json:"content"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &fc))
	require.Equal(t, content, fc.Content)
	require.Equal(t, "prompts/review.md", fc.Path)

	srv.Reset()
	stdout, stderr, code = runArb(t, srv.URL, "", nil, "workflow", "files", "list", "cli-wf")
	ex = srv.LastAPI(t)
	requireArbBinding(t, ex, "workflow_list_files", map[string]string{"name": "cli-wf"})
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	require.Contains(t, stdout, "prompts/review.md")

	fromFile := writeArbTempFile(t, "notes.md", "second revision\n")
	_, stderr, code = runArb(t, srv.URL, "", nil, "workflow", "files", "write", "cli-wf", "prompts/review.md", "--file", fromFile)
	require.Equal(t, arbcli.ExitOK, code, stderr)
	onDisk, err = os.ReadFile(filepath.Join(privateDir(srv.WorkspaceDir, "cli-wf"), "prompts", "review.md"))
	require.NoError(t, err)
	require.Equal(t, "second revision\n", string(onDisk))

	srv.Reset()
	stdout, stderr, code = runArb(t, srv.URL, "", nil, "workflow", "files", "delete", "cli-wf", "prompts/review.md")
	ex = srv.LastAPI(t)
	requireArbBinding(t, ex, "workflow_delete_file", params)
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	require.Equal(t, arbcli.ExitOK, code)
	_, err = os.Stat(filepath.Join(privateDir(srv.WorkspaceDir, "cli-wf"), "prompts", "review.md"))
	require.True(t, os.IsNotExist(err))
}

// A wildcard file path is escaped segment by segment by arb and decoded by the
// real router: spaces and non-ASCII characters must reach the stored file name
// unchanged, in both the private workflow and @lib scopes.
func TestArbWorkflowFilesRoundTripSpaceAndUnicodePath(t *testing.T) {
	srv := startArbServer(t)
	createWorkflowViaArb(t, srv, "cli-wf")
	const path = "prompts/résumé notes.md"
	content := "Résumé ✓\n"

	srv.Reset()
	stdout, stderr, code := runArb(t, srv.URL, content, nil, "workflow", "files", "write", "cli-wf", path)
	ex := srv.LastAPI(t)
	requireArbBinding(t, ex, "workflow_write_file", map[string]string{"name": "cli-wf", "*": path})
	require.Equal(t, "/api/v1/workflows/cli-wf/files/prompts/r%C3%A9sum%C3%A9%20notes.md", ex.Path)
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	require.Equal(t, arbcli.ExitOK, code, stderr)
	onDisk, err := os.ReadFile(filepath.Join(privateDir(srv.WorkspaceDir, "cli-wf"), "prompts", "résumé notes.md"))
	require.NoError(t, err)
	require.Equal(t, content, string(onDisk))

	srv.Reset()
	stdout, stderr, code = runArb(t, srv.URL, "", nil, "workflow", "files", "read", "cli-wf", path)
	require.Equal(t, arbcli.ExitOK, code, stderr)
	var fc struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &fc))
	require.Equal(t, path, fc.Path)
	require.Equal(t, content, fc.Content)
}

func TestArbLibraryFilesRoundTripMatchesMCP(t *testing.T) {
	srv := startArbServer(t)
	ctx := adminCtxForLocalUser(t, srv.DS)
	mcp := newMCPServer(srv.DS)
	content := "Shared reviewer checklist.\n"
	params := map[string]string{"name": "@lib", "*": "prompts/checklist.md"}

	srv.Reset()
	stdout, stderr, code := runArb(t, srv.URL, content, nil, "workflow", "files", "write", "@lib", "prompts/checklist.md", "--file", "-", "--scope", "private")
	ex := srv.LastAPI(t)
	requireArbBinding(t, ex, "workflow_write_file", params)
	require.Contains(t, ex.RawQuery, "scope=private")
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	require.Equal(t, arbcli.ExitOK, code)
	res := callMCPTool(t, mcp, ctx, "workflow_read_file", map[string]any{"name": "@lib", "path": "prompts/checklist.md"})
	require.False(t, res.IsError, mcpText(t, res))
	require.Equal(t, content, mcpFileContent(t, res).Content, "the library file arb wrote is what MCP reads")

	srv.Reset()
	stdout, stderr, code = runArb(t, srv.URL, "", nil, "workflow", "files", "read", "@lib", "prompts/checklist.md")
	ex = srv.LastAPI(t)
	requireArbBinding(t, ex, "workflow_read_file", params)
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	require.Contains(t, stdout, `"content":"Shared reviewer checklist.\n"`)

	srv.Reset()
	stdout, stderr, code = runArb(t, srv.URL, "", nil, "workflow", "files", "list", "@lib", "--limit", "1", "--offset", "0")
	ex = srv.LastAPI(t)
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	var listing struct {
		Private []string `json:"private"`
		Shared  []string `json:"shared"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &listing))
	require.Contains(t, listing.Private, "prompts/checklist.md")
	require.Equal(t, "limit=1&offset=0", ex.RawQuery)
	require.LessOrEqual(t, len(listing.Private), 1)
	require.LessOrEqual(t, len(listing.Shared), 1)

	srv.Reset()
	stdout, stderr, code = runArb(t, srv.URL, "", nil, "workflow", "files", "delete", "@lib", "prompts/checklist.md", "--scope", "private")
	ex = srv.LastAPI(t)
	requireArbBinding(t, ex, "workflow_delete_file", params)
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	require.Equal(t, arbcli.ExitOK, code)
	res = callMCPTool(t, mcp, ctx, "workflow_read_file", map[string]any{"name": "@lib", "path": "prompts/checklist.md"})
	require.True(t, res.IsError, "the deleted library file is gone for MCP too")
}

func TestArbWorkflowPublishVisibilityCopy(t *testing.T) {
	srv := startArbServer(t)
	createWorkflowViaArb(t, srv, "cli-wf")

	srv.Reset()
	stdout, stderr, code := runArb(t, srv.URL, "", nil, "workflow", "publish", "cli-wf", "--published-name", "cli-shared", "--visibility", "public")
	ex := srv.LastAPI(t)
	requireArbBinding(t, ex, "workflow_publish", map[string]string{"name": "cli-wf"})
	require.Equal(t, map[string]any{"publishedName": "cli-shared", "visibility": "public"}, arbBodyJSON(t, ex))
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	require.Equal(t, arbcli.ExitOK, code)
	ctx := adminCtxForLocalUser(t, srv.DS)
	published, err := srv.DS.workflowSvc.LoadExact(ctx, workflow.Shared(), "cli-shared")
	require.NoError(t, err)
	require.Equal(t, "cli-shared", published.Name)

	srv.Reset()
	stdout, stderr, code = runArb(t, srv.URL, "", nil, "workflow", "set-visibility", "cli-shared", "--visibility", "department", "--department", "cli-team")
	ex = srv.LastAPI(t)
	requireArbBinding(t, ex, "workflow_set_visibility", map[string]string{"name": "cli-shared"})
	require.Equal(t, map[string]any{"visibility": "department", "department": "cli-team"}, arbBodyJSON(t, ex))
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	require.Equal(t, arbcli.ExitOK, code)
	publication, found, err := srv.DS.publishedRepo.PublicationOf(ctx, "cli-shared")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, workflow.VisibilityDepartment, publication.Visibility)
	require.Equal(t, "cli-team", publication.Department)

	srv.Reset()
	stdout, stderr, code = runArb(t, srv.URL, "", nil, "workflow", "copy", "cli-shared", "--new-name", "cli-copy")
	ex = srv.LastAPI(t)
	requireArbBinding(t, ex, "workflow_copy", map[string]string{"name": "cli-shared"})
	require.Equal(t, map[string]any{"newName": "cli-copy"}, arbBodyJSON(t, ex))
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	require.Equal(t, arbcli.ExitOK, code)
	_, err = os.Stat(filepath.Join(privateDir(srv.WorkspaceDir, "cli-copy"), "workflow.json"))
	require.NoError(t, err, "the private copy is on disk")
}

func TestArbWorkflowCreationAliasesQuietStoreWorkflows(t *testing.T) {
	srv := startArbServer(t)
	ctx := adminCtxForLocalUser(t, srv.DS)
	createWorkflowViaArb(t, srv, "cli-source")
	source, err := srv.DS.workflowSvc.Load(ctx, "cli-source")
	require.NoError(t, err)
	require.NotEqual(t, uuid.Nil, source.ID)

	steps := []struct {
		verb, from, flag, name string
		scope                  workflow.Scope
	}{
		{"publish", "cli-source", "--published-name", "cli-published", workflow.Shared()},
		{"copy", "cli-published", "--new-name", "cli-copied", workflow.Private(localDefaultUser)},
		{"duplicate", "cli-source", "--new-name", "cli-duplicated", workflow.Private(localDefaultUser)},
	}
	for _, step := range steps {
		t.Run(step.verb, func(t *testing.T) {
			srv.Reset()
			stdout, stderr, code := runArb(t, srv.URL, "", nil,
				"workflow", step.verb, step.from, step.flag, step.name, "--quiet")
			require.Equal(t, arbcli.ExitOK, code, stderr)
			require.Empty(t, stderr)
			require.Equal(t, step.name+"\n", stdout)
			requireArbBinding(t, srv.LastAPI(t), "workflow_"+step.verb, map[string]string{"name": step.from})
			stored, err := srv.DS.workflowSvc.LoadExact(ctx, step.scope, step.name)
			require.NoError(t, err)
			require.Equal(t, step.name, stored.Name)
			require.Equal(t, source.Description, stored.Description)
			require.Equal(t, source.Nodes, stored.Nodes)
			require.NotEqual(t, uuid.Nil, stored.ID)
			if step.verb == "duplicate" {
				require.NotEqual(t, source.ID, stored.ID, "duplicate must allocate a new identity")
				require.Equal(t, 1, registryRows(t, srv.DS, step.name))
			}

			// A refused creation emits no identifier and leaves the object intact.
			srv.Reset()
			stdout, stderr, code = runArb(t, srv.URL, "", nil,
				"workflow", step.verb, "no-such-workflow", step.flag, step.name, "--quiet")
			require.Equal(t, arbcli.ExitNotFound, code, stderr)
			require.Empty(t, stdout)
			require.Equal(t, 404, decodeArbError(t, stderr).Status)
			after, err := srv.DS.workflowSvc.LoadExact(ctx, step.scope, step.name)
			require.NoError(t, err)
			require.Equal(t, stored, after)

			srv.Reset()
			stdout, stderr, code = runArb(t, srv.URL, "", nil, "workflow", step.verb, step.from, "--quiet")
			require.Equal(t, arbcli.ExitUsage, code, stderr)
			require.Empty(t, stdout)
			require.Equal(t, "USAGE", decodeArbError(t, stderr).Code)
			requireNoArbRequests(t, srv)
		})
	}
}

func TestArbWorkflowAdminLifecycleAndAudit(t *testing.T) {
	srv := startArbServer(t)
	ctx := adminCtxForLocalUser(t, srv.DS)
	createWorkflowViaArb(t, srv, "cli-wf")
	newOwner := uuid.New()

	type step struct {
		args   []string
		tool   string
		params map[string]string
		body   map[string]any
		sink   func(t *testing.T)
	}
	steps := []step{
		{[]string{"workflow", "rename", "cli-wf", "--new-name", "cli-renamed"}, "workflow_rename",
			map[string]string{"name": "cli-wf"}, map[string]any{"newName": "cli-renamed"},
			func(t *testing.T) {
				_, err := srv.DS.workflowSvc.Load(ctx, "cli-renamed")
				require.NoError(t, err)
			}},
		{[]string{"workflow", "duplicate", "cli-renamed", "--new-name", "cli-dup"}, "workflow_duplicate",
			map[string]string{"name": "cli-renamed"}, map[string]any{"newName": "cli-dup"},
			func(t *testing.T) {
				_, err := srv.DS.workflowSvc.Load(ctx, "cli-dup")
				require.NoError(t, err)
			}},
		{[]string{"workflow", "archive", "cli-dup"}, "workflow_archive", map[string]string{"name": "cli-dup"}, nil,
			func(t *testing.T) { require.Equal(t, 1, workflowArchivedFlag(t, srv.DS, "cli-dup")) }},
		{[]string{"workflow", "unarchive", "cli-dup"}, "workflow_unarchive", map[string]string{"name": "cli-dup"}, nil,
			func(t *testing.T) { require.Equal(t, 0, workflowArchivedFlag(t, srv.DS, "cli-dup")) }},
		{[]string{"workflow", "publish", "cli-dup", "--published-name", "cli-dup-shared"}, "workflow_publish",
			map[string]string{"name": "cli-dup"}, map[string]any{"publishedName": "cli-dup-shared"},
			func(t *testing.T) {
				_, err := srv.DS.workflowSvc.LoadExact(ctx, workflow.Shared(), "cli-dup-shared")
				require.NoError(t, err)
			}},
		{[]string{"workflow", "unpublish", "cli-dup-shared"}, "workflow_unpublish", map[string]string{"name": "cli-dup-shared"}, nil,
			func(t *testing.T) {
				_, found, err := srv.DS.publishedRepo.PublicationOf(ctx, "cli-dup-shared")
				require.NoError(t, err)
				require.False(t, found)
				_, err = srv.DS.workflowSvc.LoadExact(ctx, workflow.Shared(), "cli-dup-shared")
				require.ErrorIs(t, err, workflow.ErrNotFound)
			}},
		{[]string{"workflow", "audit", "cli-renamed", "--limit", "1", "--offset", "0"}, "workflow_audit", map[string]string{"name": "cli-renamed"}, nil,
			func(t *testing.T) {
				var events []struct{ Target, Action string }
				require.NoError(t, json.Unmarshal(srv.LastAPI(t).RespBody, &events))
				require.Len(t, events, 1)
				require.Equal(t, "cli-renamed", events[0].Target)
				require.Equal(t, "workflow.rename", events[0].Action)
			}},
		{[]string{"workflow", "transfer-ownership", "cli-dup", "--new-owner", newOwner.String()}, "workflow_transfer_ownership",
			map[string]string{"name": "cli-dup"}, map[string]any{"newOwner": newOwner.String()},
			func(t *testing.T) {
				moved, err := srv.DS.workflowSvc.LoadAs(ctx, newOwner, "cli-dup")
				require.NoError(t, err)
				require.Equal(t, "cli-dup", moved.Name)
				require.NoDirExists(t, privateDir(srv.WorkspaceDir, "cli-dup"))
				var owner string
				require.NoError(t, srv.DS.db.QueryRow("SELECT owner_id FROM workflow_identity WHERE name = ?", "cli-dup").Scan(&owner))
				require.Equal(t, newOwner.String(), owner)
			}},
	}
	for _, s := range steps {
		srv.Reset()
		stdout, stderr, code := runArb(t, srv.URL, "", nil, s.args...)
		ex := srv.LastAPI(t)
		requireArbBinding(t, ex, s.tool, s.params)
		if s.body != nil {
			require.Equal(t, s.body, arbBodyJSON(t, ex), strings.Join(s.args, " "))
		}
		requireArbMirrorsREST(t, ex, stdout, stderr, code)
		require.Equal(t, arbcli.ExitOK, code, stderr)
		if s.sink != nil {
			s.sink(t)
		}
	}
}

func TestArbWorkflowStatsTimesAndUsage(t *testing.T) {
	srv := startArbServer(t)
	createWorkflowViaArb(t, srv, "cli-wf")

	srv.Reset()
	stdout, stderr, code := runArb(t, srv.URL, "", nil, "workflow", "stats", "cli-wf",
		"--from", "2026-01-01T00:00:00Z", "--to", "2026-12-31T23:59:59Z")
	ex := srv.LastAPI(t)
	requireArbBinding(t, ex, "workflow_stats", map[string]string{"name": "cli-wf"})
	require.Equal(t, "from=2026-01-01T00%3A00%3A00Z&to=2026-12-31T23%3A59%3A59Z", ex.RawQuery)
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	require.Equal(t, arbcli.ExitOK, code)

	srv.Reset()
	stdout, stderr, code = runArb(t, srv.URL, "", nil, "workflow", "stats", "cli-wf", "--from", "yesterday")
	require.Equal(t, arbcli.ExitUsage, code)
	require.Empty(t, stdout)
	require.Equal(t, "USAGE", decodeArbError(t, stderr).Code)
	requireNoArbRequests(t, srv)
}

const cliBranchesManifest = `{"name":"cli-branches","description":"group host","author":"e2e","inputs":[],
 "nodes":[
  {"id":"a1","type":"transform","config":{"operations":[{"variable":"a","operation":"set","value":1}]}},
  {"id":"b1","type":"transform","config":{"operations":[{"variable":"b","operation":"set","value":2}]}},
  {"id":"done","type":"transform","config":{"operations":[{"variable":"ok","operation":"set","value":true}]}},
  {"id":"failed","type":"transform","config":{"operations":[{"variable":"ok","operation":"set","value":false}]}}
 ],"edges":[]}`

const cliFanoutGroup = `{"nodeId":"fanout","label":"Fan out","entrypoint":true,
 "config":{"form":"branches","tasks":[{"key":"second","entry":"b1"},{"key":"first","entry":"a1"}],
   "completionRule":"first_success","unfinishedBehavior":"cancel_unfinished","gatherMode":"results"},
 "successTarget":"done","failureTarget":"failed"}`

func arbGroupNode(t *testing.T, srv *arbServer, workflowName, nodeID string) *workflow.Node {
	t.Helper()
	wf, err := srv.DS.workflowSvc.Load(adminCtxForLocalUser(t, srv.DS), workflowName)
	require.NoError(t, err)
	for i := range wf.Nodes {
		if wf.Nodes[i].ID == nodeID {
			return &wf.Nodes[i]
		}
	}
	return nil
}

func TestArbWorkflowGroupUpsertGetDelete(t *testing.T) {
	srv := startArbServer(t)
	_, stderr, code := runArb(t, srv.URL, cliBranchesManifest, nil, "workflow", "create", "--file", "-")
	require.Equal(t, arbcli.ExitOK, code, stderr)
	params := map[string]string{"name": "cli-branches", "nodeId": "fanout"}

	srv.Reset()
	stdout, stderr, code := runArb(t, srv.URL, "", nil, "workflow", "group", "upsert", "cli-branches", "fanout",
		"--file", writeArbTempFile(t, "group.json", cliFanoutGroup))
	ex := srv.LastAPI(t)
	requireArbBinding(t, ex, "workflow_group_upsert", params)
	require.JSONEq(t, cliFanoutGroup, string(ex.Body))
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	require.Equal(t, arbcli.ExitOK, code)
	node := arbGroupNode(t, srv, "cli-branches", "fanout")
	require.NotNil(t, node, "the upserted group is stored")
	require.Equal(t, workflow.NodeTypeParallelGroup, node.Type)
	require.NotNil(t, node.Config.Group)
	require.Equal(t, "second", node.Config.Group.Tasks[0].Key)
	require.Equal(t, "first", node.Config.Group.Tasks[1].Key)

	srv.Reset()
	stdout, stderr, code = runArb(t, srv.URL, "", nil, "workflow", "group", "get", "cli-branches", "fanout")
	ex = srv.LastAPI(t)
	requireArbBinding(t, ex, "workflow_group_get", params)
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	require.Equal(t, arbcli.ExitOK, code)
	require.Contains(t, stdout, `"fanout"`)

	srv.Reset()
	stdout, stderr, code = runArb(t, srv.URL, "", nil, "workflow", "group", "delete", "cli-branches", "fanout")
	ex = srv.LastAPI(t)
	requireArbBinding(t, ex, "workflow_group_delete", params)
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	require.Equal(t, arbcli.ExitOK, code)
	require.Nil(t, arbGroupNode(t, srv, "cli-branches", "fanout"), "the deleted group is gone")
}

func TestArbWorkflowGroupGetWithoutNodeIDListsGroups(t *testing.T) {
	srv := startArbServer(t)
	_, stderr, code := runArb(t, srv.URL, cliBranchesManifest, nil, "workflow", "create", "--file", "-")
	require.Equal(t, arbcli.ExitOK, code, stderr)
	_, stderr, code = runArb(t, srv.URL, cliFanoutGroup, nil, "workflow", "group", "upsert", "cli-branches", "fanout", "--file", "-")
	require.Equal(t, arbcli.ExitOK, code, stderr)

	srv.Reset()
	stdout, stderr, code := runArb(t, srv.URL, "", nil, "workflow", "group", "get", "cli-branches", "--limit", "1", "--offset", "0")
	ex := srv.LastAPI(t)
	requireArbBinding(t, ex, "workflow_group_get", map[string]string{"name": "cli-branches"})
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	require.Equal(t, arbcli.ExitOK, code)
	require.Contains(t, stdout, `"fanout"`)
	require.Equal(t, "limit=1&offset=0", ex.RawQuery)
	srv.Reset()
	_, stderr, code = runArb(t, srv.URL, "", nil, "workflow", "group", "get", "cli-branches", "fanout", "--limit", "1")
	require.Equal(t, arbcli.ExitUsage, code, stderr)
	requireNoArbRequests(t, srv)
}

func TestArbWorkflowLayoutRetrySendsExpectedRevision(t *testing.T) {
	srv := startArbServer(t)
	createWorkflowViaArb(t, srv, "cli-wf")

	srv.Reset()
	stdout, stderr, code := runArb(t, srv.URL, "", nil, "workflow", "layout", "retry", "cli-wf", "--expected-revision", "rev-from-get")

	ex := srv.LastAPI(t)
	requireArbBinding(t, ex, "workflow_layout_retry", map[string]string{"name": "cli-wf"})
	require.Equal(t, map[string]any{"expectedRevision": "rev-from-get"}, arbBodyJSON(t, ex))
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
}

func TestArbWorkflowNameNeedingEscapeReachesServer(t *testing.T) {
	srv := startArbServer(t)
	_, stderr, code := runArb(t, srv.URL, cliManifest("cli wf", "spaced"), nil, "workflow", "create", "--file", "-")
	require.Equal(t, arbcli.ExitOK, code, stderr)

	srv.Reset()
	stdout, stderr, code := runArb(t, srv.URL, "", nil, "workflow", "get", "cli wf")

	ex := srv.LastAPI(t)
	requireArbBinding(t, ex, "workflow_get", map[string]string{"name": "cli wf"})
	require.Equal(t, "/api/v1/workflows/cli%20wf", ex.Path)
	requireArbMirrorsREST(t, ex, stdout, stderr, code)
	require.Contains(t, stdout, `"description":"spaced"`)
}

func TestArbWorkflowErrorsMapToExitCodes(t *testing.T) {
	srv := startArbServer(t)
	createWorkflowViaArb(t, srv, "cli-wf")

	cases := []struct {
		name   string
		stdin  string
		args   []string
		exit   int
		status int
	}{
		{"missing workflow is 404", "", []string{"workflow", "get", "no-such-workflow"}, arbcli.ExitNotFound, 404},
		{"duplicate create is 409", cliManifest("cli-wf", "again"), []string{"workflow", "create", "--file", "-"}, arbcli.ExitRejected, 409},
		{"invalid name is 400", cliManifest("bad/name", "slash"), []string{"workflow", "create", "--file", "-"}, arbcli.ExitRejected, 400},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv.Reset()
			stdout, stderr, code := runArb(t, srv.URL, tc.stdin, nil, tc.args...)
			ex := srv.LastAPI(t)
			require.Equal(t, tc.status, ex.Status)
			require.Equal(t, tc.exit, code, stderr)
			requireArbMirrorsREST(t, ex, stdout, stderr, code)
		})
	}
}

func TestArbWorkflowUsageErrorsSendNoRequest(t *testing.T) {
	srv := startArbServer(t)
	missing := filepath.Join(t.TempDir(), "absent.json")
	cases := []struct {
		name  string
		stdin string
		args  []string
	}{
		{"missing positional", "", []string{"workflow", "get"}},
		{"missing required document", "", []string{"workflow", "create"}},
		{"unreadable document", "", []string{"workflow", "create", "--file", missing}},
		{"invalid JSON document", "{not json", []string{"workflow", "create", "--file", "-"}},
		{"negative limit", "", []string{"workflow", "list", "--limit", "-1"}},
		{"negative offset", "", []string{"workflow", "list", "--offset", "-3"}},
		{"group upsert without node id", cliFanoutGroup, []string{"workflow", "group", "upsert", "cli-branches", "--file", "-"}},
		{"unknown flag", "", []string{"workflow", "list", "--no-such-flag"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv.Reset()
			stdout, stderr, code := runArb(t, srv.URL, tc.stdin, nil, tc.args...)
			require.Equal(t, arbcli.ExitUsage, code, stderr)
			require.Empty(t, stdout)
			require.Equal(t, "USAGE", decodeArbError(t, stderr).Code)
			requireNoArbRequests(t, srv)
		})
	}
}

func TestArbWorkflowCommandsMatchMCPSchema(t *testing.T) {
	requireArbCommandsMatchMCP(t,
		"workflow_list", "workflow_get", "workflow_create", "workflow_update", "workflow_delete",
		"workflow_validate", "workflow_list_files", "workflow_read_file", "workflow_write_file",
		"workflow_delete_file", "workflow_publish", "workflow_set_visibility", "workflow_copy",
		"workflow_rename", "workflow_unpublish", "workflow_duplicate", "workflow_archive",
		"workflow_unarchive", "workflow_transfer_ownership", "workflow_audit", "workflow_stats",
		"workflow_group_upsert", "workflow_group_get", "workflow_group_delete", "workflow_layout_retry",
	)
}
