package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/arbcli"
	"github.com/arbitron/arbitron/adapter/buildinfo"
)

func setBuildInfo(t *testing.T, version, commit, date string) {
	t.Helper()
	oldV, oldC, oldD := buildinfo.Version, buildinfo.Commit, buildinfo.Date
	buildinfo.Version, buildinfo.Commit, buildinfo.Date = version, commit, date
	t.Cleanup(func() { buildinfo.Version, buildinfo.Commit, buildinfo.Date = oldV, oldC, oldD })
}

func TestProcessEnvCarriesProcessInputsAndBuildInfo(t *testing.T) {
	setBuildInfo(t, "1.2.3-test", "abc1234", "2026-12-04T00:00:00Z")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stdin := strings.NewReader("piped input")
	var stdout, stderr bytes.Buffer
	getenv := func(k string) string { return "value-of-" + k }

	env := processEnv(ctx, []string{"workflow", "list"}, getenv, stdin, &stdout, &stderr, true)

	require.Equal(t, []string{"workflow", "list"}, env.Args)
	require.Equal(t, "value-of-ARB_SERVER", env.Getenv("ARB_SERVER"))
	require.Same(t, stdin, env.Stdin)
	require.Same(t, &stdout, env.Stdout)
	require.Same(t, &stderr, env.Stderr)
	require.True(t, env.StdoutIsTerminal)
	require.Equal(t, "1.2.3-test", env.Version)
	require.Equal(t, "abc1234", env.Commit)
	require.Equal(t, "2026-12-04T00:00:00Z", env.Date)
	require.NotNil(t, env.Now)
	require.Nil(t, env.Transport, "production uses the default transport")

	select {
	case <-env.Interrupt:
		t.Fatal("Interrupt is closed before any signal")
	default:
	}
	cancel()
	select {
	case <-env.Interrupt:
	case <-time.After(time.Second):
		t.Fatal("Interrupt must close when the signal context is cancelled")
	}
}

func TestProcessEnvPipedStdout(t *testing.T) {
	env := processEnv(context.Background(), []string{}, os.Getenv, strings.NewReader(""), &bytes.Buffer{}, &bytes.Buffer{}, false)
	require.False(t, env.StdoutIsTerminal)
	require.NotNil(t, env.Args, "an empty argv stays non-nil so Run never falls back to os.Args")
}

func TestIsTerminalDetectsTTY(t *testing.T) {
	r, w, err := os.Pipe()
	require.NoError(t, err)
	defer r.Close()
	defer w.Close()
	require.False(t, isTerminal(w), "a pipe is not a terminal")

	f, err := os.Create(filepath.Join(t.TempDir(), "out.json"))
	require.NoError(t, err)
	defer f.Close()
	require.False(t, isTerminal(f), "a regular file is not a terminal")

	closed, err := os.Create(filepath.Join(t.TempDir(), "closed"))
	require.NoError(t, err)
	require.NoError(t, closed.Close())
	require.False(t, isTerminal(closed), "a file that cannot be stat'ed is not a terminal")

	if runtime.GOOS == "windows" {
		t.Skip("os.DevNull is not a character device on Windows")
	}
	null, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	require.NoError(t, err)
	defer null.Close()
	require.False(t, isTerminal(null), "a character device alone is not an interactive terminal")
}

func TestIsTerminalUsesStdoutDescriptor(t *testing.T) {
	f, err := os.Create(filepath.Join(t.TempDir(), "stdout"))
	require.NoError(t, err)
	t.Cleanup(func() { f.Close() })
	old := terminalDetector
	t.Cleanup(func() { terminalDetector = old })
	for _, detected := range []bool{false, true} {
		calls := 0
		terminalDetector = func(fd uintptr) bool {
			calls++
			require.Equal(t, f.Fd(), fd)
			return detected
		}
		require.Equal(t, detected, isTerminal(f))
		require.Equal(t, 1, calls)
		require.False(t, isTerminal(nil))
		require.Equal(t, 1, calls, "nil must not invoke the detector")
	}
}

func stderrCode(t *testing.T, stderr string) string {
	t.Helper()
	var env struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal([]byte(stderr), &env), "stderr must be one JSON error object: %q", stderr)
	return env.Error.Code
}

func TestRunMainExitCodes(t *testing.T) {
	setBuildInfo(t, "9.9.9-main", "c0ffee", "2026-12-04T00:00:00Z")
	home := t.TempDir()
	vars := map[string]string{"HOME": home, "XDG_CONFIG_HOME": t.TempDir()}
	getenv := func(k string) string { return vars[k] }

	t.Run("help exits 0 on stdout", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := runMain(context.Background(), []string{"--help"}, getenv, strings.NewReader(""), &stdout, &stderr, false)
		require.Equal(t, arbcli.ExitOK, code)
		require.Contains(t, stdout.String(), "arb")
		require.Empty(t, stderr.String())
	})

	t.Run("unknown command exits 2", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := runMain(context.Background(), []string{"no-such-command"}, getenv, strings.NewReader(""), &stdout, &stderr, false)
		require.Equal(t, arbcli.ExitUsage, code)
		require.Empty(t, stdout.String())
		require.Equal(t, "USAGE", stderrCode(t, stderr.String()))
	})

	t.Run("unreachable server exits 6 and still prints the stamped CLI version", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		url := "http://" + ln.Addr().String()
		require.NoError(t, ln.Close())
		vars["ARB_SERVER"] = url
		defer delete(vars, "ARB_SERVER")

		var stdout, stderr bytes.Buffer
		code := runMain(context.Background(), []string{"version"}, getenv, strings.NewReader(""), &stdout, &stderr, false)
		require.Equal(t, arbcli.ExitUnavailable, code)
		var report struct {
			CLI    map[string]string `json:"cli"`
			Server any               `json:"server"`
		}
		require.NoError(t, json.Unmarshal(stdout.Bytes(), &report))
		require.Equal(t, map[string]string{"version": "9.9.9-main", "commit": "c0ffee", "date": "2026-12-04T00:00:00Z"}, report.CLI)
		require.Equal(t, "unknown", report.Server)
		require.Equal(t, "UNREACHABLE", stderrCode(t, stderr.String()))
		require.Contains(t, stderr.String(), url)
	})
}
