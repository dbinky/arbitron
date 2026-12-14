package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	adapthttp "github.com/arbitron/arbitron/adapter/http"
	"github.com/arbitron/arbitron/domain/identity"
)

// apiRegularUser is a regular (non-admin) caller id used by the phase-2 REST
// parity tests. Tests that need it as a persisted user create the row themselves.
var apiRegularUser = uuid.MustParse("00000000-0000-0000-0000-0000000000c1")

// apiRegular returns a regular-user identity for uid in department "default".
func apiRegular(uid uuid.UUID) identity.Identity {
	return identity.Identity{UserID: uid, Username: "regular", Role: identity.RoleUser, Departments: []string{"default"}}
}

// apiRouterLocal builds the production router from the composition root,
// production auth included (local mode injects the local admin).
func apiRouterLocal(t *testing.T, ds *domainStack) http.Handler {
	t.Helper()
	return adapthttp.NewRouterFromDeps(ds.httpDeps())
}

// apiRouterAs builds the production router from the composition root with
// the auth middleware removed and id injected instead, so a regular-user
// request reaches the real handlers and services. (Local-mode auth would
// otherwise overwrite any identity with the local admin.)
func apiRouterAs(t *testing.T, ds *domainStack, id identity.Identity) http.Handler {
	t.Helper()
	deps := ds.httpDeps()
	deps.Auth = nil
	inner := adapthttp.NewRouterFromDeps(deps)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		inner.ServeHTTP(w, r.WithContext(identity.WithIdentity(r.Context(), id)))
	})
}

// apiCall serves one request. A nil body sends no body; a non-nil body is
// sent with Content-Type application/json.
func apiCall(t *testing.T, h http.Handler, method, target string, body []byte) *httptest.ResponseRecorder {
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

// apiJSON decodes the recorded body into T.
func apiJSON[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &v), "body: %s", rec.Body.String())
	return v
}
