package main

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/arbitron/arbitron/adapter/claudecli"
	adapthttp "github.com/arbitron/arbitron/adapter/http"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// startWithin runs start and fails the test unless it returns within d.
func startWithin(t *testing.T, d time.Duration, start func() error) {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- start() }()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(d):
		t.Fatalf("start did not return within %s: discovery is gating readiness", d)
	}
}

// Serve readiness never waits on discovery. A usability probe that blocks until
// the stack closes must not hold build/Start: the HTTP listener answers while
// the probe is still blocked, and the background loop's immediate first pass
// really did reach the probe after the production HTTP readiness boundary.
func TestServeStartupDoesNotWaitForDiscoveryRoot(t *testing.T) {
	probeEntered := make(chan struct{})
	var probeOnce sync.Once
	leaf := &lifecycleHTTP{source: []string{rootOld, rootNew}}
	profiles := `profiles:
  - alias: worker
    kind: chat
    connectionref: root
    model: ` + rootOld + `
`
	// Prepare the existing connection on an earlier fixture boot, then reopen
	// the database through the production boot path with fresh counters and no
	// fixture-driven inventory admission.
	first, _, _ := buildLifecycleRootWithDependencies(t, profiles, leaf, ModelDependencies{Runner: newStartupCountedRunner("")})
	firstCtx := adminCtxForLocalUser(t, first)
	require.NoError(t, first.connSvc.Create(firstCtx, provider.Connection{Name: "root", Provider: "openrouter", BaseURL: "https://provider.example.test"}, "lifecycle-key"))
	configPath := filepath.Join(filepath.Dir(first.cfg.Database.Path), "config.yaml")
	first.Close(context.Background())

	blockingProbe := catalogHTTPLeaf(func(r *http.Request) (*http.Response, error) {
		probeOnce.Do(func() { close(probeEntered) })
		<-r.Context().Done()
		return nil, r.Context().Err()
	})
	intervals := make(chan time.Duration, 4)
	deps := ModelDependencies{
		FetchTransport:    catalogHTTPLeaf(leaf.fetch),
		ProviderTransport: blockingProbe,
		Now:               func() time.Time { return time.Date(2026, 10, 18, 0, 0, 0, 0, time.UTC) },
		NewTicker: func(d time.Duration) (<-chan time.Time, func()) {
			intervals <- d
			return make(chan time.Time), func() {}
		},
	}
	ds, err := initDomainWithModelDependencies(context.Background(), configPath, deps)
	require.NoError(t, err)
	t.Cleanup(func() { ds.Close(context.Background()) })
	ds.awaitInitialDiscovery = false // the production policy
	ctx := adminCtxForLocalUser(t, ds)
	crashed := uuid.New()
	require.NoError(t, ds.instanceRepo.Create(ctx, &instance.Instance{
		ID: crashed, OwnerID: localDefaultUser, WorkflowName: "crashed", State: instance.StateRunning,
		Priority: instance.PriorityNormal, WorkflowSnapshot: map[string]any{}, Variables: map[string]any{},
		ModelPins: map[string]string{}, ModelPinsVersion: instance.ModelPinsVersionSnapshot,
	}))

	startWithin(t, 10*time.Second, func() error { return ds.Start(ctx) })
	// Build and Start do no discovery, probe, or ticker construction.
	leaf.mu.Lock()
	assert.Zero(t, leaf.fetches, "no catalog fetch through build/Start")
	leaf.mu.Unlock()
	select {
	case <-probeEntered:
		t.Fatal("provider probe entered before HTTP readiness")
	case <-intervals:
		t.Fatal("scheduled refresh ticker started before HTTP readiness")
	default:
	}

	srv := &http.Server{Addr: listenAddr(t), Handler: adapthttp.NewRouterFromDeps(ds.httpDeps())}
	stop := make(chan struct{})
	served := make(chan error, 1)
	bound := make(chan struct{})
	release := make(chan struct{})
	go func() {
		served <- serveHTTPWithOptions(ctx, ds.logger, srv, nil, stop, serveHTTPOptions{
			beforeServe: func(serveCtx context.Context) {
				close(bound)
				select {
				case <-release:
				case <-serveCtx.Done():
				}
			},
			onReady: func() { ds.startReadyWorkers(ds.lifecycleContext()) },
		})
	}()
	<-bound
	leaf.mu.Lock()
	assert.Zero(t, leaf.fetches, "no catalog fetch before listener readiness")
	leaf.mu.Unlock()
	select {
	case <-probeEntered:
		t.Fatal("provider probe entered before listener readiness")
	case <-intervals:
		t.Fatal("scheduled ticker started before listener readiness")
	default:
	}
	close(release)

	select {
	case <-probeEntered:
	case <-time.After(10 * time.Second):
		t.Fatal("the background loop's immediate first pass never reached a probe")
	}
	select {
	case d := <-intervals:
		assert.Equal(t, 4*time.Hour, d, "serve owns the scheduled loop")
	case <-time.After(2 * time.Second):
		t.Fatal("serve registered no refresh ticker")
	}
	leaf.mu.Lock()
	assert.GreaterOrEqual(t, leaf.fetches, 1, "the scheduled first pass fetched the catalog after readiness")
	leaf.mu.Unlock()
	// The probe is still blocked here.
	got, err := ds.instanceRepo.Get(ctx, crashed)
	require.NoError(t, err)
	assert.Equal(t, instance.StateFailed, got.State, "crash recovery completed before readiness")
	p, err := ds.profileSvc.Get(ctx, "worker")
	require.NoError(t, err)
	assert.Equal(t, rootOld, p.Model, "the persisted working model set serves meanwhile")
	client := &http.Client{Timeout: 2 * time.Second}
	url := "http://" + srv.Addr + "/api/v1/health"
	require.Eventually(t, func() bool {
		resp, err := client.Get(url)
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	}, 5*time.Second, 10*time.Millisecond, "the listener answers while discovery is blocked")
	close(stop)
	require.NoError(t, <-served)
	ds.Close(context.Background())
}

// countingRunner counts harness launches (subscription/agent probes).
type countingRunner struct{ calls atomic.Int32 }

func (r *countingRunner) Run(ctx context.Context, _ claudecli.RunSpec) (<-chan string, func() error, error) {
	r.calls.Add(1)
	<-ctx.Done()
	return nil, nil, ctx.Err()
}

// The stdio MCP entrypoint fetches and probes nothing before its handshake and
// registers no refresh loop, on a fresh database and on an existing one with a
// pending following seed (whose preparation would discover). The seed stays
// pending for serve.
func TestMCPStartupFetchesAndProbesNothingRoot(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	ws := filepath.Join(root, "workspaces")
	require.NoError(t, os.MkdirAll(ws, 0o700))
	configPath := filepath.Join(root, "config.yaml")
	cfg := "auth:\n  mode: local\ndatabase:\n  path: " + filepath.Join(root, "arbitron.db") + "\nworkspace:\n  path: " + ws +
		"\nsamples:\n  seed: false\nlogging:\n  level: warn\n  file: " + filepath.Join(root, "arbitron.log") + "\n" + `profiles:
  - alias: fixed
    kind: chat
    model: claude-sonnet-4-5
  - alias: worker
    kind: chat
    selection_mode: following
    follow_target:
      provider: anthropic
      tier: sonnet
`
	require.NoError(t, os.WriteFile(configPath, []byte(cfg), 0o600))

	var fetches, providerCalls, tickers atomic.Int32
	blocking := func(counter *atomic.Int32) http.RoundTripper {
		return catalogHTTPLeaf(func(r *http.Request) (*http.Response, error) {
			counter.Add(1)
			<-r.Context().Done()
			return nil, r.Context().Err()
		})
	}
	runner := &countingRunner{}
	deps := ModelDependencies{
		FetchTransport: blocking(&fetches), ProviderTransport: blocking(&providerCalls), Runner: runner,
		NewTicker: func(time.Duration) (<-chan time.Time, func()) {
			tickers.Add(1)
			return make(chan time.Time), func() {}
		},
	}
	for _, boot := range []string{"fresh database", "existing database with a pending seed"} {
		t.Run(boot, func(t *testing.T) {
			var ds *domainStack
			startWithin(t, 10*time.Second, func() error {
				var err error
				ds, err = startMCPStack(context.Background(), configPath, deps)
				return err
			})
			ctx := adminCtxForLocalUser(t, ds)
			fixed, err := ds.profileSvc.Get(ctx, "fixed")
			require.NoError(t, err, "a fixed-model seed needs no discovery and is seeded")
			assert.Equal(t, "claude-sonnet-4-5", fixed.Model)
			_, err = ds.profileSvc.Get(ctx, "worker")
			require.ErrorIs(t, err, provider.ErrProfileNotFound, "a following seed stays pending for serve")
			var pending int
			require.NoError(t, ds.db.QueryRow(`SELECT COUNT(*) FROM profile_seed_pending WHERE alias = 'worker'`).Scan(&pending))
			assert.Equal(t, 1, pending)
			// Give any stray background work a chance to show itself.
			time.Sleep(200 * time.Millisecond)
			assert.Zero(t, fetches.Load(), "no catalog fetch before or after the handshake")
			assert.Zero(t, providerCalls.Load(), "no HTTP usability probe")
			assert.Zero(t, runner.calls.Load(), "no harness usability probe")
			assert.Zero(t, tickers.Load(), "no automatic refresh loop is registered")
			ds.Close(context.Background())
		})
	}
}
