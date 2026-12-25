package main

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	adaptsqlite "github.com/arbitron/arbitron/adapter/sqlite"
	"github.com/arbitron/arbitron/domain/modelidentity"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/arbitron/arbitron/domain/workflow"
)

// Unhappy paths of the readiness refusal, the validation findings and the
// pending-journal read, through their exported APIs.

type countingSnapshotter struct{ calls int }

func (s *countingSnapshotter) SnapshotModels(context.Context, []string, *workflow.Workflow) (provider.ModelPinSnapshot, error) {
	s.calls++
	return provider.ModelPinSnapshot{}, nil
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

	// Only a row the seed record calls bundled is reported as such.
	_, err = repo.EnqueueDefaultSeeds(ctx,
		[]provider.Profile{{Alias: "stock", Kind: provider.ProfileKindChat}, {Alias: "override", Kind: provider.ProfileKindChat}},
		[]provider.Profile{{Alias: "override", Kind: provider.ProfileKindChat}}, nil)
	require.NoError(t, err)
	_, bundled, err := repo.ReadPendingProfileDefinitions(ctx)
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"stock": true}, bundled)
	require.NoError(t, repo.CompleteProfileSeed(ctx, "stock"))
	require.NoError(t, repo.CompleteProfileSeed(ctx, "override"))
	got, _, err = repo.ReadPendingProfileDefinitions(ctx)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "waiting", got[0].Alias)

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
