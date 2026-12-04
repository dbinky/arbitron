package apimap

import (
	"errors"
	"net/http"
)

// classifyPhase2 holds sentinel rows for phase-2 routes. Classify consults it
// first; every row agrees with existing REST behaviour. Later phase-2 tasks
// add rows to this switch.
func classifyPhase2(err error) (Classification, bool) {
	switch {
	case errors.Is(err, ErrInvalidWindow):
		return Classification{Status: http.StatusBadRequest, Code: "BAD_REQUEST"}, true
	}
	return Classification{}, false
}
