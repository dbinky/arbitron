package http

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strings"
	"testing"
)

// retiredLocalProjections are handler-local response types and mappers that
// moved to adapter/apidto + adapter/apimap. Re-declaring any of them here
// would fork the single response definition the CLI and MCP share.
var retiredLocalProjections = []string{
	// phase 1 task 3: instances, traces, variables, interventions, layout
	"instanceResponse", "toInstanceResponse", "summaryDTO", "toSummaryDTO",
	"summaryResponse", "toSummaryResponse", "enrichedSummaryDTO", "toEnrichedSummaryDTO",
	"enrichedResponse", "toEnrichedResponse", "nodeExecutionResponse", "toNodeExecutionResponse",
	"variableSnapshotResponse", "toVariableSnapshotResponse", "interventionResponse",
	"toInterventionResponse", "isInteractiveNode", "InstanceHandler.instanceLayout",
}

// declName is a plain function's name, or "Receiver.Method" for a method.
func declName(d *ast.FuncDecl) string {
	if d.Recv == nil || len(d.Recv.List) == 0 {
		return d.Name.Name
	}
	typ := d.Recv.List[0].Type
	if star, ok := typ.(*ast.StarExpr); ok {
		typ = star.X
	}
	if id, ok := typ.(*ast.Ident); ok {
		return id.Name + "." + d.Name.Name
	}
	return d.Name.Name
}

// TestHandlers_DoNotRedeclareSharedProjections fails while any retired
// projection is still declared in a non-test file of this package.
func TestHandlers_DoNotRedeclareSharedProjections(t *testing.T) {
	fset := token.NewFileSet()
	pkgs, err := parser.ParseDir(fset, ".", func(fi os.FileInfo) bool { return !strings.HasSuffix(fi.Name(), "_test.go") }, 0)
	if err != nil {
		t.Fatal(err)
	}
	declared := map[string]string{}
	for _, pkg := range pkgs {
		for name, file := range pkg.Files {
			for _, decl := range file.Decls {
				switch d := decl.(type) {
				case *ast.FuncDecl:
					declared[declName(d)] = name
				case *ast.GenDecl:
					for _, spec := range d.Specs {
						if ts, ok := spec.(*ast.TypeSpec); ok {
							declared[ts.Name.Name] = name
						}
					}
				}
			}
		}
	}
	for _, retired := range retiredLocalProjections {
		if file, ok := declared[retired]; ok {
			t.Errorf("%s is still declared in %s; use adapter/apidto and adapter/apimap", retired, file)
		}
	}
}
