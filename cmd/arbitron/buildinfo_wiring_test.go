package main

import (
	"bytes"
	"context"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/buildinfo"
)

// buildinfoPkg is the -X target prefix every release build stamps.
const buildinfoPkg = "github.com/arbitron/arbitron/adapter/buildinfo"

// mcpInitializeVersion sends a real JSON-RPC initialize through the server and
// returns the reported serverInfo.version.
func mcpInitializeVersion(t *testing.T, handle func(context.Context, json.RawMessage) any) string {
	t.Helper()
	msg := json.RawMessage(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"buildinfo-test","version":"1"}}}`)
	raw, err := json.Marshal(handle(context.Background(), msg))
	require.NoError(t, err)
	var resp struct {
		Result struct {
			ServerInfo struct {
				Name    string `json:"name"`
				Version string `json:"version"`
			} `json:"serverInfo"`
		} `json:"result"`
	}
	require.NoError(t, json.Unmarshal(raw, &resp), "%s", raw)
	require.Equal(t, "arbitron", resp.Result.ServerInfo.Name, "%s", raw)
	return resp.Result.ServerInfo.Version
}

// Success + wiring: the composition-root constructor reports the build-info
// version (not the old "0.1.0" literal) and registers the production tools.
func TestNewMCPServer_ReportsBuildinfoVersionAndRegistersTools(t *testing.T) {
	ds, _ := bootGroupAuthoringStack(t)
	old := buildinfo.Version
	t.Cleanup(func() { buildinfo.Version = old })
	buildinfo.Version = "9.9.9-wiring"

	srv := newMCPServer(ds)
	got := mcpInitializeVersion(t, func(ctx context.Context, m json.RawMessage) any { return srv.MCPServer().HandleMessage(ctx, m) })
	assert.Equal(t, "9.9.9-wiring", got)

	res := callMCPTool(t, srv, adminCtxForLocalUser(t, ds), "workflow_list", map[string]any{})
	require.False(t, res.IsError, "workflow_list must be registered: %s", mcpText(t, res))
	var workflows []struct {
		Name string `json:"name"`
	}
	require.NoError(t, json.Unmarshal([]byte(mcpText(t, res)), &workflows))
	names := make([]string, 0, len(workflows))
	for _, wf := range workflows {
		names = append(names, wf.Name)
	}
	assert.Contains(t, names, "group-child", "workflow_list must read the real stack's seeded workflows")
	assert.Contains(t, names, "legacy-orphan")
	assert.NotContains(t, names, "hidden-child", "workflow_list must retain caller scoping")
}

// Edge: an unstamped test binary reports the dev sentinel in the handshake.
func TestNewMCPServer_UnstampedReportsDev(t *testing.T) {
	ds, _ := bootGroupAuthoringStack(t)
	srv := newMCPServer(ds)
	got := mcpInitializeVersion(t, func(ctx context.Context, m json.RawMessage) any { return srv.MCPServer().HandleMessage(ctx, m) })
	assert.Equal(t, "dev", got)
}

// The root's Cobra field must follow non-default metadata, not just happen to
// agree with buildinfo in an unstamped test binary.
func TestRootCommand_TracksStampedBuildinfo(t *testing.T) {
	old := buildinfo.Version
	t.Cleanup(func() { buildinfo.Version = old })
	buildinfo.Version = "4.5.6-root"

	root := newRootCmd()
	assert.Equal(t, "4.5.6-root", root.Version)
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs([]string{"--version"})
	require.NoError(t, root.Execute())
	assert.Contains(t, out.String(), "arbitron 4.5.6-root (commit ")
}

// Wiring: both serving entrypoints construct the MCP server ONLY through
// newMCPServer, and no hard-coded version literal survives in main.go.
func TestComposition_ServeAndMCPUseNewMCPServer(t *testing.T) {
	t.Parallel()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "main.go", nil, 0)
	require.NoError(t, err)
	calls := map[string][]string{} // func name -> called selector/ident names
	ast.Inspect(file, func(n ast.Node) bool {
		fn, ok := n.(*ast.FuncDecl)
		if !ok {
			return true
		}
		ast.Inspect(fn.Body, func(m ast.Node) bool {
			call, ok := m.(*ast.CallExpr)
			if !ok {
				return true
			}
			switch f := call.Fun.(type) {
			case *ast.Ident:
				calls[fn.Name.Name] = append(calls[fn.Name.Name], f.Name)
			case *ast.SelectorExpr:
				calls[fn.Name.Name] = append(calls[fn.Name.Name], f.Sel.Name)
			}
			return true
		})
		return false
	})
	for _, entry := range []string{"runServe", "runMCP"} {
		assert.Contains(t, calls[entry], "newMCPServer", "%s must build its MCP server with newMCPServer", entry)
		assert.NotContains(t, calls[entry], "NewServerWithDeps", "%s must not construct the MCP server directly", entry)
	}
	for name, names := range calls {
		if name == "newMCPServer" {
			continue
		}
		assert.NotContains(t, names, "NewServerWithDeps", "only newMCPServer may call NewServerWithDeps (found in %s)", name)
	}
	src, err := os.ReadFile("main.go")
	require.NoError(t, err)
	assert.NotContains(t, string(src), `"0.1.0"`, "the MCP version literal must be gone")
}

// Wiring: the release build paths stamp adapter/buildinfo, never package main.
func TestReleaseLdflags_TargetBuildinfo(t *testing.T) {
	t.Parallel()
	makefile, err := os.ReadFile(filepath.Join("..", "..", "Makefile"))
	require.NoError(t, err)
	mk := string(makefile)
	assert.Contains(t, mk, "BUILDINFO_PKG := "+buildinfoPkg)
	assert.Contains(t, mk, "-X $(BUILDINFO_PKG).Version=$(VERSION) -X $(BUILDINFO_PKG).Commit=$(COMMIT) -X $(BUILDINFO_PKG).Date=$(DATE)")
	assert.NotContains(t, mk, "-X main.")

	workflow, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "build.yml"))
	require.NoError(t, err)
	wf := string(workflow)
	assert.Contains(t, wf, "pkg="+buildinfoPkg)
	assert.Contains(t, wf, "-X $pkg.Version=main-${GITHUB_SHA:0:12}")
	assert.Contains(t, wf, "-X $pkg.Commit=$GITHUB_SHA")
	assert.Contains(t, wf, "-X $pkg.Date=$date")
	for _, binary := range []string{"arbitron", "arb"} {
		assert.Contains(t, wf, `go build -trimpath -ldflags "$ldflags" -o "$out/`+binary+`" ./cmd/`+binary)
	}
	assert.NotContains(t, wf, "-X main.")
}

// buildStampedArbitron compiles the shipped binary with the release -X flags.
func buildStampedArbitron(t *testing.T, version, commit, date string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "arbitron")
	ldflags := strings.Join([]string{
		"-X " + buildinfoPkg + ".Version=" + version,
		"-X " + buildinfoPkg + ".Commit=" + commit,
		"-X " + buildinfoPkg + ".Date=" + date,
	}, " ")
	out, err := exec.Command("go", "build", "-ldflags", ldflags, "-o", path, ".").CombinedOutput()
	require.NoError(t, err, "%s", out)
	return path
}

// Success end-to-end: a binary stamped exactly like `make dist` prints the
// stamped line and reports the stamped version from BOTH stdio entrypoints
// (runMCP and runServe --mcp-stdio).
func TestStampedBinary_VersionAndMCPHandshake(t *testing.T) {
	bin := buildStampedArbitron(t, "7.7.7-stamped", "abc1234", "2026-12-04T00:00:00Z")

	for _, arg := range []string{"version", "--version"} {
		t.Run(arg, func(t *testing.T) {
			out, err := exec.Command(bin, arg).CombinedOutput()
			require.NoError(t, err, "%s", out)
			assert.Equal(t, "arbitron 7.7.7-stamped (commit abc1234, built 2026-12-04T00:00:00Z)\n", string(out))
		})
	}

	for _, args := range [][]string{{"mcp"}, {"serve", "--mcp-stdio"}} {
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			e := newLayoutE2EEnv(t, layoutE2EOptions{})
			p := startLayoutStdioArgs(t, bin, e, args...)
			p.send(t, map[string]any{"jsonrpc": "2.0", "id": "init", "method": "initialize", "params": map[string]any{
				"protocolVersion": "2024-11-05", "capabilities": map[string]any{},
				"clientInfo": map[string]any{"name": "buildinfo-test", "version": "1"},
			}})
			var result struct {
				ServerInfo struct {
					Version string `json:"version"`
				} `json:"serverInfo"`
			}
			require.NoError(t, json.Unmarshal(p.response(t, "init"), &result))
			assert.Equal(t, "7.7.7-stamped", result.ServerInfo.Version)
			require.NoError(t, p.input.Close())
			if args[0] == "serve" {
				// EOF ends only the stdio transport; the server stops on a signal.
				require.NoError(t, p.cmd.Process.Signal(os.Interrupt))
			}
			for line := range p.lines {
				decodeLayoutStdioFrame(t, line)
			}
			require.NoError(t, <-p.scanErr)
			err := p.cmd.Wait()
			p.waited = true
			require.NoError(t, err, "%s", p.stderr.String())
		})
	}
}
