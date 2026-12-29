// Package arbgen generates the bundled ARB-* sample workflows and their
// scripts/_lib/arb library from the orchestrator export and scripts/arb/lib.
package arbgen

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Table is the alias-to-role and rewrite table loaded from table.json.
type Table struct {
	Workflows        []string                    `json:"workflows"`
	Roles            map[string]string           `json:"roles"`
	RoleFamilies     map[string]RoleFamily       `json:"role_families"`
	Literals         map[string][]LiteralEntry   `json:"literals"`
	Routes           map[string][]RouteEntry     `json:"routes"`
	Descriptions     map[string]DescriptionEntry `json:"descriptions"`
	Labels           map[string][]LabelEntry     `json:"labels"`
	ProfileNotes     map[string]string           `json:"profile_notes,omitempty"`
	UnreachableNodes map[string][]string         `json:"unreachable_nodes,omitempty"`
}

// RoleFamily describes one bundled role's family and representative model.
type RoleFamily struct {
	Family  string `json:"family"`
	Model   string `json:"model"`
	Kind    string `json:"kind,omitempty"`
	Backend string `json:"backend,omitempty"`
}

// LiteralEntry accounts for one family-token literal in a live workflow node.
type LiteralEntry struct {
	Node    string `json:"node"`
	Pointer string `json:"pointer"`
	Live    string `json:"live"`
	Action  string `json:"action"`
	Role    string `json:"role,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

// RouteEntry rewrites one conditional output.
type RouteEntry struct {
	Node      string `json:"node"`
	Field     string `json:"field"`
	Condition *int   `json:"condition,omitempty"`
	Live      string `json:"live"`
	Bundled   string `json:"bundled"`
	Decision  string `json:"decision"`
}

// DescriptionEntry rewrites a workflow's top-level description.
type DescriptionEntry struct {
	Live    string `json:"live"`
	Bundled string `json:"bundled"`
}

// LabelEntry rewrites one node label or description.
type LabelEntry struct {
	Node    string `json:"node"`
	Field   string `json:"field"`
	Live    string `json:"live"`
	Bundled string `json:"bundled"`
}

// LoadTable loads table.json from path.
func LoadTable(path string) (Table, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Table{}, fmt.Errorf("reading table %s: %w", path, err)
	}
	var t Table
	if err := json.Unmarshal(data, &t); err != nil {
		return Table{}, fmt.Errorf("parsing table %s: %w", path, err)
	}
	return t, nil
}

// libRefRE extracts plain @lib references from prompt prose, stopping at
// prompt quoting boundaries. Include directives are parsed with the engine's
// trimming semantics in promptLibRefs; manifest references come from decoded
// JSON strings, where quote characters are ordinary path characters.
var libRefRE = regexp.MustCompile(`@lib/arb/([^"'\r\n}` + "`" + `]+)`)

// Generate returns every generated file keyed by its path relative to samples/.
// Any error returns a nil map.
func Generate(exportDir, libDir string, t Table) (map[string][]byte, error) {
	files := map[string][]byte{}
	libRefs := map[string]bool{}

	for _, wf := range t.Workflows {
		wfFiles, err := generateWorkflow(exportDir, wf, t)
		if err != nil {
			return nil, err
		}
		for rel, data := range wfFiles {
			files[wf+"/"+rel] = data
			var refs []string
			if rel == "workflow.json" {
				refs, err = manifestLibRefs(data)
				if err != nil {
					return nil, fmt.Errorf("%s/%s: %w", wf, rel, err)
				}
			} else {
				refs = promptLibRefs(data)
			}
			for _, ref := range refs {
				libRefs[ref] = true
			}
		}
	}

	libRoot, err := filepath.EvalSymlinks(libDir)
	if err != nil {
		return nil, fmt.Errorf("resolving lib dir %s: %w", libDir, err)
	}

	names := make([]string, 0, len(libRefs))
	for ref := range libRefs {
		names = append(names, ref)
	}
	sort.Strings(names)
	seen := map[string]bool{}
	for len(names) > 0 {
		ref := names[0]
		names = names[1:]
		if seen[ref] {
			continue
		}
		if err := validateLibRef(ref); err != nil {
			return nil, fmt.Errorf("referenced lib file %s: %w", ref, err)
		}
		seen[ref] = true
		source, err := containedLibFile(libDir, libRoot, ref)
		if err != nil {
			return nil, err
		}
		data, err := os.ReadFile(source)
		if err != nil {
			return nil, fmt.Errorf("reading referenced lib file %s: %w", ref, err)
		}
		files["_lib/arb/"+ref] = data
		dir := path.Dir(ref)
		for _, raw := range shellHereRefs(data) {
			if err := validateLibRef(raw); err != nil {
				return nil, fmt.Errorf("lib file %s references %s: %w", ref, raw, err)
			}
			sibling := raw
			if dir != "." {
				sibling = dir + "/" + raw
			}
			if err := validateLibRef(sibling); err != nil {
				return nil, fmt.Errorf("lib file %s references %s: %w", ref, raw, err)
			}
			if !seen[sibling] {
				names = append(names, sibling)
			}
		}
	}
	return files, nil
}

func validateLibRef(ref string) error {
	if ref == "" {
		return fmt.Errorf("empty path")
	}
	if strings.ContainsAny(ref, "\\\x00") {
		return fmt.Errorf("contains a backslash or NUL")
	}
	if strings.HasPrefix(ref, "/") {
		return fmt.Errorf("is absolute")
	}
	for _, seg := range strings.Split(ref, "/") {
		switch seg {
		case "", ".", "..":
			return fmt.Errorf("contains an empty, dot or traversal component")
		}
	}
	return nil
}

func promptLibRefs(data []byte) []string {
	const (
		includeOpen  = "{{include:"
		includeClose = "}}"
		libPrefix    = "@lib/arb/"
	)
	var refs []string
	for {
		idx := bytes.Index(data, []byte(includeOpen))
		if idx < 0 {
			refs = append(refs, plainPromptLibRefs(data)...)
			return refs
		}
		refs = append(refs, plainPromptLibRefs(data[:idx])...)
		tail := data[idx+len(includeOpen):]
		end := bytes.Index(tail, []byte(includeClose))
		if end < 0 {
			refs = append(refs, plainPromptLibRefs(tail)...)
			return refs
		}
		incPath := strings.TrimSpace(string(tail[:end]))
		if strings.HasPrefix(incPath, libPrefix) {
			if ref := strings.TrimPrefix(incPath, libPrefix); ref != "" {
				refs = append(refs, ref)
			}
		}
		data = tail[end+len(includeClose):]
	}
}

func plainPromptLibRefs(data []byte) []string {
	var refs []string
	for _, m := range libRefRE.FindAllSubmatch(data, -1) {
		refs = append(refs, string(m[1]))
	}
	return refs
}

func manifestLibRefs(data []byte) ([]string, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var root any
	if err := dec.Decode(&root); err != nil {
		return nil, fmt.Errorf("decoding generated workflow manifest: %w", err)
	}
	var refs []string
	var walk func(any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			keys := make([]string, 0, len(x))
			for k := range x {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				walk(x[k])
			}
		case []any:
			for _, item := range x {
				walk(item)
			}
		case string:
			refs = append(refs, manifestRefsInString(x)...)
		}
	}
	walk(root)
	return refs, nil
}

func manifestRefsInString(s string) []string {
	const prefix = "@lib/arb/"
	idx := strings.Index(s, prefix)
	if idx < 0 {
		return nil
	}
	ref := s[idx+len(prefix):]
	if ref == "" {
		return nil
	}
	return []string{ref}
}

// shellHereDoc is one pending quoted or unquoted here-document body whose
// delimiter must be skipped once the opening line ends.
type shellHereDoc struct {
	delim     string
	stripTabs bool
	quoted    bool
}

func shellHereRefs(data []byte) []string {
	const here = "$HERE/"
	const hereBrace = "${HERE}/"
	var refs []string
	var pending []shellHereDoc
	state := byte(0)
	for i := 0; i < len(data); {
		c := data[i]
		switch state {
		case 0:
			if c == '$' && i+2 < len(data) && data[i+1] == '(' && data[i+2] == '(' {
				if next, ok := skipShellArithmetic(data, i, true); ok {
					i = next
					continue
				}
			}
			if c == '(' && i+1 < len(data) && data[i+1] == '(' {
				if next, ok := skipShellArithmetic(data, i, false); ok {
					i = next
					continue
				}
			}
			if c == '#' && isShellCommentStart(data, i) {
				for i < len(data) && data[i] != '\n' {
					i++
				}
				continue
			}
			switch c {
			case '\\':
				i += 2
				continue
			case '\'':
				state = '\''
				i++
				continue
			case '"':
				state = '"'
				i++
				continue
			case '\n':
				i++
				if len(pending) > 0 {
					i = skipShellHereDocs(data, i, pending, &refs)
					pending = nil
				}
				continue
			case '<':
				if i+1 < len(data) && data[i+1] == '<' && !(i+2 < len(data) && data[i+2] == '<') {
					if doc, next, ok := parseShellHereDoc(data, i); ok {
						pending = append(pending, doc)
						i = next
						continue
					}
				}
			}
			prefixLen := 0
			if bytes.HasPrefix(data[i:], []byte(here)) {
				prefixLen = len(here)
			} else if bytes.HasPrefix(data[i:], []byte(hereBrace)) {
				prefixLen = len(hereBrace)
			}
			if prefixLen > 0 {
				start := i + prefixLen
				end := start
				for end < len(data) && !isShellUnquotedPathEnd(data[end]) {
					end++
				}
				if end > start {
					refs = append(refs, string(data[start:end]))
				}
				i = end
				continue
			}
			i++
		case '"':
			if c == '\\' {
				if i+1 < len(data) {
					switch data[i+1] {
					case '$', '`', '"', '\\', '\n':
						i += 2
						continue
					}
				}
				i++
				continue
			}
			if c == '"' {
				state = 0
				i++
				continue
			}
			prefixLen := 0
			if bytes.HasPrefix(data[i:], []byte(here)) {
				prefixLen = len(here)
			} else if bytes.HasPrefix(data[i:], []byte(hereBrace)) {
				prefixLen = len(hereBrace)
			}
			if prefixLen > 0 {
				end, ref := scanShellDoubleQuotedPath(data, i+prefixLen)
				if ref != "" {
					refs = append(refs, ref)
				}
				i = end
				continue
			}
			i++
		case '\'':
			if c == '\'' {
				state = 0
			}
			i++
		}
	}
	return refs
}

func skipShellArithmetic(data []byte, i int, dollar bool) (int, bool) {
	var j int
	if dollar {
		if i+2 >= len(data) || data[i] != '$' || data[i+1] != '(' || data[i+2] != '(' {
			return i, false
		}
		j = i + 3
	} else {
		if i+1 >= len(data) || data[i] != '(' || data[i+1] != '(' {
			return i, false
		}
		j = i + 2
	}
	depth := 0
	state := byte(0)
	for j < len(data) {
		c := data[j]
		if state != 0 {
			if c == '\\' && j+1 < len(data) {
				j += 2
				continue
			}
			if c == state {
				state = 0
			}
			j++
			continue
		}
		switch c {
		case '\\':
			j += 2
			continue
		case '\'', '"':
			state = c
			j++
			continue
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
				j++
				continue
			}
			if j+1 < len(data) && data[j+1] == ')' {
				return j + 2, true
			}
		}
		j++
	}
	return i, false
}

func parseShellHereDoc(data []byte, i int) (shellHereDoc, int, bool) {
	j := i + 2
	doc := shellHereDoc{}
	if j < len(data) && data[j] == '-' {
		doc.stripTabs = true
		j++
	}
	for j < len(data) && (data[j] == ' ' || data[j] == '\t') {
		j++
	}
	var delim strings.Builder
	saw := false
parseWord:
	for j < len(data) {
		c := data[j]
		switch c {
		case ' ', '\t', '\r', '\n', ';', '&', '|', '<', '>', '(', ')', '`':
			break parseWord
		case '\'':
			saw = true
			doc.quoted = true
			j++
			for j < len(data) && data[j] != '\'' {
				delim.WriteByte(data[j])
				j++
			}
			if j < len(data) {
				j++
			}
		case '"':
			saw = true
			doc.quoted = true
			j++
			for j < len(data) && data[j] != '"' {
				if data[j] == '\\' && j+1 < len(data) {
					switch data[j+1] {
					case '"', '\\', '$', '`':
						delim.WriteByte(data[j+1])
						j += 2
						continue
					case '\n':
						j += 2
						continue
					}
				}
				delim.WriteByte(data[j])
				j++
			}
			if j < len(data) {
				j++
			}
		case '\\':
			saw = true
			if j+1 < len(data) {
				if data[j+1] == '\n' {
					j += 2
					continue
				}
				doc.quoted = true
				delim.WriteByte(data[j+1])
				j += 2
			} else {
				j++
			}
		default:
			saw = true
			delim.WriteByte(c)
			j++
		}
	}
	if !saw || delim.Len() == 0 {
		return shellHereDoc{}, i, false
	}
	doc.delim = delim.String()
	return doc, j, true
}

func skipShellHereDocs(data []byte, i int, docs []shellHereDoc, refs *[]string) int {
	for _, doc := range docs {
		bodyStart := i
		bodyEnd := len(data)
		for {
			if i >= len(data) {
				bodyEnd = len(data)
				break
			}
			lineStart := i
			lineEnd := i
			for lineEnd < len(data) && data[lineEnd] != '\n' {
				lineEnd++
			}
			line := strings.TrimSuffix(string(data[lineStart:lineEnd]), "\r")
			if doc.stripTabs {
				line = strings.TrimLeft(line, "\t")
			}
			i = lineEnd
			if i < len(data) && data[i] == '\n' {
				i++
			}
			if line == doc.delim {
				bodyEnd = lineStart
				break
			}
			if lineEnd >= len(data) {
				bodyEnd = len(data)
				break
			}
		}
		if !doc.quoted && bodyEnd > bodyStart {
			*refs = append(*refs, heredocSubstitutionRefs(data[bodyStart:bodyEnd])...)
		}
	}
	return i
}

func heredocSubstitutionRefs(data []byte) []string {
	var refs []string
	for i := 0; i < len(data); {
		c := data[i]
		if c == '\\' && i+1 < len(data) {
			i += 2
			continue
		}
		if c == '`' {
			start := i + 1
			j := start
			for j < len(data) {
				if data[j] == '\\' && j+1 < len(data) {
					j += 2
					continue
				}
				if data[j] == '`' {
					refs = append(refs, shellHereRefs(data[start:j])...)
					j++
					break
				}
				j++
			}
			i = j
			continue
		}
		if c == '$' && i+1 < len(data) && data[i+1] == '(' {
			if i+2 < len(data) && data[i+2] == '(' {
				if next, ok := skipShellArithmetic(data, i, true); ok {
					i = next
					continue
				}
			}
			if content, next, ok := parseShellCommandSubstitution(data, i); ok {
				refs = append(refs, shellHereRefs(content)...)
				i = next
				continue
			}
		}
		i++
	}
	return refs
}

func parseShellCommandSubstitution(data []byte, i int) ([]byte, int, bool) {
	if i+1 >= len(data) || data[i] != '$' || data[i+1] != '(' {
		return nil, i, false
	}
	start := i + 2
	j := start
	depth := 1
	state := byte(0)
	for j < len(data) {
		c := data[j]
		if state != 0 {
			if c == '\\' && j+1 < len(data) {
				j += 2
				continue
			}
			if c == state {
				state = 0
			}
			j++
			continue
		}
		switch c {
		case '\\':
			j += 2
			continue
		case '\'', '"':
			state = c
			j++
			continue
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return data[start:j], j + 1, true
			}
		}
		j++
	}
	return nil, i, false
}

func isShellCommentStart(data []byte, i int) bool {
	if i == 0 {
		return true
	}
	switch data[i-1] {
	case ' ', '\t', '\r', '\n', ';', '|', '&', '(', ')', '<', '>':
		return true
	default:
		return false
	}
}

func isShellUnquotedPathEnd(c byte) bool {
	switch c {
	case ' ', '\t', '\r', '\n', ';', '|', '&', '<', '>', '(', ')', '`', '\'', '"', '}':
		return true
	default:
		return false
	}
}

func scanShellDoubleQuotedPath(data []byte, start int) (int, string) {
	var b strings.Builder
	i := start
	for i < len(data) {
		c := data[i]
		if c == '"' {
			return i, b.String()
		}
		if c == '\n' || c == '\r' {
			return i, b.String()
		}
		if c == '\\' && i+1 < len(data) {
			switch data[i+1] {
			case '$', '`', '"', '\\':
				b.WriteByte(data[i+1])
				i += 2
				continue
			case '\n':
				i += 2
				continue
			default:
				b.WriteByte(c)
				i++
				continue
			}
		}
		b.WriteByte(c)
		i++
	}
	return i, b.String()
}

func containedLibFile(libDir, libRoot, ref string) (string, error) {
	full := filepath.Join(libDir, filepath.FromSlash(ref))
	real, err := filepath.EvalSymlinks(full)
	if err != nil {
		return "", fmt.Errorf("resolving referenced lib file %s: %w", ref, err)
	}
	rel, err := filepath.Rel(libRoot, real)
	if err != nil {
		return "", fmt.Errorf("checking referenced lib file %s: %w", ref, err)
	}
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("referenced lib file %s escapes the lib directory", ref)
	}
	info, err := os.Stat(real)
	if err != nil {
		return "", fmt.Errorf("stat referenced lib file %s: %w", ref, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("referenced lib file %s is not a regular file", ref)
	}
	return real, nil
}

func readContainedRegularFile(root, full, what string) ([]byte, error) {
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, fmt.Errorf("resolving source directory: %w", err)
	}
	real, err := filepath.EvalSymlinks(full)
	if err != nil {
		return nil, fmt.Errorf("resolving %s: %w", what, err)
	}
	rel, err := filepath.Rel(realRoot, real)
	if err != nil {
		return nil, fmt.Errorf("checking %s: %w", what, err)
	}
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return nil, fmt.Errorf("%s escapes its source directory", what)
	}
	info, err := os.Stat(real)
	if err != nil {
		return nil, fmt.Errorf("stat %s: %w", what, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", what)
	}
	return os.ReadFile(real)
}

func generateWorkflow(exportDir, wf string, t Table) (map[string][]byte, error) {
	wfDir := filepath.Join(exportDir, wf)
	raw, err := readContainedRegularFile(wfDir, filepath.Join(wfDir, "workflow.json"), wf+"/workflow.json")
	if err != nil {
		return nil, fmt.Errorf("reading export %s/workflow.json: %w", wf, err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var rootAny any
	if err := dec.Decode(&rootAny); err != nil {
		return nil, fmt.Errorf("parsing export %s/workflow.json: %w", wf, err)
	}
	root, ok := rootAny.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("export %s/workflow.json is not an JSON object", wf)
	}
	nodes, err := workflowNodes(root, wf)
	if err != nil {
		return nil, err
	}
	nodeByID := map[string]map[string]any{}
	for _, n := range nodes {
		id, _ := n["id"].(string)
		if id != "" {
			if _, dup := nodeByID[id]; dup {
				return nil, fmt.Errorf("%s: duplicate node id %q", wf, id)
			}
			nodeByID[id] = n
		}
	}

	descEntry, ok := t.Descriptions[wf]
	if !ok {
		return nil, fmt.Errorf("%s: no descriptions entry in table", wf)
	}
	liveDesc, _ := root["description"].(string)
	if liveDesc != descEntry.Live {
		return nil, fmt.Errorf("%s: live description does not match table", wf)
	}

	literalEntries := t.Literals[wf]
	literalKeys := map[string]bool{}
	for _, entry := range literalEntries {
		key := entry.Node + "\x00" + entry.Pointer
		if literalKeys[key] {
			return nil, fmt.Errorf("%s: duplicate literal entry %s %s", wf, entry.Node, entry.Pointer)
		}
		literalKeys[key] = true
		if !isFamilyToken(entry.Live) {
			return nil, fmt.Errorf("%s: literal entry %s %s live %q is not a family token", wf, entry.Node, entry.Pointer, entry.Live)
		}
		node, ok := nodeByID[entry.Node]
		if !ok {
			return nil, fmt.Errorf("%s: literal entry names unknown node %q", wf, entry.Node)
		}
		val, ok := getPointer(node, entry.Pointer)
		if !ok {
			return nil, fmt.Errorf("%s: literal entry %s %s pointer does not exist", wf, entry.Node, entry.Pointer)
		}
		s, ok := val.(string)
		if !ok || s != entry.Live {
			return nil, fmt.Errorf("%s: literal entry %s %s holds %v, want %q", wf, entry.Node, entry.Pointer, val, entry.Live)
		}
		switch entry.Action {
		case "map":
			rf, ok := t.RoleFamilies[entry.Role]
			if !ok || rf.Family == "" {
				return nil, fmt.Errorf("%s: literal entry %s %s maps to unknown role %q", wf, entry.Node, entry.Pointer, entry.Role)
			}
		case "keep":
			if strings.TrimSpace(entry.Reason) == "" {
				return nil, fmt.Errorf("%s: kept literal %s %s has no reason", wf, entry.Node, entry.Pointer)
			}
		default:
			return nil, fmt.Errorf("%s: literal entry %s %s has unknown action %q", wf, entry.Node, entry.Pointer, entry.Action)
		}
	}
	for id, node := range nodeByID {
		var pointers []string
		collectTokenPointers(node, "", &pointers)
		for _, ptr := range pointers {
			if !literalKeys[id+"\x00"+ptr] {
				val, _ := getPointer(node, ptr)
				return nil, fmt.Errorf("%s: node %s pointer %s holds unlisted family literal %q", wf, id, ptr, val)
			}
		}
	}
	rootKeys := make([]string, 0, len(root))
	for k := range root {
		rootKeys = append(rootKeys, k)
	}
	sort.Strings(rootKeys)
	for _, k := range rootKeys {
		if k == "nodes" {
			continue
		}
		var pointers []string
		collectTokenPointers(root[k], "/"+escapePointerToken(k), &pointers)
		for _, ptr := range pointers {
			val, _ := getPointer(root, ptr)
			return nil, fmt.Errorf("%s: pointer %s holds unlisted family literal %q", wf, ptr, val)
		}
	}

	for _, entry := range t.Routes[wf] {
		node, ok := nodeByID[entry.Node]
		if !ok {
			return nil, fmt.Errorf("%s: route names unknown node %q", wf, entry.Node)
		}
		parent, key, err := routeTarget(node, entry)
		if err != nil {
			return nil, fmt.Errorf("%s: route %s: %w", wf, entry.Node, err)
		}
		cur, _ := parent[key].(string)
		if cur != entry.Live {
			return nil, fmt.Errorf("%s: route %s %s live value %q, table expects %q", wf, entry.Node, entry.Field, cur, entry.Live)
		}
	}

	for _, entry := range t.Labels[wf] {
		node, ok := nodeByID[entry.Node]
		if !ok {
			return nil, fmt.Errorf("%s: label entry names unknown node %q", wf, entry.Node)
		}
		if entry.Field != "label" && entry.Field != "description" {
			return nil, fmt.Errorf("%s: label entry %s has unknown field %q", wf, entry.Node, entry.Field)
		}
		cur, _ := node[entry.Field].(string)
		if cur != entry.Live {
			return nil, fmt.Errorf("%s: label %s %s live value %q, table expects %q", wf, entry.Node, entry.Field, cur, entry.Live)
		}
	}

	if err := applyModelProfiles(root, t.Roles); err != nil {
		return nil, fmt.Errorf("%s: %w", wf, err)
	}
	root["description"] = descEntry.Bundled
	for _, entry := range literalEntries {
		if entry.Action != "map" {
			continue
		}
		node := nodeByID[entry.Node]
		if !setPointer(node, entry.Pointer, t.RoleFamilies[entry.Role].Family) {
			return nil, fmt.Errorf("%s: could not rewrite literal %s %s", wf, entry.Node, entry.Pointer)
		}
	}
	for _, entry := range t.Routes[wf] {
		node := nodeByID[entry.Node]
		parent, key, err := routeTarget(node, entry)
		if err != nil {
			return nil, fmt.Errorf("%s: route %s: %w", wf, entry.Node, err)
		}
		parent[key] = entry.Bundled
	}
	for _, entry := range t.Labels[wf] {
		nodeByID[entry.Node][entry.Field] = entry.Bundled
	}

	manifest, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshalling %s/workflow.json: %w", wf, err)
	}
	manifest = append(manifest, '\n')
	out := map[string][]byte{"workflow.json": manifest}

	profiles, err := renderProfiles(wf, root, t)
	if err != nil {
		return nil, err
	}
	out["PROFILES.md"] = profiles

	err = filepath.WalkDir(wfDir, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(wfDir, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel == "workflow.json" {
			return nil
		}
		data, err := readContainedRegularFile(wfDir, path, wf+"/"+rel)
		if err != nil {
			return err
		}
		out[rel] = data
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("reading supporting files for %s: %w", wf, err)
	}
	return out, nil
}

func workflowNodes(root map[string]any, wf string) ([]map[string]any, error) {
	rawNodes, ok := root["nodes"].([]any)
	if !ok {
		return nil, fmt.Errorf("%s: workflow has no nodes array", wf)
	}
	nodes := make([]map[string]any, 0, len(rawNodes))
	for _, raw := range rawNodes {
		n, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%s: workflow node is not an object", wf)
		}
		nodes = append(nodes, n)
	}
	return nodes, nil
}

func routeTarget(node map[string]any, entry RouteEntry) (map[string]any, string, error) {
	cfg, ok := node["config"].(map[string]any)
	if !ok {
		return nil, "", fmt.Errorf("node %s has no config object", entry.Node)
	}
	switch entry.Field {
	case "defaultOutput":
		return cfg, "defaultOutput", nil
	case "output":
		idx := 0
		if entry.Condition != nil {
			idx = *entry.Condition
		}
		conditions, ok := cfg["conditions"].([]any)
		if !ok || idx < 0 || idx >= len(conditions) {
			return nil, "", fmt.Errorf("condition index %d out of range", idx)
		}
		cond, ok := conditions[idx].(map[string]any)
		if !ok {
			return nil, "", fmt.Errorf("condition %d is not an object", idx)
		}
		return cond, "output", nil
	default:
		return nil, "", fmt.Errorf("unknown route field %q", entry.Field)
	}
}

func isFamilyToken(s string) bool {
	switch s {
	case "gpt", "claude", "deepseek", "glm":
		return true
	default:
		return false
	}
}

func escapePointerToken(k string) string {
	return strings.ReplaceAll(strings.ReplaceAll(k, "~", "~0"), "/", "~1")
}

func collectTokenPointers(v any, base string, out *[]string) {
	switch x := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			collectTokenPointers(x[k], base+"/"+escapePointerToken(k), out)
		}
	case []any:
		for i, item := range x {
			collectTokenPointers(item, base+"/"+strconv.Itoa(i), out)
		}
	case string:
		if isFamilyToken(x) {
			*out = append(*out, base)
		}
	}
}

func getPointer(node any, pointer string) (any, bool) {
	if pointer == "" {
		return node, true
	}
	if !strings.HasPrefix(pointer, "/") {
		return nil, false
	}
	cur := node
	for _, rawToken := range strings.Split(pointer[1:], "/") {
		token := strings.ReplaceAll(strings.ReplaceAll(rawToken, "~1", "/"), "~0", "~")
		switch v := cur.(type) {
		case map[string]any:
			next, ok := v[token]
			if !ok {
				return nil, false
			}
			cur = next
		case []any:
			idx, err := strconv.Atoi(token)
			if err != nil || idx < 0 || idx >= len(v) {
				return nil, false
			}
			cur = v[idx]
		default:
			return nil, false
		}
	}
	return cur, true
}

func setPointer(node any, pointer string, value any) bool {
	if pointer == "" || !strings.HasPrefix(pointer, "/") {
		return false
	}
	tokens := strings.Split(pointer[1:], "/")
	cur := node
	for i, rawToken := range tokens {
		token := strings.ReplaceAll(strings.ReplaceAll(rawToken, "~1", "/"), "~0", "~")
		last := i == len(tokens)-1
		switch v := cur.(type) {
		case map[string]any:
			if last {
				if _, ok := v[token]; !ok {
					return false
				}
				v[token] = value
				return true
			}
			next, ok := v[token]
			if !ok {
				return false
			}
			cur = next
		case []any:
			idx, err := strconv.Atoi(token)
			if err != nil || idx < 0 || idx >= len(v) {
				return false
			}
			if last {
				v[idx] = value
				return true
			}
			cur = v[idx]
		default:
			return false
		}
	}
	return false
}

func applyModelProfiles(v any, roles map[string]string) error {
	switch x := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if k == "model_profile" {
				alias, ok := x[k].(string)
				if !ok {
					return fmt.Errorf("model_profile is not a string")
				}
				role, ok := roles[alias]
				if !ok {
					return fmt.Errorf("model_profile %q has no role in table", alias)
				}
				x[k] = role
				continue
			}
			if err := applyModelProfiles(x[k], roles); err != nil {
				return err
			}
		}
	case []any:
		for _, item := range x {
			if err := applyModelProfiles(item, roles); err != nil {
				return err
			}
		}
	}
	return nil
}

func renderProfiles(wf string, root map[string]any, t Table) ([]byte, error) {
	used := map[string][]string{}
	unreachable := map[string]bool{}
	for _, id := range t.UnreachableNodes[wf] {
		unreachable[id] = true
	}
	nodes, err := workflowNodes(root, wf)
	if err != nil {
		return nil, err
	}
	for _, n := range nodes {
		id, _ := n["id"].(string)
		cfg, _ := n["config"].(map[string]any)
		if cfg == nil {
			continue
		}
		role, _ := cfg["model_profile"].(string)
		if role == "" {
			continue
		}
		if _, ok := t.RoleFamilies[role]; !ok {
			return nil, fmt.Errorf("%s: node %s profile role %q is not in role_families", wf, id, role)
		}
		if unreachable[id] {
			continue
		}
		used[role] = append(used[role], id)
	}
	roles := make([]string, 0, len(used))
	for role := range used {
		roles = append(roles, role)
	}
	sort.Strings(roles)
	var b strings.Builder
	fmt.Fprintf(&b, "# %s model roles\n\n", wf)
	b.WriteString("Generated by `make arb-samples` from the live export; must not be edited by hand.\n\n")
	if len(roles) == 0 {
		b.WriteString("This workflow uses no model profiles.\n")
	} else {
		b.WriteString("| alias | kind | backend | model | used by |\n")
		b.WriteString("|-------|------|---------|-------|---------|\n")
		for _, role := range roles {
			rf := t.RoleFamilies[role]
			kind := rf.Kind
			if kind == "" {
				kind = "agent"
			}
			backend := rf.Backend
			if backend == "" {
				switch rf.Family {
				case "gpt":
					backend = "codex"
				default:
					backend = "claude-code"
				}
			}
			nodeIDs := append([]string(nil), used[role]...)
			sort.Strings(nodeIDs)
			fmt.Fprintf(&b, "| %s | %s | %s | %s | %s |\n", role, kind, backend, rf.Model, strings.Join(nodeIDs, ", "))
		}
	}
	if note := strings.TrimSpace(t.ProfileNotes[wf]); note != "" {
		b.WriteString("\n")
		b.WriteString(note)
		b.WriteString("\n")
	}
	return []byte(b.String()), nil
}
