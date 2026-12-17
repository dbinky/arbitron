package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	adapterconfig "github.com/arbitron/arbitron/adapter/config"
	adaptsqlite "github.com/arbitron/arbitron/adapter/sqlite"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const shippedDefaultsCatalog = `{"anthropic":{"id":"anthropic","models":{
 "claude-sonnet-5":{"id":"claude-sonnet-5","release_date":"2026-03-01"},
 "claude-sonnet-5-5":{"id":"claude-sonnet-5-5","release_date":"2026-08-01"},
 "claude-opus-5":{"id":"claude-opus-5","release_date":"2026-03-01"},
 "claude-opus-5-5":{"id":"claude-opus-5-5","release_date":"2026-08-01"},
 "claude-opus-5-5-fast":{"id":"claude-opus-5-5-fast","release_date":"2026-08-02"},
 "claude-haiku-4-5":{"id":"claude-haiku-4-5","release_date":"2025-10-01"}}}}`

// shippedDefaultsWant is the model each bundled default follows to on
// shippedDefaultsCatalog: the newest non-variant model of its tier. It is an
// independent fixed expectation, so the gate keeps checking real model
// resolution against the catalog fixture even though the aliases themselves
// come from provider.BundledDefaults().
var shippedDefaultsWant = map[string]string{
	"default-chat":  "claude-sonnet-5-5",
	"default-agent": "claude-sonnet-5-5",
	"assessor":      "claude-sonnet-5-5",
	"interviewer":   "claude-opus-5-5",
	"planner":       "claude-opus-5-5",
	"reviewer":      "claude-sonnet-5-5",
	"coder":         "claude-sonnet-5-5",
	"rescue":        "claude-opus-5-5",
	"toil":          "claude-haiku-4-5",
}

// shippedCatalog serves shippedDefaultsCatalog as the catalog source, or fails
// every fetch while down, and counts fetches. A test that needs to drive the
// scheduled refresh loop sets ticks (with intervals for rootTicker); deps then
// wires ModelDependencies.NewTicker the way buildLifecycleRootWithDependencies
// does. While withoutSonnet is set and the catalog is up, the fetch serves
// shippedDefaultsCatalog with every Sonnet-tier model removed, so a profile
// following anthropic/sonnet cannot be prepared while one following
// anthropic/opus can.
type shippedCatalog struct {
	mu            sync.Mutex
	down          bool
	withoutSonnet bool
	fetches       int
	ticks         chan time.Time
	intervals     chan time.Duration
}

// shippedCatalogWithoutSonnet returns shippedDefaultsCatalog with every
// Sonnet-tier model removed.
func shippedCatalogWithoutSonnet() string {
	var doc map[string]struct {
		ID     string                     `json:"id"`
		Models map[string]json.RawMessage `json:"models"`
	}
	if err := json.Unmarshal([]byte(shippedDefaultsCatalog), &doc); err != nil {
		panic(err)
	}
	for provider, slice := range doc {
		for native := range slice.Models {
			if strings.Contains(native, "sonnet") {
				delete(slice.Models, native)
			}
		}
		doc[provider] = slice
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		panic(err)
	}
	return string(raw)
}

func (c *shippedCatalog) deps() ModelDependencies {
	fetch := catalogHTTPLeaf(func(r *http.Request) (*http.Response, error) {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.fetches++
		if c.down {
			return nil, errors.New("catalog unreachable")
		}
		body := shippedDefaultsCatalog
		if c.withoutSonnet {
			body = shippedCatalogWithoutSonnet()
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
			Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})
	offline := catalogHTTPLeaf(func(*http.Request) (*http.Response, error) { return nil, errors.New("offline") })
	deps := ModelDependencies{FetchTransport: fetch, ProviderTransport: offline}
	if c.ticks != nil {
		ticks, intervals := c.ticks, c.intervals
		deps.NewTicker = func(d time.Duration) (<-chan time.Time, func()) {
			intervals <- d
			return ticks, func() {}
		}
	}
	return deps
}

func (c *shippedCatalog) fetched() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.fetches
}

// setUp flips the catalog's availability under its mutex: down fails every
// fetch; withoutSonnet serves the catalog with the Sonnet tier removed.
func (c *shippedCatalog) setUp(down, withoutSonnet bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.down, c.withoutSonnet = down, withoutSonnet
}

// useFakeClaude points llm.binarypath at a claude stand-in that reports the
// --model it was given as the executed model, and returns its argv log.
func useFakeClaude(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	argvLog := filepath.Join(dir, "argv")
	bin := filepath.Join(dir, "claude")
	script := "#!/bin/sh\n" +
		"echo \"$PWD $*\" >> '" + argvLog + "'\n" +
		"cat > /dev/null\n" +
		"m=$(echo \"$*\" | sed -n 's/.*--model \\([^ ]*\\).*/\\1/p')\n" +
		"echo '{\"type\":\"result\",\"is_error\":false,\"result\":\"ok\",\"session_id\":\"s\",\"modelUsage\":{\"'\"$m\"'\":{}}}'\n"
	require.NoError(t, os.WriteFile(bin, []byte(script), 0o700))
	t.Setenv("ARBITRON_LLM_BINARYPATH", bin)
	return argvLog
}

// bootShippedDefaults boots the real composition root on the config file a
// fresh install writes (adapterconfig.Load on a missing path), with only the
// install paths, the claude binary and the catalog transport replaced.
func bootShippedDefaults(t *testing.T, catalog *shippedCatalog) (*domainStack, string) {
	t.Helper()
	configPath := generatedConfigRoot(t)
	_, err := adapterconfig.Load(configPath)
	require.NoError(t, err)
	require.FileExists(t, configPath, "a fresh install writes the shipped default config")
	t.Setenv("ARBITRON_SAMPLES_SEED", "false")
	argvLog := useFakeClaude(t)

	ctx := context.Background()
	ds, err := initDomainWithModelDependencies(ctx, configPath, catalog.deps())
	require.NoError(t, err)
	t.Cleanup(func() { ds.Close(ctx) })
	require.NoError(t, ds.Start(ctx))
	return ds, argvLog
}

// The bundled defaults are what a fresh install runs the bundled samples on.
// Pinned profiles must name a fixed version, so every bundled default follows
// an Anthropic tier and the first boot selects the newest usable model.
func TestShippedDefaultProfilesSeedOnFirstBoot(t *testing.T) {
	catalog := &shippedCatalog{}
	ds, argvLog := bootShippedDefaults(t, catalog)
	ctx := context.Background()
	repo := adaptsqlite.NewProfileRepo(ds.db)

	bundled := map[string]bool{}
	for _, p := range provider.BundledDefaults() {
		bundled[p.Alias] = true
	}
	for alias := range shippedDefaultsWant {
		assert.True(t, bundled[alias], "the bundled list must ship %q", alias)
	}
	for _, p := range provider.BundledDefaults() {
		alias := p.Alias
		model, ok := shippedDefaultsWant[alias]
		require.True(t, ok, "unexpected bundled default %q: add it to this test", alias)
		stored, err := repo.Get(ctx, alias)
		require.NoError(t, err, "bundled default %q must seed on the first boot", alias)
		assert.Equal(t, provider.SelectionFollowing, stored.SelectionMode, alias)
		assert.Equal(t, model, stored.Model, "%q follows the newest usable model of its tier", alias)
		binding, err := ds.profileResolver.Resolve(ctx, alias)
		require.NoError(t, err, "%q must be resolvable for runs", alias)
		assert.Equal(t, model, binding.Model)
	}
	pending, err := repo.PendingProfileSeed(ctx, nil)
	require.NoError(t, err)
	assert.Empty(t, pending, "no bundled default is left pending after a healthy first boot")
	assert.Empty(t, preflightNotifications(t, ds), "no bundled default refuses triggers")

	assert.Positive(t, catalog.fetched(), "selection must come from the catalog, not a hard-coded id")
	argv := strings.Join(readArgvLog(t, argvLog), "\n")
	assert.Contains(t, argv, "--model claude-sonnet-5-5", "the sonnet pick is proven usable through the CLI")
	assert.Contains(t, argv, "--model claude-opus-5-5", "the opus pick is proven usable through the CLI")
}

// With the catalog down on the first boot, the bundled defaults are deferred
// for retry, never refused: refusal would leave a fresh install with no
// profiles at all.
func TestShippedDefaultProfilesDeferWhenCatalogDown(t *testing.T) {
	catalog := &shippedCatalog{down: true}
	ds, _ := bootShippedDefaults(t, catalog)
	ctx := context.Background()
	repo := adaptsqlite.NewProfileRepo(ds.db)
	pending, err := repo.PendingProfileSeed(ctx, nil)
	require.NoError(t, err)
	var aliases []string
	for _, p := range pending {
		aliases = append(aliases, p.Alias)
		_, err := repo.Get(ctx, p.Alias)
		assert.ErrorIs(t, err, provider.ErrProfileNotFound)
	}
	var want []string
	for _, p := range provider.BundledDefaults() {
		want = append(want, p.Alias)
	}
	assert.ElementsMatch(t, want, aliases,
		"every bundled default stays pending for the next refresh")
	assert.Positive(t, catalog.fetched(), "the deferral follows a real failed fetch")
}
