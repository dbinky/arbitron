package main

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	adapterprovider "github.com/arbitron/arbitron/adapter/provider"
	adaptsqlite "github.com/arbitron/arbitron/adapter/sqlite"
	"github.com/arbitron/arbitron/domain/modelidentity"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/arbitron/arbitron/domain/workflow"
)

// Unhappy paths of the readiness refusal, the validation findings and the
// pending-journal read, through their exported APIs.

type countingSnapshotter struct {
	calls    int
	aliases  []string
	wf       *workflow.Workflow
	snapshot provider.ModelPinSnapshot
	err      error
}

func (s *countingSnapshotter) SnapshotModels(_ context.Context, aliases []string, wf *workflow.Workflow) (provider.ModelPinSnapshot, error) {
	s.calls++
	s.aliases = append([]string(nil), aliases...)
	s.wf = wf
	return s.snapshot, s.err
}

type fixedFamilies struct {
	families []modelidentity.Family
	err      error
}

func (f fixedFamilies) RunnableModelFamilies(context.Context) ([]modelidentity.Family, error) {
	return f.families, f.err
}

func TestARBFamilySnapshotter(t *testing.T) {
	boom := errors.New("store down")
	one := []modelidentity.Family{"anthropic"}
	two := []modelidentity.Family{"anthropic", "deepseek"}
	for _, tc := range []struct {
		name    string
		wf      *workflow.Workflow
		reader  fixedFamilies
		wantErr error
	}{
		{"one family refuses", &workflow.Workflow{Name: "ARB-x"}, fixedFamilies{families: one}, provider.ErrSecondModelFamilyRequired},
		{"no family delegates", &workflow.Workflow{Name: "ARB-x"}, fixedFamilies{}, nil},
		{"two families delegate", &workflow.Workflow{Name: "ARB-x"}, fixedFamilies{families: two}, nil},
		{"reader fault is not a refusal", &workflow.Workflow{Name: "ARB-x"}, fixedFamilies{families: one, err: boom}, boom},
		{"prefix is case sensitive", &workflow.Workflow{Name: "arb-x"}, fixedFamilies{err: boom}, nil},
		{"prefix needs the hyphen", &workflow.Workflow{Name: "ARBx"}, fixedFamilies{err: boom}, nil},
		{"prefix must lead", &workflow.Workflow{Name: "my-ARB-x"}, fixedFamilies{err: boom}, nil},
		{"nil workflow", nil, fixedFamilies{err: boom}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			next := &countingSnapshotter{}
			_, err := provider.NewARBFamilySnapshotter(next, tc.reader).SnapshotModels(context.Background(), nil, tc.wf)
			if tc.wantErr == nil {
				require.NoError(t, err)
				assert.Equal(t, 1, next.calls)
				return
			}
			require.ErrorIs(t, err, tc.wantErr)
			assert.Zero(t, next.calls, "no pins are captured")
		})
	}

	assert.Panics(t, func() { provider.NewARBFamilySnapshotter(nil, fixedFamilies{}) })
	assert.Panics(t, func() { provider.NewARBFamilySnapshotter(&countingSnapshotter{}, nil) })
}

func readinessCallWorkflow(alias string) *workflow.Workflow {
	wf := readinessTransform("test")
	wf.Nodes[0].Type = workflow.NodeTypeLLMCall
	wf.Nodes[0].Config = workflow.NodeConfig{ModelProfile: alias, TemplateFile: "prompt.hbs"}
	return wf
}

type fakeReadiness struct {
	out   map[string]workflow.ProfileReadiness
	err   error
	asked []string
}

func (f *fakeReadiness) ProfileReadiness(_ context.Context, aliases []string) (map[string]workflow.ProfileReadiness, error) {
	f.asked = aliases
	return f.out, f.err
}

func TestValidateWithProfileReadiness_ReaderFault(t *testing.T) {
	boom := errors.New("down")
	errs, err := workflow.ValidateWithProfileReadiness(context.Background(),
		readinessCallWorkflow("a"), nil, &fakeReadiness{err: boom})
	require.ErrorIs(t, err, boom)
	assert.Nil(t, errs)
}

// A missing connection is the one action to report, even if the family is also
// unresolved.
func TestValidateWithProfileReadiness_MissingConnectionTakesPrecedence(t *testing.T) {
	reader := &fakeReadiness{out: map[string]workflow.ProfileReadiness{
		"a": {Kind: "chat", MissingConnection: "gone", UnresolvedFamily: "anthropic"},
	}}
	errs, err := workflow.ValidateWithProfileReadiness(context.Background(),
		readinessCallWorkflow("a"), nil, reader)
	require.NoError(t, err)
	require.Len(t, errs, 1)
	assert.Equal(t, "UNKNOWN_CONNECTION", errs[0].Code)
}

func TestValidateWithProfileReadiness_EmptyAliasIsNeverLookedUp(t *testing.T) {
	reader := &fakeReadiness{out: map[string]workflow.ProfileReadiness{"": {MissingConnection: "gone"}}}
	errs, err := workflow.ValidateWithProfileReadiness(context.Background(), readinessTransform("test"), nil, reader)
	require.NoError(t, err)
	assert.Empty(t, reader.asked)
	assert.Empty(t, errs)
}

type fakePendingDefinitions struct {
	profiles []provider.Profile
	err      error
}

func (f fakePendingDefinitions) ReadPendingProfileDefinitions(context.Context) ([]provider.Profile, map[string]bool, error) {
	return f.profiles, nil, f.err
}

// Reading definitions for validation never writes, and a bad or unreachable
// journal is an error rather than an empty list.
func TestReadPendingProfileDefinitionsUnhappyPaths(t *testing.T) {
	ctx := context.Background()
	db, err := adaptsqlite.Open(filepath.Join(t.TempDir(), "pending.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, adaptsqlite.RunMigrations(db))
	repo := adaptsqlite.NewProfileRepo(db)
	marks := func() (n int) {
		require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM profile_seed_state`).Scan(&n))
		return n
	}

	got, _, err := repo.ReadPendingProfileDefinitions(ctx)
	require.NoError(t, err)
	assert.Empty(t, got)
	assert.Zero(t, marks(), "a read does not mark the journal seeded")

	_, err = repo.PendingProfileSeed(ctx, []provider.Profile{
		{Alias: "done", Kind: provider.ProfileKindChat, Model: "claude-sonnet-5-5"},
		{Alias: "waiting", Kind: provider.ProfileKindChat, Model: "claude-opus-5-5"},
	})
	require.NoError(t, err)
	require.NoError(t, repo.CompleteProfileSeed(ctx, "done"))
	got, _, err = repo.ReadPendingProfileDefinitions(ctx)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "waiting", got[0].Alias)

	_, err = db.Exec(`INSERT INTO profile_default_seed (alias, offered_at, source)
		VALUES ('waiting', 'now', 'bundled'), ('mine', 'now', 'config')`)
	require.NoError(t, err)
	_, bundled, err := repo.ReadPendingProfileDefinitions(ctx)
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"waiting": true}, bundled, "only bundled provenance counts")

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	_, _, err = repo.ReadPendingProfileDefinitions(cancelled)
	require.ErrorIs(t, err, context.Canceled)

	_, err = db.Exec(`UPDATE profile_seed_pending SET profile_json = '{'`)
	require.NoError(t, err)
	got, _, err = repo.ReadPendingProfileDefinitions(ctx)
	require.Error(t, err)
	assert.Nil(t, got)
}

func TestARBFamilySnapshotter_DelegatesSnapshotAliasesAndWorkflow(t *testing.T) {
	wf := &workflow.Workflow{Name: "ARB-x"}
	want := provider.ModelPinSnapshot{
		Models:       map[string]string{"a": "claude-opus-4-1"},
		OpaqueRoutes: map[string]string{},
	}
	next := &countingSnapshotter{snapshot: want}
	got, err := provider.NewARBFamilySnapshotter(next, fixedFamilies{families: []modelidentity.Family{"anthropic", "deepseek"}}).
		SnapshotModels(context.Background(), []string{"a"}, wf)
	require.NoError(t, err)
	assert.Equal(t, want, got)
	assert.Equal(t, []string{"a"}, next.aliases, "requested aliases are preserved")
	assert.Same(t, wf, next.wf, "the workflow reaches pin capture unchanged")

	boom := errors.New("pin capture failed")
	failing := &countingSnapshotter{err: boom}
	_, err = provider.NewARBFamilySnapshotter(failing, fixedFamilies{families: []modelidentity.Family{"anthropic", "deepseek"}}).
		SnapshotModels(context.Background(), []string{"a"}, wf)
	require.ErrorIs(t, err, boom, "delegated pin errors are not rewritten")
	assert.Equal(t, 1, failing.calls)
}

func TestValidateWithProfileReadiness_EveryUseAndGroupKind(t *testing.T) {
	reader := &fakeReadiness{out: map[string]workflow.ProfileReadiness{
		"a": {Kind: "chat", UnresolvedFamily: "anthropic"},
	}}
	set := readinessTransform("x").Nodes[0]
	wf := &workflow.Workflow{Name: "x", Nodes: []workflow.Node{
		set,
		{ID: "one", Type: workflow.NodeTypeLLMCall, Config: workflow.NodeConfig{ModelProfile: "a", TemplateFile: "prompt.hbs"}},
		{ID: "two", Type: workflow.NodeTypeAgentCall, Config: workflow.NodeConfig{ModelProfile: "a"}},
		{ID: "group", Type: workflow.NodeTypeParallelGroup, Config: workflow.NodeConfig{
			Group: &workflow.GroupConfig{ResolverProfile: "a"},
		}},
	}}
	errs, err := workflow.ValidateWithProfileReadiness(context.Background(), wf, nil, reader)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"a", "a", "a"}, reader.asked, "every model consumer, including the group resolver, is read")

	codes := func(nodeID string) map[string]int {
		out := map[string]int{}
		for _, e := range errs {
			if e.NodeID == nodeID {
				out[e.Code]++
			}
		}
		return out
	}
	for _, nodeID := range []string{"one", "two", "group"} {
		assert.Equal(t, 1, codes(nodeID)["PROFILE_NOT_RUNNABLE"], "%s gets one readiness finding", nodeID)
	}
	assert.Equal(t, 1, codes("two")["PROFILE_KIND_MISMATCH"], "the reader's kind feeds the ordinary kind check")
	assert.Equal(t, 1, codes("group")["GROUP_RESOLVER_PROFILE_KIND"], "the reader's kind feeds the group resolver check")
}

func TestReadPendingProfileDefinitions_AliasMismatchAndQueryFault(t *testing.T) {
	ctx := context.Background()
	db, err := adaptsqlite.Open(filepath.Join(t.TempDir(), "pending.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, adaptsqlite.RunMigrations(db))
	repo := adaptsqlite.NewProfileRepo(db)

	_, err = db.Exec(`INSERT INTO profile_seed_pending (alias, position, profile_json)
		VALUES ('alias', 0, '{"alias":"other","kind":"chat","model":"m"}')`)
	require.NoError(t, err)
	got, _, err := repo.ReadPendingProfileDefinitions(ctx)
	require.ErrorContains(t, err, "alias mismatch")
	assert.Nil(t, got)

	require.NoError(t, db.Close())
	got, _, err = repo.ReadPendingProfileDefinitions(ctx)
	require.Error(t, err, "an unreadable journal is an error, not an empty list")
	assert.Nil(t, got)
}

func TestProfileReadinessReader_RejectsNilDependencies(t *testing.T) {
	cache := adapterprovider.NewProfileCacheFromProfiles()
	gate := provider.NewExecutionGate()
	assert.Panics(t, func() {
		adapterprovider.NewProfileReadinessReader(nil, fakePendingDefinitions{}, nil, nil, gate)
	})
	assert.Panics(t, func() {
		adapterprovider.NewProfileReadinessReader(cache, nil, nil, nil, gate)
	})
	assert.Panics(t, func() {
		adapterprovider.NewProfileReadinessReader(cache, fakePendingDefinitions{}, nil, nil, nil)
	})
}
