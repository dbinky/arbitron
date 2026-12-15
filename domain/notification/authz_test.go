package notification

import (
	"context"
	"testing"

	"github.com/arbitron/arbitron/domain/identity"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOwnerScope(t *testing.T) {
	uid := uuid.New()
	t.Run("admin", func(t *testing.T) {
		assert.Nil(t, OwnerScope(identity.WithIdentity(context.Background(), identity.Identity{UserID: uid, Role: identity.RoleAdmin})))
	})
	t.Run("user", func(t *testing.T) {
		scope := OwnerScope(identity.WithIdentity(context.Background(), identity.Identity{UserID: uid, Role: identity.RoleUser}))
		require.NotNil(t, scope)
		assert.Equal(t, uid, *scope)
	})
	t.Run("no identity", func(t *testing.T) {
		scope := OwnerScope(context.Background())
		require.NotNil(t, scope)
		assert.Equal(t, uuid.Nil, *scope)
	})
}
