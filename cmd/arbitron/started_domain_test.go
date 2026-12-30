package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	adaptsqlite "github.com/arbitron/arbitron/adapter/sqlite"
	"github.com/stretchr/testify/require"
)

// errOfflineCatalog is the hermetic catalog leaf's answer: these stacks test
// execution, not model discovery, and must never reach the real catalog.
var errOfflineCatalog = errors.New("catalog offline in this test")

// unownedPeerDeps marks a stack as a test-only peer that shares a database
// another process (the primary test stack or the real binary) already owns
// (DBLOCK-S1). Only test code calls this.
func unownedPeerDeps(deps ModelDependencies) ModelDependencies {
	deps.unownedTestPeer = true
	return deps
}

// initStartedDomain is initDomain followed by Start, the serving lifecycle that
// owns crash recovery, group/spawn reconciliation and the recovery sweeps. The
// catalog leaf is offline, so the startup model refresh only logs its failure.
// On a Start failure the stack is closed and the error returned.
func initStartedDomain(ctx context.Context, configPath string) (*domainStack, error) {
	return initStartedDomainWith(ctx, configPath, nil)
}

// initStartedDomainWith is initStartedDomain with beforeStart applied to the
// assembled stack before Start (nil applies nothing).
func initStartedDomainWith(ctx context.Context, configPath string, beforeStart func(*domainStack)) (*domainStack, error) {
	ds, err := initDomainWithModelDependencies(ctx, configPath, ModelDependencies{
		FetchTransport: catalogHTTPLeaf(func(*http.Request) (*http.Response, error) { return nil, errOfflineCatalog }),
	})
	if err != nil {
		return nil, err
	}
	if beforeStart != nil {
		beforeStart(ds)
	}
	if err := ds.Start(ctx); err != nil {
		ds.Close(context.Background())
		return nil, err
	}
	// Settled fixture: admit the production runner readiness boundary, start
	// the periodic inventory and monitor workers, and await first registration
	// and the immediate discovery pass the test seam requests.
	ds.startReadyWorkers(ds.lifecycleContext())
	if err := awaitInitialDiscoveryPass(ctx, ds); err != nil {
		ds.Close(context.Background())
		return nil, err
	}
	if err := awaitFirstRegistration(ctx, ds, 30*time.Second); err != nil {
		ds.Close(context.Background())
		return nil, err
	}
	return ds, nil
}

// startLifecycleRoot starts a ready lifecycle fixture and admits its scheduled
// model refresh under the HTTP readiness policy, awaiting the immediate pass
// when the test synchronization seam requests settled discovery.
func startLifecycleRoot(ctx context.Context, ds *domainStack) error {
	if err := ds.Start(ctx); err != nil {
		return err
	}
	ds.startScheduledModelRefresh(ds.lifecycleContext())
	return awaitInitialDiscoveryPass(ctx, ds)
}

// awaitInitialDiscoveryPass waits for the scheduled loop's immediate first
// cycle when the test seam (defaultAwaitInitialDiscovery) asks for settled
// discovery. Production readiness never waits here.
func awaitInitialDiscoveryPass(ctx context.Context, ds *domainStack) error {
	if ds == nil || ds.modelRefresh == nil || !ds.awaitInitialDiscovery || ds.noAutomaticDiscovery {
		return nil
	}
	initial := ds.modelRefresh.initialPass()
	if initial == nil {
		return nil
	}
	lifecycle := ds.lifecycleContext()
	if lifecycle == nil {
		lifecycle = ctx
	}
	select {
	case <-initial:
		if err := lifecycle.Err(); err != nil {
			return err
		}
		return ctx.Err()
	case <-ctx.Done():
		return ctx.Err()
	case <-lifecycle.Done():
		return lifecycle.Err()
	}
}

func awaitFirstRegistration(ctx context.Context, ds *domainStack, timeout time.Duration) error {
	if ds == nil || ds.runners == nil || ds.runners.registration == nil {
		return nil
	}
	select {
	case <-ds.runners.registration.FirstSuccess():
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(timeout):
		return fmt.Errorf("awaiting first runner registration timed out")
	}
}

// groupTestProfilesYAML declares the default profiles the group fixtures name,
// on a fixed model version: profiles without one (like the shipped defaults'
// model "") are refused at seed, and group authoring validates every resolver
// and node profile against the seeded table.
const groupTestProfilesYAML = "profiles:\n" +
	"  - alias: \"default-chat\"\n    kind: \"chat\"\n    model: \"claude-sonnet-4-5\"\n" +
	"  - alias: \"default-agent\"\n    kind: \"agent\"\n    model: \"claude-sonnet-4-5\"\n"

// settleRunnerInventoryForTest explicitly admits an assembly-only fixture and
// performs one serialized registration through the production coordinator,
// without starting periodic workers, recovery or discovery loops.
func settleRunnerInventoryForTest(t *testing.T, ds *domainStack) {
	t.Helper()
	require.NotNil(t, ds.runners)
	ds.readiness.Signal()
	require.NoError(t, ds.runners.registration.syncOnce(context.Background()))
}

// premigrateDatabase builds the current schema in a file-backed database before
// a test starts the clock on a production entry point. Building the schema from
// empty is the bulk of a first boot under the race detector and is not what
// startup and shutdown watchdogs measure; the entry point still opens the
// database and runs its own (no-op) migration pass.
func premigrateDatabase(t *testing.T, path string) {
	t.Helper()
	db, err := adaptsqlite.Open(path)
	require.NoError(t, err)
	err = adaptsqlite.RunMigrations(db)
	require.NoError(t, errors.Join(err, db.Close()))
}
