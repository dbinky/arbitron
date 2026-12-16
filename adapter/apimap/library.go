package apimap

import (
	"errors"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/workflow"
)

// LibraryListing maps the service listing to the wire shape, turning nil
// scopes into empty arrays.
func LibraryListing(l workflow.LibraryListing) apidto.LibraryListing {
	out := apidto.LibraryListing{Private: l.Private, Shared: l.Shared}
	if out.Private == nil {
		out.Private = []string{}
	}
	if out.Shared == nil {
		out.Shared = []string{}
	}
	return out
}

// LibraryErrorMessage is the sanitized caller-facing text for a library
// service error. MCP (libToolError) and REST (writeLibraryError) both print it,
// so the two transports cannot drift.
func LibraryErrorMessage(op, path string, err error) string {
	switch {
	case errors.Is(err, workflow.ErrUnauthorized):
		return "the shared library requires admin"
	case errors.Is(err, workflow.ErrInvalidLibPath), errors.Is(err, workflow.ErrInvalidFilePath):
		return "invalid library path: " + path
	case errors.Is(err, workflow.ErrFileNotFound):
		return "not found: " + path
	case errors.Is(err, workflow.ErrLibraryUnavailable):
		return "the library is not configured"
	case errors.Is(err, identity.ErrUnauthenticated):
		return err.Error()
	}
	return "failed to " + op + " library file"
}
