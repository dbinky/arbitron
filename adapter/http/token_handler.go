package http

import (
	"encoding/json"
	"net/http"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// maxTokenBodyBytes caps the create-token request body.
const maxTokenBodyBytes = 1 << 20

// TokenHandler exposes personal API token management over REST. Every operation
// is scoped by the domain service to the request's identity (injected by the
// auth middleware), so a caller can only manage their own tokens.
type TokenHandler struct {
	svc *identity.TokenService
}

// NewTokenHandler creates a TokenHandler over the given service.
func NewTokenHandler(svc *identity.TokenService) *TokenHandler {
	return &TokenHandler{svc: svc}
}

// createTokenRequest is the create body.
type createTokenRequest struct {
	Label string `json:"label"`
}

// Create handles POST /tokens.
func (h *TokenHandler) Create(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxTokenBodyBytes)
	var req createTokenRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid request body: "+err.Error())
		return
	}

	plaintext, tok, err := h.svc.Mint(r.Context(), req.Label)
	if err != nil {
		writeTokenError(w, err)
		return
	}

	// The ONLY response carrying the plaintext, returned once at creation.
	WriteJSON(w, http.StatusCreated, apimap.TokenCreated(*tok, plaintext))
}

// List handles GET /tokens.
func (h *TokenHandler) List(w http.ResponseWriter, r *http.Request) {
	win, ok := parseWindow(w, r)
	if !ok {
		return
	}
	toks, err := h.svc.List(r.Context())
	if err != nil {
		writeTokenError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, apimap.Tokens(apimap.WindowTokens(toks, win)))
}

// Revoke handles DELETE /tokens/{id}.
func (h *TokenHandler) Revoke(w http.ResponseWriter, r *http.Request) {
	jsonResult, ok := canonicalResult(w, r)
	if !ok {
		return
	}
	idStr := chi.URLParam(r, "id")
	id, err := uuid.Parse(idStr)
	if err != nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid token id")
		return
	}
	if err := h.svc.Revoke(r.Context(), id); err != nil {
		writeTokenError(w, err)
		return
	}
	if jsonResult {
		WriteJSON(w, http.StatusOK, apidto.IDStatusResult{Status: "revoked", ID: id.String()})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// writeTokenError maps domain sentinels to HTTP status codes. ErrNotFound and
// "not yours" are both 404 so a caller cannot probe for another user's token id.
func writeTokenError(w http.ResponseWriter, err error) {
	c := apimap.ClassifyKnown(err, identity.ErrInvalidLabel, identity.ErrUnauthenticated, identity.ErrNotFound)
	switch c.Code {
	case "INVALID_LABEL":
		WriteError(w, c.Status, c.Code, "label is required")
	case "UNAUTHENTICATED":
		WriteError(w, c.Status, c.Code, "authentication required")
	case "NOT_FOUND":
		WriteError(w, c.Status, c.Code, "token not found")
	default:
		// Documented local override: this handler has always answered unknown
		// errors with code "INTERNAL", not the classifier's "INTERNAL_ERROR".
		WriteError(w, c.Status, "INTERNAL", err.Error())
	}
}
