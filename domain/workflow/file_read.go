package workflow

import (
	"context"
	"errors"
	"io/fs"
)

// ReadFile reads an ordinary workflow file, private first then shared. Each
// candidate scope is authorized before reading it: a private file's absence
// must never authorize bytes from an otherwise hidden shared workflow.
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
		// rather than serving a vacated tree or falling through.
		if _, err := s.settledExists(ctx, scope, name); err != nil {
			return nil, err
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
