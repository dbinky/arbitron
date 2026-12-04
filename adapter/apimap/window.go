package apimap

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"net/url"
)

// ErrInvalidWindow marks a malformed list window (limit/offset). It is
// classified 400 BAD_REQUEST.
var ErrInvalidWindow = errors.New("invalid list window")

// Window is an explicit list window. A nil Limit means "everything from
// Offset"; the zero Window means "no window" (the caller's list unchanged).
type Window struct {
	Limit  *int
	Offset int
}

// Explicit reports whether the window changes the list at all.
func (w Window) Explicit() bool { return w.Limit != nil || w.Offset != 0 }

func errLimit() error  { return fmt.Errorf("%w: limit must be an integer >= 1", ErrInvalidWindow) }
func errOffset() error { return fmt.Errorf("%w: offset must be an integer >= 0", ErrInvalidWindow) }

func clampWindowInt(n int) int {
	if n > math.MaxInt32 {
		return math.MaxInt32
	}
	return n
}

// ParseWindowQuery reads ?limit= and ?offset= from a REST query. An absent or
// empty parameter is "not given".
func ParseWindowQuery(q url.Values) (Window, error) {
	var w Window
	if v := q.Get("limit"); v != "" {
		n, ok := queryWindowInt(v, 1)
		if !ok {
			return Window{}, errLimit()
		}
		n = clampWindowInt(n)
		w.Limit = &n
	}
	if v := q.Get("offset"); v != "" {
		n, ok := queryWindowInt(v, 0)
		if !ok {
			return Window{}, errOffset()
		}
		w.Offset = clampWindowInt(n)
	}
	return w, nil
}

// queryWindowInt validates the complete decimal integer before clamping.
// Overflowing a machine int is not a rejected logical window on just REST.
func queryWindowInt(raw string, minimum int) (int, bool) {
	n, ok := new(big.Int).SetString(raw, 10)
	if !ok || n.Cmp(big.NewInt(int64(minimum))) < 0 {
		return 0, false
	}
	if n.Cmp(big.NewInt(math.MaxInt32)) > 0 {
		return math.MaxInt32, true
	}
	return int(n.Int64()), true
}

// windowArgInt converts an MCP argument (JSON numbers arrive as float64) to an
// int. Only integral float64 values and ints are accepted.
func windowArgInt(v any) (int, bool) {
	switch x := v.(type) {
	case int:
		return clampWindowInt(x), true
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) || x != math.Trunc(x) {
			return 0, false
		}
		if x > math.MaxInt32 {
			return math.MaxInt32, true
		}
		if x < math.MinInt32 {
			return math.MinInt32, true
		}
		return int(x), true
	default:
		return 0, false
	}
}

// ParseWindowArgs reads "limit" and "offset" from MCP tool arguments. An
// absent key or a JSON null is "not given".
func ParseWindowArgs(args map[string]any) (Window, error) {
	var w Window
	if raw, ok := args["limit"]; ok && raw != nil {
		n, ok := windowArgInt(raw)
		if !ok || n < 1 {
			return Window{}, errLimit()
		}
		w.Limit = &n
	}
	if raw, ok := args["offset"]; ok && raw != nil {
		n, ok := windowArgInt(raw)
		if !ok || n < 0 {
			return Window{}, errOffset()
		}
		w.Offset = n
	}
	return w, nil
}

// ApplyWindow slices items. The zero window returns items unchanged (nil
// preserved) so omitted parameters keep today's behaviour exactly; any
// explicit window returns a fresh, never-nil slice.
func ApplyWindow[T any](items []T, w Window) []T {
	if w.Limit == nil && w.Offset == 0 {
		return items
	}
	start := w.Offset
	if start < 0 {
		start = 0
	}
	if start > len(items) {
		start = len(items)
	}
	end := len(items)
	if w.Limit != nil && *w.Limit < end-start {
		end = start + *w.Limit
	}
	out := make([]T, 0, end-start)
	return append(out, items[start:end]...)
}
