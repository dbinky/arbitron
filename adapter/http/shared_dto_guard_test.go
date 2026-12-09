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
	// phase 1 task 4: notifications, tokens, users
	"notificationResponse", "notificationListResponse",
	"tokenView", "toTokenView", "createTokenResponse",
	"userView", "toUserView",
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

// sharedProjectionWriters must write shared DTOs rather than domain values or maps.
var sharedProjectionWriters = map[string]bool{
	"WorkflowHandler.List": true, "WorkflowHandler.Validate": true, "WorkflowHandler.Trigger": true,
	"WorkflowHandler.Publish": true, "WorkflowHandler.SetVisibility": true, "WorkflowHandler.Copy": true,
	"WorkflowHandler.Stats": true, "WorkflowHandler.WriteFile": true, "writeGroupValidationError": true,
	"ScheduleHandler.Create": true, "ScheduleHandler.List": true, "ScheduleHandler.Get": true,
	"ScheduleHandler.Update": true, "ScheduleHandler.setEnabled": true, "ScheduleHandler.RunNow": true,
	"NotificationHandler.List": true, "NotificationHandler.UnreadCount": true,
	"NotificationHandler.MarkRead": true, "NotificationHandler.Dismiss": true,
	"TokenHandler.Create": true, "TokenHandler.List": true,
	"UserHandler.List": true, "UserHandler.SetRole": true,
	"SystemHandler.GetSettings": true, "SystemHandler.UpdateSettings": true, "SystemHandler.GetConfig": true,
	"SystemHandler.UpdateQueueConfig": true, "SystemHandler.UpdateTeamsConfig": true,
}

var definitionWriters = map[string]string{"writeWorkflowDefinition": "def"}

func isSharedProjection(expr ast.Expr) bool {
	switch e := expr.(type) {
	case *ast.CallExpr:
		if sel, ok := e.Fun.(*ast.SelectorExpr); ok {
			if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Name == "apimap" {
				return true
			}
		}
	case *ast.CompositeLit:
		if sel, ok := e.Type.(*ast.SelectorExpr); ok {
			if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Name == "apidto" {
				return true
			}
		}
	}
	return false
}

func TestHandlers_WriteSharedProjections(t *testing.T) {
	fset := token.NewFileSet()
	pkgs, err := parser.ParseDir(fset, ".", func(fi os.FileInfo) bool { return !strings.HasSuffix(fi.Name(), "_test.go") }, 0)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	routesDefinition := map[string]bool{}
	for _, pkg := range pkgs {
		for _, file := range pkg.Files {
			for _, decl := range file.Decls {
				d, ok := decl.(*ast.FuncDecl)
				if !ok || d.Body == nil {
					continue
				}
				key := declName(d)
				allowedIdent, isDefWriter := definitionWriters[key]
				if !sharedProjectionWriters[key] && !isDefWriter {
					if key == "WorkflowHandler.Get" || key == "WorkflowHandler.Create" || key == "WorkflowHandler.Update" {
						ast.Inspect(d.Body, func(n ast.Node) bool {
							if c, ok := n.(*ast.CallExpr); ok {
								if id, ok := c.Fun.(*ast.Ident); ok && id.Name == "writeWorkflowDefinition" {
									routesDefinition[key] = true
								}
								if id, ok := c.Fun.(*ast.Ident); ok && id.Name == "WriteJSON" {
									t.Errorf("%s writes JSON directly; use writeWorkflowDefinition", key)
								}
							}
							return true
						})
					}
					continue
				}
				seen[key] = true
				ast.Inspect(d.Body, func(n ast.Node) bool {
					c, ok := n.(*ast.CallExpr)
					if !ok {
						return true
					}
					if sel, ok := c.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "WireMap" {
						t.Errorf("%s still calls WireMap; use apimap.Schedule", key)
					}
					id, ok := c.Fun.(*ast.Ident)
					if !ok || id.Name != "WriteJSON" || len(c.Args) != 3 {
						return true
					}
					arg := c.Args[2]
					if ident, ok := arg.(*ast.Ident); ok && isDefWriter && ident.Name == allowedIdent {
						return true
					}
					if !isSharedProjection(arg) {
						t.Errorf("%s (%s) writes a non-shared value; use adapter/apimap or adapter/apidto", key, fset.Position(c.Pos()))
					}
					return true
				})
			}
		}
	}
	for key := range sharedProjectionWriters {
		if !seen[key] {
			t.Errorf("%s not found; update sharedProjectionWriters", key)
		}
	}
	for _, key := range []string{"WorkflowHandler.Get", "WorkflowHandler.Create", "WorkflowHandler.Update"} {
		if !routesDefinition[key] {
			t.Errorf("%s does not call writeWorkflowDefinition", key)
		}
	}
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
