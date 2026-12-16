package mcp

import (
	"context"
	"errors"

	gomcp "github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/instance"
)

// RegisterUserTools registers the admin-only user/role-management tools. The
// admin gate and demotion floors live in the domain UserService; results are
// the REST bodies of GET /users and PUT /users/{id}/role.
func RegisterUserTools(srv *Server) {
	srv.AddTool(
		gomcp.NewTool("user_list",
			gomcp.WithDescription("List all users (admin only). Returns id, username, role."),
			gomcp.WithNumber("limit", gomcp.Description(windowLimitDescription)),
			gomcp.WithNumber("offset", gomcp.Description(windowOffsetDescription)),
		),
		userListHandler(srv),
	)
	srv.AddTool(
		gomcp.NewTool("user_set_role",
			gomcp.WithDescription("Set a user's role to 'user' or 'admin' (admin only). Cannot demote a bootstrap admin or the last admin."),
			gomcp.WithString("id", gomcp.Required(), gomcp.Description("Target user id")),
			gomcp.WithString("role", gomcp.Required(), gomcp.Description("'user' or 'admin'")),
		),
		userSetRoleHandler(srv),
	)
}

// userToolError mirrors adapter/http/user_handler.go:writeUserError.
func userToolError(err error) *gomcp.CallToolResult {
	switch {
	case errors.Is(err, instance.ErrUnauthenticated):
		return ToolErrorCode("UNAUTHENTICATED", "authentication required")
	case errors.Is(err, instance.ErrForbidden):
		return ToolErrorCode("FORBIDDEN", "admin only")
	case errors.Is(err, instance.ErrInvalidRole):
		return ToolErrorCode("INVALID_ROLE", "role must be 'user' or 'admin'")
	case errors.Is(err, instance.ErrNotFound):
		return ToolErrorCode("NOT_FOUND", "user not found")
	case errors.Is(err, instance.ErrBootstrapAdminProtected):
		return ToolErrorCode("BOOTSTRAP_ADMIN", "cannot demote a bootstrap admin")
	case errors.Is(err, instance.ErrLastAdmin):
		return ToolErrorCode("LAST_ADMIN", "cannot demote the last admin")
	default:
		return adminInternalError("INTERNAL", "user operation failed: "+err.Error())
	}
}

func userListHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		window, err := apimap.ParseWindowArgs(request.GetArguments())
		if err != nil {
			return ToolError(err), nil
		}
		if srv.deps.Users == nil {
			return unavailable("user service"), nil
		}
		users, err := srv.deps.Users.List(ctx)
		if err != nil {
			return userToolError(err), nil
		}
		return MarshalResult(apimap.Users(apimap.WindowUsers(users, window)))
	}
}

func userSetRoleHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		id, bad := uuidArg(request, "id")
		if bad != nil {
			return bad, nil
		}
		role, _ := request.GetArguments()["role"].(string)
		if srv.deps.Users == nil {
			return unavailable("user service"), nil
		}
		if err := srv.deps.Users.SetRole(ctx, id, role); err != nil {
			return userToolError(err), nil
		}
		return MarshalResult(apidto.StatusResult{Status: "ok"})
	}
}
