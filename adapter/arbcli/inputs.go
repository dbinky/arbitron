package arbcli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
)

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
}

// DerivedFlags returns the flags an argument registers.
func DerivedFlags(a Arg) []FlagSpec {
	switch a.Source {
	case SourceURL:
		return []FlagSpec{
			{Name: argFlagName(a), Type: TypeString, Description: a.Description + " (credential-free URL only; use --" + argFlagName(a) + "-file for credentials/query/fragment)"},
			{Name: argFlagName(a) + "-file", Type: "path", Description: a.Description + " (URL file or - for stdin; mutually exclusive with --" + argFlagName(a) + ")"},
		}
	case SourceFlag:
		return []FlagSpec{{Name: argFlagName(a), Type: a.Type, Required: a.Required, Description: a.Description}}
	default:
		return nil
	}
}

func argFlagName(a Arg) string {
	if a.Flag != "" {
		return a.Flag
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
	default:
		return fmt.Errorf("argument %s has unknown conversion %q", a.Name, a.Conversion)
	}
	if a.EnvVar != "" && a.Source != SourceSecret {
		return fmt.Errorf("argument %s: EnvVar is only for secrets", a.Name)
	}
	return nil
}

// buildRequest resolves every argument of c and places it.
func buildRequest(rc *RunContext, c Command, cc *cobra.Command, positionals []string) (BuiltRequest, error) {
	out := BuiltRequest{PathParams: map[string]string{}, Query: url.Values{}}
	fields := map[string]json.RawMessage{}
	var root json.RawMessage
	hasBody, pos := false, 0
	for _, a := range c.Args {
		v, err := resolveArg(a, cc, positionals, &pos)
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
			if a.destName() == BodyRoot {
				root = v.json
			} else {
				fields[a.destName()] = v.json
			}
		}
	}
	body, err := assembleBody(hasBody, root, fields)
	if err != nil {
		return BuiltRequest{}, err
	}
	out.Body = body
	return out, nil
}

func resolveArg(a Arg, cc *cobra.Command, positionals []string, pos *int) (resolved, error) {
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
		f := cc.Flags().Lookup(name)
		if f == nil {
			return resolved{}, NewInternalError("flag --%s is not registered", name)
		}
		if !f.Changed {
			if a.Required {
				return resolved{}, NewUsageError("required flag --%s is not set", name)
			}
			return resolved{}, nil
		}
		return typedValue(a, "--"+name, f.Value.String())
	}
	return resolved{}, NewInternalError("argument %s: source %q is not supported", a.Name, a.Source)
}

// typedValue validates v against a.Conversion and a.Type and encodes it
// for every destination.
func typedValue(a Arg, label, v string) (resolved, error) {
	switch a.Conversion {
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
