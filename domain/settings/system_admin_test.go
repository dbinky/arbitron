package settings_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/domain/config"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/settings"
)

const syntheticWebhook = "https://example.invalid/webhook/SYNTHETIC-0001"

// recordingQueue honours both arguments of UpdateConfig and records the
// context state Evaluate ran with; evalErr is returned from Evaluate.
type recordingQueue struct {
	mu          sync.Mutex
	updates     [][2]int
	evals       int
	evalCtxOK   []bool
	evalErr     error
	evaluated   chan struct{}
	evalRelease <-chan struct{}
}

func newRecordingQueue() *recordingQueue {
	return &recordingQueue{evaluated: make(chan struct{}, 16)}
}

func (q *recordingQueue) UpdateConfig(globalCap, perUserCap int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.updates = append(q.updates, [2]int{globalCap, perUserCap})
}

func (q *recordingQueue) Evaluate(ctx context.Context) error {
	if q.evalRelease != nil {
		<-q.evalRelease
	}
	q.mu.Lock()
	q.evals++
	q.evalCtxOK = append(q.evalCtxOK, ctx.Err() == nil)
	err := q.evalErr
	q.mu.Unlock()
	q.evaluated <- struct{}{}
	return err
}

func (q *recordingQueue) snapshot() (updates [][2]int, evals int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return append([][2]int(nil), q.updates...), q.evals
}

func adminCtx() context.Context {
	return identity.WithIdentity(context.Background(), identity.Identity{UserID: uuid.New(), Username: "admin", Role: identity.RoleAdmin})
}

func userCtx() context.Context {
	return identity.WithIdentity(context.Background(), identity.Identity{UserID: uuid.New(), Username: "user", Role: identity.RoleUser})
}

type adminFixture struct {
	cfg   *config.Config
	store *config.SettingsStore
	queue *recordingQueue
	admin *settings.SystemAdmin
}

func newAdminFixture(globalCap, perUserCap int) adminFixture {
	cfg := &config.Config{Queue: config.QueueConfig{GlobalCap: globalCap, PerUserCap: perUserCap}}
	store := config.NewSettingsStore(&cfg.Notifications.Teams)
	q := newRecordingQueue()
	return adminFixture{cfg: cfg, store: store, queue: q, admin: settings.NewSystemAdmin(store, q, config.NewQueueCapsStore(cfg))}
}

func waitEvaluated(t *testing.T, q *recordingQueue) {
	t.Helper()
	select {
	case <-q.evaluated:
	case <-time.After(5 * time.Second):
		t.Fatal("queue evaluation never ran")
	}
}

func TestSystemAdmin_UpdateQueueConfigWritesSharedConfigAndManager(t *testing.T) {
	f := newAdminFixture(5, 2)
	res, err := f.admin.UpdateQueueConfig(adminCtx(), 3, 1)
	require.NoError(t, err)
	assert.Equal(t, settings.QueueConfigResult{GlobalCap: 3, PerUserCap: 1}, res)
	assert.Equal(t, config.QueueConfig{GlobalCap: 3, PerUserCap: 1}, f.cfg.Queue)
	updates, evals := f.queue.snapshot()
	assert.Equal(t, [][2]int{{3, 1}}, updates)
	assert.Zero(t, evals, "lowering caps frees no slot, so no evaluation")
}

func TestSystemAdmin_PatchKeepsUnsetCap(t *testing.T) {
	f := newAdminFixture(5, 2)
	res, err := f.admin.PatchQueueConfig(adminCtx(), nil, func() *int { v := 4; return &v }())
	require.NoError(t, err)
	assert.Equal(t, settings.QueueConfigResult{GlobalCap: 5, PerUserCap: 4}, res)
	assert.Equal(t, config.QueueConfig{GlobalCap: 5, PerUserCap: 4}, f.cfg.Queue)
}

func TestSystemAdmin_EvaluatesOnlyWhenRaised(t *testing.T) {
	cases := []struct {
		name          string
		fromG, fromP  int
		toG, toP      int
		wantEvaluated bool
	}{
		{"global raised", 5, 2, 6, 2, true},
		{"per-user raised", 5, 2, 5, 3, true},
		{"unchanged", 5, 2, 5, 2, false},
		{"lowered", 5, 2, 4, 1, false},
		// A STORED 0 (unlimited, from config.yaml) is still honoured. The rule
		// compares numerically, so leaving it for a limit counts as raised and
		// evaluates (harmless); the extraction preserves that.
		{"stored unlimited to limited (numeric rule kept)", 0, 0, 3, 3, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newAdminFixture(tc.fromG, tc.fromP)
			_, err := f.admin.UpdateQueueConfig(adminCtx(), tc.toG, tc.toP)
			require.NoError(t, err)
			if tc.wantEvaluated {
				waitEvaluated(t, f.queue)
				return
			}
			require.Never(t, func() bool { _, n := f.queue.snapshot(); return n > 0 }, 150*time.Millisecond, 10*time.Millisecond)
		})
	}
}

func TestSystemAdmin_EvaluationSurvivesRequestCancellation(t *testing.T) {
	f := newAdminFixture(1, 1)
	ctx, cancel := context.WithCancel(adminCtx())
	defer cancel()
	release := make(chan struct{})
	f.queue.evalRelease = release
	returned := make(chan error, 1)
	go func() {
		_, err := f.admin.UpdateQueueConfig(ctx, 10, 10)
		returned <- err
	}()
	select {
	case err := <-returned:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("update waited for evaluation instead of returning asynchronously")
	}
	cancel()
	close(release) // Evaluate cannot inspect its context until after cancellation.
	waitEvaluated(t, f.queue)
	f.queue.mu.Lock()
	defer f.queue.mu.Unlock()
	assert.Equal(t, []bool{true}, f.queue.evalCtxOK, "evaluation runs on a context the request cannot cancel")
}

// lockedBuffer is a goroutine-safe log sink.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestSystemAdmin_EvaluationFailureIsLoggedNotReturned(t *testing.T) {
	logs := &lockedBuffer{}
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	f := newAdminFixture(1, 1)
	f.queue.evalErr = errors.New("synthetic evaluation failure")
	res, err := f.admin.UpdateQueueConfig(adminCtx(), 2, 1)
	require.NoError(t, err, "a post-update evaluation failure is not the caller's error (REST semantics)")
	assert.Equal(t, settings.QueueConfigResult{GlobalCap: 2, PerUserCap: 1}, res)
	waitEvaluated(t, f.queue)
	require.Eventually(t, func() bool {
		return bytes.Contains([]byte(logs.String()), []byte("queue config update: evaluation failed"))
	}, 5*time.Second, 10*time.Millisecond)
	assert.Contains(t, logs.String(), "synthetic evaluation failure")
	assert.Equal(t, config.QueueConfig{GlobalCap: 2, PerUserCap: 1}, f.cfg.Queue, "caps stay updated")
}

func TestSystemAdmin_PartialPatchesDoNotLoseUpdates(t *testing.T) {
	f := newAdminFixture(0, 0)
	ten, twenty := 10, 20
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(2)
		go func() { defer wg.Done(); _, _ = f.admin.PatchQueueConfig(adminCtx(), &ten, nil) }()
		go func() { defer wg.Done(); _, _ = f.admin.PatchQueueConfig(adminCtx(), nil, &twenty) }()
	}
	wg.Wait()
	assert.Equal(t, config.QueueConfig{GlobalCap: 10, PerUserCap: 20}, f.cfg.Queue)
}

func TestSystemAdmin_NonAdminRefusedWithoutSideEffects(t *testing.T) {
	cases := []struct {
		name string
		ctx  context.Context
		want error
	}{
		{"no identity", context.Background(), identity.ErrUnauthenticated},
		{"regular user", userCtx(), identity.ErrForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newAdminFixture(5, 2)
			_, err := f.admin.UpdateQueueConfig(tc.ctx, 9, 9)
			require.ErrorIs(t, err, tc.want)
			url := syntheticWebhook
			enabled := true
			_, err = f.admin.UpdateTeamsConfig(tc.ctx, settings.TeamsUpdate{WebhookURL: &url, Enabled: &enabled})
			require.ErrorIs(t, err, tc.want)
			require.ErrorIs(t, f.admin.Authorize(tc.ctx), tc.want)

			assert.Equal(t, config.QueueConfig{GlobalCap: 5, PerUserCap: 2}, f.cfg.Queue)
			updates, evals := f.queue.snapshot()
			assert.Empty(t, updates)
			assert.Zero(t, evals)
			assert.Equal(t, config.TeamsConfig{}, f.store.GetTeams())
		})
	}
	require.NoError(t, newAdminFixture(0, 0).admin.Authorize(adminCtx()))
}

// G-26 (owner decision 2026-12-09): both caps accept exactly 1..256; 0 is no
// longer "unlimited" through the API. A refusal changes neither cap.
func TestSystemAdmin_CapsOutsideOneTo256AreInvalidAndChangeNothing(t *testing.T) {
	f := newAdminFixture(5, 2)
	for _, tc := range []struct {
		g, p int
		want string
	}{
		{0, 2, "globalCap must be between 1 and 256"},
		{-1, 2, "globalCap must be between 1 and 256"},
		{257, 2, "globalCap must be between 1 and 256"},
		{5, 0, "perUserCap must be between 1 and 256"},
		{5, -1, "perUserCap must be between 1 and 256"},
		{5, 257, "perUserCap must be between 1 and 256"},
	} {
		_, err := f.admin.UpdateQueueConfig(adminCtx(), tc.g, tc.p)
		require.ErrorIs(t, err, settings.ErrInvalid, "%d/%d", tc.g, tc.p)
		assert.Contains(t, err.Error(), tc.want)
	}
	zero := 0
	_, err := f.admin.PatchQueueConfig(adminCtx(), nil, &zero)
	require.ErrorIs(t, err, settings.ErrInvalid)
	assert.Equal(t, config.QueueConfig{GlobalCap: 5, PerUserCap: 2}, f.cfg.Queue)
	updates, _ := f.queue.snapshot()
	assert.Empty(t, updates)
}

// A stored cap outside 1..256 (config.yaml 0 = unlimited, or a large value)
// is not re-validated: a patch of the other cap keeps it and succeeds.
func TestSystemAdmin_PatchKeepsStoredOutOfRangeCap(t *testing.T) {
	f := newAdminFixture(0, 1000)
	four := 4
	res, err := f.admin.PatchQueueConfig(adminCtx(), nil, &four)
	require.NoError(t, err)
	assert.Equal(t, settings.QueueConfigResult{GlobalCap: 0, PerUserCap: 4}, res)
	res, err = f.admin.PatchQueueConfig(adminCtx(), &four, nil)
	require.NoError(t, err)
	assert.Equal(t, settings.QueueConfigResult{GlobalCap: 4, PerUserCap: 4}, res)
}

func TestSystemAdmin_QueueUnavailable(t *testing.T) {
	cfg := &config.Config{Queue: config.QueueConfig{GlobalCap: 5, PerUserCap: 2}}
	admin := settings.NewSystemAdmin(config.NewSettingsStore(&cfg.Notifications.Teams), nil, config.NewQueueCapsStore(cfg))
	_, err := admin.UpdateQueueConfig(adminCtx(), 9, 9)
	require.ErrorIs(t, err, settings.ErrQueueUnavailable)
	assert.Equal(t, config.QueueConfig{GlobalCap: 5, PerUserCap: 2}, cfg.Queue, "nothing written without a queue manager")
}

func TestSystemAdmin_UpdateTeamsConfig(t *testing.T) {
	f := newAdminFixture(0, 0)
	url := syntheticWebhook
	enabled := true
	got, err := f.admin.UpdateTeamsConfig(adminCtx(), settings.TeamsUpdate{WebhookURL: &url, Enabled: &enabled})
	require.NoError(t, err)
	assert.Equal(t, config.TeamsSettings{WebhookURL: syntheticWebhook, Enabled: true}, got)
	assert.Equal(t, config.TeamsConfig{WebhookURL: syntheticWebhook, Enabled: true}, f.store.GetTeams(), "the SettingsStore the notifier reads is the sink")

	disabled := false
	got, err = f.admin.UpdateTeamsConfig(adminCtx(), settings.TeamsUpdate{Enabled: &disabled})
	require.NoError(t, err)
	assert.Equal(t, config.TeamsSettings{WebhookURL: syntheticWebhook, Enabled: false}, got, "a nil field is unchanged")

	bad := "http://example.invalid/webhook/SYNTHETIC-0002"
	_, err = f.admin.UpdateTeamsConfig(adminCtx(), settings.TeamsUpdate{WebhookURL: &bad})
	require.ErrorIs(t, err, settings.ErrInvalid)
	assert.Equal(t, syntheticWebhook, f.store.GetTeams().WebhookURL, "a rejected URL leaves the store unchanged")
}

func TestSystemAdmin_TeamsUnavailable(t *testing.T) {
	cfg := &config.Config{}
	admin := settings.NewSystemAdmin(nil, newRecordingQueue(), config.NewQueueCapsStore(cfg))
	enabled := true
	_, err := admin.UpdateTeamsConfig(adminCtx(), settings.TeamsUpdate{Enabled: &enabled})
	require.ErrorIs(t, err, settings.ErrTeamsUnavailable)
}

// Treating the readback marker as an omitted URL would apply the toggle from
// an invalid patch. Both fields must stay unchanged on rejection.
func TestSystemAdmin_RedactedTeamsUpdateIsRejectedAtomically(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		name := "enable"
		if enabled {
			name = "disable"
		}
		t.Run(name, func(t *testing.T) {
			f := newAdminFixture(0, 0)
			url := syntheticWebhook
			f.store.SetTeams(&url, &enabled)
			marker, toggle := config.RedactedSecret, !enabled

			_, err := f.admin.UpdateTeamsConfig(adminCtx(), settings.TeamsUpdate{
				WebhookURL: &marker, Enabled: &toggle,
			})

			assert.ErrorIs(t, err, settings.ErrInvalid)
			assert.Equal(t, config.TeamsConfig{WebhookURL: syntheticWebhook, Enabled: enabled}, f.store.GetTeams())
		})
	}
}

func TestSystemAdmin_ReadConfigLockedRunsFn(t *testing.T) {
	f := newAdminFixture(4, 4)
	var seen config.QueueConfig
	f.admin.ReadConfigLocked(func() { seen = f.cfg.Queue })
	assert.Equal(t, config.QueueConfig{GlobalCap: 4, PerUserCap: 4}, seen)
}

// G-26: one checked range, 1..256, shared by every transport.
func TestQueueCapProblem_SharedRange(t *testing.T) {
	assert.Equal(t, int64(1), int64(settings.MinQueueCap))
	assert.Equal(t, int64(256), int64(settings.MaxQueueCap))
	for _, n := range []int64{1, 2, 255, 256} {
		assert.Empty(t, settings.QueueCapProblem("globalCap", n), n)
	}
	for _, n := range []int64{0, -1, 257, 2147483647, 2147483648, math.MaxInt64, math.MinInt64} {
		assert.Equal(t, "globalCap must be between 1 and 256", settings.QueueCapProblem("globalCap", n), n)
		assert.Equal(t, "perUserCap must be between 1 and 256", settings.QueueCapProblem("perUserCap", n), n)
	}
}

func TestSystemAdmin_CapsAbove256AreInvalidAndChangeNothing(t *testing.T) {
	f := newAdminFixture(5, 2)
	_, err := f.admin.UpdateQueueConfig(adminCtx(), 2147483648, 2)
	require.ErrorIs(t, err, settings.ErrInvalid)
	assert.Contains(t, err.Error(), "globalCap must be between 1 and 256")
	big := 257
	_, err = f.admin.PatchQueueConfig(adminCtx(), nil, &big)
	require.ErrorIs(t, err, settings.ErrInvalid)
	assert.Contains(t, err.Error(), "perUserCap must be between 1 and 256")
	assert.Equal(t, config.QueueConfig{GlobalCap: 5, PerUserCap: 2}, f.cfg.Queue)
	updates, _ := f.queue.snapshot()
	assert.Empty(t, updates)

	res, err := f.admin.UpdateQueueConfig(adminCtx(), 256, 256)
	require.NoError(t, err)
	assert.Equal(t, settings.QueueConfigResult{GlobalCap: 256, PerUserCap: 256}, res)
	res, err = f.admin.UpdateQueueConfig(adminCtx(), 1, 1)
	require.NoError(t, err)
	assert.Equal(t, settings.QueueConfigResult{GlobalCap: 1, PerUserCap: 1}, res)
}
