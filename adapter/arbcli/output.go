package arbcli

import (
	"bytes"
	"encoding/json"
	"io"
	"regexp"
	"strings"
)

// WriteJSONValue validates and formats one REST JSON value, preserving key
// order and numeric lexemes. Invalid JSON writes nothing and returns INTERNAL.
// Terminal output is indented with two spaces; redirected output is compact.
// Both have exactly one trailing newline.
func WriteJSONValue(w io.Writer, body []byte, terminal bool) error {
	trimmed := bytes.TrimSpace(body)
	if !json.Valid(trimmed) {
		return NewInternalError("server returned a success response that is not valid JSON")
	}
	var buf bytes.Buffer
	var err error
	if terminal {
		err = json.Indent(&buf, trimmed, "", "  ")
	} else {
		err = json.Compact(&buf, trimmed)
	}
	if err != nil {
		return NewInternalError("cannot format the server response: %v", err)
	}
	buf.WriteByte('\n')
	return writeOutput(w, buf.Bytes())
}

// writeOutput checks both parts of the writer contract at the final sink.
func writeOutput(w io.Writer, body []byte) error {
	n, err := w.Write(body)
	if err == nil && n < len(body) {
		return io.ErrShortWrite
	}
	return err
}

var jsonNumberPattern = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]+)?([eE][+-]?[0-9]+)?$`)

func isJSONNumber(s string) bool { return jsonNumberPattern.MatchString(s) }

// writeQuietResult permits an absent identifier only for a declared false
// predicate. The command table restricts this policy to schedule_run_now.
func writeQuietResult(w io.Writer, body []byte, field, absentWhenFalse string) error {
	if absentWhenFalse != "" {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(body, &obj); err != nil || obj == nil {
			return NewInternalError("quiet result is not a JSON object")
		}
		switch string(bytes.TrimSpace(obj[absentWhenFalse])) {
		case "false":
			return nil
		case "true": // A fired run must have its strict identifier below.
		default:
			return NewInternalError("quiet result has no boolean %q", absentWhenFalse)
		}
	}
	return writeQuiet(w, body, field)
}

// writeQuiet resolves a dotted object-key path and prints its nonempty string
// or numeric identifier, retaining numeric lexemes.
func writeQuiet(w io.Writer, body []byte, field string) error {
	if field == "" {
		return NewInternalError("--quiet needs the command's identifier field")
	}
	raw := json.RawMessage(bytes.TrimSpace(body))
	for _, key := range strings.Split(field, ".") {
		if key == "" {
			return NewInternalError("invalid quiet identifier path %q", field)
		}
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
			return NewInternalError("success response is not a JSON object at %q", field)
		}
		var ok bool
		raw, ok = obj[key]
		if !ok {
			return NewInternalError("success response has no %q field", field)
		}
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		if strings.TrimSpace(s) == "" {
			return NewInternalError("success response field %q is empty", field)
		}
		return writeOutput(w, []byte(s+"\n"))
	}
	if lexeme := string(bytes.TrimSpace(raw)); isJSONNumber(lexeme) {
		return writeOutput(w, []byte(lexeme+"\n"))
	}
	return NewInternalError("success response field %q is not a string or number", field)
}
