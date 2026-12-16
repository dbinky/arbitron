package instance

import (
	"time"

	"github.com/arbitron/arbitron/domain/identity"
	"github.com/google/uuid"
)

// User is the persisted account auth resolves identities against. Subject is the
// IdP-stable identifier; it is nil for the pre-existing default 'local' user and
// for any user created outside the OIDC path. Email is the IdP email claim
// (nullable); it is the persisted authority for the bootstrap-admin rule
// (Phase 2: AuthConfig.BootstrapAdmins matches email case-insensitively, falling
// back to subject), so the demotion floor can match a bootstrap-by-email admin
// using only the persisted User.
type User struct {
	ID        uuid.UUID
	Subject   *string `json:"-"` // nullable: IdP-stable sub; never serialized to client responses
	Email     *string `json:"-"` // nullable: IdP email; never serialized to client responses
	Username  string
	Role      identity.Role
	CreatedAt time.Time `json:"-"`
}
