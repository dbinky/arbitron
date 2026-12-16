package apiparity

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
)

// CompatRule records a removed/renamed key, changed value or changed envelope
// in an MCP response or request argument relative to canonical REST.
type CompatRule struct {
	Tool        string `json:"tool"`
	Kind        string `json:"kind"`
	Path        string `json:"path"`
	Replacement string `json:"replacement,omitempty"`
	Note        string `json:"note,omitempty"`
}

// Compatibility-rule kinds.
const (
	KindRemovedKey      = "removed_key"
	KindRenamedKey      = "renamed_key"
	KindChangedValue    = "changed_value"
	KindChangedEnvelope = "changed_envelope"
)

// AllTools identifies a changed-envelope rule applying to every MCP tool.
const AllTools = "*"

//go:embed compat_rules.json removed_tools.json
var dataFS embed.FS

// CompatibilityRules returns independently decoded embedded rules. Invalid
// embedded data is a build defect and panics; tests enforce canonical bytes.
func CompatibilityRules() []CompatRule {
	raw, err := dataFS.ReadFile("compat_rules.json")
	if err != nil {
		panic(fmt.Sprintf("apiparity: %v", err))
	}
	rules, err := ParseCompatRules(raw)
	if err != nil {
		panic(fmt.Sprintf("apiparity: compat_rules.json: %v", err))
	}
	return rules
}

// RemovedTools returns an independent copy of the historical removed-tool list.
func RemovedTools() []string {
	raw, err := dataFS.ReadFile("removed_tools.json")
	if err != nil {
		panic(fmt.Sprintf("apiparity: %v", err))
	}
	var names []string
	if err := json.Unmarshal(raw, &names); err != nil {
		panic(fmt.Sprintf("apiparity: removed_tools.json: %v", err))
	}
	return names
}

// ParseCompatRules strictly decodes a single JSON array and validates kinds,
// paths, rename targets and canonical (Tool, Path, Kind) order without duplicates.
func ParseCompatRules(data []byte) ([]CompatRule, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var rules []CompatRule
	if err := dec.Decode(&rules); err != nil {
		return nil, fmt.Errorf("decode compatibility rules: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("decode compatibility rules: trailing data after the array")
	}
	if rules == nil {
		return nil, errors.New("decode compatibility rules: expected an array, not null")
	}
	for i, r := range rules {
		if err := validateRule(r); err != nil {
			return nil, fmt.Errorf("rule %d (%s %s): %w", i, r.Tool, r.Path, err)
		}
		if i > 0 && !ruleLess(rules[i-1], r) {
			return nil, fmt.Errorf("rule %d (%s %s %s): rules must be sorted by tool, path, kind without duplicates", i, r.Tool, r.Path, r.Kind)
		}
	}
	return rules, nil
}

// FormatCompatRules sorts a copy and renders a validated, two-space indented
// JSON array with a trailing newline. Nil input formats as an empty array.
func FormatCompatRules(rules []CompatRule) ([]byte, error) {
	sorted := append([]CompatRule{}, rules...)
	sort.SliceStable(sorted, func(i, j int) bool { return ruleLess(sorted[i], sorted[j]) })
	out, err := json.MarshalIndent(sorted, "", "  ")
	if err != nil {
		return nil, err
	}
	out = append(out, '\n')
	if _, err := ParseCompatRules(out); err != nil {
		return nil, err
	}
	return out, nil
}

func ruleLess(a, b CompatRule) bool {
	if a.Tool != b.Tool {
		return a.Tool < b.Tool
	}
	if a.Path != b.Path {
		return a.Path < b.Path
	}
	return a.Kind < b.Kind
}

func validateRule(r CompatRule) error {
	if strings.TrimSpace(r.Tool) == "" {
		return errors.New("tool is required")
	}
	switch r.Kind {
	case KindRemovedKey, KindChangedValue, KindChangedEnvelope:
		if r.Replacement != "" {
			return fmt.Errorf("%s takes no replacement", r.Kind)
		}
	case KindRenamedKey:
		if !validRulePath(r.Replacement) {
			return fmt.Errorf("renamed_key needs a replacement path, got %q", r.Replacement)
		}
	default:
		return fmt.Errorf("unknown kind %q", r.Kind)
	}
	if !validRulePath(r.Path) {
		return fmt.Errorf("invalid path %q", r.Path)
	}
	if r.Tool == AllTools && r.Kind != KindChangedEnvelope {
		return errors.New("an all-tools rule must be changed_envelope")
	}
	return nil
}

// validRulePath accepts response paths rooted at $ (including array elements)
// and request paths rooted at args. Empty keys and indexed arrays are invalid.
func validRulePath(p string) bool {
	switch {
	case strings.HasPrefix(p, "$"):
		p = p[1:]
	case strings.HasPrefix(p, "args."):
		p = p[len("args"):]
	default:
		return false
	}
	for p != "" {
		if strings.HasPrefix(p, "[]") {
			p = p[2:]
			continue
		}
		if p[0] != '.' {
			return false
		}
		p = p[1:]
		n := strings.IndexAny(p, ".[]")
		if n == -1 {
			return p != ""
		}
		if n == 0 {
			return false
		}
		p = p[n:]
	}
	return true
}
