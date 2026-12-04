// Package importboundary checks that a guarded package's transitive imports
// stay inside an allowed set. It is used by boundary_test.go and by later
// phases' rows (apiparity, restclient, arbcli, cmd/arb). Stdlib only.
package importboundary

import (
	"bytes"
	"fmt"
	"os/exec"
	"sort"
	"strings"
)

// NonStdlib is a Forbidden entry that matches every import path whose first
// element contains a dot (a module path such as github.com/... or
// gopkg.in/...), i.e. anything outside the Go standard library.
const NonStdlib = "<non-stdlib>"

// Rule guards one package. Forbidden entries are import-path prefixes (or
// NonStdlib); a dependency matching an Allowed prefix is never a violation.
type Rule struct {
	Package   string
	Forbidden []string
	Allowed   []string
}

// Check returns the dependencies of rule.Package that violate the rule,
// sorted and de-duplicated. The guarded package itself is never a violation.
func Check(rule Rule, deps []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, dep := range deps {
		if dep == rule.Package || seen[dep] {
			continue
		}
		if matchesAny(dep, rule.Allowed) || !matchesAny(dep, rule.Forbidden) {
			continue
		}
		seen[dep] = true
		out = append(out, dep)
	}
	sort.Strings(out)
	return out
}

func matchesAny(dep string, patterns []string) bool {
	for _, p := range patterns {
		if p == NonStdlib {
			if isNonStdlib(dep) {
				return true
			}
			continue
		}
		prefix := strings.TrimSuffix(p, "/")
		if dep == prefix || strings.HasPrefix(dep, prefix+"/") {
			return true
		}
	}
	return false
}

func isNonStdlib(dep string) bool {
	first, _, _ := strings.Cut(dep, "/")
	return strings.Contains(first, ".")
}

// ListDeps returns the transitive import closure of pkg (including pkg
// itself) via `go list -deps -f '{{.ImportPath}}' <pkg>`.
func ListDeps(pkg string) ([]string, error) {
	cmd := exec.Command("go", "list", "-deps", "-f", "{{.ImportPath}}", pkg)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("go list -deps %s: %w: %s", pkg, err, strings.TrimSpace(stderr.String()))
	}
	var deps []string
	for _, line := range strings.Split(stdout.String(), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			deps = append(deps, line)
		}
	}
	return deps, nil
}
