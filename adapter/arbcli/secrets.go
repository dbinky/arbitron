package arbcli

import (
	"net/url"
	"sort"
	"strings"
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
		if fragmentValues, err := url.ParseQuery(u.Fragment); err == nil {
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
