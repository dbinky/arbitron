package http_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/domain/identity"
)

// Shared phase-2 REST test identities. restUser and restOther are regular
// users in different departments so department-scoped rules can be asserted.
var (
	restAdmin = identity.Identity{UserID: uuid.MustParse("00000000-0000-0000-0000-00000000a001"), Username: "rest-admin", Role: identity.RoleAdmin, Departments: []string{"default"}}
	restUser  = identity.Identity{UserID: uuid.MustParse("00000000-0000-0000-0000-00000000a002"), Username: "rest-user", Role: identity.RoleUser, Departments: []string{"default"}}
	restOther = identity.Identity{UserID: uuid.MustParse("00000000-0000-0000-0000-00000000a003"), Username: "rest-other", Role: identity.RoleUser, Departments: []string{"other"}}
)

// restAs injects id into every request, standing in for the auth middleware
// on a router built with RouterDeps.Auth == nil.
func restAs(h http.Handler, id identity.Identity) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r.WithContext(identity.WithIdentity(r.Context(), id)))
	})
}

// restDo serves one request. A nil body sends no body; a non-nil body is sent
// with Content-Type application/json.
func restDo(t *testing.T, h http.Handler, method, target string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	var req *http.Request
	if body == nil {
		req = httptest.NewRequest(method, target, nil)
	} else {
		req = httptest.NewRequest(method, target, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// restJSON decodes the recorded body into T.
func restJSON[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &v), "body: %s", rec.Body.String())
	return v
}

// restErrCode decodes the REST error envelope {"error","code"} and returns code.
func restErrCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var env struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &env), "body: %s", rec.Body.String())
	return env.Code
}
