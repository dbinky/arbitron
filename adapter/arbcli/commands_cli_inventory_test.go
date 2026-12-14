package arbcli

import "testing"

// A document, content or secret argument without an explicit Flag still has a
// registered flag (argFlagName); the inventory must name that flag, not "".
func TestCommandInventoryNamesDerivedFlags(t *testing.T) {
	table := []Command{{
		Path: []string{"x", "y"}, Tool: "t", Short: "s",
		Args: []Arg{
			{Name: "doc", Type: TypeObject, Description: "d", Source: SourceDocument, Dest: DestBody, DestName: "doc"},
			{Name: "text", Type: TypeString, Description: "c", Source: SourceContent, Dest: DestBody, DestName: "text"},
			{Name: "api_key", Type: TypeString, Description: "k", Source: SourceSecret, Dest: DestBody, DestName: "apiKey"},
		},
	}}
	got := commandInventory(table)
	if len(got) != 1 {
		t.Fatalf("entries = %d", len(got))
	}
	want := map[string]string{"document": "file", "content": "file", "secret": "api-key-file"}
	if len(got[0].Inputs) != 3 {
		t.Fatalf("inputs = %+v", got[0].Inputs)
	}
	for _, in := range got[0].Inputs {
		if len(in.Flags) != 1 || in.Flags[0] != want[in.Kind] {
			t.Errorf("%s input flags = %v, want [%s]", in.Kind, in.Flags, want[in.Kind])
		}
	}
	for _, f := range got[0].Flags {
		if f.Name == "" {
			t.Errorf("inventory flag with an empty name: %+v", f)
		}
	}
}
