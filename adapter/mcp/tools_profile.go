package mcp

import (
	"context"
	"errors"
	"fmt"

	gomcp "github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/modelcatalog"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/arbitron/arbitron/domain/runner"
)

// RegisterProfileTools registers the profile-management tools. Mutations
// (create/update/delete) are admin-only; list/get and provider_capabilities are
// read-open to any authenticated identity. The admin gate, capability
// validation, and post-write recache all live in the ProfileService; these
// handlers return the REST shapes (apidto via apimap) and REST's error codes.
func RegisterProfileTools(srv *Server) {
	srv.AddTool(
		gomcp.NewTool("profile_create",
			gomcp.WithDescription("Create a model profile (admin only). Validates context_window/effort against the backend/model capability rules and echoes the effective values. The response carries both profile.* (your requested axes, as stored) and effective.* (the values that will actually take effect at launch); compare them to detect whether a requested axis was floored to the backend/model ceiling (native providers)."+LunaRouteBackendHint),
			gomcp.WithString("alias", gomcp.Required(), gomcp.Description("Unique profile alias referenced by workflow nodes")),
			gomcp.WithString("kind", gomcp.Required(), gomcp.Description("'chat' or 'agent'")),
			gomcp.WithString("selection_mode", gomcp.Description("'pinned' (default) keeps the model you give; 'following' tracks the newest eligible model for follow_target")),
			gomcp.WithObject("follow_target", gomcp.Description("Required for following, forbidden for pinned: {provider, tier} catalog slugs. A following profile created without a model starts on the newest confirmed usable candidate."),
				gomcp.Properties(map[string]any{
					"provider": map[string]any{"type": "string"},
					"tier":     map[string]any{"type": "string"},
				})),
			gomcp.WithString("connection_ref", gomcp.Description("Connection name supplying the endpoint+key; empty = claude-cli no-key subscription")),
			gomcp.WithString("model", gomcp.Description("Model id / Azure deployment / provider-model")),
			gomcp.WithString("backend", gomcp.Description("Agent backend (claude-code | codex | opencode | pi); empty inherits. LunaRoute agent profiles must name it explicitly")),
			gomcp.WithArray("allowed_tools", gomcp.Description("Per-profile tool allowlist (agent kind)")),
			gomcp.WithString("context_window", gomcp.Description("Context tier: default | 200k | 1m")),
			gomcp.WithString("effort", gomcp.Description("Reasoning effort: default | none | low | medium | high | xhigh | max")),
		),
		profileCreateHandler(srv),
	)
	srv.AddTool(
		gomcp.NewTool("profile_update",
			gomcp.WithDescription("Update a model profile by alias (admin only). MERGE, not replace: omitted fields keep their stored value; pass a field (even empty) to change or clear it. The response carries both profile.* (the merged stored axes) and effective.* (the values that will actually take effect at launch); compare them to detect whether a requested axis was floored to the backend/model ceiling (native providers)."+LunaRouteBackendHint),
			gomcp.WithString("alias", gomcp.Required(), gomcp.Description("Profile alias to update")),
			gomcp.WithString("kind", gomcp.Description("'chat' or 'agent'; omit to keep the stored kind")),
			gomcp.WithString("selection_mode", gomcp.Description("omit to keep the stored mode; 'pinned' keeps the model you give; 'following' tracks the newest eligible model for follow_target")),
			gomcp.WithObject("follow_target", gomcp.Description("{provider, tier} catalog slugs; omit to keep, null to clear (pinned profiles have none)"),
				gomcp.Properties(map[string]any{
					"provider": map[string]any{"type": "string"},
					"tier":     map[string]any{"type": "string"},
				})),
			gomcp.WithNumber("revision", gomcp.Description("Optional expected revision from profile_get; the edit is rejected if the stored profile has changed since")),
			gomcp.WithString("connection_ref", gomcp.Description("Connection name; empty = claude-cli no-key subscription")),
			gomcp.WithString("model", gomcp.Description("Model id / Azure deployment / provider-model")),
			gomcp.WithString("backend", gomcp.Description("Agent backend (claude-code | codex | opencode | pi); empty inherits. LunaRoute agent profiles must name it explicitly")),
			gomcp.WithArray("allowed_tools", gomcp.Description("Per-profile tool allowlist (agent kind)")),
			gomcp.WithString("context_window", gomcp.Description("Context tier: default | 200k | 1m")),
			gomcp.WithString("effort", gomcp.Description("Reasoning effort: default | none | low | medium | high | xhigh | max")),
		),
		profileUpdateHandler(srv),
	)
	srv.AddTool(
		gomcp.NewTool("profile_delete",
			gomcp.WithDescription("Delete a model profile by alias (admin only)."),
			gomcp.WithString("alias", gomcp.Required(), gomcp.Description("Profile alias")),
		),
		profileDeleteHandler(srv),
	)
	srv.AddTool(
		gomcp.NewTool("profile_get",
			gomcp.WithDescription("Get a model profile by alias. Readable by any authenticated user."),
			gomcp.WithString("alias", gomcp.Required(), gomcp.Description("Profile alias")),
		),
		profileGetHandler(srv),
	)
	srv.AddTool(
		gomcp.NewTool("profile_list",
			gomcp.WithDescription("List all model profiles. Readable by any authenticated user."),
			gomcp.WithNumber("limit", gomcp.Description(windowLimitDescription)),
			gomcp.WithNumber("offset", gomcp.Description(windowOffsetDescription)),
		),
		profileListHandler(srv),
	)
	srv.AddTool(
		gomcp.NewTool("provider_capabilities",
			gomcp.WithDescription("List the per-backend/model allowed context tiers and effort levels so a caller can discover valid axis values before writing. Read-only; no secrets."),
		),
		providerCapabilitiesHandler(srv),
	)
}

// profileErrorResult maps a ProfileService failure to the coded error REST
// returns for it. The message is static (or the typed LunaRoute refusal's own
// text): even a recognized sentinel can be wrapped by inventory, discovery or
// persistence diagnostics containing secrets.
func profileErrorResult(err error) *gomcp.CallToolResult {
	return providerToolError(err, profileErrorMessage(err))
}

// profileErrorMessage is the static text for a client-error profile failure.
func profileErrorMessage(err error) string {
	var lunaRefusal *provider.LunaRouteRefusal
	switch {
	case errors.Is(err, provider.ErrForbidden):
		return "forbidden: admin only"
	case errors.Is(err, provider.ErrUnauthenticated):
		return "authentication required"
	// Typed LunaRoute refusals carry only model/backend/static guidance,
	// never the enclosing inventory or credential-bearing error chain.
	case errors.As(err, &lunaRefusal):
		return lunaRefusal.Error()
	case errors.Is(err, provider.ErrAxisNotApplicable):
		return "requested axis is not applicable; check provider_capabilities for the backend/model"
	case errors.Is(err, provider.ErrProfileExists):
		return "profile already exists"
	case errors.Is(err, provider.ErrProfileNotFound), errors.Is(err, provider.ErrUnknownProfile):
		return "profile not found"
	case errors.Is(err, provider.ErrAdvanceConflict):
		return "profile changed concurrently: re-read it (profile_get) and retry"
	case errors.Is(err, modelcatalog.ErrRefreshBusy):
		return "model catalog refresh in progress; retry later"
	case errors.Is(err, runner.ErrRunnerInventoryNotReady):
		return "runner inventory not ready"
	case errors.Is(err, provider.ErrExecutionRevisionStale):
		return "execution configuration changed while the profile was being prepared; retry"
	case errors.Is(err, provider.ErrNoEligibleCandidate):
		return "no eligible model candidate for the follow target; refresh the catalog or choose a confirmed fixed model version"
	case errors.Is(err, provider.ErrSpecificVersionUnavailable):
		return "no specific model version available; set the profile to a fixed model version supported on its routes"
	case errors.Is(err, provider.ErrUnknownBackend):
		return "unknown backend; check provider_capabilities for supported backends"
	case errors.Is(err, provider.ErrInvalidSelection):
		return "invalid profile selection: a pinned profile cannot have a follow target; following requires provider and tier, a confirmed fixed model and compatible routes"
	case errors.Is(err, provider.ErrInvalidEffort):
		return "invalid effort; check provider_capabilities for supported effort levels"
	case errors.Is(err, provider.ErrInvalidContextWindow):
		return "invalid context window; check provider_capabilities for supported context tiers"
	default:
		return "profile operation failed; re-read the profile before retrying or contact the administrator"
	}
}

// profileArgError reports a profile_create argument failure. The axis parse
// sentinels are classified exactly as REST classifies them; every other parse
// diagnostic is built from the request alone and is a BAD_REQUEST.
func profileArgError(err error) *gomcp.CallToolResult {
	if errors.Is(err, provider.ErrInvalidContextWindow) || errors.Is(err, provider.ErrInvalidEffort) {
		return profileErrorResult(err)
	}
	return badRequest(err.Error())
}

// stringSliceArg coerces an MCP array argument into a []string. A nil/absent
// value yields nil; any non-string element is an error.
func stringSliceArg(raw any) ([]string, error) {
	if raw == nil {
		return nil, nil
	}
	arr, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("allowed_tools must be an array of strings")
	}
	out := make([]string, 0, len(arr))
	for _, v := range arr {
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("allowed_tools values must be strings")
		}
		out = append(out, s)
	}
	return out, nil
}

// followTargetArg decodes the follow_target object. nil (absent or JSON null)
// yields no target; anything but an object of string provider/tier is an error.
func followTargetArg(raw any) (*provider.FollowTarget, error) {
	if raw == nil {
		return nil, nil
	}
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("follow_target must be an object with provider and tier")
	}
	target := &provider.FollowTarget{}
	for key, dst := range map[string]*string{"provider": &target.Provider, "tier": &target.Tier} {
		if v, present := obj[key]; present {
			s, ok := v.(string)
			if !ok {
				return nil, fmt.Errorf("follow_target.%s must be a string", key)
			}
			*dst = s
		}
	}
	return target, nil
}

// profileFromArgs builds a provider.Profile from the create arguments.
// context_window/effort are parsed here so a malformed axis string fails before
// the service is reached. The empty string normalizes to the default sentinel.
func profileFromArgs(args map[string]any) (provider.Profile, error) {
	alias, _ := args["alias"].(string)
	if alias == "" {
		return provider.Profile{}, fmt.Errorf("alias is required")
	}
	kind, _ := args["kind"].(string)
	if kind == "" {
		return provider.Profile{}, fmt.Errorf("kind is required")
	}
	allowed, err := stringSliceArg(args["allowed_tools"])
	if err != nil {
		return provider.Profile{}, err
	}
	cwStr, _ := args["context_window"].(string)
	cw, err := provider.ParseContextWindow(cwStr)
	if err != nil {
		return provider.Profile{}, err
	}
	effStr, _ := args["effort"].(string)
	eff, err := provider.ParseEffort(effStr)
	if err != nil {
		return provider.Profile{}, err
	}
	connRef, _ := args["connection_ref"].(string)
	model, _ := args["model"].(string)
	backend, _ := args["backend"].(string)
	var mode string
	if v, present := args["selection_mode"]; present {
		m, ok := v.(string)
		if !ok {
			return provider.Profile{}, fmt.Errorf("selection_mode must be a string")
		}
		mode = m
	}
	target, err := followTargetArg(args["follow_target"])
	if err != nil {
		return provider.Profile{}, err
	}
	return provider.Profile{
		Alias:         alias,
		SelectionMode: provider.SelectionMode(mode),
		FollowTarget:  target,
		Kind:          provider.ProfileKind(kind),
		ConnectionRef: connRef,
		Model:         model,
		Backend:       backend,
		AllowedTools:  allowed,
		ContextWindow: cw,
		Effort:        eff,
	}, nil
}

// patchFromArgs builds a sparse provider.ProfilePatch from the update arguments.
// It distinguishes "field absent" (leave the stored value unchanged) from "field
// present but empty" (explicit clear) via `_, present := args[k]`, so a partial
// edit does not silently blank the fields the caller did not touch. alias is
// the identity key and is not patched. The merge against the existing profile
// happens in ProfileService.UpdatePatch, shared with REST.
func patchFromArgs(args map[string]any) (provider.ProfilePatch, error) {
	var patch provider.ProfilePatch
	if v, present := args["selection_mode"]; present {
		s, ok := v.(string)
		if !ok {
			return provider.ProfilePatch{}, fmt.Errorf("selection_mode must be a string")
		}
		patch.SelectionMode = &s
	}
	if v, present := args["follow_target"]; present {
		target, err := followTargetArg(v)
		if err != nil {
			return provider.ProfilePatch{}, err
		}
		patch.FollowTarget = &target
	}
	if v, present := args["revision"]; present && v != nil {
		f, ok := v.(float64)
		if !ok || f != float64(int64(f)) || f < 1 {
			return provider.ProfilePatch{}, fmt.Errorf("revision must be a positive integer")
		}
		rev := int64(f)
		patch.ExpectedRevision = &rev
	}
	if v, present := args["kind"]; present {
		s, ok := v.(string)
		if !ok {
			return provider.ProfilePatch{}, fmt.Errorf("kind must be a string")
		}
		patch.Kind = &s
	}
	if v, present := args["connection_ref"]; present {
		s, ok := v.(string)
		if !ok {
			return provider.ProfilePatch{}, fmt.Errorf("connection_ref must be a string")
		}
		patch.ConnectionRef = &s
	}
	if v, present := args["model"]; present {
		s, ok := v.(string)
		if !ok {
			return provider.ProfilePatch{}, fmt.Errorf("model must be a string")
		}
		patch.Model = &s
	}
	if v, present := args["backend"]; present {
		s, ok := v.(string)
		if !ok {
			return provider.ProfilePatch{}, fmt.Errorf("backend must be a string")
		}
		patch.Backend = &s
	}
	if _, present := args["allowed_tools"]; present {
		tools, err := stringSliceArg(args["allowed_tools"])
		if err != nil {
			return provider.ProfilePatch{}, err
		}
		if tools == nil {
			tools = []string{}
		}
		patch.AllowedTools = &tools
	}
	if v, present := args["context_window"]; present {
		s, ok := v.(string)
		if !ok {
			return provider.ProfilePatch{}, fmt.Errorf("context_window must be a string")
		}
		patch.ContextWindow = &s
	}
	if v, present := args["effort"]; present {
		s, ok := v.(string)
		if !ok {
			return provider.ProfilePatch{}, fmt.Errorf("effort must be a string")
		}
		patch.Effort = &s
	}
	return patch, nil
}

func profileCreateHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		if srv.deps.ProfileAdmin == nil {
			return unavailable("profile service"), nil
		}
		p, err := profileFromArgs(request.GetArguments())
		if err != nil {
			return profileArgError(err), nil
		}
		stored, eff, err := srv.deps.ProfileAdmin.Create(ctx, p)
		if err != nil {
			return profileErrorResult(err), nil
		}
		return MarshalResult(apimap.ProfileMutation("created", stored, eff))
	}
}

// profileUpdateHandler implements profile_update as a MERGE, not a destructive
// full-replace: it builds a sparse patch from the present arguments and lets the
// ProfileService overlay only those onto the stored profile, preserving the rest.
func profileUpdateHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		if srv.deps.ProfileAdmin == nil {
			return unavailable("profile service"), nil
		}
		args := request.GetArguments()
		alias, _ := args["alias"].(string)
		if alias == "" {
			return badRequest("alias is required"), nil
		}
		patch, err := patchFromArgs(args)
		if err != nil {
			// These diagnostics are produced solely from this request's shape,
			// before calling the service; they contain no internal error chain.
			return badRequest(err.Error()), nil
		}
		stored, eff, err := srv.deps.ProfileAdmin.UpdatePatch(ctx, alias, patch)
		if err != nil {
			return profileErrorResult(err), nil
		}
		return MarshalResult(apimap.ProfileMutation("updated", stored, eff))
	}
}

func profileDeleteHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		if srv.deps.ProfileAdmin == nil {
			return unavailable("profile service"), nil
		}
		alias, _ := request.GetArguments()["alias"].(string)
		if alias == "" {
			return badRequest("alias is required"), nil
		}
		if err := srv.deps.ProfileAdmin.Delete(ctx, alias); err != nil {
			return profileErrorResult(err), nil
		}
		return MarshalResult(apidto.ProfileDeleteResult{Status: "deleted", Alias: alias})
	}
}

func profileGetHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		if srv.deps.ProfileAdmin == nil {
			return unavailable("profile service"), nil
		}
		alias, _ := request.GetArguments()["alias"].(string)
		if alias == "" {
			return badRequest("alias is required"), nil
		}
		p, err := srv.deps.ProfileAdmin.Get(ctx, alias)
		if err != nil {
			return profileErrorResult(err), nil
		}
		return MarshalResult(apimap.Profile(p))
	}
}

func profileListHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, request gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		if srv.deps.ProfileAdmin == nil {
			return unavailable("profile service"), nil
		}
		// The window is parsed before the service call, as on REST.
		window, err := apimap.ParseWindowArgs(request.GetArguments())
		if err != nil {
			return inputError(err), nil
		}
		list, err := srv.deps.ProfileAdmin.List(ctx)
		if err != nil {
			return profileErrorResult(err), nil
		}
		out := apimap.ApplyWindow(apimap.Profiles(list), window)
		if out == nil {
			out = []apidto.Profile{}
		}
		return MarshalResult(out)
	}
}

func providerCapabilitiesHandler(srv *Server) server.ToolHandlerFunc {
	return func(ctx context.Context, _ gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
		if srv.deps.ProfileAdmin == nil {
			return unavailable("profile service"), nil
		}
		rules, err := srv.deps.ProfileAdmin.Capabilities(ctx)
		if err != nil {
			return profileErrorResult(err), nil
		}
		return MarshalResult(apimap.CapabilityRules(rules))
	}
}
