package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/arbcli"
)

const arbBuildinfoPkg = "github.com/arbitron/arbitron/adapter/buildinfo"

// arbBuildBinary builds ./cmd/arb from the module root with the given
// -ldflags into a temp dir and returns the binary path.
func arbBuildBinary(t *testing.T, ldflags string) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	require.NoError(t, err)
	_, err = os.Stat(filepath.Join(root, "go.mod"))
	require.NoError(t, err, "the test must run from cmd/arbitron inside the module")
	bin := filepath.Join(t.TempDir(), "arb")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "build", "-ldflags", ldflags, "-o", bin, "./cmd/arb")
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "go build ./cmd/arb failed:\n%s", out)
	return bin
}

// arbRunBinary runs the built binary with only the given environment (plus
// empty HOME/XDG_CONFIG_HOME and the PATH/SYSTEMROOT needed to start) and
// piped streams.
func arbRunBinary(t *testing.T, bin string, env map[string]string, args ...string) (string, string, int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = []string{"HOME=" + t.TempDir(), "XDG_CONFIG_HOME=" + t.TempDir(), "PATH=" + os.Getenv("PATH")}
	if v := os.Getenv("SYSTEMROOT"); v != "" {
		cmd.Env = append(cmd.Env, "SYSTEMROOT="+v)
	}
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	code := 0
	var exitErr *exec.ExitError
	switch {
	case errors.As(err, &exitErr):
		code = exitErr.ExitCode()
	case err != nil:
		require.NoError(t, err, "running %s", bin)
	}
	return stdout.String(), stderr.String(), code
}

func arbStampedLDFlags() string {
	return strings.Join([]string{
		"-X " + arbBuildinfoPkg + ".Version=9.9.9-e2e",
		"-X " + arbBuildinfoPkg + ".Commit=e2ecommit",
		"-X " + arbBuildinfoPkg + ".Date=2026-12-04T12:00:00Z",
	}, " ")
}

func TestArbBinaryVersionAgainstRealServer(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the arb binary")
	}
	bin := arbBuildBinary(t, arbStampedLDFlags())
	srv := startArbServer(t)

	resp, err := http.Get(srv.URL + "/api/v1/health")
	require.NoError(t, err)
	healthBody, err := io.ReadAll(resp.Body)
	require.NoError(t, resp.Body.Close())
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var health map[string]any
	require.NoError(t, json.Unmarshal(healthBody, &health))
	require.NotEmpty(t, health["version"], "the real router reports a server version")
	require.GreaterOrEqual(t, health["apiVersion"], float64(arbcli.MinAPIVersion))
	srv.Reset()

	stdout, stderr, code := arbRunBinary(t, bin, map[string]string{"ARB_SERVER": srv.URL}, "version")
	require.Equal(t, arbcli.ExitOK, code, stderr)
	require.Empty(t, stderr)
	require.Equal(t, 1, strings.Count(stdout, "\n"), "piped output is one compact JSON line")
	var report struct {
		CLI    map[string]string `json:"cli"`
		Server map[string]any    `json:"server"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &report))
	require.Equal(t, map[string]string{"version": "9.9.9-e2e", "commit": "e2ecommit", "date": "2026-12-04T12:00:00Z"}, report.CLI,
		"the cli block comes from the ldflags-stamped buildinfo")
	require.Equal(t, map[string]any{"version": health["version"], "apiVersion": health["apiVersion"]}, report.Server,
		"the server block equals the router's own /health")

	all := srv.All()
	require.Len(t, all, 1, "arb version sends exactly one request")
	require.Equal(t, "/api/v1/health", all[0].Path)
}

func TestArbBinaryRedirectedStdoutIsCompact(t *testing.T) {
	bin := arbBuildBinary(t, arbStampedLDFlags())
	srv := startArbServer(t)
	createWorkflowViaArb(t, srv, "cli-wf")
	srv.Reset()
	f, err := os.Create(filepath.Join(t.TempDir(), "stdout.json"))
	require.NoError(t, err)
	t.Cleanup(func() { f.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "workflow", "get", "cli-wf")
	cmd.Env = []string{"HOME=" + t.TempDir(), "XDG_CONFIG_HOME=" + t.TempDir(), "ARB_SERVER=" + srv.URL}
	var stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = f, &stderr
	require.NoError(t, cmd.Run(), stderr.String())
	require.Empty(t, stderr.String())
	out, err := os.ReadFile(f.Name())
	require.NoError(t, err)
	require.Equal(t, arbCompactJSON(t, srv.LastAPI(t).RespBody)+"\n", string(out))
	require.Contains(t, string(out), "cli-wf", "the output must come from the seeded router")
	require.Len(t, srv.API(), 1)
}

func TestArbBinaryVersionUnreachableExits6(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the arb binary")
	}
	bin := arbBuildBinary(t, arbStampedLDFlags())
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	url := "http://" + ln.Addr().String()
	require.NoError(t, ln.Close())

	stdout, stderr, code := arbRunBinary(t, bin, map[string]string{"ARB_SERVER": url}, "version")
	require.Equal(t, arbcli.ExitUnavailable, code)
	require.Contains(t, stdout, `"version":"9.9.9-e2e"`, "the CLI half is printed even when the server is unreachable")
	require.Contains(t, stdout, `"server":"unknown"`)
	env := decodeArbError(t, stderr)
	require.Equal(t, "UNREACHABLE", env.Code)
	require.Contains(t, env.Message, url)
}

func TestArbBinaryUsageAndHelp(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("builds the arb binary")
	}
	bin := arbBuildBinary(t, arbStampedLDFlags())

	stdout, stderr, code := arbRunBinary(t, bin, nil, "--help")
	require.Equal(t, arbcli.ExitOK, code, stderr)
	require.Contains(t, stdout, "workflow")

	stdout, stderr, code = arbRunBinary(t, bin, nil, "workflow", "frobnicate")
	require.Equal(t, arbcli.ExitUsage, code)
	require.Empty(t, stdout)
	require.Equal(t, "USAGE", decodeArbError(t, stderr).Code)
}
