package http

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
)

// maxAPIBodyBytes caps every phase-2 JSON request body (1 MiB).
const maxAPIBodyBytes = 1 << 20

// decodeJSONObject reads a JSON object body into raw fields. An empty or
// whitespace-only body is an empty object. Anything else that is not exactly
// one JSON object writes 400 BAD_REQUEST and returns false.
func decodeJSONObject(w http.ResponseWriter, r *http.Request) (map[string]json.RawMessage, bool) {
	if r.Body == nil {
		return map[string]json.RawMessage{}, true
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxAPIBodyBytes))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "request body exceeds 1 MiB")
			return nil, false
		}
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "request body could not be read")
		return nil, false
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return map[string]json.RawMessage{}, true
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	var fields map[string]json.RawMessage
	if err := dec.Decode(&fields); err != nil || fields == nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "request body must be a JSON object")
		return nil, false
	}
	if _, err := dec.Token(); err != io.EOF {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "unexpected data after the JSON object")
		return nil, false
	}
	return fields, true
}

// requireKnownFields refuses the first unknown key (in sorted order) with
// 400 BAD_REQUEST `unknown field "<k>"`.
func requireKnownFields(w http.ResponseWriter, fields map[string]json.RawMessage, allowed ...string) bool {
	ok := make(map[string]bool, len(allowed))
	for _, a := range allowed {
		ok[a] = true
	}
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if !ok[k] {
			WriteError(w, http.StatusBadRequest, "BAD_REQUEST", fmt.Sprintf("unknown field %q", k))
			return false
		}
	}
	return true
}

func isJSONNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

// stringField: absent → ("", false, nil); null or non-string → error.
func stringField(fields map[string]json.RawMessage, key string) (string, bool, error) {
	raw, ok := fields[key]
	if !ok {
		return "", false, nil
	}
	var s string
	if isJSONNull(raw) || json.Unmarshal(raw, &s) != nil {
		return "", true, fmt.Errorf("%s must be a string", key)
	}
	return s, true, nil
}

// stringMapField: absent → (nil, false, nil); null → (nil, true, nil);
// otherwise an object whose values are all strings.
func stringMapField(fields map[string]json.RawMessage, key string) (map[string]string, bool, error) {
	raw, ok := fields[key]
	if !ok {
		return nil, false, nil
	}
	if isJSONNull(raw) {
		return nil, true, nil
	}
	bad := fmt.Errorf("%s must be an object of strings", key)
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, true, bad
	}
	out := make(map[string]string, len(obj))
	for k, v := range obj {
		var s string
		if isJSONNull(v) || json.Unmarshal(v, &s) != nil {
			return nil, true, bad
		}
		out[k] = s
	}
	return out, true, nil
}

// stringSliceField: absent → (nil, false, nil); null → (nil, true, nil);
// otherwise an array whose items are all strings.
func stringSliceField(fields map[string]json.RawMessage, key string) ([]string, bool, error) {
	raw, ok := fields[key]
	if !ok {
		return nil, false, nil
	}
	if isJSONNull(raw) {
		return nil, true, nil
	}
	bad := fmt.Errorf("%s must be an array of strings", key)
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, true, bad
	}
	out := make([]string, 0, len(items))
	for _, v := range items {
		var s string
		if isJSONNull(v) || json.Unmarshal(v, &s) != nil {
			return nil, true, bad
		}
		out = append(out, s)
	}
	return out, true, nil
}

// int64Field: absent → (0, false, nil); null, fractions, exponents and
// non-numbers → error. Only JSON integers are accepted.
func int64Field(fields map[string]json.RawMessage, key string) (int64, bool, error) {
	raw, ok := fields[key]
	if !ok {
		return 0, false, nil
	}
	bad := fmt.Errorf("%s must be an integer", key)
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return 0, true, bad
	}
	n, isNumber := v.(json.Number)
	if !isNumber {
		return 0, true, bad
	}
	i, err := n.Int64()
	if err != nil {
		return 0, true, bad
	}
	return i, true, nil
}

// objectField: absent → (nil, false, nil); null → (nil, true, nil);
// non-object → error.
func objectField(fields map[string]json.RawMessage, key string) (map[string]json.RawMessage, bool, error) {
	raw, ok := fields[key]
	if !ok {
		return nil, false, nil
	}
	if isJSONNull(raw) {
		return nil, true, nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, true, fmt.Errorf("%s must be an object", key)
	}
	return obj, true, nil
}
