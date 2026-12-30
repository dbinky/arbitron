package main

import (
	"context"
	"errors"
	"log/slog"
	"sort"
	"sync"
	"testing"
	"time"

	runnerinventory "github.com/arbitron/arbitron/adapter/runner/inventory"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/arbitron/arbitron/domain/runner"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// metadataConnStore is the mutable metadata-only connection seam: it retains
// committed metadata for both writes and the inventory lister. No key material
// is ever stored.
type metadataConnStore struct {
	mu         sync.Mutex
	conns      map[string]provider.Connection
	listCalls  int
	writeCalls int
}

func newMetadataConnStore() *metadataConnStore {
	return &metadataConnStore{conns: map[string]provider.Connection{}}
}

func (s *metadataConnStore) Create(_ context.Context, c provider.Connection, key string) error {
	if key != "" {
		return errors.New("metadata-only store requires an empty key")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.conns[c.Name]; ok {
		return provider.ErrConnectionExists
	}
	s.writeCalls++
	s.conns[c.Name] = c
	return nil
}

func (s *metadataConnStore) Update(_ context.Context, c provider.Connection, key *string) error {
	if key != nil && *key != "" {
		return errors.New("metadata-only store requires a nil or empty key")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.conns[c.Name]; !ok {
		return provider.ErrConnectionNotFound
	}
	s.writeCalls++
	s.conns[c.Name] = c
	return nil
}

func (s *metadataConnStore) Delete(_ context.Context, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.conns[name]; !ok {
		return provider.ErrConnectionNotFound
	}
	s.writeCalls++
	delete(s.conns, name)
	return nil
}

func (s *metadataConnStore) Get(_ context.Context, name string) (provider.Connection, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.conns[name]
	if !ok {
		return provider.Connection{}, provider.ErrConnectionNotFound
	}
	return c, nil
}

func (s *metadataConnStore) List(context.Context) ([]provider.Connection, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.listCalls++
	names := make([]string, 0, len(s.conns))
	for n := range s.conns {
		names = append(names, n)
	}
	sort.Strings(names)
	out := make([]provider.Connection, 0, len(names))
	for _, n := range names {
		out = append(out, s.conns[n])
	}
	return out, nil
}

func (s *metadataConnStore) Reveal(context.Context, string) (string, error) {
	return "", errors.New("metadata-only store has no key material")
}

func (s *metadataConnStore) snapshot() []provider.Connection {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]provider.Connection, 0, len(s.conns))
	for _, c := range s.conns {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

type emptyProfileLister struct{}

func (emptyProfileLister) List(context.Context) ([]provider.Profile, error) { return nil, nil }

func registrationAdminCtx() context.Context {
	return identity.WithIdentity(context.Background(), identity.Identity{
		UserID: localDefaultUser, Username: "local", Role: identity.RoleAdmin, Departments: []string{"default"},
	})
}

func TestRegistrationConnectionWritesBeforeReadiness(t *testing.T) {
	ctx := context.Background()
	store := newMetadataConnStore()
	reg := rsRegistry(t)
	readiness := newReadinessState()
	var detects, lists int
	var listed []provider.Connection
	sourceSync := newBuiltinSourceSync(builtinSourceSyncDeps{
		Registry:      reg,
		Inventory:     runnerinventory.Config{ClaudeBinary: "/opt/claude", Connections: store},
		StepLimit:     8,
		RunnerVersion: "test",
		WorkspaceRoot: "/srv/ws",
		Logger:        slog.Default(),
		Detect: func(ctx context.Context, cfg runnerinventory.Config) (runner.InventoryInput, error) {
			detects++
			conns, err := cfg.Connections.List(ctx)
			if err != nil {
				return runner.InventoryInput{}, err
			}
			lists++
			listed = conns
			return runner.InventoryInput{
				ClaudeCLI:   &runner.HarnessPresence{Path: "/opt/claude", Version: "2.1.330", Supported: true},
				Connections: conns,
			}, nil
		},
	})
	registration := newRunnerRegistration(sourceSync.Sync, readiness)
	syncing := newSyncingConnStore(store, registration.resync)
	svc := provider.NewConnectionService(syncing, emptyProfileLister{})
	admin := registrationAdminCtx()

	assertPending := func(step string) {
		t.Helper()
		st := registration.Status()
		assert.Equal(t, runner.RegistrationPending, st.State, step)
		assert.Empty(t, st.LastError, step)
		assert.False(t, st.Since.IsZero(), step)
	}
	require.NoError(t, svc.Create(admin, provider.Connection{Name: "alpha", Provider: "openrouter", BaseURL: "https://provider.example.com/api/v1"}, ""))
	assertPending("create deferred while pending")
	require.NoError(t, svc.Update(admin, provider.Connection{Name: "alpha", Provider: "openrouter", BaseURL: "https://provider.example.com/api/v2", Extras: map[string]string{"region": "example"}}, nil))
	assertPending("update deferred while pending")
	require.NoError(t, svc.Create(admin, provider.Connection{Name: "beta", Provider: "openrouter", BaseURL: "https://provider.example.com/api/v1"}, ""))
	assertPending("second create deferred while pending")
	require.NoError(t, svc.Delete(admin, "beta"))
	assertPending("delete deferred while pending")

	committed := store.snapshot()
	require.Len(t, committed, 1)
	assert.Equal(t, "alpha", committed[0].Name)
	assert.Equal(t, "https://provider.example.com/api/v2", committed[0].BaseURL, "metadata update is committed")
	assert.Equal(t, map[string]string{"region": "example"}, committed[0].Extras)
	assert.Zero(t, detects, "no detection before readiness")
	assert.Zero(t, lists, "no inventory listing before readiness")
	assert.Equal(t, 4, store.writeCalls, "all four writes reached the underlying store")
	_, _, err := reg.GetRunner(ctx, runner.BuiltInRunnerID)
	require.ErrorIs(t, err, runner.ErrRunnerNotFound, "no built-in source registered before readiness")
	assert.False(t, registration.registered(), "first success is still unsignaled")

	// Admit the real coordinator and drive its immediate first Sync through the
	// production inventory worker (never a direct Sync call).
	readiness.Signal()
	stack := &runnerStack{
		refreshInventory:  registration.syncOnce,
		registration:      registration,
		inventoryInterval: time.Hour,
		notifier:          runner.NewPoolNotifier(),
	}
	runCtx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	stack.startInventory(runCtx, &wg)
	t.Cleanup(func() { cancel(); wg.Wait() })
	awaitStartupRegistration(t, &domainStack{runners: stack}, 10*time.Second)
	ready := registration.Status()
	assert.Equal(t, runner.RegistrationReady, ready.State, "first admitted Sync publishes ready")
	assert.Empty(t, ready.LastError)
	assert.False(t, ready.Since.IsZero())

	assert.Equal(t, 1, detects, "immediate first Sync used the counted detection leaf")
	assert.Equal(t, 1, lists)
	require.Len(t, listed, 1)
	assert.Equal(t, "alpha", listed[0].Name, "initial Sync lists current metadata including the update")
	assert.Equal(t, "https://provider.example.com/api/v2", listed[0].BaseURL)

	ids := rsSourceIDs(t, reg)
	assert.Contains(t, ids, runner.MakeSourceID(runner.BuiltInRunnerID, runner.CredServerConnection, "alpha"))
	assert.NotContains(t, ids, runner.MakeSourceID(runner.BuiltInRunnerID, runner.CredServerConnection, "beta"))
	expected := runner.BuiltInSources(runner.InventoryInput{
		ClaudeCLI:   &runner.HarnessPresence{Path: "/opt/claude", Version: "2.1.330", Supported: true},
		Connections: committed,
	})
	require.Len(t, ids, len(expected), "registry carries the actual BuiltInSources facts")
	for _, want := range expected {
		assert.Contains(t, ids, want.ID)
	}
}
