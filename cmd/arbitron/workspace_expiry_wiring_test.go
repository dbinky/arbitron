package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	adapthttp "github.com/arbitron/arbitron/adapter/http"
	adaptsqlite "github.com/arbitron/arbitron/adapter/sqlite"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/notification"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const workspaceExpiryDay = 24 * time.Hour

// workspaceExpiryHost is one server's files. Everything a stack resolves,
// including its home folder, is under the test's own temporary folders.
type workspaceExpiryHost struct {
	root, workspaceDir, dbPath, logPath, flagPath, configPath string
}

// newWorkspaceExpiryHost writes the config. An empty retention leaves
// workspace.retentiondays out, so the default applies.
func newWorkspaceExpiryHost(t *testing.T, retention string) workspaceExpiryHost {
	t.Helper()
	pinSinkRootEnv(t)
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	h := workspaceExpiryHost{
		root:         root,
		workspaceDir: filepath.Join(root, "workspaces"),
		dbPath:       filepath.Join(root, "arbitron.db"),
		logPath:      filepath.Join(root, "arbitron.log"),
		flagPath:     filepath.Join(root, "maintenance-hold"),
		configPath:   filepath.Join(root, "config.yaml"),
	}
	require.NoError(t, os.MkdirAll(h.workspaceDir, 0o700))
	workspace := "workspace:\n  path: " + yamlQuote(h.workspaceDir) + "\n"
	if retention != "" {
		workspace += "  retentiondays: " + retention + "\n"
	}
	cfg := "server:\n  host: \"127.0.0.1\"\n  port: 0\n" +
		"auth:\n  mode: \"local\"\n" +
		"database:\n  path: " + yamlQuote(h.dbPath) + "\n" + workspace +
		"notifications:\n  teams:\n    enabled: false\n" +
		"samples:\n  seed: false\n  sourcedir: \"\"\n" +
		"logging:\n  level: \"info\"\n  file: " + yamlQuote(h.logPath) + "\n" +
		"queue:\n  globalcap: 5\n  perusercap: 5\n  holdflagpath: " + yamlQuote(h.flagPath) + "\n"
	require.NoError(t, os.WriteFile(h.configPath, []byte(cfg), 0o600))

	writeWorkflow(t, h.workspaceDir, "hold-fail", maintenanceHoldFailWorkflow)
	writeMaintenanceHoldFile(t, h.workspaceDir, "hold-fail", "fail.sh", "exit 1\n")
	return h
}

// build constructs a stack without starting it.
func (h workspaceExpiryHost) build(t *testing.T, deps ModelDependencies) *domainStack {
	t.Helper()
	ds, err := initDomainWithModelDependencies(context.Background(), h.configPath, deps)
	require.NoError(t, err)
	t.Cleanup(func() { ds.Close(context.Background()) })
	require.Equal(t, h.workspaceDir, ds.cfg.Workspace.Path)
	require.Equal(t, h.dbPath, ds.cfg.Database.Path)
	require.Equal(t, h.flagPath, ds.cfg.Queue.HoldFlagPath)
	ds.disableAutomaticDiscovery()
	return ds
}

// start boots a stack as serve does: its workspace sweep runs.
func (h workspaceExpiryHost) start(t *testing.T) *domainStack {
	t.Helper()
	ds := h.build(t, offlineModelDependencies())
	require.NoError(t, ds.Start(context.Background()))
	return ds
}

// startWithoutSweep boots a stack whose sweeper only the test calls.
func (h workspaceExpiryHost) startWithoutSweep(t *testing.T, deps ModelDependencies) *domainStack {
	t.Helper()
	ds := h.build(t, deps)
	ds.disableWorkspaceExpiry()
	require.NoError(t, ds.Start(context.Background()))
	return ds
}

func (h workspaceExpiryHost) keptFile(id uuid.UUID) string {
	return filepath.Join(h.workspaceDir, "instances", id.String(), "kept.txt")
}

// oldFailedRun runs a workflow to failure on its own stack, leaves a file in
// its workspace and dates its last change 8 days back.
func (h workspaceExpiryHost) oldFailedRun(t *testing.T) uuid.UUID {
	t.Helper()
	ds := h.startWithoutSweep(t, offlineModelDependencies())
	defer ds.Close(context.Background())
	return h.oldFailedRunOn(t, ds)
}

func (h workspaceExpiryHost) oldFailedRunOn(t *testing.T, ds *domainStack) uuid.UUID {
	t.Helper()
	id, _, err := ds.eng.Trigger(adminCtxForLocalUser(t, ds), "hold-fail", map[string]any{}, "normal")
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		return maintenanceHoldRow(t, ds, id).State == instance.StateFailed && !workspaceExpiryHasWalker(ds, id)
	}, 20*time.Second, 25*time.Millisecond)
	require.NoError(t, os.WriteFile(h.keptFile(id), []byte("evidence"), 0o600))
	ageFailedRun(t, ds, id)
	return id
}

func workspaceExpiryHasWalker(ds *domainStack, id uuid.UUID) bool {
	for _, walker := range ds.eng.Walkers() {
		if walker.InstanceID == id {
			return true
		}
	}
	return false
}

// ageFailedRun records id as failed and last changed 8 days ago.
func ageFailedRun(t *testing.T, ds *domainStack, id uuid.UUID) {
	t.Helper()
	at := time.Now().UTC().Add(-8 * workspaceExpiryDay).Format(time.RFC3339)
	res, err := ds.db.Exec(`UPDATE instances SET state = 'failed', updated_at = ? WHERE id = ?`, at, id.String())
	require.NoError(t, err)
	n, err := res.RowsAffected()
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
}

// giveOldNotice records a notice whose wait is over.
func giveOldNotice(t *testing.T, ds *domainStack) {
	t.Helper()
	_, err := ds.db.Exec(`INSERT INTO workspace_expiry_notice (singleton, noticed_at, retention_days) VALUES (1, ?, 7)`,
		time.Now().UTC().Add(-4*workspaceExpiryDay).Format(time.RFC3339))
	require.NoError(t, err)
}

func expiryNotifications(t *testing.T, ds *domainStack) []notification.Notification {
	t.Helper()
	all, err := ds.notifRepo.List(context.Background(), notification.ListFilters{Limit: 200})
	require.NoError(t, err)
	var out []notification.Notification
	for _, n := range all {
		if n.Type == notification.TypeWorkspacesExpiring {
			out = append(out, n)
		}
	}
	return out
}

func storedExpiryNotice(t *testing.T, ds *domainStack) *instance.ExpiryNotice {
	t.Helper()
	notice, err := adaptsqlite.NewWorkspaceRetentionRepo(ds.db).GetExpiryNotice(context.Background())
	require.NoError(t, err)
	return notice
}

// HAPPY — production defaults, end to end: the first pass announces, a restart
// after the wait deletes, and the run then refuses a retry on every surface.
func TestWorkspaceExpiry_AnnouncesThenDeletesAfterTheWait(t *testing.T) {
	h := newWorkspaceExpiryHost(t, "")
	id := h.oldFailedRun(t)

	first := h.start(t)
	require.Eventually(t, func() bool { return len(expiryNotifications(t, first)) == 1 }, 10*time.Second, 25*time.Millisecond,
		"the first pass runs at once and announces")
	assert.Contains(t, expiryNotifications(t, first)[0].Message, id.String()[:8])
	require.Eventually(t, func() bool {
		log, err := os.ReadFile(h.logPath)
		return err == nil && bytes.Contains(log, []byte(notification.TypeWorkspacesExpiring))
	}, 5*time.Second, 25*time.Millisecond, "the external notifier receives the notice")
	assert.FileExists(t, h.keptFile(id), "nothing is deleted before the wait is over")
	assert.Nil(t, maintenanceHoldRow(t, first, id).WorkspaceExpiredAt)
	_, err := first.db.Exec(`UPDATE workspace_expiry_notice SET noticed_at = ?`,
		time.Now().UTC().Add(-4*workspaceExpiryDay).Format(time.RFC3339))
	require.NoError(t, err)
	first.Close(context.Background())

	second := h.start(t)
	dir := filepath.Dir(h.keptFile(id))
	require.Eventually(t, func() bool {
		_, err := os.Stat(dir)
		return errors.Is(err, os.ErrNotExist)
	}, 10*time.Second, 25*time.Millisecond, "the workspace is deleted once the wait is over")
	assert.NotNil(t, maintenanceHoldRow(t, second, id).WorkspaceExpiredAt)
	assert.Len(t, expiryNotifications(t, second), 1, "the notice is given once")

	require.ErrorIs(t, second.eng.Retry(adminCtxForLocalUser(t, second), id, nil), instance.ErrWorkspaceExpired)
	router := adapthttp.NewRouterFromDeps(second.routerDeps(nil, nil, nil, nil))
	status, body := maintenanceHoldDo(t, router, http.MethodPost, "/api/v1/instances/"+id.String()+"/retry", "")
	assert.Equal(t, http.StatusConflict, status)
	assert.Equal(t, "WORKSPACE_EXPIRED", body["code"])
	status, body = maintenanceHoldDo(t, router, http.MethodGet, "/api/v1/instances/"+id.String(), "")
	assert.Equal(t, http.StatusOK, status)
	assert.NotEmpty(t, body["workspaceExpiredAt"])
}

// EDGE — retentiondays 0: the pass runs, which clearing the old notice shows,
// and the workspace stays even though a notice's wait was over.
func TestWorkspaceExpiry_ZeroRetentionKeepsTheWorkspace(t *testing.T) {
	h := newWorkspaceExpiryHost(t, "0")
	id := h.oldFailedRun(t)
	ds := h.build(t, offlineModelDependencies())
	giveOldNotice(t, ds)
	require.NoError(t, ds.Start(context.Background()))

	require.Eventually(t, func() bool { return storedExpiryNotice(t, ds) == nil }, 10*time.Second, 25*time.Millisecond)
	assert.FileExists(t, h.keptFile(id))
	assert.Nil(t, maintenanceHoldRow(t, ds, id).WorkspaceExpiredAt)
	assert.Empty(t, expiryNotifications(t, ds))
}

// recordingSweeper counts passes and fails the first ones listed in errs.
type recordingSweeper struct {
	passes atomic.Int32
	errs   []error
}

func (s *recordingSweeper) Sweep(context.Context) error {
	n := int(s.passes.Add(1))
	if n <= len(s.errs) {
		return s.errs[n-1]
	}
	return nil
}

func shortenWorkspaceSweepInterval(t *testing.T) {
	t.Helper()
	prev := workspaceSweepInterval
	require.Equal(t, time.Hour, prev, "production sweeps hourly")
	workspaceSweepInterval = 10 * time.Millisecond
	t.Cleanup(func() { workspaceSweepInterval = prev })
}

// A started stack sweeps at once and on the interval; an opted-out one never.
func TestWorkspaceExpiry_RunsOnTheIntervalUnlessDisabled(t *testing.T) {
	h := newWorkspaceExpiryHost(t, "")
	shortenWorkspaceSweepInterval(t)

	enabled := h.build(t, offlineModelDependencies())
	on := &recordingSweeper{}
	enabled.workspaceSweeper = on
	require.NoError(t, enabled.Start(context.Background()))
	require.Eventually(t, func() bool { return on.passes.Load() >= 3 }, 10*time.Second, 5*time.Millisecond)
	enabled.Close(context.Background())
	stopped := on.passes.Load()

	disabled := h.build(t, offlineModelDependencies())
	off := &recordingSweeper{}
	disabled.workspaceSweeper = off
	disabled.disableWorkspaceExpiry()
	require.NoError(t, disabled.Start(context.Background()))
	require.Never(t, func() bool { return off.passes.Load() > 0 }, 500*time.Millisecond, 10*time.Millisecond)
	assert.Equal(t, stopped, on.passes.Load(), "Close ended the first stack's loop")
}

// The stdio MCP entrypoint sweeps nothing, on a host where serve would announce.
func TestWorkspaceExpiry_StdioMCPRunsNoSweep(t *testing.T) {
	h := newWorkspaceExpiryHost(t, "")
	id := h.oldFailedRun(t)
	ds, err := startMCPStack(context.Background(), h.configPath, offlineModelDependencies())
	require.NoError(t, err)
	t.Cleanup(func() { ds.Close(context.Background()) })
	require.Never(t, func() bool { return storedExpiryNotice(t, ds) != nil }, time.Second, 25*time.Millisecond)
	assert.Empty(t, expiryNotifications(t, ds))
	assert.FileExists(t, h.keptFile(id))
	ds.Close(context.Background())

	serve := h.start(t)
	require.Eventually(t, func() bool { return storedExpiryNotice(t, serve) != nil }, 10*time.Second, 25*time.Millisecond)
}

// blockedSweeper stands in for a pass inside a directory removal, which cannot
// be cancelled: it ends only when released, then uses the database.
type blockedSweeper struct {
	db       interface{ PingContext(context.Context) error }
	started  chan struct{}
	release  chan struct{}
	once     sync.Once
	storeErr error
}

func (s *blockedSweeper) Sweep(ctx context.Context) error {
	s.once.Do(func() { close(s.started) })
	<-s.release
	s.storeErr = s.db.PingContext(context.WithoutCancel(ctx))
	return nil
}

func TestWorkspaceExpiry_StartDoesNotWaitAndCloseJoinsTheSweep(t *testing.T) {
	h := newWorkspaceExpiryHost(t, "")
	ds := h.build(t, offlineModelDependencies())
	sweeper := &blockedSweeper{db: ds.db, started: make(chan struct{}), release: make(chan struct{})}
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(sweeper.release) }) }
	t.Cleanup(release) // before the stack's own Close, so a failure cannot hang it
	ds.workspaceSweeper = sweeper

	startWithin(t, 20*time.Second, func() error { return ds.Start(context.Background()) })
	select {
	case <-sweeper.started:
	case <-time.After(10 * time.Second):
		t.Fatal("no sweep started")
	}

	closed := make(chan struct{})
	go func() { ds.Close(context.Background()); close(closed) }()
	select {
	case <-closed:
		t.Fatal("Close returned while a sweep was still running")
	case <-time.After(300 * time.Millisecond):
	}
	release()
	select {
	case <-closed:
	case <-time.After(20 * time.Second):
		t.Fatal("Close did not return after the sweep ended")
	}
	assert.NoError(t, sweeper.storeErr, "the database was open until the sweep ended")
	assert.Error(t, ds.db.Ping())
}

// FAILURE — one failed pass is logged and the next one runs.
func TestWorkspaceExpiry_LoopLogsAnErrorAndGoesOn(t *testing.T) {
	var log bytes.Buffer // read only after the loop has ended
	s := &recordingSweeper{errs: []error{errors.New("disk unreadable")}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		sweepWorkspaces(ctx, s, 5*time.Millisecond, slog.New(slog.NewTextHandler(&log, nil)))
	}()
	require.Eventually(t, func() bool { return s.passes.Load() >= 3 }, 5*time.Second, time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the loop did not stop on cancellation")
	}
	assert.Equal(t, 1, bytes.Count(log.Bytes(), []byte("disk unreadable")), log.String())
	assert.Equal(t, 1, bytes.Count(log.Bytes(), []byte("level=ERROR")), log.String())
}

// cancellingSweeper is a pass that shutdown interrupts.
type cancellingSweeper struct{ cancel context.CancelFunc }

func (s cancellingSweeper) Sweep(ctx context.Context) error {
	s.cancel()
	return fmt.Errorf("workspace sweeper: %w", ctx.Err())
}

// EDGE — a pass that shutdown interrupts is not an error, and a loop started
// after cancellation runs none.
func TestWorkspaceExpiry_LoopIsQuietAtShutdown(t *testing.T) {
	var log bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&log, nil))
	ctx, cancel := context.WithCancel(context.Background())
	sweepWorkspaces(ctx, cancellingSweeper{cancel}, time.Hour, logger)
	assert.Empty(t, log.String())

	late := &recordingSweeper{}
	sweepWorkspaces(ctx, late, time.Hour, logger)
	assert.Zero(t, late.passes.Load())
}

// The production sweeper reads the same flag file as the queue.
func TestWorkspaceExpiry_RaisedHoldStopsTheSweep(t *testing.T) {
	ctx := context.Background()
	h := newWorkspaceExpiryHost(t, "")
	ds := h.startWithoutSweep(t, offlineModelDependencies())
	id := h.oldFailedRunOn(t, ds)
	giveOldNotice(t, ds)

	require.NoError(t, os.WriteFile(h.flagPath, []byte("held\n"), 0o600))
	require.NoError(t, ds.workspaceSweeper.Sweep(ctx))
	assert.FileExists(t, h.keptFile(id))
	assert.Nil(t, maintenanceHoldRow(t, ds, id).WorkspaceExpiredAt)

	removeMaintenanceHoldFlag(t, h.flagPath)
	require.NoError(t, ds.workspaceSweeper.Sweep(ctx))
	assert.NoDirExists(t, filepath.Dir(h.keptFile(id)))
}

// A registered walker keeps the workspace of a run recorded as ended. The run
// is already marked expired, so Engine.ExpireWorkspace's own walker check is
// not reached and only LiveRuns can stop the deletion.
func TestWorkspaceExpiry_LiveWalkerKeepsTheWorkspace(t *testing.T) {
	ctx := context.Background()
	h := newWorkspaceExpiryHost(t, "")
	writeWorkflow(t, h.workspaceDir, "hold-wait", maintenanceHoldWaitWorkflow)
	writeMaintenanceHoldFile(t, h.workspaceDir, "hold-wait", "wait.sh", "while [ ! -f release ]; do sleep 0.05; done\nexit 1\n")
	release := func() { writeMaintenanceHoldFile(t, h.workspaceDir, "hold-wait", "release", "released") }

	ds := h.startWithoutSweep(t, offlineModelDependencies())
	t.Cleanup(release)
	id, _, err := ds.eng.Trigger(adminCtxForLocalUser(t, ds), "hold-wait", map[string]any{}, "normal")
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		for _, walker := range ds.eng.Walkers() {
			if walker.InstanceID == id && walker.NodeID == "wait" {
				return true
			}
		}
		return false
	}, 20*time.Second, 25*time.Millisecond)
	require.NoError(t, os.WriteFile(h.keptFile(id), []byte("in use"), 0o600))
	expire := func() {
		ageFailedRun(t, ds, id)
		_, err := ds.db.Exec(`UPDATE instances SET workspace_expired_at = ? WHERE id = ?`, time.Now().UTC().Format(time.RFC3339), id.String())
		require.NoError(t, err)
	}
	expire()
	giveOldNotice(t, ds)

	require.NoError(t, ds.workspaceSweeper.Sweep(ctx))
	require.True(t, workspaceExpiryHasWalker(ds, id), "the walker must outlive the sweep for this to prove anything")
	assert.FileExists(t, h.keptFile(id))

	release()
	require.Eventually(t, func() bool { return !workspaceExpiryHasWalker(ds, id) }, 20*time.Second, 25*time.Millisecond)
	require.FileExists(t, h.keptFile(id))
	expire()
	require.NoError(t, ds.workspaceSweeper.Sweep(ctx))
	assert.NoDirExists(t, filepath.Dir(h.keptFile(id)))
}

// An interactive turn in flight has no walker, so LiveRuns is its only guard.
func TestWorkspaceExpiry_LiveInteractiveTurnKeepsTheWorkspace(t *testing.T) {
	ctx := context.Background()
	h := newWorkspaceExpiryHost(t, "")
	writeWorkflow(t, h.workspaceDir, "hold-turn", maintenanceHoldTurnWorkflow)
	writeMaintenanceHoldFile(t, h.workspaceDir, "hold-turn", "templates/p.md", "hello")
	writeMaintenanceHoldFile(t, h.workspaceDir, "hold-turn", "templates/o.md", "orchestrate")
	transport := newGateProviderTransport()
	deps := offlineModelDependencies()
	deps.ProviderTransport = transport
	ds := h.startWithoutSweep(t, deps)
	t.Cleanup(transport.unlock)
	admin := adminCtxForLocalUser(t, ds)
	require.NoError(t, ds.connSvc.Create(admin, provider.Connection{Name: "hold-conn", Provider: "openrouter", BaseURL: "https://openrouter.example/v1"}, "test-key"))
	_, _, err := ds.profileSvc.Create(admin, provider.Profile{
		Alias: "hold-chat", Kind: provider.ProfileKindChat, ConnectionRef: "hold-conn", Model: "deepseek/deepseek-v4-flash",
	})
	require.NoError(t, err)

	id, _, err := ds.eng.Trigger(admin, "hold-turn", map[string]any{}, "normal")
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		return maintenanceHoldRow(t, ds, id).State == instance.StateWaiting && !workspaceExpiryHasWalker(ds, id)
	}, 20*time.Second, 25*time.Millisecond)
	require.NoError(t, os.WriteFile(h.keptFile(id), []byte("in use"), 0o600))

	sendDone := make(chan error, 1)
	go func() { sendDone <- ds.conversationHandler.HandleMessage(admin, id, "follow-up") }()
	select {
	case <-transport.arrived:
	case <-time.After(10 * time.Second):
		t.Fatal("the turn never reached the provider")
	}
	ageFailedRun(t, ds, id)
	giveOldNotice(t, ds)

	require.NoError(t, ds.workspaceSweeper.Sweep(ctx))
	require.False(t, workspaceExpiryHasWalker(ds, id), "no walker may stand in for the turn")
	assert.FileExists(t, h.keptFile(id))
	assert.Nil(t, maintenanceHoldRow(t, ds, id).WorkspaceExpiredAt)

	transport.unlock()
	select {
	case <-sendDone: // its result is not the point: the run was failed under it
	case <-time.After(10 * time.Second):
		t.Fatal("the turn never returned")
	}
	ageFailedRun(t, ds, id)
	require.NoError(t, ds.workspaceSweeper.Sweep(ctx))
	assert.NoDirExists(t, filepath.Dir(h.keptFile(id)))
}
