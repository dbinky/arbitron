package importboundary

import (
	"reflect"
	"sort"
	"strings"
	"testing"
)

const arbModulePrefix = "github.com/arbitron/arbitron/"

func TestArbCLIRulesCoverTheThreePackages(t *testing.T) {
	var got []string
	for _, r := range arbCLIRules {
		got = append(got, r.Package)
	}
	sort.Strings(got)
	want := []string{
		arbModulePrefix + "adapter/arbcli",
		arbModulePrefix + "adapter/restclient",
		arbModulePrefix + "cmd/arb",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("arbCLIRules packages = %v, want %v", got, want)
	}
}

func TestArbCLIRulesRejectServerImports(t *testing.T) {
	server := []string{
		arbModulePrefix + "domain/workflow",
		arbModulePrefix + "domain/identity",
		arbModulePrefix + "adapter/http",
		arbModulePrefix + "adapter/mcp",
		arbModulePrefix + "adapter/sqlite",
		arbModulePrefix + "adapter/apimap",
		arbModulePrefix + "adapter/provider",
		arbModulePrefix + "adapter/notification",
		arbModulePrefix + "cmd/arbitron",
		"github.com/mark3labs/mcp-go/server",
		"github.com/go-chi/chi/v5",
		"modernc.org/sqlite",
	}
	for _, rule := range arbCLIRules {
		for _, bad := range server {
			got := Check(rule, []string{"fmt", "net/http", bad})
			if !reflect.DeepEqual(got, []string{bad}) {
				t.Errorf("%s importing %s: Check = %v, want exactly [%s]", rule.Package, bad, got, bad)
			}
		}
	}
}

func TestArbCLIRulesAcceptClientImports(t *testing.T) {
	for _, rule := range arbCLIRules {
		deps := []string{
			rule.Package,
			"context", "crypto/tls", "encoding/json", "net/http", "os/signal",
			arbModulePrefix + "adapter/apidto",
			arbModulePrefix + "adapter/apiparity",
			arbModulePrefix + "adapter/buildinfo",
			arbModulePrefix + "adapter/restclient",
			arbModulePrefix + "adapter/arbcli",
			"github.com/spf13/cobra",
			"github.com/spf13/pflag",
			"gopkg.in/yaml.v3",
		}
		if got := Check(rule, deps); len(got) != 0 {
			t.Errorf("%s: client imports reported as violations: %v", rule.Package, got)
		}
	}
}

func TestArbCLIRulesHoldOnRealPackages(t *testing.T) {
	for _, rule := range arbCLIRules {
		deps, err := ListDeps(rule.Package)
		if err != nil {
			t.Fatalf("ListDeps(%s): %v", rule.Package, err)
		}
		joined := "\n" + strings.Join(deps, "\n") + "\n"
		if !strings.Contains(joined, "\n"+rule.Package+"\n") {
			t.Fatalf("ListDeps(%s) did not list the package itself; the graph is empty or wrong: %v", rule.Package, deps)
		}
		if rule.Package != arbModulePrefix+"adapter/restclient" && !strings.Contains(joined, "\n"+arbModulePrefix+"adapter/restclient\n") {
			t.Errorf("%s does not reach adapter/restclient; the transitive graph is incomplete", rule.Package)
		}
		if got := Check(rule, deps); len(got) != 0 {
			t.Errorf("%s imports server packages: %v", rule.Package, got)
		}
	}
}
