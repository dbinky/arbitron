package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	adapterconfig "github.com/arbitron/arbitron/adapter/config"
	adaptsqlite "github.com/arbitron/arbitron/adapter/sqlite"
	"github.com/arbitron/arbitron/domain/modelidentity"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// judgeTools and judgeWantEffort are the slice's contract for the two bundled
// judges, fixed here independently of BundledDefaults.
var (
	judgeTools      = []string{"Read", "Write", "Grep", "Glob", "Bash"}
	judgeWantEffort = map[string]provider.Effort{
		"judge":        provider.EffortHigh,
		"second-judge": provider.EffortMedium,
	}
)

// useFakeCodex puts a codex stand-in on PATH with an isolated home whose
// account model list holds slugs, and returns its argv log.
func useFakeCodex(t *testing.T, slugs ...string) string {
	t.Helper()
	dir := t.TempDir()
	home := filepath.Join(dir, "account")
	argvLog := filepath.Join(dir, "argv")
	script := strings.NewReplacer("@ARGV@", argvLog, "@FALLBACK@", filepath.Join(dir, "fallback")).Replace(codexProbeScript)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "codex"), []byte(script), 0o700))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("CODEX_HOME", home)
	t.Setenv("OPENAI_API_KEY", "must-not-reach-codex")
	writeCodexAccountModels(t, home, slugs...)
	return argvLog
}

// judgeCatalogDeps serves shippedDefaultsCatalog's Anthropic models plus three
// OpenAI Sol releases, the newest of which the account does not list.
func judgeCatalogDeps(t *testing.T, catalog *shippedCatalog) ModelDependencies {
	t.Helper()
	var doc map[string]json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(shippedDefaultsCatalog), &doc))
	doc["openai"] = json.RawMessage(`{"id":"openai","models":{
 "gpt-6.1-sol":{"id":"gpt-6.1-sol","release_date":"2026-05-01"},
 "gpt-6.2-sol":{"id":"gpt-6.2-sol","release_date":"2026-08-01"},
 "gpt-6.3-sol":{"id":"gpt-6.3-sol","release_date":"2026-11-01"}}}`)
	body, err := json.Marshal(doc)
	require.NoError(t, err)
	deps := catalog.deps()
	deps.FetchTransport = catalogHTTPLeaf(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
			Body: io.NopCloser(strings.NewReader(string(body))), Request: r}, nil
	})
	return deps
}

// bootJudgeRoot restarts the root on an existing database with the healthy
// catalog and waits for the first scheduled cycle.
func bootJudgeRoot(t *testing.T, configPath string) *domainStack {
	t.Helper()
	ctx := context.Background()
	ds, err := initDomainWithModelDependencies(ctx, configPath, judgeCatalogDeps(t, &shippedCatalog{}))
	require.NoError(t, err)
	t.Cleanup(func() { ds.Close(ctx) })
	require.NoError(t, ds.Start(ctx))
	waitInitialPass(t, ds)
	return ds
}

func waitInitialPass(t *testing.T, ds *domainStack) {
	t.Helper()
	if settled := ds.modelRefresh.initialPass(); settled != nil {
		select {
		case <-settled:
		case <-time.After(30 * time.Second):
			t.Fatal("the immediate scheduled cycle did not finish")
		}
	}
}

func assertBundledJudge(t *testing.T, ds *domainStack, alias string) {
	t.Helper()
	stored, err := ds.profileSvc.Get(adminCtxForLocalUser(t, ds), alias)
	require.NoError(t, err, "%s is stored after a healthy boot", alias)
	assert.Equal(t, provider.ProfileKindAgent, stored.Kind, alias)
	assert.Equal(t, "codex", stored.Backend, alias)
	assert.Equal(t, provider.SelectionFollowing, stored.SelectionMode, alias)
	assert.Equal(t, &provider.FollowTarget{Provider: "openai", Tier: "sol"}, stored.FollowTarget, alias)
	assert.Equal(t, "gpt-6.2-sol", stored.Model, alias)
	assert.Empty(t, stored.ConnectionRef, alias)
	assert.Equal(t, judgeWantEffort[alias], stored.Effort, alias)
	assert.Equal(t, provider.ContextDefault, stored.ContextWindow, alias)
	assert.Equal(t, judgeTools, stored.AllowedTools, alias)
}

func TestBundledJudgeDefaults_Root(t *testing.T) {
	t.Run("fresh", func(t *testing.T) {
		configPath := keyFreeConfigRoot(t)
		_, err := adapterconfig.Load(configPath)
		require.NoError(t, err)
		t.Setenv("ARBITRON_SAMPLES_SEED", "false")
		useFakeClaude(t)
		codexArgv := useFakeCodex(t, "gpt-6.1-sol", "gpt-6.2-sol")

		ctx := context.Background()
		ds, err := initDomainWithModelDependencies(ctx, configPath, judgeCatalogDeps(t, &shippedCatalog{}))
		require.NoError(t, err)
		t.Cleanup(func() { ds.Close(ctx) })
		require.NoError(t, ds.Start(ctx))
		waitInitialPass(t, ds)

		for alias := range judgeWantEffort {
			assertBundledJudge(t, ds, alias)
			binding, err := ds.profileResolver.Resolve(ctx, alias)
			require.NoError(t, err, "%s resolves for runs", alias)
			assert.Equal(t, "gpt-6.2-sol", binding.Model, alias)
			assert.True(t, rootSeedRecorded(t, ds, alias), "%s is recorded as offered", alias)
			_, pending := rootPendingProfile(t, ds, alias)
			assert.False(t, pending, "%s is not pending", alias)
		}
		argv := strings.Join(readArgvLog(t, codexArgv), "\n")
		assert.Contains(t, argv, "-m gpt-6.2-sol", "the pick is proven usable through codex")
		assert.NotContains(t, argv, "gpt-6.3-sol", "an unlisted model never reaches codex")

		for alias, family := range map[string]modelidentity.Family{
			"judge": "openai", "second-judge": "openai",
			"coder": "anthropic", "rescue": "anthropic", "toil": "anthropic",
		} {
			binding, err := ds.profileResolver.Resolve(ctx, alias)
			require.NoError(t, err, alias)
			assert.Equal(t, family, modelidentity.ClassifyFamily("", binding.Model), alias)
		}
	})

	for _, tc := range []struct{ existing, missing string }{
		{existing: "judge", missing: "second-judge"},
		{existing: "second-judge", missing: "judge"},
	} {
		t.Run("upgrade and deletion with "+tc.existing, func(t *testing.T) {
			configPath := prepareRootDB(t, "", false, func(t *testing.T, db *sql.DB) {
				insertMarker(t, db)
				require.NoError(t, adaptsqlite.NewProfileRepo(db).Create(context.Background(), provider.Profile{
					Alias: tc.existing, Kind: provider.ProfileKindAgent, Backend: "codex",
					SelectionMode: provider.SelectionPinned, Model: "gpt-6.1-sol",
					Effort: provider.EffortLow, AllowedTools: []string{"Read"},
				}))
			})
			t.Setenv("ARBITRON_SAMPLES_SEED", "false")
			useFakeClaude(t)
			useFakeCodex(t, "gpt-6.1-sol", "gpt-6.2-sol")

			ds := bootJudgeRoot(t, configPath)
			ctx := adminCtxForLocalUser(t, ds)
			kept, err := ds.profileSvc.Get(ctx, tc.existing)
			require.NoError(t, err)
			assert.Equal(t, "gpt-6.1-sol", kept.Model)
			assert.Equal(t, provider.SelectionPinned, kept.SelectionMode)
			assert.Equal(t, "codex", kept.Backend)
			assert.Equal(t, provider.EffortLow, kept.Effort)
			assert.Equal(t, []string{"Read"}, kept.AllowedTools)
			assert.Equal(t, int64(1), kept.Revision)
			assertBundledJudge(t, ds, tc.missing)
			for alias := range judgeWantEffort {
				assert.True(t, rootSeedRecorded(t, ds, alias), "%s is recorded", alias)
			}

			for alias := range judgeWantEffort {
				require.NoError(t, ds.profileSvc.Delete(ctx, alias))
			}
			ds.Close(context.Background())

			again := bootJudgeRoot(t, configPath)
			for alias := range judgeWantEffort {
				_, err := again.profileSvc.Get(adminCtxForLocalUser(t, again), alias)
				assert.ErrorIs(t, err, provider.ErrProfileNotFound, "%s stays deleted", alias)
				_, pending := rootPendingProfile(t, again, alias)
				assert.False(t, pending, "%s is not pending", alias)
				assert.True(t, rootSeedRecorded(t, again, alias), "%s keeps its offer record", alias)
			}
		})
	}

	t.Run("config judge wins", func(t *testing.T) {
		configPath := prepareRootDB(t, `profiles:
  - alias: "judge"
    kind: "agent"
    backend: "codex"
    selection_mode: "pinned"
    model: "gpt-6.1-sol"
    allowedtools: ["Read"]
`, false, nil)
		t.Setenv("ARBITRON_SAMPLES_SEED", "false")
		useFakeClaude(t)
		useFakeCodex(t, "gpt-6.1-sol", "gpt-6.2-sol")

		ds := bootJudgeRoot(t, configPath)
		judge, err := ds.profileSvc.Get(adminCtxForLocalUser(t, ds), "judge")
		require.NoError(t, err)
		assert.Equal(t, "gpt-6.1-sol", judge.Model)
		assert.Equal(t, provider.SelectionPinned, judge.SelectionMode)
		assert.Equal(t, []string{"Read"}, judge.AllowedTools)
		binding, err := ds.profileResolver.Resolve(context.Background(), "judge")
		require.NoError(t, err)
		assert.Equal(t, "gpt-6.1-sol", binding.Model)
		assertBundledJudge(t, ds, "second-judge")
	})
}

// A judge whose pick codex cannot prove is never stored: it waits in the
// pending journal, holds back no other default, and settles on a later boot
// once the account is healthy.
func TestBundledJudgeDefaults_UnprovableCodexLeavesJudgesPending(t *testing.T) {
	accountList := func(content string) func(*testing.T) {
		return func(t *testing.T) {
			t.Helper()
			require.NoError(t, os.WriteFile(filepath.Join(os.Getenv("CODEX_HOME"), "models_cache.json"), []byte(content), 0o600))
		}
	}
	for _, tc := range []struct {
		name     string
		break_   func(*testing.T)
		launched bool
	}{
		{name: "account list missing", break_: func(t *testing.T) {
			require.NoError(t, os.Remove(filepath.Join(os.Getenv("CODEX_HOME"), "models_cache.json")))
		}},
		{name: "account list malformed", break_: accountList(`{"models":[{"slug":"gpt-6.2-sol"}`)},
		{name: "account list empty", break_: accountList(`{"models":[]}`)},
		{name: "account lists only a near match", break_: accountList(`{"models":[{"slug":"gpt-6.2-sol-mini"},{"slug":"openai/gpt-6.2-sol"}]}`)},
		{name: "codex runs another model", launched: true, break_: func(t *testing.T) {
			// The fake codex reports the content of "fallback", beside the
			// account home, as the model it executed.
			require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(os.Getenv("CODEX_HOME")), "fallback"), []byte("gpt-5-sol"), 0o600))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			configPath := keyFreeConfigRoot(t)
			_, err := adapterconfig.Load(configPath)
			require.NoError(t, err)
			t.Setenv("ARBITRON_SAMPLES_SEED", "false")
			useFakeClaude(t)
			codexArgv := useFakeCodex(t, "gpt-6.1-sol", "gpt-6.2-sol")
			tc.break_(t)

			ds := bootJudgeRoot(t, configPath)
			for alias := range judgeWantEffort {
				_, err := ds.profileSvc.Get(adminCtxForLocalUser(t, ds), alias)
				assert.ErrorIs(t, err, provider.ErrProfileNotFound, "%s is not stored unproven", alias)
				_, err = ds.profileResolver.Resolve(context.Background(), alias)
				assert.Error(t, err, "%s does not resolve for runs", alias)
				_, pending := rootPendingProfile(t, ds, alias)
				assert.True(t, pending, "%s waits for an eligible model", alias)
				assert.True(t, rootSeedRecorded(t, ds, alias), "%s is recorded as offered", alias)
			}
			coder, err := ds.profileSvc.Get(adminCtxForLocalUser(t, ds), "coder")
			require.NoError(t, err, "an unusable codex holds back no Anthropic default")
			assert.Equal(t, "claude-sonnet-5-5", coder.Model)
			if !tc.launched {
				assert.Empty(t, readArgvLog(t, codexArgv), "an unlisted model never reaches codex")
			} else {
				assert.NotEmpty(t, readArgvLog(t, codexArgv), "the listed pick is probed")
			}
			ds.Close(context.Background())

			useFakeCodex(t, "gpt-6.1-sol", "gpt-6.2-sol")
			again := bootJudgeRoot(t, configPath)
			for alias := range judgeWantEffort {
				assertBundledJudge(t, again, alias)
				_, pending := rootPendingProfile(t, again, alias)
				assert.False(t, pending, "%s has left the pending journal", alias)
			}
		})
	}
}
