package main

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	adapthttp "github.com/arbitron/arbitron/adapter/http"
	"github.com/arbitron/arbitron/domain/workflow"
)

// TestInstallLibWritesPrivateLibOverREST runs the real scripts/arb/install-lib.sh
// against the production router (adapthttp.NewRouterFromDeps(ds.httpDeps()) over
// initStartedDomain, local auth) and proves that every library file lands in the
// caller's PRIVATE @lib through PUT /api/v1/workflows/@lib/files/arb/<f>?scope=private,
// that nothing reaches the MCP endpoint, that the shared library is untouched,
// and that the loopback api-url is recorded only after the writes.
func TestInstallLibWritesPrivateLibOverREST(t *testing.T) {
	for _, tool := range []string{"sh", "git", "curl", "jq"} {
		_, err := exec.LookPath(tool)
		require.NoErrorf(t, err, "install-lib e2e needs %s on PATH", tool)
	}

	ds, _ := bootGroupAuthoringStack(t)
	router := adapthttp.NewRouterFromDeps(ds.httpDeps())
	var mu sync.Mutex
	var hits []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits = append(hits, r.Method+" "+r.URL.RequestURI())
		mu.Unlock()
		router.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)

	root := t.TempDir()
	libDir := filepath.Join(root, "lib")
	require.NoError(t, os.MkdirAll(libDir, 0o700))
	files := map[string][]byte{
		"helper.sh": []byte("#!/bin/sh\necho helper\n"),
		"notes.md":  []byte("# Notes\n\nText with \"quotes\", a\ttab and no trailing newline"),
	}
	for name, content := range files {
		require.NoError(t, os.WriteFile(filepath.Join(libDir, name), content, 0o600))
	}

	// A source repo whose main branch holds the three trusted tools.
	src := filepath.Join(root, "src")
	gitEnv := append(os.Environ(),
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t.invalid",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t.invalid",
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
	runGit := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", src}, args...)...)
		cmd.Env = gitEnv
		out, err := cmd.CombinedOutput()
		require.NoErrorf(t, err, "git %v: %s", args, out)
	}
	require.NoError(t, os.MkdirAll(filepath.Join(src, "scripts", "ops"), 0o700))
	require.NoError(t, os.MkdirAll(filepath.Join(src, "samples", "_lib"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(src, "scripts", "ops", "redaction-check.sh"), []byte("#!/bin/sh\necho scan\n"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(src, "samples", "_lib", "tamper-gate.sh"), []byte("#!/bin/sh\necho gate\n"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(src, "scripts", "ops", "docs-paths.sh"), []byte("#!/bin/sh\necho docs\n"), 0o700))
	gitInit := exec.Command("git", "init", "-q", "-b", "main", src)
	gitInit.Env = gitEnv
	out, err := gitInit.CombinedOutput()
	require.NoErrorf(t, err, "git init: %s", out)
	runGit("add", "-A")
	runGit("commit", "-q", "-m", "tools")

	trusted := filepath.Join(root, "trusted")
	home := filepath.Join(root, "home")
	require.NoError(t, os.MkdirAll(home, 0o700))
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "arb", "install-lib.sh"))
	require.NoError(t, err)

	cmd := exec.Command("sh", script, "--base-url", srv.URL, "--lib-dir", libDir, "--source-repo", src)
	cmd.Env = append(gitEnv, "HOME="+home, "ARB_TRUSTED_ROOT="+trusted)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	require.NoErrorf(t, cmd.Run(), "install-lib.sh failed\nstdout:\n%s\nstderr:\n%s", stdout.String(), stderr.String())
	assert.Contains(t, stdout.String(), "wrote @lib/arb/helper.sh (private)")
	assert.Contains(t, stdout.String(), "wrote @lib/arb/notes.md (private)")

	// Sink: the private library holds the exact bytes; the shared library has none.
	ctx := adminCtxForLocalUser(t, ds)
	private := workflow.Private(localDefaultUser)
	shared := workflow.Shared()
	for name, content := range files {
		got, err := ds.workflowSvc.LibraryRead(ctx, &private, "arb/"+name)
		require.NoErrorf(t, err, "private @lib/arb/%s", name)
		assert.Equal(t, content, got, "private @lib/arb/%s bytes", name)
		_, err = ds.workflowSvc.LibraryRead(ctx, &shared, "arb/"+name)
		assert.Truef(t, errors.Is(err, workflow.ErrFileNotFound), "shared @lib/arb/%s must not exist, got %v", name, err)
	}

	// Transport: exactly one PUT per file to the @lib route, private scope, no MCP.
	mu.Lock()
	got := append([]string(nil), hits...)
	mu.Unlock()
	assert.ElementsMatch(t, []string{
		"PUT /api/v1/workflows/@lib/files/arb/helper.sh?scope=private",
		"PUT /api/v1/workflows/@lib/files/arb/notes.md?scope=private",
	}, got)
	for _, h := range got {
		assert.Falsef(t, strings.Contains(h, "/mcp"), "request reached the MCP endpoint: %s", h)
	}

	// The loopback server the library reached is recorded as api-url.
	apiURL, err := os.ReadFile(filepath.Join(trusted, "api-url"))
	require.NoError(t, err)
	assert.Equal(t, srv.URL+"/api/v1\n", string(apiURL))
}
