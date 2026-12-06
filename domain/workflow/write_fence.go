package workflow

import (
	"context"
	"errors"

	"github.com/google/uuid"
)

// ErrWriteFenced is the refusal a workflow or library write gets while the
// maintenance hold is on and the caller is not the token named in the flag file.
// It wraps nothing and deliberately is not ErrForbidden, ErrUnauthorized or
// ErrSharedReadOnly.
var ErrWriteFenced = errors.New("MAINTENANCE_HOLD: workflow and library writes are held for maintenance")

// WriteFence reports whether workflow and library writes are held, and which
// token (if any) may still write. held=false means no hold. held=true with
// uuid.Nil means held and nobody may write.
type WriteFence interface {
	FenceWriter(ctx context.Context) (held bool, tokenID uuid.UUID)
}

// SetWriteFence injects the maintenance write fence. With no fence set the
// admission check does nothing at all, so every operation behaves exactly as it
// did before the fence existed.
func (s *Service) SetWriteFence(f WriteFence) { s.fence = f }

// admitWrite is the single admission check every public workflow and library
// write runs before it does any other work. With no fence wired it does nothing
// (not even resolve the caller). With a fence wired it resolves the caller first,
// so a missing identity keeps its existing ErrUnauthenticated/ErrForbidden
// precedence, then reads the fence once. A clear read passes. A held read passes
// only when the fence names a non-nil token and the caller carries that same
// token id; two nil ids never match.
func (s *Service) admitWrite(ctx context.Context) error {
	if s.fence == nil {
		return nil
	}
	id, err := caller(ctx)
	if err != nil {
		return err
	}
	held, tokenID := s.fence.FenceWriter(ctx)
	if !held {
		return nil
	}
	if tokenID != uuid.Nil && tokenID == id.TokenID {
		return nil
	}
	return ErrWriteFenced
}
