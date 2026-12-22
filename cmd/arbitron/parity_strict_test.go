package main

import (
	"encoding/json"
	"testing"

	"github.com/arbitron/arbitron/adapter/apiparity"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParityAliasNormalization_PreservesUserValues(t *testing.T) {
	t.Parallel()
	const id = "11111111-1111-1111-1111-111111111111"
	for _, independent := range []bool{false, true} {
		t.Run(map[bool]string{false: "shared", true: "independent"}[independent], func(t *testing.T) {
			doc := map[string]any{"id": id, "prompt": "prefix " + id + " arb_SYNTHETIC at 2026-01-02T03:04:05Z", "userId": id, "when": "2026-01-02T03:04:05Z"}
			aliases := parityAliases{Values: map[string]string{id: "entity:run"}, Paths: map[string]bool{"$.id": true}}
			got, problems := normalizeParityValue(doc, "$", aliases)
			require.Empty(t, problems)
			assert.Equal(t, map[string]any{"id": "entity:run", "prompt": doc["prompt"], "userId": id, "when": doc["when"]}, got)
		})
	}
}

func TestParityAliases_PreserveEntityRelations(t *testing.T) {
	t.Parallel()
	const a = "11111111-1111-1111-1111-111111111111"
	const b = "22222222-2222-2222-2222-222222222222"
	paths := map[string]bool{"$.items[].id": true, "$.items[].parentId": true}
	aliases := parityAliases{Values: map[string]string{a: "entity:parent", b: "entity:child"}, Paths: paths, KeyPaths: map[string]bool{"$.byId": true}}
	doc := map[string]any{"items": []any{map[string]any{"id": a}, map[string]any{"id": b, "parentId": a}}, "byId": map[string]any{a: "parent", b: "child"}}
	got, problems := normalizeParityValue(doc, "$", aliases)
	require.Empty(t, problems)
	assert.Equal(t, map[string]any{"items": []any{map[string]any{"id": "entity:parent"}, map[string]any{"id": "entity:child", "parentId": "entity:parent"}}, "byId": map[string]any{"entity:parent": "parent", "entity:child": "child"}}, got)
	aliases.Values[b] = "entity:parent"
	_, problems = normalizeParityValue(doc, "$", aliases)
	require.NotEmpty(t, problems, "alias collision must not drop a keyed entity")
}

func TestParityIDMaps_UserKeysRemainExact(t *testing.T) {
	t.Parallel()
	doc := map[string]any{"11111111-1111-1111-1111-111111111111": "user content"}
	got, problems := normalizeParityValue(doc, "$", parityAliases{})
	assert.Empty(t, problems)
	assert.Equal(t, doc, got)
	_, problems = deriveRules("t", caseInput{}, parityCapture{RESTStatus: 200, MCPText: `{"11111111-1111-1111-1111-111111111111":1}`, RESTBody: []byte(`{"22222222-2222-2222-2222-222222222222":1}`)})
	assert.NotEmpty(t, problems, "different unaliased UUID key sets are a fixture problem")
}

func TestParityExpectedChanges_RejectsUnexpectedDifference(t *testing.T) {
	t.Parallel()
	rule := apiparity.CompatRule{Tool: "t", Kind: apiparity.KindRemovedKey, Path: "$.secret"}
	assert.NotEmpty(t, validateExpectedRules(nil, []apiparity.CompatRule{rule}))
	assert.NotEmpty(t, validateExpectedRules([]parityExpectedDifference{{Rule: rule}}, []apiparity.CompatRule{rule}), "missing source must fail")
	assert.Empty(t, validateExpectedRules([]parityExpectedDifference{{Rule: rule, Source: "adapter/mcp fixture -> adapter/apimap fixture"}}, []apiparity.CompatRule{rule}))
}

func TestParityFixtures_ValidatesExpectedErrorCodes(t *testing.T) {
	t.Parallel()
	c := parityCase{Name: "missing", Expected: &parityExpectation{Status: 404, Code: "NOT_FOUND"}}
	cp := parityCapture{MCPError: true, RESTStatus: 404, MCPText: "missing", RESTBody: []byte(`{"error":"missing","code":"NOT_FOUND"}`)}
	require.Empty(t, validateParityExpected(c, caseInput{}, cp))
	cp.RESTStatus = 500
	assert.NotEmpty(t, validateParityExpected(c, caseInput{}, cp))
	cp.RESTStatus = 404
	cp.RESTBody = []byte(`{"error":"missing","code":"INTERNAL_ERROR"}`)
	assert.NotEmpty(t, validateParityExpected(c, caseInput{}, cp))
	c.Expected = nil
	assert.NotEmpty(t, validateParityExpected(c, caseInput{}, cp), "missing expectation is never implicit success")
	c.Expected = &parityExpectation{Status: 404}
	assert.NotEmpty(t, validateParityExpected(c, caseInput{}, cp), "missing expected error code")
}

func TestParityFixtures_ValidatesInteractiveReply(t *testing.T) {
	t.Parallel()
	c := parityCase{Expected: &parityExpectation{Status: 200, Reply: "fixture reply"}}
	in := caseInput{Path: map[string]string{"id": "run"}}
	cp := parityCapture{Accepted: true, RESTStatus: 200, MCPText: `{"instanceId":"run","status":"sent"}`, RESTBody: []byte(`{"instanceId":"run","status":"completed","reply":"fixture reply"}`)}
	require.Empty(t, validateParityExpected(c, in, cp))
	cp.RESTBody = []byte(`{"instanceId":"another-run","status":"completed","reply":"fixture reply"}`)
	assert.NotEmpty(t, validateParityExpected(c, in, cp))
	cp.RESTBody = []byte(`{"instanceId":"run","status":"completed","reply":"WRONG"}`)
	assert.NotEmpty(t, validateParityExpected(c, in, cp))
}

func TestParityFixtures_ValidatesRawContent(t *testing.T) {
	t.Parallel()
	c := parityCase{Expected: &parityExpectation{Status: 200, Raw: strp("hello")}}
	cp := parityCapture{RESTStatus: 200, MCPText: "hello", RESTBody: []byte(`{"content":"hello"}`)}
	require.Empty(t, validateParityExpected(c, caseInput{}, cp))
	cp.RESTBody = []byte(`{"content":"WRONG"}`)
	assert.NotEmpty(t, validateParityExpected(c, caseInput{}, cp))
}

func TestParityNumbers_PreserveLargeIntegersAndExponents(t *testing.T) {
	t.Parallel()
	for _, pair := range [][2]string{{"9007199254740992", "9007199254740993"}, {"1e100", "1e101"}} {
		rules, problems := deriveRules("t", caseInput{}, parityCapture{RESTStatus: 200, MCPText: `{"v":` + pair[0] + `}`, RESTBody: []byte(`{"v":` + pair[1] + `}`)})
		require.Empty(t, problems)
		assert.Contains(t, rules, apiparity.CompatRule{Tool: "t", Kind: apiparity.KindChangedValue, Path: "$.v"})
	}
	in := caseInput{Args: map[string]any{"variables": `{"v":9007199254740993}`, "cap": "1e100"}, JSONArgs: []string{"variables"}, NumArgs: []string{"cap"}, Body: json.RawMessage(`{"variables":{"v":9007199254740993},"cap":1e100}`)}
	rules, problems := deriveRules("t", in, parityCapture{RESTStatus: 200, MCPText: `{}`, RESTBody: []byte(`{}`)})
	require.Empty(t, problems)
	assert.Empty(t, rules, "transport decoding must not round or rewrite number lexemes")
}
