package provider

import (
	"errors"
	"net/url"
)

// RedactedMarker is the placeholder the REST/MCP projections write in place of
// a secret or URL credential (adapter/apimap.RedactedURLValue equals it).
// It is never a storable value: a client that writes back what it read must not
// replace a stored secret with it.
const RedactedMarker = "REDACTED"

// ErrRedactedValue rejects a write that carries the redaction placeholder where
// no stored value can stand in for it.
var ErrRedactedValue = errors.New("connection value is a redacted placeholder; resubmit the real value or omit the field")

// hasRedactedURLValue reports whether v is the bare marker or a URL whose query
// or fragment carries the marker as a value (the shapes RedactURLCredentials
// emits).
func hasRedactedURLValue(v string) bool {
	if v == RedactedMarker {
		return true
	}
	u, err := url.Parse(v)
	if err != nil {
		return false
	}
	if u.Fragment == RedactedMarker || valuesHaveMarker(u.Query()) {
		return true
	}
	fragmentValues, _ := url.ParseQuery(u.Fragment)
	return valuesHaveMarker(fragmentValues)
}

func valuesHaveMarker(values url.Values) bool {
	for _, vs := range values {
		for _, v := range vs {
			if v == RedactedMarker {
				return true
			}
		}
	}
	return false
}

// mergeRedactedExtras returns submitted with every bare-marker value replaced by
// the stored value for that key. A marker with no stored value, or a URL value
// carrying the marker or stripped userinfo, is refused. The input map is not modified.
func mergeRedactedExtras(submitted, stored map[string]string) (map[string]string, error) {
	out := make(map[string]string, len(submitted))
	for k, v := range submitted {
		if v == RedactedMarker {
			existing, ok := stored[k]
			if !ok || existing == RedactedMarker {
				return nil, ErrRedactedValue
			}
			v = existing
		} else if hasRedactedURLValue(v) || isStrippedUserinfo(v, stored[k]) {
			return nil, ErrRedactedValue
		}
		out[k] = v
	}
	return out, nil
}

// isStrippedUserinfo recognizes the read projection of a credential-bearing
// URL. Rejecting this ambiguous value avoids silently removing stored credentials;
// callers can still submit the original URL, new credentials, or a new endpoint.
func isStrippedUserinfo(submitted, stored string) bool {
	u, err := url.Parse(stored)
	if err != nil || u.User == nil {
		return false
	}
	u.User = nil
	return submitted == u.String()
}
