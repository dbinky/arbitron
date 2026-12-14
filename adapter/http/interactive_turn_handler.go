package http

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// maxInteractiveMessageBytes bounds POST /interact/messages bodies.
const maxInteractiveMessageBytes = 1 << 20

// InteractiveTurnHandler serves accept-then-run interactive sends, their
// correlated results and the service history read. Authorization lives in
// engine.InteractiveTurnService.
type InteractiveTurnHandler struct {
	turns engine.InteractiveTurnService
}

// NewInteractiveTurnHandler creates the handler.
func NewInteractiveTurnHandler(turns engine.InteractiveTurnService) *InteractiveTurnHandler {
	return &InteractiveTurnHandler{turns: turns}
}

// Send handles POST /instances/{id}/interact/messages: 202 with a receipt once
// the turn is accepted and recorded; the turn runs detached from the request.
func (h *InteractiveTurnHandler) Send(w http.ResponseWriter, r *http.Request) {
	id, err := parseInstanceID(r)
	if err != nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid instance ID")
		return
	}
	if r.Body == nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid request body")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxInteractiveMessageBytes)
	var body struct {
		Content string `json:"content"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid request body")
		return
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid request body")
		return
	}
	turn, err := h.turns.AcceptMessage(r.Context(), id, body.Content)
	if err != nil {
		writeTurnError(w, id, err)
		return
	}
	w.Header().Set("Location", "/api/v1/instances/"+id.String()+"/interact/turns/"+turn.ID.String())
	WriteJSON(w, http.StatusAccepted, apimap.InteractiveTurnReceipt(turn))
}

// Turn handles GET /instances/{id}/interact/turns/{turnId}.
func (h *InteractiveTurnHandler) Turn(w http.ResponseWriter, r *http.Request) {
	id, err := parseInstanceID(r)
	if err != nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid instance ID")
		return
	}
	turnID, err := uuid.Parse(chi.URLParam(r, "turnId"))
	if err != nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid turn ID")
		return
	}
	turn, err := h.turns.TurnResult(r.Context(), id, turnID)
	if err != nil {
		writeTurnError(w, id, err)
		return
	}
	WriteJSON(w, http.StatusOK, apimap.InteractiveTurnResult(turn))
}

// History handles GET /instances/{id}/interact/history.
func (h *InteractiveTurnHandler) History(w http.ResponseWriter, r *http.Request) {
	id, err := parseInstanceID(r)
	if err != nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid instance ID")
		return
	}
	hist, err := h.turns.History(r.Context(), id)
	if err != nil {
		writeTurnError(w, id, err)
		return
	}
	WriteJSON(w, http.StatusOK, apimap.InteractiveHistory(hist))
}

// writeTurnError maps a service error through apimap.Classify with a
// client-safe message per code. 503 UNAVAILABLE keeps its explanatory message
// (WriteError would replace every 5xx message).
func writeTurnError(w http.ResponseWriter, instanceID uuid.UUID, err error) {
	c := apimap.Classify(err)
	var msg string
	switch c.Code {
	case "NOT_FOUND":
		msg = "instance not found"
		if errors.Is(err, instance.ErrTurnNotFound) {
			msg = "turn not found"
		}
	case "FORBIDDEN":
		msg = "not allowed to send to this session"
	case "NOT_INTERACTIVE_WAIT":
		msg = "no active interactive session"
	case "CONFLICT":
		msg = "a turn is already in progress; wait for the current response"
	case "BAD_REQUEST":
		msg = "content must not be empty"
	case "UNAVAILABLE":
		WriteJSON(w, c.Status, ErrorResponse{Error: "interactive turns are not available until the server has started", Code: c.Code})
		return
	default:
		slog.Error("interactive turn request failed", "instanceID", instanceID, "code", c.Code, "status", c.Status)
		msg = "interactive turn request failed"
	}
	WriteError(w, c.Status, c.Code, msg)
}
