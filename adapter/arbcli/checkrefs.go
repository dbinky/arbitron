package arbcli

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/adapter/apiparity"
)

// checkRefsPageSize is the workflow-list window; a var so tests can force
// several pages.
var checkRefsPageSize = 100

const (
	findingRemovedTool     = "removed_tool"
	findingObsoleteField   = "obsolete_field"
	findingChangedResponse = "changed_response"
	confidenceConfirmed    = "confirmed"
	confidenceCandidate    = "candidate"
	libraryWorkflow        = "@lib"
	manifestFileName       = "workflow.json"
	scopePrivate           = "private"
	scopeShared            = "shared"
)

// checkRefsCoverage is the coverage boundary printed on stderr. GET /workflows
// skips a folder whose manifest cannot be loaded (G-43), so arb cannot name
// such a folder; the statement names the exclusion instead.
const checkRefsCoverage = "caller-visible scope only: the caller's private workflows and @lib files plus the shared workflows and @lib files visible to the caller. " +
	"Other users' private workflows and libraries are not listed by the server and were not scanned; the scan is limited to the caller-visible scope (DEP-SCAN-SCOPE). " +
	"Workflow folders whose manifest the server cannot load (malformed JSON, or an I/O error while reading it) are skipped by GET /workflows, so they were neither listed nor scanned and complete:true does not cover them. " +
	"In local mode this is otherwise complete coverage."

// refFinding is one NDJSON finding. Field names and order are a published
// contract (golden test).
type refFinding struct {
	Kind       string `json:"kind"`
	Workflow   string `json:"workflow"`
	Scope      string `json:"scope"`
	File       string `json:"file"`
	Line       int    `json:"line"`
	Tool       string `json:"tool"`
	Token      string `json:"token"`
	Confidence string `json:"confidence"`
}

type scanSource struct{ Workflow, Scope, File string }

// fieldRule is one scannable key. newKey is set for an args.* rule: the
// compatibility rules record every MCP argument whose REST body name differs,
// and only those whose new name is now the MCP argument were renamed in MCP.
type fieldRule struct {
	tool, key string
	newKey    string
}

type unscannedRule struct {
	Tool string `json:"tool"`
	Kind string `json:"kind"`
	Path string `json:"path"`
}

type checkRules struct {
	removedTools   map[string]bool
	fieldRules     []fieldRule
	changedTools   map[string]bool
	unscannedRules []unscannedRule
	removedCount   int
	compatCount    int
	// currentArgs maps a tool to its current MCP argument names. A key that
	// is one of them is never confirmed obsolete for that tool.
	currentArgs map[string]map[string]bool
}

// withCurrentArgs records each command's MCP argument names under its tool.
func (r checkRules) withCurrentArgs(cmds []Command) checkRules {
	r.currentArgs = map[string]map[string]bool{}
	for _, c := range cmds {
		if c.Tool == "" {
			continue
		}
		if r.currentArgs[c.Tool] == nil {
			r.currentArgs[c.Tool] = map[string]bool{}
		}
		for _, a := range c.Args {
			r.currentArgs[c.Tool][a.Name] = true
		}
	}
	// A request rule whose new name is not the MCP argument shows MCP kept the
	// old name, including nested names (args.rules[].version_groups) that the
	// top-level command arguments do not list.
	for _, fr := range r.fieldRules {
		if fr.newKey != "" && !r.currentArgs[fr.tool][fr.newKey] {
			if r.currentArgs[fr.tool] == nil {
				r.currentArgs[fr.tool] = map[string]bool{}
			}
			r.currentArgs[fr.tool][fr.key] = true
		}
	}
	return r
}

var (
	identPattern = regexp.MustCompile(`[A-Za-z0-9_]+`)
	keyPattern   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// checkRefsRuleSource supplies the rules; tests inject fixed rule sets.
var checkRefsRuleSource = loadCheckRules

// loadCheckRules reads the persistent historical removed-tool list and the
// frozen compatibility rules embedded in apiparity — never the active rows.
func loadCheckRules() (checkRules, error) {
	r, err := buildCheckRules(apiparity.RemovedTools(), apiparity.CompatibilityRules())
	if err != nil {
		return checkRules{}, err
	}
	return r.withCurrentArgs(CommandTable()), nil
}

func buildCheckRules(removed []string, compat []apiparity.CompatRule) (checkRules, error) {
	r := checkRules{
		removedTools: map[string]bool{}, changedTools: map[string]bool{},
		unscannedRules: []unscannedRule{}, removedCount: len(removed), compatCount: len(compat),
	}
	for _, tool := range removed {
		if !keyPattern.MatchString(tool) {
			return checkRules{}, fmt.Errorf("removed tool %q is not an identifier", tool)
		}
		r.removedTools[tool] = true
	}
	for _, c := range compat {
		if c.Tool == "*" && (c.Kind == "changed_envelope" || c.Kind == "changed_value") {
			r.unscannedRules = append(r.unscannedRules, unscannedRule{Tool: c.Tool, Kind: c.Kind, Path: c.Path})
			continue
		}
		if !keyPattern.MatchString(c.Tool) {
			return checkRules{}, fmt.Errorf("compatibility rule tool %q is not an identifier", c.Tool)
		}
		switch c.Kind {
		case "removed_key", "renamed_key":
			key, err := ruleKey(c.Path)
			if err != nil {
				return checkRules{}, err
			}
			fr := fieldRule{tool: c.Tool, key: key}
			if strings.HasPrefix(c.Path, "args.") {
				if fr.newKey, err = ruleKey(c.Replacement); err != nil {
					return checkRules{}, fmt.Errorf("compatibility rule for %s: replacement: %w", c.Tool, err)
				}
			}
			r.fieldRules = append(r.fieldRules, fr)
		case "changed_value", "changed_envelope":
			r.changedTools[c.Tool] = true
		default:
			return checkRules{}, fmt.Errorf("compatibility rule for %s has unknown kind %q", c.Tool, c.Kind)
		}
	}
	return r, nil
}

// ruleKey is the scannable key of a compatibility path: its last "."/"/"
// segment with "$" and any "[...]" suffix stripped.
func ruleKey(path string) (string, error) {
	segs := strings.FieldsFunc(path, func(r rune) bool { return r == '.' || r == '/' })
	if len(segs) > 0 {
		k := strings.TrimPrefix(segs[len(segs)-1], "$")
		k, _, _ = strings.Cut(k, "[")
		if keyPattern.MatchString(k) {
			return k, nil
		}
	}
	return "", fmt.Errorf("compatibility rule path %q has no scannable key", path)
}

// bareToolName reduces a harness-prefixed tool identifier
// (mcp__<server>__<tool>) to <tool>.
func bareToolName(token string) string {
	if rest, ok := strings.CutPrefix(token, "mcp__"); ok {
		if i := strings.Index(rest, "__"); i > 0 && i+2 < len(rest) {
			return rest[i+2:]
		}
	}
	return token
}

type scanFile struct {
	source  scanSource
	content string
}

func namedIdentifiers(content string) map[string]bool {
	named := map[string]bool{}
	for _, tok := range identPattern.FindAllString(content, -1) {
		named[bareToolName(tok)] = true
	}
	return named
}

// scanUnit scans all files of one workflow/scope or one library scope.
// A key only applies when its tool is named somewhere within that unit.
func scanUnit(files []scanFile, rules checkRules) []refFinding {
	named := map[string]bool{}
	for _, file := range files {
		for tool := range namedIdentifiers(file.content) {
			named[tool] = true
		}
	}
	var out []refFinding
	for _, file := range files {
		out = append(out, scanContentInUnit(file.source, file.content, rules, named)...)
	}
	sortFindings(out)
	return out
}

// scanContent treats a single file as a complete scan unit.
func scanContent(src scanSource, content string, rules checkRules) []refFinding {
	return scanUnit([]scanFile{{source: src, content: content}}, rules)
}

// scanContentInUnit retains only matched identifiers, never source lines.
func scanContentInUnit(src scanSource, content string, rules checkRules, unitNamed map[string]bool) []refFinding {
	lines := strings.Split(content, "\n")
	named := namedIdentifiers(content)
	seen := map[refFinding]bool{}
	var out []refFinding
	add := func(f refFinding) {
		if !seen[f] {
			seen[f] = true
			out = append(out, f)
		}
	}
	for i, l := range lines {
		for _, tok := range identPattern.FindAllString(l, -1) {
			bare := bareToolName(tok)
			base := refFinding{Workflow: src.Workflow, Scope: src.Scope, File: src.File, Line: i + 1, Token: bare}
			if rules.removedTools[bare] {
				f := base
				f.Kind, f.Tool, f.Confidence = findingRemovedTool, bare, confidenceConfirmed
				add(f)
			}
			if rules.changedTools[bare] {
				f := base
				f.Kind, f.Tool, f.Confidence = findingChangedResponse, bare, confidenceCandidate
				add(f)
			}
			for _, fr := range rules.fieldRules {
				if fr.key != tok || !unitNamed[fr.tool] {
					continue
				}
				if fr.newKey != "" && !rules.currentArgs[fr.tool][fr.newKey] {
					// The MCP argument kept its old name; only REST spells it
					// differently, so passing it is correct.
					continue
				}
				current := rules.currentArgs[fr.tool][fr.key]
				f := base
				f.Kind, f.Tool, f.Confidence = findingObsoleteField, fr.tool, confidenceCandidate
				if named[fr.tool] && !current {
					f.Confidence = confidenceConfirmed
				}
				add(f)
			}
		}
	}
	sortFindings(out)
	return out
}

func sortFindings(fs []refFinding) {
	slices.SortFunc(fs, func(a, b refFinding) int {
		return cmp.Or(
			cmp.Compare(a.Workflow, b.Workflow),
			cmp.Compare(a.Scope, b.Scope),
			cmp.Compare(a.File, b.File),
			cmp.Compare(a.Line, b.Line),
			cmp.Compare(a.Kind, b.Kind),
			cmp.Compare(a.Tool, b.Tool),
			cmp.Compare(a.Token, b.Token),
		)
	})
}

// ---- command ---------------------------------------------------------------

func checkRefsCommand() Command {
	return Command{
		Path:   []string{"workflow", "check-refs"},
		Marker: MarkerCLIOnly,
		Short:  "Scan visible workflows and @lib files for removed MCP tools and changed response fields (NDJSON findings; exit 5 when any)",
		Args: []Arg{
			{Name: "dispositions", Type: "string", Description: "JSON file (or - for stdin) recording triaged candidate findings; confirmed findings are never retired", Source: SourceFlag, Flag: "dispositions", Dest: DestNone},
		},
		Run: runCheckRefs,
	}
}

type scannedWorkflow struct {
	Name  string `json:"name"`
	Scope string `json:"scope"`
	Files int    `json:"files"`
}

type libraryCoverage struct {
	Private int `json:"private"`
	Shared  int `json:"shared"`
}

type ruleCounts struct {
	RemovedTools int `json:"removedTools"`
	CompatRules  int `json:"compatRules"`
}

type checkRefsScope struct {
	Server         string            `json:"server"`
	Complete       bool              `json:"complete"`
	Workflows      []scannedWorkflow `json:"workflows"`
	Library        libraryCoverage   `json:"library"`
	FilesScanned   int               `json:"filesScanned"`
	Findings       int               `json:"findings"`
	Dispositioned  int               `json:"dispositioned"`
	Rules          ruleCounts        `json:"rules"`
	UnscannedRules []unscannedRule   `json:"unscanned_rules"`
	Coverage       string            `json:"coverage"`
}

type checkRefs struct {
	rc                     *RunContext
	rules                  checkRules
	list, def, files, read apiparity.Binding
	meta                   checkRefsScope
}

type workflowRef struct{ Name, Scope string }

func runCheckRefs(ctx context.Context, rc *RunContext, _ []string) error {
	a, err := parseCommandArgs(rc.Env.Args, []string{"workflow", "check-refs"}, flagSpec{Values: []string{"dispositions"}})
	if err != nil {
		return err
	}
	if len(a.Positionals) != 0 {
		return compositeUsage("usage: arb workflow check-refs [--dispositions <file|->] (choose the server with --server or ARB_SERVER)")
	}
	dispositions, err := loadDispositions(rc, a.Values["dispositions"])
	if err != nil {
		return err
	}
	rules, err := checkRefsRuleSource()
	if err != nil {
		return &CLIError{Code: "INTERNAL", Message: "compatibility rules: " + err.Error(), Exit: ExitError}
	}
	c := &checkRefs{rc: rc, rules: rules}
	for _, b := range []struct {
		tool string
		dst  *apiparity.Binding
	}{{"workflow_list", &c.list}, {"workflow_get", &c.def}, {"workflow_list_files", &c.files}, {"workflow_read_file", &c.read}} {
		bnd, err := readOnlyBinding(b.tool)
		if err != nil {
			return err
		}
		*b.dst = bnd
	}

	ctx, cancel := watchContext(ctx, rc.Env, 0)
	defer cancel()
	if err := compositeSession(ctx, rc, a); err != nil {
		return stopError(ctx, err, false)
	}
	findings, err := c.scan(ctx)
	if err != nil {
		return stopError(ctx, err, false)
	}
	findings, c.meta.Dispositioned = applyDispositions(findings, dispositions)

	for _, f := range findings {
		line, err := json.Marshal(f)
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintf(rc.jsonOut(), "%s\n", line); err != nil {
			return err
		}
	}
	c.meta.Server = rc.Server.URL
	c.meta.Complete = true
	c.meta.Findings = len(findings)
	c.meta.Rules = ruleCounts{RemovedTools: rules.removedCount, CompatRules: rules.compatCount}
	c.meta.UnscannedRules = rules.unscannedRules
	c.meta.Coverage = checkRefsCoverage
	meta, err := json.Marshal(map[string]checkRefsScope{"checkRefs": c.meta})
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(rc.jsonErr(), "%s\n", meta); err != nil {
		return err
	}
	if len(findings) > 0 {
		return &CLIError{Code: "FINDINGS", Message: fmt.Sprintf("%d reference(s) to removed tools or changed fields need review", len(findings)), Exit: ExitRejected}
	}
	return nil
}

// readOnlyBinding resolves a tool's JSON binding and refuses anything but GET,
// so check-refs can never issue a mutating request even if a parity row changes.
func readOnlyBinding(tool string) (apiparity.Binding, error) {
	b, err := compositeBinding(tool, "")
	if err != nil {
		return b, err
	}
	if b.Method != "GET" {
		return apiparity.Binding{}, &CLIError{Code: "INTERNAL", Message: fmt.Sprintf("check-refs is read-only: %s binds %s %s", tool, b.Method, b.Path), Exit: ExitError}
	}
	return b, nil
}

// scan walks the whole visible scope; any gap is an error.
func (c *checkRefs) scan(ctx context.Context) ([]refFinding, error) {
	refs, err := c.listWorkflows(ctx)
	if err != nil {
		return nil, err
	}
	c.meta.Workflows = []scannedWorkflow{}
	var all []refFinding
	for _, ref := range refs {
		fs, n, err := c.scanWorkflow(ctx, ref)
		if err != nil {
			return nil, err
		}
		all = append(all, fs...)
		c.meta.Workflows = append(c.meta.Workflows, scannedWorkflow{Name: ref.Name, Scope: ref.Scope, Files: n})
	}
	slices.SortFunc(c.meta.Workflows, func(a, b scannedWorkflow) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.Scope, b.Scope))
	})
	lib, err := c.scanLibrary(ctx)
	if err != nil {
		return nil, err
	}
	all = append(all, lib...)
	sortFindings(all)
	return all, nil
}

func incompleteScan(format string, args ...any) error {
	return &CLIError{Code: "INTERNAL", Message: "scan incomplete: " + fmt.Sprintf(format, args...), Exit: ExitError}
}

// get performs one read; a non-2xx answer becomes the phase-3 status error,
// prefixed with what could not be read.
func (c *checkRefs) get(ctx context.Context, b apiparity.Binding, params map[string]string, q url.Values, what string) ([]byte, error) {
	resp, err := c.rc.Call(ctx, b, params, q, nil)
	if err != nil {
		return nil, err
	}
	if resp.Status < 200 || resp.Status > 299 {
		err := c.rc.Emit(resp, "")
		var ce *CLIError
		if errors.As(err, &ce) {
			ce.Message = what + ": " + ce.Message
		}
		return nil, err
	}
	return resp.Body, nil
}

// listWorkflows pages GET /workflows with an explicit window. It refuses a
// page longer than the limit (ignored limit), a repeated first page or a
// duplicate entry (ignored offset), and any summary without an exact scope.
func (c *checkRefs) listWorkflows(ctx context.Context) ([]workflowRef, error) {
	seen := map[workflowRef]bool{}
	var out []workflowRef
	var first []byte
	for offset := 0; ; {
		q := url.Values{"limit": {strconv.Itoa(checkRefsPageSize)}, "offset": {strconv.Itoa(offset)}}
		body, err := c.get(ctx, c.list, nil, q, "list workflows")
		if err != nil {
			return nil, err
		}
		var page []struct {
			Name  string `json:"name"`
			Scope string `json:"scope"`
		}
		if err := json.Unmarshal(body, &page); err != nil || page == nil {
			return nil, incompleteScan("GET /workflows did not return a JSON array: %v", err)
		}
		if len(page) > checkRefsPageSize {
			return nil, incompleteScan("GET /workflows returned %d entries for limit=%d: the server ignores the pagination limit", len(page), checkRefsPageSize)
		}
		var compact bytes.Buffer
		_ = json.Compact(&compact, body)
		if offset == 0 {
			first = compact.Bytes()
		} else if len(page) > 0 && bytes.Equal(compact.Bytes(), first) {
			return nil, incompleteScan("GET /workflows returned the first page again for offset=%d: the server ignores the pagination offset", offset)
		}
		for _, w := range page {
			if w.Name == "" || (w.Scope != scopePrivate && w.Scope != scopeShared) {
				return nil, incompleteScan("workflow %q has ambiguous scope %q (want private or shared)", w.Name, w.Scope)
			}
			ref := workflowRef{Name: w.Name, Scope: w.Scope}
			if seen[ref] {
				return nil, incompleteScan("workflow %s (%s) was listed twice: the server ignores the pagination offset", w.Name, w.Scope)
			}
			seen[ref] = true
			out = append(out, ref)
		}
		if len(page) < checkRefsPageSize {
			return out, nil
		}
		offset += len(page)
	}
}

// scanWorkflow reads one workflow in its exact scope: definition, file list,
// the manifest (explicitly) and every listed file.
func (c *checkRefs) scanWorkflow(ctx context.Context, ref workflowRef) ([]refFinding, int, error) {
	label := fmt.Sprintf("%s (%s)", ref.Name, ref.Scope)
	q := url.Values{"workflowScope": {ref.Scope}}
	params := map[string]string{"name": ref.Name}
	def, err := c.get(ctx, c.def, params, q, "load "+label)
	if err != nil {
		return nil, 0, err
	}
	var definition struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(def, &definition); err != nil || definition.Name != ref.Name {
		return nil, 0, incompleteScan("definition of %s has no matching workflow name", label)
	}
	body, err := c.get(ctx, c.files, params, q, "list files of "+label)
	if err != nil {
		return nil, 0, err
	}
	var listed []string
	if err := json.Unmarshal(body, &listed); err != nil || listed == nil {
		return nil, 0, incompleteScan("file list of %s is not a JSON array of paths: %v", label, err)
	}
	paths := append([]string{manifestFileName}, listed...)
	slices.Sort(paths)
	paths = slices.Compact(paths)
	var unit []scanFile
	for _, p := range paths {
		content, err := c.readFile(ctx, ref.Name, p, url.Values{"workflowScope": {ref.Scope}}, ref.Scope, fmt.Sprintf("read %s %s", label, p))
		if err != nil {
			return nil, 0, err
		}
		unit = append(unit, scanFile{source: scanSource{Workflow: ref.Name, Scope: ref.Scope, File: p}, content: content})
	}
	return scanUnit(unit, c.rules), len(paths), nil
}

// scanLibrary lists @lib and reads every private and shared file in its
// exact scope.
func (c *checkRefs) scanLibrary(ctx context.Context) ([]refFinding, error) {
	body, err := c.get(ctx, c.files, map[string]string{"name": libraryWorkflow}, nil, "list @lib")
	if err != nil {
		return nil, err
	}
	var listing apidto.LibraryListing
	if err := json.Unmarshal(body, &listing); err != nil || listing.Private == nil || listing.Shared == nil {
		return nil, incompleteScan("@lib listing is not {private, shared}: %v", err)
	}
	var out []refFinding
	for _, part := range []struct {
		scope string
		files []string
		count *int
	}{{scopePrivate, listing.Private, &c.meta.Library.Private}, {scopeShared, listing.Shared, &c.meta.Library.Shared}} {
		var unit []scanFile
		for _, rel := range part.files {
			content, err := c.readFile(ctx, libraryWorkflow, rel, url.Values{"scope": {part.scope}}, part.scope, fmt.Sprintf("read @lib (%s) %s", part.scope, rel))
			if err != nil {
				return nil, err
			}
			unit = append(unit, scanFile{source: scanSource{Workflow: libraryWorkflow, Scope: part.scope, File: rel}, content: content})
			*part.count++
		}
		out = append(out, scanUnit(unit, c.rules)...)
	}
	return out, nil
}

// readFile reads one file through the canonical JSON read and checks the
// server answered for the requested scope.
func (c *checkRefs) readFile(ctx context.Context, name, rel string, q url.Values, scope, what string) (string, error) {
	body, err := c.get(ctx, c.read, map[string]string{"name": name, "*": rel}, q, what)
	if err != nil {
		return "", err
	}
	var fc apidto.FileContent
	if err := json.Unmarshal(body, &fc); err != nil {
		return "", incompleteScan("%s: not a JSON file result: %v", what, err)
	}
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(body, &fields)
	content, present := fields["content"]
	if fc.Workflow != name || fc.Path != rel || !present || bytes.Equal(bytes.TrimSpace(content), []byte("null")) {
		return "", incompleteScan("%s: file result is missing content or mismatches its requested identity", what)
	}
	if fc.Scope != scope {
		return "", incompleteScan("%s: asked for scope %s, the server answered %s", what, scope, fc.Scope)
	}
	c.meta.FilesScanned++
	return fc.Content, nil
}
