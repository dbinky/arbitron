package apiparity_test

import (
	"go/parser"
	"go/token"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/arbitron/arbitron/adapter/apiparity"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var validMethods = map[string]bool{"GET": true, "POST": true, "PUT": true, "DELETE": true}

func TestRows_SortedUniqueAndBindingsXorExemption(t *testing.T) {
	rows := apiparity.Rows()
	require.NotEmpty(t, rows)
	names := make([]string, len(rows))
	seen := map[string]bool{}
	for i, r := range rows {
		names[i] = r.Tool
		require.NotEmpty(t, r.Tool)
		assert.False(t, seen[r.Tool], "duplicate row %s", r.Tool)
		seen[r.Tool] = true
		hasREST, hasExempt := len(r.REST) > 0, strings.TrimSpace(r.Exempt) != ""
		assert.True(t, hasREST != hasExempt, "%s must have REST bindings XOR an exemption reason", r.Tool)
	}
	assert.True(t, sort.StringsAreSorted(names), "rows are kept in tool-name order")
}

func TestRows_BindingsWellFormed(t *testing.T) {
	for _, r := range apiparity.Rows() {
		for _, b := range r.REST {
			assert.True(t, validMethods[b.Method], "%s: method %q", r.Tool, b.Method)
			assert.True(t, strings.HasPrefix(b.Path, "/"), "%s: path %q is relative to /api/v1 and starts with /", r.Tool, b.Path)
			assert.False(t, strings.HasPrefix(b.Path, "/api/"), "%s: path %q must not repeat /api/v1", r.Tool, b.Path)
			assert.False(t, strings.HasSuffix(b.Path, "/") && b.Path != "/", "%s: no trailing slash in %q", r.Tool, b.Path)
			assert.NotContains(t, b.Path, "?", "%s: queries go in Binding.Query", r.Tool)
			assert.Contains(t, []string{"", apiparity.CanonicalQuery}, b.Query, r.Tool)
			assert.Contains(t, []string{"", "accept", "result"}, b.Role, r.Tool)
			switch b.Role {
			case "accept":
				assert.Equal(t, apiparity.ResultAccepted, b.Result, r.Tool)
			default:
				assert.Equal(t, apiparity.ResultJSON, b.Result, "%s: non-accept bindings are canonical JSON", r.Tool)
			}
		}
	}
}

func TestRows_GenericRowsHaveOneRoleLessBinding(t *testing.T) {
	for _, r := range apiparity.Rows() {
		if r.Exempt != "" || r.Tool == "interactive_send_message" {
			continue
		}
		n := 0
		for _, b := range r.REST {
			if b.Role == "" {
				n++
			}
		}
		if r.Tool == "workflow_group_get" {
			require.Equal(t, 2, n)
			assert.Equal(t, "/workflows/{name}/groups/{nodeId}", r.REST[0].Path, "the node-specific binding comes first")
			assert.Equal(t, "/workflows/{name}/groups", r.REST[1].Path, "omitted nodeId lists every group")
			continue
		}
		assert.Equal(t, 1, n, "%s", r.Tool)
	}
}

func TestRows_InteractiveSendHasAcceptAndResult(t *testing.T) {
	row, ok := apiparity.Lookup("interactive_send_message")
	require.True(t, ok)
	assert.Equal(t, []apiparity.Binding{
		{Method: "POST", Path: "/instances/{id}/interact/messages", Result: apiparity.ResultAccepted, Role: "accept"},
		{Method: "GET", Path: "/instances/{id}/interact/turns/{turnId}", Result: apiparity.ResultJSON, Role: "result"},
	}, row.REST)
	assert.NotEmpty(t, row.Note)
}

func TestRows_CLIExclusionOnlyOnTokenRows(t *testing.T) {
	gated := map[string]string{}
	for _, r := range apiparity.Rows() {
		if r.CLIExclusion != "" {
			gated[r.Tool] = r.CLIExclusion
		}
	}
	assert.Equal(t, map[string]string{
		"token_create": "spec non-goal: token management",
		"token_list":   "spec non-goal: token management",
		"token_revoke": "spec non-goal: token management",
	}, gated)
}

func TestRows_SubscribeRowsAreTheRemovedTools(t *testing.T) {
	var exempt []string
	for _, r := range apiparity.Rows() {
		if r.Exempt != "" {
			exempt = append(exempt, r.Tool)
			assert.Equal(t, "removed in phase 5", r.Exempt, r.Tool)
		}
	}
	assert.Equal(t, apiparity.RemovedTools(), exempt)
	assert.Equal(t, []string{"instance_subscribe", "instance_unsubscribe", "system_subscribe", "system_unsubscribe"}, apiparity.RemovedTools())
}

func legacyKind(reason string) (apiparity.ResultKind, bool) {
	for _, k := range []apiparity.ResultKind{apiparity.ResultLegacyRaw, apiparity.ResultLegacyNoContent, apiparity.ResultLegacyJSON} {
		if strings.HasPrefix(reason, string(k)+": ") {
			return k, true
		}
	}
	return "", false
}

func TestRows_CanonicalBindingsPairWithLegacyRoutes(t *testing.T) {
	legacy := map[string]bool{}
	for _, ro := range apiparity.RESTOnlyRoutes() {
		if _, ok := legacyKind(ro.Reason); ok {
			legacy[ro.Method+" "+ro.Path] = true
		}
	}
	canonical := map[string]bool{}
	for _, r := range apiparity.Rows() {
		for _, b := range r.REST {
			if b.Query == apiparity.CanonicalQuery {
				key := b.Method + " " + b.Path
				canonical[key] = true
				assert.True(t, legacy[key], "%s: canonical %s?%s has no legacy RESTOnly counterpart", r.Tool, key, b.Query)
			}
		}
	}
	for key := range legacy {
		assert.True(t, canonical[key], "legacy route %s has no canonical ?result=json binding", key)
	}
	assert.Len(t, canonical, 7)
}

func TestRESTOnlyRoutes_WellFormedAndUnique(t *testing.T) {
	bindings := map[string]bool{}
	for _, r := range apiparity.Rows() {
		for _, b := range r.REST {
			bindings[b.Method+" "+b.Path] = true
		}
	}
	seen := map[string]bool{}
	for _, ro := range apiparity.RESTOnlyRoutes() {
		key := ro.Method + " " + ro.Path
		assert.False(t, seen[key], "duplicate REST-only route %s", key)
		seen[key] = true
		assert.True(t, validMethods[ro.Method], key)
		assert.True(t, strings.HasPrefix(ro.Path, "/") || strings.HasPrefix(ro.Path, "~/"), key)
		assert.NotEmpty(t, strings.TrimSpace(ro.Reason), "%s needs a reason", key)
		assert.Empty(t, ro.CLICommand, "phase 2 creates no CLI data (%s)", key)
		if _, isLegacy := legacyKind(ro.Reason); !isLegacy {
			assert.False(t, bindings[key], "REST-only %s duplicates a parity binding", key)
		}
	}
}

func TestLookup_ReturnsIndependentCopies(t *testing.T) {
	row, ok := apiparity.Lookup("workflow_get")
	require.True(t, ok)
	assert.Equal(t, []apiparity.Binding{{Method: "GET", Path: "/workflows/{name}", Query: apiparity.CanonicalQuery, Result: apiparity.ResultJSON}}, row.REST)
	row.REST[0].Path = "/mutated"
	again, _ := apiparity.Lookup("workflow_get")
	assert.Equal(t, "/workflows/{name}", again.REST[0].Path)
	rows := apiparity.Rows()
	originalTool, originalPath := rows[0].Tool, rows[0].REST[0].Path
	rows[0].Tool = "mutated"
	rows[0].REST[0].Path = "/mutated"
	assert.Equal(t, originalTool, apiparity.Rows()[0].Tool)
	assert.Equal(t, originalPath, apiparity.Rows()[0].REST[0].Path)
	lookup, ok := apiparity.Lookup(originalTool)
	require.True(t, ok)
	assert.Equal(t, originalPath, lookup.REST[0].Path)

	_, ok = apiparity.Lookup("echo")
	assert.False(t, ok, "test-only tools have no row")
	_, ok = apiparity.Lookup("")
	assert.False(t, ok)
}

func TestRESTOnlyRoutes_ReturnsIndependentCopies(t *testing.T) {
	routes := apiparity.RESTOnlyRoutes()
	require.NotEmpty(t, routes)
	original := routes[0]
	routes[0].Path = "/mutated"
	assert.Equal(t, original, apiparity.RESTOnlyRoutes()[0])
}

func TestPackageImportsStandardLibraryOnly(t *testing.T) {
	entries, err := os.ReadDir(".")
	require.NoError(t, err)
	fset := token.NewFileSet()
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, e.Name(), nil, parser.ImportsOnly)
		require.NoError(t, err)
		for _, imp := range f.Imports {
			path := strings.Trim(imp.Path.Value, `"`)
			first := strings.SplitN(path, "/", 2)[0]
			assert.NotContains(t, first, ".", "%s imports non-stdlib %s", e.Name(), path)
		}
	}
}
