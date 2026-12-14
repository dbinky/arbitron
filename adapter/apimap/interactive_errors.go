package apimap

import (
	"errors"
	"net/http"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
)

// interactiveClasses are the accept-then-run sentinels (arb CLI phase 2,
// DEP-INTERACTIVE). Classify consults them first.
var interactiveClasses = []struct {
	err error
	c   Classification
}{
	{engine.ErrTurnServiceNotStarted, Classification{Status: http.StatusServiceUnavailable, Code: "UNAVAILABLE"}},
	{engine.ErrEmptyMessage, Classification{Status: http.StatusBadRequest, Code: "BAD_REQUEST"}},
	{instance.ErrTurnNotFound, Classification{Status: http.StatusNotFound, Code: "NOT_FOUND"}},
	{instance.ErrInteractiveTurnInProgress, Classification{Status: http.StatusConflict, Code: "CONFLICT"}},
	{instance.ErrNotInteractiveWait, Classification{Status: http.StatusConflict, Code: "NOT_INTERACTIVE_WAIT"}},
}

func classifyInteractive(err error) (Classification, bool) {
	for _, ic := range interactiveClasses {
		if errors.Is(err, ic.err) {
			return ic.c, true
		}
	}
	return Classification{}, false
}

// interactiveCodeStatus maps every stored turn-failure code (and UNAVAILABLE)
// to its HTTP status. StatusForCode consults it first.
var interactiveCodeStatus = map[string]int{
	"NOT_FOUND":            http.StatusNotFound,
	"FORBIDDEN":            http.StatusForbidden,
	"NOT_INTERACTIVE_WAIT": http.StatusConflict,
	"CONFLICT":             http.StatusConflict,
	"UPSTREAM_ERROR":       http.StatusBadGateway,
	"TURN_INTERRUPTED":     http.StatusServiceUnavailable,
	"INTERNAL_ERROR":       http.StatusInternalServerError,
	"UNAVAILABLE":          http.StatusServiceUnavailable,
}
