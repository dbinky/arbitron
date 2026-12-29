package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/arbcli"
	"github.com/arbitron/arbitron/domain/provider"
)

// bootSeedingLog boots the stack with the given seeding settings and returns the
// log it wrote. No profile refers to a harness, so none is needed.
func bootSeedingLog(t *testing.T, seed, sourceDir string) string {
	t.Helper()
	configPath := keyFreeConfigRoot(t)
	t.Setenv("ARBITRON_SAMPLES_SEED", seed)
	t.Setenv("ARBITRON_SAMPLES_SOURCEDIR", sourceDir)
	t.Setenv("ARBITRON_LOGGING_LEVEL", "info")
	useFakeClaude(t)
	useFakeCodex(t, "gpt-6.1-sol", "gpt-6.2-sol")

	ctx := context.Background()
	ds, err := initDomainWithModelDependencies(ctx, configPath, judgeCatalogDeps(t, &shippedCatalog{}))
	require.NoError(t, err, "seeding never stops boot")
	t.Cleanup(func() { ds.Close(ctx) })
	require.NoError(t, ds.Start(ctx))
	ds.Close(ctx)

	body, err := os.ReadFile(filepath.Join(filepath.Dir(configPath), "arbitron.log"))
	require.NoError(t, err)
	return string(body)
}

// Only a successful seeding may tell the operator that samples are there.
func TestStageSampleSeedingNote_AbsentWithoutSuccessfulSeeding(t *testing.T) {
	notADirectory := filepath.Join(t.TempDir(), "not-a-directory")
	require.NoError(t, os.WriteFile(notADirectory, []byte("synthetic seed failure"), 0o600))

	for _, tc := range []struct{ name, seed, source, logged string }{
		{"seeding fails", "true", notADirectory, "sample workflow seeding failed; continuing boot without samples"},
		{"no source directory", "true", "", "no source directory configured"},
		{"seeding disabled", "false", notADirectory, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			log := bootSeedingLog(t, tc.seed, tc.source)
			assert.Contains(t, log, tc.logged)
			assert.NotContains(t, log, "sample workflow seeding complete")
			assert.NotContains(t, log, "profiles_note")
		})
	}
}

// The note is prose, so nothing else notices when what it names goes away.
func TestStageSampleSeedingNote_NamesThingsThatExist(t *testing.T) {
	source := t.TempDir()
	log := bootSeedingLog(t, "true", source)
	_, note, found := strings.Cut(log, `"profiles_note":"`)
	require.True(t, found, "an empty source directory still completes seeding")
	note, _, _ = strings.Cut(note, `"`)

	_, examples, found := strings.Cut(note, "(e.g. ")
	require.True(t, found)
	examples, _, found = strings.Cut(examples, ")")
	require.True(t, found)
	var bundled []string
	for _, p := range provider.BundledDefaults() {
		bundled = append(bundled, p.Alias)
	}
	for _, alias := range strings.Split(examples, ", ") {
		assert.Contains(t, bundled, alias)
	}

	require.Contains(t, note, "arb workflow validate ")
	assert.True(t, slices.ContainsFunc(arbcli.CommandTable(), func(c arbcli.Command) bool {
		return slices.Equal(c.Path, []string{"workflow", "validate"})
	}), "the note names a command arb does not have")
}

// The install guide makes the same kind of claim about the judge defaults.
func TestStageSampleInstallGuide_JudgeDefaultsMatchBundled(t *testing.T) {
	guide, err := os.ReadFile(filepath.Join("..", "..", "docs", "install", "README.md"))
	require.NoError(t, err)
	text := strings.Join(strings.Fields(string(guide)), " ")
	require.Contains(t, text, "The bundled `judge` and `second-judge` defaults use `backend: codex` and follow the `openai`/`sol` tier.")

	found := 0
	for _, p := range provider.BundledDefaults() {
		if p.Alias != "judge" && p.Alias != "second-judge" {
			continue
		}
		found++
		assert.Equal(t, "codex", p.Backend, p.Alias)
		assert.Equal(t, provider.SelectionFollowing, p.SelectionMode, p.Alias)
		assert.Equal(t, &provider.FollowTarget{Provider: "openai", Tier: "sol"}, p.FollowTarget, p.Alias)
	}
	assert.Equal(t, 2, found)
}
