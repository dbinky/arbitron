package apimap

import (
	"net/url"
	"strings"
)

// RedactedURLValue replaces a credential found in a URL.
const RedactedURLValue = "REDACTED"

// secretKeyParts are matched against a query key that has been unescaped,
// lower-cased and stripped of '-' and '_'.
var secretKeyParts = []string{
	"token", "secret", "password", "passwd", "pwd", "apikey", "key",
	"sig", "signature", "auth", "credential", "session",
}

var keyNormalizer = strings.NewReplacer("-", "", "_", "")

func secretLookingKey(rawKey string) bool {
	k, err := url.QueryUnescape(rawKey)
	if err != nil {
		k = rawKey
	}
	k = keyNormalizer.Replace(strings.ToLower(k))
	for _, part := range secretKeyParts {
		if strings.Contains(k, part) {
			return true
		}
	}
	return false
}

// redactPairs masks the values of secret-looking keys in an &-separated k=v
// list, keeping key spelling and pair order. It reports whether it changed
// anything; an already-redacted value is left alone (idempotent).
func redactPairs(raw string) (string, bool) {
	if raw == "" {
		return raw, false
	}
	pairs := strings.Split(raw, "&")
	changed := false
	for i, p := range pairs {
		k, v, _ := strings.Cut(p, "=")
		if k == "" || !secretLookingKey(k) || v == RedactedURLValue {
			continue
		}
		pairs[i] = k + "=" + RedactedURLValue
		changed = true
	}
	return strings.Join(pairs, "&"), changed
}

// RedactURLCredentials strips userinfo and masks secret-looking query (and
// fragment) values. A value with nothing to redact is returned verbatim; an
// unparseable value, or an opaque one carrying "@", is replaced entirely.
func RedactURLCredentials(raw string) string {
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return RedactedURLValue
	}
	if u.Opaque != "" && strings.Contains(u.Opaque, "@") {
		// "user:pw@host/x" parses as scheme "user" with an opaque part.
		return RedactedURLValue
	}
	changed := false
	if u.User != nil {
		u.User = nil
		changed = true
	}
	if q, ok := redactPairs(u.RawQuery); ok {
		u.RawQuery = q
		changed = true
	}
	if u.Fragment != "" {
		if _, ok := redactPairs(u.EscapedFragment()); ok {
			u.Fragment = RedactedURLValue
			u.RawFragment = ""
			changed = true
		}
	}
	if !changed {
		return raw
	}
	return u.String()
}
