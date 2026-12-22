package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"
	gomcp "github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/require"

	adapthttp "github.com/arbitron/arbitron/adapter/http"
	adaptmcp "github.com/arbitron/arbitron/adapter/mcp"
	"github.com/arbitron/arbitron/domain/identity"
)

// shapeUserID is the fixed non-admin principal used by forbidden and
// redaction cases on both surfaces.
var shapeUserID = uuid.MustParse("00000000-0000-0000-0000-00000000a11c")

// volatileMark replaces server-generated values on both sides of a mutating
// case (independent stacks generate different ids and clocks).
const volatileMark = "<volatile>"

// bootShapeStack boots an isolated, started local-mode stack with nothing
// seeded. It returns the stack and its workspace directory.
func bootShapeStack(t *testing.T) (*domainStack, string) {
	t.Helper()
	return bootShapeStackWith(t, nil)
}

// bootShapeStackWith is bootShapeStack with beforeStart applied to the
// assembled stack before it starts (nil applies nothing).
func bootShapeStackWith(t *testing.T, beforeStart func(*domainStack)) (*domainStack, string) {
	t.Helper()
	root := t.TempDir()
	workspaceDir := filepath.Join(root, "workspaces")
	require.NoError(t, os.MkdirAll(workspaceDir, 0o700))
	configPath := filepath.Join(root, "config.yaml")
	cfg := "" +
		"auth:\n  mode: \"local\"\n" +
		"database:\n  path: " + yamlQuote(filepath.Join(root, "arbitron.db")) + "\n" +
		"workspace:\n  path: " + yamlQuote(workspaceDir) + "\n" +
		"samples:\n  seed: false\n  sourcedir: \"\"\n" +
		"logging:\n  level: \"error\"\n  file: " + yamlQuote(filepath.Join(root, "arbitron.log")) + "\n" +
		"queue:\n  globalcap: 5\n  perusercap: 5\n" +
		groupTestProfilesYAML
	require.NoError(t, os.WriteFile(configPath, []byte(cfg), 0o600))
	ds, err := initStartedDomainWith(context.Background(), configPath, beforeStart)
	require.NoError(t, err)
	t.Cleanup(func() { ds.Close(context.Background()) })
	return ds, workspaceDir
}

// shapeRouter is the production REST router with the auth middleware removed,
// so the identity on each request context reaches the handlers unchanged — the
// same identity the paired MCP call receives.
func shapeRouter(ds *domainStack) http.Handler {
	deps := ds.httpDeps()
	deps.Auth = nil
	return adapthttp.NewRouterFromDeps(deps)
}

// shapeUserCtx is the fixed non-admin caller.
func shapeUserCtx() context.Context {
	return identity.WithIdentity(context.Background(), identity.Identity{
		UserID:      shapeUserID,
		Username:    "shape-user",
		Role:        identity.RoleUser,
		Departments: []string{"default"},
	})
}

// shapeREST is the canonical REST request paired with an MCP call. Target is
// the path and query under /api/v1 (for example "/instances/<id>?result=json").
type shapeREST struct {
	Method string
	Target string
	Body   any
}

// shapeState carries seeded identifiers (instance ids, names) to the calls.
type shapeState map[string]string

// shapeObservation binds an unmasked result to its actual production stack.
// A raw assertion can validate the generated scalar against persisted effects.
type shapeObservation struct {
	Stack   *domainStack
	State   shapeState
	Context context.Context
	Value   any
}

// shapeCase is one MCP-versus-REST comparison for a parity-table tool.
type shapeCase struct {
	Tool string // apiparity row tool name
	Name string // unique label within Tool
	// Failure cases compare the stable error code; success cases compare the
	// parsed JSON bodies for equality.
	Failure bool
	// Mutates runs MCP and REST on two independently booted stacks that the
	// deterministic Seed prepared identically; read-only cases share one stack.
	Mutates bool
	Seed    func(t *testing.T, ds *domainStack) shapeState
	// Ctx is the caller identity for both calls; nil means the local admin.
	Ctx     func(t *testing.T, ds *domainStack) context.Context
	MCPArgs func(st shapeState) map[string]any
	REST    func(st shapeState) shapeREST
	// Volatile lists RFC 6901 pointers ("*" matches every array index) whose
	// values are generated per stack. Only legal on mutating success cases; the
	// pointer must resolve on both sides.
	Volatile []string
	// RawCheck validates generated values and persisted effects before masking.
	// Mandatory when Volatile is non-empty; each fixture supplies real assertions.
	RawCheck func(t *testing.T, mcp, rest shapeObservation)
	// Check runs extra assertions on the parsed bodies after equality passes.
	Check func(t *testing.T, mcp, rest any)
	// Boot optionally supplies a layout-configured production stack.
	Boot func(t *testing.T) *domainStack
	// Prepare captures per-stack generated identifiers and pre-mutation effects.
	// Only legal for Mutates cases, after deterministic seeding is compared.
	Prepare func(t *testing.T, ds *domainStack, st shapeState) shapeState
}

var (
	shapeCases         []shapeCase
	shapeNoFailureCase = map[string]string{}
)

// registerShapeCases is called from init() in each phase-5 shape test file.
func registerShapeCases(cs ...shapeCase) { shapeCases = append(shapeCases, cs...) }

// registerNoFailureCase records why a tool has no reachable failure that both
// surfaces can produce for the same request.
func registerNoFailureCase(tool, reason string) { shapeNoFailureCase[tool] = reason }

// shapeDedicatedSuccess registers checks whose REST side reads what MCP creates,
// or whose success fixture needs independent, dynamically generated runs.
var shapeDedicatedSuccess = map[string]func(t *testing.T){}

func registerDedicatedSuccess(tool string, check func(t *testing.T)) {
	shapeDedicatedSuccess[tool] = check
}

func shapeCasesFor(tools ...string) []shapeCase {
	want := map[string]bool{}
	for _, tool := range tools {
		want[tool] = true
	}
	var out []shapeCase
	for _, c := range shapeCases {
		if want[c.Tool] {
			out = append(out, c)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Tool != out[j].Tool {
			return out[i].Tool < out[j].Tool
		}
		return out[i].Name < out[j].Name
	})
	return out
}

func validateShapeCase(c shapeCase) error {
	switch {
	case c.Tool == "":
		return errors.New("shape case without a tool")
	case c.Name == "":
		return fmt.Errorf("%s: shape case without a name", c.Tool)
	case c.MCPArgs == nil:
		return fmt.Errorf("%s/%s: MCPArgs is required", c.Tool, c.Name)
	case c.REST == nil:
		return fmt.Errorf("%s/%s: REST is required: every case compares against the real router", c.Tool, c.Name)
	case len(c.Volatile) > 0 && c.Failure:
		return fmt.Errorf("%s/%s: failure cases compare codes only; Volatile is meaningless", c.Tool, c.Name)
	case len(c.Volatile) > 0 && c.RawCheck == nil:
		return fmt.Errorf("%s/%s: volatile masking requires RawCheck assertions", c.Tool, c.Name)
	case len(c.Volatile) > 0 && !c.Mutates:
		return fmt.Errorf("%s/%s: Volatile is only allowed on mutating cases (two stacks)", c.Tool, c.Name)
	case c.Prepare != nil && !c.Mutates:
		return fmt.Errorf("%s/%s: Prepare reads per-stack values and needs two stacks (Mutates)", c.Tool, c.Name)
	}
	for _, pointer := range c.Volatile {
		if !allowedShapeVolatile[c.Tool][pointer] {
			return fmt.Errorf("%s/%s: undeclared generated metadata pointer %q", c.Tool, c.Name, pointer)
		}
	}
	return nil
}

// Exact producer-owned scalars only. Do not infer from a field's spelling.
var allowedShapeVolatile = map[string]map[string]bool{
	"instance_trigger":      {"/instanceId": true},
	"instance_rerun":        {"/instanceId": true},
	"workflow_create":       {"/id": true, "/presentation/revision": true, "/presentation/savedAt": true},
	"workflow_update":       {"/id": true, "/presentation/revision": true, "/presentation/savedAt": true},
	"workflow_layout_retry": {"/savedRevision": true},
	"instance_layout_retry": {"/savedRevision": true},
	"model_catalog_refresh": {"/id": true, "/at": true},
	"token_create":          {"/token/id": true, "/token/prefix": true, "/token/created_at": true, "/plaintext": true},
	"schedule_create":       {"/id": true, "/workflowId": true, "/createdAt": true, "/updatedAt": true},
	"schedule_update":       {"/createdAt": true, "/updatedAt": true},
	"schedule_run_now":      {"/instanceId": true},
	"runner_key_create":     {"/key/id": true, "/key/prefix": true, "/key/createdAt": true, "/plaintext": true},
	"runner_key_revoke":     {"/id": true},
}

func seedShape(t *testing.T, c shapeCase, ds *domainStack) shapeState {
	t.Helper()
	if c.Seed == nil {
		return shapeState{}
	}
	return c.Seed(t, ds)
}

func shapeCtx(t *testing.T, c shapeCase, ds *domainStack) context.Context {
	t.Helper()
	if c.Ctx == nil {
		return adminCtxForLocalUser(t, ds)
	}
	return c.Ctx(t, ds)
}

// runShapeCase executes one case: REST through the real router, MCP through
// newMCPServer(ds), same identity, same (or identically seeded) state.
func runShapeCase(t *testing.T, c shapeCase) {
	t.Helper()
	require.NoError(t, validateShapeCase(c))
	boot := func() *domainStack {
		if c.Boot != nil {
			return c.Boot(t)
		}
		ds, _ := bootShapeStack(t)
		return ds
	}
	dsMCP := boot()
	dsREST := dsMCP
	if c.Mutates {
		dsREST = boot()
	}
	stMCP := seedShape(t, c, dsMCP)
	stREST := stMCP
	if c.Mutates {
		stREST = seedShape(t, c, dsREST)
		require.Equal(t, stMCP, stREST, "%s/%s: Seed must be deterministic across stacks", c.Tool, c.Name)
	}
	if c.Prepare != nil {
		stMCP = c.Prepare(t, dsMCP, stMCP)
		stREST = c.Prepare(t, dsREST, stREST)
	}
	ctxMCP, ctxREST := shapeCtx(t, c, dsMCP), shapeCtx(t, c, dsREST)
	srv := newMCPServer(dsMCP)
	router := shapeRouter(dsREST)
	call := c.REST(stREST)
	args := c.MCPArgs(stMCP)

	if c.Failure {
		status, restCode := restErr(t, router, ctxREST, call)
		got := mcpErr(t, srv, ctxMCP, c.Tool, args)
		require.Equal(t, restCode, got.Code, "%s/%s: MCP code must equal REST's (REST status %d)", c.Tool, c.Name, status)
		if status >= 500 {
			require.Equal(t, "internal server error", got.Message, "%s/%s: 5xx must be sanitized", c.Tool, c.Name)
		}
		return
	}
	restV := restValue(t, router, ctxREST, call)
	mcpV := mcpValue(t, srv, ctxMCP, c.Tool, args)
	if c.RawCheck != nil {
		c.RawCheck(t, shapeObservation{dsMCP, stMCP, ctxMCP, mcpV}, shapeObservation{dsREST, stREST, ctxREST, restV})
	}
	for _, p := range c.Volatile {
		restV = maskVolatile(t, restV, p)
		mcpV = maskVolatile(t, mcpV, p)
	}
	requireSameJSON(t, restV, mcpV, "%s/%s", c.Tool, c.Name)
	if c.Check != nil {
		c.Check(t, mcpV, restV)
	}
}

// runShapeGroup checks coverage, then runs every case and dedicated success.
// Dedicated checks may use t.Setenv, so the group never runs in parallel.
func runShapeGroup(t *testing.T, tools ...string) {
	t.Helper()
	requireShapeCoverage(t, tools...)
	for _, c := range shapeCasesFor(tools...) {
		c := c
		t.Run(c.Tool+"/"+c.Name, func(t *testing.T) { runShapeCase(t, c) })
	}
	for _, tool := range tools {
		if check := shapeDedicatedSuccess[tool]; check != nil {
			t.Run(tool+"/dedicated-success", check)
		}
	}
}

// requireShapeCoverage requires a success case or dedicated success check,
// plus a failure case or registered no-failure reason.
func requireShapeCoverage(t *testing.T, tools ...string) {
	t.Helper()
	for _, tool := range tools {
		var success, failure bool
		for _, c := range shapeCasesFor(tool) {
			if c.Failure {
				failure = true
			} else {
				success = true
			}
		}
		require.True(t, success || shapeDedicatedSuccess[tool] != nil, "%s: no success shape case or dedicated success check registered", tool)
		if !failure {
			require.NotEmpty(t, shapeNoFailureCase[tool], "%s: no failure shape case and no registered reason", tool)
		}
	}
}

func restDo(t *testing.T, h http.Handler, ctx context.Context, call shapeREST) (int, []byte) {
	t.Helper()
	var body io.Reader = http.NoBody
	switch b := call.Body.(type) {
	case nil:
	case []byte:
		body = bytes.NewReader(b)
	case string:
		body = strings.NewReader(b)
	default:
		raw, err := json.Marshal(b)
		require.NoError(t, err)
		body = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(call.Method, "/api/v1"+call.Target, body).WithContext(ctx)
	if call.Body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code, rec.Body.Bytes()
}

func restValue(t *testing.T, h http.Handler, ctx context.Context, call shapeREST) any {
	t.Helper()
	status, raw := restDo(t, h, ctx, call)
	require.True(t, status >= 200 && status < 300, "REST %s %s: status %d body %s", call.Method, call.Target, status, raw)
	return decodeShapeJSON(t, raw)
}

func restErr(t *testing.T, h http.Handler, ctx context.Context, call shapeREST) (int, string) {
	t.Helper()
	status, raw := restDo(t, h, ctx, call)
	require.GreaterOrEqual(t, status, 400, "REST %s %s: expected a failure, got %d %s", call.Method, call.Target, status, raw)
	var env adapthttp.ErrorResponse
	require.NoError(t, json.Unmarshal(raw, &env), "REST error body is not the flat envelope: %s", raw)
	require.NotEmpty(t, env.Code, "REST error without code: %s", raw)
	return status, env.Code
}

func mcpTextOf(t *testing.T, res *gomcp.CallToolResult) string {
	t.Helper()
	return mcpText(t, res)
}

func mcpValue(t *testing.T, srv *adaptmcp.Server, ctx context.Context, tool string, args map[string]any) any {
	t.Helper()
	res := callMCPTool(t, srv, ctx, tool, args)
	text := mcpText(t, res)
	require.False(t, res.IsError, "MCP %s failed: %s", tool, text)
	return decodeShapeJSON(t, []byte(text))
}

func mcpErr(t *testing.T, srv *adaptmcp.Server, ctx context.Context, tool string, args map[string]any) adaptmcp.ToolErrorDetail {
	t.Helper()
	res := callMCPTool(t, srv, ctx, tool, args)
	text := mcpText(t, res)
	require.True(t, res.IsError, "MCP %s: expected a tool error, got %s", tool, text)
	return decodeToolErrorText(t, text)
}

func parseShapeToolError(text string) (adaptmcp.ToolErrorDetail, error) {
	dec := json.NewDecoder(strings.NewReader(text))
	dec.DisallowUnknownFields()
	var body adaptmcp.ToolErrorBody
	if err := dec.Decode(&body); err != nil {
		return body.Error, err
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return body.Error, errors.New("expected exactly one error JSON value")
	}
	if body.Error.Code == "" || body.Error.Message == "" {
		return body.Error, errors.New("missing error code/message")
	}
	return body.Error, nil
}

func decodeToolErrorText(t *testing.T, text string) adaptmcp.ToolErrorDetail {
	t.Helper()
	body, err := parseShapeToolError(text)
	require.NoError(t, err, "MCP tool error must be the exact coded envelope")
	return body
}

// decodeShapeJSON preserves arbitrary JSON numbers and rejects a second value.
// Plain json.Unmarshal/require.JSONEq round through float64 and can hide a
// changed integer above 2^53. Use this at every shared-harness JSON boundary.
func decodeShapeJSON(t *testing.T, raw []byte) any {
	t.Helper()
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	require.NoError(t, d.Decode(&v))
	require.Equal(t, io.EOF, d.Decode(new(any)), "exactly one JSON value")
	return v
}

// exactShapeValue gives numerically equal JSON number spellings (1/1.0) the
// same exact rational value, preserving strings, booleans, nil and arrays.
func exactShapeValue(t *testing.T, v any) any {
	t.Helper()
	switch n := v.(type) {
	case json.Number:
		r, ok := new(big.Rat).SetString(string(n))
		require.True(t, ok, "valid JSON number %q", n)
		return r
	case map[string]any:
		out := make(map[string]any, len(n))
		for k, x := range n {
			out[k] = exactShapeValue(t, x)
		}
		return out
	case []any:
		out := make([]any, len(n))
		for i, x := range n {
			out[i] = exactShapeValue(t, x)
		}
		return out
	default:
		return v
	}
}

func requireSameJSON(t *testing.T, rest, mcp any, msgAndArgs ...any) {
	t.Helper()
	r, err := json.Marshal(rest)
	require.NoError(t, err)
	m, err := json.Marshal(mcp)
	require.NoError(t, err)
	require.Equal(t, exactShapeValue(t, decodeShapeJSON(t, r)), exactShapeValue(t, decodeShapeJSON(t, m)), msgAndArgs...)
}

func validateVolatileScalar(v any) error {
	switch v.(type) {
	case string, json.Number:
		return nil
	default:
		return fmt.Errorf("volatile target must be a generated string/number scalar, got %T", v)
	}
}

// maskVolatile replaces the value at an RFC 6901 pointer ("*" = every array
// element) with volatileMark. The pointer must resolve.
func maskVolatile(t *testing.T, v any, pointer string) any {
	t.Helper()
	require.True(t, strings.HasPrefix(pointer, "/") && len(pointer) > 1, "volatile pointer %q must be absolute", pointer)
	return maskAt(t, v, strings.Split(pointer[1:], "/"), pointer)
}

func maskAt(t *testing.T, v any, parts []string, pointer string) any {
	t.Helper()
	key := strings.ReplaceAll(strings.ReplaceAll(parts[0], "~1", "/"), "~0", "~")
	last := len(parts) == 1
	switch node := v.(type) {
	case map[string]any:
		child, ok := node[key]
		require.True(t, ok, "volatile pointer %q: key %q missing", pointer, key)
		if last {
			require.NoError(t, validateVolatileScalar(child), "volatile pointer %q", pointer)
			node[key] = volatileMark
		} else {
			node[key] = maskAt(t, child, parts[1:], pointer)
		}
		return node
	case []any:
		if key == "*" {
			for i := range node {
				if last {
					require.NoError(t, validateVolatileScalar(node[i]), "volatile pointer %q", pointer)
					node[i] = volatileMark
				} else {
					node[i] = maskAt(t, node[i], parts[1:], pointer)
				}
			}
			return node
		}
		idx, err := strconv.Atoi(key)
		require.NoError(t, err, "volatile pointer %q: %q is not an index", pointer, key)
		require.True(t, idx >= 0 && idx < len(node), "volatile pointer %q: index %d out of range", pointer, idx)
		if last {
			require.NoError(t, validateVolatileScalar(node[idx]), "volatile pointer %q", pointer)
			node[idx] = volatileMark
		} else {
			node[idx] = maskAt(t, node[idx], parts[1:], pointer)
		}
		return node
	default:
		t.Fatalf("volatile pointer %q: cannot descend into %T", pointer, v)
		return nil
	}
}
