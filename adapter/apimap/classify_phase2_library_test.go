package apimap_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"

	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/workflow"
)

func TestClassify_LibraryRows(t *testing.T) {
	_, reserved := workflow.RouteLibrary("_lib", "")
	_, scopeOnly := workflow.RouteLibrary("wf", "private")
	userCtx := identity.WithIdentity(context.Background(), identity.Identity{UserID: uuid.New(), Role: identity.RoleUser})
	_, _, badScope := workflow.ParseLibraryScope(userCtx, "public")

	bad := apimap.Classification{Status: 400, Code: "BAD_REQUEST"}
	cases := []struct {
		name string
		err  error
		want apimap.Classification
	}{
		{"reserved name", reserved, apimap.Classification{Status: 404, Code: "NOT_FOUND"}},
		{"scope on ordinary workflow", scopeOnly, bad},
		{"unknown scope", badScope, bad},
		{"invalid library path", fmt.Errorf("%w: traversal", workflow.ErrInvalidLibPath), bad},
		{"invalid file path", fmt.Errorf("%w: x", workflow.ErrInvalidFilePath), bad},
		{"file not found", fmt.Errorf("%w: library read refused", workflow.ErrFileNotFound), apimap.Classification{Status: 404, Code: "NOT_FOUND"}},
		{"library unavailable", workflow.ErrLibraryUnavailable, apimap.Classification{Status: 503, Code: "UNAVAILABLE"}},
		// Earlier phase-2 rows still hold after the whole function is replaced.
		{"shared edit refused (task 6)", fmt.Errorf("%w: only an administrator may change the shared library", workflow.ErrUnauthorized), apimap.Classification{Status: 403, Code: "FORBIDDEN"}},
		{"window (task 2)", apimap.ErrInvalidWindow, bad},
		{"unauthenticated (task 3)", identity.ErrUnauthenticated, apimap.Classification{Status: 401, Code: "UNAUTHENTICATED"}},
		{"workflow not found (task 6)", workflow.ErrNotFound, apimap.Classification{Status: 404, Code: "NOT_FOUND"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, apimap.Classify(tc.err))
		})
	}
}
