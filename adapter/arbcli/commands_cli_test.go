package arbcli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/arbcli"
)

const cliOnlyTestVersion = "9.8.7-test"

// runCLIOnly drives arbcli.Run in-process; server "" leaves ARB_SERVER unset.
func runCLIOnly(t *testing.T, server string, terminal bool, args ...string) (string, string, int) {
	t.Helper()
	vars := map[string]string{"HOME": t.TempDir(), "XDG_CONFIG_HOME": t.TempDir()}
	if server != "" {
		vars["ARB_SERVER"] = server
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var out, errOut bytes.Buffer
	code := arbcli.Run(ctx, arbcli.Env{
		Args: args, Getenv: func(k string) string { return vars[k] }, Stdin: strings.NewReader(""),
		Stdout: &out, Stderr: &errOut, StdoutIsTerminal: terminal,
		Version: cliOnlyTestVersion, Commit: "abc1234", Date: "2026-12-04T00:00:00Z",
		Now:       time.Now,
		Sleep:     func(context.Context, time.Duration) error { return nil },
		Interrupt: make(chan struct{}),
	})
	return out.String(), errOut.String(), code
}

// countingServer answers every request with status/body and counts requests.
func countingServer(t *testing.T, status int, contentType, body string) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	var n atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		if r.Method != http.MethodGet {
			t.Errorf("arb version must only read health, got method %s", r.Method)
		}
		if r.URL.Path != "/api/v1/health" {
			t.Errorf("arb may only call /api/v1/health here, got %s %s", r.Method, r.URL.Path)
		}
		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv, &n
}

type versionOut struct {
	CLI struct {
		Version string `json:"version"`
		Commit  string `json:"commit"`
		Date    string `json:"date"`
	} `json:"cli"`
	Server json.RawMessage `json:"server"`
}

func decodeVersionOut(t *testing.T, stdout string) versionOut {
	t.Helper()
	var v versionOut
	require.NoError(t, json.Unmarshal([]byte(stdout), &v), "stdout: %q", stdout)
	require.Equal(t, cliOnlyTestVersion, v.CLI.Version, "stdout always carries the CLI version")
	require.Equal(t, "abc1234", v.CLI.Commit)
	require.Equal(t, "2026-12-04T00:00:00Z", v.CLI.Date)
	return v
}

func stderrCode(t *testing.T, stderr string) (string, string) {
	t.Helper()
	var env struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal([]byte(strings.TrimSpace(stderr)), &env), "stderr: %q", stderr)
	return env.Error.Code, env.Error.Message
}

func TestVersionOutcomes(t *testing.T) {
	cases := []struct {
		name        string
		status      int
		contentType string
		body        string
		exit        int
		server      string // expected JSON of the "server" field
		code        string // expected stderr code, "" = no error
		mentions    []string
	}{
		{"supported", 200, "application/json", `{"status":"ok","version":"1.4.0","apiVersion":1}`,
			arbcli.ExitOK, `{"version":"1.4.0","apiVersion":1}`, "", nil},
		{"absent build", 200, "application/json", `{"status":"ok","apiVersion":1}`,
			arbcli.ExitOK, `{"version":"unknown","apiVersion":1}`, "", nil},
		{"dev build", 200, "application/json", `{"status":"ok","version":"dev","apiVersion":1}`,
			arbcli.ExitOK, `{"version":"dev","apiVersion":1}`, "", nil},
		{"older build", 200, "application/json", `{"status":"ok","version":"0.0.1","apiVersion":1}`,
			arbcli.ExitOK, `{"version":"0.0.1","apiVersion":1}`, "", nil},
		{"null apiVersion", 200, "application/json", `{"status":"ok","apiVersion":null}`,
			arbcli.ExitError, `{"version":"unknown","apiVersion":"unknown"}`, "INCOMPATIBLE_SERVER", nil},
		{"redirect", 307, "text/html", `<html>redirect</html>`,
			arbcli.ExitError, `"unknown"`, "HTTP_307", nil},
		{"newer apiVersion is accepted", 200, "application/json", `{"status":"ok","version":"3.0.0","apiVersion":7}`,
			arbcli.ExitOK, `{"version":"3.0.0","apiVersion":7}`, "", nil},
		{"missing apiVersion", 200, "application/json", `{"status":"ok","version":"0.9.0"}`,
			arbcli.ExitError, `{"version":"0.9.0","apiVersion":"unknown"}`, "INCOMPATIBLE_SERVER",
			[]string{"0.9.0", "unknown", cliOnlyTestVersion, "1"}},
		{"older apiVersion", 200, "application/json", `{"status":"ok","apiVersion":0}`,
			arbcli.ExitError, `{"version":"unknown","apiVersion":"unknown"}`, "INCOMPATIBLE_SERVER",
			[]string{"unknown", cliOnlyTestVersion}},
		{"html 503", 503, "text/html", `<html><body>maintenance</body></html>`,
			arbcli.ExitUnavailable, `"unknown"`, "*", nil},
		{"json 403", 403, "application/json", `{"error":"forbidden","code":"FORBIDDEN"}`,
			arbcli.ExitAuth, `"unknown"`, "FORBIDDEN", nil},
		{"malformed 200", 200, "application/json", `{"status":`,
			arbcli.ExitError, `"unknown"`, "INTERNAL", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, n := countingServer(t, tc.status, tc.contentType, tc.body)
			stdout, stderr, code := runCLIOnly(t, srv.URL, false, "version")
			require.Equal(t, tc.exit, code, "stderr: %s", stderr)
			require.Equal(t, int64(1), n.Load(), "arb version sends exactly one request")
			v := decodeVersionOut(t, stdout)
			require.JSONEq(t, tc.server, string(v.Server))
			if tc.code == "" {
				require.Empty(t, stderr)
				return
			}
			got, msg := stderrCode(t, stderr)
			if tc.code != "*" {
				require.Equal(t, tc.code, got)
			}
			require.NotContains(t, stderr, "<html>", "malformed bodies are never dumped")
			for _, m := range tc.mentions {
				require.Contains(t, msg, m)
			}
		})
	}
}

func TestVersionUnreachableExits6AndNamesURL(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()

	stdout, stderr, code := runCLIOnly(t, url, false, "version")

	require.Equal(t, arbcli.ExitUnavailable, code)
	v := decodeVersionOut(t, stdout)
	require.JSONEq(t, `"unknown"`, string(v.Server))
	got, msg := stderrCode(t, stderr)
	require.Equal(t, "UNREACHABLE", got)
	require.Contains(t, msg, url)
}

func TestVersionTerminalOutputIsIndented(t *testing.T) {
	srv, _ := countingServer(t, 200, "application/json", `{"status":"ok","version":"1.4.0","apiVersion":1}`)
	stdout, _, code := runCLIOnly(t, srv.URL, true, "version")
	require.Equal(t, arbcli.ExitOK, code)
	require.Greater(t, strings.Count(stdout, "\n"), 1, "terminal output is re-indented over several lines")
	decodeVersionOut(t, stdout)
}

func TestCommandsJSONInventoryIsCompleteAndPinned(t *testing.T) {
	srv, n := countingServer(t, 200, "application/json", `{}`)
	stdout, stderr, code := runCLIOnly(t, srv.URL, false, "commands", "--json")
	require.Equal(t, arbcli.ExitOK, code, stderr)
	require.Zero(t, n.Load(), "arb commands sends no request")

	var entries []map[string]json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(stdout), &entries))
	table := arbcli.CommandTable()
	require.Len(t, entries, len(table))

	keys := func(m map[string]json.RawMessage) []string {
		var out []string
		for k := range m {
			out = append(out, k)
		}
		sort.Strings(out)
		return out
	}
	elemKeys := func(raw json.RawMessage) [][]string {
		var elems []map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(raw, &elems))
		var out [][]string
		for _, e := range elems {
			out = append(out, keys(e))
		}
		return out
	}
	seen := map[string]bool{}
	for i, e := range entries {
		require.Equal(t, []string{"description", "flags", "inputs", "marker", "path", "positionals", "tool"}, keys(e))
		var path, tool, marker, desc string
		require.NoError(t, json.Unmarshal(e["path"], &path))
		require.NoError(t, json.Unmarshal(e["tool"], &tool))
		require.NoError(t, json.Unmarshal(e["marker"], &marker))
		require.NoError(t, json.Unmarshal(e["description"], &desc))
		require.Equal(t, strings.Join(table[i].Path, " "), path, "inventory order is table order")
		require.Equal(t, table[i].Tool, tool, path)
		require.Equal(t, string(table[i].Marker), marker, path)
		require.NotEmpty(t, desc, path)
		require.Equal(t, table[i].Short, desc, "inventory descriptions come from the command table")
		require.False(t, seen[path], "duplicate command %q", path)
		seen[path] = true
		for _, k := range elemKeys(e["positionals"]) {
			require.Equal(t, []string{"description", "name", "required"}, k, path)
		}
		for _, k := range elemKeys(e["flags"]) {
			require.Equal(t, []string{"description", "name", "required", "type"}, k, path)
		}
		var flags []struct {
			Name string `json:"name"`
		}
		require.NoError(t, json.Unmarshal(e["flags"], &flags))
		flagNames := map[string]bool{}
		for _, f := range flags {
			require.False(t, flagNames[f.Name], path)
			flagNames[f.Name] = true
		}
		for _, name := range []string{"server", "ca-cert", "table"} {
			require.True(t, flagNames[name], "%s omits global --%s", path, name)
		}
		for _, k := range elemKeys(e["inputs"]) {
			require.Equal(t, []string{"env", "flags", "kind", "name", "required"}, k, path)
		}
	}
	require.True(t, seen["version"])
	require.True(t, seen["commands"])
	for _, e := range entries {
		var path, marker string
		require.NoError(t, json.Unmarshal(e["path"], &path))
		require.NoError(t, json.Unmarshal(e["marker"], &marker))
		if path == "version" || path == "commands" {
			require.Equal(t, "cli-only", marker, path)
		}
	}
}

func TestCommandsJSONIgnoresBrokenServerConfiguration(t *testing.T) {
	stdout, stderr, code := runCLIOnly(t, "http://user:SYNTHETIC-PW@example.invalid", false, "commands", "--json")
	require.Equal(t, arbcli.ExitOK, code, stderr)
	require.True(t, json.Valid([]byte(stdout)))
	require.Empty(t, stderr)
}

func TestVersionSelectionFailureStillPrintsCLI(t *testing.T) {
	stdout, stderr, code := runCLIOnly(t, "http://user:SYNTHETIC-PW@example.invalid", false, "version")
	require.Equal(t, arbcli.ExitUsage, code)
	require.Equal(t, cliOnlyTestVersion, decodeVersionOut(t, stdout).CLI.Version)
	require.NotContains(t, stderr, "SYNTHETIC-PW")
}

func TestCommandsJSONGoldenEntry(t *testing.T) {
	stdout, stderr, code := runCLIOnly(t, "", false, "commands", "--json")
	require.Equal(t, arbcli.ExitOK, code, stderr)
	var entries []json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(stdout), &entries))
	var got json.RawMessage
	for _, raw := range entries {
		var head struct {
			Path string `json:"path"`
		}
		require.NoError(t, json.Unmarshal(raw, &head))
		if head.Path == "workflow files write" {
			got = raw
		}
	}
	require.NotNil(t, got, "workflow files write is in the inventory")
	golden := filepath.Join("testdata", "commands-workflow-files-write.golden.json")
	if os.Getenv("ARB_UPDATE_GOLDEN") == "1" {
		var buf bytes.Buffer
		require.NoError(t, json.Indent(&buf, got, "", "  "))
		require.NoError(t, os.WriteFile(golden, append(buf.Bytes(), '\n'), 0o644))
	}
	want, err := os.ReadFile(golden)
	require.NoError(t, err)
	require.JSONEq(t, string(want), string(got))
}

func TestCommandsJSONDescribesSecretsAndInputs(t *testing.T) {
	stdout, _, code := runCLIOnly(t, "", false, "commands", "--json")
	require.Equal(t, arbcli.ExitOK, code)
	type input struct {
		Name     string   `json:"name"`
		Kind     string   `json:"kind"`
		Flags    []string `json:"flags"`
		Env      string   `json:"env"`
		Required bool     `json:"required"`
	}
	var entries []struct {
		Path   string  `json:"path"`
		Inputs []input `json:"inputs"`
		Flags  []struct {
			Name string `json:"name"`
		} `json:"flags"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &entries))
	byPath := map[string][]input{}
	for _, e := range entries {
		byPath[e.Path] = e.Inputs
		for _, f := range e.Flags {
			require.NotEqual(t, "api-key", f.Name, "%s lists a secret value flag", e.Path)
		}
	}
	require.Contains(t, byPath["connection create"], input{Name: "base_url", Kind: "url", Flags: []string{"base-url", "base-url-file"}, Env: "", Required: true})
	require.Contains(t, byPath["connection create"], input{Name: "api_key", Kind: "secret", Flags: []string{"api-key-file"}, Env: "ARB_API_KEY", Required: true})
	require.Contains(t, byPath["instance trigger"], input{Name: "variables", Kind: "inputs", Flags: []string{"input", "inputs-json"}, Env: "", Required: false})
	require.Contains(t, byPath["workflow create"], input{Name: "manifest", Kind: "document", Flags: []string{"file"}, Env: "", Required: true})
}

func TestCommandsJSONConnectionURLAlternatives(t *testing.T) {
	stdout, stderr, code := runCLIOnly(t, "", false, "commands", "--json")
	require.Equal(t, arbcli.ExitOK, code, stderr)
	var entries []struct {
		Path  string `json:"path"`
		Flags []struct {
			Name        string `json:"name"`
			Type        string `json:"type"`
			Required    bool   `json:"required"`
			Description string `json:"description"`
		} `json:"flags"`
		Inputs []struct {
			Name     string   `json:"name"`
			Kind     string   `json:"kind"`
			Flags    []string `json:"flags"`
			Env      string   `json:"env"`
			Required bool     `json:"required"`
		} `json:"inputs"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &entries))
	for _, path := range []string{"connection create", "connection update"} {
		t.Run(path, func(t *testing.T) {
			found := false
			for _, e := range entries {
				if e.Path != path {
					continue
				}
				found = true
				var urlInputs int
				for _, input := range e.Inputs {
					if input.Name != "base_url" {
						continue
					}
					urlInputs++
					require.Equal(t, "url", input.Kind)
					require.Equal(t, []string{"base-url", "base-url-file"}, input.Flags)
					require.Empty(t, input.Env)
					require.True(t, input.Required, "one of the alternatives is required")
				}
				require.Equal(t, 1, urlInputs, "URL alternatives form one logical input")
				for _, name := range []string{"base-url", "base-url-file"} {
					var count int
					for _, flag := range e.Flags {
						if flag.Name != name {
							continue
						}
						count++
						require.False(t, flag.Required, "neither alternative is individually required")
						if name == "base-url" {
							require.Equal(t, "string", flag.Type)
							for _, text := range []string{"credential-free", "--base-url-file", "credentials/query/fragment"} {
								require.Contains(t, flag.Description, text)
							}
						} else {
							require.Equal(t, "path", flag.Type)
							require.Contains(t, flag.Description, "mutually exclusive")
						}
					}
					require.Equal(t, 1, count, "each physical flag appears once")
				}
			}
			require.True(t, found, "connection command must be present")
		})
	}
}

func TestHelpOnEveryCommand(t *testing.T) {
	srv, n := countingServer(t, 200, "application/json", `{}`)
	stdout, stderr, code := runCLIOnly(t, srv.URL, false, "--help")
	require.Equal(t, arbcli.ExitOK, code, stderr)
	require.NotEmpty(t, strings.TrimSpace(stdout), "root help")

	inv, _, code := runCLIOnly(t, "", false, "commands", "--json")
	require.Equal(t, arbcli.ExitOK, code)
	var entries []struct {
		Path        string `json:"path"`
		Description string `json:"description"`
		Flags       []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
		} `json:"flags"`
	}
	require.NoError(t, json.Unmarshal([]byte(inv), &entries))
	for _, e := range entries {
		t.Run(e.Path, func(t *testing.T) {
			args := append(strings.Fields(e.Path), "--help")
			stdout, stderr, code := runCLIOnly(t, srv.URL, false, args...)
			require.Equal(t, arbcli.ExitOK, code, stderr)
			require.NotEmpty(t, strings.TrimSpace(stdout))
			require.Contains(t, stdout, e.Description)
			for _, f := range e.Flags {
				require.Contains(t, stdout, "--"+f.Name, "help and inventory disagree on a flag")
				if (e.Path == "connection create" || e.Path == "connection update") && (f.Name == "base-url" || f.Name == "base-url-file") {
					require.Contains(t, stdout, f.Description, "help must explain safe URL alternatives")
				}
			}
		})
	}
	require.Zero(t, n.Load(), "--help sends no request")
}
