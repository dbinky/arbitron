package queue

import (
	"context"

	"github.com/google/uuid"
)

// ExpiredWebhookFailer is the ONE guarded write the webhook expiry path uses.
// It fails an instance and unbinds its webhook wait in a single statement: only
// while the row is `waiting` AND its webhook_token still equals token does it
// set the instance failed exactly as SetFailed does (failed_node_id,
// completed_at, updated_at) AND clear webhook_token, webhook_secret_hash and
// webhook_received_at.
//
// The guard is the write itself, not a second read. A delivery that restarted
// the run after the caller read it, or a retry that re-armed a new wait with a
// new token, commits first and this write then matches no row:
//
//   - true means the row was failed and unbound by this call;
//   - false (with a nil error) means no row matched and the caller must do
//     nothing else: no registry deactivation, no child-terminal notification.
//
// It is an optional collaborator (implemented by the SQLite instance
// repository, asserted there at compile time) so the repository port
// instance.InstanceRepository stays unchanged.
type ExpiredWebhookFailer interface {
	FailExpiredWebhookWait(ctx context.Context, id uuid.UUID, token string, failedNodeID string) (bool, error)
}
