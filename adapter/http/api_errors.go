package http

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"

	"github.com/go-chi/chi/v5"

	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/runner"
)

// writeClassifiedError writes the REST error envelope with the status and code
// apimap.Classify assigns to err. message is the caller's client-safe text:
// never pass err.Error() for provider or store chains, which can embed URLs
// and credentials. WriteError still replaces any 5xx message with
// "internal server error".
func writeClassifiedError(w http.ResponseWriter, err error, message string) {
	if errors.Is(err, runner.ErrRunnerInventoryNotReady) {
		writeInventoryNotReady(w)
		return
	}
	c := apimap.Classify(err)
	WriteError(w, c.Status, c.Code, message)
}

// writeInventoryNotReady renders the static retryable pre-readiness refusal.
// Unlike other 5xx failures its message is a fixed, client-safe contract, so it
// bypasses WriteError's generic sanitization.
func writeInventoryNotReady(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusServiceUnavailable)
	_ = json.NewEncoder(w).Encode(ErrorResponse{Error: "runner inventory not ready", Code: "UNAVAILABLE"})
}

// urlParam returns the chi URL parameter, percent-decoded once. chi matches on
// r.URL.RawPath when a client escaped a character Go would not escape (for
// example %2D or %40), so the raw parameter can still carry escapes. An
// undecodable value is returned unchanged.
func urlParam(r *http.Request, key string) string {
	raw := chi.URLParam(r, key)
	if v, err := url.PathUnescape(raw); err == nil {
		return v
	}
	return raw
}

// parseWindow reads ?limit=&offset=. On a malformed window it writes
// 400 BAD_REQUEST with the window error text and returns false.
func parseWindow(w http.ResponseWriter, r *http.Request) (apimap.Window, bool) {
	win, err := apimap.ParseWindowQuery(r.URL.Query())
	if err != nil {
		writeClassifiedError(w, err, err.Error())
		return apimap.Window{}, false
	}
	return win, true
}

// windowRequested reports whether the request names limit or offset at all
// (even with an empty value), for routes that must refuse a window.
func windowRequested(r *http.Request) bool {
	q := r.URL.Query()
	return q.Has("limit") || q.Has("offset")
}
