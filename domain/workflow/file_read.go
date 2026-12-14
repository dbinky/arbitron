package workflow

import (
	"context"
	"errors"
	"io/fs"
)

// ReadFile reads an ordinary workflow file, private first then shared. Each
// candidate scope is authorized before reading it: a private file's absence
// must never authorize bytes from an otherwise hidden shared workflow. Only
// scopes where the repository reports the workflow as existing are read, so
// this agrees with ReadFileExact about what counts as a workflow.
//
// Known divergence (backlogged): the engine's runtime reader
// (engine.FileReader, adapter/filesystem FileReaderAdapter.ReadFile) resolves
// private-then-shared by file presence and does not consult the workflow
// repository, so a leftover directory without a manifest can still satisfy a
// runtime include. Unifying the two is tracked separately from this fix.
// Library references are handled separately by the transports.
func (s *Service) ReadFile(ctx context.Context, name, rel string) ([]byte, error) {
	id, err := caller(ctx)
	if err != nil {
		return nil, err
	}
	if s.scopedFiles == nil {
		return nil, ErrScopedReadUnavailable
	}
	for _, scope := range ReadScopes(id.UserID) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := s.exactScopeVisible(ctx, id, scope, name); err != nil {
			return nil, err
		}
		// Settle the candidate first: a pending relocation at it stops the read
		// rather than serving a vacated tree or falling through. The repository's
		// answer is authoritative: a scope with no workflow here (for example a
		// leftover directory holding files but no manifest) is not a candidate,
		// so its bytes are never served and the read moves on to the next scope.
		exists, err := s.settledExists(ctx, scope, name)
		if err != nil {
			return nil, err
		}
		if !exists {
			continue
		}
		data, err := s.scopedFiles.ReadScopedFile(scope, name, rel)
		if err == nil {
			return data, nil
		}
		if !errors.Is(err, ErrFileNotFound) && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	return nil, ErrFileNotFound
}
