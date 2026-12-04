package http

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/google/uuid"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/audit"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/workflow"
)

// WorkflowAdminHandler serves the workflow lifecycle, audit and parallel-group
// routes. Authorization lives in workflow.Service and audit.Service.
type WorkflowAdminHandler struct {
	svc   *workflow.Service
	audit *audit.Service
}

// NewWorkflowAdminHandler builds the handler over the router's workflow service
// (the publisher-aware instance set by WorkflowHandler.SetWorkflowService) and
// the optional audit service.
func NewWorkflowAdminHandler(svc *workflow.Service, auditSvc *audit.Service) *WorkflowAdminHandler {
	return &WorkflowAdminHandler{svc: svc, audit: auditSvc}
}

// workflowName reads {name}; an unsafe name is reported as not found, matching
// the existing REST workflow routes.
func (h *WorkflowAdminHandler) workflowName(w http.ResponseWriter, r *http.Request) (string, bool) {
	name := urlParam(r, "name")
	if !safeWorkflowName(name) {
		WriteError(w, http.StatusNotFound, "NOT_FOUND", "workflow not found: "+name)
		return "", false
	}
	return name, true
}

// lifecycleBody decodes a JSON object body (empty body = {}) restricted to allowed keys.
func lifecycleBody(w http.ResponseWriter, r *http.Request, allowed ...string) (map[string]json.RawMessage, bool) {
	fields, ok := decodeJSONObject(w, r)
	if !ok {
		return nil, false
	}
	if !requireKnownFields(w, fields, allowed...) {
		return nil, false
	}
	return fields, true
}

func newNameFromBody(w http.ResponseWriter, r *http.Request) (string, bool) {
	fields, ok := lifecycleBody(w, r, "newName")
	if !ok {
		return "", false
	}
	newName, _, err := stringField(fields, "newName")
	if err != nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
		return "", false
	}
	if newName == "" {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "newName is required")
		return "", false
	}
	if !safeWorkflowName(newName) {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid new name: "+newName)
		return "", false
	}
	return newName, true
}

// Rename handles POST /workflows/{name}/rename {"newName"}.
func (h *WorkflowAdminHandler) Rename(w http.ResponseWriter, r *http.Request) {
	name, ok := h.workflowName(w, r)
	if !ok {
		return
	}
	newName, ok := newNameFromBody(w, r)
	if !ok {
		return
	}
	if err := h.svc.Rename(r.Context(), name, newName); err != nil {
		writeLifecycleError(w, err, name, newName)
		return
	}
	WriteJSON(w, http.StatusOK, apidto.WorkflowLifecycleResult{Status: "renamed", Name: newName})
}

// Duplicate handles POST /workflows/{name}/duplicate {"newName"}.
func (h *WorkflowAdminHandler) Duplicate(w http.ResponseWriter, r *http.Request) {
	name, ok := h.workflowName(w, r)
	if !ok {
		return
	}
	newName, ok := newNameFromBody(w, r)
	if !ok {
		return
	}
	if err := h.svc.Duplicate(r.Context(), name, newName); err != nil {
		writeLifecycleError(w, err, name, newName)
		return
	}
	WriteJSON(w, http.StatusOK, apidto.WorkflowLifecycleResult{Status: "duplicated", Name: newName})
}

// Unpublish handles POST /workflows/{name}/unpublish.
func (h *WorkflowAdminHandler) Unpublish(w http.ResponseWriter, r *http.Request) {
	h.nameOnlyOp(w, r, "unpublished", h.svc.Unpublish)
}

// Archive handles POST /workflows/{name}/archive.
func (h *WorkflowAdminHandler) Archive(w http.ResponseWriter, r *http.Request) {
	h.nameOnlyOp(w, r, "archived", h.svc.Archive)
}

// Unarchive handles POST /workflows/{name}/unarchive.
func (h *WorkflowAdminHandler) Unarchive(w http.ResponseWriter, r *http.Request) {
	h.nameOnlyOp(w, r, "unarchived", h.svc.Unarchive)
}

func (h *WorkflowAdminHandler) nameOnlyOp(w http.ResponseWriter, r *http.Request, status string, op func(context.Context, string) error) {
	name, ok := h.workflowName(w, r)
	if !ok {
		return
	}
	if _, ok := lifecycleBody(w, r); !ok {
		return
	}
	if err := op(r.Context(), name); err != nil {
		writeLifecycleError(w, err, name, name)
		return
	}
	WriteJSON(w, http.StatusOK, apidto.WorkflowLifecycleResult{Status: status, Name: name})
}

// Transfer handles POST /workflows/{name}/transfer {"newOwner": "<uuid>"}.
func (h *WorkflowAdminHandler) Transfer(w http.ResponseWriter, r *http.Request) {
	name, ok := h.workflowName(w, r)
	if !ok {
		return
	}
	fields, ok := lifecycleBody(w, r, "newOwner")
	if !ok {
		return
	}
	newOwner, _, err := stringField(fields, "newOwner")
	if err != nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
		return
	}
	if newOwner == "" {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "newOwner is required")
		return
	}
	newOwnerID, err := uuid.Parse(newOwner)
	if err != nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", fmt.Sprintf("invalid newOwner: %s is not a valid user id", newOwner))
		return
	}
	if err := h.svc.TransferOwnership(r.Context(), name, newOwnerID); err != nil {
		writeLifecycleError(w, err, name, newOwner)
		return
	}
	WriteJSON(w, http.StatusOK, apidto.WorkflowLifecycleResult{Status: "ownership_transferred", Name: name, NewOwner: newOwner})
}

// Audit handles GET /workflows/{name}/audit[?limit&offset]. The admin gate is
// audit.Service.ListByTarget's.
func (h *WorkflowAdminHandler) Audit(w http.ResponseWriter, r *http.Request) {
	name, ok := h.workflowName(w, r)
	if !ok {
		return
	}
	win, ok := parseWindow(w, r)
	if !ok {
		return
	}
	if h.audit == nil {
		WriteJSON(w, http.StatusServiceUnavailable, ErrorResponse{Error: "audit trail is not available", Code: "UNAVAILABLE"})
		return
	}
	events, err := h.audit.ListByTarget(r.Context(), name)
	if err != nil {
		msg := "failed to query audit trail"
		if errors.Is(err, identity.ErrForbidden) {
			msg = "not authorized: workflow audit trail is admin-only"
		}
		writeClassifiedError(w, err, msg)
		return
	}
	out := apimap.AuditEvents(apimap.WindowAuditEvents(events, win))
	if out == nil {
		out = []apidto.AuditEvent{}
	}
	WriteJSON(w, http.StatusOK, out)
}

// ListGroups handles GET /workflows/{name}/groups[?limit&offset].
func (h *WorkflowAdminHandler) ListGroups(w http.ResponseWriter, r *http.Request) {
	name, ok := h.workflowName(w, r)
	if !ok {
		return
	}
	win, ok := parseWindow(w, r)
	if !ok {
		return
	}
	list, err := h.svc.ListGroups(r.Context(), name)
	if err != nil {
		writeGroupError(w, err, name, "")
		return
	}
	views, err := apimap.GroupViews(list)
	if err != nil {
		writeClassifiedError(w, err, "failed to project parallel groups")
		return
	}
	out := apimap.ApplyWindow(views, win)
	if out == nil {
		out = []apidto.GroupView{}
	}
	WriteJSON(w, http.StatusOK, out)
}

// GetGroup handles GET /workflows/{name}/groups/{nodeId}.
func (h *WorkflowAdminHandler) GetGroup(w http.ResponseWriter, r *http.Request) {
	name, ok := h.workflowName(w, r)
	if !ok {
		return
	}
	nodeID := urlParam(r, "nodeId")
	view, err := h.svc.GetGroup(r.Context(), name, nodeID)
	if err != nil {
		writeGroupError(w, err, name, nodeID)
		return
	}
	h.writeGroupView(w, view)
}

// UpsertGroup handles PUT /workflows/{name}/groups/{nodeId} with one strict
// GroupUpsert object; an omitted nodeId takes the path value.
func (h *WorkflowAdminHandler) UpsertGroup(w http.ResponseWriter, r *http.Request) {
	name, ok := h.workflowName(w, r)
	if !ok {
		return
	}
	nodeID := urlParam(r, "nodeId")
	up, err := decodeGroupUpsertBody(w, r)
	if err != nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid group JSON: "+err.Error())
		return
	}
	if up.NodeID == "" {
		up.NodeID = nodeID
	} else if up.NodeID != nodeID {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", fmt.Sprintf("group nodeId %q does not match the path node id %q", up.NodeID, nodeID))
		return
	}
	view, err := h.svc.UpsertGroup(r.Context(), name, up)
	if err != nil {
		writeGroupError(w, err, name, nodeID)
		return
	}
	h.writeGroupView(w, view)
}

// DeleteGroup handles DELETE /workflows/{name}/groups/{nodeId}.
func (h *WorkflowAdminHandler) DeleteGroup(w http.ResponseWriter, r *http.Request) {
	name, ok := h.workflowName(w, r)
	if !ok {
		return
	}
	nodeID := urlParam(r, "nodeId")
	res, err := h.svc.DeleteGroup(r.Context(), name, nodeID)
	if err != nil {
		writeGroupError(w, err, name, nodeID)
		return
	}
	WriteJSON(w, http.StatusOK, apimap.GroupDeleteResult(res))
}

func (h *WorkflowAdminHandler) writeGroupView(w http.ResponseWriter, view *workflow.GroupView) {
	dto, err := apimap.GroupView(view)
	if err != nil {
		writeClassifiedError(w, err, "failed to project parallel group")
		return
	}
	WriteJSON(w, http.StatusOK, dto)
}

// decodeGroupUpsertBody mirrors adapter/mcp/tools_workflow_group.go:decodeGroupUpsert:
// unknown fields and any data after the object are rejected.
func decodeGroupUpsertBody(w http.ResponseWriter, r *http.Request) (workflow.GroupUpsert, error) {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxAPIBodyBytes))
	dec.DisallowUnknownFields()
	var up workflow.GroupUpsert
	if err := dec.Decode(&up); err != nil {
		return workflow.GroupUpsert{}, err
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return workflow.GroupUpsert{}, errors.New("unexpected data after the group object")
	}
	return up, nil
}

// writeLifecycleError mirrors adapter/mcp/tools_workflow.go:mapLifecycleError:
// structured group validation first (422), then mutation-pending (503), then the
// classifier with a static, request-derived message.
func writeLifecycleError(w http.ResponseWriter, err error, name, target string) {
	if writeGroupValidationError(w, err) {
		return
	}
	if writeMutationPending(w, err) {
		return
	}
	writeClassifiedError(w, err, lifecycleErrorMessage(err, name, target))
}

func lifecycleErrorMessage(err error, name, target string) string {
	switch {
	case errors.Is(err, identity.ErrUnauthenticated):
		return "authentication required"
	case errors.Is(err, workflow.ErrForbidden), errors.Is(err, workflow.ErrUnauthorized):
		return "not authorized for this workflow operation"
	case errors.Is(err, workflow.ErrNotFound):
		return "workflow not found: " + name
	case errors.Is(err, workflow.ErrAlreadyExists):
		return "name already exists: " + target
	case errors.Is(err, workflow.ErrHasRunningInstances):
		return "workflow has running instances: " + name
	case errors.Is(err, workflow.ErrArchived):
		return "workflow is archived: " + name
	case errors.Is(err, workflow.ErrSharedReadOnly):
		return "workflow is shared and read-only: " + name
	case errors.Is(err, workflow.ErrInvalidName):
		return "invalid workflow name: " + target
	default:
		return "workflow operation failed"
	}
}

// writeGroupError mirrors adapter/mcp/tools_workflow_group.go:groupToolError.
func writeGroupError(w http.ResponseWriter, err error, name, nodeID string) {
	if writeGroupValidationError(w, err) {
		return
	}
	if writeMutationPending(w, err) {
		return
	}
	var msg string
	switch {
	case errors.Is(err, workflow.ErrGroupUpsertInvalid):
		msg = "invalid group: " + err.Error()
	case errors.Is(err, workflow.ErrGroupNotFound):
		msg = "parallel group not found: " + nodeID
	default:
		msg = lifecycleErrorMessage(err, name, name)
	}
	writeClassifiedError(w, err, msg)
}
