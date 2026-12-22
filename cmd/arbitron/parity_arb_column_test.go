package main

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"testing"

	gomcp "github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apiparity"
	"github.com/arbitron/arbitron/adapter/arbcli"
)

// arbTokenExclusion is the permanent CLI exclusion for token management
// (owner decision DEP-TOKEN-POLICY, 2026-12-04).
const arbTokenExclusion = "spec non-goal: token management"

var arbTokenExcludedRows = map[string]bool{"token_create": true, "token_list": true, "token_revoke": true}

// arbColumnViolations checks command coverage and live argument mappings.
func arbColumnViolations(tools map[string]gomcp.Tool, rows []apiparity.Row, cmds []arbcli.Command, allowMissing map[string]string) []string {
	var out []string
	bad := func(format string, a ...any) { out = append(out, fmt.Sprintf(format, a...)) }

	rowByTool := map[string]apiparity.Row{}
	for _, r := range rows {
		rowByTool[r.Tool] = r
	}
	byTool := map[string][]arbcli.Command{}
	for _, c := range cmds {
		path := strings.Join(c.Path, " ")
		switch {
		case c.Tool == "" && c.Marker != arbcli.MarkerCLIOnly:
			bad("command %q names no parity row and is not cli-only", path)
		case c.Tool == "":
		case c.Marker == arbcli.MarkerCLIOnly:
			bad("cli-only command %q must not name tool %s", path, c.Tool)
		default:
			r, ok := rowByTool[c.Tool]
			switch {
			case !ok:
				bad("command %q names %s, which is not a parity row", path, c.Tool)
			case r.Exempt != "":
				bad("command %q names exempt row %s (%s)", path, c.Tool, r.Exempt)
			default:
				byTool[c.Tool] = append(byTool[c.Tool], c)
			}
		}
	}

	for tool := range allowMissing {
		r, ok := rowByTool[tool]
		switch {
		case !ok || r.Exempt != "":
			bad("allowance %s names no parity row", tool)
		case len(byTool[tool]) > 0:
			bad("allowance %s is stale: the row has an arb command; delete the entry", tool)
		}
	}

	for _, r := range rows {
		if r.Exempt != "" {
			continue
		}
		got := byTool[r.Tool]
		gated := arbTokenExcludedRows[r.Tool] && r.CLIExclusion == arbTokenExclusion
		switch {
		case gated && len(got) > 0:
			bad("row %s is CLI-excluded (%s) and must have no arb command, has %d", r.Tool, arbTokenExclusion, len(got))
			continue
		case gated:
			continue
		case len(got) == 0:
			if _, ok := allowMissing[r.Tool]; !ok {
				bad("row %s has no arb command", r.Tool)
			}
			continue
		case len(got) > 1:
			bad("row %s has %d arb commands, want exactly one", r.Tool, len(got))
			continue
		}
		tool, ok := tools[r.Tool]
		if !ok {
			bad("row %s has an arb command but no live MCP tool", r.Tool)
			continue
		}
		out = append(out, arbArgViolations(got[0], tool, r)...)
	}
	sort.Strings(out)
	return out
}

// assertArbColumn checks the live MCP tools, parity rows and arb command table.
func assertArbColumn(t *testing.T, allowMissing map[string]string) {
	t.Helper()
	ds, _ := bootGroupAuthoringStack(t)
	tools := map[string]gomcp.Tool{}
	for _, tool := range newMCPServer(ds).ListTools() {
		tools[tool.Name] = tool
	}
	rows := apiparity.Rows()
	cmds := arbcli.CommandTable()
	require.NotEmpty(t, tools, "no live MCP tools")
	require.NotEmpty(t, rows, "no parity rows")
	require.NotEmpty(t, cmds, "no arb commands")
	require.Empty(t, arbColumnViolations(tools, rows, cmds, allowMissing))

	var gated, allowed []string
	for _, r := range rows {
		if arbTokenExcludedRows[r.Tool] && r.CLIExclusion == arbTokenExclusion {
			gated = append(gated, r.Tool)
		}
	}
	for tool, until := range allowMissing {
		allowed = append(allowed, tool+" (until "+until+")")
	}
	sort.Strings(gated)
	sort.Strings(allowed)
	t.Logf("arb column: %d commands over %d parity rows; temporary allowance: %v; CLI exclusion (%s), no command: %v",
		len(cmds), len(rows), allowed, arbTokenExclusion, gated)
}

var arbColumnTestAllowance = map[string]string{"interactive_send_message": "phase 4 task 4"}

// arbColumnFixture returns a small, fully consistent tools/rows/commands set.
// Each call returns fresh values that a test case may mutate.
func arbColumnFixture() (map[string]gomcp.Tool, []apiparity.Row, []arbcli.Command) {
	tools := map[string]gomcp.Tool{
		"demo_get": gomcp.NewTool("demo_get", gomcp.WithDescription("Get a demo"),
			gomcp.WithString("name", gomcp.Required(), gomcp.Description("Demo name")),
			gomcp.WithNumber("limit", gomcp.Description("Page size"))),
		"demo_create": gomcp.NewTool("demo_create", gomcp.WithDescription("Create a demo"),
			gomcp.WithString("name", gomcp.Required(), gomcp.Description("Demo name")),
			gomcp.WithString("api_key", gomcp.Required(), gomcp.Description("Provider key")),
			gomcp.WithString("variables", gomcp.Description("JSON-encoded inputs"))),
		"demo_watch": gomcp.NewTool("demo_watch", gomcp.WithDescription("Watch a demo"),
			gomcp.WithString("name", gomcp.Required(), gomcp.Description("Demo name")),
			gomcp.WithString("nodeId", gomcp.Description("Optional node"))),
		"interactive_send_message": gomcp.NewTool("interactive_send_message", gomcp.WithDescription("Send"),
			gomcp.WithString("instanceId", gomcp.Required(), gomcp.Description("Instance"))),
		"token_list": gomcp.NewTool("token_list", gomcp.WithDescription("List tokens")),
	}
	rows := []apiparity.Row{
		{Tool: "demo_get", REST: []apiparity.Binding{{Method: "GET", Path: "/demos/{name}", Result: apiparity.ResultJSON}}},
		{Tool: "demo_create", REST: []apiparity.Binding{{Method: "POST", Path: "/demos", Result: apiparity.ResultJSON}}},
		{Tool: "demo_watch", REST: []apiparity.Binding{
			{Method: "GET", Path: "/demos/{name}/nodes", Result: apiparity.ResultJSON},
			{Method: "GET", Path: "/demos/{name}/nodes/{nodeId}", Result: apiparity.ResultJSON},
		}},
		{Tool: "interactive_send_message", REST: []apiparity.Binding{{Method: "POST", Path: "/instances/{id}/interact/messages", Result: apiparity.ResultAccepted, Role: "accept"}}},
		{Tool: "token_list", CLIExclusion: "spec non-goal: token management", REST: []apiparity.Binding{{Method: "GET", Path: "/tokens", Result: apiparity.ResultJSON}}},
		{Tool: "instance_subscribe", Exempt: "removed: websocket subscription replaced by REST + websocket stream"},
	}
	noop := func(context.Context, *arbcli.RunContext, []string) error { return nil }
	cmds := []arbcli.Command{
		{Path: []string{"demo", "get"}, Tool: "demo_get", Short: "Get a demo", Args: []arbcli.Arg{
			{Name: "name", Type: "string", Required: true, Description: "Demo name", Source: arbcli.SourcePositional, Dest: arbcli.DestPath, DestName: "name"},
			{Name: "limit", Type: "number", Description: "Page size", Source: arbcli.SourceWindow, Flag: "limit", Dest: arbcli.DestQuery, DestName: "limit"},
		}},
		{Path: []string{"demo", "create"}, Tool: "demo_create", Short: "Create a demo", Args: []arbcli.Arg{
			{Name: "name", Type: "string", Required: true, Description: "Demo name", Source: arbcli.SourcePositional, Dest: arbcli.DestBody, DestName: "name"},
			{Name: "api_key", Type: "string", Required: true, Description: "Provider key", Source: arbcli.SourceSecret, Flag: "api-key-file", EnvVar: "ARB_API_KEY", Dest: arbcli.DestBody, DestName: "apiKey"},
			{Name: "variables", Type: "object", Description: "Inputs", Source: arbcli.SourceInputs, Dest: arbcli.DestBody, DestName: "variables", Conversion: arbcli.ConvJSONString},
		}},
		{Path: []string{"demo", "watch"}, Tool: "demo_watch", Marker: arbcli.MarkerComposite, Short: "Watch a demo", Run: noop, Args: []arbcli.Arg{
			{Name: "name", Type: "string", Required: true, Description: "Demo name", Source: arbcli.SourcePositional, Dest: arbcli.DestPath, DestName: "name"},
			{Name: "nodeId", Type: "string", Description: "Optional node", Source: arbcli.SourcePositional, Dest: arbcli.DestNone, DestName: "nodeId"},
			{Name: "timeout", Type: "string", Description: "Local wait bound", Source: arbcli.SourceFlag, Flag: "timeout", Dest: arbcli.DestNone},
		}},
		{Path: []string{"version"}, Marker: arbcli.MarkerCLIOnly, Short: "Print versions", Run: noop},
	}
	return tools, rows, cmds
}

func arbFixtureCommand(t *testing.T, cmds []arbcli.Command, path string) *arbcli.Command {
	t.Helper()
	for i := range cmds {
		if strings.Join(cmds[i].Path, " ") == path {
			return &cmds[i]
		}
	}
	t.Fatalf("fixture has no command %q", path)
	return nil
}

func arbFixtureArg(t *testing.T, c *arbcli.Command, name string) *arbcli.Arg {
	t.Helper()
	for i := range c.Args {
		if c.Args[i].Name == name {
			return &c.Args[i]
		}
	}
	t.Fatalf("fixture command %v has no arg %q", c.Path, name)
	return nil
}

func TestArbColumnAcceptsConsistentTable(t *testing.T) {
	t.Parallel()
	tools, rows, cmds := arbColumnFixture()
	require.Empty(t, arbColumnViolations(tools, rows, cmds, arbColumnTestAllowance),
		"positional ids, a secret file/env source, JSON-string inputs, list windows, a composite's optional id and local flag, the allowance, the token gate and an exempt row are all accepted")
}

func TestArbColumnViolations(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		mutate func(t *testing.T, tools map[string]gomcp.Tool, rows *[]apiparity.Row, cmds *[]arbcli.Command, allow map[string]string)
		want   string
	}{
		{"unallowed row without command", func(t *testing.T, _ map[string]gomcp.Tool, _ *[]apiparity.Row, cmds *[]arbcli.Command, _ map[string]string) {
			*cmds = (*cmds)[1:] // drops demo get
		}, "row demo_get has no arb command"},
		{"two commands for one row", func(t *testing.T, _ map[string]gomcp.Tool, _ *[]apiparity.Row, cmds *[]arbcli.Command, _ map[string]string) {
			dup := *arbFixtureCommand(t, *cmds, "demo get")
			dup.Path = []string{"demo", "fetch"}
			*cmds = append(*cmds, dup)
		}, "row demo_get has 2 arb commands, want exactly one"},
		{"unknown row", func(t *testing.T, _ map[string]gomcp.Tool, _ *[]apiparity.Row, cmds *[]arbcli.Command, _ map[string]string) {
			*cmds = append(*cmds, arbcli.Command{Path: []string{"demo", "zap"}, Tool: "demo_zap", Short: "Zap"})
		}, `command "demo zap" names demo_zap, which is not a parity row`},
		{"tool-less command not cli-only", func(t *testing.T, _ map[string]gomcp.Tool, _ *[]apiparity.Row, cmds *[]arbcli.Command, _ map[string]string) {
			arbFixtureCommand(t, *cmds, "version").Marker = arbcli.MarkerNone
		}, `command "version" names no parity row and is not cli-only`},
		{"cli-only command naming a tool", func(t *testing.T, _ map[string]gomcp.Tool, _ *[]apiparity.Row, cmds *[]arbcli.Command, _ map[string]string) {
			arbFixtureCommand(t, *cmds, "version").Tool = "demo_get"
		}, `cli-only command "version" must not name tool demo_get`},
		{"command for exempt row", func(t *testing.T, _ map[string]gomcp.Tool, _ *[]apiparity.Row, cmds *[]arbcli.Command, _ map[string]string) {
			*cmds = append(*cmds, arbcli.Command{Path: []string{"instance", "subscribe"}, Tool: "instance_subscribe", Short: "Subscribe"})
		}, `command "instance subscribe" names exempt row instance_subscribe`},
		{"row without live MCP tool", func(t *testing.T, tools map[string]gomcp.Tool, _ *[]apiparity.Row, _ *[]arbcli.Command, _ map[string]string) {
			delete(tools, "demo_get")
		}, "row demo_get has an arb command but no live MCP tool"},
		{"unmapped MCP argument", func(t *testing.T, _ map[string]gomcp.Tool, _ *[]apiparity.Row, cmds *[]arbcli.Command, _ map[string]string) {
			c := arbFixtureCommand(t, *cmds, "demo get")
			c.Args = c.Args[:1] // drops limit
		}, "MCP argument limit of demo_get has no command Arg"},
		{"arg without REST destination", func(t *testing.T, _ map[string]gomcp.Tool, _ *[]apiparity.Row, cmds *[]arbcli.Command, _ map[string]string) {
			arbFixtureArg(t, arbFixtureCommand(t, *cmds, "demo get"), "limit").Dest = arbcli.DestNone
		}, "arg limit has no REST destination"},
		{"composite local control that shadows nothing but is generic", func(t *testing.T, _ map[string]gomcp.Tool, _ *[]apiparity.Row, cmds *[]arbcli.Command, _ map[string]string) {
			c := arbFixtureCommand(t, *cmds, "demo get")
			c.Args = append(c.Args, arbcli.Arg{Name: "timeout", Type: "string", Description: "Local wait bound", Source: arbcli.SourceFlag, Flag: "timeout", Dest: arbcli.DestNone})
		}, "arg timeout is not an argument of MCP tool demo_get"},
		{"secret as a value flag", func(t *testing.T, _ map[string]gomcp.Tool, _ *[]apiparity.Row, cmds *[]arbcli.Command, _ map[string]string) {
			a := arbFixtureArg(t, arbFixtureCommand(t, *cmds, "demo create"), "api_key")
			a.Source, a.Flag, a.EnvVar = arbcli.SourceFlag, "api-key", ""
		}, "secret arg api_key must use a file/stdin/environment source"},
		{"JSON string without conversion", func(t *testing.T, _ map[string]gomcp.Tool, _ *[]apiparity.Row, cmds *[]arbcli.Command, _ map[string]string) {
			arbFixtureArg(t, arbFixtureCommand(t, *cmds, "demo create"), "variables").Conversion = arbcli.ConvNone
		}, "arg variables is a JSON-encoded MCP string and must declare ConvJSONString"},
		{"type mismatch", func(t *testing.T, _ map[string]gomcp.Tool, _ *[]apiparity.Row, cmds *[]arbcli.Command, _ map[string]string) {
			arbFixtureArg(t, arbFixtureCommand(t, *cmds, "demo get"), "limit").Type = "boolean"
		}, `arg limit has type "boolean"`},
		{"required mismatch", func(t *testing.T, _ map[string]gomcp.Tool, _ *[]apiparity.Row, cmds *[]arbcli.Command, _ map[string]string) {
			arbFixtureArg(t, arbFixtureCommand(t, *cmds, "demo create"), "variables").Required = true
		}, "arg variables required=true, MCP schema required=false"},
		{"token row with a command", func(t *testing.T, _ map[string]gomcp.Tool, _ *[]apiparity.Row, cmds *[]arbcli.Command, _ map[string]string) {
			*cmds = append(*cmds, arbcli.Command{Path: []string{"token", "list"}, Tool: "token_list", Short: "List tokens"})
		}, "row token_list is CLI-excluded (spec non-goal: token management) and must have no arb command, has 1"},
		{"token row without its gate", func(t *testing.T, _ map[string]gomcp.Tool, rows *[]apiparity.Row, _ *[]arbcli.Command, _ map[string]string) {
			for i := range *rows {
				if (*rows)[i].Tool == "token_list" {
					(*rows)[i].CLIExclusion = ""
				}
			}
		}, "row token_list has no arb command"},
		{"stale allowance", func(t *testing.T, _ map[string]gomcp.Tool, _ *[]apiparity.Row, _ *[]arbcli.Command, allow map[string]string) {
			allow["demo_gone"] = "nowhere"
		}, "allowance demo_gone names no parity row"},
		{"allowance now satisfied", func(t *testing.T, _ map[string]gomcp.Tool, _ *[]apiparity.Row, cmds *[]arbcli.Command, _ map[string]string) {
			*cmds = append(*cmds, arbcli.Command{Path: []string{"interactive", "send"}, Tool: "interactive_send_message", Marker: arbcli.MarkerComposite, Short: "Send",
				Run:  func(context.Context, *arbcli.RunContext, []string) error { return nil },
				Args: []arbcli.Arg{{Name: "instanceId", Type: "string", Required: true, Description: "Instance", Source: arbcli.SourcePositional, Dest: arbcli.DestPath, DestName: "id"}}})
		}, "allowance interactive_send_message is stale: the row has an arb command; delete the entry"},
		{"no allowance", func(t *testing.T, _ map[string]gomcp.Tool, _ *[]apiparity.Row, _ *[]arbcli.Command, allow map[string]string) {
			delete(allow, "interactive_send_message")
		}, "row interactive_send_message has no arb command"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tools, rows, cmds := arbColumnFixture()
			allow := map[string]string{}
			for k, v := range arbColumnTestAllowance {
				allow[k] = v
			}
			c.mutate(t, tools, &rows, &cmds, allow)
			got := arbColumnViolations(tools, rows, cmds, allow)
			require.NotEmpty(t, got, "the defect was not reported")
			require.True(t, strings.Contains(strings.Join(got, "\n"), c.want), "want %q in:\n%s", c.want, strings.Join(got, "\n"))
		})
	}
}

func TestArbColumnViolationsAreSortedAndComplete(t *testing.T) {
	t.Parallel()
	tools, rows, cmds := arbColumnFixture()
	delete(tools, "demo_get")
	cmds = append(cmds, arbcli.Command{Path: []string{"demo", "zap"}, Tool: "demo_zap", Short: "Zap"})
	got := arbColumnViolations(tools, rows, cmds, arbColumnTestAllowance)
	require.Len(t, got, 2, "every defect is reported, not only the first: %v", got)
	require.True(t, sort.StringsAreSorted(got), "stable order for readable diffs")
	require.Equal(t, fmt.Sprint(got), fmt.Sprint(arbColumnViolations(tools, rows, cmds, arbColumnTestAllowance)), "deterministic")
}
