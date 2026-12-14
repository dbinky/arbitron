package workflow_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	adaptsqlite "github.com/arbitron/arbitron/adapter/sqlite"
	"github.com/arbitron/arbitron/domain/audit"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/arbitron/arbitron/domain/workflow"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// A retry must skip both the owner write and its success audit. The SQL trigger
// observes real writes, including UPDATEs that leave the owner value unchanged.
func TestServiceSharedTransfer_RetryLandsOnce(t *testing.T) {
	for _, stamped := range []bool{false, true} {
		mode := "legacy"
		if stamped {
			mode = "stamped"
		}
		for _, scenario := range []string{"sequential", "concurrent", "write-failure"} {
			t.Run(mode+"/"+scenario, func(t *testing.T) {
				f := newCommitFixture(t, true)
				svc := workflow.NewWorkflowService(f.repo, f.pubs)
				svc.SetRegistry(f.registry)
				svc.SetAudit(audit.NewService(adaptsqlite.NewAuditRepo(f.db)))
				if stamped {
					st, err := workflow.NewRevisionStamper(f.repo, workflow.StamperDeps{Journal: f.journal, Requester: f.requester, Settler: f.source})
					require.NoError(t, err)
					svc.SetRevisionStamper(st)
					svc.SetMutationCoordinator(f.repo)
				} else {
					// The legacy path holds the same execution lease production uses.
					svc.SetMutationGate(provider.NewExecutionGate())
				}
				ctx, cancel := context.WithTimeout(ctxWith(uuid.MustParse("00000000-0000-0000-0000-000000000001"), true), 10*time.Second)
				defer cancel()
				require.NoError(t, svc.Create(ctx, "source", stampWorkflow()))
				require.NoError(t, svc.Publish(ctx, "source", "shared-flow", workflow.VisibilityDepartment, "secret"))
				entry, err := f.registry.Resolve(ctx, "shared-flow")
				require.NoError(t, err)
				pub, published, err := f.pubs.PublicationOf(ctx, "shared-flow")
				require.NoError(t, err)
				require.True(t, published)
				path := filepath.Join(f.base, "shared", "shared-flow", "workflow.json")
				before, err := os.ReadFile(path)
				require.NoError(t, err)
				_, err = f.db.ExecContext(ctx, `
					CREATE TABLE transfer_writes (workflow_id TEXT, owner_id TEXT);
					CREATE TRIGGER observe_transfer AFTER UPDATE OF owner_id ON workflow_identity
					BEGIN INSERT INTO transfer_writes VALUES (NEW.id, NEW.owner_id); END;`)
				require.NoError(t, err)
				newOwner := uuid.New()
				if scenario == "write-failure" {
					_, err = f.db.ExecContext(ctx, `CREATE TRIGGER fail_transfer BEFORE UPDATE OF owner_id ON workflow_identity
						BEGIN SELECT RAISE(ABORT, 'owner storage unavailable'); END;`)
					require.NoError(t, err)
					require.ErrorContains(t, svc.TransferOwnership(ctx, "shared-flow", newOwner), "owner storage unavailable")
					unchanged, err := f.registry.Resolve(ctx, "shared-flow")
					require.NoError(t, err)
					require.Equal(t, entry, unchanged)
					var audits int
					require.NoError(t, f.db.QueryRowContext(ctx, `SELECT count(*) FROM audit_events WHERE target = ? AND action = ?`, "shared-flow", audit.ActionWorkflowTransfer).Scan(&audits))
					require.Zero(t, audits, "a failed owner write has no success audit")
					_, err = f.db.ExecContext(ctx, `DROP TRIGGER fail_transfer`)
					require.NoError(t, err)
				}
				if scenario == "concurrent" {
					start := make(chan struct{})
					results := make(chan error, 8)
					for range 8 {
						go func() {
							<-start
							results <- svc.TransferOwnership(ctx, "shared-flow", newOwner)
						}()
					}
					close(start)
					for range 8 {
						require.NoError(t, <-results)
					}
				} else {
					require.NoError(t, svc.TransferOwnership(ctx, "shared-flow", newOwner))
				}
				// The response to the first call could have been lost: the caller
				// submits the exact same request with a fresh request context.
				retryCtx, retryCancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
				defer retryCancel()
				require.NoError(t, svc.TransferOwnership(retryCtx, "shared-flow", newOwner))
				got, err := f.registry.Resolve(retryCtx, "shared-flow")
				require.NoError(t, err)
				require.Equal(t, entry.ID, got.ID)
				require.Equal(t, workflow.ScopeShared, got.Scope)
				require.Equal(t, newOwner, got.OwnerID)
				var writes, audits int
				require.NoError(t, f.db.QueryRowContext(retryCtx, `SELECT count(*) FROM transfer_writes WHERE workflow_id = ? AND owner_id = ?`, entry.ID.String(), newOwner.String()).Scan(&writes))
				require.Equal(t, 1, writes, "retries never write the owner twice")
				require.NoError(t, f.db.QueryRowContext(retryCtx, `SELECT count(*) FROM audit_events WHERE target = ? AND action = ?`, "shared-flow", audit.ActionWorkflowTransfer).Scan(&audits))
				require.Equal(t, 1, audits, "retries never emit another transfer audit")
				after, err := os.ReadFile(path)
				require.NoError(t, err)
				require.Equal(t, before, after, "shared ownership changes never move or rewrite the tree")
				afterPub, published, err := f.pubs.PublicationOf(retryCtx, "shared-flow")
				require.NoError(t, err)
				require.True(t, published)
				require.Equal(t, pub, afterPub, "visibility and original publisher stay intact")
				require.NoDirExists(t, filepath.Join(f.base, "users", newOwner.String(), "shared-flow"))
			})
		}
	}
}
