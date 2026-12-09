package importboundary

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const module = "github.com/arbitron/arbitron"

// rules is the import-boundary table, including the arb client packages.
var rules = append([]Rule{
	{
		Package:   module + "/adapter/apidto",
		Forbidden: []string{module + "/domain/", module + "/adapter/", NonStdlib},
	},
	{
		Package:   module + "/adapter/buildinfo",
		Forbidden: []string{module + "/domain/", module + "/adapter/", NonStdlib},
	},
	{
		Package:   module + "/adapter/importboundary",
		Forbidden: []string{module + "/domain/", module + "/adapter/", NonStdlib},
	},
	{
		Package:   module + "/adapter/apiparity",
		Forbidden: []string{module + "/domain/", module + "/adapter/", NonStdlib},
	},
}, arbCLIRules...)

// Failure: every guarded package's real transitive closure is clean. The
// closure must contain the package itself, so a broken `go list` (or a
// renamed package) cannot pass vacuously.
func TestImportBoundaries(t *testing.T) {
	for _, rule := range rules {
		t.Run(rule.Package, func(t *testing.T) {
			deps, err := ListDeps(rule.Package)
			require.NoError(t, err)
			require.Contains(t, deps, rule.Package, "go list returned a closure without the package itself")
			assert.Empty(t, Check(rule, deps), "%s imports forbidden packages", rule.Package)
		})
	}
}

// arbCLIForbidden keeps the domain, server adapters, binary and libraries out
// of the client dependency graphs (phase 3 design §3.12).
var arbCLIForbidden = []string{
	module + "/domain",
	module + "/adapter/",
	module + "/cmd/arbitron",
	"github.com/mark3labs/mcp-go",
	"github.com/go-chi/chi",
	"modernc.org/sqlite",
}

// arbCLIAllowed lists client module packages and the phase-4 websocket client.
var arbCLIAllowed = []string{
	module + "/adapter/apidto",
	module + "/adapter/apiparity",
	module + "/adapter/buildinfo",
	module + "/adapter/restclient",
	module + "/adapter/arbcli",
	"nhooyr.io/websocket",
}

// arbCLIRules guards the three client packages. cmd/arb also uses the existing
// terminal detector and its x/sys dependency.
var arbCLIRules = []Rule{
	{Package: module + "/adapter/restclient", Forbidden: arbCLIForbidden, Allowed: arbCLIAllowed},
	{Package: module + "/adapter/arbcli", Forbidden: arbCLIForbidden, Allowed: arbCLIAllowed},
	{Package: module + "/cmd/arb", Forbidden: arbCLIForbidden, Allowed: append(append([]string{}, arbCLIAllowed...), "github.com/mattn/go-isatty", "golang.org/x/sys")},
}
