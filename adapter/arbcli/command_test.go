package arbcli

import (
	"context"
	"strings"
	"testing"

	"github.com/arbitron/arbitron/adapter/apiparity"
)

func TestFlagName(t *testing.T) {
	cases := map[string]string{
		"newName": "new-name", "base_url": "base-url", "workflowName": "workflow-name",
		"instanceID": "instance-id", "URLPath": "url-path", "expected_revision": "expected-revision",
		"limit": "limit", "api_key": "api-key", "maxOutputTokens": "max-output-tokens", "nodeId": "node-id",
	}
	for in, want := range cases {
		if got := FlagName(in); got != want {
			t.Errorf("FlagName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCommandTableIsValid(t *testing.T) {
	if err := validateTable(CommandTable(), apiparity.Lookup); err != nil {
		t.Fatalf("CommandTable() is invalid: %v", err)
	}
}

func TestCommandTableConcatenatesNounSources(t *testing.T) {
	if len(commandSources) != 4 {
		t.Fatalf("commandSources has %d entries, want workflow, instance, admin, cli-only", len(commandSources))
	}
	want := len(workflowCommands()) + len(instanceCommands()) + len(adminCommands()) + len(cliOnlyCommands())
	if got := len(CommandTable()); got != want {
		t.Fatalf("CommandTable() has %d entries, want %d", got, want)
	}
}

func TestValidateTableAcceptsTestTable(t *testing.T) {
	if err := validateTable(testTable(), testLookup); err != nil {
		t.Fatal(err)
	}
}

func TestValidateTableRejects(t *testing.T) {
	run := func(context.Context, *RunContext, []string) error { return nil }
	flag := func(name string) Arg {
		return Arg{Name: name, Type: TypeString, Description: "d", Source: SourceFlag, Dest: DestBody, DestName: name}
	}
	get := func(args ...Arg) Command {
		return Command{Path: []string{"thing", "get"}, Tool: "test_get", Short: "Get", Args: append([]Arg{nameArg()}, args...)}
	}
	cases := map[string]struct {
		table []Command
		want  string
	}{
		"empty path":            {[]Command{{Tool: "test_get", Short: "x"}}, "empty path"},
		"unknown tool":          {[]Command{{Path: []string{"x"}, Tool: "no_such_tool", Short: "x"}}, "unknown tool"},
		"generic with Run":      {[]Command{{Path: []string{"x"}, Tool: "test_list", Short: "x", Run: run}}, "needs Tool and no Run"},
		"composite without Run": {[]Command{{Path: []string{"x"}, Tool: "test_list", Marker: MarkerComposite, Short: "x"}}, "needs Tool and Run"},
		"cli-only with tool":    {[]Command{{Path: []string{"x"}, Tool: "test_list", Marker: MarkerCLIOnly, Short: "x", Run: run}}, "no Tool"},
		"unknown marker":        {[]Command{{Path: []string{"x"}, Marker: "odd", Short: "x"}}, "unknown marker"},
		"missing short":         {[]Command{{Path: []string{"x"}, Tool: "test_list"}}, "Short"},
		"duplicate":             {[]Command{get(), get()}, "duplicate"},
		"leaf is also a group":  {[]Command{{Path: []string{"thing"}, Tool: "test_list", Short: "x"}, get()}, "also a group"},
		"not kebab":             {[]Command{{Path: []string{"Thing"}, Tool: "test_list", Short: "x"}}, "kebab"},
		"secret value flag":     {[]Command{get(flag("api_key"))}, "looks secret"},
		"webhook value flag":    {[]Command{get(flag("teams_webhook_url"))}, "looks secret"},
		"token value flag":      {[]Command{get(flag("token"))}, "looks secret"},
		"missing path param":    {[]Command{{Path: []string{"x"}, Tool: "test_get", Short: "x"}}, "needs a path argument for name"},
		"stray path param":      {[]Command{get(Arg{Name: "other", Type: TypeString, Required: true, Description: "d", Source: SourcePositional, Dest: DestPath})}, "has no {other} in any binding"},
		"optional path needed by every binding": {[]Command{{Path: []string{"x"}, Tool: "test_get", Short: "x", Args: []Arg{
			{Name: "name", Type: TypeString, Description: "d", Source: SourcePositional, Dest: DestPath},
		}}}, "needed by every binding"},
		"optional before required": {[]Command{{Path: []string{"x"}, Tool: "test_list", Short: "x", Args: []Arg{
			{Name: "a", Type: TypeString, Description: "d", Source: SourcePositional, Dest: DestQuery},
			{Name: "b", Type: TypeString, Required: true, Description: "d", Source: SourcePositional, Dest: DestQuery},
		}}}, "follows an optional"},
		"global flag collision": {[]Command{get(flag("server"))}, "reserved"},
		"duplicate flag":        {[]Command{get(flag("x"), Arg{Name: "y", Flag: "x", Type: TypeString, Description: "d", Source: SourceFlag, Dest: DestBody})}, "declared twice"},
		"object in query":       {[]Command{get(Arg{Name: "o", Type: TypeObject, Description: "d", Source: SourceFlag, Dest: DestQuery})}, "scalar"},
		"bad conversion":        {[]Command{get(Arg{Name: "n", Type: TypeBoolean, Description: "d", Source: SourceFlag, Dest: DestBody, DestName: "n", Conversion: ConvNumberString})}, "ConvNumberString"},
		"unknown conversion":    {[]Command{get(Arg{Name: "n", Type: TypeString, Description: "d", Source: SourceFlag, Dest: DestBody, DestName: "n", Conversion: "rot13"})}, "unknown conversion"},
		"only legacy bindings":  {[]Command{{Path: []string{"x"}, Tool: "test_legacy", Short: "x"}}, "no JSON binding"},
		"generic DestNone":      {[]Command{get(Arg{Name: "n", Type: TypeString, Description: "d", Source: SourceFlag, Dest: DestNone})}, "DestNone"},
		"no description":        {[]Command{get(Arg{Name: "n", Type: TypeString, Source: SourceFlag, Dest: DestBody})}, "no description"},
		"unknown source":        {[]Command{get(Arg{Name: "n", Type: TypeString, Description: "d", Source: "telepathy", Dest: DestBody})}, "not supported"},
		"env var on flag":       {[]Command{get(Arg{Name: "n", Type: TypeString, Description: "d", Source: SourceFlag, Dest: DestBody, EnvVar: "X"})}, "EnvVar"},
		"two whole bodies": {[]Command{get(
			Arg{Name: "a", Type: TypeObject, Description: "d", Source: SourceFlag, Dest: DestBody, DestName: BodyRoot},
			Arg{Name: "b", Type: TypeObject, Description: "d", Source: SourceFlag, Dest: DestBody, DestName: BodyRoot},
		)}, "whole body"},
	}
	for name, tc := range cases {
		err := validateTable(tc.table, testLookup)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
}

func TestDerivedFlagsForValueFlags(t *testing.T) {
	got := DerivedFlags(Arg{Name: "newName", Type: TypeString, Required: true, Description: "New name", Source: SourceFlag, Dest: DestBody})
	if len(got) != 1 || got[0] != (FlagSpec{Name: "new-name", Type: TypeString, Required: true, Description: "New name"}) {
		t.Fatalf("got %+v", got)
	}
	if got := DerivedFlags(Arg{Name: "x", Flag: "custom", Type: TypeBoolean, Description: "d", Source: SourceFlag}); got[0].Name != "custom" || got[0].Type != TypeBoolean {
		t.Fatalf("override: %+v", got)
	}
	if got := DerivedFlags(nameArg()); len(got) != 0 {
		t.Fatalf("positional registers flags: %+v", got)
	}
}

func TestSelectBinding(t *testing.T) {
	row, _ := testLookup("test_groups")
	candidates, err := genericBindings(row)
	if err != nil || len(candidates) != 2 {
		t.Fatalf("candidates = %+v, %v", candidates, err)
	}
	if b, err := selectBinding(candidates, map[string]string{"name": "w"}); err != nil || b.Path != "/things/{name}/groups" {
		t.Fatalf("name only: %+v %v", b, err)
	}
	if b, err := selectBinding(candidates, map[string]string{"name": "w", "nodeId": "g"}); err != nil || b.Path != "/things/{name}/groups/{nodeId}" {
		t.Fatalf("name+nodeId: %+v %v", b, err)
	}
	if _, err := selectBinding(candidates, map[string]string{"nodeId": "g"}); err == nil {
		t.Fatal("nodeId alone matched a binding")
	}
}

func TestExpandPath(t *testing.T) {
	got, err := expandPath("/things/{name}/nodes/{nodeId:[a-z]+}/files/*", map[string]string{"name": "a/b c", "nodeId": "n?1", "*": "d/e f.txt"})
	if err != nil || got != "/things/a%2Fb%20c/nodes/n%3F1/files/d/e%20f.txt" {
		t.Fatalf("got %q, %v", got, err)
	}
	for _, params := range []map[string]string{{}, {"name": "a", "extra": "x"}, {"name": ""}} {
		if _, err := expandPath("/things/{name}", params); err == nil {
			t.Errorf("expandPath accepted %v", params)
		}
	}
}
