package engine_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/notification"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const sweepDay = 24 * time.Hour

var sweepStart = time.Date(2026, 12, 24, 14, 0, 0, 0, time.UTC)

type sweepDir struct {
	bytes     int64
	modTime   time.Time
	statErr   error
	removeErr error
}

// sweepWorld is the database, the disk, the walkers, the hold and the clock a
// WorkspaceSweeper sees. trace holds every mark and removal in order.
type sweepWorld struct {
	t     *testing.T
	now   time.Time
	days  int
	log   bytes.Buffer
	trace []string
	calls int // calls to anything but the hold, the clock and the logger

	trees    []*instance.RunTree
	reserved map[uuid.UUID]bool
	notice   *instance.ExpiryNotice
	alerts   []*notification.Notification
	notified []*notification.Notification
	cleared  int

	dirs    map[uuid.UUID]*sweepDir
	order   []uuid.UUID
	ignored []string
	live    map[uuid.UUID]bool
	held    bool

	knownErr, treesErr, listErr, saveErr, getErr, daysErr, clearErr error

	expireErr map[uuid.UUID]error
	refuse    map[uuid.UUID]bool
	onTrees   func(call int)
	treeCalls int
	onExpire  func(uuid.UUID)
	onRemove  func(uuid.UUID)
	onStats   func(uuid.UUID)

	activity engine.CleanupActivity
}

func newSweepWorld(t *testing.T) *sweepWorld {
	return &sweepWorld{
		t: t, now: sweepStart, days: 7,
		reserved: map[uuid.UUID]bool{}, dirs: map[uuid.UUID]*sweepDir{}, live: map[uuid.UUID]bool{},
		expireErr: map[uuid.UUID]error{}, refuse: map[uuid.UUID]bool{},
	}
}

func (w *sweepWorld) deps() engine.WorkspaceSweeperDeps {
	return engine.WorkspaceSweeperDeps{
		RetentionDays: w.days, Records: w, Workspaces: w, Inventory: w, Expire: w.expire,
		LiveRuns: func() map[uuid.UUID]bool {
			w.calls++
			out := map[uuid.UUID]bool{}
			for id := range w.live {
				out[id] = true
			}
			return out
		},
		Activity: &w.activity,
		Hold:     sweepHold{w},
		Notify:   func(n *notification.Notification) { w.notified = append(w.notified, n) },
		Now:      func() time.Time { return w.now },
		Logger:   slog.New(slog.NewTextHandler(&w.log, nil)),
	}
}

func (w *sweepWorld) sweeper() *engine.WorkspaceSweeper { return engine.NewWorkspaceSweeper(w.deps()) }

func (w *sweepWorld) sweep() {
	w.t.Helper()
	require.NoError(w.t, w.sweeper().Sweep(context.Background()))
}

// noticed stores a notice whose wait is over.
func (w *sweepWorld) noticed() *sweepWorld {
	w.notice = &instance.ExpiryNotice{NoticedAt: w.now.Add(-engine.WorkspaceExpiryNoticeWait), RetentionDays: w.days}
	return w
}

func (w *sweepWorld) addDir(id uuid.UUID, size int64) *sweepDir {
	d := &sweepDir{bytes: size, modTime: w.now.Add(-30 * sweepDay)}
	w.dirs[id] = d
	w.order = append(w.order, id)
	return d
}

// addTree stores a tree of failed runs, each last changed age ago and with a
// directory, ancestors first.
func (w *sweepWorld) addTree(n int, age time.Duration) *instance.RunTree {
	tree := &instance.RunTree{}
	for range n {
		m := instance.RunTreeMember{ID: uuid.New(), WorkflowName: "wf", State: instance.StateFailed, UpdatedAt: w.now.Add(-age)}
		tree.Members = append(tree.Members, m)
		w.addDir(m.ID, 1000)
	}
	w.trees = append(w.trees, tree)
	return tree
}

func (w *sweepWorld) dropDir(id uuid.UUID) { delete(w.dirs, id) }

func mark(id uuid.UUID) string   { return "expire " + id.String() }
func remove(id uuid.UUID) string { return "remove " + id.String() }

type sweepHold struct{ w *sweepWorld }

func (h sweepHold) Held(context.Context) bool { return h.w.held }

func (w *sweepWorld) ListInstanceDirs(context.Context) ([]engine.WorkspaceDir, []string, error) {
	w.calls++
	if w.listErr != nil {
		return nil, nil, w.listErr
	}
	var out []engine.WorkspaceDir
	for _, id := range w.order {
		if d, ok := w.dirs[id]; ok {
			out = append(out, engine.WorkspaceDir{ID: id, ModTime: d.modTime})
		}
	}
	return out, w.ignored, nil
}

func (w *sweepWorld) EnsureInstanceDir(uuid.UUID) (string, error) {
	return "", errors.New("the sweeper must not create directories")
}

func (w *sweepWorld) RemoveInstanceDir(id uuid.UUID) error {
	w.calls++
	w.trace = append(w.trace, remove(id))
	if w.onRemove != nil {
		w.onRemove(id)
	}
	if d := w.dirs[id]; d != nil && d.removeErr != nil {
		return d.removeErr
	}
	delete(w.dirs, id)
	return nil
}

func (w *sweepWorld) InstanceDirStats(id uuid.UUID) (int64, int, error) {
	w.calls++
	if w.onStats != nil {
		w.onStats(id)
	}
	d := w.dirs[id]
	if d == nil {
		return 0, 0, nil
	}
	return d.bytes, 1, d.statErr
}

func (w *sweepWorld) member(id uuid.UUID) *instance.RunTreeMember {
	for _, tree := range w.trees {
		for i := range tree.Members {
			if tree.Members[i].ID == id {
				return &tree.Members[i]
			}
		}
	}
	return nil
}

func (w *sweepWorld) ExpireRunTree(context.Context, uuid.UUID, time.Time, time.Time, func(instance.RunTree) bool) (bool, error) {
	return false, errors.New("the sweeper must mark through Expire")
}

// expire applies the conditions Engine.ExpireWorkspaceTree does: the whole tree
// of id is marked, or none of it.
func (w *sweepWorld) expire(_ context.Context, id uuid.UUID, cutoff, at time.Time, live map[uuid.UUID]bool) (bool, error) {
	w.calls++
	w.trace = append(w.trace, mark(id))
	if w.onExpire != nil {
		w.onExpire(id)
	}
	i := slices.IndexFunc(w.trees, func(tree *instance.RunTree) bool {
		return slices.ContainsFunc(tree.Members, func(m instance.RunTreeMember) bool { return m.ID == id })
	})
	if i < 0 || w.trees[i].Held {
		return false, nil
	}
	members := w.trees[i].Members
	for _, m := range members {
		if err := w.expireErr[m.ID]; err != nil {
			return false, err
		}
		if w.refuse[m.ID] || live[m.ID] || !m.State.IsTerminal() || m.UpdatedAt.IsZero() || m.UpdatedAt.After(cutoff) {
			return false, nil
		}
	}
	for j := range members {
		if members[j].ExpiredAt == nil {
			members[j].ExpiredAt = &at
		}
	}
	return true, nil
}

func (w *sweepWorld) KnownWorkspaceIDs(_ context.Context, ids []uuid.UUID) (runs, reserved map[uuid.UUID]bool, err error) {
	w.calls++
	if w.knownErr != nil {
		return nil, nil, w.knownErr
	}
	runs, reserved = map[uuid.UUID]bool{}, map[uuid.UUID]bool{}
	for _, id := range ids {
		if w.member(id) != nil {
			runs[id] = true
		} else if w.reserved[id] {
			reserved[id] = true
		}
	}
	return runs, reserved, nil
}

func (w *sweepWorld) ListRunTrees(_ context.Context, ids []uuid.UUID) ([]instance.RunTree, error) {
	w.calls++
	w.treeCalls++
	if w.onTrees != nil {
		w.onTrees(w.treeCalls)
	}
	if w.treesErr != nil {
		return nil, w.treesErr
	}
	var out []instance.RunTree
	for _, tree := range w.trees {
		if slices.ContainsFunc(tree.Members, func(m instance.RunTreeMember) bool { return slices.Contains(ids, m.ID) }) {
			out = append(out, instance.RunTree{Members: slices.Clone(tree.Members), Held: tree.Held})
		}
	}
	return out, nil
}

func (w *sweepWorld) GetExpiryNotice(context.Context) (*instance.ExpiryNotice, error) {
	w.calls++
	if w.getErr != nil || w.notice == nil {
		return nil, w.getErr
	}
	n := *w.notice
	return &n, nil
}

func (w *sweepWorld) SaveExpiryNotice(_ context.Context, n instance.ExpiryNotice, alert *notification.Notification) error {
	w.calls++
	if w.saveErr != nil {
		return w.saveErr
	}
	w.notice = &n
	w.alerts = append(w.alerts, alert)
	return nil
}

func (w *sweepWorld) SetExpiryNoticeDays(_ context.Context, days int) error {
	w.calls++
	if w.daysErr != nil {
		return w.daysErr
	}
	if w.notice != nil {
		w.notice.RetentionDays = days
	}
	return nil
}

func (w *sweepWorld) ClearExpiryNotice(context.Context) error {
	w.cleared++
	w.notice = nil
	return w.clearErr
}

func TestWorkspaceSweeperRequiresItsDependencies(t *testing.T) {
	for name, drop := range map[string]func(*engine.WorkspaceSweeperDeps){
		"Records":    func(d *engine.WorkspaceSweeperDeps) { d.Records = nil },
		"Workspaces": func(d *engine.WorkspaceSweeperDeps) { d.Workspaces = nil },
		"Inventory":  func(d *engine.WorkspaceSweeperDeps) { d.Inventory = nil },
		"Expire":     func(d *engine.WorkspaceSweeperDeps) { d.Expire = nil },
		"Activity":   func(d *engine.WorkspaceSweeperDeps) { d.Activity = nil },
		"LiveRuns":   func(d *engine.WorkspaceSweeperDeps) { d.LiveRuns = nil },
		"Now":        func(d *engine.WorkspaceSweeperDeps) { d.Now = nil },
		"Logger":     func(d *engine.WorkspaceSweeperDeps) { d.Logger = nil },
	} {
		t.Run(name, func(t *testing.T) {
			d := newSweepWorld(t).deps()
			drop(&d)
			assert.Panics(t, func() { engine.NewWorkspaceSweeper(d) })
		})
	}
	t.Run("Hold and Notify are optional", func(t *testing.T) {
		w := newSweepWorld(t)
		w.addTree(1, 8*sweepDay)
		d := w.deps()
		d.Hold, d.Notify = nil, nil
		require.NoError(t, engine.NewWorkspaceSweeper(d).Sweep(context.Background()))
		require.Len(t, w.alerts, 1)
		w.now = w.now.Add(engine.WorkspaceExpiryNoticeWait)
		require.NoError(t, engine.NewWorkspaceSweeper(d).Sweep(context.Background()))
		assert.Empty(t, w.dirs)
	})
}

func TestWorkspaceSweeperEligibility(t *testing.T) {
	t.Run("a failed root is a candidate at exactly the retention period, not 1s sooner", func(t *testing.T) {
		w := newSweepWorld(t).noticed()
		old := w.addTree(1, 7*sweepDay).Members[0].ID
		young := w.addTree(1, 7*sweepDay-time.Second).Members[0].ID
		w.sweep()
		assert.Equal(t, []string{mark(old), remove(old)}, w.trace)
		assert.Contains(t, w.dirs, young)
	})

	t.Run("every ended state expires, including a leftover completed member", func(t *testing.T) {
		w := newSweepWorld(t).noticed()
		tree := w.addTree(3, 8*sweepDay)
		tree.Members[1].State = instance.StateCompleted
		tree.Members[2].State = instance.StateCancelled
		w.sweep()
		assert.Empty(t, w.dirs)
	})

	for name, spoil := range map[string]func(*sweepWorld, *instance.RunTree, int){
		"running":           func(_ *sweepWorld, tr *instance.RunTree, i int) { tr.Members[i].State = instance.StateRunning },
		"waiting":           func(_ *sweepWorld, tr *instance.RunTree, i int) { tr.Members[i].State = instance.StateWaiting },
		"paused":            func(_ *sweepWorld, tr *instance.RunTree, i int) { tr.Members[i].State = instance.StatePaused },
		"queued":            func(_ *sweepWorld, tr *instance.RunTree, i int) { tr.Members[i].State = instance.StateQueued },
		"unknown state":     func(_ *sweepWorld, tr *instance.RunTree, i int) { tr.Members[i].State = "novel" },
		"changed recently":  func(w *sweepWorld, tr *instance.RunTree, i int) { tr.Members[i].UpdatedAt = w.now.Add(-time.Hour) },
		"zero changed time": func(_ *sweepWorld, tr *instance.RunTree, i int) { tr.Members[i].UpdatedAt = time.Time{} },
		"live":              func(w *sweepWorld, tr *instance.RunTree, i int) { w.live[tr.Members[i].ID] = true },
		"held tree":         func(_ *sweepWorld, tr *instance.RunTree, _ int) { tr.Held = true },
	} {
		for depth := range 3 {
			t.Run(name+" at depth "+string(rune('0'+depth)), func(t *testing.T) {
				w := newSweepWorld(t).noticed()
				tree := w.addTree(3, 8*sweepDay)
				w.dropDir(tree.Members[depth].ID) // the deciding member need not have a directory
				spoil(w, tree, depth)
				w.sweep()
				assert.Empty(t, w.trace)

				w.notice = nil
				w.sweep()
				assert.Nil(t, w.notice, "nothing would be deleted, so there is nothing to announce")
			})
		}
	}

	t.Run("a run with no directory is marked with its tree", func(t *testing.T) {
		w := newSweepWorld(t).noticed()
		m := w.addTree(3, 8*sweepDay).Members
		w.dropDir(m[1].ID)
		w.sweep()
		assert.Equal(t, []string{mark(m[0].ID), remove(m[0].ID), remove(m[2].ID)}, w.trace)
		assert.NotNil(t, w.member(m[1].ID).ExpiredAt)
	})

	t.Run("a directory whose tree is not returned is left alone", func(t *testing.T) {
		w := newSweepWorld(t).noticed()
		w.addTree(1, 8*sweepDay)
		w.onTrees = func(int) { w.trees = nil }
		w.sweep()
		assert.Empty(t, w.trace)
	})
}

func TestWorkspaceSweeperNotice(t *testing.T) {
	t.Run("the first sweep with candidates only announces", func(t *testing.T) {
		w := newSweepWorld(t)
		tree := w.addTree(2, 8*sweepDay)
		tree.Members[1].WorkflowName = "ARB-fix"
		tree.Members[1].UpdatedAt = time.Date(2026, 11, 2, 23, 0, 0, 0, time.UTC)
		w.dirs[tree.Members[0].ID].bytes = 3_000_000_000
		w.dirs[tree.Members[1].ID].bytes = 400_000_000
		w.addTree(1, time.Hour) // not counted

		w.sweep()

		assert.Empty(t, w.trace)
		assert.Equal(t, &instance.ExpiryNotice{NoticedAt: sweepStart, RetentionDays: 7}, w.notice)
		require.Len(t, w.alerts, 1)
		n := w.alerts[0]
		assert.NotEqual(t, uuid.Nil, n.ID)
		assert.Equal(t, uuid.Nil, n.InstanceID)
		assert.Equal(t, sweepStart, n.CreatedAt)
		assert.Equal(t, notification.TypeWorkspacesExpiring, n.Type)
		assert.Equal(t, "Workspace cleanup", n.WorkflowName)
		assert.Equal(t, "2 workspaces of ended runs (3.4 GB) will be deleted from 2026-12-27 14:00 UTC. "+
			"Oldest: ARB-fix, run "+tree.Members[1].ID.String()[:8]+", last changed 2026-11-02. "+
			"A workspace is deleted 7 days after its run last changed. "+
			"Set workspace.retentiondays to change this; 0 turns it off.", n.Message)
		assert.Equal(t, w.alerts, w.notified)
	})

	t.Run("singular, megabytes and UTC", func(t *testing.T) {
		w := newSweepWorld(t)
		w.days = 1
		w.now = sweepStart.In(time.FixedZone("west", -8*3600))
		id := w.addTree(1, 2*sweepDay).Members[0].ID
		w.dirs[id].bytes = 12_340_000
		w.sweep()
		require.Len(t, w.alerts, 1)
		assert.Equal(t, "1 workspace of an ended run (12.3 MB) will be deleted from 2026-12-27 14:00 UTC. "+
			"Oldest: wf, run "+id.String()[:8]+", last changed 2026-12-22. "+
			"A workspace is deleted 1 day after its run last changed. "+
			"Set workspace.retentiondays to change this; 0 turns it off.", w.alerts[0].Message)
	})

	t.Run("sizes just under 1 GB round to GB", func(t *testing.T) {
		w := newSweepWorld(t)
		w.dirs[w.addTree(1, 8*sweepDay).Members[0].ID].bytes = 999_999_999
		w.sweep()
		require.Len(t, w.alerts, 1)
		assert.Contains(t, w.alerts[0].Message, "(1.0 GB)")
	})

	t.Run("marked leftovers are counted and can be the oldest", func(t *testing.T) {
		w := newSweepWorld(t)
		w.addTree(1, 8*sweepDay)
		left := &w.addTree(1, 40*sweepDay).Members[0]
		at := w.now.Add(-sweepDay)
		left.ExpiredAt = &at
		w.sweep()
		assert.Empty(t, w.trace)
		require.Len(t, w.alerts, 1)
		assert.Contains(t, w.alerts[0].Message, "2 workspaces")
		assert.Contains(t, w.alerts[0].Message, "run "+left.ID.String()[:8])
	})

	t.Run("an unreadable size is counted and logged, and does not block the notice", func(t *testing.T) {
		w := newSweepWorld(t)
		m := w.addTree(2, 8*sweepDay).Members
		w.dirs[m[0].ID].statErr = fs.ErrPermission
		w.sweep()
		require.Len(t, w.alerts, 1)
		assert.Contains(t, w.alerts[0].Message, "2 workspaces of ended runs (0.0 MB)")
		assert.Contains(t, w.log.String(), m[0].ID.String())
		assert.Contains(t, w.log.String(), "permission denied")
	})

	t.Run("quiet weeks do not start the clock", func(t *testing.T) {
		w := newSweepWorld(t)
		s := w.sweeper()
		for range 5 {
			require.NoError(t, s.Sweep(context.Background()))
			assert.Nil(t, w.notice)
			w.now = w.now.Add(7 * sweepDay)
		}
		w.addTree(1, 8*sweepDay)
		first := w.now
		require.NoError(t, s.Sweep(context.Background()))
		require.NotNil(t, w.notice)
		w.now = first.Add(71*time.Hour + 59*time.Minute)
		require.NoError(t, s.Sweep(context.Background()))
		assert.Empty(t, w.trace)
		w.now = first.Add(72 * time.Hour)
		require.NoError(t, s.Sweep(context.Background()))
		assert.Empty(t, w.dirs)
	})

	t.Run("waits 72h across restarts, without repeating itself", func(t *testing.T) {
		w := newSweepWorld(t)
		w.addTree(1, 8*sweepDay)
		w.sweep()
		for _, wait := range []time.Duration{time.Hour, 48 * time.Hour, 71*time.Hour + 59*time.Minute} {
			w.now = sweepStart.Add(wait)
			w.sweep() // a newly built sweeper each time
		}
		assert.Empty(t, w.trace)
		w.now = sweepStart.Add(72 * time.Hour)
		w.sweep()
		assert.Empty(t, w.dirs)
		assert.Len(t, w.alerts, 1)
		assert.Len(t, w.notified, 1)
	})

	t.Run("a clock set back before the notice deletes nothing", func(t *testing.T) {
		w := newSweepWorld(t)
		w.addTree(1, 60*sweepDay)
		w.notice = &instance.ExpiryNotice{NoticedAt: w.now.Add(time.Hour), RetentionDays: 7}
		w.sweep()
		assert.Empty(t, w.trace)
		assert.Empty(t, w.alerts)
	})

	t.Run("a failed save counts as not announced", func(t *testing.T) {
		w := newSweepWorld(t)
		w.addTree(1, 8*sweepDay)
		w.saveErr = errors.New("disk full")
		s := w.sweeper()
		require.ErrorIs(t, s.Sweep(context.Background()), w.saveErr)
		assert.Empty(t, w.trace)
		assert.Empty(t, w.notified)
		w.saveErr = nil
		w.now = w.now.Add(100 * time.Hour)
		require.NoError(t, s.Sweep(context.Background()))
		assert.Empty(t, w.trace)
		assert.Len(t, w.notified, 1)
	})

	t.Run("an unreadable notice deletes and announces nothing", func(t *testing.T) {
		w := newSweepWorld(t).noticed()
		w.addTree(1, 8*sweepDay)
		w.getErr = errors.New("locked")
		require.ErrorIs(t, w.sweeper().Sweep(context.Background()), w.getErr)
		assert.Empty(t, w.trace)
		assert.Empty(t, w.alerts)
	})
}

func TestWorkspaceSweeperSettingChanges(t *testing.T) {
	t.Run("a shorter limit needs a new notice and a new wait", func(t *testing.T) {
		w := newSweepWorld(t).noticed()
		w.addTree(1, 8*sweepDay)
		w.days = 5
		w.sweep()
		assert.Empty(t, w.trace)
		assert.Equal(t, &instance.ExpiryNotice{NoticedAt: sweepStart, RetentionDays: 5}, w.notice)
		w.now = sweepStart.Add(71 * time.Hour)
		w.sweep()
		assert.Empty(t, w.trace)
		w.now = sweepStart.Add(72 * time.Hour)
		w.sweep()
		assert.Empty(t, w.dirs)
		assert.Len(t, w.alerts, 1)
	})

	for name, age := range map[string]time.Duration{"with candidates": 60 * sweepDay, "with nothing to remove": 12 * sweepDay} {
		t.Run("a longer limit keeps the notice; a later cut needs a new one, "+name, func(t *testing.T) {
			w := newSweepWorld(t).noticed()
			w.addTree(1, age)
			noticedAt := w.notice.NoticedAt
			w.days = 30
			w.sweep()
			assert.Empty(t, w.alerts)
			assert.Equal(t, &instance.ExpiryNotice{NoticedAt: noticedAt, RetentionDays: 30}, w.notice)

			w.trace = nil
			w.addTree(1, 12*sweepDay)
			w.days = 10
			w.sweep()
			assert.Empty(t, w.trace)
			assert.Len(t, w.alerts, 1)
			assert.Equal(t, &instance.ExpiryNotice{NoticedAt: sweepStart, RetentionDays: 10}, w.notice)
		})
	}

	t.Run("a longer limit is recorded even with no directories at all", func(t *testing.T) {
		w := newSweepWorld(t).noticed()
		w.days = 30
		w.sweep()
		assert.Equal(t, 30, w.notice.RetentionDays)
	})

	t.Run("a longer limit that cannot be recorded deletes nothing", func(t *testing.T) {
		w := newSweepWorld(t).noticed()
		w.addTree(1, 60*sweepDay)
		w.days = 30
		w.daysErr = errors.New("locked")
		require.ErrorIs(t, w.sweeper().Sweep(context.Background()), w.daysErr)
		assert.Empty(t, w.trace)
	})

	t.Run("0 clears the notice and does nothing else", func(t *testing.T) {
		w := newSweepWorld(t).noticed()
		w.addTree(1, 60*sweepDay)
		w.days = 0
		w.sweep()
		assert.Nil(t, w.notice)
		assert.Equal(t, 1, w.cleared)
		assert.Zero(t, w.calls)

		w.days = 7
		w.sweep()
		assert.Empty(t, w.trace, "turning expiry on again needs a new notice")
		assert.Len(t, w.alerts, 1)
	})

	t.Run("a failure to clear is returned", func(t *testing.T) {
		w := newSweepWorld(t)
		w.days, w.clearErr = 0, errors.New("locked")
		require.ErrorIs(t, w.sweeper().Sweep(context.Background()), w.clearErr)
	})
}

func TestWorkspaceSweeperOrderAndRaces(t *testing.T) {
	t.Run("the whole tree is marked once, then removed ancestors first", func(t *testing.T) {
		w := newSweepWorld(t).noticed()
		m := w.addTree(3, 8*sweepDay).Members
		slices.Reverse(w.order) // the disk's order must not matter
		w.onRemove = func(uuid.UUID) {
			for _, member := range m {
				assert.NotNil(t, w.member(member.ID).ExpiredAt, "marked before the first removal")
			}
		}
		w.sweep()
		assert.Equal(t, []string{mark(m[0].ID), remove(m[0].ID), remove(m[1].ID), remove(m[2].ID)}, w.trace)
		assert.Equal(t, 1, w.treeCalls, "no tree is loaded again")
	})

	for name, spoil := range map[string]func(*sweepWorld, uuid.UUID){
		"refused": func(w *sweepWorld, id uuid.UUID) { w.refuse[id] = true },
		"live":    func(w *sweepWorld, id uuid.UUID) { w.onExpire = func(uuid.UUID) { w.refuse[id] = true } },
	} {
		t.Run("a tree with a "+name+" member loses nothing, and no other tree is stopped", func(t *testing.T) {
			w := newSweepWorld(t).noticed()
			m := w.addTree(3, 8*sweepDay).Members
			other := w.addTree(1, 8*sweepDay).Members[0].ID
			spoil(w, m[1].ID)
			w.sweep()
			assert.Contains(t, w.dirs, m[0].ID)
			assert.Contains(t, w.dirs, m[1].ID)
			assert.Contains(t, w.dirs, m[2].ID)
			if name == "refused" {
				assert.NotContains(t, w.dirs, other)
			}
		})
	}

	t.Run("a failed mark removes nothing of that tree, is returned, and stops no other", func(t *testing.T) {
		w := newSweepWorld(t).noticed()
		m := w.addTree(3, 8*sweepDay).Members
		other := w.addTree(1, 8*sweepDay).Members[0].ID
		boom := errors.New("locked")
		w.expireErr[m[1].ID] = boom
		require.ErrorIs(t, w.sweeper().Sweep(context.Background()), boom)
		assert.Equal(t, []string{mark(m[0].ID), mark(other), remove(other)}, w.trace)
	})

	t.Run("live runs are read again before each tree", func(t *testing.T) {
		w := newSweepWorld(t).noticed()
		first := w.addTree(1, 8*sweepDay).Members[0].ID
		m := w.addTree(2, 8*sweepDay).Members
		w.onRemove = func(uuid.UUID) { w.live[m[1].ID] = true }
		w.sweep()
		assert.Equal(t, []string{mark(first), remove(first), mark(m[0].ID)}, w.trace)
		assert.Nil(t, w.member(m[0].ID).ExpiredAt)
	})

	leftover := func(t *testing.T) *sweepWorld {
		w := newSweepWorld(t).noticed()
		w.addTree(1, 8*sweepDay).Members[0].ExpiredAt = &sweepStart
		return w
	}

	t.Run("a leftover whose tree cannot be loaded again is skipped and reported", func(t *testing.T) {
		w := leftover(t)
		boom := errors.New("locked")
		w.onTrees = func(call int) {
			if call == 2 {
				w.treesErr = boom
			}
		}
		require.ErrorIs(t, w.sweeper().Sweep(context.Background()), boom)
		assert.Empty(t, w.trace)
	})

	t.Run("a leftover whose tree is gone when loaded again is skipped", func(t *testing.T) {
		w := leftover(t)
		w.onTrees = func(call int) {
			if call == 2 {
				w.trees = nil
			}
		}
		w.sweep()
		assert.Empty(t, w.trace)
	})
}

// removals returns the removals in trace.
func removals(trace []string) []string {
	var out []string
	for _, step := range trace {
		if strings.HasPrefix(step, "remove ") {
			out = append(out, step)
		}
	}
	return out
}

func TestWorkspaceSweeperCrashRecovery(t *testing.T) {
	setup := func(t *testing.T) (*sweepWorld, *instance.RunTree) {
		w := newSweepWorld(t).noticed()
		tree := w.addTree(3, 8*sweepDay)
		w.dropDir(tree.Members[0].ID)
		at := w.now.Add(-time.Hour)
		tree.Members[1].ExpiredAt = &at
		return w, tree
	}

	t.Run("a marked directory is removed without another mark, and its tree goes on", func(t *testing.T) {
		w, tree := setup(t)
		m := tree.Members
		w.sweep()
		assert.Equal(t, []string{remove(m[1].ID), mark(m[2].ID), remove(m[2].ID)}, w.trace)
	})

	t.Run("it has no age requirement", func(t *testing.T) {
		w, tree := setup(t)
		tree.Members[2].UpdatedAt = w.now
		w.sweep()
		assert.Equal(t, []string{remove(tree.Members[1].ID)}, w.trace)
	})

	t.Run("it waits for the notice too", func(t *testing.T) {
		w, _ := setup(t)
		w.notice.NoticedAt = w.now.Add(-71 * time.Hour)
		w.sweep()
		assert.Empty(t, w.trace)
	})

	for name, spoil := range map[string]func(*sweepWorld, *instance.RunTree){
		"it is live":             func(w *sweepWorld, tr *instance.RunTree) { w.live[tr.Members[1].ID] = true },
		"an ancestor is live":    func(w *sweepWorld, tr *instance.RunTree) { w.live[tr.Members[0].ID] = true },
		"an ancestor is active":  func(_ *sweepWorld, tr *instance.RunTree) { tr.Members[0].State = instance.StateRunning },
		"a descendant is paused": func(_ *sweepWorld, tr *instance.RunTree) { tr.Members[2].State = instance.StatePaused },
		"its tree is held":       func(_ *sweepWorld, tr *instance.RunTree) { tr.Held = true },
		"its mark is gone": func(w *sweepWorld, tr *instance.RunTree) {
			tr.Members[1].ExpiredAt, tr.Members[1].UpdatedAt = nil, w.now
		},
		"its tree is no longer had": func(w *sweepWorld, _ *instance.RunTree) { w.trees = nil },
	} {
		t.Run("it stays while "+name, func(t *testing.T) {
			w, tree := setup(t)
			spoil(w, tree)
			w.sweep()
			assert.Empty(t, removals(w.trace))
		})
		t.Run("it stays when, after the first load, "+name, func(t *testing.T) {
			w, tree := setup(t)
			w.onStats = func(uuid.UUID) { spoil(w, tree) }
			w.sweep()
			assert.Empty(t, removals(w.trace))
		})
	}
}

// An older binary ignores the mark: it can retry a marked run, which then gets a
// new workspace. After an upgrade that directory is not a leftover.
func TestWorkspaceSweeperMarkedRunReopened(t *testing.T) {
	// setup has a marked root, last changed changedAgo and marked markedAgo, and
	// an unmarked child without a directory.
	setup := func(t *testing.T, changedAgo, markedAgo time.Duration) (*sweepWorld, []instance.RunTreeMember) {
		w := newSweepWorld(t).noticed()
		m := w.addTree(2, 30*sweepDay).Members
		w.dropDir(m[1].ID)
		at := w.now.Add(-markedAgo)
		m[0].UpdatedAt, m[0].ExpiredAt = w.now.Add(-changedAgo), &at
		return w, m
	}

	t.Run("changed after the mark and recent: stays, and is not announced", func(t *testing.T) {
		w, _ := setup(t, 7*sweepDay-time.Second, 10*sweepDay)
		w.sweep()
		assert.Empty(t, w.trace)
		w.notice = nil
		w.sweep()
		assert.Empty(t, w.alerts)
	})

	t.Run("changed after the mark and older than retention: removed without a mark", func(t *testing.T) {
		w, m := setup(t, 7*sweepDay, 10*sweepDay)
		w.sweep()
		assert.Equal(t, []string{remove(m[0].ID)}, w.trace)
	})

	t.Run("changed after the mark, and another run of its tree is recent: stays", func(t *testing.T) {
		w, m := setup(t, 8*sweepDay, 10*sweepDay)
		m[1].UpdatedAt = w.now.Add(-time.Hour)
		w.sweep()
		assert.Empty(t, w.trace)
	})

	t.Run("changed after the mark and older than retention: waits for the notice", func(t *testing.T) {
		w, _ := setup(t, 8*sweepDay, 10*sweepDay)
		w.notice = nil
		w.sweep()
		assert.Empty(t, w.trace)
		assert.Len(t, w.alerts, 1)
	})

	t.Run("unchanged since the mark, to the instant: removed whatever its age", func(t *testing.T) {
		w, m := setup(t, time.Hour, time.Hour)
		w.sweep()
		assert.Equal(t, []string{remove(m[0].ID)}, w.trace)
	})

	t.Run("changed between the first load and the removal: stays", func(t *testing.T) {
		w, m := setup(t, 8*sweepDay, sweepDay)
		w.onStats = func(uuid.UUID) { m[0].UpdatedAt = w.now }
		w.sweep()
		assert.Empty(t, w.trace)
	})

	t.Run("older than retention, then its tree changes before the removal: stays", func(t *testing.T) {
		w, m := setup(t, 8*sweepDay, 10*sweepDay)
		w.onStats = func(uuid.UUID) { m[1].UpdatedAt = w.now }
		w.sweep()
		assert.Empty(t, w.trace)
	})
}

func TestWorkspaceSweeperErrors(t *testing.T) {
	t.Run("a failed removal is returned, the rest go on, the next sweep retries it", func(t *testing.T) {
		w := newSweepWorld(t).noticed()
		m := w.addTree(2, 8*sweepDay).Members
		other := w.addTree(1, 8*sweepDay).Members[0].ID
		boom := syscall.EBUSY
		w.dirs[m[0].ID].removeErr = boom
		s := w.sweeper()
		err := s.Sweep(context.Background())
		require.ErrorIs(t, err, boom)
		assert.Contains(t, err.Error(), m[0].ID.String())
		assert.NotContains(t, w.dirs, m[1].ID)
		assert.NotContains(t, w.dirs, other)

		w.trace, w.dirs[m[0].ID].removeErr = nil, nil
		require.NoError(t, s.Sweep(context.Background()))
		assert.Equal(t, []string{remove(m[0].ID)}, w.trace)
	})

	t.Run("a failed leftover removal does not stop the rest", func(t *testing.T) {
		w := newSweepWorld(t).noticed()
		left := &w.addTree(1, 8*sweepDay).Members[0]
		left.ExpiredAt = &sweepStart
		other := w.addTree(1, 8*sweepDay).Members[0].ID
		boom := syscall.EBUSY
		w.dirs[left.ID].removeErr = boom
		require.ErrorIs(t, w.sweeper().Sweep(context.Background()), boom)
		assert.NotContains(t, w.dirs, other)
	})

	for name, fail := range map[string]func(*sweepWorld, error){
		"inventory": func(w *sweepWorld, err error) { w.listErr = err },
		"id lookup": func(w *sweepWorld, err error) { w.knownErr = err },
		"tree":      func(w *sweepWorld, err error) { w.treesErr = err },
	} {
		t.Run("a failed "+name+" lookup deletes and announces nothing", func(t *testing.T) {
			for _, noticed := range []bool{true, false} {
				w := newSweepWorld(t)
				if noticed {
					w.noticed()
				}
				w.addTree(1, 8*sweepDay)
				var boom error = syscall.EIO // the inventory keeps only the class
				fail(w, boom)
				require.ErrorIs(t, w.sweeper().Sweep(context.Background()), boom)
				assert.Empty(t, w.trace)
				assert.Empty(t, w.alerts)
				assert.NotContains(t, w.log.String(), "no run")
			}
		})
	}

	t.Run("an unreadable size does not block the removal", func(t *testing.T) {
		w := newSweepWorld(t).noticed()
		id := w.addTree(1, 8*sweepDay).Members[0].ID
		w.dirs[id].statErr = fs.ErrPermission
		w.sweep()
		assert.Empty(t, w.dirs)
		assert.Contains(t, w.log.String(), "permission denied")
	})
}

// Names inside a workspace can be sensitive: neither the log nor the returned
// error carries the path a filesystem error holds.
func TestWorkspaceSweeperErrorsCarryNoPaths(t *testing.T) {
	const secret = "/srv/workspaces/instances/x/sentinel-secret.pem"
	pathErr := func(errno syscall.Errno) error {
		return fmt.Errorf("filesystem: %w", &fs.PathError{Op: "unlinkat", Path: secret, Err: errno})
	}
	w := newSweepWorld(t).noticed()
	id := w.addTree(1, 8*sweepDay).Members[0].ID
	w.dirs[id].statErr = pathErr(syscall.EACCES)
	w.dirs[id].removeErr = pathErr(syscall.ENOTEMPTY)

	err := w.sweeper().Sweep(context.Background())
	require.ErrorIs(t, err, syscall.ENOTEMPTY)
	assert.Contains(t, err.Error(), id.String())
	assert.Contains(t, err.Error(), "remove the workspace")
	assert.Contains(t, w.log.String(), "permission denied")
	assert.NotContains(t, err.Error()+w.log.String(), "sentinel-secret")

	w.dirs[id].removeErr = errors.New("cannot delete " + secret)
	err = w.sweeper().Sweep(context.Background())
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "sentinel-secret")

	w.listErr = pathErr(syscall.EIO)
	err = w.sweeper().Sweep(context.Background())
	require.ErrorIs(t, err, syscall.EIO)
	assert.NotContains(t, err.Error(), "sentinel-secret")
}

func TestWorkspaceSweeperHold(t *testing.T) {
	t.Run("held at the start: nothing is called", func(t *testing.T) {
		w := newSweepWorld(t).noticed()
		w.addTree(1, 8*sweepDay)
		w.held = true
		w.sweep()
		assert.Zero(t, w.calls)
	})

	t.Run("raised partway: no further run is marked or removed", func(t *testing.T) {
		w := newSweepWorld(t).noticed()
		first := w.addTree(2, 8*sweepDay).Members[0].ID
		w.addTree(1, 8*sweepDay)
		w.onRemove = func(uuid.UUID) { w.held = true }
		w.sweep()
		assert.Equal(t, []string{mark(first), remove(first)}, w.trace)
	})

	t.Run("raised during the first removal: every member is already marked", func(t *testing.T) {
		w := newSweepWorld(t).noticed()
		m := w.addTree(3, 8*sweepDay).Members
		w.onRemove = func(uuid.UUID) {
			assert.True(t, w.activity.Active(), "the removal in flight is visible to the report")
			w.held = true
		}
		w.sweep()
		assert.Equal(t, []string{mark(m[0].ID), remove(m[0].ID)}, w.trace)
		for _, member := range m {
			assert.NotNil(t, w.member(member.ID).ExpiredAt)
		}
		assert.False(t, w.activity.Active())

		w.held, w.onRemove, w.trace = false, nil, nil
		w.sweep()
		assert.Equal(t, []string{remove(m[1].ID), remove(m[2].ID)}, w.trace, "the next sweep finishes")
	})

	t.Run("the mark and a leftover removal are visible while in flight", func(t *testing.T) {
		w := newSweepWorld(t).noticed()
		w.addTree(1, 8*sweepDay).Members[0].ExpiredAt = &sweepStart
		w.addTree(1, 8*sweepDay)
		seen := 0
		active := func(uuid.UUID) {
			assert.True(t, w.activity.Active())
			seen++
		}
		w.onRemove, w.onExpire = active, active
		w.sweep()
		assert.Equal(t, 3, seen)
		assert.False(t, w.activity.Active())
	})

	t.Run("raised during the leftovers: no further run is marked or removed", func(t *testing.T) {
		w := newSweepWorld(t).noticed()
		m := w.addTree(3, 8*sweepDay).Members
		m[0].ExpiredAt, m[1].ExpiredAt = &sweepStart, &sweepStart
		w.onRemove = func(uuid.UUID) { w.held = true }
		w.sweep()
		assert.Equal(t, []string{remove(m[0].ID)}, w.trace)
	})

	t.Run("raised while a size is read: that run is not marked", func(t *testing.T) {
		w := newSweepWorld(t).noticed()
		w.addTree(1, 8*sweepDay)
		w.onStats = func(uuid.UUID) { w.held = true }
		w.sweep()
		assert.Empty(t, removals(w.trace))
		assert.False(t, w.activity.Active())
	})

	t.Run("raised while the notice is measured: it waits for the next sweep", func(t *testing.T) {
		w := newSweepWorld(t)
		w.addTree(1, 8*sweepDay)
		w.onStats = func(uuid.UUID) { w.held = true }
		w.sweep()
		assert.Nil(t, w.notice)
		assert.Empty(t, w.notified)
	})
}

func TestWorkspaceSweeperUnmatched(t *testing.T) {
	reports := func(w *sweepWorld) int { return strings.Count(w.log.String(), "belong to no run") }

	t.Run("reported with count and size, and again only when either changes", func(t *testing.T) {
		w := newSweepWorld(t).noticed()
		a, b := uuid.New(), uuid.New()
		w.addDir(a, 100)
		w.addDir(b, 20).modTime = w.now.Add(-engine.UnmatchedWorkspaceGrace)
		s := w.sweeper()
		sweep := func() { require.NoError(t, s.Sweep(context.Background())) }

		sweep()
		require.Equal(t, 1, reports(w))
		assert.Contains(t, w.log.String(), "count=2")
		assert.Contains(t, w.log.String(), "bytes=120")
		sweep()
		assert.Equal(t, 1, reports(w))
		w.dirs[a].bytes = 101
		sweep()
		assert.Equal(t, 2, reports(w))
		w.addDir(uuid.New(), 0)
		sweep()
		assert.Equal(t, 3, reports(w))
		assert.Empty(t, w.trace)
	})

	t.Run("an unreadable size is counted, not repeated", func(t *testing.T) {
		w := newSweepWorld(t)
		w.addDir(uuid.New(), 5).statErr = fs.ErrPermission
		s := w.sweeper()
		require.NoError(t, s.Sweep(context.Background()))
		logged := w.log.String()
		assert.Contains(t, logged, "count=1")
		require.NoError(t, s.Sweep(context.Background()))
		assert.Equal(t, logged, w.log.String())
	})

	t.Run("younger and reserved directories are not reported", func(t *testing.T) {
		w := newSweepWorld(t).noticed()
		w.addDir(uuid.New(), 1).modTime = w.now.Add(-engine.UnmatchedWorkspaceGrace + time.Second)
		id := uuid.New()
		w.addDir(id, 1)
		w.reserved[id] = true
		w.sweep()
		assert.Zero(t, reports(w))
		assert.Empty(t, w.trace)
	})

	t.Run("an empty database over a full folder removes and announces nothing", func(t *testing.T) {
		w := newSweepWorld(t)
		for range 5 {
			w.addDir(uuid.New(), 10)
		}
		w.sweep()
		w.noticed().sweep()
		assert.Len(t, w.dirs, 5)
		assert.Empty(t, w.trace)
		assert.Empty(t, w.alerts)
	})

	t.Run("ignored entries are counted once each and never named", func(t *testing.T) {
		w := newSweepWorld(t)
		w.ignored = []string{"sentinel-secret-a"}
		s := w.sweeper()
		require.NoError(t, s.Sweep(context.Background()))
		require.NoError(t, s.Sweep(context.Background()))
		w.ignored = append(w.ignored, "sentinel-secret-b", "sentinel-secret-c")
		require.NoError(t, s.Sweep(context.Background()))
		out := w.log.String()
		assert.Equal(t, 2, strings.Count(out, "not a run's directory"))
		assert.Contains(t, out, "count=1")
		assert.Contains(t, out, "count=2")
		assert.NotContains(t, out, "sentinel-secret")
	})

	t.Run("a hold raised while measuring starts no other walk and reports nothing", func(t *testing.T) {
		w := newSweepWorld(t)
		w.addDir(uuid.New(), 1)
		w.addDir(uuid.New(), 2)
		walks := 0
		w.onStats = func(uuid.UUID) { walks++; w.held = true }
		s := w.sweeper()
		require.NoError(t, s.Sweep(context.Background()))
		assert.Equal(t, 1, walks)
		assert.Zero(t, reports(w))

		w.held, w.onStats = false, nil
		require.NoError(t, s.Sweep(context.Background()))
		assert.Equal(t, 1, reports(w))
		assert.Contains(t, w.log.String(), "count=2")
	})
}

func TestWorkspaceSweeperCancellation(t *testing.T) {
	t.Run("stops before the next run", func(t *testing.T) {
		w := newSweepWorld(t).noticed()
		first := w.addTree(2, 8*sweepDay).Members[0].ID
		w.addTree(1, 8*sweepDay)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		w.onRemove = func(uuid.UUID) { cancel() }
		require.ErrorIs(t, w.sweeper().Sweep(ctx), context.Canceled)
		assert.Equal(t, []string{mark(first), remove(first)}, w.trace)
	})

	t.Run("while measuring saves no notice", func(t *testing.T) {
		w := newSweepWorld(t)
		w.addTree(2, 8*sweepDay)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		w.onStats = func(uuid.UUID) { cancel() }
		require.ErrorIs(t, w.sweeper().Sweep(ctx), context.Canceled)
		assert.Nil(t, w.notice)
	})
}

func TestWorkspaceSweeperLogsRemovals(t *testing.T) {
	w := newSweepWorld(t).noticed()
	m := w.addTree(2, 8*sweepDay).Members
	w.dirs[m[1].ID].bytes = 234
	w.sweep()
	out := w.log.String()
	for _, want := range []string{m[0].ID.String(), "bytes=1000", m[1].ID.String(), "bytes=234", "age=192h0m0s", "count=2", "bytes=1234"} {
		assert.Contains(t, out, want)
	}

	w.log.Reset()
	w.sweep()
	assert.Empty(t, w.log.String(), "a sweep that removed nothing logs no total")
}
