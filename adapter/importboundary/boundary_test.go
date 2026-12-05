package importboundary

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const module = "github.com/arbitron/arbitron"

// rules is the import-boundary table. Later phases append rows
// (apiparity, restclient, arbcli, cmd/arb).
var rules = []Rule{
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
}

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
