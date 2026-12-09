package arbcli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/url"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/spf13/cobra"
)

const redactedText = "[REDACTED]"

// AddSecret registers a value Fail must never print (ARB_TOKEN, ARB_API_KEY
// and every secret read for a command). Blank values are ignored. It protects
// diagnostics only; addCredential also filters successful output.
func (rc *RunContext) AddSecret(s string) { rc.addSecret(s, false) }

// addCredential registers a true credential: Fail redacts it and so does the
// output filter, because a server must never echo it in a 2xx body either.
// Locator-style secrets (catalog and webhook URLs, provider extras, base URLs)
// stay diagnostics-only: servers legitimately return them, redacted by their
// own rules, and filtering them would corrupt that contract. A URL's password
// is a credential whichever way the URL was registered.
func (rc *RunContext) addCredential(s string) { rc.addSecret(s, true) }

func (rc *RunContext) addSecret(s string, credential bool) {
	values := []string{s}
	var passwords []string
	if u, err := url.Parse(s); err == nil {
		if u.User != nil {
			values = append(values, u.User.Username())
			if password, ok := u.User.Password(); ok {
				values = append(values, password)
				passwords = append(passwords, password)
			}
		}
		for _, vs := range u.Query() {
			values = append(values, vs...)
		}
		// Fragment text is decoded by net/url. Register both its complete
		// form and query-style values: a server may echo only one secret leaf.
		values = append(values, u.Fragment, u.RawFragment)
		// The escaped form preserves encoded delimiters inside values;
		// the decoded form also covers an entirely encoded query fragment.
		// Keep valid leaves even if another parameter is malformed.
		for _, fragment := range []string{u.EscapedFragment(), u.Fragment} {
			fragmentValues, _ := url.ParseQuery(fragment)
			for _, vs := range fragmentValues {
				values = append(values, vs...)
			}
		}
	}
	rc.secrets = addDistinct(rc.secrets, values)
	if credential {
		rc.credentials = addDistinct(rc.credentials, values)
	} else {
		rc.credentials = addDistinct(rc.credentials, passwords)
	}
}

// addDistinct appends the nonblank values not already present and keeps the
// list longest first.
func addDistinct(have []string, values []string) []string {
	for _, value := range values {
		if strings.TrimSpace(value) == "" || slices.Contains(have, value) {
			continue
		}
		have = append(have, value)
	}
	sort.Slice(have, func(i, j int) bool { return len(have[i]) > len(have[j]) })
	return have
}

// redact replaces every registered secret in s, longest first.
func (rc *RunContext) redact(s string) string {
	for _, secret := range rc.secrets {
		s = strings.ReplaceAll(s, secret, redactedText)
	}
	return s
}

// redactWriter filters every write through the invocation's registered
// secrets, so output that bypasses Fail (success bodies, help, watch frames)
// cannot echo a secret. The secret set is read at write time: values
// registered while a command runs are covered.
//
// Buffering contract (G-13): a Write emits only the bytes that can no longer
// be part of a credential occurrence. A tail that is a partial occurrence of
// some credential form (raw or JSON-escaped), or that a complete occurrence
// straddles, is held and prefixed to the next Write; Flush emits it, filtered.
// A credential split across Writes therefore never reaches the sink, not even
// in part. Run flushes every filtered writer before it returns and before
// Fail writes the error envelope.
type redactWriter struct {
	rc      *RunContext
	w       io.Writer
	pending []byte
}

// Write reports len(p) when the filtered text it could release was written,
// so callers see the length they submitted rather than the redacted one.
func (r *redactWriter) Write(p []byte) (int, error) {
	buf := append(r.pending, p...)
	cut := holdBack(buf, r.rc.credentialForms())
	r.pending = append([]byte(nil), buf[cut:]...)
	if err := writeFiltered(r.w, r.rc.redactBytes(buf[:cut])); err != nil {
		return 0, err
	}
	return len(p), nil
}

// Flush writes the held tail through the byte filter.
func (r *redactWriter) Flush() error {
	held := r.pending
	r.pending = nil
	return writeFiltered(r.w, r.rc.redactBytes(held))
}

func writeFiltered(w io.Writer, out []byte) error {
	if len(out) == 0 {
		return nil
	}
	n, err := w.Write(out)
	if err != nil {
		return err
	}
	if n < len(out) {
		return io.ErrShortWrite
	}
	return nil
}

// holdBack returns the largest cut such that no occurrence of any form, whole
// or truncated by the end of buf, straddles it. buf[:cut] filters exactly as
// it would inside the complete stream; buf[cut:] must wait for more bytes.
func holdBack(buf []byte, forms []string) int {
	cut := len(buf)
	for changed := true; changed; {
		changed = false
		for _, f := range forms {
			for s := max(0, cut-len(f)+1); s < cut; s++ {
				n := min(len(f), len(buf)-s)
				if s+len(f) > cut && string(buf[s:s+n]) == f[:n] {
					cut, changed = s, true
					break
				}
			}
		}
	}
	return cut
}

// redactBytes replaces every registered secret in one pass, longest first,
// in its raw and JSON-escaped forms (a quote or backslash in a secret appears
// escaped inside a JSON string). Replaced text is never rescanned.
func (rc *RunContext) redactBytes(p []byte) []byte {
	forms := rc.credentialForms()
	if len(forms) == 0 || len(p) == 0 {
		return p
	}
	pairs := make([]string, 0, 2*len(forms))
	for _, f := range forms {
		pairs = append(pairs, f, redactedText)
	}
	return []byte(strings.NewReplacer(pairs...).Replace(string(p)))
}

// credentialForms lists every registered credential in its raw and
// JSON-escaped forms, longest first.
func (rc *RunContext) credentialForms() []string {
	var forms []string
	seen := map[string]bool{}
	add := func(s string) {
		if s != "" && !seen[s] {
			seen[s] = true
			forms = append(forms, s)
		}
	}
	for _, secret := range rc.credentials {
		add(secret)
		for _, escapeHTML := range []bool{false, true} {
			var buf bytes.Buffer
			enc := json.NewEncoder(&buf)
			enc.SetEscapeHTML(escapeHTML)
			if enc.Encode(secret) == nil {
				if q := strings.TrimSuffix(buf.String(), "\n"); len(q) >= 2 {
					add(q[1 : len(q)-1])
				}
			}
		}
	}
	sort.SliceStable(forms, func(i, j int) bool { return len(forms[i]) > len(forms[j]) })
	return forms
}

// redactString replaces every registered credential inside one decoded text
// value (a JSON string's content, a table cell). Unlike redactBytes it does not
// need escaped forms: the caller has already decoded the value.
func (rc *RunContext) redactString(s string) string {
	if len(rc.credentials) == 0 || s == "" {
		return s
	}
	pairs := make([]string, 0, 2*len(rc.credentials))
	for _, c := range rc.credentials { // longest first
		pairs = append(pairs, c, redactedText)
	}
	return strings.NewReplacer(pairs...).Replace(s)
}

func (rc *RunContext) isCredentialLexeme(lexeme string) bool {
	return slices.Contains(rc.credentials, lexeme)
}

// redactJSON filters credentials out of one valid JSON document without
// touching its syntax. Only decoded string VALUES are filtered (substring
// match, so a credential embedded in dynamic text is still removed) and a
// number whose lexeme is exactly a credential becomes the string
// "[REDACTED]". Object keys, booleans, null, every other number lexeme,
// key order and the original string escapes are preserved byte for byte, so a
// short credential such as "true", "a" or "1" cannot corrupt the document or
// change a value's type. ok is false when doc is not valid JSON.
func (rc *RunContext) redactJSON(doc []byte) (out []byte, ok bool) {
	if !json.Valid(doc) {
		return nil, false
	}
	if len(rc.credentials) == 0 {
		return doc, true
	}
	var buf bytes.Buffer
	buf.Grow(len(doc))
	for i := 0; i < len(doc); {
		c := doc[i]
		switch {
		case c == '"':
			j := i + 1
			for doc[j] != '"' { // doc is valid JSON: the literal is terminated
				if doc[j] == '\\' {
					j++
				}
				j++
			}
			lit := doc[i : j+1]
			i = j + 1
			if nextNonSpace(doc, i) == ':' { // object key: structure, not a value
				buf.Write(lit)
				continue
			}
			var decoded string
			if json.Unmarshal(lit, &decoded) != nil {
				buf.Write(lit)
				continue
			}
			if filtered := rc.redactString(decoded); filtered != decoded {
				buf.Write(jsonStringLiteral(filtered))
			} else {
				buf.Write(lit)
			}
		case c == '-' || (c >= '0' && c <= '9'):
			j := i
			for j < len(doc) && strings.IndexByte("+-.eE0123456789", doc[j]) >= 0 {
				j++
			}
			if rc.isCredentialLexeme(string(doc[i:j])) {
				buf.Write(jsonStringLiteral(redactedText))
			} else {
				buf.Write(doc[i:j])
			}
			i = j
		default:
			buf.WriteByte(c)
			i++
		}
	}
	return buf.Bytes(), true
}

// redactDocument filters a server document that will be embedded in a line arb
// frames itself. An invalid document is returned unchanged; the framing step
// rejects it without echoing it.
func (rc *RunContext) redactDocument(doc []byte) []byte {
	if out, ok := rc.redactJSON(bytes.TrimSpace(doc)); ok {
		return out
	}
	return doc
}

func nextNonSpace(b []byte, i int) byte {
	for ; i < len(b); i++ {
		switch b[i] {
		case ' ', '\t', '\n', '\r':
		default:
			return b[i]
		}
	}
	return 0
}

func jsonStringLiteral(s string) []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
}

// structuredWriter is the sink for output that arb itself serialized as JSON
// (success bodies, error-adjacent notices, watch frames, scan lines). The
// credential filter runs on decoded values instead of on JSON syntax, so a
// one-character, overlapping or JSON-structural credential cannot corrupt a
// document.
//
// Buffering contract (G-13): bytes are released only when the buffered text
// ends with a newline and forms complete JSON documents; an incomplete
// document is held and prefixed to the next Write, so a document (and a
// credential inside it) split across Writes is filtered whole. Text that can
// never be JSON is filtered as raw bytes (fail closed) up to the point no
// credential straddles, and Flush releases whatever is still held the same way.
type structuredWriter struct {
	rc      *RunContext
	w       io.Writer
	pending []byte
}

func (s *structuredWriter) Write(p []byte) (int, error) {
	buf := append(s.pending, p...)
	var out []byte
	switch {
	case len(buf) == 0 || buf[len(buf)-1] != '\n':
		s.pending = buf
		return len(p), nil
	case jsonDocumentsState(buf) == docsComplete:
		out, s.pending = s.rc.redactStructured(buf), nil
	case jsonDocumentsState(buf) == docsIncomplete:
		s.pending = buf
		return len(p), nil
	default:
		cut := holdBack(buf, s.rc.credentialForms())
		out, s.pending = s.rc.redactStructured(buf[:cut]), append([]byte(nil), buf[cut:]...)
	}
	if err := writeFiltered(s.w, out); err != nil {
		return 0, err
	}
	return len(p), nil
}

// Flush writes the held bytes, filtered as documents when they are complete
// and as raw bytes otherwise.
func (s *structuredWriter) Flush() error {
	held := s.pending
	s.pending = nil
	if len(held) == 0 {
		return nil
	}
	return writeFiltered(s.w, s.rc.redactStructured(held))
}

const (
	docsComplete = iota
	docsIncomplete
	docsInvalid
)

// jsonDocumentsState reports whether buf is a sequence of complete JSON
// documents, a prefix of one, or text that can never be JSON.
func jsonDocumentsState(buf []byte) int {
	dec := json.NewDecoder(bytes.NewReader(buf))
	for {
		var v json.RawMessage
		switch err := dec.Decode(&v); {
		case err == io.EOF:
			return docsComplete
		case err == io.ErrUnexpectedEOF:
			return docsIncomplete
		case err != nil:
			return docsInvalid
		}
	}
}

// flushOutput releases every filtered writer's held bytes.
func (rc *RunContext) flushOutput() error {
	var first error
	for _, w := range []io.Writer{rc.JSONOut, rc.Stdout, rc.JSONErr, rc.Stderr} {
		if f, ok := w.(interface{ Flush() error }); ok {
			if err := f.Flush(); err != nil && first == nil {
				first = err
			}
		}
	}
	return first
}

func (rc *RunContext) redactStructured(p []byte) []byte {
	if len(rc.credentials) == 0 {
		return p
	}
	if out, ok := rc.redactJSON(bytes.TrimSpace(p)); ok {
		return append(out, trailingNewlines(p)...)
	}
	// Several documents in one write: filter each line as its own document.
	var buf bytes.Buffer
	for len(p) > 0 {
		line := p
		rest := []byte(nil)
		if i := bytes.IndexByte(p, '\n'); i >= 0 {
			line, rest = p[:i], p[i+1:]
		}
		if out, ok := rc.redactJSON(bytes.TrimSpace(line)); ok && len(bytes.TrimSpace(line)) > 0 {
			buf.Write(out)
		} else {
			buf.Write(rc.redactBytes(line))
		}
		if len(rest) > 0 || len(line) < len(p) {
			buf.WriteByte('\n')
		}
		p = rest
	}
	return buf.Bytes()
}

func trailingNewlines(p []byte) []byte {
	trimmed := bytes.TrimRight(p, "\n")
	return p[len(trimmed):]
}

// isSecretName reports names that must never become value flags: credentials
// and locators (URLs and extras documents that may carry credentials).
func isSecretName(name string) bool {
	k := FlagName(name)
	if isCredentialName(name) {
		return true
	}
	for _, seg := range strings.Split(k, "-") {
		if seg == "extras" {
			return true
		}
	}
	for _, s := range []string{"webhook-url", "catalog-url"} {
		if strings.Contains(k, s) {
			return true
		}
	}
	return false
}

// isCredentialName reports names whose values are credentials, which no
// server response may echo.
func isCredentialName(name string) bool {
	k := FlagName(name)
	for _, seg := range strings.Split(k, "-") {
		switch seg {
		case "token", "secret", "password", "passwd", "credential", "credentials", "apikey":
			return true
		}
	}
	return strings.Contains(k, "api-key") || strings.Contains(k, "private-key")
}

// registerDocumentSecrets protects diagnostics for credential-bearing documents.
func registerDocumentSecrets(rc *RunContext, doc []byte, secret, credential bool) {
	var value any
	dec := json.NewDecoder(bytes.NewReader(doc))
	dec.UseNumber()
	if dec.Decode(&value) != nil {
		return
	}
	var walk func(v any, sensitive, credential bool)
	walk = func(v any, sensitive, credential bool) {
		switch x := v.(type) {
		case string:
			if credential {
				rc.addCredential(x)
			} else if sensitive {
				rc.AddSecret(x)
			}
		case []any:
			for _, child := range x {
				walk(child, sensitive, credential)
			}
		case map[string]any:
			for name, child := range x {
				walk(child, sensitive || isSecretName(name), credential || isCredentialName(name))
			}
		}
	}
	walk(value, secret, credential)
}

// trimFileNewline removes exactly one LF or CRLF sequence, not whitespace.
func trimFileNewline(value string) string {
	if trimmed, ok := strings.CutSuffix(value, "\r\n"); ok {
		return trimmed
	}
	return strings.TrimSuffix(value, "\n")
}

// readSecret reads a SourceSecret argument: --<name>-file <path> or - (one
// trailing newline sequence trimmed), else the EnvVar environment variable;
// the file wins. An omitted optional secret is not sent; an empty file sends
// "" (an explicit clear). The value is registered for redaction.
func readSecret(rc *RunContext, a Arg, cc *cobra.Command, stdin *stdinSource) (resolved, error) {
	name := argFlagName(a)
	path, set := flagString(cc, name)
	var value string
	switch {
	case set:
		data, err := readFileOrStdin("--"+name, path, stdin)
		if err != nil {
			return resolved{}, err
		}
		value = trimFileNewline(string(data))
	case a.EnvVar != "" && rc.Env.Getenv(a.EnvVar) != "":
		value = rc.Env.Getenv(a.EnvVar)
	case a.Required:
		if a.EnvVar != "" {
			return resolved{}, NewUsageError("%s is required: use --%s <path>, --%s - or %s", a.Name, name, name, a.EnvVar)
		}
		return resolved{}, NewUsageError("%s is required: use --%s <path> or --%s -", a.Name, name, name)
	default:
		return resolved{}, nil
	}
	if !utf8.ValidString(value) {
		return resolved{}, NewUsageError("%s is not valid UTF-8 text", a.Name)
	}
	if isCredentialName(a.Name) || isCredentialName(a.destName()) {
		rc.addCredential(value)
	} else {
		rc.AddSecret(value)
	}
	return resolved{set: true, json: jsonString(value)}, nil
}
