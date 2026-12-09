package workflow

import (
	"context"
	"errors"
	"fmt"

	"github.com/arbitron/arbitron/domain/identity"
)

// Library scope wire values, shared by every transport (REST query `scope`,
// MCP argument `scope`).
const (
	LibraryScopePrivate = ScopeLabelPrivate
	LibraryScopeShared  = ScopeLabelShared
)

var (
	// ErrReservedLibraryName refuses any reserved spelling of the library name
	// other than the exact "@lib" (for example "@LIB" or "_lib").
	ErrReservedLibraryName = errors.New("reserved library name")
	// ErrScopeOnlyForLibrary refuses a scope argument on an ordinary workflow.
	ErrScopeOnlyForLibrary = errors.New("scope is only valid with name " + LibraryRefName)
	// ErrInvalidLibraryScope refuses a scope value other than private/shared.
	ErrInvalidLibraryScope = errors.New("invalid library scope")
)

// libraryRouteError carries the exact caller-facing text while unwrapping to
// its sentinel, so adapters classify by sentinel and print the message as is.
type libraryRouteError struct {
	msg      string
	sentinel error
}

func (e *libraryRouteError) Error() string { return e.msg }
func (e *libraryRouteError) Unwrap() error { return e.sentinel }

// RouteLibrary decides how a workflow file call's name is handled. Only the
// exact, case-sensitive "@lib" routes to the library (isLib=true; the scope
// value is validated later by ParseLibraryScope). Every other reserved
// spelling is refused rather than treated as a workflow name, and a scope on an
// ordinary workflow is refused.
func RouteLibrary(name, scope string) (isLib bool, err error) {
	if name == LibraryRefName {
		return true, nil
	}
	if IsReservedWorkflowName(name) {
		return false, &libraryRouteError{
			msg:      fmt.Sprintf("%q is reserved; use %s", name, LibraryRefName),
			sentinel: ErrReservedLibraryName,
		}
	}
	if scope != "" {
		return false, ErrScopeOnlyForLibrary
	}
	return false, nil
}

// ParseLibraryScope maps a scope value to a Scope. An empty value is the
// caller's private library and reports isDefault so reads can use the
// effective (private-then-shared) read. With no identity it returns
// identity.ErrUnauthenticated unchanged.
func ParseLibraryScope(ctx context.Context, raw string) (scope Scope, isDefault bool, err error) {
	id, ok := identity.FromContext(ctx)
	if !ok {
		return Scope{}, false, identity.ErrUnauthenticated
	}
	switch raw {
	case "":
		return Private(id.UserID), true, nil
	case LibraryScopePrivate:
		return Private(id.UserID), false, nil
	case LibraryScopeShared:
		return Shared(), false, nil
	}
	return Scope{}, false, &libraryRouteError{
		msg:      fmt.Sprintf("invalid scope %q: use %q or %q", raw, LibraryScopePrivate, LibraryScopeShared),
		sentinel: ErrInvalidLibraryScope,
	}
}

// LibraryScopeLabel is the wire label of a library scope.
func LibraryScopeLabel(s Scope) string {
	if s.Kind == ScopeShared {
		return LibraryScopeShared
	}
	return LibraryScopePrivate
}
