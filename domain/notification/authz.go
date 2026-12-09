package notification

import (
	"context"

	"github.com/arbitron/arbitron/domain/identity"
	"github.com/google/uuid"
)

// OwnerScope restricts notifications to the caller; missing identity fails
// closed. Only an authenticated admin receives the unrestricted nil scope.
func OwnerScope(ctx context.Context) *uuid.UUID {
	id, ok := identity.FromContext(ctx)
	if !ok {
		owner := uuid.Nil
		return &owner
	}
	if id.IsAdmin() {
		return nil
	}
	return &id.UserID
}
