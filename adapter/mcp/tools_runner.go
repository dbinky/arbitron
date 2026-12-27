package mcp

import (
	"context"
	"errors"
	"math"
	"net/http"

	gomcp "github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/runner"
)

// RunnerService is the pool service surface (*runner.Service satisfies it).
type RunnerService interface {
	List(ctx context.Context) (runner.RunnerList, error)
	Get(ctx context.Context, id runner.RunnerID) (runner.RunnerDetail, error)
	Events(ctx context.Context, limit int) ([]runner.PoolEvent, error)
	Update(ctx context.Context, id runner.RunnerID, p runner.RunnerConfigPatch) (runner.Runner, error)
	Cordon(ctx context.Context, id runner.RunnerID) error
	Uncordon(ctx context.Context, id runner.RunnerID) error
	Drain(ctx context.Context, id runner.RunnerID) (runner.DrainProgress, error)
	ProbeSource(ctx context.Context, id runner.SourceID) (runner.SourceHealth, error)
}

// RegisterRunnerTools registers the runner-pool tools. Authz, visibility and
// audit live in runner.Service (shared with REST), so the surfaces never drift.
func RegisterRunnerTools(srv *Server) {
	srv.AddTool(gomcp.NewTool("runner_list",
		gomcp.WithDescription("List runners in the pool with their credential sources, slot use and health."),
	), runnerListHandler(srv))
	srv.AddTool(gomcp.NewTool("runner_get",
		gomcp.WithDescription("Get one runner with its active assignments (runs you cannot view are hidden)."),
		gomcp.WithString("id", gomcp.Required(), gomcp.Description("Runner id, e.g. builtin")),
	), runnerGetHandler(srv))
	srv.AddTool(gomcp.NewTool("runner_events",
		gomcp.WithDescription("Recent pool events, newest first (events of runs you cannot view are omitted)."),
		gomcp.WithNumber("limit", gomcp.Description("Max events (default 100, max 500)")),
	), runnerEventsHandler(srv))
	srv.AddTool(gomcp.NewTool("runner_update",
		gomcp.WithDescription("Admin: change a runner's step limit (1-256) and/or labels."),
		gomcp.WithString("id", gomcp.Required(), gomcp.Description("Runner id")),
		gomcp.WithNumber("stepLimit", gomcp.Description("Concurrent step limit, 1-256")),
		gomcp.WithObject("labels", gomcp.Description("Replacement label map (string values)")),
	), runnerUpdateHandler(srv))
	srv.AddTool(gomcp.NewTool("runner_cordon",
		gomcp.WithDescription("Admin: stop placing new steps on a runner."),
		gomcp.WithString("id", gomcp.Required(), gomcp.Description("Runner id")),
	), runnerCordonHandler(srv, true))
	srv.AddTool(gomcp.NewTool("runner_uncordon",
		gomcp.WithDescription("Admin: allow placements on a runner again."),
		gomcp.WithString("id", gomcp.Required(), gomcp.Description("Runner id")),
	), runnerCordonHandler(srv, false))
	srv.AddTool(gomcp.NewTool("runner_drain",
		gomcp.WithDescription("Admin: drain a runner — stop new placements, let active steps finish, move its homed workspaces to eligible runners. Returns progress; blocked items name the missing capacity. Safe to call again to read progress."),
		gomcp.WithString("id", gomcp.Required(), gomcp.Description("Runner id")),
	), runnerDrainHandler(srv))
	srv.AddTool(gomcp.NewTool("runner_source_probe",
		gomcp.WithDescription("Admin: probe a credential source's auth/capacity now (read-only, no tokens)."),
		gomcp.WithString("sourceId", gomcp.Required(), gomcp.Description("Source id, e.g. builtin/anthropic_subscription/-")),
	), runnerProbeHandler(srv))
}

func runnerErrorResult(err error) *gomcp.CallToolResult {
	var regErr *runner.RunnerRegistrationError
	if errors.As(err, &regErr) {
		return toolErrorCodeWithExtra("NOT_FOUND", "runner not found", map[string]any{
			"registration": toRunnerRegistrationJSON(regErr.Status),
		})
	}
	switch {
	// Codes match REST's writeRunnerError; an unexpected failure is
	// sanitized like every other 5xx tool error.
	case errors.Is(err, runner.ErrRunnerInventoryNotReady):
		return ToolErrorCode("UNAVAILABLE", "runner inventory not ready")
	case errors.Is(err, identity.ErrUnauthenticated):
		return ToolErrorCode("UNAUTHENTICATED", "authentication required")
	case errors.Is(err, identity.ErrForbidden):
		return ToolErrorCode("FORBIDDEN", "admin only")
	case errors.Is(err, runner.ErrRunnerNotFound):
		return ToolErrorCode("NOT_FOUND", "runner not found")
	case errors.Is(err, runner.ErrSourceNotFound):
		return ToolErrorCode("NOT_FOUND", "source not found")
	case errors.Is(err, runner.ErrDrainUnavailable):
		return ToolErrorCode("DRAIN_UNAVAILABLE", "drain is not configured")
	case errors.Is(err, runner.ErrInvalidStepLimit):
		return ToolErrorCode("INVALID_STEP_LIMIT", "stepLimit must be between 1 and 256")
	default:
		// REST's code (writeRunnerError); toolErrorFor logs the status and
		// code and returns the sanitized message.
		return toolErrorFor(apimap.Classification{Status: http.StatusInternalServerError, Code: "INTERNAL"}, err)
	}
}

var errRunnerUnavailable = unavailable("runner service")

func runnerArg(request gomcp.CallToolRequest, name string) (string, *gomcp.CallToolResult) {
	v, _ := request.GetArguments()[name].(string)
	if v == "" {
		return "", badRequest(name + " is required")
	}
	return v, nil
}

func runnerListHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, _ gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		if srv.deps.Runners == nil {
			return errRunnerUnavailable, nil
		}
		list, err := srv.deps.Runners.List(ctx)
		if err != nil {
			return runnerErrorResult(err), nil
		}
		out := make([]runnerViewJSON, 0, len(list.Runners))
		for _, v := range list.Runners {
			out = append(out, toRunnerViewJSON(v))
		}
		return MarshalResult(map[string]any{
			"runners":      out,
			"registration": toRunnerRegistrationJSON(list.Registration),
		})
	}
}

func runnerDrainHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		if srv.deps.Runners == nil {
			return errRunnerUnavailable, nil
		}
		id, bad := runnerArg(request, "id")
		if bad != nil {
			return bad, nil
		}
		p, err := srv.deps.Runners.Drain(ctx, runner.RunnerID(id))
		if err != nil {
			return runnerErrorResult(err), nil
		}
		return MarshalResult(toDrainProgressJSON(p))
	}
}

func runnerGetHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		if srv.deps.Runners == nil {
			return errRunnerUnavailable, nil
		}
		id, bad := runnerArg(request, "id")
		if bad != nil {
			return bad, nil
		}
		d, err := srv.deps.Runners.Get(ctx, runner.RunnerID(id))
		if err != nil {
			return runnerErrorResult(err), nil
		}
		return MarshalResult(toRunnerDetailJSON(d))
	}
}

func runnerEventsHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		if srv.deps.Runners == nil {
			return errRunnerUnavailable, nil
		}
		limit := 0
		if v, ok := request.GetArguments()["limit"].(float64); ok {
			if v < 0 || v != math.Trunc(v) {
				return badRequest("limit must be a non-negative integer"), nil
			}
			limit = int(v)
		}
		evs, err := srv.deps.Runners.Events(ctx, limit)
		if err != nil {
			return runnerErrorResult(err), nil
		}
		views := make([]runner.PoolEventView, 0, len(evs))
		for _, ev := range evs {
			views = append(views, runner.NewPoolEventView(ev))
		}
		return MarshalResult(map[string]any{"events": views})
	}
}

func runnerUpdateHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		if srv.deps.Runners == nil {
			return errRunnerUnavailable, nil
		}
		id, bad := runnerArg(request, "id")
		if bad != nil {
			return bad, nil
		}
		args := request.GetArguments()
		var p runner.RunnerConfigPatch
		if v, ok := args["stepLimit"].(float64); ok {
			if v != math.Trunc(v) {
				return badRequest("stepLimit must be an integer"), nil
			}
			n := int(v)
			p.StepLimit = &n
		}
		if raw, ok := args["labels"].(map[string]any); ok {
			p.Labels = make(map[string]string, len(raw))
			for k, v := range raw {
				s, ok := v.(string)
				if !ok {
					return badRequest("labels values must be strings"), nil
				}
				p.Labels[k] = s
			}
		}
		r, err := srv.deps.Runners.Update(ctx, runner.RunnerID(id), p)
		if err != nil {
			return runnerErrorResult(err), nil
		}
		return MarshalResult(toRunnerViewJSON(runner.RunnerView{Runner: r}))
	}
}

func runnerCordonHandler(srv *Server, on bool) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		if srv.deps.Runners == nil {
			return errRunnerUnavailable, nil
		}
		id, bad := runnerArg(request, "id")
		if bad != nil {
			return bad, nil
		}
		var err error
		if on {
			err = srv.deps.Runners.Cordon(ctx, runner.RunnerID(id))
		} else {
			err = srv.deps.Runners.Uncordon(ctx, runner.RunnerID(id))
		}
		if err != nil {
			return runnerErrorResult(err), nil
		}
		return MarshalResult(map[string]any{"id": id, "cordoned": on})
	}
}

func runnerProbeHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		if srv.deps.Runners == nil {
			return errRunnerUnavailable, nil
		}
		id, bad := runnerArg(request, "sourceId")
		if bad != nil {
			return bad, nil
		}
		h, err := srv.deps.Runners.ProbeSource(ctx, runner.SourceID(id))
		if err != nil {
			return runnerErrorResult(err), nil
		}
		return MarshalResult(toRunnerSourceJSON(runner.Source{Health: h}).Health)
	}
}
