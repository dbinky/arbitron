package http

import (
	"encoding/json"
	"net/http"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// maxUserBodyBytes caps the set-role request body.
const maxUserBodyBytes = 1 << 16

// UserHandler exposes admin-only user/role management over REST. The admin gate
// and demotion floors live in the domain UserService, so these handlers do not
// re-check admin — they map the service's sentinels to status codes.
type UserHandler struct {
	svc *instance.UserService
}

// NewUserHandler creates a UserHandler over the given service.
func NewUserHandler(svc *instance.UserService) *UserHandler {
	return &UserHandler{svc: svc}
}

// List handles GET /users (admin-only via the service).
func (h *UserHandler) List(w http.ResponseWriter, r *http.Request) {
	win, ok := parseWindow(w, r)
	if !ok {
		return
	}
	users, err := h.svc.List(r.Context())
	if err != nil {
		writeUserError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, apimap.Users(apimap.ApplyWindow(users, win)))
}

type setRoleRequest struct {
	Role string `json:"role"`
}

// SetRole handles PUT /users/{id}/role (admin-only via the service).
func (h *UserHandler) SetRole(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid user id")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxUserBodyBytes)
	var req setRoleRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid request body")
		return
	}
	if err := h.svc.SetRole(r.Context(), id, req.Role); err != nil {
		writeUserError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, apidto.StatusResult{Status: "ok"})
}

// writeUserError maps role-management sentinels to status codes. The demotion
// floors are 409 Conflict (the request is valid but conflicts with the
// invariant "the system must keep at least one, non-bootstrap, admin").
func writeUserError(w http.ResponseWriter, err error) {
	c := apimap.ClassifyKnown(err,
		instance.ErrUnauthenticated,
		instance.ErrForbidden,
		instance.ErrInvalidRole,
		instance.ErrNotFound,
		instance.ErrBootstrapAdminProtected,
		instance.ErrLastAdmin,
	)
	if msg, ok := userErrorMessages[c.Code]; ok {
		WriteError(w, c.Status, c.Code, msg)
		return
	}
	// Documented local override: this handler has always answered unknown
	// errors with code "INTERNAL", not the classifier's "INTERNAL_ERROR".
	WriteError(w, c.Status, "INTERNAL", err.Error())
}

// userErrorMessages are this handler's fixed client messages per code.
var userErrorMessages = map[string]string{
	"UNAUTHENTICATED": "authentication required",
	"FORBIDDEN":       "admin only",
	"INVALID_ROLE":    "role must be 'user' or 'admin'",
	"NOT_FOUND":       "user not found",
	"BOOTSTRAP_ADMIN": "cannot demote a bootstrap admin",
	"LAST_ADMIN":      "cannot demote the last admin",
}
