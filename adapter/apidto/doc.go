// Package apidto holds the response types shared by the REST API, the arb
// CLI and (from the MCP convergence) the MCP tools. It is types only: it
// imports nothing but the standard library and never anything under domain/
// or adapter/ (enforced by adapter/importboundary). Field names, JSON tags,
// omitempty choices and nil-versus-empty behaviour reproduce the JSON the
// REST API emitted before the types moved here; the REST golden tests
// (cmd/arbitron/rest_golden_test.go) pin that. Domain values are converted by
// adapter/apimap.
package apidto
