package http

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/layout"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/arbitron/arbitron/domain/workflow"
)

// callerOwner returns the authenticated caller's user ID from context. The
// Phase 1 auth middleware guarantees an identity is present on every request
// reaching these handlers.
func callerOwner(ctx context.Context) uuid.UUID {
	return identity.MustFromContext(ctx).UserID
}

// callerPrivate returns the caller's private storage scope.
func callerPrivate(ctx context.Context) workflow.Scope {
	return workflow.Private(callerOwner(ctx))
}

// ownerBoundChecker adapts a scope-aware engine.FileReader to the owner-blind
// workflow.FileChecker by binding the caller's owner, so validation searches
// the caller's private workspace first then shared.
type ownerBoundChecker struct {
	fr    engine.FileReader
	owner uuid.UUID
}

func (c ownerBoundChecker) FileExists(workflowName, relativePath string) bool {
	return c.fr.FileExists(c.owner, workflowName, relativePath)
}

// writeSharedReadOnlyOrNotFound maps a write-path error to the right HTTP
// status: pending recovery → 503, shared-read-only → 409, not-found → 404.
// It returns false for other errors (caller handles the remaining cases).
func writeSharedReadOnlyOrNotFound(w http.ResponseWriter, name string, err error) bool {
	if writeMutationPending(w, err) {
		return true
	}
	c := apimap.ClassifyKnown(err, workflow.ErrSharedReadOnly, workflow.ErrNotFound)
	switch c.Code {
	case "CONFLICT":
		WriteError(w, c.Status, c.Code, err.Error())
		return true
	case "NOT_FOUND":
		WriteError(w, c.Status, c.Code, "workflow not found: "+name)
		return true
	}
	return false
}

// TriggerService defines the engine trigger method needed by workflow handlers.
// The request context carries the triggering identity (injected by the auth
// middleware) so the engine resolves the caller's visible scopes and stamps the
// triggering user as the instance owner.
type TriggerService interface {
	TriggerWithDepartment(ctx context.Context, workflowName string, variables map[string]any, priority string, department string) (uuid.UUID, bool, error)
}

// Service is an alias retained for the EngineService composition in
// server.go; it carries the Trigger method the engine satisfies.
type Service = TriggerService

// workflowStatsReader is a consumer-side interface for reading workflow
// execution statistics. It avoids importing the full InstanceRepository and
// keeps the dependency surface minimal (accept interfaces, return structs).
type workflowStatsReader interface {
	Stats(ctx context.Context, workflowName string, from time.Time, to time.Time) (*instance.WorkflowStats, error)
}

// WorkflowHandler handles REST API requests for workflow operations.
type WorkflowHandler struct {
	repo           workflow.Repository
	wfSvc          *workflow.Service
	workflowRead   *layout.WorkflowReadService
	service        TriggerService
	fileReader     engine.FileReader
	stats          workflowStatsReader
	profileChecker workflow.ProfileChecker
	connChecker    workflow.ConnectionChecker
	readiness      workflow.ProfileReadinessReader
}

// SetProfileReadiness makes explicit validation report each profile's effective
// definition and readiness. Unset (nil) keeps the checker-based passes.
func (h *WorkflowHandler) SetProfileReadiness(r workflow.ProfileReadinessReader) {
	h.readiness = r
}

// SetConnectionChecker injects the workflow.ConnectionChecker used to validate
// that a profile's non-empty ConnectionRef names an existing connection. When
// unset (nil), the connection-reference validation pass is skipped.
func (h *WorkflowHandler) SetConnectionChecker(cc workflow.ConnectionChecker) {
	h.connChecker = cc
}

// NewWorkflowHandler creates a new WorkflowHandler with its dependencies.
// An optional workflow.ProfileChecker may be supplied as the final argument to
// enable model_profile validation; when omitted (or nil), the model_profile
// validation pass is skipped.
func NewWorkflowHandler(repo workflow.Repository, service TriggerService, fileReader engine.FileReader, stats workflowStatsReader, profileChecker ...workflow.ProfileChecker) *WorkflowHandler {
	var pc workflow.ProfileChecker
	if len(profileChecker) > 0 {
		pc = profileChecker[0]
	}
	wfSvc := workflow.NewWorkflowService(repo, nil)
	if scoped, ok := fileReader.(workflow.ScopedFileReader); ok {
		wfSvc.SetScopedFileReader(scoped)
	}
	if stats != nil {
		// The stats read path is gated by the service (CanSeePublication); wire the
		// raw reader behind that boundary so the handler never queries it directly.
		wfSvc.SetStatsReader(stats)
	}
	return &WorkflowHandler{
		repo:           repo,
		wfSvc:          wfSvc,
		service:        service,
		fileReader:     fileReader,
		stats:          stats,
		profileChecker: pc,
	}
}

// SetWorkflowService overrides the internally-constructed Service, e.g.
// to wire a real PublisherLookup once the published_workflows repo exists. The
// stats read port is re-applied to the injected service so the gated Stats path
// keeps working through the production (publisher-aware) service.
func (h *WorkflowHandler) SetWorkflowService(svc *workflow.Service) {
	if svc != nil {
		if h.stats != nil {
			svc.SetStatsReader(h.stats)
		}
		h.wfSvc = svc
	}
}

// SetWorkflowRead installs the shared authorized canonical workflow reader.
func (h *WorkflowHandler) SetWorkflowRead(svc *layout.WorkflowReadService) {
	h.workflowRead = svc
}

// triggerRequest is the JSON body for triggering a workflow.
type triggerRequest struct {
	Variables map[string]any `json:"variables"`
	Priority  string         `json:"priority"`
	// Department optionally stamps the run under one of the caller's departments
	// (must be one they belong to). Empty => default stamping from the resolved
	// publication. An out-of-department value yields 400 (validation, not 403).
	Department string `json:"department"`
}

// safeWorkflowName checks that a workflow name is a plain filename component
// (no path separators, no dot-only names) to prevent directory traversal via
// the URL. "." is rejected because filepath.Join(base, ".") resolves to base
// itself, the same trap as ".." but not caught by the name != ".." check.
func safeWorkflowName(name string) bool {
	return name != "" && !strings.ContainsAny(name, "/\\") && filepath.Clean(name) == name && name != ".." && name != "."
}

// List handles GET /workflows and returns a JSON array of workflow summaries.
func (h *WorkflowHandler) List(w http.ResponseWriter, r *http.Request) {
	win, ok := parseWindow(w, r)
	if !ok {
		return
	}
	summaries, err := h.wfSvc.List(r.Context())
	if err != nil {
		WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to list workflows")
		return
	}
	WriteJSON(w, http.StatusOK, apimap.WorkflowSummaries(apimap.ApplyWindow(summaries, win)))
}

// writeWorkflowDefinition writes the domain manifest through the shared projection.
func writeWorkflowDefinition(w http.ResponseWriter, status int, wf *workflow.Workflow) {
	def, err := apimap.WorkflowDefinition(wf)
	if err != nil {
		WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to encode workflow")
		return
	}
	WriteJSON(w, status, def)
}

// writeWorkflowRead writes the canonical projection without changing the legacy writer.
func writeWorkflowRead(w http.ResponseWriter, wf *workflow.Workflow, view layout.View) {
	out, err := apimap.WorkflowRead(wf, view)
	if err != nil {
		WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to encode workflow")
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

// Get handles GET /workflows/{name} and returns the full workflow definition.
func (h *WorkflowHandler) Get(w http.ResponseWriter, r *http.Request) {
	jsonResult, ok := canonicalResult(w, r)
	if !ok {
		return
	}
	name := chi.URLParam(r, "name")
	if !safeWorkflowName(name) {
		WriteError(w, http.StatusNotFound, "NOT_FOUND", "workflow not found: "+name)
		return
	}
	scope, ok := parseWorkflowScope(w, r)
	if !ok {
		return
	}
	if scope != nil && urlParam(r, "name") == workflow.LibraryRefName {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", restLibraryWorkflowScopeRefusal)
		return
	}
	var wf *workflow.Workflow
	var view layout.View
	var err error
	if jsonResult {
		if h.workflowRead == nil {
			WriteError(w, http.StatusServiceUnavailable, "UNAVAILABLE", "workflow read service unavailable")
			return
		}
		wf, view, err = h.workflowRead.Read(r.Context(), name, scope)
	} else if scope != nil {
		wf, err = h.wfSvc.LoadExact(r.Context(), *scope, name)
	} else {
		wf, err = h.wfSvc.Load(r.Context(), name)
	}
	if err != nil {
		if errors.Is(err, workflow.ErrNotFound) {
			WriteError(w, http.StatusNotFound, "NOT_FOUND", "workflow not found: "+name)
			return
		}
		if writeMutationPending(w, err) {
			return
		}
		WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to load workflow")
		return
	}
	if jsonResult {
		writeWorkflowRead(w, wf, view)
		return
	}
	writeWorkflowDefinition(w, http.StatusOK, wf)
}

// GroupLayout handles GET /workflows/{name}/group-layout using the same
// ownership analysis as run views, over the caller-visible definition.
// Validation errors are reported by the validate endpoint, not this read.
func (h *WorkflowHandler) GroupLayout(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	if !safeWorkflowName(name) {
		WriteError(w, http.StatusNotFound, "NOT_FOUND", "workflow not found: "+name)
		return
	}
	wf, err := h.wfSvc.Load(r.Context(), name)
	if err != nil {
		if errors.Is(err, workflow.ErrNotFound) {
			WriteError(w, http.StatusNotFound, "NOT_FOUND", "workflow not found: "+name)
			return
		}
		WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to load workflow")
		return
	}
	layout, _ := workflow.AnalyzeGroups(wf)
	WriteJSON(w, http.StatusOK, normalizeGroupGraph(layout))
}

// normalizeGroupGraph guarantees empty collections rather than JSON null.
func normalizeGroupGraph(g *workflow.GroupGraph) *workflow.GroupGraph {
	out := workflow.GroupGraph{}
	if g != nil {
		out = *g
	}
	if out.Groups == nil {
		out.Groups = map[string]*workflow.GroupScope{}
	}
	if out.Owner == nil {
		out.Owner = map[string]workflow.BodyOwner{}
	}
	if out.Order == nil {
		out.Order = []string{}
	}
	return &out
}

// Validate handles POST /workflows/{name}/validate and returns validation results.
func (h *WorkflowHandler) Validate(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	if !safeWorkflowName(name) {
		WriteError(w, http.StatusNotFound, "NOT_FOUND", "workflow not found: "+name)
		return
	}
	wf, err := h.wfSvc.Load(r.Context(), name)
	if err != nil {
		if errors.Is(err, workflow.ErrNotFound) {
			WriteError(w, http.StatusNotFound, "NOT_FOUND", "workflow not found: "+name)
			return
		}
		if writeMutationPending(w, err) {
			return
		}
		WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to load workflow")
		return
	}

	var checker workflow.FileChecker
	if h.fileReader != nil {
		checker = ownerBoundChecker{fr: h.fileReader, owner: callerOwner(r.Context())}
	}
	// Use the same caller-scoped group and spawn checks as MCP validation.
	opts := h.wfSvc.GroupValidateOptions(r.Context())
	var errs []workflow.ValidationError
	if h.readiness == nil {
		errs = workflow.Validate(wf, checker, h.profileChecker, h.connChecker, opts...)
	} else if errs, err = workflow.ValidateWithProfileReadiness(r.Context(), wf, checker, h.readiness, opts...); err != nil {
		WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to validate workflow")
		return
	}
	WriteJSON(w, http.StatusOK, apimap.ValidationResult(!hasHardValidationError(errs), errs))
}

// hasHardValidationError reports whether any finding gates validity;
// advisories (Severity "warning") never do.
func hasHardValidationError(errs []workflow.ValidationError) bool {
	for _, e := range errs {
		if e.Severity != "warning" {
			return true
		}
	}
	return false
}

// writeGroupValidationError renders a rejected parallel-group write as 422 with
// the same errors array validate returns. It reports false for other errors.
func writeGroupValidationError(w http.ResponseWriter, err error) bool {
	var gve *workflow.GroupValidationError
	if !errors.As(err, &gve) {
		return false
	}
	WriteJSON(w, http.StatusUnprocessableEntity, apimap.GroupValidationFailure(gve))
	return true
}

const maxTriggerBodyBytes = 1 << 20 // 1 MiB
const maxWriteFileBytes = 10 << 20  // 10 MiB

// Trigger handles POST /workflows/{name}/trigger and creates a new workflow instance.
func (h *WorkflowHandler) Trigger(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	if !safeWorkflowName(name) {
		WriteError(w, http.StatusNotFound, "NOT_FOUND", "workflow not found: "+name)
		return
	}

	var req triggerRequest
	if r.Body != nil && r.ContentLength != 0 {
		r.Body = http.MaxBytesReader(w, r.Body, maxTriggerBodyBytes)
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid request body: "+err.Error())
			return
		}
	}

	if req.Priority == "" {
		req.Priority = "normal"
	}

	id, started, err := h.service.TriggerWithDepartment(r.Context(), name, req.Variables, req.Priority, req.Department)
	if err != nil {
		if writeMutationPending(w, err) {
			return
		}
		if errors.Is(err, workflow.ErrNotFound) {
			WriteError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
			return
		}
		if errors.Is(err, instance.ErrInvalidPriority) {
			classification := apimap.Classify(err)
			WriteError(w, classification.Status, classification.Code, err.Error())
			return
		}
		if errors.Is(err, provider.ErrSecondModelFamilyRequired) {
			classification := apimap.Classify(err)
			WriteError(w, classification.Status, classification.Code, provider.ErrSecondModelFamilyRequired.Error())
			return
		}
		if errors.Is(err, engine.ErrInvalidDepartmentOverride) {
			WriteError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
			return
		}
		if errors.Is(err, engine.ErrGroupExecutionUnsupported) {
			// A capability refusal, not a server fault: the message names the
			// parallel_group node and what the author can do.
			WriteError(w, http.StatusUnprocessableEntity, "UNSUPPORTED_NODE_TYPE", err.Error())
			return
		}
		if strings.Contains(err.Error(), "missing required input") {
			WriteError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
			return
		}
		WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
		return
	}

	status := http.StatusAccepted
	state := "queued"
	if started {
		status = http.StatusCreated
		state = "running"
	}

	WriteJSON(w, status, apidto.TriggerResult{InstanceID: id.String(), State: state})
}

// publishRequest is the JSON body for publishing a private workflow.
type publishRequest struct {
	PublishedName string `json:"publishedName"`
	Visibility    string `json:"visibility"` // "department" | "public"
	Department    string `json:"department,omitempty"`
}

// visibilityRequest is the JSON body for changing a shared workflow's level.
type visibilityRequest struct {
	Visibility string `json:"visibility"`
	Department string `json:"department,omitempty"`
}

// copyRequest is the JSON body for copying a shared workflow.
type copyRequest struct {
	NewName string `json:"newName"`
}

// Publish handles POST /workflows/{name}/publish and copies the caller's
// private workflow into the shared workspace under publishedName.
func (h *WorkflowHandler) Publish(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	if !safeWorkflowName(name) {
		WriteError(w, http.StatusNotFound, "NOT_FOUND", "workflow not found: "+name)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxTriggerBodyBytes)
	var req publishRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid request body: "+err.Error())
		return
	}
	if !safeWorkflowName(req.PublishedName) {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid published name: "+req.PublishedName)
		return
	}

	// Default empty→public to preserve the old single-arg publish contract for
	// existing clients; the service enforces the role gate for the level.
	vis := req.Visibility
	if vis == "" {
		vis = "public"
	}
	if err := h.wfSvc.Publish(r.Context(), name, req.PublishedName, workflow.Visibility(vis), req.Department); err != nil {
		if writeMutationPending(w, err) {
			return
		}
		if writeGroupValidationError(w, err) {
			return
		}
		switch {
		case errors.Is(err, workflow.ErrInvalidVisibility):
			WriteError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
		case errors.Is(err, workflow.ErrUnauthorized):
			WriteError(w, http.StatusForbidden, "FORBIDDEN", err.Error())
		case errors.Is(err, workflow.ErrNotFound):
			WriteError(w, http.StatusNotFound, "NOT_FOUND", "workflow not found: "+name)
		case errors.Is(err, workflow.ErrAlreadyExists):
			WriteError(w, http.StatusConflict, "CONFLICT", err.Error())
		default:
			WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to publish workflow")
		}
		return
	}
	WriteJSON(w, http.StatusOK, apidto.StatusResult{Status: "published", Name: req.PublishedName})
}

// SetVisibility handles PUT /workflows/{name}/visibility and changes an existing
// shared workflow's sharing level. {name} is the published name.
func (h *WorkflowHandler) SetVisibility(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	if !safeWorkflowName(name) {
		WriteError(w, http.StatusNotFound, "NOT_FOUND", "workflow not found: "+name)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxTriggerBodyBytes)
	var req visibilityRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid request body: "+err.Error())
		return
	}
	if err := h.wfSvc.SetVisibility(r.Context(), name, workflow.Visibility(req.Visibility), req.Department); err != nil {
		if writeMutationPending(w, err) {
			return
		}
		switch {
		case errors.Is(err, workflow.ErrInvalidVisibility):
			WriteError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
		case errors.Is(err, workflow.ErrUnauthorized):
			WriteError(w, http.StatusForbidden, "FORBIDDEN", err.Error())
		case errors.Is(err, workflow.ErrNotFound):
			WriteError(w, http.StatusNotFound, "NOT_FOUND", "workflow not found: "+name)
		default:
			WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to set visibility")
		}
		return
	}
	WriteJSON(w, http.StatusOK, apidto.StatusResult{Status: "visibility_updated", Name: name})
}

// Copy handles POST /workflows/{name}/copy and copies a shared workflow into
// the caller's private workspace under newName.
func (h *WorkflowHandler) Copy(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	if !safeWorkflowName(name) {
		WriteError(w, http.StatusNotFound, "NOT_FOUND", "workflow not found: "+name)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxTriggerBodyBytes)
	var req copyRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid request body: "+err.Error())
		return
	}
	if !safeWorkflowName(req.NewName) {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid new name: "+req.NewName)
		return
	}

	if err := h.wfSvc.Copy(r.Context(), name, req.NewName); err != nil {
		if writeMutationPending(w, err) {
			return
		}
		if writeGroupValidationError(w, err) {
			return
		}
		switch {
		case errors.Is(err, workflow.ErrAlreadyExists):
			WriteError(w, http.StatusConflict, "CONFLICT", err.Error())
		case errors.Is(err, workflow.ErrNotFound):
			WriteError(w, http.StatusNotFound, "NOT_FOUND", "workflow not found: "+name)
		default:
			WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to copy workflow")
		}
		return
	}
	WriteJSON(w, http.StatusOK, apidto.StatusResult{Status: "copied", Name: req.NewName})
}

// Stats handles GET /workflows/{name}/stats and returns execution statistics.
func (h *WorkflowHandler) Stats(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	if !safeWorkflowName(name) {
		WriteError(w, http.StatusNotFound, "NOT_FOUND", "workflow not found: "+name)
		return
	}

	if h.stats == nil {
		WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "stats not available")
		return
	}

	now := time.Now().UTC()
	from := now.AddDate(0, 0, -30)
	to := now

	if v := r.URL.Query().Get("from"); v != "" {
		parsed, err := time.Parse(time.RFC3339, v)
		if err != nil {
			WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid from parameter: "+err.Error())
			return
		}
		from = parsed
	}
	if v := r.URL.Query().Get("to"); v != "" {
		parsed, err := time.Parse(time.RFC3339, v)
		if err != nil {
			WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid to parameter: "+err.Error())
			return
		}
		to = parsed
	}

	// Route through the service so the access decision (CanSeePublication /
	// ownership) is enforced at the authorization boundary, not the repo. A name
	// the caller cannot see comes back as ErrNotFound → 404 (NOT 403), so the
	// endpoint is not a cross-scope existence oracle.
	stats, err := h.wfSvc.Stats(r.Context(), name, from, to)
	if err != nil {
		switch {
		case errors.Is(err, workflow.ErrNotFound):
			WriteError(w, http.StatusNotFound, "NOT_FOUND", "workflow not found: "+name)
		case errors.Is(err, workflow.ErrInvalidStatsRange):
			WriteError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
		default:
			WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to fetch stats")
		}
		return
	}

	WriteJSON(w, http.StatusOK, apimap.WorkflowStats(stats))
}

// decodeWorkflowManifest consumes the complete bounded body before any write.
// Unlike optional action bodies, a manifest must be one non-null JSON object.
func decodeWorkflowManifest(w http.ResponseWriter, r *http.Request) (*workflow.Workflow, bool) {
	if r.Body == nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "request body must be a JSON object")
		return nil, false
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxAPIBodyBytes))
	if err != nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "request body could not be read or exceeds 1 MiB")
		return nil, false
	}
	var wf *workflow.Workflow
	if err := json.Unmarshal(data, &wf); err != nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid request body: "+err.Error())
		return nil, false
	}
	if wf == nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "request body must be a JSON object")
		return nil, false
	}
	return wf, true
}

// Create handles POST /workflows and creates a new workflow definition.
func (h *WorkflowHandler) Create(w http.ResponseWriter, r *http.Request) {
	wf, ok := decodeWorkflowManifest(w, r)
	if !ok {
		return
	}
	if !safeWorkflowName(wf.Name) {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid workflow name: "+wf.Name)
		return
	}

	if err := h.wfSvc.Create(r.Context(), wf.Name, wf); err != nil {
		if writeMutationPending(w, err) {
			return
		}
		if writeGroupValidationError(w, err) {
			return
		}
		if errors.Is(err, workflow.ErrAlreadyExists) {
			WriteError(w, http.StatusConflict, "CONFLICT", err.Error())
			return
		}
		WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to create workflow")
		return
	}
	writeWorkflowDefinition(w, http.StatusCreated, wf)
}

// Update handles PUT /workflows/{name} and updates an existing workflow definition.
func (h *WorkflowHandler) Update(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	if !safeWorkflowName(name) {
		WriteError(w, http.StatusNotFound, "NOT_FOUND", "workflow not found: "+name)
		return
	}

	wf, ok := decodeWorkflowManifest(w, r)
	if !ok {
		return
	}
	// URL path is authoritative for the workflow name; overwrite whatever the
	// body contained so workflow.json stays consistent with its directory name.
	wf.Name = name

	if err := h.wfSvc.Update(r.Context(), name, wf); err != nil {
		if writeGroupValidationError(w, err) {
			return
		}
		if writeSharedReadOnlyOrNotFound(w, name, err) {
			return
		}
		WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to update workflow")
		return
	}
	writeWorkflowDefinition(w, http.StatusOK, wf)
}

// Delete handles DELETE /workflows/{name} and removes a workflow definition.
func (h *WorkflowHandler) Delete(w http.ResponseWriter, r *http.Request) {
	jsonResult, ok := canonicalResult(w, r)
	if !ok {
		return
	}
	name := chi.URLParam(r, "name")
	if !safeWorkflowName(name) {
		WriteError(w, http.StatusNotFound, "NOT_FOUND", "workflow not found: "+name)
		return
	}

	if err := h.wfSvc.Delete(r.Context(), name); err != nil {
		if writeSharedReadOnlyOrNotFound(w, name, err) {
			return
		}
		// Map the admin-lifecycle sentinels to the SAME statuses the MCP adapter's
		// mapLifecycleError uses, so the two transports agree on the service
		// contract: an authz denial is 403 (not a 500 that corrupts alerting and
		// invites retries) and a running-instance refusal is a 409 conflict.
		switch {
		case errors.Is(err, workflow.ErrForbidden), errors.Is(err, workflow.ErrUnauthorized):
			WriteError(w, http.StatusForbidden, "FORBIDDEN", err.Error())
		case errors.Is(err, workflow.ErrHasRunningInstances):
			WriteError(w, http.StatusConflict, "CONFLICT", err.Error())
		default:
			WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to delete workflow")
		}
		return
	}
	if jsonResult {
		WriteJSON(w, http.StatusOK, apidto.WorkflowLifecycleResult{Status: "deleted", Name: name})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ListFiles handles GET /workflows/{name}/files and returns the list of files
// in a workflow directory.
func (h *WorkflowHandler) ListFiles(w http.ResponseWriter, r *http.Request) {
	isLib, ok := routeLibraryRequest(w, r)
	if !ok {
		return
	}
	if isLib {
		h.libraryListFiles(w, r)
		return
	}
	name := chi.URLParam(r, "name")
	if !safeWorkflowName(name) {
		WriteError(w, http.StatusNotFound, "NOT_FOUND", "workflow not found: "+name)
		return
	}

	win, ok := parseWindow(w, r)
	if !ok {
		return
	}
	scope, ok := parseWorkflowScope(w, r)
	if !ok {
		return
	}
	var files []string
	var err error
	if scope != nil {
		files, err = h.wfSvc.ListFilesExact(r.Context(), *scope, name)
	} else {
		files, err = h.wfSvc.ListFiles(r.Context(), name)
	}
	if err != nil {
		if errors.Is(err, workflow.ErrNotFound) || errors.Is(err, workflow.ErrInvalidName) {
			WriteError(w, http.StatusNotFound, "NOT_FOUND", "workflow not found: "+name)
			return
		}
		WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to list files")
		return
	}
	files = apimap.ApplyWindow(files, win)
	if files == nil {
		files = []string{}
	}
	WriteJSON(w, http.StatusOK, files)
}

// ReadFile handles GET /workflows/{name}/files/* and returns the raw file contents.
func (h *WorkflowHandler) ReadFile(w http.ResponseWriter, r *http.Request) {
	jsonResult, ok := canonicalResult(w, r)
	if !ok {
		return
	}
	isLib, ok := routeLibraryRequest(w, r)
	if !ok {
		return
	}
	if isLib {
		h.libraryReadFile(w, r, jsonResult)
		return
	}
	name := chi.URLParam(r, "name")
	if !safeWorkflowName(name) {
		WriteError(w, http.StatusNotFound, "NOT_FOUND", "workflow not found: "+name)
		return
	}

	filePath := chi.URLParam(r, "*")
	if filePath == "" {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "file path is required")
		return
	}

	scope, ok := parseWorkflowScope(w, r)
	if !ok {
		return
	}
	if scope != nil && !jsonResult {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "workflowScope requires result=json")
		return
	}
	if scope != nil && (filePath == workflow.LibraryRefName || strings.HasPrefix(filePath, workflow.LibraryPathPrefix)) {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid library path: "+filePath)
		return
	}
	var data []byte
	var err error
	if scope != nil {
		data, err = h.wfSvc.ReadFileExact(r.Context(), *scope, name, filePath)
	} else if _, isLib, _ := workflow.ParseLibPath(filePath); isLib {
		data, err = h.fileReader.ReadFile(callerOwner(r.Context()), name, filePath)
	} else {
		data, err = h.wfSvc.ReadFile(r.Context(), name, filePath)
	}
	if err != nil {
		writeReadFileError(w, filePath, err)
		return
	}
	if jsonResult {
		out := apidto.FileContent{Workflow: name, Path: filePath, Content: string(data)}
		if scope != nil {
			out.Scope = workflowScopeLabel(*scope)
		}
		WriteJSON(w, http.StatusOK, out)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

// WriteFile handles PUT /workflows/{name}/files/* and writes content to a file.
func (h *WorkflowHandler) WriteFile(w http.ResponseWriter, r *http.Request) {
	jsonResult, ok := canonicalResult(w, r)
	if !ok {
		return
	}
	isLib, ok := routeLibraryRequest(w, r)
	if !ok {
		return
	}
	if isLib {
		h.libraryWriteFile(w, r, jsonResult)
		return
	}
	name := chi.URLParam(r, "name")
	if !safeWorkflowName(name) {
		WriteError(w, http.StatusNotFound, "NOT_FOUND", "workflow not found: "+name)
		return
	}

	filePath := chi.URLParam(r, "*")
	if filePath == "" {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "file path is required")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxWriteFileBytes)
	data, err := io.ReadAll(r.Body)
	if err != nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "failed to read request body: "+err.Error())
		return
	}

	if err := h.wfSvc.WriteFile(r.Context(), name, filePath, data); err != nil {
		if writeMutationPending(w, err) {
			return
		}
		if errors.Is(err, workflow.ErrInvalidFilePath) {
			WriteError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
			return
		}
		if errors.Is(err, workflow.ErrInvalidName) {
			WriteError(w, http.StatusNotFound, "NOT_FOUND", "workflow not found: "+name)
			return
		}
		if writeSharedReadOnlyOrNotFound(w, name, err) {
			return
		}
		WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to write file")
		return
	}
	if jsonResult {
		WriteJSON(w, http.StatusOK, apidto.FileMutationResult{Status: "written", Name: name, Path: filePath})
		return
	}
	WriteJSON(w, http.StatusOK, apidto.StatusResult{Status: "written"})
}

// DeleteFile handles DELETE /workflows/{name}/files/* and removes a file.
func (h *WorkflowHandler) DeleteFile(w http.ResponseWriter, r *http.Request) {
	jsonResult, ok := canonicalResult(w, r)
	if !ok {
		return
	}
	isLib, ok := routeLibraryRequest(w, r)
	if !ok {
		return
	}
	if isLib {
		h.libraryDeleteFile(w, r, jsonResult)
		return
	}
	name := chi.URLParam(r, "name")
	if !safeWorkflowName(name) {
		WriteError(w, http.StatusNotFound, "NOT_FOUND", "workflow not found: "+name)
		return
	}

	filePath := chi.URLParam(r, "*")
	if filePath == "" {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "file path is required")
		return
	}

	if err := h.wfSvc.DeleteFile(r.Context(), name, filePath); err != nil {
		if writeMutationPending(w, err) {
			return
		}
		if errors.Is(err, workflow.ErrInvalidFilePath) {
			WriteError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
			return
		}
		if errors.Is(err, workflow.ErrSharedReadOnly) {
			WriteError(w, http.StatusConflict, "CONFLICT", err.Error())
			return
		}
		if errors.Is(err, workflow.ErrNotFound) || errors.Is(err, workflow.ErrFileNotFound) || errors.Is(err, workflow.ErrInvalidName) {
			WriteError(w, http.StatusNotFound, "NOT_FOUND", "file not found: "+filePath)
			return
		}
		WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to delete file")
		return
	}
	if jsonResult {
		WriteJSON(w, http.StatusOK, apidto.FileMutationResult{Status: "deleted", Name: name, Path: filePath})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
