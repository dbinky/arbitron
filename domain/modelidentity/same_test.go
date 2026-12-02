package modelidentity

import "testing"

func TestSameFamily_ComparesVendorFamilies(t *testing.T) {
	if !SameFamily("openai", "gpt-6.1-sol", "gpt-6-astra") {
		t.Fatal("two OpenAI models should be the same family")
	}
	if SameFamily("openai", "gpt-6.1-sol", "claude-opus-5-5") {
		t.Fatal("an OpenAI and an Anthropic model are different families")
	}
}
