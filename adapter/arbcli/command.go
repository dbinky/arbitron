package arbcli

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"github.com/arbitron/arbitron/adapter/apiparity"
)

// Marker classifies a command entry.
type Marker string

const (
	// MarkerNone: a generic command run from its parity row's binding.
	MarkerNone Marker = ""
	// MarkerComposite: hand-written Run, still tied to a parity row (Tool).
	MarkerComposite Marker = "composite"
	// MarkerCLIOnly: hand-written Run with no parity row (Tool is "").
	MarkerCLIOnly Marker = "cli-only"
)

// Source is where an argument's value comes from on the command line.
type Source string

const (
	SourcePositional Source = "positional" // identifier, in Args order
	SourceFlag       Source = "flag"       // named value flag
	SourceDocument   Source = "document"   // --file <path>|- JSON document
	SourceContent    Source = "content"    // --file <path>|- or stdin, raw bytes
	SourceSecret     Source = "secret"     // --<name>-file <path>|- or EnvVar
	SourceURL        Source = "url"        // credential-free --base-url or --base-url-file <path>|-
	SourceInputs     Source = "inputs"     // --input k=v and --inputs-json
	SourceWindow     Source = "window"     // --limit / --offset
)

// Dest is where an argument's value goes in the REST request.
type Dest string

const (
	DestPath  Dest = "path"  // {DestName} (or "*") in the binding path, escaped
	DestQuery Dest = "query" // query parameter DestName
	DestBody  Dest = "body"  // JSON body field DestName, or the whole body for BodyRoot
	DestNone  Dest = "none"  // not sent; read by a composite through FlagValue
)

// Conversion records how the CLI/REST encoding of an argument differs from
// its MCP schema type (Arg.Type). The runner always sends the REST encoding.
type Conversion string

const (
	// ConvNone: the value is sent as Arg.Type says.
	ConvNone Conversion = ""
	// ConvJSONString: MCP takes JSON (usually a JSON-encoded string); the
	// CLI text must be valid JSON (of Arg.Type's kind for object/array) and
	// REST receives that JSON value verbatim.
	ConvJSONString Conversion = "json-string"
	// ConvNumberString: MCP takes a string holding a number; the CLI text
	// must be a JSON number and REST receives it as a JSON number.
	ConvNumberString Conversion = "number-string"
)

// MCP schema types (Arg.Type).
const (
	TypeString  = "string"
	TypeInteger = "integer"
	TypeNumber  = "number"
	TypeBoolean = "boolean"
	TypeObject  = "object"
	TypeArray   = "array"
)

// BodyRoot as Arg.DestName with DestBody makes the value the whole request
// body. For DestPath and DestQuery an empty DestName means Name.
const BodyRoot = ""

// Arg is one logical argument of a command.
type Arg struct {
	Name        string     // logical (MCP) argument name
	Type        string     // MCP schema type: Type* constant
	Required    bool       //
	Description string     // help and discovery text
	Source      Source     // CLI input source
	Flag        string     // flag name override; "" derives it (DerivedFlags)
	Dest        Dest       // REST destination
	DestName    string     // REST name; "" = Name (path/query) or whole body (body)
	Conversion  Conversion // MCP↔REST transport conversion
	EnvVar      string     // SourceSecret only: environment fallback
}

// Command is one arb command entry.
type Command struct {
	Path                 []string      // noun path and verb, kebab-case
	Tool                 string        // parity row (MCP tool name); "" for cli-only
	Marker               Marker        //
	Short                string        // one-line help
	Args                 []Arg         //
	QuietField           string        // response field --quiet prints; "" = no --quiet
	QuietAbsentWhenFalse string        // only schedule_run_now: "fired" permits no id when false
	Run                  CompositeFunc // composite and cli-only commands only
}

// CompositeFunc runs a hand-written command. args are the positional
// arguments; flags are read through rc.FlagValue and rc.BuildRequest.
type CompositeFunc func(ctx context.Context, rc *RunContext, args []string) error

// commandSources lists the per-noun registration functions in table order.
// Initialize after variable declarations: the inventory command reads this
// same table, so a variable initializer would create an initialization cycle.
var commandSources []func() []Command

func init() {
	commandSources = []func() []Command{workflowCommands, instanceCommands, adminCommands, cliOnlyCommands}
}

// CommandTable returns every arb command: workflowCommands(),
// instanceCommands(), adminCommands() and cliOnlyCommands(), concatenated.
func CommandTable() []Command {
	var out []Command
	for _, src := range commandSources {
		out = append(out, src()...)
	}
	return out
}

// FlagSpec describes one CLI flag derived from an Arg (or a global flag).
type FlagSpec struct {
	Name        string
	Type        string
	Required    bool
	Repeatable  bool
	Description string
}

// GlobalFlags are registered on the root command and inherited everywhere.
// --quiet is registered per command, only when Command.QuietField is set.
func GlobalFlags() []FlagSpec {
	return []FlagSpec{
		{Name: "server", Type: TypeString, Description: "Server URL (overrides ARB_SERVER and the config file; default " + DefaultServerURL + ")"},
		{Name: "ca-cert", Type: "path", Description: "Extra CA certificate (PEM) to trust (overrides ARB_CA_CERT and the config file)"},
		{Name: "table", Type: TypeBoolean, Description: "Render the result as a plain table (columns are not a stable contract)"},
	}
}

// FlagName derives a kebab-case flag name: newName → new-name,
// base_url → base-url, instanceID → instance-id, URLPath → url-path.
func FlagName(name string) string {
	var b strings.Builder
	rs := []rune(name)
	for i, r := range rs {
		switch {
		case r == '_' || r == ' ' || r == '-':
			b.WriteByte('-')
		case unicode.IsUpper(r):
			if i > 0 && rs[i-1] != '_' && rs[i-1] != '-' &&
				(unicode.IsLower(rs[i-1]) || unicode.IsDigit(rs[i-1]) ||
					(unicode.IsUpper(rs[i-1]) && i+1 < len(rs) && unicode.IsLower(rs[i+1]))) {
				b.WriteByte('-')
			}
			b.WriteRune(unicode.ToLower(r))
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func (a Arg) destName() string {
	if a.DestName != "" || a.Dest == DestBody {
		return a.DestName
	}
	return a.Name
}

var (
	segmentPattern   = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)
	pathParamPattern = regexp.MustCompile(`\{([^}]+)\}`)
)

// paramName strips braces and any chi regexp suffix: {id:[0-9]+} → id.
func paramName(placeholder string) string {
	inner := strings.TrimSuffix(strings.TrimPrefix(placeholder, "{"), "}")
	return strings.SplitN(inner, ":", 2)[0]
}

// pathParamNames lists the parameters of a binding path, "*" included.
func pathParamNames(path string) []string {
	var names []string
	for _, m := range pathParamPattern.FindAllString(path, -1) {
		names = append(names, paramName(m))
	}
	if strings.HasSuffix(path, "/*") {
		names = append(names, "*")
	}
	return names
}

// genericBindings lists, in row order, the bindings a generic command may
// call: Role "" and a JSON or accepted result. Legacy raw/no-content
// bindings are never command targets.
func genericBindings(row apiparity.Row) ([]apiparity.Binding, error) {
	var found []apiparity.Binding
	for _, b := range row.REST {
		if b.Role == "" && (b.Result == apiparity.ResultJSON || b.Result == apiparity.ResultAccepted) {
			found = append(found, b)
		}
	}
	if len(found) == 0 {
		return nil, fmt.Errorf("tool %s has no JSON binding without a role", row.Tool)
	}
	return found, nil
}

// selectBinding picks the first candidate whose path parameters are exactly
// the supplied ones (an optional identifier selects the more specific route).
func selectBinding(candidates []apiparity.Binding, pathParams map[string]string) (apiparity.Binding, error) {
	for _, b := range candidates {
		names := pathParamNames(b.Path)
		if len(names) != len(pathParams) {
			continue
		}
		match := true
		for _, n := range names {
			if _, ok := pathParams[n]; !ok {
				match = false
				break
			}
		}
		if match {
			return b, nil
		}
	}
	supplied := make([]string, 0, len(pathParams))
	for k := range pathParams {
		supplied = append(supplied, k)
	}
	sort.Strings(supplied)
	return apiparity.Binding{}, NewInternalError("no binding takes exactly the path parameters %v", supplied)
}

// validateTable checks every structural rule of the command table. Run
// refuses to start (exit 1) when it fails, so a bad entry cannot ship.
func validateTable(table []Command, lookup func(string) (apiparity.Row, bool)) error {
	seen := map[string]bool{}
	for _, c := range table {
		if len(c.Path) == 0 {
			return errors.New("command with an empty path")
		}
		key := strings.Join(c.Path, " ")
		if seen[key] {
			return fmt.Errorf("duplicate command %q", key)
		}
		seen[key] = true
		for _, seg := range c.Path {
			if !segmentPattern.MatchString(seg) {
				return fmt.Errorf("command %q: segment %q is not kebab-case", key, seg)
			}
		}
	}
	for _, c := range table {
		for _, d := range table {
			if len(d.Path) > len(c.Path) && strings.Join(d.Path[:len(c.Path)], " ") == strings.Join(c.Path, " ") {
				return fmt.Errorf("command %q is also a group of %q", strings.Join(c.Path, " "), strings.Join(d.Path, " "))
			}
		}
		if err := validateCommand(c, lookup); err != nil {
			return fmt.Errorf("command %q: %w", strings.Join(c.Path, " "), err)
		}
	}
	return nil
}

func validateCommand(c Command, lookup func(string) (apiparity.Row, bool)) error {
	if c.QuietAbsentWhenFalse != "" && (c.Tool != "schedule_run_now" || c.QuietField != "instanceId" || c.QuietAbsentWhenFalse != "fired") {
		return errors.New("QuietAbsentWhenFalse is reserved for schedule_run_now fired=false")
	}
	if strings.TrimSpace(c.Short) == "" {
		return errors.New("missing Short help")
	}
	var bindings []apiparity.Binding
	switch c.Marker {
	case MarkerNone:
		if c.Tool == "" || c.Run != nil {
			return errors.New("a generic command needs Tool and no Run")
		}
		row, ok := lookup(c.Tool)
		if !ok {
			return fmt.Errorf("unknown tool %q", c.Tool)
		}
		bs, err := genericBindings(row)
		if err != nil {
			return err
		}
		bindings = bs
	case MarkerComposite:
		if c.Tool == "" || c.Run == nil {
			return errors.New("a composite command needs Tool and Run")
		}
		if _, ok := lookup(c.Tool); !ok {
			return fmt.Errorf("unknown tool %q", c.Tool)
		}
	case MarkerCLIOnly:
		if c.Tool != "" || c.Run == nil {
			return errors.New("a cli-only command needs Run and no Tool")
		}
	default:
		return fmt.Errorf("unknown marker %q", c.Marker)
	}
	reserved := map[string]bool{"help": true, "quiet": true}
	for _, g := range GlobalFlags() {
		reserved[g.Name] = true
	}
	flags := map[string]bool{}
	optionalPositional, bodyRoots, bodyFields, stdinReaders := false, 0, 0, 0
	for _, a := range c.Args {
		if err := validateArg(a); err != nil {
			return err
		}
		if a.Source == SourcePositional {
			if a.Required && optionalPositional {
				return fmt.Errorf("required positional %s follows an optional one", a.Name)
			}
			optionalPositional = optionalPositional || !a.Required
		}
		for _, f := range DerivedFlags(a) {
			if reserved[f.Name] || flags[f.Name] {
				return fmt.Errorf("flag --%s is declared twice or reserved", f.Name)
			}
			flags[f.Name] = true
		}
		if a.Source == SourceDocument || a.Source == SourceContent {
			stdinReaders++
		}
		if a.Dest == DestBody {
			if a.destName() == BodyRoot {
				bodyRoots++
			} else {
				bodyFields++
			}
		}
		if a.Dest == DestNone && c.Marker == MarkerNone {
			return fmt.Errorf("generic command argument %s has DestNone", a.Name)
		}
	}
	if stdinReaders > 1 {
		return errors.New("at most one document or content argument (both use --file)")
	}
	if bodyRoots > 1 {
		return errors.New("at most one argument may be the whole body")
	}
	for _, a := range c.Args {
		if a.Source == SourceContent && a.Dest == DestBody && a.destName() == BodyRoot && bodyFields > 0 {
			return errors.New("raw content as the whole body cannot be combined with body fields")
		}
	}
	if c.QuietField != "" && c.Marker == MarkerCLIOnly {
		return errors.New("cli-only commands cannot declare QuietField")
	}
	if bindings != nil {
		return validatePathArgs(c, bindings)
	}
	return nil
}

// validatePathArgs: every parameter of every candidate binding has a
// DestPath argument, every DestPath argument names a parameter of some
// binding, and an optional one is absent from at least one binding.
func validatePathArgs(c Command, bindings []apiparity.Binding) error {
	pathArgs := map[string]Arg{}
	for _, a := range c.Args {
		if a.Dest == DestPath {
			pathArgs[a.destName()] = a
		}
	}
	uses := map[string]int{}
	for _, b := range bindings {
		for _, p := range pathParamNames(b.Path) {
			if _, ok := pathArgs[p]; !ok {
				return fmt.Errorf("binding %s %s needs a path argument for %s", b.Method, b.Path, p)
			}
			uses[p]++
		}
	}
	for p, a := range pathArgs {
		if uses[p] == 0 {
			return fmt.Errorf("path argument %s has no {%s} in any binding", a.Name, p)
		}
		if !a.Required && uses[p] == len(bindings) {
			return fmt.Errorf("optional path argument %s is needed by every binding", a.Name)
		}
	}
	return nil
}
