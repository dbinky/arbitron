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
type redactWriter struct {
	rc *RunContext
	w  io.Writer
}

// Write reports len(p) when the whole filtered text was written, so callers
// see the length they submitted rather than the redacted one.
func (r *redactWriter) Write(p []byte) (int, error) {
	out := r.rc.redactBytes(p)
	n, err := r.w.Write(out)
	if err != nil {
		return min(n, len(p)-1), err
	}
	if n < len(out) {
		return min(n, len(p)-1), io.ErrShortWrite
	}
	return len(p), nil
}

// redactBytes replaces every registered secret in one pass, longest first,
// in its raw and JSON-escaped forms (a quote or backslash in a secret appears
// escaped inside a JSON string). Replaced text is never rescanned.
func (rc *RunContext) redactBytes(p []byte) []byte {
	if len(rc.credentials) == 0 {
		return p
	}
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
	pairs := make([]string, 0, 2*len(forms))
	for _, f := range forms {
		pairs = append(pairs, f, redactedText)
	}
	return []byte(strings.NewReplacer(pairs...).Replace(string(p)))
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
