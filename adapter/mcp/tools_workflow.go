package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	gomcp "github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/workflow"
)

// callerOwner returns the authenticated caller's user ID from the tool ctx.
// The Phase 1 auth middleware wraps /mcp, so an identity is always present.
func callerOwner(ctx context.Context) uuid.UUID {
	return identity.MustFromContext(ctx).UserID
}

// workflowSvc returns the Service for the workflow_* tools, building a
// default one over the repository when Deps.WorkflowSvc is unset.
func workflowSvc(srv *Server) *workflow.Service {
	if srv.deps.WorkflowSvc != nil {
		return srv.deps.WorkflowSvc
	}
	svc := workflow.NewWorkflowService(srv.deps.Workflows, nil)
	if scoped, ok := srv.deps.FileReader.(workflow.ScopedFileReader); ok {
		svc.SetScopedFileReader(scoped)
	}
	if srv.deps.Instances != nil {
		svc.SetStatsReader(srv.deps.Instances)
	}
	return svc
}

// ownerBoundChecker adapts a scope-aware engine.FileReader to the owner-blind
// workflow.FileChecker by binding the caller's owner.
type ownerBoundChecker struct {
	fr interface {
		FileExists(owner uuid.UUID, workflowName, relativePath string) bool
	}
	owner uuid.UUID
}

func (c ownerBoundChecker) FileExists(workflowName, relativePath string) bool {
	return c.fr.FileExists(c.owner, workflowName, relativePath)
}

// RegisterWorkflowTools registers all workflow management tools with the server.
func RegisterWorkflowTools(srv *Server) {
	srv.AddTool(
		gomcp.NewTool("workflow_list",
			gomcp.WithDescription("List the workflow definitions visible to you (same result as GET /workflows). Optional limit/offset return one page."),
			gomcp.WithNumber("limit", gomcp.Description(windowLimitDescription)),
			gomcp.WithNumber("offset", gomcp.Description(windowOffsetDescription)),
		),
		workflowListHandler(srv),
	)

	srv.AddTool(
		gomcp.NewTool("workflow_get",
			gomcp.WithDescription("Load a workflow definition by name (same result as GET /workflows/{name}). Pass presentation.revision as expectedRevision to workflow_layout_retry."),
			gomcp.WithString("name", gomcp.Required(), gomcp.Description("Workflow name")),
		),
		workflowGetHandler(srv),
	)

	srv.AddTool(
		gomcp.NewTool("workflow_create",
			gomcp.WithDescription("Create a new workflow definition from a JSON manifest; returns the saved definition."+WorkflowManifestHint),
			gomcp.WithString("manifest", gomcp.Required(), gomcp.Description("JSON-encoded workflow manifest")),
		),
		workflowCreateHandler(srv),
	)

	srv.AddTool(
		gomcp.NewTool("workflow_update",
			gomcp.WithDescription("Update an existing workflow definition; returns the saved definition."+WorkflowManifestHint),
			gomcp.WithString("name", gomcp.Required(), gomcp.Description("Workflow name")),
			gomcp.WithString("manifest", gomcp.Required(), gomcp.Description("JSON-encoded workflow manifest")),
		),
		workflowUpdateHandler(srv),
	)

	srv.AddTool(
		gomcp.NewTool("workflow_delete",
			gomcp.WithDescription("Delete a workflow definition by name"),
			gomcp.WithString("name", gomcp.Required(), gomcp.Description("Workflow name")),
		),
		workflowDeleteHandler(srv),
	)

	srv.AddTool(
		gomcp.NewTool("workflow_validate",
			gomcp.WithDescription("Validate a workflow definition and return any errors"),
			gomcp.WithString("name", gomcp.Required(), gomcp.Description("Workflow name")),
		),
		workflowValidateHandler(srv),
	)

	srv.AddTool(
		gomcp.NewTool("workflow_list_files",
			gomcp.WithDescription("List files associated with a workflow. Name \"@lib\" lists the shared prompt library: {\"private\":[...],\"shared\":[...]}"),
			gomcp.WithString("name", gomcp.Required(), gomcp.Description("Workflow name")),
			gomcp.WithString("scope", gomcp.Description("Only with name \"@lib\": ignored for list, which always returns both private and shared")),
			gomcp.WithNumber("limit", gomcp.Description(windowLimitDescription)),
			gomcp.WithNumber("offset", gomcp.Description(windowOffsetDescription)),
		),
		workflowListFilesHandler(srv),
	)

	srv.AddTool(
		gomcp.NewTool("workflow_read_file",
			gomcp.WithDescription("Read a file associated with a workflow. Returns {\"workflow\",\"path\",\"content\"} (plus \"scope\" when a library scope was given). Name \"@lib\" reads a library file (private copy first, then shared)"),
			gomcp.WithString("name", gomcp.Required(), gomcp.Description("Workflow name")),
			gomcp.WithString("path", gomcp.Required(), gomcp.Description("Relative file path")),
			gomcp.WithString("scope", gomcp.Description("Only with name \"@lib\": omit to read private then shared; \"private\" or \"shared\" (admin) reads exactly that scope")),
		),
		workflowReadFileHandler(srv),
	)

	srv.AddTool(
		gomcp.NewTool("workflow_write_file",
			gomcp.WithDescription("Write a file to a workflow directory. Name \"@lib\" writes a library file (private by default; shared needs admin)"),
			gomcp.WithString("name", gomcp.Required(), gomcp.Description("Workflow name")),
			gomcp.WithString("path", gomcp.Required(), gomcp.Description("Relative file path")),
			gomcp.WithString("content", gomcp.Required(), gomcp.Description("File content")),
			gomcp.WithString("scope", gomcp.Description("Only with name \"@lib\": omit to write private; \"shared\" needs admin")),
		),
		workflowWriteFileHandler(srv),
	)

	srv.AddTool(
		gomcp.NewTool("workflow_delete_file",
			gomcp.WithDescription("Delete a file from a workflow directory. Name \"@lib\" deletes a library file (private by default; shared needs admin)"),
			gomcp.WithString("name", gomcp.Required(), gomcp.Description("Workflow name")),
			gomcp.WithString("path", gomcp.Required(), gomcp.Description("Relative file path")),
			gomcp.WithString("scope", gomcp.Description("Only with name \"@lib\": omit to delete from private; \"shared\" needs admin")),
		),
		workflowDeleteFileHandler(srv),
	)

	srv.AddTool(
		gomcp.NewTool("workflow_publish",
			gomcp.WithDescription("Publish a private workflow to the shared workspace"),
			gomcp.WithString("name", gomcp.Required(), gomcp.Description("Private workflow name to publish")),
			gomcp.WithString("publishedName", gomcp.Required(), gomcp.Description("Name to publish under in the shared workspace")),
			gomcp.WithString("visibility", gomcp.Description("Sharing level: department or public (default public)")),
			gomcp.WithString("department", gomcp.Description("Required when visibility=department; one of your departments")),
		),
		workflowPublishHandler(srv),
	)

	srv.AddTool(
		gomcp.NewTool("workflow_set_visibility",
			gomcp.WithDescription("Change an existing shared workflow's sharing level"),
			gomcp.WithString("name", gomcp.Required(), gomcp.Description("Published workflow name")),
			gomcp.WithString("visibility", gomcp.Required(), gomcp.Description("department or public")),
			gomcp.WithString("department", gomcp.Description("Required when visibility=department")),
		),
		workflowSetVisibilityHandler(srv),
	)

	srv.AddTool(
		gomcp.NewTool("workflow_copy",
			gomcp.WithDescription("Copy a shared workflow into your private workspace"),
			gomcp.WithString("name", gomcp.Required(), gomcp.Description("Shared workflow name to copy")),
			gomcp.WithString("newName", gomcp.Required(), gomcp.Description("New private workflow name")),
		),
		workflowCopyHandler(srv),
	)

	// --- Admin-gated lifecycle tools (workflow-management Phase 3) ---

	srv.AddTool(
		gomcp.NewTool("workflow_rename",
			gomcp.WithDescription("Rename a workflow (admin only); references keyed by id are preserved"),
			gomcp.WithString("name", gomcp.Required(), gomcp.Description("Current workflow name")),
			gomcp.WithString("newName", gomcp.Required(), gomcp.Description("New workflow name")),
		),
		workflowRenameHandler(srv),
	)

	srv.AddTool(
		gomcp.NewTool("workflow_unpublish",
			gomcp.WithDescription("Remove a workflow from the shared workspace (admin only); any private copy is kept"),
			gomcp.WithString("name", gomcp.Required(), gomcp.Description("Published workflow name to unpublish")),
		),
		workflowUnpublishHandler(srv),
	)

	srv.AddTool(
		gomcp.NewTool("workflow_duplicate",
			gomcp.WithDescription("Duplicate a workflow into your private workspace with a new identity (admin only)"),
			gomcp.WithString("name", gomcp.Required(), gomcp.Description("Source workflow name")),
			gomcp.WithString("newName", gomcp.Required(), gomcp.Description("New private workflow name")),
		),
		workflowDuplicateHandler(srv),
	)

	srv.AddTool(
		gomcp.NewTool("workflow_archive",
			gomcp.WithDescription("Archive a workflow (admin only); it stays editable but refuses new triggers"),
			gomcp.WithString("name", gomcp.Required(), gomcp.Description("Workflow name to archive")),
		),
		workflowArchiveHandler(srv),
	)

	srv.AddTool(
		gomcp.NewTool("workflow_unarchive",
			gomcp.WithDescription("Clear a workflow's archived flag (admin only), making it triggerable again"),
			gomcp.WithString("name", gomcp.Required(), gomcp.Description("Workflow name to unarchive")),
		),
		workflowUnarchiveHandler(srv),
	)

	srv.AddTool(
		gomcp.NewTool("workflow_transfer_ownership",
			gomcp.WithDescription("Reassign a workflow's owner to another user (admin only)"),
			gomcp.WithString("name", gomcp.Required(), gomcp.Description("Workflow name")),
			gomcp.WithString("newOwner", gomcp.Required(), gomcp.Description("New owner user id (UUID)")),
		),
		workflowTransferOwnershipHandler(srv),
	)

	srv.AddTool(
		gomcp.NewTool("workflow_audit",
			gomcp.WithDescription("List the audit trail for a workflow, newest first (admin only)"),
			gomcp.WithString("name", gomcp.Required(), gomcp.Description("Workflow name to query the audit trail for")),
			gomcp.WithNumber("limit", gomcp.Description(windowLimitDescription)),
			gomcp.WithNumber("offset", gomcp.Description(windowOffsetDescription)),
		),
		workflowAuditHandler(srv),
	)

	registerWorkflowGroupTools(srv)
}

// definitionResult returns the saved definition REST create/update write,
// indented by MarshalResult.
func definitionResult(wf *workflow.Workflow) (*gomcp.CallToolResult, error) {
	def, err := apimap.WorkflowDefinition(wf)
	if err != nil {
		return ToolError(err), nil
	}
	return MarshalResult(json.RawMessage(def))
}

// statusResult returns REST's apidto.StatusResult for publish, set_visibility
// and copy (phase 1 task 4).
func statusResult(status, name string) (*gomcp.CallToolResult, error) {
	return MarshalResult(apidto.StatusResult{Status: status, Name: name})
}

// lifecycleResult returns REST's apidto.WorkflowLifecycleResult for delete
// (phase 2 task 8) and the admin lifecycle routes (phase 2 task 6).
func lifecycleResult(status, name string) (*gomcp.CallToolResult, error) {
	return MarshalResult(apidto.WorkflowLifecycleResult{Status: status, Name: name})
}

// hasHardValidationError reports whether any finding gates validity; advisory
// findings (Severity "warning") never do. Same rule as REST
// adapter/http/workflow_handler.go:hasHardValidationError.
func hasHardValidationError(errs []workflow.ValidationError) bool {
	for _, e := range errs {
		if e.Severity != "warning" {
			return true
		}
	}
	return false
}

// manifestArg decodes the required "manifest" argument.
func manifestArg(args map[string]any) (*workflow.Workflow, *gomcp.CallToolResult) {
	manifest, _ := args["manifest"].(string)
	if manifest == "" {
		return nil, badRequest("manifest is required")
	}
	var wf *workflow.Workflow
	if err := json.Unmarshal([]byte(manifest), &wf); err != nil {
		return nil, badRequest("invalid manifest JSON: " + err.Error())
	}
	if wf == nil {
		return nil, badRequest("manifest must be a JSON object")
	}
	return wf, nil
}

// newNameArg reads the required, path-safe "newName" argument (a body field on
// REST, so an unusable value is 400, not 404).
func newNameArg(args map[string]any) (string, *gomcp.CallToolResult) {
	newName, _ := args["newName"].(string)
	if newName == "" {
		return "", badRequest("newName is required")
	}
	if !safeWorkflowName(newName) {
		return "", badRequest("invalid new name: " + newName)
	}
	return newName, nil
}

// nameOnlyLifecycle builds a tool whose only argument is the workflow name and
// whose result is the WorkflowLifecycleResult {"status":<status>,"name":<name>}.
func nameOnlyLifecycle(srv *Server, status string, op func(*workflow.Service, context.Context, string) error) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		name, refused := workflowNameArg(request.GetArguments())
		if refused != nil {
			return refused, nil
		}
		if err := op(workflowSvc(srv), ctx, name); err != nil {
			return workflowToolError(name, err), nil
		}
		return lifecycleResult(status, name)
	}
}

// renamingLifecycle builds a name+newName tool whose result is
// {"status":<status>,"name":<newName>}, built by result (statusResult for
// copy, lifecycleResult for rename and duplicate).
func renamingLifecycle(srv *Server, status string, op func(*workflow.Service, context.Context, string, string) error,
	result func(status, name string) (*gomcp.CallToolResult, error)) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		args := request.GetArguments()
		name, refused := workflowNameArg(args)
		if refused != nil {
			return refused, nil
		}
		newName, refused := newNameArg(args)
		if refused != nil {
			return refused, nil
		}
		if err := op(workflowSvc(srv), ctx, name, newName); err != nil {
			return workflowToolError(name, err), nil
		}
		return result(status, newName)
	}
}

func workflowListHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		window, err := apimap.ParseWindowArgs(request.GetArguments())
		if err != nil {
			return ToolError(err), nil
		}
		summaries, err := workflowSvc(srv).List(ctx)
		if err != nil {
			// REST GET /workflows answers every list failure with a sanitized 500.
			return internalToolError(err), nil
		}
		page := apimap.ApplyWindow(apimap.WorkflowSummaries(summaries), window)
		if page == nil {
			page = []apidto.WorkflowSummary{}
		}
		return MarshalResult(page)
	}
}

func workflowGetHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		name, refused := workflowNameArg(request.GetArguments())
		if refused != nil {
			return refused, nil
		}
		if srv.deps.WorkflowRead == nil {
			return unavailable("workflow reads"), nil
		}
		wf, view, err := srv.deps.WorkflowRead.Read(ctx, name, nil)
		if err != nil {
			return workflowToolError(name, err), nil
		}
		out, err := apimap.WorkflowRead(wf, view)
		if err != nil {
			return internalToolError(err), nil
		}
		return MarshalResult(out)
	}
}

func workflowCreateHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		wf, refused := manifestArg(request.GetArguments())
		if refused != nil {
			return refused, nil
		}
		if !safeWorkflowName(wf.Name) {
			return badRequest("invalid workflow name: " + wf.Name), nil
		}
		if err := workflowSvc(srv).Create(ctx, wf.Name, wf); err != nil {
			return workflowToolError(wf.Name, err), nil
		}
		return definitionResult(wf)
	}
}

func workflowUpdateHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		args := request.GetArguments()
		name, refused := workflowNameArg(args)
		if refused != nil {
			return refused, nil
		}
		wf, refused := manifestArg(args)
		if refused != nil {
			return refused, nil
		}
		// The tool's "name" arg is authoritative, like REST's path segment.
		wf.Name = name
		if err := workflowSvc(srv).Update(ctx, name, wf); err != nil {
			return workflowToolError(name, err), nil
		}
		return definitionResult(wf)
	}
}

func workflowDeleteHandler(srv *Server) server.ToolHandlerFunc {
	return nameOnlyLifecycle(srv, "deleted", (*workflow.Service).Delete)
}

func workflowValidateHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		name, refused := workflowNameArg(request.GetArguments())
		if refused != nil {
			return refused, nil
		}
		wf, err := workflowSvc(srv).Load(ctx, name)
		if err != nil {
			return workflowToolError(name, err), nil
		}
		if wf == nil {
			return workflowNotFound(name), nil
		}
		var checker workflow.FileChecker
		if srv.deps.FileReader != nil {
			checker = ownerBoundChecker{fr: srv.deps.FileReader, owner: callerOwner(ctx)}
		}
		// The same caller-scoped group and spawn checks as REST validation.
		opts := workflowSvc(srv).GroupValidateOptions(ctx)
		var findings []workflow.ValidationError
		if srv.deps.ProfileReadiness == nil {
			findings = workflow.Validate(wf, checker, srv.deps.ProfileChecker, srv.deps.ConnChecker, opts...)
		} else if findings, err = workflow.ValidateWithProfileReadiness(ctx, wf, checker, srv.deps.ProfileReadiness, opts...); err != nil {
			return ToolError(err), nil
		}
		return MarshalResult(apimap.ValidationResult(!hasHardValidationError(findings), findings))
	}
}

func workflowListFilesHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		args := request.GetArguments()
		name, _ := args["name"].(string)
		if name == "" {
			return badRequest("name is required"), nil
		}
		// The window is parsed before routing, as in phase 2 task 2's MCP handler.
		window, err := apimap.ParseWindowArgs(args)
		if err != nil {
			return ToolError(err), nil
		}
		scope, _ := args["scope"].(string)
		isLib, err := workflow.RouteLibrary(name, scope)
		if err != nil {
			return libraryRouteError(err), nil
		}
		if isLib {
			return libraryListHandler(ctx, srv, scope, window)
		}
		if !safeWorkflowName(name) {
			return invalidWorkflowName(name), nil
		}
		files, err := workflowSvc(srv).ListFiles(ctx, name)
		if err != nil {
			return workflowToolError(name, err), nil
		}
		page := apimap.ApplyWindow(files, window)
		if page == nil {
			page = []string{}
		}
		return MarshalResult(page)
	}
}

func workflowReadFileHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		args := request.GetArguments()
		name, _ := args["name"].(string)
		if name == "" {
			return badRequest("name is required"), nil
		}
		path, _ := args["path"].(string)
		scope, _ := args["scope"].(string)
		isLib, err := workflow.RouteLibrary(name, scope)
		if err != nil {
			return libraryRouteError(err), nil
		}
		if isLib {
			return libraryReadHandler(ctx, srv, scope, path)
		}
		if !safeWorkflowName(name) {
			return invalidWorkflowName(name), nil
		}
		if path == "" {
			return badRequest("path is required"), nil
		}
		var content []byte
		if _, isLib, _ := workflow.ParseLibPath(path); isLib {
			content, err = srv.deps.FileReader.ReadFile(callerOwner(ctx), name, path)
		} else {
			content, err = workflowSvc(srv).ReadFile(ctx, name, path)
		}
		if err != nil {
			return fileReadToolError(path, err), nil
		}
		return MarshalResult(apidto.FileContent{Workflow: name, Path: path, Content: string(content)})
	}
}

// maxWriteFileContentBytes is the maximum content size accepted by the MCP
// workflow_write_file tool, matching the HTTP handler's 10 MiB limit.
const maxWriteFileContentBytes = 10 << 20 // 10 MiB

func workflowWriteFileHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		args := request.GetArguments()
		name, _ := args["name"].(string)
		if name == "" {
			return badRequest("name is required"), nil
		}
		path, _ := args["path"].(string)
		scope, _ := args["scope"].(string)
		isLib, err := workflow.RouteLibrary(name, scope)
		if err != nil {
			return libraryRouteError(err), nil
		}
		if isLib {
			return libraryWriteHandler(ctx, srv, args, scope, path)
		}
		if !safeWorkflowName(name) {
			return invalidWorkflowName(name), nil
		}
		if path == "" {
			return badRequest("path is required"), nil
		}
		rawContent, hasContent := args["content"]
		if !hasContent {
			return badRequest("content is required"), nil
		}
		content, _ := rawContent.(string)
		if len(content) > maxWriteFileContentBytes {
			return badRequest(fmt.Sprintf("content too large: %d bytes exceeds %d byte limit", len(content), maxWriteFileContentBytes)), nil
		}
		if err := workflowSvc(srv).WriteFile(ctx, name, path, []byte(content)); err != nil {
			return fileWriteToolError(name, path, err), nil
		}
		// REST PUT …/files/* without result=json (the jsonBinding row).
		return MarshalResult(apidto.StatusResult{Status: "written"})
	}
}

func workflowDeleteFileHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		args := request.GetArguments()
		name, _ := args["name"].(string)
		if name == "" {
			return badRequest("name is required"), nil
		}
		path, _ := args["path"].(string)
		scope, _ := args["scope"].(string)
		isLib, err := workflow.RouteLibrary(name, scope)
		if err != nil {
			return libraryRouteError(err), nil
		}
		if isLib {
			return libraryDeleteHandler(ctx, srv, scope, path)
		}
		if !safeWorkflowName(name) {
			return invalidWorkflowName(name), nil
		}
		if path == "" {
			return badRequest("path is required"), nil
		}
		if err := workflowSvc(srv).DeleteFile(ctx, name, path); err != nil {
			return fileDeleteToolError(name, path, err), nil
		}
		// REST DELETE …/files/*?result=json (phase 2 task 8).
		return MarshalResult(apidto.FileMutationResult{Status: "deleted", Name: name, Path: path})
	}
}

func workflowPublishHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		args := request.GetArguments()
		name, _ := args["name"].(string)
		publishedName, _ := args["publishedName"].(string)
		if name == "" {
			return badRequest("name is required"), nil
		}
		if publishedName == "" {
			return badRequest("publishedName is required"), nil
		}
		if !safeWorkflowName(name) {
			return invalidWorkflowName(name), nil
		}
		if !safeWorkflowName(publishedName) {
			return badRequest("invalid published name: " + publishedName), nil
		}
		visibility, _ := args["visibility"].(string)
		if visibility == "" {
			visibility = "public"
		}
		department, _ := args["department"].(string)
		if err := workflowSvc(srv).Publish(ctx, name, publishedName, workflow.Visibility(visibility), department); err != nil {
			return workflowToolError(name, err), nil
		}
		return statusResult("published", publishedName)
	}
}

func workflowSetVisibilityHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		args := request.GetArguments()
		name, refused := workflowNameArg(args)
		if refused != nil {
			return refused, nil
		}
		visibility, _ := args["visibility"].(string)
		department, _ := args["department"].(string)
		if err := workflowSvc(srv).SetVisibility(ctx, name, workflow.Visibility(visibility), department); err != nil {
			return workflowToolError(name, err), nil
		}
		return statusResult("visibility_updated", name)
	}
}

func workflowCopyHandler(srv *Server) server.ToolHandlerFunc {
	return renamingLifecycle(srv, "copied", (*workflow.Service).Copy, statusResult)
}

func workflowRenameHandler(srv *Server) server.ToolHandlerFunc {
	return renamingLifecycle(srv, "renamed", (*workflow.Service).Rename, lifecycleResult)
}

func workflowUnpublishHandler(srv *Server) server.ToolHandlerFunc {
	return nameOnlyLifecycle(srv, "unpublished", (*workflow.Service).Unpublish)
}

func workflowDuplicateHandler(srv *Server) server.ToolHandlerFunc {
	return renamingLifecycle(srv, "duplicated", (*workflow.Service).Duplicate, lifecycleResult)
}

func workflowArchiveHandler(srv *Server) server.ToolHandlerFunc {
	return nameOnlyLifecycle(srv, "archived", (*workflow.Service).Archive)
}

func workflowUnarchiveHandler(srv *Server) server.ToolHandlerFunc {
	return nameOnlyLifecycle(srv, "unarchived", (*workflow.Service).Unarchive)
}

func workflowTransferOwnershipHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		args := request.GetArguments()
		name, refused := workflowNameArg(args)
		if refused != nil {
			return refused, nil
		}
		newOwner, _ := args["newOwner"].(string)
		if newOwner == "" {
			return badRequest("newOwner is required"), nil
		}
		newOwnerID, err := uuid.Parse(newOwner)
		if err != nil {
			return badRequest(fmt.Sprintf("invalid newOwner: %s is not a valid user id", newOwner)), nil
		}
		if err := workflowSvc(srv).TransferOwnership(ctx, name, newOwnerID); err != nil {
			return workflowToolError(name, err), nil
		}
		// REST echoes the newOwner string as given (phase 2 task 6 Transfer).
		return MarshalResult(apidto.WorkflowLifecycleResult{Status: "ownership_transferred", Name: name, NewOwner: newOwner})
	}
}

func workflowAuditHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		args := request.GetArguments()
		name, refused := workflowNameArg(args)
		if refused != nil {
			return refused, nil
		}
		// Same order as REST WorkflowAdminHandler.Audit: name, window, service.
		window, err := apimap.ParseWindowArgs(args)
		if err != nil {
			return ToolError(err), nil
		}
		if srv.deps.AuditSvc == nil {
			return ToolErrorCode("UNAVAILABLE", "audit trail is not available"), nil
		}
		// The admin gate lives in audit.Service.ListByTarget (identity.ErrForbidden).
		// Messages and codes mirror REST WorkflowAdminHandler.Audit (phase 2 task 6).
		events, err := srv.deps.AuditSvc.ListByTarget(ctx, name)
		if err != nil {
			msg := "failed to query audit trail"
			if errors.Is(err, identity.ErrForbidden) {
				msg = "not authorized: workflow audit trail is admin-only"
			}
			return classifiedToolError(err, msg), nil
		}
		out := apimap.AuditEvents(apimap.WindowAuditEvents(events, window))
		if out == nil {
			out = []apidto.AuditEvent{}
		}
		return MarshalResult(out)
	}
}
