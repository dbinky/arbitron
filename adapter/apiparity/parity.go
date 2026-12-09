// Package apiparity is the dependency-free record of canonical REST bindings
// for MCP tools, REST-only routes and planned MCP compatibility changes.
package apiparity

// ResultKind is how a REST binding answers.
type ResultKind string

const (
	ResultJSON            ResultKind = "json"
	ResultAccepted        ResultKind = "accepted"
	ResultLegacyRaw       ResultKind = "legacy-raw"
	ResultLegacyNoContent ResultKind = "legacy-no-content"
	ResultLegacyJSON      ResultKind = "legacy-json"
)

// CanonicalQuery selects the canonical JSON counterpart of a legacy route.
const CanonicalQuery = "result=json"

// Binding is one REST operation. Path is relative to /api/v1 in chi syntax.
// Role is empty for ordinary operations, or "accept"/"result" for a turn.
type Binding struct {
	Method, Path string
	Query        string
	Result       ResultKind
	Role         string
}

// Row maps one MCP tool to REST bindings or an exemption reason. CLIExclusion
// excludes only the CLI command, leaving the tool in MCP/REST parity.
type Row struct {
	Tool         string
	REST         []Binding
	Exempt       string
	CLIExclusion string
	Note         string
}

// RESTOnly classifies a route without an MCP tool. Paths starting "~/" are
// server-root-relative rather than /api/v1-relative. Later phases add CLICommand.
type RESTOnly struct {
	Method, Path, Reason string
	CLICommand           string
}

// Rows returns independent copies of every row, in tool-name order.
func Rows() []Row {
	out := make([]Row, len(rowTable))
	for i, r := range rowTable {
		out[i] = cloneRow(r)
	}
	return out
}

// Lookup returns an independent copy of the row for tool.
func Lookup(tool string) (Row, bool) {
	for _, r := range rowTable {
		if r.Tool == tool {
			return cloneRow(r), true
		}
	}
	return Row{}, false
}

// RESTOnlyRoutes returns a copy of the REST-only classifications.
func RESTOnlyRoutes() []RESTOnly {
	return append([]RESTOnly(nil), restOnlyTable...)
}

func cloneRow(r Row) Row {
	r.REST = append([]Binding(nil), r.REST...)
	return r
}

func jsonBinding(method, path string) Binding {
	return Binding{Method: method, Path: path, Result: ResultJSON}
}

func canonicalBinding(method, path string) Binding {
	return Binding{Method: method, Path: path, Query: CanonicalQuery, Result: ResultJSON}
}

const (
	exemptRemovedInPhase5 = "removed in phase 5"
	cliExclusionTokenMgmt = "spec non-goal: token management"
)
