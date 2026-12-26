package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The seeding log tells the operator that the shipped samples run on the
// bundled role aliases and how to check them on this install.
func TestStageSampleSeedingNote_Root(t *testing.T) {
	samplesDir := filepath.Join("..", "..", "samples")
	source := t.TempDir()
	for _, dir := range []string{"spec", "_lib"} {
		require.NoError(t, os.CopyFS(filepath.Join(source, dir), os.DirFS(filepath.Join(samplesDir, dir))))
	}
	configPath := keyFreeConfigRoot(t)
	t.Setenv("ARBITRON_SAMPLES_SEED", "true")
	t.Setenv("ARBITRON_SAMPLES_SOURCEDIR", source)
	t.Setenv("ARBITRON_LOGGING_LEVEL", "info")
	useFakeClaude(t)
	useFakeCodex(t, "gpt-6.1-sol", "gpt-6.2-sol")

	ctx := context.Background()
	ds, err := initDomainWithModelDependencies(ctx, configPath, judgeCatalogDeps(t, &shippedCatalog{}))
	require.NoError(t, err)
	t.Cleanup(func() { ds.Close(ctx) })
	require.NoError(t, ds.Start(ctx))

	_, published, err := ds.publishedRepo.PublicationOf(ctx, "spec")
	require.NoError(t, err)
	require.True(t, published, "the boot seeder publishes spec")
	ds.Close(ctx)

	// keyFreeConfigRoot puts the log file beside the config file.
	body, err := os.ReadFile(filepath.Join(filepath.Dir(configPath), "arbitron.log"))
	require.NoError(t, err)
	seedings := 0
	dec := json.NewDecoder(bytes.NewReader(body))
	for {
		var record struct {
			Level        string `json:"level"`
			Msg          string `json:"msg"`
			ProfilesNote string `json:"profiles_note"`
		}
		if err := dec.Decode(&record); err == io.EOF {
			break
		} else {
			require.NoError(t, err)
		}
		if record.Level != "INFO" || record.Msg != "sample workflow seeding complete" {
			continue
		}
		seedings++
		for _, want := range []string{"bundled default role aliases", "interviewer", "coder", "judge", "arb workflow validate <workflow>", "for each workflow to check for profile errors on this install"} {
			assert.Contains(t, record.ProfilesNote, want)
		}
		assert.NotContains(t, record.ProfilesNote, "DB-only admin profiles")
		assert.NotContains(t, record.ProfilesNote, "create them before running")
	}
	require.Positive(t, seedings, "no seeding record was logged")
}
