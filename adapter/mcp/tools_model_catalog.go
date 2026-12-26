package mcp

import (
	"context"
	"errors"

	gomcp "github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/modelcatalog"
	"github.com/arbitron/arbitron/domain/runner"
)

// ModelCatalogAdmin is the admin catalog surface behind the model_catalog_*
// tools. Authorization lives in the implementation (modelcatalog.AdminService).
type ModelCatalogAdmin interface {
	List(ctx context.Context) (modelcatalog.PublicCatalogView, error)
	RefreshNow(ctx context.Context) (modelcatalog.PublicRefreshReport, error)
}

// modelCatalogNoArguments refuses arguments the catalog tools do not take.
const modelCatalogNoArguments = "model catalog tools take no arguments"

// RegisterModelCatalogTools registers the admin-only catalog list and manual refresh.
func RegisterModelCatalogTools(srv *Server) {
	srv.AddTool(gomcp.NewTool("model_catalog_list",
		gomcp.WithDescription("List stored catalog models with per-path usability, unmatched follow targets and recent refresh reports (admin only). Tiers reflect each entry's stored policyRevision and may lag policy edits until a successful refresh of that provider; compare with model_identity_policy_get."),
		gomcp.WithNumber("limit", gomcp.Description(windowLimitDescription)),
		gomcp.WithNumber("offset", gomcp.Description(windowOffsetDescription)),
	), modelCatalogHandler(srv, false))
	srv.AddTool(gomcp.NewTool("model_catalog_refresh",
		gomcp.WithDescription("Run a catalog refresh now and return its report; reports busy if a refresh is already in progress (admin only)"),
	), modelCatalogHandler(srv, true))
}

// modelCatalogError returns REST's code with static text only: a fetch or
// store error can carry the configured catalog URL, query token included.
func modelCatalogError(err error) *gomcp.CallToolResult {
	message := "model catalog unavailable; see server logs"
	switch {
	case errors.Is(err, identity.ErrUnauthenticated):
		message = "authentication required"
	case errors.Is(err, identity.ErrForbidden):
		message = "admin only"
	case errors.Is(err, modelcatalog.ErrRefreshBusy):
		message = "model catalog refresh already in progress; retry later"
	case errors.Is(err, modelcatalog.ErrRefreshClosed):
		message = "model catalog refresh is shutting down"
	case errors.Is(err, runner.ErrRunnerInventoryNotReady):
		message = "runner inventory not ready"
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		message = "model catalog request cancelled"
	}
	return providerToolError(err, message)
}

func modelCatalogHandler(srv *Server, refresh bool) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		if srv.deps.ModelCatalog == nil {
			return unavailable("model catalog"), nil
		}
		args := request.GetArguments()
		if refresh {
			if len(args) > 0 {
				return badRequest(modelCatalogNoArguments), nil
			}
			report, err := srv.deps.ModelCatalog.RefreshNow(ctx)
			if err != nil {
				return modelCatalogError(err), nil
			}
			return MarshalResult(apimap.RefreshReport(report))
		}
		// model_catalog_list accepts only the optional list window.
		for key := range args {
			if key != "limit" && key != "offset" {
				return badRequest(modelCatalogNoArguments), nil
			}
		}
		window, err := apimap.ParseWindowArgs(args)
		if err != nil {
			return inputError(err), nil
		}
		view, err := srv.deps.ModelCatalog.List(ctx)
		if err != nil {
			return modelCatalogError(err), nil
		}
		// Only entries are windowed; targets and reports are returned whole, as on REST.
		out := apimap.CatalogView(view)
		out.Entries = apimap.ApplyWindow(out.Entries, window)
		if out.Entries == nil {
			out.Entries = []apidto.CatalogEntry{}
		}
		return MarshalResult(out)
	}
}
