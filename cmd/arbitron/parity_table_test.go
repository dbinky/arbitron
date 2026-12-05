package main

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"testing"

	"github.com/arbitron/arbitron/adapter/apiparity"
	adapthttp "github.com/arbitron/arbitron/adapter/http"
	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// parityRoute is one registered REST route in parity-table syntax.
type parityRoute struct{ Method, Path string }

func (r parityRoute) String() string { return r.Method + " " + r.Path }

// arbTemporaryAllowance lists retained parity rows that may still lack an arb
// command. Phase 4 task 4 deletes this variable and passes nil below.
var arbTemporaryAllowance = map[string]string{
	"interactive_send_message": "phase 4 task 4 (arb interactive send)",
}

// TestParityTable enumerates the real MCP tool list and the real chi route
// table and fails on any drift from adapter/apiparity.
func TestParityTable(t *testing.T) {
	ds, _ := bootGroupAuthoringStack(t)
	tools := registeredTools(t, ds)
	routes := registeredRoutes(t, ds)
	require.NotEmpty(t, tools)
	require.NotEmpty(t, routes)

	for _, problem := range checkParity(apiparity.Rows(), apiparity.RESTOnlyRoutes(), tools, routes) {
		t.Error(problem)
	}
	for _, row := range apiparity.Rows() {
		if row.CLIExclusion != "" {
			t.Logf("%s: CLI exclusion %s (no arb command; MCP/REST parity still applies)", row.Tool, row.CLIExclusion)
		}
	}
	t.Run("arb column", func(t *testing.T) { assertArbColumn(t, arbTemporaryAllowance) })
}

// registeredTools lists the production MCP tools of the composed stack.
func registeredTools(t *testing.T, ds *domainStack) []string {
	t.Helper()
	var names []string
	for _, tool := range newMCPServer(ds).ListTools() {
		names = append(names, tool.Name)
	}
	sort.Strings(names)
	return names
}

// registeredRoutes walks the router the composition root builds. The inert
// AuthHandler only makes the org-mode /auth/* routes register; no request is served.
func registeredRoutes(t *testing.T, ds *domainStack) []parityRoute {
	t.Helper()
	deps := ds.httpDeps()
	deps.AuthHandler = &adapthttp.AuthHandler{}
	router := adapthttp.NewRouterFromDeps(deps)
	seen := map[parityRoute]bool{}
	var out []parityRoute
	err := chi.Walk(router, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		path, skip := normalizeRoutePattern(route)
		if skip {
			return nil
		}
		r := parityRoute{Method: method, Path: path}
		if !seen[r] {
			seen[r] = true
			out = append(out, r)
		}
		return nil
	})
	require.NoError(t, err)
	sort.Slice(out, func(i, j int) bool { return out[i].String() < out[j].String() })
	return out
}

// normalizeRoutePattern converts a chi.Walk pattern to parity-table syntax.
func normalizeRoutePattern(route string) (string, bool) {
	if route == "/mcp" || strings.HasPrefix(route, "/mcp/") {
		return "", true // the MCP transport is the tool surface, not a REST route
	}
	if len(route) > 1 && strings.HasSuffix(route, "/") {
		route = strings.TrimSuffix(route, "/")
	}
	if route == "/api/v1" {
		return "/", false
	}
	if strings.HasPrefix(route, "/api/v1/") {
		return strings.TrimPrefix(route, "/api/v1"), false
	}
	return "~" + route, false
}

func isLegacyReason(reason string) bool {
	return strings.HasPrefix(reason, string(apiparity.ResultLegacyRaw)+": ") ||
		strings.HasPrefix(reason, string(apiparity.ResultLegacyNoContent)+": ") ||
		strings.HasPrefix(reason, string(apiparity.ResultLegacyJSON)+": ")
}

// checkParity returns one message per violation; nil means the table matches.
func checkParity(rows []apiparity.Row, restOnly []apiparity.RESTOnly, tools []string, routes []parityRoute) []string {
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }

	toolSet := map[string]bool{}
	for _, name := range tools {
		toolSet[name] = true
	}
	routeSet := map[parityRoute]bool{}
	for _, r := range routes {
		routeSet[r] = true
	}

	rowTools := map[string]int{}
	bound := map[parityRoute][]string{}     // route → tools binding it
	canonical := map[parityRoute][]string{} // route → tools binding it with ?result=json
	for _, row := range rows {
		rowTools[row.Tool]++
		if !toolSet[row.Tool] {
			add("row %s names no registered MCP tool", row.Tool)
		}
		hasExempt := strings.TrimSpace(row.Exempt) != ""
		switch {
		case len(row.REST) == 0 && !hasExempt:
			add("row %s has neither REST bindings nor an exemption reason", row.Tool)
		case len(row.REST) > 0 && hasExempt:
			add("row %s has both REST bindings and an exemption", row.Tool)
		}
		for _, b := range row.REST {
			key := parityRoute{Method: b.Method, Path: b.Path}
			if !routeSet[key] {
				add("row %s: binding %s matches no registered route", row.Tool, key)
			}
			bound[key] = append(bound[key], row.Tool)
			if b.Query == apiparity.CanonicalQuery {
				canonical[key] = append(canonical[key], row.Tool)
			}
		}
	}
	for _, name := range tools {
		switch rowTools[name] {
		case 0:
			add("tool %s has no parity row", name)
		case 1:
		default:
			add("tool %s has %d parity rows", name, rowTools[name])
		}
	}

	restOnlyCount := map[parityRoute]int{}
	legacy := map[parityRoute]bool{}
	for _, ro := range restOnly {
		key := parityRoute{Method: ro.Method, Path: ro.Path}
		restOnlyCount[key]++
		if strings.TrimSpace(ro.Reason) == "" {
			add("REST-only %s has no reason", key)
		}
		if !routeSet[key] {
			add("REST-only %s matches no registered route", key)
		}
		if isLegacyReason(ro.Reason) {
			legacy[key] = true
			if len(canonical[key]) == 0 {
				add("legacy route %s has no canonical ?%s binding", key, apiparity.CanonicalQuery)
			}
		}
	}
	for key, owners := range canonical {
		if !legacy[key] {
			add("canonical binding %s?%s (%s) has no legacy REST-only counterpart", key, apiparity.CanonicalQuery, strings.Join(owners, ", "))
		}
	}
	for _, r := range routes {
		n := restOnlyCount[r]
		switch {
		case len(bound[r]) == 0 && n == 0:
			add("route %s is neither bound to a tool nor classified REST-only", r)
		case n > 1:
			add("route %s is classified REST-only %d times", r, n)
		case len(bound[r]) > 0 && n == 1 && !(legacy[r] && len(canonical[r]) > 0):
			add("route %s is bound to %s and also classified REST-only", r, strings.Join(bound[r], ", "))
		}
	}
	sort.Strings(problems)
	return problems
}

// metaBaseline is a clean synthetic table exercising JSON, canonical and exempt rows.
func metaBaseline() ([]apiparity.Row, []apiparity.RESTOnly, []string, []parityRoute) {
	rows := []apiparity.Row{
		{Tool: "thing_get", REST: []apiparity.Binding{{Method: "GET", Path: "/things/{id}", Result: apiparity.ResultJSON}}},
		{Tool: "thing_delete", REST: []apiparity.Binding{{Method: "DELETE", Path: "/things/{id}", Query: apiparity.CanonicalQuery, Result: apiparity.ResultJSON}}},
		{Tool: "thing_subscribe", Exempt: "removed in phase 5"},
	}
	restOnly := []apiparity.RESTOnly{
		{Method: "GET", Path: "/health", Reason: "handshake"},
		{Method: "DELETE", Path: "/things/{id}", Reason: "legacy-no-content: 204 delete"},
		{Method: "GET", Path: "~/auth/login", Reason: "login"},
	}
	tools := []string{"thing_delete", "thing_get", "thing_subscribe"}
	routes := []parityRoute{{"GET", "/things/{id}"}, {"DELETE", "/things/{id}"}, {"GET", "/health"}, {"GET", "~/auth/login"}}
	return rows, restOnly, tools, routes
}

func TestCheckParity_BaselinePasses(t *testing.T) {
	rows, restOnly, tools, routes := metaBaseline()
	assert.Empty(t, checkParity(rows, restOnly, tools, routes))
}

func TestCheckParity_MissingRow(t *testing.T) {
	rows, restOnly, tools, routes := metaBaseline()
	tools = append(tools, "thing_new")
	assert.Equal(t, []string{"tool thing_new has no parity row"}, checkParity(rows, restOnly, tools, routes))
}

func TestCheckParity_DuplicateRow(t *testing.T) {
	rows, restOnly, tools, routes := metaBaseline()
	rows = append(rows, rows[0])
	assert.Contains(t, checkParity(rows, restOnly, tools, routes), "tool thing_get has 2 parity rows")
}

func TestCheckParity_DanglingRow(t *testing.T) {
	rows, restOnly, tools, routes := metaBaseline()
	rows = append(rows, apiparity.Row{Tool: "thing_gone", Exempt: "removed"})
	assert.Equal(t, []string{"row thing_gone names no registered MCP tool"}, checkParity(rows, restOnly, tools, routes))
}

func TestCheckParity_ExemptionWithoutReason(t *testing.T) {
	rows, restOnly, tools, routes := metaBaseline()
	rows[2].Exempt = "   "
	assert.Equal(t, []string{"row thing_subscribe has neither REST bindings nor an exemption reason"}, checkParity(rows, restOnly, tools, routes))
}

func TestCheckParity_BindingsAndExemption(t *testing.T) {
	rows, restOnly, tools, routes := metaBaseline()
	rows[0].Exempt = "also exempt"
	assert.Equal(t, []string{"row thing_get has both REST bindings and an exemption"}, checkParity(rows, restOnly, tools, routes))
}

func TestCheckParity_DanglingBindingRoute(t *testing.T) {
	rows, restOnly, tools, routes := metaBaseline()
	rows[0].REST[0].Path = "/things/{id}/typo"
	got := checkParity(rows, restOnly, tools, routes)
	assert.Contains(t, got, "row thing_get: binding GET /things/{id}/typo matches no registered route")
	assert.Contains(t, got, "route GET /things/{id} is neither bound to a tool nor classified REST-only")
}

func TestCheckParity_DanglingRESTOnly(t *testing.T) {
	rows, restOnly, tools, routes := metaBaseline()
	restOnly = append(restOnly, apiparity.RESTOnly{Method: "GET", Path: "/gone", Reason: "old"})
	assert.Equal(t, []string{"REST-only GET /gone matches no registered route"}, checkParity(rows, restOnly, tools, routes))
}

func TestCheckParity_RESTOnlyWithoutReason(t *testing.T) {
	rows, restOnly, tools, routes := metaBaseline()
	restOnly[0].Reason = ""
	assert.Equal(t, []string{"REST-only GET /health has no reason"}, checkParity(rows, restOnly, tools, routes))
}

func TestCheckParity_UnclassifiedRoute(t *testing.T) {
	rows, restOnly, tools, routes := metaBaseline()
	routes = append(routes, parityRoute{"POST", "/things/{id}/poke"})
	assert.Equal(t, []string{"route POST /things/{id}/poke is neither bound to a tool nor classified REST-only"}, checkParity(rows, restOnly, tools, routes))
}

func TestCheckParity_RouteClassifiedTwice(t *testing.T) {
	rows, restOnly, tools, routes := metaBaseline()
	restOnly = append(restOnly, apiparity.RESTOnly{Method: "GET", Path: "/health", Reason: "again"})
	assert.Equal(t, []string{"route GET /health is classified REST-only 2 times"}, checkParity(rows, restOnly, tools, routes))

	rows, restOnly, tools, routes = metaBaseline()
	restOnly = append(restOnly, apiparity.RESTOnly{Method: "GET", Path: "/things/{id}", Reason: "dashboard"})
	assert.Equal(t, []string{"route GET /things/{id} is bound to thing_get and also classified REST-only"}, checkParity(rows, restOnly, tools, routes))
}

func TestCheckParity_CanonicalWithoutLegacy(t *testing.T) {
	rows, restOnly, tools, routes := metaBaseline()
	restOnly = restOnly[:1]
	restOnly = append(restOnly, apiparity.RESTOnly{Method: "GET", Path: "~/auth/login", Reason: "login"})
	assert.Equal(t, []string{"canonical binding DELETE /things/{id}?result=json (thing_delete) has no legacy REST-only counterpart"}, checkParity(rows, restOnly, tools, routes))
}

func TestCheckParity_LegacyWithoutCanonical(t *testing.T) {
	rows, restOnly, tools, routes := metaBaseline()
	rows[1].REST[0].Query = ""
	got := checkParity(rows, restOnly, tools, routes)
	assert.Contains(t, got, "legacy route DELETE /things/{id} has no canonical ?result=json binding")
	assert.Contains(t, got, "route DELETE /things/{id} is bound to thing_delete and also classified REST-only")
}

func TestNormalizeRoutePattern(t *testing.T) {
	cases := map[string]string{
		"/api/v1/workflows/":                             "/workflows",
		"/api/v1/workflows/{name}/files/*":               "/workflows/{name}/files/*",
		"/api/v1/health":                                 "/health",
		"/auth/login":                                    "~/auth/login",
		"/api/v1/instances/{id}/interact/turns/{turnId}": "/instances/{id}/interact/turns/{turnId}",
		"/api/v1":         "/",
		"/api/v1/":        "/",
		"/":               "~/",
		"/api/v10/health": "~/api/v10/health",
		"/mcpevil":        "~/mcpevil",
	}
	for in, want := range cases {
		got, skip := normalizeRoutePattern(in)
		assert.False(t, skip, in)
		assert.Equal(t, want, got, in)
	}
	for _, mcp := range []string{"/mcp", "/mcp/", "/mcp/*"} {
		_, skip := normalizeRoutePattern(mcp)
		assert.True(t, skip, mcp)
	}
}
