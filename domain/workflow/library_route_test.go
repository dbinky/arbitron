package workflow_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/workflow"
)

func TestRouteLibrary_ExactNameRoutesToLibrary(t *testing.T) {
	// The scope value is validated later by ParseLibraryScope, never here.
	for _, scope := range []string{"", "private", "shared", "bogus"} {
		isLib, err := workflow.RouteLibrary("@lib", scope)
		require.NoError(t, err, scope)
		assert.True(t, isLib, scope)
	}
}

func TestRouteLibrary_OrdinaryNameWithoutScopeIsOrdinary(t *testing.T) {
	isLib, err := workflow.RouteLibrary("my-wf", "")
	require.NoError(t, err)
	assert.False(t, isLib)
}

func TestRouteLibrary_ReservedSpellingsRefused(t *testing.T) {
	for _, name := range []string{"@LIB", "@Lib", "_lib", "_LIB"} {
		isLib, err := workflow.RouteLibrary(name, "")
		assert.False(t, isLib, name)
		require.ErrorIs(t, err, workflow.ErrReservedLibraryName, name)
		assert.Equal(t, fmt.Sprintf("%q is reserved; use @lib", name), err.Error(), "MCP text is unchanged")
	}
	// A scope argument never masks the reserved refusal.
	_, err := workflow.RouteLibrary("_lib", "shared")
	require.ErrorIs(t, err, workflow.ErrReservedLibraryName)
}

func TestRouteLibrary_ScopeOnOrdinaryNameRefused(t *testing.T) {
	for _, scope := range []string{"private", "shared", "bogus"} {
		isLib, err := workflow.RouteLibrary("my-wf", scope)
		assert.False(t, isLib, scope)
		require.ErrorIs(t, err, workflow.ErrScopeOnlyForLibrary, scope)
		assert.Equal(t, "scope is only valid with name @lib", err.Error())
	}
}

func TestParseLibraryScope_NoIdentityIsUnauthenticated(t *testing.T) {
	_, _, err := workflow.ParseLibraryScope(context.Background(), "shared")
	assert.Equal(t, identity.ErrUnauthenticated, err, "returned unchanged, not wrapped")
}

func TestParseLibraryScope_Values(t *testing.T) {
	user := uuid.New()
	ctx := ctxWith(user, false)

	s, isDefault, err := workflow.ParseLibraryScope(ctx, "")
	require.NoError(t, err)
	assert.Equal(t, workflow.Private(user), s)
	assert.True(t, isDefault, "an empty scope is the default (private, effective reads)")

	s, isDefault, err = workflow.ParseLibraryScope(ctx, "private")
	require.NoError(t, err)
	assert.Equal(t, workflow.Private(user), s)
	assert.False(t, isDefault)

	s, isDefault, err = workflow.ParseLibraryScope(ctx, "shared")
	require.NoError(t, err)
	assert.Equal(t, workflow.Shared(), s)
	assert.False(t, isDefault)
}

func TestParseLibraryScope_UnknownValueRefused(t *testing.T) {
	ctx := ctxWith(uuid.New(), true)
	for _, raw := range []string{"public", "Shared", "PRIVATE"} {
		_, _, err := workflow.ParseLibraryScope(ctx, raw)
		require.ErrorIs(t, err, workflow.ErrInvalidLibraryScope, raw)
		assert.Equal(t, fmt.Sprintf("invalid scope %q: use \"private\" or \"shared\"", raw), err.Error())
	}
}

func TestLibraryScopeLabel(t *testing.T) {
	assert.Equal(t, "private", workflow.LibraryScopeLabel(workflow.Private(uuid.New())))
	assert.Equal(t, "shared", workflow.LibraryScopeLabel(workflow.Shared()))
	assert.Equal(t, workflow.LibraryScopePrivate, workflow.ScopeLabelPrivate)
	assert.Equal(t, workflow.LibraryScopeShared, workflow.ScopeLabelShared)
}
