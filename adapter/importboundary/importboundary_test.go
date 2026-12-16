package importboundary

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Failure (meta): the checker reports a deliberately bad import set for the
// real apidto and buildinfo rules.
func TestCheck_ReportsForbiddenImports(t *testing.T) {
	bad := []string{
		"fmt",
		module + "/domain/workflow",
		module + "/adapter/http",
		"github.com/google/uuid",
		"encoding/json",
	}
	for _, rule := range rules[:2] {
		assert.Equal(t, []string{
			module + "/adapter/http",
			module + "/domain/workflow",
			"github.com/google/uuid",
		}, Check(rule, bad), rule.Package)
	}
}

// Failure (meta): pointing the apidto rule at a package that really imports
// domain code (adapter/http) through the real `go list` yields violations,
// so TestImportBoundaries cannot pass by listing nothing.
func TestCheck_RealClosureOfDomainImporterViolates(t *testing.T) {
	deps, err := ListDeps(module + "/adapter/http")
	require.NoError(t, err)
	rule := rules[0]
	rule.Package = module + "/adapter/http"
	got := Check(rule, deps)
	assert.Contains(t, got, module+"/domain/workflow")
	assert.Contains(t, got, module+"/adapter/apidto")
	assert.Contains(t, got, "github.com/go-chi/chi/v5")
}

// Edge: the guarded package itself, stdlib paths, duplicates and Allowed
// prefixes are never violations; a prefix without its trailing slash matches
// the bare package path too.
func TestCheck_EdgeCases(t *testing.T) {
	rule := Rule{
		Package:   module + "/adapter/apidto",
		Forbidden: []string{module + "/adapter/", NonStdlib},
		Allowed:   []string{module + "/adapter/buildinfo"},
	}
	deps := []string{
		module + "/adapter/apidto",
		module + "/adapter/buildinfo",
		"net/http",
		"golang.org/x/net/html",
		"golang.org/x/net/html",
	}
	assert.Equal(t, []string{"golang.org/x/net/html"}, Check(rule, deps))
	assert.Empty(t, Check(rule, nil))

	// An allow-list entry for one package must not bless a similarly named
	// sibling. Real subpackages remain permitted by the package-prefix rule.
	assert.Equal(t, []string{module + "/adapter/buildinfoevil"}, Check(rule, []string{
		module + "/adapter/buildinfo/subpackage",
		module + "/adapter/buildinfoevil",
	}))

	exact := Rule{Package: "p", Forbidden: []string{module + "/domain/"}}
	assert.Equal(t, []string{module + "/domain"}, Check(exact, []string{module + "/domain"}))
}

// Error: an unknown package is an error, never an empty (passing) closure.
func TestListDeps_UnknownPackageErrors(t *testing.T) {
	_, err := ListDeps(module + "/adapter/no-such-package")
	assert.Error(t, err)
}
