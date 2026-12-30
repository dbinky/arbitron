package http

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/provider"
)

// InstanceService defines the engine methods needed by instance handlers.
type InstanceService interface {
	ListInstances(ctx context.Context, filters instance.ListFilters) ([]instance.InstanceSummary, error)
	// ListEnriched returns the authorized page with additive enriched fields.
	// When the enricher is unwired, rows carry the run name only. Implementations
	// apply the same authz as ListInstances.
	ListEnriched(ctx context.Context, filters instance.ListFilters) ([]instance.EnrichedInstanceSummary, error)
	GetInstance(ctx context.Context, id uuid.UUID) (*instance.Instance, error)
	GetTrace(ctx context.Context, id uuid.UUID) ([]instance.NodeExecution, error)
	GetNodeTrace(ctx context.Context, id uuid.UUID, nodeID string) (*instance.NodeExecution, error)
	GetVariables(ctx context.Context, id uuid.UUID) (map[string]any, error)
	GetVariableHistory(ctx context.Context, id uuid.UUID) ([]instance.VariableSnapshot, error)
	GetInterventions(ctx context.Context, id uuid.UUID) ([]instance.Intervention, error)
	Pause(ctx context.Context, id uuid.UUID) error
	PauseHold(ctx context.Context, id uuid.UUID, key string) error
	Resume(ctx context.Context, id uuid.UUID) error
	ResumeHold(ctx context.Context, id uuid.UUID, key string) error
	Cancel(ctx context.Context, id uuid.UUID) error
	Retry(ctx context.Context, id uuid.UUID, variableEdits map[string]any) error
	Rerun(ctx context.Context, id uuid.UUID) (uuid.UUID, error)
	SetPriority(ctx context.Context, id uuid.UUID, priority string) error
}

// GraphStateService reads the authorized aggregate state of a run and its
// descendants under the request identity.
type GraphStateService interface {
	GraphState(ctx context.Context, id uuid.UUID) (*engine.GraphState, error)
}

// InstanceHandler handles REST API requests for instance operations.
type InstanceHandler struct {
	instances    instance.InstanceRepository
	nodeExecs    instance.NodeExecutionRepository
	snapshots    instance.VariableSnapshotRepository
	service      InstanceService
	dismissals   instance.DismissalRepository
	currentUser  CurrentUserResolver
	layouts      LayoutQueryService
	graphState   GraphStateService
	instanceList *engine.InstanceListQuery
}

// NewInstanceHandler creates a new InstanceHandler with its dependencies.
func NewInstanceHandler(
	instances instance.InstanceRepository,
	nodeExecs instance.NodeExecutionRepository,
	snapshots instance.VariableSnapshotRepository,
	service InstanceService,
) *InstanceHandler {
	return &InstanceHandler{
		instances: instances,
		nodeExecs: nodeExecs,
		snapshots: snapshots,
		service:   service,
		// Default to Null Objects so the handler body never nil-checks the
		// dismissal seam. When the feature is enabled, SetDismissals swaps in the
		// real repo + resolver; route registration decides endpoint exposure.
		dismissals:  nullDismissalRepository{},
		currentUser: nullUserResolver{},
	}
}

// SetDismissals wires the per-user dismissal repository and acting-user seam so
// the Dismiss/Restore/DismissAll handlers and the per-user List can operate.
// Kept as a setter (rather than constructor args) so existing NewInstanceHandler
// call sites compile unchanged. When unset, the Null Object defaults apply and
// dismissal routes are not registered.
func (h *InstanceHandler) SetDismissals(dismissals instance.DismissalRepository, currentUser CurrentUserResolver) {
	h.dismissals = dismissals
	h.currentUser = currentUser
}

// SetLayouts wires the authorized snapshot-revision layout query seam.
func (h *InstanceHandler) SetLayouts(l LayoutQueryService) {
	h.layouts = l
}

// SetGraphState wires the aggregate read model before serving requests.
func (h *InstanceHandler) SetGraphState(gs GraphStateService) {
	h.graphState = gs
}

// SetInstanceList wires the shared dismissal-aware list query.
func (h *InstanceHandler) SetInstanceList(q *engine.InstanceListQuery) {
	h.instanceList = q
}

// retryRequest is the optional JSON body for retrying an instance.
type retryRequest struct {
	Variables map[string]any `json:"variables"`
}

// parseInstanceID extracts and validates the instance UUID from the URL.
func parseInstanceID(r *http.Request) (uuid.UUID, error) {
	idStr := chi.URLParam(r, "id")
	return uuid.Parse(idStr)
}

// engineErrorSentinels are the lifecycle sentinels the instance handlers map;
// any other error stays 500 INTERNAL_ERROR (apimap.ClassifyKnown).
var engineErrorSentinels = []error{
	// A held server is temporarily unable to start work: 503 tells the client to
	// come back after the release, where a conflict would look permanent.
	engine.ErrMaintenanceHold,
	instance.ErrNotFound,
	instance.ErrForbidden,
	instance.ErrNotRunning,
	instance.ErrNotPaused,
	instance.ErrNotFailed,
	instance.ErrNotQueued,
	instance.ErrNotWaiting,
	instance.ErrCannotCancel,
	instance.ErrCannotRetry,
	instance.ErrCannotRerun,
	instance.ErrWorkspaceExpired,
	// A rerun is a new run, so it meets the same start refusal as a trigger.
	provider.ErrSecondModelFamilyRequired,
}

// mapEngineError maps an engine error to its HTTP status via the shared classifier.
func mapEngineError(err error) int {
	return apimap.ClassifyKnown(err, engineErrorSentinels...).Status
}

// mapEngineErrorCode maps an engine error to its REST code via the shared classifier.
func mapEngineErrorCode(err error) string {
	return apimap.ClassifyKnown(err, engineErrorSentinels...).Code
}

const (
	// sharedWindowLimit is the single row cap for the category base window that
	// BOTH List and DismissAll operate on. It lives in exactly one place so the
	// two endpoints provably act on the same set: "Dismiss All dismisses exactly
	// what is listed." A client may request a smaller limit on List, but the
	// default window — and the set DismissAll dismisses — is this constant.
	sharedWindowLimit = engine.InstanceListWindowLimit
	maxRetryBodyBytes = 1 << 20 // 1 MiB
)

// baseWindowFilters builds the category base window shared by List and
// DismissAll: a state filter, an optional since cutoff, and the one shared row
// limit. Per-call-site concerns (includeDismissed filtering, paging offset, and
// the per-user dismissed-set subtraction) are deliberately NOT part of the base
// window and stay explicit at each call site.
func baseWindowFilters(state *instance.State, since *time.Time) instance.ListFilters {
	return instance.ListFilters{
		State: state,
		Since: since,
		Limit: sharedWindowLimit,
	}
}

// List parses narrowing filters and projects the shared dismissal-aware query.
func (h *InstanceHandler) List(w http.ResponseWriter, r *http.Request) {
	var state *instance.State
	if s := r.URL.Query().Get("state"); s != "" {
		st := instance.State(s)
		state = &st
	}
	var since *time.Time
	if s := r.URL.Query().Get("since"); s != "" {
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			since = &t
		}
	}

	filters := engine.InstanceListRequest{State: state, Since: since}
	if wn := r.URL.Query().Get("workflowName"); wn != "" {
		filters.WorkflowName = &wn
	}
	if l := r.URL.Query().Get("limit"); l != "" {
		if parsed, err := strconv.Atoi(l); err == nil && parsed > 0 {
			filters.Limit = parsed
		}
	}
	if o := r.URL.Query().Get("offset"); o != "" {
		if parsed, err := strconv.Atoi(o); err == nil && parsed >= 0 {
			filters.Offset = parsed
		}
	}

	// The parent selector is a caller-supplied narrowing on this endpoint.
	// It composes with — and can never replace — the owner/department constraints
	// ListEnriched service-sets from the request identity. Decoding goes through
	// the shared domain parser so REST and the MCP tool cannot drift.
	//
	// A MALFORMED selector is rejected rather than silently degrading to an
	// unfiltered list, which would show the caller far more than they asked for.
	scope, parentID, perr := instance.ParseParentScope(r.URL.Query().Get("parent"))
	if perr != nil {
		WriteError(w, http.StatusBadRequest, "INVALID_PARENT", perr.Error())
		return
	}
	filters.ParentScope = scope
	filters.ParentInstanceID = parentID

	// This narrowing composes with the service-set visibility scope.
	if r.URL.Query().Has("activeDescendantAncestors") {
		switch r.URL.Query().Get("activeDescendantAncestors") {
		case "true", "1":
			filters.ActiveDescendantAncestors = true
		case "false", "0":
			filters.ActiveDescendantAncestors = false
		default:
			WriteError(w, http.StatusBadRequest, "INVALID_FILTER", "activeDescendantAncestors must be true, false, 1 or 0")
			return
		}
	}

	includeDismissed := false
	if v := r.URL.Query().Get("includeDismissed"); v != "" {
		if parsed, perr := strconv.ParseBool(v); perr == nil {
			includeDismissed = parsed
		}
	}

	filters.IncludeDismissed = includeDismissed
	query := h.instanceList
	if query == nil {
		query = engine.NewInstanceListQueryFor(h.service, h.dismissals, func(context.Context) (uuid.UUID, error) {
			return h.currentUser.CurrentUser(r)
		})
	}
	page, err := query.List(r.Context(), filters)
	if err != nil {
		switch {
		case errors.Is(err, instance.ErrNotFound):
			WriteJSON(w, http.StatusOK, apidto.InstanceList{})
		case errors.Is(err, engine.ErrInstanceListActingUser):
			WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to resolve user")
		case errors.Is(err, engine.ErrInstanceListDismissals):
			WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to load dismissals")
		default:
			WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to list instances")
		}
		return
	}

	// Identity PII is revealed only to the owner or an admin by the mapper.
	out := make(apidto.InstanceList, 0, len(page.Items))
	for _, entry := range page.Items {
		out = append(out, apimap.EnrichedListItem(r.Context(), entry.Summary, entry.Dismissed))
	}
	WriteJSON(w, http.StatusOK, out)
}

// Get handles GET /instances/{id} and returns the full instance.
func (h *InstanceHandler) Get(w http.ResponseWriter, r *http.Request) {
	id, err := parseInstanceID(r)
	if err != nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid instance ID: "+chi.URLParam(r, "id"))
		return
	}

	inst, err := h.service.GetInstance(r.Context(), id)
	if err != nil {
		if errors.Is(err, instance.ErrNotFound) {
			WriteError(w, http.StatusNotFound, "NOT_FOUND", "instance not found: "+id.String())
			return
		}
		WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to get instance")
		return
	}

	resp := apimap.Instance(inst)
	parentID, err := apimap.VisibleParentID(r.Context(), h.service, inst)
	if err != nil {
		WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to resolve parent instance")
		return
	}
	resp.ParentInstanceID = parentID
	resp.Layout = apimap.LayoutView(apimap.InstanceLayout(r.Context(), h.layouts, inst))
	WriteJSON(w, http.StatusOK, resp)
}

// GraphState handles GET /instances/{id}/graph-state. Error responses mirror
// Get so an unviewable root remains indistinguishable from an absent one.
func (h *InstanceHandler) GraphState(w http.ResponseWriter, r *http.Request) {
	id, err := parseInstanceID(r)
	if err != nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid instance ID: "+chi.URLParam(r, "id"))
		return
	}
	if h.graphState == nil {
		WriteError(w, http.StatusNotImplemented, "NOT_IMPLEMENTED", "graph state is not available")
		return
	}

	gs, err := h.graphState.GraphState(r.Context(), id)
	if err != nil {
		if errors.Is(err, instance.ErrNotFound) {
			WriteError(w, http.StatusNotFound, "NOT_FOUND", "instance not found: "+id.String())
			return
		}
		WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to get instance")
		return
	}
	WriteJSON(w, http.StatusOK, gs)
}

// parseOptionalHold parses the raw query strictly, then reads the optional
// hold parameter. A malformed query is a 400 rather than silently dropped,
// and a present-but-empty hold is refused before any engine call.
func parseOptionalHold(w http.ResponseWriter, r *http.Request) (hold string, present, ok bool) {
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid query string")
		return "", false, false
	}
	if !values.Has("hold") {
		return "", false, true
	}
	hold = values.Get("hold")
	if hold == "" {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "hold must not be empty")
		return "", true, false
	}
	return hold, true, true
}

// Pause handles POST /instances/{id}/pause.
func (h *InstanceHandler) Pause(w http.ResponseWriter, r *http.Request) {
	hold, present, ok := parseOptionalHold(w, r)
	if !ok {
		return
	}
	id, err := parseInstanceID(r)
	if err != nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid instance ID")
		return
	}

	if present {
		err = h.service.PauseHold(r.Context(), id, hold)
	} else {
		err = h.service.Pause(r.Context(), id)
	}
	if err != nil {
		status := mapEngineError(err)
		WriteError(w, status, mapEngineErrorCode(err), err.Error())
		return
	}

	WriteJSON(w, http.StatusOK, apidto.StatusResult{Status: "paused"})
}

// Resume handles POST /instances/{id}/resume.
func (h *InstanceHandler) Resume(w http.ResponseWriter, r *http.Request) {
	hold, present, ok := parseOptionalHold(w, r)
	if !ok {
		return
	}
	id, err := parseInstanceID(r)
	if err != nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid instance ID")
		return
	}

	if present {
		err = h.service.ResumeHold(r.Context(), id, hold)
	} else {
		err = h.service.Resume(r.Context(), id)
	}
	if err != nil {
		status := mapEngineError(err)
		WriteError(w, status, mapEngineErrorCode(err), err.Error())
		return
	}

	WriteJSON(w, http.StatusOK, apidto.StatusResult{Status: "resumed"})
}

// Cancel handles POST /instances/{id}/cancel.
func (h *InstanceHandler) Cancel(w http.ResponseWriter, r *http.Request) {
	id, err := parseInstanceID(r)
	if err != nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid instance ID")
		return
	}

	if err := h.service.Cancel(r.Context(), id); err != nil {
		status := mapEngineError(err)
		WriteError(w, status, mapEngineErrorCode(err), err.Error())
		return
	}

	// The cancel may have succeeded only by stopping descendants of a terminal
	// parent whose own state is unchanged, so report the state it ended in.
	resp := apidto.StatusResult{Status: "cancel_requested"}
	if inst, err := h.service.GetInstance(r.Context(), id); err == nil && inst != nil {
		resp.Status = instance.CancelStatus(inst.State)
		resp.State = string(inst.State)
	}
	WriteJSON(w, http.StatusOK, resp)
}

// Retry handles POST /instances/{id}/retry with optional variable edits.
func (h *InstanceHandler) Retry(w http.ResponseWriter, r *http.Request) {
	id, err := parseInstanceID(r)
	if err != nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid instance ID")
		return
	}

	var req retryRequest
	if r.Body != nil && r.ContentLength != 0 {
		r.Body = http.MaxBytesReader(w, r.Body, maxRetryBodyBytes)
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid request body: "+err.Error())
			return
		}
	}

	if err := h.service.Retry(r.Context(), id, req.Variables); err != nil {
		status := mapEngineError(err)
		WriteError(w, status, mapEngineErrorCode(err), err.Error())
		return
	}

	WriteJSON(w, http.StatusOK, apidto.StatusResult{Status: "retrying"})
}

// Rerun handles POST /instances/{id}/rerun.
func (h *InstanceHandler) Rerun(w http.ResponseWriter, r *http.Request) {
	id, err := parseInstanceID(r)
	if err != nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid instance ID")
		return
	}

	newID, err := h.service.Rerun(r.Context(), id)
	if err != nil {
		status := mapEngineError(err)
		WriteError(w, status, mapEngineErrorCode(err), err.Error())
		return
	}

	WriteJSON(w, http.StatusCreated, apidto.RerunResult{InstanceID: newID.String(), State: "running"})
}

// isDismissibleState reports whether a state is dismissible (completed or
// failed). Note: this is narrower than stream_handler's isTerminalState, which
// also includes cancelled; only completed/failed items can be dismissed.
func isDismissibleState(s instance.State) bool {
	return s == instance.StateCompleted || s == instance.StateFailed
}

// Dismiss handles POST /instances/{id}/dismiss. Per-user; terminal-only.
func (h *InstanceHandler) Dismiss(w http.ResponseWriter, r *http.Request) {
	id, err := parseInstanceID(r)
	if err != nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid instance ID")
		return
	}
	inst, err := h.instances.Get(r.Context(), id)
	if err != nil {
		if errors.Is(err, instance.ErrNotFound) {
			WriteError(w, http.StatusNotFound, "NOT_FOUND", "instance not found: "+id.String())
			return
		}
		WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to get instance")
		return
	}
	if !isDismissibleState(inst.State) {
		WriteError(w, http.StatusConflict, "CONFLICT", "only completed or failed instances can be dismissed")
		return
	}
	user, err := h.currentUser.CurrentUser(r)
	if err != nil {
		WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to resolve user")
		return
	}
	if err := h.dismissals.Dismiss(r.Context(), user, id); err != nil {
		WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to dismiss instance")
		return
	}
	WriteJSON(w, http.StatusOK, apidto.StatusResult{Status: "ok"})
}

// Restore handles POST /instances/{id}/restore. Per-user; idempotent no-op if
// not currently dismissed.
func (h *InstanceHandler) Restore(w http.ResponseWriter, r *http.Request) {
	id, err := parseInstanceID(r)
	if err != nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid instance ID")
		return
	}
	user, err := h.currentUser.CurrentUser(r)
	if err != nil {
		WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to resolve user")
		return
	}
	if err := h.dismissals.Restore(r.Context(), user, id); err != nil {
		WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to restore instance")
		return
	}
	WriteJSON(w, http.StatusOK, apidto.StatusResult{Status: "ok"})
}

// DismissAll handles POST /instances/dismiss-all?state=failed|completed. It
// dismisses every instance currently listed in that category for the acting
// user (the same window the dashboard shows). Empty category is a no-op.
func (h *InstanceHandler) DismissAll(w http.ResponseWriter, r *http.Request) {
	stateParam := r.URL.Query().Get("state")
	if stateParam != string(instance.StateFailed) && stateParam != string(instance.StateCompleted) {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "state must be 'failed' or 'completed'")
		return
	}
	user, err := h.currentUser.CurrentUser(r)
	if err != nil {
		WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to resolve user")
		return
	}
	state := instance.State(stateParam)
	var since *time.Time
	if s := r.URL.Query().Get("since"); s != "" {
		if t, perr := time.Parse(time.RFC3339, s); perr == nil {
			since = &t
		}
	}
	// Same base window as List, so DismissAll dismisses exactly the set the
	// dashboard lists. DismissAll deliberately omits List's includeDismissed
	// filtering and dismissed-set subtraction: it dismisses everything in the
	// window regardless of current per-user dismissed state.
	//
	// It routes through the SERVICE, not the raw repository: the repository's
	// visibility predicate fails closed, and the service is what derives the
	// caller's scope from the request identity. Reading the repository directly
	// relied on the repository inferring "admin" from an unscoped filter set —
	// the exact inference that made an unscoped list return the full table.
	summaries, err := h.service.ListInstances(r.Context(), baseWindowFilters(&state, since))
	if err != nil {
		WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to list instances")
		return
	}
	// SECURITY: the id-set is derived 100% server-side from instances.List —
	// never from client input — so DismissMany cannot be turned into a
	// write-IDOR. One atomic multi-row write (no partial-commit-then-500 path).
	ids := make([]uuid.UUID, 0, len(summaries))
	for _, s := range summaries {
		ids = append(ids, s.ID)
	}
	if err := h.dismissals.DismissMany(r.Context(), user, ids); err != nil {
		WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to dismiss instances")
		return
	}
	WriteJSON(w, http.StatusOK, apidto.StatusResult{Status: "ok"})
}

// GetTrace handles GET /instances/{id}/trace and returns ordered execution records.
func (h *InstanceHandler) GetTrace(w http.ResponseWriter, r *http.Request) {
	id, err := parseInstanceID(r)
	if err != nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid instance ID")
		return
	}

	window, ok := parseWindow(w, r)
	if !ok {
		return
	}
	execs, err := h.service.GetTrace(r.Context(), id)
	if err != nil {
		if errors.Is(err, instance.ErrNotFound) {
			WriteError(w, http.StatusNotFound, "NOT_FOUND", "instance not found: "+id.String())
			return
		}
		WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to list trace records")
		return
	}

	WriteJSON(w, http.StatusOK, apimap.NodeExecutions(apimap.WindowNodeExecutions(execs, window)))
}

// GetNodeTrace handles GET /instances/{id}/trace/{nodeId} and returns a single node execution.
func (h *InstanceHandler) GetNodeTrace(w http.ResponseWriter, r *http.Request) {
	id, err := parseInstanceID(r)
	if err != nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid instance ID")
		return
	}

	nodeID := chi.URLParam(r, "nodeId")
	exec, err := h.service.GetNodeTrace(r.Context(), id, nodeID)
	if err != nil {
		if errors.Is(err, instance.ErrNotFound) {
			// Covers both an unauthorized/absent instance and a missing node
			// execution; the message stays node-oriented to match prior behavior.
			WriteError(w, http.StatusNotFound, "NOT_FOUND", "node execution not found: "+nodeID)
			return
		}
		WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to get node execution")
		return
	}

	WriteJSON(w, http.StatusOK, apimap.NodeExecution(exec))
}

// GetVariables handles GET /instances/{id}/variables and returns current instance variables.
func (h *InstanceHandler) GetVariables(w http.ResponseWriter, r *http.Request) {
	id, err := parseInstanceID(r)
	if err != nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid instance ID")
		return
	}

	vars, err := h.service.GetVariables(r.Context(), id)
	if err != nil {
		if errors.Is(err, instance.ErrNotFound) {
			WriteError(w, http.StatusNotFound, "NOT_FOUND", "instance not found: "+id.String())
			return
		}
		WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to get instance")
		return
	}

	WriteJSON(w, http.StatusOK, vars)
}

// GetVariableHistory handles GET /instances/{id}/variables/history and returns
// the ordered history of variable snapshots.
func (h *InstanceHandler) GetVariableHistory(w http.ResponseWriter, r *http.Request) {
	id, err := parseInstanceID(r)
	if err != nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid instance ID")
		return
	}

	window, ok := parseWindow(w, r)
	if !ok {
		return
	}
	snaps, err := h.service.GetVariableHistory(r.Context(), id)
	if err != nil {
		if errors.Is(err, instance.ErrNotFound) {
			WriteError(w, http.StatusNotFound, "NOT_FOUND", "instance not found: "+id.String())
			return
		}
		WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to list variable history")
		return
	}

	WriteJSON(w, http.StatusOK, apimap.VariableSnapshots(apimap.WindowVariableSnapshots(snaps, window)))
}

// GetInterventions handles GET /instances/{id}/interventions and returns the
// intervention audit trail. Visible to the instance owner and admins; a
// non-viewer gets 404 (existence not leaked).
func (h *InstanceHandler) GetInterventions(w http.ResponseWriter, r *http.Request) {
	id, err := parseInstanceID(r)
	if err != nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid instance ID")
		return
	}

	window, ok := parseWindow(w, r)
	if !ok {
		return
	}
	ivs, err := h.service.GetInterventions(r.Context(), id)
	if err != nil {
		if errors.Is(err, instance.ErrNotFound) {
			WriteError(w, http.StatusNotFound, "NOT_FOUND", "instance not found: "+id.String())
			return
		}
		WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to list interventions")
		return
	}

	WriteJSON(w, http.StatusOK, apimap.Interventions(apimap.WindowInterventions(ivs, window)))
}

// priorityRequest is the JSON body for changing instance priority.
type priorityRequest struct {
	Priority string `json:"priority"`
}

// SetPriority handles POST /instances/{id}/priority.
func (h *InstanceHandler) SetPriority(w http.ResponseWriter, r *http.Request) {
	id, err := parseInstanceID(r)
	if err != nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid instance ID")
		return
	}

	var req priorityRequest
	if r.Body == nil || r.ContentLength == 0 {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "request body required")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxRetryBodyBytes)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid request body: "+err.Error())
		return
	}

	// Validate priority value.
	if err := instance.ValidatePriority(req.Priority); err != nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid priority: must be high, normal, or low")
		return
	}

	if err := h.service.SetPriority(r.Context(), id, req.Priority); err != nil {
		status := mapEngineError(err)
		WriteError(w, status, mapEngineErrorCode(err), err.Error())
		return
	}

	WriteJSON(w, http.StatusOK, apidto.StatusResult{Status: "priority_updated"})
}
