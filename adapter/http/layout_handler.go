package http

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/layout"
	"github.com/arbitron/arbitron/domain/workflow"
)

// maxLayoutRetryBodyBytes bounds the tiny {"expectedRevision": "..."} body.
const maxLayoutRetryBodyBytes = 1 << 16

// LayoutQueryService is the consumer-owned port onto the authorised layout
// query/retry seam (implemented by *layout.QueryService). Authorization lives
// behind it; this adapter only parses and maps errors.
type LayoutQueryService interface {
	WorkflowLayout(ctx context.Context, name string) (layout.View, error)
	InstanceLayout(ctx context.Context, id uuid.UUID) (layout.View, error)
	RetryWorkflow(ctx context.Context, name, expectedRevision string) (layout.RetryAck, error)
	RetryInstance(ctx context.Context, id uuid.UUID, expectedRevision string) (layout.RetryAck, error)
}

// LayoutHandler serves arrangement status and retry for workflows and instances.
type LayoutHandler struct {
	layouts LayoutQueryService
}

// NewLayoutHandler builds the handler. A nil service makes every route answer
// 503 so a mis-wired deployment is visible rather than silently layout-less.
func NewLayoutHandler(layouts LayoutQueryService) *LayoutHandler {
	return &LayoutHandler{layouts: layouts}
}

type layoutRetryRequest struct {
	ExpectedRevision string `json:"expectedRevision"`
}

func (h *LayoutHandler) configured(w http.ResponseWriter) bool {
	if h.layouts == nil {
		WriteError(w, http.StatusServiceUnavailable, "UNAVAILABLE", "layout service not configured")
		return false
	}
	return true
}

// GetWorkflowLayout handles GET /workflows/{name}/layout.
func (h *LayoutHandler) GetWorkflowLayout(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	if !safeWorkflowName(name) {
		WriteError(w, http.StatusNotFound, "NOT_FOUND", "workflow not found: "+name)
		return
	}
	if !h.configured(w) {
		return
	}
	view, err := h.layouts.WorkflowLayout(r.Context(), name)
	if err != nil {
		writeLayoutError(w, err, "workflow not found: "+name)
		return
	}
	WriteJSON(w, http.StatusOK, view)
}

// RetryWorkflowLayout handles POST /workflows/{name}/layout/retry.
func (h *LayoutHandler) RetryWorkflowLayout(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	if !safeWorkflowName(name) {
		WriteError(w, http.StatusNotFound, "NOT_FOUND", "workflow not found: "+name)
		return
	}
	if !h.configured(w) {
		return
	}
	expected, ok := decodeLayoutRetry(w, r)
	if !ok {
		return
	}
	ack, err := h.layouts.RetryWorkflow(r.Context(), name, expected)
	if err != nil {
		writeLayoutError(w, err, "workflow not found: "+name)
		return
	}
	WriteJSON(w, http.StatusAccepted, apimap.LayoutRetryAck(ack))
}

// GetInstanceLayout handles GET /instances/{id}/layout.
func (h *LayoutHandler) GetInstanceLayout(w http.ResponseWriter, r *http.Request) {
	id, err := parseInstanceID(r)
	if err != nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid instance ID: "+chi.URLParam(r, "id"))
		return
	}
	if !h.configured(w) {
		return
	}
	view, err := h.layouts.InstanceLayout(r.Context(), id)
	if err != nil {
		writeLayoutError(w, err, "instance not found: "+id.String())
		return
	}
	WriteJSON(w, http.StatusOK, view)
}

// RetryInstanceLayout handles POST /instances/{id}/layout/retry.
func (h *LayoutHandler) RetryInstanceLayout(w http.ResponseWriter, r *http.Request) {
	id, err := parseInstanceID(r)
	if err != nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid instance ID: "+chi.URLParam(r, "id"))
		return
	}
	if !h.configured(w) {
		return
	}
	expected, ok := decodeLayoutRetry(w, r)
	if !ok {
		return
	}
	ack, err := h.layouts.RetryInstance(r.Context(), id, expected)
	if err != nil {
		writeLayoutError(w, err, "instance not found: "+id.String())
		return
	}
	WriteJSON(w, http.StatusAccepted, apimap.LayoutRetryAck(ack))
}

// decodeLayoutRetry parses the retry body, writing a 400 and returning false
// when it is malformed or carries no expectedRevision.
func decodeLayoutRetry(w http.ResponseWriter, r *http.Request) (string, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, maxLayoutRetryBodyBytes)
	var req layoutRetryRequest
	decoder := json.NewDecoder(r.Body)
	if err := decoder.Decode(&req); err != nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid request body: "+err.Error())
		return "", false
	}
	if req.ExpectedRevision == "" {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "expectedRevision is required")
		return "", false
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid request body: expected one JSON object")
		return "", false
	}
	return req.ExpectedRevision, true
}

// writeMutationPending exposes only the fixed recovery reason, never storage details.
func writeMutationPending(w http.ResponseWriter, err error) bool {
	c := apimap.ClassifyKnown(err, workflow.ErrMutationPending)
	if c.Code != "UNAVAILABLE" {
		return false
	}
	WriteJSON(w, c.Status, ErrorResponse{Error: "workflow destination is awaiting durable mutation recovery; retry shortly", Code: c.Code})
	return true
}

// layoutErrorSentinels are the sentinels the layout routes map, in the
// precedence order they have always been checked.
var layoutErrorSentinels = []error{
	workflow.ErrNotFound,
	instance.ErrNotFound,
	identity.ErrUnauthenticated,
	identity.ErrForbidden,
	workflow.ErrUnauthorized,
	workflow.ErrSharedReadOnly,
	layout.ErrRevisionConflict,
	layout.ErrRetryConflict,
	layout.ErrLegacyRevision,
	workflow.ErrMutationPending,
	layout.ErrStoreUnavailable,
}

// writeLayoutError maps sentinels via the shared classifier, concealing
// not-found details and the storage cause of a pending mutation.
func writeLayoutError(w http.ResponseWriter, err error, notFoundMessage string) {
	c := apimap.ClassifyKnown(err, layoutErrorSentinels...)
	switch c.Code {
	case "NOT_FOUND":
		WriteError(w, c.Status, c.Code, notFoundMessage)
	case "UNAUTHENTICATED":
		WriteError(w, c.Status, c.Code, "authentication required")
	case "UNAVAILABLE":
		// Both 503 sentinels share the code; the pending-mutation one keeps
		// its fixed recovery reason.
		if !writeMutationPending(w, err) {
			WriteError(w, c.Status, c.Code, err.Error())
		}
	default:
		WriteError(w, c.Status, c.Code, err.Error())
	}
}
