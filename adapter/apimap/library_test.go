package apimap_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/workflow"
)

func TestLibraryListing_NilScopesBecomeEmptyArrays(t *testing.T) {
	b, err := json.Marshal(apimap.LibraryListing(workflow.LibraryListing{}))
	require.NoError(t, err)
	assert.JSONEq(t, `{"private":[],"shared":[]}`, string(b))
}

func TestLibraryListing_PreservesBothScopesInOrder(t *testing.T) {
	got := apimap.LibraryListing(workflow.LibraryListing{
		Private: []string{"b.md", "a.md"},
		Shared:  []string{"z.md"},
	})
	assert.Equal(t, apidto.LibraryListing{Private: []string{"b.md", "a.md"}, Shared: []string{"z.md"}}, got)
}

func TestLibraryErrorMessage_MirrorsLegacyMCPTexts(t *testing.T) {
	unauth := fmt.Errorf("%w: no identity in context", identity.ErrUnauthenticated)
	cases := []struct {
		name, op, path string
		err            error
		want           string
	}{
		{"non-admin shared edit", "write", "x.md", fmt.Errorf("%w: only an administrator may change the shared library", workflow.ErrUnauthorized), "the shared library requires admin"},
		{"invalid library path", "read", "a//b", fmt.Errorf("%w: empty component", workflow.ErrInvalidLibPath), "invalid library path: a//b"},
		{"invalid file path", "write", "../x", workflow.ErrInvalidFilePath, "invalid library path: ../x"},
		{"not found", "read", "nope.md", fmt.Errorf("%w: library read refused", workflow.ErrFileNotFound), "not found: nope.md"},
		{"no store", "list", "", workflow.ErrLibraryUnavailable, "the library is not configured"},
		{"unauthenticated", "list", "", unauth, unauth.Error()},
		{"anything else", "delete", "x.md", errors.New("disk on fire"), "failed to delete library file"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, apimap.LibraryErrorMessage(tc.op, tc.path, tc.err))
		})
	}
}
