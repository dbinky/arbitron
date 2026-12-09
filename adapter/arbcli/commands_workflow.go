package arbcli

import (
	"context"
	"strings"

	"github.com/arbitron/arbitron/adapter/apiparity"
)

// runWorkflowGroupGet is the workflow_group_get composite (C13). Its optional
// node id cannot be a generic path argument, so it picks the row's JSON
// binding with {nodeId} when one is given and the one without it otherwise.
func runWorkflowGroupGet(ctx context.Context, rc *RunContext, args []string) error {
	built, err := rc.BuildRequest(args) // validates <name> and a non-empty [nodeId] first
	if err != nil {
		return err
	}
	row, ok := apiparity.Lookup("workflow_group_get")
	if !ok {
		return NewInternalError("no parity row for workflow_group_get")
	}
	params := map[string]string{"name": built.PathParams["name"]}
	withNode := len(args) > 1
	if withNode && (built.Query.Has("limit") || built.Query.Has("offset")) {
		return NewUsageError("limit and offset apply only when nodeId is omitted")
	}
	if withNode {
		params["nodeId"] = args[1]
	}
	for _, b := range row.REST {
		if b.Role != "" || b.Result != apiparity.ResultJSON {
			continue
		}
		if strings.Contains(b.Path, "{nodeId}") == withNode {
			resp, err := rc.Call(ctx, b, params, built.Query, nil)
			if err != nil {
				return err
			}
			return rc.Emit(resp, "")
		}
	}
	if withNode {
		return NewInternalError("parity row workflow_group_get has no JSON binding GET /workflows/{name}/groups/{nodeId}")
	}
	return NewInternalError("parity row workflow_group_get has no JSON binding GET /workflows/{name}/groups (list all groups)")
}

// workflowCommands returns the command-table entries for workflow authoring,
// workflow files and the @lib library, parallel groups, workflow layout retry,
// the admin lifecycle, audit, stats, publish, visibility and copy. Each entry
// names its parity row by MCP tool; the HTTP binding comes from
// apiparity.Lookup(Tool) and is never repeated here.
func workflowCommands() []Command {
	return []Command{
		{
			Path:  []string{"workflow", "list"},
			Tool:  "workflow_list",
			Short: "List all available workflow definitions",
			Args: []Arg{
				{Name: "limit", Type: "number", Description: "Maximum rows to return (one page; no automatic paging)", Source: SourceWindow, Flag: "limit", Dest: DestQuery, DestName: "limit"},
				{Name: "offset", Type: "number", Description: "Rows to skip before the page starts", Source: SourceWindow, Flag: "offset", Dest: DestQuery, DestName: "offset"},
			},
		},
		{
			Path:  []string{"workflow", "get"},
			Tool:  "workflow_get",
			Short: "Load a workflow definition by name",
			Args: []Arg{
				{Name: "name", Type: "string", Required: true, Description: "Workflow name", Source: SourcePositional, Dest: DestPath, DestName: "name"},
			},
		},
		{
			Path:       []string{"workflow", "create"},
			Tool:       "workflow_create",
			QuietField: "name",
			Short:      "Create a new workflow definition from a JSON manifest document",
			Args: []Arg{
				{Name: "manifest", Type: TypeObject, Required: true, Description: "Workflow manifest JSON document: --file <path>, or --file - for stdin", Source: SourceDocument, Flag: "file", Dest: DestBody, DestName: BodyRoot, Conversion: ConvJSONString},
			},
		},
		{
			Path:  []string{"workflow", "update"},
			Tool:  "workflow_update",
			Short: "Update an existing workflow definition from a JSON manifest document",
			Args: []Arg{
				{Name: "name", Type: "string", Required: true, Description: "Workflow name", Source: SourcePositional, Dest: DestPath, DestName: "name"},
				{Name: "manifest", Type: TypeObject, Required: true, Description: "Workflow manifest JSON document: --file <path>, or --file - for stdin", Source: SourceDocument, Flag: "file", Dest: DestBody, DestName: BodyRoot, Conversion: ConvJSONString},
			},
		},
		{
			Path:  []string{"workflow", "delete"},
			Tool:  "workflow_delete",
			Short: "Delete a workflow definition by name",
			Args: []Arg{
				{Name: "name", Type: "string", Required: true, Description: "Workflow name", Source: SourcePositional, Dest: DestPath, DestName: "name"},
			},
		},
		{
			Path:  []string{"workflow", "validate"},
			Tool:  "workflow_validate",
			Short: "Validate a workflow definition and return any errors",
			Args: []Arg{
				{Name: "name", Type: "string", Required: true, Description: "Workflow name", Source: SourcePositional, Dest: DestPath, DestName: "name"},
			},
		},
		{
			Path:  []string{"workflow", "files", "list"},
			Tool:  "workflow_list_files",
			Short: "List files of a workflow; name @lib lists the shared prompt library ({private, shared})",
			Args: []Arg{
				{Name: "name", Type: "string", Required: true, Description: "Workflow name, or @lib for the library", Source: SourcePositional, Dest: DestPath, DestName: "name"},
				{Name: "scope", Type: "string", Description: "Only with @lib: ignored for list, which always returns both private and shared", Source: SourceFlag, Flag: "scope", Dest: DestQuery, DestName: "scope"},
				{Name: "limit", Type: "number", Description: "Maximum rows to return (one page; no automatic paging)", Source: SourceWindow, Flag: "limit", Dest: DestQuery, DestName: "limit"},
				{Name: "offset", Type: "number", Description: "Rows to skip before the page starts", Source: SourceWindow, Flag: "offset", Dest: DestQuery, DestName: "offset"},
			},
		},
		{
			Path:  []string{"workflow", "files", "read"},
			Tool:  "workflow_read_file",
			Short: "Read a workflow file as JSON {workflow, path, scope, content}; name @lib reads a library file",
			Args: []Arg{
				{Name: "name", Type: "string", Required: true, Description: "Workflow name, or @lib for the library", Source: SourcePositional, Dest: DestPath, DestName: "name"},
				{Name: "path", Type: "string", Required: true, Description: "Relative file path", Source: SourcePositional, Dest: DestPath, DestName: "*"},
				{Name: "scope", Type: "string", Description: "Only with @lib: omit to read private then shared; private or shared (admin) reads exactly that scope", Source: SourceFlag, Flag: "scope", Dest: DestQuery, DestName: "scope"},
			},
		},
		{
			Path:  []string{"workflow", "files", "write"},
			Tool:  "workflow_write_file",
			Short: "Write a workflow file from --file or stdin; name @lib writes a library file (private by default)",
			Args: []Arg{
				{Name: "name", Type: "string", Required: true, Description: "Workflow name, or @lib for the library", Source: SourcePositional, Dest: DestPath, DestName: "name"},
				{Name: "path", Type: "string", Required: true, Description: "Relative file path", Source: SourcePositional, Dest: DestPath, DestName: "*"},
				{Name: "content", Type: "string", Required: true, Description: "File content: --file <path>, --file -, or stdin when --file is absent", Source: SourceContent, Flag: "file", Dest: DestBody, DestName: BodyRoot},
				{Name: "scope", Type: "string", Description: "Only with @lib: omit to write private; shared needs admin", Source: SourceFlag, Flag: "scope", Dest: DestQuery, DestName: "scope"},
			},
		},
		{
			Path:  []string{"workflow", "files", "delete"},
			Tool:  "workflow_delete_file",
			Short: "Delete a workflow file; name @lib deletes a library file (private by default)",
			Args: []Arg{
				{Name: "name", Type: "string", Required: true, Description: "Workflow name, or @lib for the library", Source: SourcePositional, Dest: DestPath, DestName: "name"},
				{Name: "path", Type: "string", Required: true, Description: "Relative file path", Source: SourcePositional, Dest: DestPath, DestName: "*"},
				{Name: "scope", Type: "string", Description: "Only with @lib: omit to delete from private; shared needs admin", Source: SourceFlag, Flag: "scope", Dest: DestQuery, DestName: "scope"},
			},
		},
		{
			Path:       []string{"workflow", "publish"},
			Tool:       "workflow_publish",
			QuietField: "name",
			Short:      "Publish a private workflow to the shared workspace",
			Args: []Arg{
				{Name: "name", Type: "string", Required: true, Description: "Private workflow name to publish", Source: SourcePositional, Dest: DestPath, DestName: "name"},
				{Name: "publishedName", Type: "string", Required: true, Description: "Name to publish under in the shared workspace", Source: SourceFlag, Flag: "published-name", Dest: DestBody, DestName: "publishedName"},
				{Name: "visibility", Type: "string", Description: "Sharing level: department or public (default public)", Source: SourceFlag, Flag: "visibility", Dest: DestBody, DestName: "visibility"},
				{Name: "department", Type: "string", Description: "Required when visibility=department; one of your departments", Source: SourceFlag, Flag: "department", Dest: DestBody, DestName: "department"},
			},
		},
		{
			Path:  []string{"workflow", "set-visibility"},
			Tool:  "workflow_set_visibility",
			Short: "Change an existing shared workflow's sharing level",
			Args: []Arg{
				{Name: "name", Type: "string", Required: true, Description: "Published workflow name", Source: SourcePositional, Dest: DestPath, DestName: "name"},
				{Name: "visibility", Type: "string", Required: true, Description: "department or public", Source: SourceFlag, Flag: "visibility", Dest: DestBody, DestName: "visibility"},
				{Name: "department", Type: "string", Description: "Required when visibility=department", Source: SourceFlag, Flag: "department", Dest: DestBody, DestName: "department"},
			},
		},
		{
			Path:       []string{"workflow", "copy"},
			Tool:       "workflow_copy",
			QuietField: "name",
			Short:      "Copy a shared workflow into your private workspace",
			Args: []Arg{
				{Name: "name", Type: "string", Required: true, Description: "Shared workflow name to copy", Source: SourcePositional, Dest: DestPath, DestName: "name"},
				{Name: "newName", Type: "string", Required: true, Description: "New private workflow name", Source: SourceFlag, Flag: "new-name", Dest: DestBody, DestName: "newName"},
			},
		},
		{
			Path:  []string{"workflow", "rename"},
			Tool:  "workflow_rename",
			Short: "Rename a workflow (admin only); references keyed by id are preserved",
			Args: []Arg{
				{Name: "name", Type: "string", Required: true, Description: "Current workflow name", Source: SourcePositional, Dest: DestPath, DestName: "name"},
				{Name: "newName", Type: "string", Required: true, Description: "New workflow name", Source: SourceFlag, Flag: "new-name", Dest: DestBody, DestName: "newName"},
			},
		},
		{
			Path:  []string{"workflow", "unpublish"},
			Tool:  "workflow_unpublish",
			Short: "Remove a workflow from the shared workspace (admin only); any private copy is kept",
			Args: []Arg{
				{Name: "name", Type: "string", Required: true, Description: "Published workflow name to unpublish", Source: SourcePositional, Dest: DestPath, DestName: "name"},
			},
		},
		{
			Path:       []string{"workflow", "duplicate"},
			Tool:       "workflow_duplicate",
			QuietField: "name",
			Short:      "Duplicate a workflow into your private workspace with a new identity (admin only)",
			Args: []Arg{
				{Name: "name", Type: "string", Required: true, Description: "Source workflow name", Source: SourcePositional, Dest: DestPath, DestName: "name"},
				{Name: "newName", Type: "string", Required: true, Description: "New private workflow name", Source: SourceFlag, Flag: "new-name", Dest: DestBody, DestName: "newName"},
			},
		},
		{
			Path:  []string{"workflow", "archive"},
			Tool:  "workflow_archive",
			Short: "Archive a workflow (admin only); it stays editable but refuses new triggers",
			Args: []Arg{
				{Name: "name", Type: "string", Required: true, Description: "Workflow name to archive", Source: SourcePositional, Dest: DestPath, DestName: "name"},
			},
		},
		{
			Path:  []string{"workflow", "unarchive"},
			Tool:  "workflow_unarchive",
			Short: "Clear a workflow's archived flag (admin only), making it triggerable again",
			Args: []Arg{
				{Name: "name", Type: "string", Required: true, Description: "Workflow name to unarchive", Source: SourcePositional, Dest: DestPath, DestName: "name"},
			},
		},
		{
			Path:  []string{"workflow", "transfer-ownership"},
			Tool:  "workflow_transfer_ownership",
			Short: "Reassign a workflow's owner to another user (admin only)",
			Args: []Arg{
				{Name: "name", Type: "string", Required: true, Description: "Workflow name", Source: SourcePositional, Dest: DestPath, DestName: "name"},
				{Name: "newOwner", Type: "string", Required: true, Description: "New owner user id (UUID)", Source: SourceFlag, Flag: "new-owner", Dest: DestBody, DestName: "newOwner"},
			},
		},
		{
			Path:  []string{"workflow", "audit"},
			Tool:  "workflow_audit",
			Short: "List the audit trail for a workflow, newest first (admin only)",
			Args: []Arg{
				{Name: "name", Type: "string", Required: true, Description: "Workflow name to query the audit trail for", Source: SourcePositional, Dest: DestPath, DestName: "name"},
				{Name: "limit", Type: "number", Description: "Maximum rows (positive; one window)", Source: SourceWindow, Flag: "limit", Dest: DestQuery, DestName: "limit"},
				{Name: "offset", Type: "number", Description: "Rows to skip (non-negative)", Source: SourceWindow, Flag: "offset", Dest: DestQuery, DestName: "offset"},
			},
		},
		{
			Path:  []string{"workflow", "stats"},
			Tool:  "workflow_stats",
			Short: "Get execution statistics for a workflow",
			Args: []Arg{
				{Name: "name", Type: "string", Required: true, Description: "Workflow name", Source: SourcePositional, Dest: DestPath, DestName: "name"},
				{Name: "from", Type: TypeString, Description: "Start time (RFC 3339, e.g. 2026-01-01T00:00:00Z)", Source: SourceFlag, Flag: "from", Dest: DestQuery, DestName: "from", Conversion: ConvRFC3339},
				{Name: "to", Type: TypeString, Description: "End time (RFC 3339, e.g. 2026-12-31T23:59:59Z)", Source: SourceFlag, Flag: "to", Dest: DestQuery, DestName: "to", Conversion: ConvRFC3339},
			},
		},
		{
			Path:  []string{"workflow", "group", "upsert"},
			Tool:  "workflow_group_upsert",
			Short: "Create or revise one parallel_group node from a JSON group document; nothing is saved when validation fails",
			Args: []Arg{
				{Name: "name", Type: "string", Required: true, Description: "Workflow name", Source: SourcePositional, Dest: DestPath, DestName: "name"},
				{Name: "group.nodeId", Type: "string", Required: true, Description: "Group node id (must equal the document's nodeId)", Source: SourcePositional, Dest: DestPath, DestName: "nodeId"},
				{Name: "group", Type: TypeObject, Required: true, Description: `Group JSON document {"nodeId","label","description","entrypoint","config":{"form","tasks","completionRule","unfinishedBehavior","gatherMode","repoPath","resolverProfile","resolverPromptFile"},"successTarget","failureTarget"}: --file <path> or --file -`, Source: SourceDocument, Flag: "file", Dest: DestBody, DestName: BodyRoot, Conversion: ConvJSONString},
			},
		},
		{
			Path:   []string{"workflow", "group", "get"},
			Tool:   "workflow_group_get",
			Marker: MarkerComposite,
			Short:  "Inspect parallel_group nodes (read-only); omit the node id to list every group in workflow order",
			Args: []Arg{
				{Name: "name", Type: "string", Required: true, Description: "Workflow name", Source: SourcePositional, Dest: DestPath, DestName: "name"},
				{Name: "nodeId", Type: "string", Description: "Group node id; omit to list all groups", Source: SourcePositional, Dest: DestNone, DestName: "nodeId"},
				{Name: "limit", Type: "number", Description: "Maximum rows (positive; one window)", Source: SourceWindow, Flag: "limit", Dest: DestQuery, DestName: "limit"},
				{Name: "offset", Type: "number", Description: "Rows to skip (non-negative)", Source: SourceWindow, Flag: "offset", Dest: DestQuery, DestName: "offset"},
			},
			Run: runWorkflowGroupGet,
		},
		{
			Path:  []string{"workflow", "group", "delete"},
			Tool:  "workflow_group_delete",
			Short: "Delete one parallel_group node and every edge touching it; returns the retained nodes",
			Args: []Arg{
				{Name: "name", Type: "string", Required: true, Description: "Workflow name", Source: SourcePositional, Dest: DestPath, DestName: "name"},
				{Name: "nodeId", Type: "string", Required: true, Description: "Group node id to delete", Source: SourcePositional, Dest: DestPath, DestName: "nodeId"},
			},
		},
		{
			Path:  []string{"workflow", "layout", "retry"},
			Tool:  "workflow_layout_retry",
			Short: "Retry automatic arrangement for a workflow's current saved revision",
			Args: []Arg{
				{Name: "name", Type: "string", Required: true, Description: "Workflow name", Source: SourcePositional, Dest: DestPath, DestName: "name"},
				{Name: "expectedRevision", Type: "string", Required: true, Description: "The saved revision being retried (workflow get arrangement.savedRevision); a stale value is rejected", Source: SourceFlag, Flag: "expected-revision", Dest: DestBody, DestName: "expectedRevision"},
			},
		},
	}
}
