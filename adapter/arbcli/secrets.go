package arbcli

import (
	"bytes"
	"encoding/json"
	"net/url"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/spf13/cobra"
)

const redactedText = "[REDACTED]"

// AddSecret registers a value Fail must never print (ARB_TOKEN, ARB_API_KEY
// and every secret read for a command). Blank values are ignored.
func (rc *RunContext) AddSecret(s string) {
	values := []string{s}
	if u, err := url.Parse(s); err == nil {
		if u.User != nil {
			values = append(values, u.User.Username())
			if password, ok := u.User.Password(); ok {
				values = append(values, password)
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
	for _, value := range values {
		if strings.TrimSpace(value) == "" {
			continue
		}
		seen := false
		for _, have := range rc.secrets {
			if have == value {
				seen = true
				break
			}
		}
		if !seen {
			rc.secrets = append(rc.secrets, value)
		}
	}
	sort.Slice(rc.secrets, func(i, j int) bool { return len(rc.secrets[i]) > len(rc.secrets[j]) })
}

// redact replaces every registered secret in s, longest first.
func (rc *RunContext) redact(s string) string {
	for _, secret := range rc.secrets {
		s = strings.ReplaceAll(s, secret, redactedText)
	}
	return s
}

// isSecretName reports names that must never become value flags.
func isSecretName(name string) bool {
	k := FlagName(name)
	for _, seg := range strings.Split(k, "-") {
		switch seg {
		case "token", "secret", "password", "passwd", "credential", "credentials", "apikey", "extras":
			return true
		}
	}
	for _, s := range []string{"api-key", "webhook-url", "catalog-url", "private-key"} {
		if strings.Contains(k, s) {
			return true
		}
	}
	return false
}

// registerDocumentSecrets protects diagnostics for credential-bearing documents.
func registerDocumentSecrets(rc *RunContext, doc []byte, secret bool) {
	var value any
	dec := json.NewDecoder(bytes.NewReader(doc))
	dec.UseNumber()
	if dec.Decode(&value) != nil {
		return
	}
	var walk func(any, bool)
	walk = func(v any, sensitive bool) {
		switch x := v.(type) {
		case string:
			if sensitive {
				rc.AddSecret(x)
			}
		case []any:
			for _, child := range x {
				walk(child, sensitive)
			}
		case map[string]any:
			for name, child := range x {
				walk(child, sensitive || isSecretName(name))
			}
		}
	}
	walk(value, secret)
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
	rc.AddSecret(value)
	return resolved{set: true, json: jsonString(value)}, nil
}
