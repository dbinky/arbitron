package modelidentity

import "testing"

func TestSameFamily_ComparesVendorFamilies(t *testing.T) {
	if !SameFamily("openai", "gpt-6.1-sol", "gpt-6-astra") {
		t.Fatal("two OpenAI models should be the same family")
	}
	if SameFamily("openai", "gpt-6.1-sol", "claude-opus-5-5") {
		t.Fatal("an OpenAI and an Anthropic model are different families")
	}
	if SameFamily("openai", "", "") {
		t.Fatal("two unresolved models must not match: unresolved is a refusal")
	}
	if SameFamily("lunaroute", "claude-sonnet-5-lr1", "claude-opus-lr2") {
		t.Fatal("two unresolved gateway aliases must not match")
	}
}
