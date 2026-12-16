package workflow

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/arbitron/arbitron/domain/identity"
)

// ScopedFileReader reads a workflow file from exactly one scope root, with no
// private-then-shared fallback.
type ScopedFileReader interface {
	ReadScopedFile(scope Scope, workflowName, relativePath string) ([]byte, error)
}

// ErrScopedReadUnavailable reports that no ScopedFileReader is wired.
var ErrScopedReadUnavailable = errors.New("exact-scope file reads are not configured")

// SetScopedFileReader injects the exact-scope file reader.
func (s *Service) SetScopedFileReader(r ScopedFileReader) { s.scopedFiles = r }

// exactScopeVisible authorizes an exact-scope read. A private scope must be the
// caller's own: another owner's private scope is ErrNotFound even for an admin
// (DEP-SCAN-SCOPE — no existence oracle, no cross-user scan). A shared scope
// must pass the same publication filter (with admin-override audit) the
// effective reads use.
func (s *Service) exactScopeVisible(ctx context.Context, id identity.Identity, scope Scope, name string) error {
	switch scope.Kind {
	case ScopePrivate:
		if scope.OwnerID != id.UserID {
			return fmt.Errorf("%w: %s", ErrNotFound, name)
		}
		return nil
	case ScopeShared:
		filter := s.auditingFilter(id)
		if filter == nil {
			return nil
		}
		ok, err := filter(ctx, name)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("%w: %s", ErrNotFound, name)
		}
		return nil
	}
	return fmt.Errorf("%w: %s", ErrNotFound, name)
}

// LoadExact loads name from exactly scope, so a shared workflow shadowed by a
// same-name private one is reachable. Like Load it is a pure query: an id-less
// legacy definition gets an in-memory id, nothing is persisted.
func (s *Service) LoadExact(ctx context.Context, scope Scope, name string) (*Workflow, error) {
	return s.loadExact(ctx, scope, name, s.repo)
}

func (s *Service) loadExact(ctx context.Context, scope Scope, name string, repo Repository) (*Workflow, error) {
	id, err := caller(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.exactScopeVisible(ctx, id, scope, name); err != nil {
		return nil, err
	}
	wf, err := repo.Load(ctx, scope, name)
	if err != nil {
		return nil, err
	}
	if !s.localMode() && wf.ID == uuid.Nil {
		resolvedID, err := s.resolveOrAllocateID(ctx, name)
		if err != nil {
			return nil, err
		}
		wf.ID = resolvedID
	}
	return wf, nil
}

// ListFilesExact lists name's files in exactly scope.
func (s *Service) ListFilesExact(ctx context.Context, scope Scope, name string) ([]string, error) {
	id, err := caller(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.exactScopeVisible(ctx, id, scope, name); err != nil {
		return nil, err
	}
	if exists, err := s.settledExists(ctx, scope, name); err != nil {
		return nil, err
	} else if !exists {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, name)
	}
	return s.repo.ListFiles(ctx, scope, name)
}

// ReadFileExact reads rel from name in exactly scope. Library paths are not
// workflow files and are refused; they are read through LibraryRead.
func (s *Service) ReadFileExact(ctx context.Context, scope Scope, name, rel string) ([]byte, error) {
	id, err := caller(ctx)
	if err != nil {
		return nil, err
	}
	if _, isLib, _ := ParseLibPath(rel); isLib {
		return nil, fmt.Errorf("%w: library path %q is read through %s, not an exact workflow scope", ErrInvalidFilePath, rel, LibraryRefName)
	}
	if err := s.exactScopeVisible(ctx, id, scope, name); err != nil {
		return nil, err
	}
	if s.scopedFiles == nil {
		return nil, ErrScopedReadUnavailable
	}
	exists, err := s.settledExists(ctx, scope, name)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, name)
	}
	return s.scopedFiles.ReadScopedFile(scope, name, rel)
}

// settledExists reports whether name exists in exactly scope after the
// repository's read settlement. Ordinary-file reads skip settlement in the
// file reader, so without this a source tree left behind by a committed
// rename/transfer whose post-commit relocation failed would keep serving the
// moved workflow's files at its old scope until recovery removed it. A pending
// relocation at this endpoint surfaces as ErrMutationPending instead.
// Repositories without settled manifest reads fall back to Exists.
func (s *Service) settledExists(ctx context.Context, scope Scope, name string) (bool, error) {
	source, ok := s.repo.(ManifestRepository)
	if !ok {
		return s.repo.Exists(ctx, scope, name)
	}
	if _, err := source.LoadManifest(ctx, scope, name); err != nil {
		if errors.Is(err, ErrNotFound) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}
