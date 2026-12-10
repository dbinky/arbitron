package http

import (
	"errors"
	"io"
	"net/http"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/workflow"
)

// restLibraryWorkflowScopeRefusal refuses the exact-workflow-scope selector on
// the library, which has its own `scope` argument.
const restLibraryWorkflowScopeRefusal = "workflowScope is not valid with name @lib"

// routeLibraryRequest applies the shared @lib routing rule to a workflow file
// route. The decision reads the unescaped name so "%40lib" routes too. ok is
// false when a refusal was written.
func routeLibraryRequest(w http.ResponseWriter, r *http.Request) (isLib bool, ok bool) {
	name := urlParam(r, "name")
	isLib, err := workflow.RouteLibrary(name, r.URL.Query().Get("scope"))
	if err != nil {
		if errors.Is(err, workflow.ErrReservedLibraryName) {
			WriteError(w, http.StatusNotFound, "NOT_FOUND", "workflow not found: "+name)
			return false, false
		}
		writeClassifiedError(w, err, err.Error())
		return false, false
	}
	return isLib, true
}

// rejectLibraryWorkflowScope writes 400 when workflowScope accompanies @lib.
func rejectLibraryWorkflowScope(w http.ResponseWriter, r *http.Request) bool {
	if workflowScopeRequested(r) {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", restLibraryWorkflowScopeRefusal)
		return true
	}
	return false
}

// libraryScopeFromQuery parses ?scope= with the shared rule; ok is false when
// a refusal was written.
func libraryScopeFromQuery(w http.ResponseWriter, r *http.Request) (scope workflow.Scope, isDefault bool, ok bool) {
	scope, isDefault, err := workflow.ParseLibraryScope(r.Context(), r.URL.Query().Get("scope"))
	if err != nil {
		writeClassifiedError(w, err, err.Error())
		return workflow.Scope{}, false, false
	}
	return scope, isDefault, true
}

// writeLibraryError writes a library service error with the same text MCP
// prints and the classified status. The fence's refusal runs first so its
// 503 MAINTENANCE_HOLD answer is not swallowed by the classifier's 5xx path.
func writeLibraryError(w http.ResponseWriter, op, p string, err error) {
	if writeFenced(w, err) {
		return
	}
	writeClassifiedError(w, err, apimap.LibraryErrorMessage(op, p, err))
}

// libraryFilePath returns the unescaped library-relative path from the route
// wildcard; ok is false when the path is empty.
func libraryFilePath(w http.ResponseWriter, r *http.Request) (string, bool) {
	p := urlParam(r, "*")
	if p == "" {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "file path is required")
		return "", false
	}
	return p, true
}

// libraryListFiles handles GET /workflows/@lib/files.
func (h *WorkflowHandler) libraryListFiles(w http.ResponseWriter, r *http.Request) {
	if rejectLibraryWorkflowScope(w, r) {
		return
	}
	win, ok := parseWindow(w, r)
	if !ok {
		return
	}
	if _, _, ok := libraryScopeFromQuery(w, r); !ok {
		return
	}
	listing, err := h.wfSvc.LibraryList(r.Context())
	if err != nil {
		writeLibraryError(w, "list", "", err)
		return
	}
	listing.Private = apimap.ApplyWindow(listing.Private, win)
	listing.Shared = apimap.ApplyWindow(listing.Shared, win)
	WriteJSON(w, http.StatusOK, apimap.LibraryListing(listing))
}

// libraryReadFile handles GET /workflows/@lib/files/* (raw, or FileContent
// with ?result=json).
func (h *WorkflowHandler) libraryReadFile(w http.ResponseWriter, r *http.Request, jsonResult bool) {
	if rejectLibraryWorkflowScope(w, r) {
		return
	}
	p, ok := libraryFilePath(w, r)
	if !ok {
		return
	}
	scope, isDefault, ok := libraryScopeFromQuery(w, r)
	if !ok {
		return
	}
	var exact *workflow.Scope
	if !isDefault {
		exact = &scope
	}
	data, err := h.wfSvc.LibraryRead(r.Context(), exact, p)
	if err != nil {
		writeLibraryError(w, "read", p, err)
		return
	}
	if jsonResult {
		out := apidto.FileContent{Workflow: workflow.LibraryRefName, Path: p, Content: string(data)}
		if !isDefault {
			out.Scope = workflow.LibraryScopeLabel(scope)
		}
		WriteJSON(w, http.StatusOK, out)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

// libraryWriteFile handles PUT /workflows/@lib/files/*.
func (h *WorkflowHandler) libraryWriteFile(w http.ResponseWriter, r *http.Request, jsonResult bool) {
	p, ok := libraryFilePath(w, r)
	if !ok {
		return
	}
	scope, _, ok := libraryScopeFromQuery(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxWriteFileBytes)
	data, err := io.ReadAll(r.Body)
	if err != nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "failed to read request body: "+err.Error())
		return
	}
	if err := h.wfSvc.LibraryWrite(r.Context(), scope, p, data); err != nil {
		writeLibraryError(w, "write", p, err)
		return
	}
	if jsonResult {
		WriteJSON(w, http.StatusOK, apidto.FileMutationResult{Status: "written", Name: workflow.LibraryRefName, Path: p, Scope: workflow.LibraryScopeLabel(scope)})
		return
	}
	WriteJSON(w, http.StatusOK, map[string]string{"status": "written"})
}

// libraryDeleteFile handles DELETE /workflows/@lib/files/*.
func (h *WorkflowHandler) libraryDeleteFile(w http.ResponseWriter, r *http.Request, jsonResult bool) {
	p, ok := libraryFilePath(w, r)
	if !ok {
		return
	}
	scope, _, ok := libraryScopeFromQuery(w, r)
	if !ok {
		return
	}
	if err := h.wfSvc.LibraryDelete(r.Context(), scope, p); err != nil {
		writeLibraryError(w, "delete", p, err)
		return
	}
	if jsonResult {
		WriteJSON(w, http.StatusOK, apidto.FileMutationResult{Status: "deleted", Name: workflow.LibraryRefName, Path: p, Scope: workflow.LibraryScopeLabel(scope)})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
