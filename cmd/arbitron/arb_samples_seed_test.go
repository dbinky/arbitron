package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/adapter/filesystem"
	adapthttp "github.com/arbitron/arbitron/adapter/http"
	"github.com/arbitron/arbitron/domain/modelidentity"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/arbitron/arbitron/domain/workflow"
)

// arbSampleJudgePairings are the bundled ARB judge nodes with the doer nodes
// each judges, matching the judgePairings rows in samples/family_test.go.
var arbSampleJudgePairings = map[string]map[string][]string{
	"ARB-docfix": {
		"judge": {"edit"},
	},
	"ARB-fix": {
		"tamper-judge":   {"repro", "repro-rescue", "fix", "fix-rescue"},
		"review":         {"repro", "repro-rescue", "fix", "fix-rescue"},
		"review2-sonnet": {"repro", "repro-rescue", "fix", "fix-rescue"},
	},
}

func TestARBSamplesSeedAfterBoot(t *testing.T) {
	samplesDir, err := filepath.Abs(filepath.Join("..", "..", "samples"))
	require.NoError(t, err)
	configPath := keyFreeConfigRoot(t)
	t.Setenv("ARBITRON_SAMPLES_SEED", "true")
	t.Setenv("ARBITRON_SAMPLES_SOURCEDIR", samplesDir)
	useFakeClaude(t)
	useFakeCodex(t, "gpt-6.1-sol", "gpt-6.2-sol")

	ctx := context.Background()
	ds, err := initDomainWithModelDependencies(ctx, configPath, judgeCatalogDeps(t, &shippedCatalog{}))
	require.NoError(t, err)
	t.Cleanup(func() { ds.Close(ctx) })
	require.NoError(t, ds.Start(ctx))
	waitInitialPass(t, ds)
	for _, p := range provider.BundledDefaults() {
		waitSeedSettled(t, ds, p.Alias)
	}

	arbNames := []string{"ARB-baseline", "ARB-docfix", "ARB-fix", "ARB-gate-smoke"}
	for _, name := range arbNames {
		_, err := ds.workflowRepo.Load(ctx, workflow.Shared(), name)
		require.NoError(t, err, "%s must be published in the shared scope", name)
		pub, ok, err := ds.publishedRepo.PublicationOf(ctx, name)
		require.NoError(t, err)
		require.True(t, ok, "%s must be published", name)
		require.Equal(t, workflow.VisibilityPublic, pub.Visibility, "%s must be publicly visible", name)
	}

	lib := filesystem.NewLibraryStore(ds.cfg.Workspace.Path)
	libRoot := filepath.Join(samplesDir, "_lib", "arb")
	err = filepath.WalkDir(libRoot, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(libRoot, path)
		if err != nil {
			return err
		}
		want, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		got, err := lib.ReadFile(ctx, workflow.Shared(), "arb/"+filepath.ToSlash(rel))
		require.NoError(t, err, "shared library missing arb/%s", filepath.ToSlash(rel))
		require.Equal(t, string(want), string(got), "shared library arb/%s differs from samples", filepath.ToSlash(rel))
		return nil
	})
	require.NoError(t, err, "walk samples/_lib/arb")

	srv := httptest.NewServer(adapthttp.NewRouterFromDeps(ds.httpDeps()))
	t.Cleanup(srv.Close)
	for _, name := range arbNames {
		resp, err := http.Post(srv.URL+"/api/v1/workflows/"+name+"/validate", "application/json", nil)
		require.NoError(t, err)
		var result apidto.ValidationResult
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&result))
		resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		for _, issue := range result.Errors {
			require.NotEqual(t, "UNKNOWN_PROFILE", issue.Code, "%s validate: %s (%s)", name, issue.Message, issue.NodeID)
		}
		require.True(t, result.Valid, "%s validation findings: %+v", name, result.Errors)
	}

	source := filesystem.NewSampleSource(samplesDir)
	for wfName, pairings := range arbSampleJudgePairings {
		wf, _, err := source.Read(ctx, wfName)
		require.NoError(t, err)
		aliases := map[string]string{}
		for _, n := range wf.Nodes {
			aliases[n.ID] = n.Config.ModelProfile
		}
		family := func(node string) modelidentity.Family {
			alias := aliases[node]
			require.NotEmpty(t, alias, "%s node %s runs no model", wfName, node)
			binding, err := ds.profileResolver.Resolve(ctx, alias)
			require.NoError(t, err, "%s node %s profile %s", wfName, node, alias)
			got := modelidentity.ClassifyFamily("", binding.Model)
			require.NotEqual(t, modelidentity.FamilyUnresolved, got, "%s node %s model %q", wfName, node, binding.Model)
			return got
		}
		for judge, doers := range pairings {
			jf := family(judge)
			for _, doer := range doers {
				require.NotEqual(t, jf, family(doer), "%s judge %s and doer %s share a family", wfName, judge, doer)
			}
		}
	}
}
