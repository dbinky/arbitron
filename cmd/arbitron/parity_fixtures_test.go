package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/arbitron/arbitron/adapter/apiparity"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	compatRulesPath = "../../adapter/apiparity/compat_rules.json"

	parityErrorEnvelopeNote = `tool errors: the plain-text MCP error becomes {"error":{"code":…,"message":…}} using the REST classifier's code`
	parityAcceptNote        = `MCP replied {"status":"sent","instanceId":…}; the canonical result is the accepted turn's InteractiveTurnResult`
	parityRawTextNote       = "MCP returned raw text; the canonical result is a JSON document"
)

// requiredCompatRules must be derived on every run.
var requiredCompatRules = []apiparity.CompatRule{
	{Tool: apiparity.AllTools, Kind: apiparity.KindChangedEnvelope, Path: "$", Note: parityErrorEnvelopeNote},
	{Tool: "instance_get", Kind: apiparity.KindRenamedKey, Path: "$.WorkflowName", Replacement: "$.workflowName"},
	{Tool: "interactive_send_message", Kind: apiparity.KindChangedEnvelope, Path: "$", Note: parityAcceptNote},
	{Tool: "system_settings_update", Kind: apiparity.KindRenamedKey, Path: "args.catalog_url", Replacement: "args.catalogUrl"},
	{Tool: "system_settings_update", Kind: apiparity.KindRenamedKey, Path: "args.teams_webhook_url", Replacement: "args.teamsWebhookUrl"},
	{Tool: "workflow_read_file", Kind: apiparity.KindChangedEnvelope, Path: "$", Note: parityRawTextNote},
}

// parityCapture is both full responses of one fixture.
type parityCapture struct {
	MCPError                bool
	MCPText                 string
	RESTStatus              int
	RESTType                string
	RESTBody                []byte
	SameWorld               bool
	Accepted                bool
	LegacyKind              apiparity.ResultKind
	MCPAliases, RESTAliases parityAliases
}

func TestParityFixtures(t *testing.T) {
	pinParityWorldEnv(t)
	cases := parityCases()
	require.Empty(t, fixtureCoverageProblems(cases))
	shared := bootParityWorld(t)

	var mu sync.Mutex
	var derived []apiparity.CompatRule
	omissions := map[string][]any{}
	runOne := func(t *testing.T, c parityCase, mw, rw *parityWorld) {
		in, cp := runParityCase(t, c, mw, rw)
		require.Empty(t, validateParityExpected(c, in, cp), "%s: independently authored expectation failed", c.Name)
		observedOmissions := map[string][]any{}
		rules, problems := deriveRulesObserved(c.Tool, in, cp, observedOmissions)
		for _, p := range problems {
			if c.Tool == "token_create" {
				t.Errorf("%s: %s (one-time token response withheld)", c.Name, p)
				continue
			}
			t.Errorf("%s: %s\n  MCP (error=%v): %.400s\n  REST %d: %.400s", c.Name, p, cp.MCPError, cp.MCPText, cp.RESTStatus, cp.RESTBody)
		}
		if in.Check != nil {
			in.Check(t, cp)
		}
		for _, problem := range validateExpectedRules(c.Expected.Differences, rules) {
			t.Error(problem)
		}
		mu.Lock()
		derived = append(derived, rules...)
		for key, values := range observedOmissions {
			omissions[key] = append(omissions[key], values...)
		}
		mu.Unlock()
	}
	t.Run("read", func(t *testing.T) {
		for _, c := range cases {
			if c.Mutates || shapeCaseTools()[c.Tool] {
				continue
			}
			t.Run(c.Name, func(t *testing.T) { runOne(t, c, shared, shared) })
		}
	})
	t.Run("mutate", func(t *testing.T) {
		for _, c := range cases {
			if !c.Mutates || shapeCaseTools()[c.Tool] {
				continue
			}
			t.Run(c.Name, func(t *testing.T) {
				t.Parallel()
				newWorld := c.NewWorld
				if newWorld == nil {
					newWorld = bootParityWorld
				}
				runOne(t, c, newWorld(t), newWorld(t))
			})
		}
	})
	if t.Failed() {
		t.Fatal("fixture failures above: compat_rules.json was neither checked nor regenerated")
	}

	// Phase 5: tools with shape cases are compared for full equality there.
	// Carry their frozen rules unchanged, including the shared error-envelope
	// rule, rather than re-deriving differences that no longer exist. Task 8
	// deletes this guard.
	if converged := shapeCaseTools(); len(converged) > 0 {
		frozen, err := os.ReadFile(compatRulesPath)
		require.NoError(t, err)
		frozenRules, err := apiparity.ParseCompatRules(frozen)
		require.NoError(t, err)
		for _, r := range frozenRules {
			if converged[r.Tool] || r.Tool == apiparity.AllTools {
				derived = append(derived, r)
			}
		}
	}
	merged, problems := mergeRules(resolveConditionalRenames(derived, omissions))
	require.Empty(t, problems)
	for _, want := range requiredCompatRules {
		assert.Contains(t, merged, want, "required compatibility rule not derived")
	}
	if t.Failed() {
		t.Fatal("required contract failed: compatibility file must not be regenerated")
	}
	onDisk, err := os.ReadFile(compatRulesPath)
	require.NoError(t, err)
	want, problem, err := compatGuard(merged, onDisk)
	require.NoError(t, err)
	if problem == "" {
		return
	}
	if os.Getenv("ARB_UPDATE_COMPAT") == "1" {
		require.NoError(t, os.WriteFile(compatRulesPath, want, 0o644))
		t.Logf("rewrote %s with %d rules", compatRulesPath, len(merged))
		return
	}
	t.Error(problem)
}

// --- derivation (pure) -------------------------------------------------------

// decodeParityValue preserves integer/decimal/exponent lexemes so the guard
// cannot hide a server projection that rounded a workflow input or variable.
func decodeParityValue(raw []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return fmt.Errorf("expected exactly one JSON value")
	}
	return nil
}

func deriveRules(tool string, in caseInput, cp parityCapture) ([]apiparity.CompatRule, []string) {
	return deriveRulesObserved(tool, in, cp, map[string][]any{})
}

func deriveRulesObserved(tool string, in caseInput, cp parityCapture, omissions map[string][]any) ([]apiparity.CompatRule, []string) {
	var problems []string
	restFailed := cp.RESTStatus >= 400
	if cp.MCPError != restFailed {
		return nil, []string{fmt.Sprintf("outcome differs: MCP error=%v, REST status %d", cp.MCPError, cp.RESTStatus)}
	}
	if cp.MCPError {
		var env struct {
			Error string `json:"error"`
			Code  string `json:"code"`
		}
		if json.Unmarshal(cp.RESTBody, &env) != nil || env.Code == "" || env.Error == "" {
			problems = append(problems, "REST error body is not the {error, code} envelope")
		}
		return []apiparity.CompatRule{{Tool: apiparity.AllTools, Kind: apiparity.KindChangedEnvelope, Path: "$", Note: parityErrorEnvelopeNote}}, problems
	}
	if in.Legacy {
		switch cp.LegacyKind {
		case apiparity.ResultLegacyRaw:
			if cp.RESTStatus != http.StatusOK || strings.HasPrefix(cp.RESTType, "application/json") || string(cp.RESTBody) != cp.MCPText {
				problems = append(problems, fmt.Sprintf("legacy raw route changed: status %d, type %q, bytes equal MCP text: %v", cp.RESTStatus, cp.RESTType, string(cp.RESTBody) == cp.MCPText))
			}
		case apiparity.ResultLegacyJSON:
			if cp.RESTStatus != http.StatusOK || !json.Valid(cp.RESTBody) {
				problems = append(problems, "legacy JSON route changed status or returned invalid JSON")
			}
			// The fixture Check must compare the full body against its independently
			// saved legacy manifest; MCP also includes arrangement and is not that oracle.
		case apiparity.ResultLegacyNoContent:
			if cp.RESTStatus != http.StatusNoContent || len(cp.RESTBody) != 0 {
				problems = append(problems, fmt.Sprintf("legacy no-content route changed: status %d, %d body bytes", cp.RESTStatus, len(cp.RESTBody)))
			}
		default:
			problems = append(problems, "legacy case without a legacy result kind")
		}
		return nil, problems
	}

	var rules []apiparity.CompatRule
	switch {
	case cp.Accepted:
		rules = append(rules, apiparity.CompatRule{Tool: tool, Kind: apiparity.KindChangedEnvelope, Path: "$", Note: parityAcceptNote})
	default:
		var mv, rv any
		mcpErr := decodeParityValue([]byte(cp.MCPText), &mv)
		restErr := decodeParityValue(cp.RESTBody, &rv)
		if restErr != nil {
			problems = append(problems, "canonical REST body is not JSON")
			break
		}
		if mcpErr != nil {
			rules = append(rules, apiparity.CompatRule{Tool: tool, Kind: apiparity.KindChangedEnvelope, Path: "$", Note: parityRawTextNote})
			break
		}
		var mProblems, rProblems []string
		mv, mProblems = normalizeParityValue(mv, "$", cp.MCPAliases)
		rv, rProblems = normalizeParityValue(rv, "$", cp.RESTAliases)
		problems = append(problems, mProblems...)
		problems = append(problems, rProblems...)
		d := &parityDiffer{tool: tool, values: true, omissions: omissions}
		d.diff(mv, rv, "$", false)
		rules = append(rules, d.rules...)
		problems = append(problems, d.problems...)
	}
	if in.WholeBody == "" {
		d := &parityDiffer{tool: tool, values: true}
		d.diff(mcpInputDoc(in), restInputDoc(in), "args", false)
		rules = append(rules, d.rules...)
		problems = append(problems, d.problems...)
	}
	return resolveConditionalRenames(rules, omissions), problems
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// mcpInputDoc is the MCP arguments not carried by the REST path/query/raw
// body, with JSON-string and numeric-string transport encodings decoded.
func mcpInputDoc(in caseInput) map[string]any {
	doc := map[string]any{}
	for k, v := range in.Args {
		if contains(in.Consumed, k) {
			continue
		}
		if s, ok := v.(string); ok && contains(in.JSONArgs, k) {
			var decoded any
			if decodeParityValue([]byte(s), &decoded) == nil {
				v = decoded
			}
		}
		if s, ok := v.(string); ok && contains(in.NumArgs, k) {
			var number any
			if decodeParityValue([]byte(s), &number) == nil {
				if n, ok := number.(json.Number); ok {
					v = n
				}
			}
		}
		doc[k] = v
	}
	return roundTripJSON(doc)
}

// restInputDoc is the REST JSON body as a generic document ({} when none).
func restInputDoc(in caseInput) map[string]any {
	if in.Body == nil {
		return map[string]any{}
	}
	return roundTripJSON(in.Body)
}

func roundTripJSON(v any) map[string]any {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(fmt.Sprintf("invalid parity fixture JSON input: %v", err))
	}
	var out map[string]any
	if err := decodeParityValue(raw, &out); err != nil || out == nil {
		panic(fmt.Sprintf("parity fixture body must be a JSON object: %v", err))
	}
	return out
}

type parityDiffer struct {
	tool      string
	values    bool
	problems  []string
	seen      map[string]bool
	rules     []apiparity.CompatRule
	omissions map[string][]any
}

func (d *parityDiffer) add(kind, path, replacement string) {
	key := kind + "\x00" + path + "\x00" + replacement
	if d.seen == nil {
		d.seen = map[string]bool{}
	}
	if d.seen[key] {
		return
	}
	d.seen[key] = true
	d.rules = append(d.rules, apiparity.CompatRule{Tool: d.tool, Kind: kind, Path: path, Replacement: replacement})
}

func jsonKindOf(v any) string {
	switch v.(type) {
	case map[string]any:
		return "object"
	case []any:
		return "array"
	case string:
		return "string"
	case json.Number, float64:
		return "number"
	case bool:
		return "bool"
	default:
		return "null"
	}
}

func (d *parityDiffer) diff(a, b any, path string, inArray bool) {
	ka, kb := jsonKindOf(a), jsonKindOf(b)
	if ka != kb {
		if path == "$" {
			d.add(apiparity.KindChangedEnvelope, path, "")
		} else {
			d.add(apiparity.KindChangedValue, path, "")
		}
		return
	}
	switch ka {
	case "object":
		ma, mb := a.(map[string]any), b.(map[string]any)
		if isIDKeyed(ma) && isIDKeyed(mb) && strings.Join(sortedKeys(ma), "\x00") != strings.Join(sortedKeys(mb), "\x00") {
			// Fixture normalization MUST first replace generated UUID keys with
			// stable entity aliases. UUID sort order cannot pair different worlds.
			// Unaliased ID-keyed maps are a fixture error, never union-merged.
			d.problems = append(d.problems, "unaliased generated-ID object at "+path)
			return
		}
		for _, k := range sortedKeys(ma) {
			child := path + "." + k
			if vb, ok := mb[k]; ok {
				d.diff(ma[k], vb, child, inArray)
				continue
			}
			if k2, ok := renameTarget(k, ma, mb); ok {
				d.add(apiparity.KindRenamedKey, child, path+"."+k2)
				d.diff(ma[k], mb[k2], child, inArray)
				continue
			}
			d.add(apiparity.KindRemovedKey, child, "")
			if d.omissions != nil {
				key := d.tool + " " + child
				d.omissions[key] = append(d.omissions[key], ma[k])
			}
		}
	case "array":
		ea, eb := a.([]any), b.([]any)
		if len(ea) != len(eb) {
			d.add(apiparity.KindChangedValue, path, "")
		}
		for i := 0; i < len(ea) && i < len(eb); i++ {
			d.diff(ea[i], eb[i], path+"[]", true)
		}
	default:
		if d.values && normalizeScalar(a, path) != normalizeScalar(b, path) {
			d.add(apiparity.KindChangedValue, path, "")
		}
	}
}

func canonKey(k string) string { return strings.ToLower(strings.ReplaceAll(k, "_", "")) }

func renameTarget(k string, ma, mb map[string]any) (string, bool) {
	for _, k2 := range sortedKeys(mb) {
		if _, inA := ma[k2]; !inA && canonKey(k2) == canonKey(k) {
			return k2, true
		}
	}
	return "", false
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

var parityUUID = regexp.MustCompile(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`)

func isIDKeyed(m map[string]any) bool {
	if len(m) == 0 {
		return false
	}
	for k := range m {
		if !parityUUID.MatchString(k) || len(k) != 36 {
			return false
		}
	}
	return true
}

// normalizeScalar preserves remaining scalar values exactly, including UUIDs,
// token-looking strings, and timestamp-looking user data.
func normalizeScalar(v any, path string) string {
	s, ok := v.(string)
	if !ok {
		return fmt.Sprintf("%T:%v", v, v)
	}
	return "string:" + s
}

// mergeRules dedupes rules across fixtures and reports contradictions.
func mergeRules(rules []apiparity.CompatRule) ([]apiparity.CompatRule, []string) {
	byKey := map[string]apiparity.CompatRule{}
	kindsAt := map[string]map[string]bool{}
	var problems []string
	for _, r := range rules {
		key := r.Tool + " " + r.Path + " " + r.Kind
		if prev, ok := byKey[key]; ok {
			if prev.Replacement != r.Replacement {
				problems = append(problems, fmt.Sprintf("%s %s renamed to both %s and %s", r.Tool, r.Path, prev.Replacement, r.Replacement))
			}
			continue
		}
		byKey[key] = r
		at := r.Tool + " " + r.Path
		if kindsAt[at] == nil {
			kindsAt[at] = map[string]bool{}
		}
		kindsAt[at][r.Kind] = true
	}
	for at, kinds := range kindsAt {
		if kinds[apiparity.KindRemovedKey] && kinds[apiparity.KindRenamedKey] {
			problems = append(problems, at+" is both removed and renamed")
		}
	}
	out := make([]apiparity.CompatRule, 0, len(byKey))
	for _, r := range byKey {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Tool != b.Tool {
			return a.Tool < b.Tool
		}
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		return a.Kind < b.Kind
	})
	sort.Strings(problems)
	return out, problems
}

// compatGuard returns the canonical bytes for derived and, when they differ
// from onDisk, a problem naming every missing / unobserved rule.
func compatGuard(derived []apiparity.CompatRule, onDisk []byte) ([]byte, string, error) {
	want, err := apiparity.FormatCompatRules(derived)
	if err != nil {
		return nil, "", err
	}
	if bytes.Equal(want, onDisk) {
		return want, "", nil
	}
	current, _ := apiparity.ParseCompatRules(onDisk)
	label := func(r apiparity.CompatRule) string {
		return fmt.Sprintf("  %s %s %s %s", r.Tool, r.Kind, r.Path, r.Replacement)
	}
	have := map[string]bool{}
	for _, r := range current {
		have[label(r)] = true
	}
	got := map[string]bool{}
	var missing, unobserved []string
	for _, r := range derived {
		got[label(r)] = true
		if !have[label(r)] {
			missing = append(missing, label(r))
		}
	}
	for _, r := range current {
		if !got[label(r)] {
			unobserved = append(unobserved, label(r))
		}
	}
	return want, fmt.Sprintf("adapter/apiparity/compat_rules.json is stale: %d rule(s) missing, %d rule(s) no longer observed.\n"+
		"Regenerate with: ARB_UPDATE_COMPAT=1 go test ./cmd/arbitron -run '^TestParityFixtures$' -count=1 -timeout 30m, review the diff, and commit it.\n"+
		"missing:\n%s\nno longer observed:\n%s", len(missing), len(unobserved), strings.Join(missing, "\n"), strings.Join(unobserved, "\n")), nil
}

// fixtureCoverageProblems: every non-exempt row has a fixture; every fixture
// names a non-exempt row; names are unique.
func fixtureCoverageProblems(cases []parityCase) []string {
	var problems []string
	covered := map[string]bool{}
	names := map[string]bool{}
	for _, c := range cases {
		if names[c.Name] {
			problems = append(problems, "duplicate fixture "+c.Name)
		}
		names[c.Name] = true
		row, ok := apiparity.Lookup(c.Tool)
		switch {
		case !ok:
			problems = append(problems, "fixture "+c.Name+" names no parity row")
		case row.Exempt != "":
			problems = append(problems, "fixture "+c.Name+" targets exempt row "+c.Tool)
		}
		covered[c.Tool] = true
	}
	for _, row := range apiparity.Rows() {
		if row.Exempt == "" && !covered[row.Tool] {
			problems = append(problems, "row "+row.Tool+" has no fixture")
		}
	}
	sort.Strings(problems)
	return problems
}

// --- meta-tests --------------------------------------------------------------

func TestParityFixtures_CaseTableCoversEveryRow(t *testing.T) {
	cases := parityCases()
	assert.Empty(t, fixtureCoverageProblems(cases))

	var withoutHistory []parityCase
	for _, c := range cases {
		if c.Tool != "interactive_get_history" {
			withoutHistory = append(withoutHistory, c)
		}
	}
	assert.Equal(t, []string{"row interactive_get_history has no fixture"}, fixtureCoverageProblems(withoutHistory))
	dup := append(append([]parityCase(nil), cases...), cases[0])
	assert.Contains(t, fixtureCoverageProblems(dup), "duplicate fixture "+cases[0].Name)
	exempt := append(append([]parityCase(nil), cases...), parityRead("instance_subscribe", "x", nil))
	assert.Contains(t, fixtureCoverageProblems(exempt), "fixture instance_subscribe/x targets exempt row instance_subscribe")
}

func TestParityFixtures_RequiredCategories(t *testing.T) {
	labels := map[string]bool{}
	for _, c := range parityCases() {
		labels[c.Name] = true
	}
	for _, name := range []string{
		"connection_list/defaults", "instance_list/window", "user_list/window", "instance_list/as-user-empty",
		"user_list/as-user-forbidden", "connection_get/redacted-credentials", "notification_list/dismissed-empty",
		"trace_interventions/empty", "workflow_read_file/legacy-raw", "workflow_delete/legacy-no-content",
		"workflow_delete_file/legacy-no-content", "schedule_delete/legacy-no-content", "token_revoke/legacy-no-content",
		"workflow_get/legacy-json", "workflow_write_file/legacy-json",
		"workflow_layout_retry/stale-revision", "instance_layout_retry/stale-revision",
		"interactive_send_message/accept-completion", "workflow_list_files/lib", "workflow_read_file/lib-private",
	} {
		assert.True(t, labels[name], "required fixture category missing: %s", name)
	}
}

func TestDeriveRules_KeyRenamesRemovalsAndTypes(t *testing.T) {
	cp := parityCapture{RESTStatus: 200,
		MCPText:  `{"ID":"a","WorkflowName":"wf","State":"done","Extra":1,"Count":"3","nested":{"snake_key":true}}`,
		RESTBody: []byte(`{"id":"a","workflowName":"wf","state":"done","count":3,"nested":{"snakeKey":true}}`)}
	rules, problems := deriveRules("t", caseInput{}, cp)
	require.Empty(t, problems)
	assert.ElementsMatch(t, []apiparity.CompatRule{
		{Tool: "t", Kind: apiparity.KindRenamedKey, Path: "$.Count", Replacement: "$.count"},
		{Tool: "t", Kind: apiparity.KindChangedValue, Path: "$.Count"},
		{Tool: "t", Kind: apiparity.KindRemovedKey, Path: "$.Extra"},
		{Tool: "t", Kind: apiparity.KindRenamedKey, Path: "$.ID", Replacement: "$.id"},
		{Tool: "t", Kind: apiparity.KindRenamedKey, Path: "$.State", Replacement: "$.state"},
		{Tool: "t", Kind: apiparity.KindRenamedKey, Path: "$.WorkflowName", Replacement: "$.workflowName"},
		{Tool: "t", Kind: apiparity.KindRenamedKey, Path: "$.nested.snake_key", Replacement: "$.nested.snakeKey"},
	}, rules)

	envelope, _ := deriveRules("t", caseInput{}, parityCapture{RESTStatus: 200, MCPText: `[{"a":1}]`, RESTBody: []byte(`{"items":[{"a":1}]}`)})
	assert.Equal(t, []apiparity.CompatRule{{Tool: "t", Kind: apiparity.KindChangedEnvelope, Path: "$"}}, envelope)
}

func TestDeriveRules_ValuesComparedAcrossEquivalentWorlds(t *testing.T) {
	for _, sameWorld := range []bool{true, false} {
		cp := parityCapture{RESTStatus: 200, SameWorld: sameWorld,
			MCPText:  `{"name":"a","list":[{"v":"x"}]}`,
			RESTBody: []byte(`{"name":"b","list":[{"v":"y"}]}`)}
		rules, problems := deriveRules("t", caseInput{}, cp)
		require.Empty(t, problems)
		assert.ElementsMatch(t, []apiparity.CompatRule{
			{Tool: "t", Kind: apiparity.KindChangedValue, Path: "$.name"},
			{Tool: "t", Kind: apiparity.KindChangedValue, Path: "$.list[].v"},
		}, rules)
	}
}

func TestDeriveRules_ArrayCardinalityAndEmptyMismatchAreVisible(t *testing.T) {
	for _, body := range []string{`{"items":[{"v":1}]}`, `{"items":[{"v":1},{"v":2}]}`} {
		rules, problems := deriveRules("t", caseInput{}, parityCapture{RESTStatus: 200,
			MCPText: `{"items":[]}`, RESTBody: []byte(body)})
		require.Empty(t, problems)
		assert.Contains(t, rules, apiparity.CompatRule{Tool: "t", Kind: apiparity.KindChangedValue, Path: "$.items"})
	}
}

func TestDeriveRules_UnaliasedIDKeyedMapsCannotPass(t *testing.T) {
	rules, problems := deriveRules("t", caseInput{}, parityCapture{RESTStatus: 200,
		MCPText:  `{"11111111-1111-1111-1111-111111111111":{"Foo":1}}`,
		RESTBody: []byte(`{"22222222-2222-2222-2222-222222222222":{"foo":1}}`)})
	assert.Empty(t, rules)
	require.Contains(t, problems, "unaliased generated-ID object at $")
}

func TestDeriveRules_OutcomeMismatchIsAProblemNotARule(t *testing.T) {
	rules, problems := deriveRules("t", caseInput{}, parityCapture{MCPError: true, MCPText: "boom", RESTStatus: 200, RESTBody: []byte(`{}`)})
	assert.Empty(t, rules)
	require.Len(t, problems, 1)
	assert.Contains(t, problems[0], "outcome differs")

	rules, problems = deriveRules("t", caseInput{}, parityCapture{MCPError: false, MCPText: "{}", RESTStatus: 404, RESTBody: []byte(`{"error":"x","code":"NOT_FOUND"}`)})
	assert.Empty(t, rules)
	assert.Len(t, problems, 1)
}

func TestDeriveRules_BothFailIsTheErrorEnvelopeRule(t *testing.T) {
	rules, problems := deriveRules("t", caseInput{}, parityCapture{MCPError: true, MCPText: "workflow not found", RESTStatus: 404, RESTBody: []byte(`{"error":"not found","code":"NOT_FOUND"}`)})
	assert.Empty(t, problems)
	assert.Equal(t, []apiparity.CompatRule{{Tool: apiparity.AllTools, Kind: apiparity.KindChangedEnvelope, Path: "$", Note: parityErrorEnvelopeNote}}, rules)
	_, problems = deriveRules("t", caseInput{}, parityCapture{MCPError: true, MCPText: "x", RESTStatus: 500, RESTBody: []byte(`oops`)})
	assert.Equal(t, []string{"REST error body is not the {error, code} envelope"}, problems)
}

func TestDeriveRules_RawTextAndAccept(t *testing.T) {
	rules, problems := deriveRules("t", caseInput{}, parityCapture{RESTStatus: 200, MCPText: "hello", RESTBody: []byte(`{"content":"hello"}`)})
	assert.Empty(t, problems)
	assert.Equal(t, []apiparity.CompatRule{{Tool: "t", Kind: apiparity.KindChangedEnvelope, Path: "$", Note: parityRawTextNote}}, rules)

	_, problems = deriveRules("t", caseInput{}, parityCapture{RESTStatus: 200, MCPText: "{}", RESTBody: []byte(`raw`)})
	assert.Equal(t, []string{"canonical REST body is not JSON"}, problems)

	rules, _ = deriveRules("t", caseInput{Args: map[string]any{"instanceId": "x", "content": "hi"}, Consumed: []string{"instanceId"}, Body: map[string]any{"content": "hi"}},
		parityCapture{RESTStatus: 200, Accepted: true, MCPText: `{"status":"sent","instanceId":"x"}`, RESTBody: []byte(`{"status":"completed"}`)})
	assert.Equal(t, []apiparity.CompatRule{{Tool: "t", Kind: apiparity.KindChangedEnvelope, Path: "$", Note: parityAcceptNote}}, rules)
}

func TestDeriveRules_LegacyChecks(t *testing.T) {
	ok := parityCapture{RESTStatus: 200, RESTType: "application/octet-stream", MCPText: "hello", RESTBody: []byte("hello"), LegacyKind: apiparity.ResultLegacyRaw}
	rules, problems := deriveRules("t", caseInput{Legacy: true}, ok)
	assert.Empty(t, rules)
	assert.Empty(t, problems)
	bad := ok
	bad.RESTBody = []byte(`{"content":"hello"}`)
	bad.RESTType = "application/json"
	_, problems = deriveRules("t", caseInput{Legacy: true}, bad)
	assert.Len(t, problems, 1, "legacy raw bytes are compared byte-for-byte, never parsed")

	nc := parityCapture{RESTStatus: 204, MCPText: `{"status":"deleted"}`, LegacyKind: apiparity.ResultLegacyNoContent}
	_, problems = deriveRules("t", caseInput{Legacy: true}, nc)
	assert.Empty(t, problems)
	nc.RESTStatus, nc.RESTBody = 200, []byte(`{}`)
	_, problems = deriveRules("t", caseInput{Legacy: true}, nc)
	assert.Len(t, problems, 1)
}

func TestDeriveRules_Arguments(t *testing.T) {
	in := caseInput{
		Args:     map[string]any{"catalog_url": "x", "teams_webhook_url": "y", "id": "1", "variables": `{"a":1}`, "globalCap": "4"},
		Body:     map[string]any{"catalogUrl": "x", "teamsWebhookUrl": "y", "variables": map[string]any{"a": 1}, "globalCap": 4},
		Consumed: []string{"id"}, JSONArgs: []string{"variables"}, NumArgs: []string{"globalCap"},
	}
	rules, _ := deriveRules("s", in, parityCapture{RESTStatus: 200, MCPText: "{}", RESTBody: []byte("{}")})
	assert.ElementsMatch(t, []apiparity.CompatRule{
		{Tool: "s", Kind: apiparity.KindRenamedKey, Path: "args.catalog_url", Replacement: "args.catalogUrl"},
		{Tool: "s", Kind: apiparity.KindRenamedKey, Path: "args.teams_webhook_url", Replacement: "args.teamsWebhookUrl"},
	}, rules, "transport encodings are decoded; only names differ")

	rules, _ = deriveRules("s", caseInput{Args: map[string]any{"extra": 1}}, parityCapture{RESTStatus: 200, MCPText: "{}", RESTBody: []byte("{}")})
	assert.Equal(t, []apiparity.CompatRule{{Tool: "s", Kind: apiparity.KindRemovedKey, Path: "args.extra"}}, rules)

	rules, _ = deriveRules("s", caseInput{Args: map[string]any{"manifest": `{"a":1}`}, WholeBody: "manifest", Body: json.RawMessage(`{"a":1}`)},
		parityCapture{RESTStatus: 200, MCPText: "{}", RESTBody: []byte("{}")})
	assert.Empty(t, rules)
}

func TestMergeRules_DedupesAndReportsContradictions(t *testing.T) {
	r := apiparity.CompatRule{Tool: "t", Kind: apiparity.KindRemovedKey, Path: "$.a"}
	merged, problems := mergeRules([]apiparity.CompatRule{r, r})
	assert.Equal(t, []apiparity.CompatRule{r}, merged)
	assert.Empty(t, problems)

	_, problems = mergeRules([]apiparity.CompatRule{
		{Tool: "t", Kind: apiparity.KindRenamedKey, Path: "$.A", Replacement: "$.a"},
		{Tool: "t", Kind: apiparity.KindRenamedKey, Path: "$.A", Replacement: "$.aa"},
	})
	assert.Equal(t, []string{"t $.A renamed to both $.a and $.aa"}, problems)

	_, problems = mergeRules([]apiparity.CompatRule{
		{Tool: "t", Kind: apiparity.KindRenamedKey, Path: "$.A", Replacement: "$.a"},
		{Tool: "t", Kind: apiparity.KindRemovedKey, Path: "$.A"},
	})
	assert.Equal(t, []string{"t $.A is both removed and renamed"}, problems)
}

func TestCompatGuard_StaleFileFails(t *testing.T) {
	derived := []apiparity.CompatRule{{Tool: "t", Kind: apiparity.KindRemovedKey, Path: "$.a"}}
	want, problem, err := compatGuard(derived, []byte("[]\n"))
	require.NoError(t, err)
	assert.Contains(t, problem, "is stale: 1 rule(s) missing, 0 rule(s) no longer observed")
	assert.Contains(t, problem, "ARB_UPDATE_COMPAT=1")
	assert.Contains(t, problem, "t removed_key $.a")

	_, problem, err = compatGuard(nil, want)
	require.NoError(t, err)
	assert.Contains(t, problem, "0 rule(s) missing, 1 rule(s) no longer observed")
}

func TestCompatGuard_CurrentFilePasses(t *testing.T) {
	derived := []apiparity.CompatRule{{Tool: "t", Kind: apiparity.KindRemovedKey, Path: "$.a"}}
	want, err := apiparity.FormatCompatRules(derived)
	require.NoError(t, err)
	got, problem, err := compatGuard(derived, want)
	require.NoError(t, err)
	assert.Empty(t, problem)
	assert.Equal(t, want, got)
}

func TestExpandParityPathAndBindingChoice(t *testing.T) {
	p, err := expandParityPath("/workflows/{name}/files/*", map[string]string{"name": "cli wf", "*": "prompts/a b.md"})
	require.NoError(t, err)
	assert.Equal(t, "/workflows/cli%20wf/files/prompts/a%20b.md", p)
	_, err = expandParityPath("/workflows/{name}/groups/{nodeId}", map[string]string{"name": "x"})
	assert.Error(t, err)

	b, err := pickParityBinding("workflow_group_get", "", map[string]string{"name": "x"})
	require.NoError(t, err)
	assert.Equal(t, "/workflows/{name}/groups", b.Path, "without nodeId the list binding is chosen")
	b, err = pickParityBinding("workflow_group_get", "", map[string]string{"name": "x", "nodeId": "g"})
	require.NoError(t, err)
	assert.Equal(t, "/workflows/{name}/groups/{nodeId}", b.Path)
	b, err = pickParityBinding("interactive_send_message", "accept", map[string]string{"id": "i"})
	require.NoError(t, err)
	assert.Equal(t, apiparity.ResultAccepted, b.Result)
	assert.Equal(t, apiparity.ResultLegacyNoContent, legacyKindFor(apiparity.Binding{Method: "DELETE", Path: "/workflows/{name}"}))
	assert.Equal(t, apiparity.ResultLegacyRaw, legacyKindFor(apiparity.Binding{Method: "GET", Path: "/workflows/{name}/files/*"}))
}
