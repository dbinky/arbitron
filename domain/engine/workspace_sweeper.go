package engine

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/notification"
	"github.com/arbitron/arbitron/domain/queue"
	"github.com/google/uuid"
)

const (
	// WorkspaceExpiryNoticeWait is how long after the notice deletion starts.
	WorkspaceExpiryNoticeWait = 72 * time.Hour
	// UnmatchedWorkspaceGrace is how old a directory that belongs to no run must
	// be before it is reported. A younger one may belong to a run being created.
	UnmatchedWorkspaceGrace = 24 * time.Hour
)

// CleanupActivity counts the workspace cleanup steps in flight, for the
// maintenance report. A step registers before it reads the hold and the report
// reads the hold before this count, so a step the report misses sees the hold.
type CleanupActivity struct{ steps atomic.Int64 }

// Begin registers a step; call end when it is over.
func (a *CleanupActivity) Begin() (end func()) {
	a.steps.Add(1)
	return func() { a.steps.Add(-1) }
}

// Active reports whether a step is in flight.
func (a *CleanupActivity) Active() bool { return a.steps.Load() > 0 }

// WorkspaceSweeperDeps are the collaborators of a WorkspaceSweeper. Only Hold
// and Notify are optional.
type WorkspaceSweeperDeps struct {
	RetentionDays int // 0 turns expiry off
	Records       instance.WorkspaceRetentionRepository
	Workspaces    WorkspaceManager
	Inventory     WorkspaceInventory
	// Expire marks a run's whole tree expired (Engine.ExpireWorkspaceTree).
	Expire func(ctx context.Context, id uuid.UUID, cutoff, at time.Time, live map[uuid.UUID]bool) (bool, error)
	// Activity is what the maintenance report reads to see a deletion in flight.
	Activity *CleanupActivity
	// LiveRuns names the runs with a registered walker or interactive turn.
	LiveRuns func() map[uuid.UUID]bool
	Hold     queue.Hold                       // nil: never held
	Notify   func(*notification.Notification) // called after the notice is saved; nil: none
	Now      func() time.Time
	Logger   *slog.Logger
}

// WorkspaceSweeper deletes the workspaces of run trees that ended and have not
// changed for the retention period, after one notice and a wait. Whatever it
// cannot establish, it leaves for the next sweep.
type WorkspaceSweeper struct {
	d WorkspaceSweeperDeps

	ignoredNames map[string]bool // already counted in the log
	unmatched    unmatchedReport // last logged
}

// unmatchedReport sums up the directories that belong to no run.
type unmatchedReport struct {
	count      int
	bytes      int64
	unreadable int // counted, but missing from bytes
}

// NewWorkspaceSweeper constructs the sweeper. It panics on a missing required
// dependency.
func NewWorkspaceSweeper(d WorkspaceSweeperDeps) *WorkspaceSweeper {
	switch {
	case d.Records == nil:
		panic("engine: NewWorkspaceSweeper requires a non-nil WorkspaceRetentionRepository")
	case d.Workspaces == nil:
		panic("engine: NewWorkspaceSweeper requires a non-nil WorkspaceManager")
	case d.Inventory == nil:
		panic("engine: NewWorkspaceSweeper requires a non-nil WorkspaceInventory")
	case d.Expire == nil:
		panic("engine: NewWorkspaceSweeper requires a non-nil Expire")
	case d.Activity == nil:
		panic("engine: NewWorkspaceSweeper requires a non-nil Activity")
	case d.LiveRuns == nil:
		panic("engine: NewWorkspaceSweeper requires a non-nil LiveRuns")
	case d.Now == nil:
		panic("engine: NewWorkspaceSweeper requires a non-nil Now")
	case d.Logger == nil:
		panic("engine: NewWorkspaceSweeper requires a non-nil Logger")
	}
	return &WorkspaceSweeper{d: d, ignoredNames: map[string]bool{}}
}

// expiredWorkspaces is what one sweep found to delete. Every member listed has
// a directory.
type expiredWorkspaces struct {
	marked []instance.RunTreeMember   // already marked: removed without Expire
	trees  [][]instance.RunTreeMember // unmarked members per tree, ancestors first
}

func (e expiredWorkspaces) all() []instance.RunTreeMember {
	out := append([]instance.RunTreeMember(nil), e.marked...)
	for _, members := range e.trees {
		out = append(out, members...)
	}
	return out
}

// Sweep runs one pass. Errors on single runs are joined and do not stop the
// others. A failed lookup deletes nothing. Calls must not overlap.
func (s *WorkspaceSweeper) Sweep(ctx context.Context) error {
	if s.d.RetentionDays <= 0 {
		// Turning expiry on again needs a new notice.
		if err := s.d.Records.ClearExpiryNotice(ctx); err != nil {
			return fmt.Errorf("workspace sweeper: %w", err)
		}
		return nil
	}
	if s.stopped(ctx) {
		return ctx.Err()
	}
	now := s.d.Now()
	cutoff := now.Add(-time.Duration(s.d.RetentionDays) * 24 * time.Hour)

	found, err := s.find(ctx, now, cutoff)
	if err != nil {
		return fmt.Errorf("workspace sweeper: %w", err)
	}
	notice, err := s.d.Records.GetExpiryNotice(ctx)
	if err != nil {
		return fmt.Errorf("workspace sweeper: %w", err)
	}
	if notice != nil && s.d.RetentionDays > notice.RetentionDays {
		// Recorded even with nothing to delete: a later cut must be announced.
		if err := s.d.Records.SetExpiryNoticeDays(ctx, s.d.RetentionDays); err != nil {
			return fmt.Errorf("workspace sweeper: %w", err)
		}
		notice.RetentionDays = s.d.RetentionDays
	}
	if len(found.marked) == 0 && len(found.trees) == 0 {
		return nil
	}
	if notice == nil || s.d.RetentionDays < notice.RetentionDays {
		return s.announce(ctx, now, found.all())
	}
	if now.Before(notice.NoticedAt.Add(WorkspaceExpiryNoticeWait)) {
		return nil
	}
	return s.removeAll(ctx, now, cutoff, found)
}

// find lists the directories to delete and reports those that belong to no run.
func (s *WorkspaceSweeper) find(ctx context.Context, now, cutoff time.Time) (expiredWorkspaces, error) {
	var found expiredWorkspaces
	dirs, ignored, err := s.d.Inventory.ListInstanceDirs(ctx)
	if err != nil {
		return found, fmt.Errorf("list workspace directories: %w", pathlessCause(err))
	}
	// Only a count is logged: a name may say something about what is in it.
	fresh := 0
	for _, name := range ignored {
		if !s.ignoredNames[name] {
			s.ignoredNames[name] = true
			fresh++
		}
	}
	if fresh > 0 {
		s.d.Logger.Warn("workspace sweep: ignoring entries that are not a run's directory", "count", fresh)
	}

	ids := make([]uuid.UUID, len(dirs))
	for i, dir := range dirs {
		ids[i] = dir.ID
	}
	runs, reserved, err := s.d.Records.KnownWorkspaceIDs(ctx, ids)
	if err != nil {
		return found, err
	}
	var withRun, unmatched []uuid.UUID
	for _, dir := range dirs {
		switch {
		case runs[dir.ID]:
			withRun = append(withRun, dir.ID)
		case !reserved[dir.ID] && !dir.ModTime.After(now.Add(-UnmatchedWorkspaceGrace)):
			unmatched = append(unmatched, dir.ID)
		}
	}
	if err := s.reportUnmatched(ctx, unmatched); err != nil {
		return found, err
	}

	trees, err := s.d.Records.ListRunTrees(ctx, withRun)
	if err != nil {
		return found, err
	}
	live := s.d.LiveRuns()
	for _, tree := range trees {
		if !treeEnded(tree, live) {
			continue
		}
		expired := treeUnchangedSince(tree, cutoff)
		var members []instance.RunTreeMember
		for _, m := range tree.Members {
			switch {
			case !runs[m.ID]: // no directory
			case m.ExpiredAt != nil:
				if markedRemovable(tree, m, cutoff) {
					found.marked = append(found.marked, m)
				}
			case expired:
				members = append(members, m)
			}
		}
		if len(members) > 0 {
			found.trees = append(found.trees, members)
		}
	}
	return found, nil
}

// treeEnded reports whether nothing in tree can still use a workspace. A held
// tree's members may be incomplete, so they are not looked at.
func treeEnded(tree instance.RunTree, live map[uuid.UUID]bool) bool {
	if tree.Held || len(tree.Members) == 0 {
		return false
	}
	for _, m := range tree.Members {
		if !m.State.IsTerminal() || live[m.ID] {
			return false
		}
	}
	return true
}

// treeUnchangedSince reports whether no run in tree changed after cutoff. An
// unknown (zero) time is not old.
func treeUnchangedSince(tree instance.RunTree, cutoff time.Time) bool {
	for _, m := range tree.Members {
		if m.UpdatedAt.IsZero() || m.UpdatedAt.After(cutoff) {
			return false
		}
	}
	return true
}

// markedRemovable reports whether the directory of m, a member of tree, can go
// without another mark. One left over from an earlier sweep can at any age. A
// run changed after its mark was retried by an older binary, which ignores the
// mark, so its directory is new and needs the whole retention period again.
func markedRemovable(tree instance.RunTree, m instance.RunTreeMember, cutoff time.Time) bool {
	return m.ExpiredAt != nil && (!m.UpdatedAt.After(*m.ExpiredAt) || treeUnchangedSince(tree, cutoff))
}

// reportUnmatched logs the directories that belong to no run when their number
// or size has changed. They are never deleted: another server, or this one on a
// different database, may own them.
func (s *WorkspaceSweeper) reportUnmatched(ctx context.Context, ids []uuid.UUID) error {
	report := unmatchedReport{count: len(ids)}
	for _, id := range ids {
		// A walk under way cannot be interrupted, but no other one is started.
		if s.stopped(ctx) {
			return ctx.Err()
		}
		size, _, err := s.d.Workspaces.InstanceDirStats(id)
		if err != nil {
			report.unreadable++
			continue
		}
		report.bytes += size
	}
	if report == s.unmatched {
		return nil
	}
	s.unmatched = report
	if report.count > 0 {
		s.d.Logger.Warn("workspace sweep: directories belong to no run in this database; they are not deleted",
			"count", report.count, "bytes", report.bytes, "unreadable", report.unreadable)
	}
	return nil
}

// announce saves the notice and its notification. Nothing is deleted until
// WorkspaceExpiryNoticeWait later.
func (s *WorkspaceSweeper) announce(ctx context.Context, now time.Time, members []instance.RunTreeMember) error {
	var total int64
	oldest := members[0]
	for _, m := range members {
		if s.stopped(ctx) {
			return ctx.Err()
		}
		total += s.size(m.ID)
		if m.UpdatedAt.Before(oldest.UpdatedAt) {
			oldest = m
		}
	}
	if s.stopped(ctx) {
		return ctx.Err()
	}
	alert := &notification.Notification{
		ID:           uuid.New(),
		WorkflowName: "Workspace cleanup",
		Type:         notification.TypeWorkspacesExpiring,
		Message:      expiryMessage(len(members), total, now.Add(WorkspaceExpiryNoticeWait), oldest, s.d.RetentionDays),
		CreatedAt:    now,
	}
	notice := instance.ExpiryNotice{NoticedAt: now, RetentionDays: s.d.RetentionDays}
	if err := s.d.Records.SaveExpiryNotice(ctx, notice, alert); err != nil {
		return fmt.Errorf("workspace sweeper: %w", err)
	}
	s.d.Logger.Info("workspace sweep: announced the deletion of expired workspaces",
		"count", len(members), "bytes", total, "from", now.Add(WorkspaceExpiryNoticeWait))
	if s.d.Notify != nil {
		s.d.Notify(alert)
	}
	return nil
}

func expiryMessage(count int, bytes int64, from time.Time, oldest instance.RunTreeMember, days int) string {
	workspaces := fmt.Sprintf("%d workspaces of ended runs", count)
	if count == 1 {
		workspaces = "1 workspace of an ended run"
	}
	period := fmt.Sprintf("%d days", days)
	if days == 1 {
		period = "1 day"
	}
	return fmt.Sprintf("%s (%s) will be deleted from %s UTC. Oldest: %s, run %s, last changed %s. "+
		"A workspace is deleted %s after its run last changed. "+
		"Set workspace.retentiondays to change this; 0 turns it off.",
		workspaces, formatWorkspaceBytes(bytes), from.UTC().Format("2006-01-02 15:04"),
		oldest.WorkflowName, oldest.ID.String()[:8], oldest.UpdatedAt.UTC().Format(time.DateOnly), period)
}

// formatWorkspaceBytes gives GB, or MB for a size that rounds to less than 1 GB.
func formatWorkspaceBytes(n int64) string {
	const mb, gb = 1e6, 1e9
	if float64(n) < gb-mb/20 {
		return fmt.Sprintf("%.1f MB", float64(n)/mb)
	}
	return fmt.Sprintf("%.1f GB", float64(n)/gb)
}

// admit registers one cleanup step unless the sweep must stop. The caller calls
// end when the step is over.
func (s *WorkspaceSweeper) admit(ctx context.Context) (end func(), ok bool) {
	end = s.d.Activity.Begin()
	if s.stopped(ctx) {
		end()
		return nil, false
	}
	return end, true
}

// removeAll deletes what find listed. A tree not yet marked is judged and
// marked as a whole (Expire) before any of it is deleted, so an interruption
// only delays deletions. A leftover of an earlier sweep has its tree read and
// judged again, because deletions can take minutes.
func (s *WorkspaceSweeper) removeAll(ctx context.Context, now, cutoff time.Time, found expiredWorkspaces) error {
	var errs []error
	var count int
	var total int64
	remove := func(m instance.RunTreeMember, size int64) {
		if err := s.d.Workspaces.RemoveInstanceDir(m.ID); err != nil {
			errs = append(errs, workspaceError("remove the workspace", m.ID, err))
			return
		}
		count++
		total += size
		s.d.Logger.Info("workspace sweep: deleted an expired workspace",
			"instanceID", m.ID, "bytes", size, "age", now.Sub(m.UpdatedAt))
	}

	// leftover and member each report whether the sweep may go on.
	leftover := func(m instance.RunTreeMember) bool {
		size := s.size(m.ID)
		end, ok := s.admit(ctx)
		if !ok {
			return false
		}
		defer end()
		current, ok, err := s.reload(ctx, m.ID, func(tree instance.RunTree, m instance.RunTreeMember) bool {
			return markedRemovable(tree, m, cutoff)
		})
		if err != nil {
			errs = append(errs, err)
		} else if ok {
			remove(current, size)
		}
		return true
	}
	expire := func(id uuid.UUID) (marked bool) {
		end, ok := s.admit(ctx)
		if !ok {
			return false
		}
		defer end()
		marked, err := s.d.Expire(ctx, id, cutoff, now, s.d.LiveRuns())
		if err != nil {
			errs = append(errs, fmt.Errorf("workspace sweeper: expire the tree of run %s: %w", id, err))
			return false
		}
		return marked
	}
	member := func(m instance.RunTreeMember) bool {
		size := s.size(m.ID)
		end, ok := s.admit(ctx)
		if !ok {
			return false
		}
		defer end()
		remove(m, size)
		return true
	}

	for _, m := range found.marked {
		if !leftover(m) {
			break
		}
	}
	for _, members := range found.trees {
		if s.stopped(ctx) {
			break
		}
		if !expire(members[0].ID) {
			continue
		}
		for _, m := range members {
			if !member(m) {
				break
			}
		}
	}

	if count > 0 {
		s.d.Logger.Info("workspace sweep: deleted expired workspaces", "count", count, "bytes", total)
	}
	return errors.Join(append(errs, ctx.Err())...)
}

// reload reads id's tree again and returns id's member. ok is false unless the
// tree has still ended, passes allowed, and nothing asks the sweep to stop.
func (s *WorkspaceSweeper) reload(ctx context.Context, id uuid.UUID, allowed func(instance.RunTree, instance.RunTreeMember) bool) (m instance.RunTreeMember, ok bool, err error) {
	trees, err := s.d.Records.ListRunTrees(ctx, []uuid.UUID{id})
	if err != nil {
		return m, false, fmt.Errorf("workspace sweeper: reload the tree of run %s: %w", id, err)
	}
	// Last, so that nothing slow comes between these checks and the deletion.
	if len(trees) != 1 || s.stopped(ctx) || !treeEnded(trees[0], s.d.LiveRuns()) {
		return m, false, nil
	}
	for _, member := range trees[0].Members {
		if member.ID == id {
			return member, allowed(trees[0], member), nil
		}
	}
	return m, false, nil
}

// stopped reports whether the sweep must not go on: its context is over, or the
// maintenance hold is raised.
func (s *WorkspaceSweeper) stopped(ctx context.Context) bool {
	return ctx.Err() != nil || (s.d.Hold != nil && s.d.Hold.Held(ctx))
}

// size returns the bytes in id's workspace. A size that cannot be read is
// logged and counts as 0.
func (s *WorkspaceSweeper) size(id uuid.UUID) int64 {
	n, _, err := s.d.Workspaces.InstanceDirStats(id)
	if err != nil {
		s.d.Logger.Warn("workspace sweep: cannot read the size of a workspace",
			"instanceID", id, "error", pathlessCause(err))
		return 0
	}
	return n
}

// workspaceError reports a failed filesystem operation on a run's workspace
// without the paths in it: file names inside a workspace can be sensitive, and
// this reaches the log.
func workspaceError(op string, id uuid.UUID, err error) error {
	return fmt.Errorf("workspace sweeper: %s of run %s: %w", op, id, pathlessCause(err))
}

// pathlessCause returns the class of a filesystem error. errors.Is still
// matches it; its text holds no path.
func pathlessCause(err error) error {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return errno
	}
	for _, class := range []error{fs.ErrPermission, fs.ErrNotExist, fs.ErrExist, fs.ErrClosed, context.Canceled, context.DeadlineExceeded} {
		if errors.Is(err, class) {
			return class
		}
	}
	for {
		next := errors.Unwrap(err)
		if next == nil {
			return fmt.Errorf("unclassified %T", err)
		}
		err = next
	}
}
