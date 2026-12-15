package http

import (
	"errors"
	"net/http"
	"os"

	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/workflow"
)

// resultQueryJSON is the only accepted value of the canonical `result` query
// (README: apiparity.CanonicalQuery = "result=json").
const resultQueryJSON = "json"

const workflowScopeQuery = "workflowScope"

// canonicalResult reports whether the request asked for the canonical JSON
// counterpart. Absent → (false, true): legacy wire. "json" → (true, true).
// Any other value (including empty) writes 400 and returns ok=false; callers
// must check it before any side effect.
func canonicalResult(w http.ResponseWriter, r *http.Request) (jsonResult bool, ok bool) {
	q := r.URL.Query()
	if !q.Has("result") {
		return false, true
	}
	v := q.Get("result")
	if v == resultQueryJSON {
		return true, true
	}
	WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "unsupported result value: "+v)
	return false, false
}

// workflowScopeRequested reports whether the exact-scope selector is present.
func workflowScopeRequested(r *http.Request) bool {
	return r.URL.Query().Has(workflowScopeQuery)
}

// parseWorkflowScope maps ?workflowScope= to an exact scope: absent → nil;
// "private" → the caller's own private scope; "shared" → Shared(). Anything
// else writes 400 and returns ok=false. Authorization is the service's job.
func parseWorkflowScope(w http.ResponseWriter, r *http.Request) (*workflow.Scope, bool) {
	if !workflowScopeRequested(r) {
		return nil, true
	}
	switch r.URL.Query().Get(workflowScopeQuery) {
	case workflow.ScopeLabelPrivate:
		id, ok := identity.FromContext(r.Context())
		if !ok {
			writeClassifiedError(w, identity.ErrUnauthenticated, "authentication required")
			return nil, false
		}
		s := workflow.Private(id.UserID)
		return &s, true
	case workflow.ScopeLabelShared:
		s := workflow.Shared()
		return &s, true
	}
	WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid workflowScope: use private or shared")
	return nil, false
}

// workflowScopeLabel is the wire label of an exact workflow scope.
func workflowScopeLabel(s workflow.Scope) string {
	if s.Kind == workflow.ScopeShared {
		return workflow.ScopeLabelShared
	}
	return workflow.ScopeLabelPrivate
}

// writeReadFileError is the ordinary workflow file-read error mapping (legacy
// ReadFile, plus ErrInvalidFilePath which only the exact-scope read yields).
func writeReadFileError(w http.ResponseWriter, filePath string, err error) {
	if errors.Is(err, workflow.ErrInvalidLibPath) {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid library path: "+filePath)
		return
	}
	if errors.Is(err, workflow.ErrInvalidFilePath) {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid file path: "+filePath)
		return
	}
	if errors.Is(err, workflow.ErrNotFound) || errors.Is(err, workflow.ErrFileNotFound) || errors.Is(err, workflow.ErrInvalidName) || errors.Is(err, os.ErrNotExist) {
		WriteError(w, http.StatusNotFound, "NOT_FOUND", "file not found: "+filePath)
		return
	}
	if writeMutationPending(w, err) {
		return
	}
	WriteError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to read file")
}
