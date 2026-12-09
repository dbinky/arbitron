package arbcli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/spf13/cobra"
)

// ConvRFC3339 marks an MCP string that holds a time: the CLI text must parse
// with time.RFC3339 and is sent unchanged.
const ConvRFC3339 Conversion = "rfc3339"

// BuiltRequest is a command's arguments placed at their REST destinations.
type BuiltRequest struct {
	PathParams map[string]string
	Query      url.Values
	Body       []byte
}

// resolved is one argument's value. set is false when the user omitted an
// optional argument (omitted arguments are never sent).
type resolved struct {
	set  bool
	text string          // DestPath / DestQuery value
	json json.RawMessage // DestBody value
	raw  []byte          // SourceContent sent as the whole raw body
}

// DerivedFlags returns the flags an argument registers. Identifiers are
// positional (no flag); documents and content use --file; secrets use a
// --<name>-file path flag only; trigger inputs use --input and --inputs-json.
func DerivedFlags(a Arg) []FlagSpec {
	switch a.Source {
	case SourceURL:
		return []FlagSpec{
			{Name: argFlagName(a), Type: TypeString, Description: a.Description + " (credential-free URL only; use --" + argFlagName(a) + "-file for credentials/query/fragment)"},
			{Name: argFlagName(a) + "-file", Type: "path", Description: a.Description + " (URL file or - for stdin; mutually exclusive with --" + argFlagName(a) + ")"},
		}
	case SourceFlag:
		return []FlagSpec{{Name: argFlagName(a), Type: a.Type, Required: a.Required, Description: a.Description}}
	case SourceWindow:
		return []FlagSpec{{Name: argFlagName(a), Type: TypeInteger, Description: a.Description}}
	case SourceDocument:
		return []FlagSpec{{Name: argFlagName(a), Type: "path", Required: a.Required, Description: a.Description + " (JSON file, or - for stdin)"}}
	case SourceContent:
		return []FlagSpec{{Name: argFlagName(a), Type: "path", Description: a.Description + " (file to read, or - for stdin; stdin when omitted)"}}
	case SourceSecret:
		desc := a.Description + " (read from this file, or - for stdin"
		if a.EnvVar != "" {
			desc += "; else the " + a.EnvVar + " environment variable"
		}
		return []FlagSpec{{Name: argFlagName(a), Type: "path", Required: a.Required && a.EnvVar == "", Description: desc + ")"}}
	case SourceInputs:
		return []FlagSpec{
			{Name: "input", Type: "key=value", Repeatable: true, Description: a.Description + ": one string input as key=value (repeatable; wins over --inputs-json per key)"},
			{Name: "inputs-json", Type: "json", Description: a.Description + ": typed inputs as a JSON object, @file, or - for stdin"},
		}
	}
	return nil
}

func argFlagName(a Arg) string {
	if a.Flag != "" {
		return a.Flag
	}
	switch a.Source {
	case SourceDocument, SourceContent:
		return "file"
	case SourceSecret:
		return FlagName(a.Name) + "-file"
	}
	return FlagName(a.Name)
}

func isFlagType(t string) bool {
	switch t {
	case TypeString, TypeInteger, TypeNumber, TypeBoolean, TypeObject, TypeArray:
		return true
	}
	return false
}

// validateArg checks one argument's source, type and destination.
func validateArg(a Arg) error {
	if a.Name == "" {
		return errors.New("argument with an empty name")
	}
	if strings.TrimSpace(a.Description) == "" {
		return fmt.Errorf("argument %s has no description", a.Name)
	}
	switch a.Source {
	case SourcePositional:
		if a.Type != TypeString || a.Flag != "" {
			return fmt.Errorf("positional %s must be a string without a flag", a.Name)
		}
	case SourceURL:
		if a.Name != "base_url" || a.Type != TypeString || a.Flag != "base-url" || a.Dest != DestBody || a.DestName != "baseUrl" || a.EnvVar != "" {
			return errors.New("SourceURL is the base_url string body field with --base-url / --base-url-file")
		}
	case SourceFlag:
		if !isFlagType(a.Type) {
			return fmt.Errorf("flag argument %s has unsupported type %q", a.Name, a.Type)
		}
		if isSecretName(a.Name) || isSecretName(argFlagName(a)) {
			return fmt.Errorf("argument %s looks secret; secrets need SourceSecret, never a value flag", a.Name)
		}
	case SourceWindow:
		if (a.Name != "limit" && a.Name != "offset") || (a.Type != TypeInteger && a.Type != TypeNumber) ||
			a.Dest != DestQuery || a.Required || (a.Flag != "" && a.Flag != a.Name) {
			return fmt.Errorf("window argument %s must be an optional limit or offset number sent as a query parameter", a.Name)
		}
	case SourceDocument:
		if (a.Type != TypeString && a.Type != TypeObject && a.Type != TypeArray) || a.Dest != DestBody {
			return fmt.Errorf("document %s must be a JSON string, object or array sent in the body", a.Name)
		}
	case SourceContent:
		if a.Type != TypeString || a.Dest != DestBody {
			return fmt.Errorf("content %s must be a string sent in the body", a.Name)
		}
	case SourceSecret:
		if a.Type != TypeString || a.Dest != DestBody || a.destName() == BodyRoot {
			return fmt.Errorf("secret %s must be a named string body field (never a path or query value)", a.Name)
		}
		if !strings.HasSuffix(argFlagName(a), "-file") {
			return fmt.Errorf("secret %s must use a --*-file flag", a.Name)
		}
	case SourceInputs:
		if (a.Type != TypeString && a.Type != TypeObject) || a.Dest != DestBody || a.destName() == BodyRoot || a.Flag != "" {
			return fmt.Errorf("inputs %s must be a named body field of MCP type string or object, without a flag override", a.Name)
		}
	default:
		return fmt.Errorf("argument %s: source %q is not supported", a.Name, a.Source)
	}
	return validateDest(a)
}

func validateDest(a Arg) error {
	switch a.Dest {
	case DestPath:
		if a.Type != TypeString {
			return fmt.Errorf("path argument %s must be a string", a.Name)
		}
	case DestQuery:
		if a.Type == TypeObject || a.Type == TypeArray {
			return fmt.Errorf("query argument %s must be a scalar", a.Name)
		}
	case DestBody, DestNone:
	default:
		return fmt.Errorf("argument %s has unknown destination %q", a.Name, a.Dest)
	}
	switch a.Conversion {
	case ConvNone:
	case ConvJSONString:
		if a.Type != TypeString && a.Type != TypeObject && a.Type != TypeArray {
			return fmt.Errorf("argument %s: ConvJSONString needs an MCP string, object or array", a.Name)
		}
	case ConvNumberString:
		if a.Type != TypeString {
			return fmt.Errorf("argument %s: ConvNumberString needs an MCP string", a.Name)
		}
	case ConvRFC3339:
		if a.Type != TypeString || a.Source != SourceFlag {
			return fmt.Errorf("argument %s: ConvRFC3339 needs an MCP string value flag", a.Name)
		}
	default:
		return fmt.Errorf("argument %s has unknown conversion %q", a.Name, a.Conversion)
	}
	if a.EnvVar != "" && a.Source != SourceSecret {
		return fmt.Errorf("argument %s: EnvVar is only for secrets", a.Name)
	}
	return nil
}

// stdinSource hands standard input to the single argument planStdin chose.
type stdinSource struct {
	r    io.Reader
	done bool
}

func (s *stdinSource) read() ([]byte, error) {
	if s.done {
		return nil, NewInternalError("standard input was already read")
	}
	s.done = true
	data, err := io.ReadAll(s.r)
	if err != nil {
		return nil, NewUsageError("cannot read standard input: %v", err)
	}
	return data, nil
}

func flagString(cc *cobra.Command, name string) (string, bool) {
	f := cc.Flags().Lookup(name)
	if f == nil {
		return "", false
	}
	return f.Value.String(), f.Changed
}

// planStdin lists every argument that would read standard input, before
// anything is read, and refuses more than one.
func planStdin(r io.Reader, c Command, cc *cobra.Command) (*stdinSource, error) {
	var owners []string
	for _, a := range c.Args {
		switch a.Source {
		case SourceURL:
			if v, set := flagString(cc, argFlagName(a)+"-file"); set && v == "-" {
				owners = append(owners, "--"+argFlagName(a)+"-file -")
			}
		case SourceDocument, SourceSecret:
			if v, set := flagString(cc, argFlagName(a)); set && v == "-" {
				owners = append(owners, "--"+argFlagName(a)+" -")
			}
		case SourceContent:
			v, set := flagString(cc, argFlagName(a))
			if set && v == "-" {
				owners = append(owners, "--"+argFlagName(a)+" -")
			} else if !set && a.Required {
				owners = append(owners, a.Name+" from standard input (no --"+argFlagName(a)+")")
			}
		case SourceInputs:
			if v, set := flagString(cc, "inputs-json"); set && v == "-" {
				owners = append(owners, "--inputs-json -")
			}
		}
	}
	if len(owners) > 1 {
		return nil, NewUsageError("only one argument may read standard input; got %s", strings.Join(owners, " and "))
	}
	return &stdinSource{r: r}, nil
}

func readFileOrStdin(label, path string, stdin *stdinSource) ([]byte, error) {
	if path == "-" {
		return stdin.read()
	}
	return readInputFile(label, path)
}

func readInputFile(label, path string) ([]byte, error) {
	if path == "" {
		return nil, NewUsageError("%s needs a file path, or - for stdin", label)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, NewUsageError("%s: cannot read %s: %s", label, path, fileErrReason(err))
	}
	return data, nil
}

// buildRequest resolves every argument of c and places it.
func buildRequest(rc *RunContext, c Command, cc *cobra.Command, positionals []string) (BuiltRequest, error) {
	stdin, err := planStdin(rc.Env.Stdin, c, cc)
	if err != nil {
		return BuiltRequest{}, err
	}
	out := BuiltRequest{PathParams: map[string]string{}, Query: url.Values{}}
	fields := map[string]json.RawMessage{}
	var root json.RawMessage
	var raw []byte
	hasBody, pos := false, 0
	for _, a := range c.Args {
		v, err := resolveArg(rc, a, cc, positionals, &pos, stdin)
		if err != nil {
			return BuiltRequest{}, err
		}
		if a.Dest == DestBody {
			hasBody = true
		}
		if !v.set {
			continue
		}
		switch a.Dest {
		case DestPath:
			out.PathParams[a.destName()] = v.text
		case DestQuery:
			out.Query.Set(a.destName(), v.text)
		case DestBody:
			switch {
			case v.raw != nil:
				raw = v.raw
			case a.destName() == BodyRoot:
				root = v.json
			default:
				fields[a.destName()] = v.json
			}
		}
	}
	if raw != nil {
		out.Body = raw
		return out, nil
	}
	body, err := assembleBody(hasBody, root, fields)
	if err != nil {
		return BuiltRequest{}, err
	}
	out.Body = body
	return out, nil
}

func resolveArg(rc *RunContext, a Arg, cc *cobra.Command, positionals []string, pos *int, stdin *stdinSource) (resolved, error) {
	switch a.Source {
	case SourcePositional:
		i := *pos
		*pos++
		if i >= len(positionals) {
			return resolved{}, nil
		}
		if positionals[i] == "" {
			return resolved{}, NewUsageError("argument <%s> must not be empty", a.Name)
		}
		return typedValue(a, "<"+a.Name+">", positionals[i])
	case SourceFlag:
		name := argFlagName(a)
		v, set := flagString(cc, name)
		if cc.Flags().Lookup(name) == nil {
			return resolved{}, NewInternalError("flag --%s is not registered", name)
		}
		if !set {
			if a.Required {
				return resolved{}, NewUsageError("required flag --%s is not set", name)
			}
			return resolved{}, nil
		}
		return typedValue(a, "--"+name, v)
	case SourceWindow:
		return windowValue(a, cc)
	case SourceURL:
		return urlValue(rc, a, cc, stdin)
	case SourceDocument:
		return documentValue(rc, a, cc, stdin)
	case SourceContent:
		return contentValue(a, cc, stdin)
	case SourceSecret:
		return readSecret(rc, a, cc, stdin)
	case SourceInputs:
		return inputsValue(a, cc, stdin)
	}
	return resolved{}, NewInternalError("argument %s: source %q is not supported", a.Name, a.Source)
}

// typedValue validates v against a.Conversion and a.Type and encodes it
// for every destination.
func typedValue(a Arg, label, v string) (resolved, error) {
	switch a.Conversion {
	case ConvRFC3339:
		if _, err := time.Parse(time.RFC3339, v); err != nil {
			return resolved{}, NewUsageError("%s must be an RFC 3339 time such as 2026-12-04T10:00:00Z, got %q", label, v)
		}
		return resolved{set: true, text: v, json: jsonString(v)}, nil
	case ConvNumberString:
		if !isJSONNumber(v) {
			return resolved{}, NewUsageError("%s must be a number, got %q", label, v)
		}
		return resolved{set: true, text: v, json: json.RawMessage(v)}, nil
	case ConvJSONString:
		return jsonValue(a, label, v, false)
	}
	switch a.Type {
	case TypeString:
		return resolved{set: true, text: v, json: jsonString(v)}, nil
	case TypeBoolean:
		b, err := strconv.ParseBool(v)
		if err != nil {
			return resolved{}, NewUsageError("%s must be true or false", label)
		}
		s := strconv.FormatBool(b)
		return resolved{set: true, text: s, json: json.RawMessage(s)}, nil
	case TypeInteger:
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return resolved{}, NewUsageError("%s must be an integer, got %q", label, v)
		}
		s := strconv.FormatInt(n, 10)
		return resolved{set: true, text: s, json: json.RawMessage(s)}, nil
	case TypeNumber:
		if !isJSONNumber(v) {
			return resolved{}, NewUsageError("%s must be a number, got %q", label, v)
		}
		return resolved{set: true, text: v, json: json.RawMessage(v)}, nil
	case TypeObject, TypeArray:
		return jsonValue(a, label, v, true)
	}
	return resolved{}, NewInternalError("argument %s has unsupported type %q", a.Name, a.Type)
}

// jsonValue accepts JSON text; with kind it must be the object or array
// Arg.Type names, or null for an optional field argument (null clears the
// field, as it does over REST). A required argument or the whole request
// document can never be null. The text is sent verbatim.
func jsonValue(a Arg, label, v string, kind bool) (resolved, error) {
	trimmed := strings.TrimSpace(v)
	if trimmed == "" || !json.Valid([]byte(trimmed)) {
		return resolved{}, NewUsageError("%s must be valid JSON", label)
	}
	if kind && trimmed == "null" {
		if a.Required || (a.Dest == DestBody && a.DestName == BodyRoot) {
			return resolved{}, NewUsageError("%s must be a JSON %s", label, a.Type)
		}
		return resolved{set: true, text: trimmed, json: json.RawMessage(trimmed)}, nil
	}
	if kind && ((a.Type == TypeObject && trimmed[0] != '{') || (a.Type == TypeArray && trimmed[0] != '[')) {
		return resolved{}, NewUsageError("%s must be a JSON %s", label, a.Type)
	}
	return resolved{set: true, text: trimmed, json: json.RawMessage(trimmed)}, nil
}

func openFor(t string) byte {
	if t == TypeArray {
		return '['
	}
	return '{'
}

// windowValue validates --limit >= 1 and --offset >= 0 as integers. arb
// sends one window and never pages automatically.
func windowValue(a Arg, cc *cobra.Command) (resolved, error) {
	name := argFlagName(a)
	v, set := flagString(cc, name)
	if !set {
		return resolved{}, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 || (a.Name == "limit" && n == 0) {
		return resolved{}, NewUsageError("--%s must be an integer (limit >= 1; offset >= 0), got %q", name, v)
	}
	s := strconv.FormatInt(n, 10)
	return resolved{set: true, text: s, json: json.RawMessage(s)}, nil
}

// urlValue keeps the logical base_url argument while offering a safe file
// source for URLs containing credentials, query data or fragments. Even a
// non-secret query/fragment URL uses the file alternative to preserve bytes.
func urlValue(rc *RunContext, a Arg, cc *cobra.Command, stdin *stdinSource) (resolved, error) {
	name := argFlagName(a)
	value, direct := flagString(cc, name)
	path, fromFile := flagString(cc, name+"-file")
	if direct && fromFile {
		return resolved{}, NewUsageError("--%s and --%s-file are mutually exclusive", name, name)
	}
	if !direct && !fromFile {
		if a.Required {
			return resolved{}, NewUsageError("use --%s or --%s-file <path|->", name, name)
		}
		return resolved{}, nil
	}
	if fromFile {
		data, err := readFileOrStdin("--"+name+"-file", path, stdin)
		if err != nil {
			return resolved{}, err
		}
		value = trimFileNewline(string(data))
	}
	if !utf8.ValidString(value) {
		return resolved{}, NewUsageError("%s is not valid UTF-8 text", a.Name)
	}
	rc.AddSecret(value)
	u, err := url.Parse(value)
	if err != nil {
		return resolved{}, NewUsageError("%s is not a valid URL", a.Name)
	}
	if direct && (u.User != nil || u.RawQuery != "" || u.ForceQuery || strings.Contains(value, "#")) {
		return resolved{}, NewUsageError("--%s must be credential-free and have no query or fragment; use --%s-file <path|->", name, name)
	}
	return resolved{set: true, text: value, json: jsonString(value)}, nil
}

func documentValue(rc *RunContext, a Arg, cc *cobra.Command, stdin *stdinSource) (resolved, error) {
	name := argFlagName(a)
	path, set := flagString(cc, name)
	if !set {
		if a.Required {
			return resolved{}, NewUsageError("required flag --%s is not set (a JSON file, or - for stdin)", name)
		}
		return resolved{}, nil
	}
	data, err := readFileOrStdin("--"+name, path, stdin)
	if err != nil {
		return resolved{}, err
	}
	doc := bytes.TrimSpace(data)
	switch {
	case len(doc) == 0:
		return resolved{}, NewUsageError("--%s %s is empty", name, path)
	case !json.Valid(doc):
		return resolved{}, NewUsageError("--%s %s is not valid JSON", name, path)
	case bytes.Equal(doc, []byte("null")):
		if a.Required || a.destName() == BodyRoot {
			return resolved{}, NewUsageError("--%s %s must hold a JSON value other than null", name, path)
		}
	case (a.Type == TypeObject || a.Type == TypeArray) && doc[0] != openFor(a.Type):
		return resolved{}, NewUsageError("--%s %s must hold a JSON %s", name, path, a.Type)
	}
	registerDocumentSecrets(rc, doc, isSecretName(a.Name) || isSecretName(a.destName()), isCredentialName(a.Name) || isCredentialName(a.destName()))
	return resolved{set: true, text: string(doc), json: json.RawMessage(doc)}, nil
}

func contentValue(a Arg, cc *cobra.Command, stdin *stdinSource) (resolved, error) {
	name := argFlagName(a)
	path, set := flagString(cc, name)
	var data []byte
	var err error
	switch {
	case set:
		data, err = readFileOrStdin("--"+name, path, stdin)
	case a.Required:
		data, err = stdin.read()
	default:
		return resolved{}, nil
	}
	if err != nil {
		return resolved{}, err
	}
	if a.destName() == BodyRoot {
		if data == nil {
			data = []byte{}
		}
		return resolved{set: true, raw: data}, nil
	}
	if !utf8.Valid(data) {
		return resolved{}, NewUsageError("%s is not valid UTF-8 text", a.Name)
	}
	return resolved{set: true, text: string(data), json: jsonString(string(data))}, nil
}

// inputsValue merges --inputs-json (literal, @file or - for stdin) with the
// repeatable --input key=value strings; --input wins key by key.
func inputsValue(a Arg, cc *cobra.Command, stdin *stdinSource) (resolved, error) {
	pairs, err := cc.Flags().GetStringArray("input")
	if err != nil {
		return resolved{}, NewInternalError("--input is not registered: %v", err)
	}
	raw, jsonSet := flagString(cc, "inputs-json")
	if len(pairs) == 0 && !jsonSet {
		if a.Required {
			return resolved{}, NewUsageError("inputs are required: use --input key=value or --inputs-json")
		}
		return resolved{}, nil
	}
	merged := map[string]json.RawMessage{}
	if jsonSet {
		var data []byte
		switch {
		case raw == "-":
			data, err = stdin.read()
		case strings.HasPrefix(raw, "@"):
			data, err = readInputFile("--inputs-json", strings.TrimPrefix(raw, "@"))
		default:
			data = []byte(raw)
		}
		if err != nil {
			return resolved{}, err
		}
		if err := json.Unmarshal(bytes.TrimSpace(data), &merged); err != nil || merged == nil {
			return resolved{}, NewUsageError("--inputs-json must be a JSON object")
		}
	}
	seen := map[string]bool{}
	for _, p := range pairs {
		k, v, ok := strings.Cut(p, "=")
		if !ok || k == "" {
			return resolved{}, NewUsageError("--input must be key=value, got %q", p)
		}
		if seen[k] {
			return resolved{}, NewUsageError("--input %s is given more than once", k)
		}
		seen[k] = true
		merged[k] = jsonString(v)
	}
	body, err := marshalJSON(merged)
	if err != nil {
		return resolved{}, NewInternalError("cannot encode inputs: %v", err)
	}
	return resolved{set: true, text: string(body), json: body}, nil
}

func jsonString(s string) json.RawMessage {
	b, _ := marshalJSON(s)
	return b
}

// marshalJSON encodes without HTML escaping and without a trailing newline.
func marshalJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

// assembleBody: no body when the command has no body arguments; the whole
// document when it is the only body value; otherwise a JSON object of the
// fields, merged over the document when both are present.
func assembleBody(hasBody bool, root json.RawMessage, fields map[string]json.RawMessage) ([]byte, error) {
	if !hasBody {
		return nil, nil
	}
	if root == nil {
		return marshalJSON(fields)
	}
	if len(fields) == 0 {
		return root, nil
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(root, &doc); err != nil || doc == nil {
		return nil, NewUsageError("the request document must be a JSON object to combine it with other fields")
	}
	for k, v := range fields {
		doc[k] = v
	}
	return marshalJSON(doc)
}
