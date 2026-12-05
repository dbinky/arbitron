package arbcli

import (
	"bytes"
	"strings"
	"testing"
)

func baseURLArg() Arg {
	return Arg{Name: "base_url", Type: TypeString, Required: true, Description: "Connection endpoint", Source: SourceURL, Flag: "base-url", Dest: DestBody, DestName: "baseUrl"}
}

func TestDerivedFlagsURLSource(t *testing.T) {
	a := baseURLArg()
	flags := DerivedFlags(a)
	if len(flags) != 2 {
		t.Fatalf("flags=%+v", flags)
	}
	for i, want := range []string{"base-url", "base-url-file"} {
		f := flags[i]
		if f.Name != want || f.Required || f.Repeatable || f.Description == "" {
			t.Fatalf("flag=%+v", f)
		}
	}
	if flags[0].Type != TypeString || flags[1].Type != "path" {
		t.Fatalf("flags=%+v", flags)
	}
}

func TestValidateURLSource(t *testing.T) {
	a := baseURLArg()
	if err := validateArg(a); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		change func(*Arg)
	}{
		{"arbitrary name", func(a *Arg) { a.Name = "endpoint" }},
		{"path", func(a *Arg) { a.Dest = DestPath }},
		{"query", func(a *Arg) { a.Dest = DestQuery }},
		{"wrong body field", func(a *Arg) { a.DestName = "url" }},
		{"wrong type", func(a *Arg) { a.Type = TypeObject }},
		{"flag override", func(a *Arg) { a.Flag = "url" }},
		{"environment", func(a *Arg) { a.EnvVar = "ARB_URL" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := baseURLArg()
			tc.change(&a)
			if err := validateArg(a); err == nil {
				t.Fatalf("accepted %+v", a)
			}
		})
	}
}

func TestDerivedFlagsURLRegisteredOnce(t *testing.T) {
	c := Command{Path: []string{"connection", "create"}, Tool: "test_create", Short: "Create connection", Args: []Arg{baseURLArg()}}
	if err := validateTable([]Command{c}, testLookup); err != nil {
		t.Fatal(err)
	}
	var out, diagnostic bytes.Buffer
	rc := &RunContext{Env: &Env{}, Stdout: &out, Stderr: &diagnostic}
	root := runner{table: []Command{c}, lookup: testLookup}.buildRoot(rc)
	names := flagNames(root)
	for _, name := range []string{"base-url", "base-url-file"} {
		count := 0
		for _, got := range names {
			if got == name {
				count++
			}
		}
		if count != 1 {
			t.Fatalf("%s registrations=%d names=%v", name, count, names)
		}
	}
	root.SetOut(&out)
	root.SetErr(&diagnostic)
	root.SetArgs([]string{"connection", "create", "--help"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"--base-url ", "--base-url-file "} {
		if !strings.Contains(out.String(), name) {
			t.Fatalf("help lacks %s: %s", name, out.String())
		}
	}
}
