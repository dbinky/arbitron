package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/arbitron/arbitron/adapter/filesystem"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/notification"
	"github.com/arbitron/arbitron/domain/queue"
	"github.com/google/uuid"
)

// workspaceSweepInterval is how often expired workspaces are looked for after
// the pass at startup. Variable so composition tests can shorten the ticker.
var workspaceSweepInterval = time.Hour

// workspaceSweeper is one pass of the workspace expiry sweep.
type workspaceSweeper interface {
	Sweep(ctx context.Context) error
}

// newWorkspaceSweeper is the one construction of the production sweeper. eng
// must already have its WorkspaceExpiryMarker (SetWorkspaceExpiry). A nil hold
// means no flag file is configured.
func newWorkspaceSweeper(
	retentionDays int,
	records instance.WorkspaceRetentionRepository,
	workspaces *filesystem.WorkspaceManagerAdapter,
	eng *engine.Engine,
	turns func() []uuid.UUID,
	hold queue.Hold,
	external notification.ExternalNotifier,
	log *slog.Logger,
) *engine.WorkspaceSweeper {
	return engine.NewWorkspaceSweeper(engine.WorkspaceSweeperDeps{
		RetentionDays: retentionDays,
		Records:       records,
		Workspaces:    workspaces,
		Inventory:     workspaces,
		Expire:        eng.ExpireWorkspace,
		LiveRuns:      func() map[uuid.UUID]bool { return liveRuns(turns, eng.Walkers) },
		Hold:          hold,
		// Called on the sweep goroutine: Teams delivery is already asynchronous,
		// and Close waits for ds.background before it joins the sweep. The
		// notice is saved by now, so shutdown must not cancel its delivery.
		Notify: func(n *notification.Notification) {
			if err := external.Notify(context.Background(), n); err != nil {
				log.Warn("workspace expiry external notification failed", "error", err)
			}
		},
		Now:    time.Now,
		Logger: log,
	})
}

// liveRuns names the runs with an interactive turn or a registered walker.
// Turns are read first: a turn can hand its run on to a walker, so reading the
// walkers first could miss both.
func liveRuns(turns func() []uuid.UUID, walkers func() []engine.WalkerInfo) map[uuid.UUID]bool {
	live := map[uuid.UUID]bool{}
	for _, id := range turns() {
		live[id] = true
	}
	for _, walker := range walkers() {
		live[walker.InstanceID] = true
	}
	return live
}

// sweepWorkspaces runs one pass at once and then one per interval until ctx is
// cancelled. Passes never overlap. Errors are logged, not fatal: the next pass
// takes up whatever this one left.
func sweepWorkspaces(ctx context.Context, s interface{ Sweep(context.Context) error }, interval time.Duration, log *slog.Logger) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for ctx.Err() == nil {
		if err := s.Sweep(ctx); err != nil && ctx.Err() == nil {
			log.Error("workspace sweep incomplete", "error", err)
		}
		select {
		case <-ctx.Done():
		case <-t.C:
		}
	}
}

// disableWorkspaceExpiry is the stdio MCP entrypoint policy: only serve deletes
// workspaces. Call it before Start.
func (ds *domainStack) disableWorkspaceExpiry() {
	ds.noWorkspaceExpiry = true
}
