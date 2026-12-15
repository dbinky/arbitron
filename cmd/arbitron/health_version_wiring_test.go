package main

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/adapter/buildinfo"
)

// setBuildVersion overrides the ldflags-stamped version for one test.
func setBuildVersion(t *testing.T, v string) {
	t.Helper()
	old := buildinfo.Version
	buildinfo.Version = v
	t.Cleanup(func() { buildinfo.Version = old })
}

// The SINK is the response of the production router built from ds.httpDeps():
// it fails if httpDeps stops passing buildinfo.Version into RouterDeps.Version.
func TestHealthVersionWiring_RealRouterReportsBuildinfoVersion(t *testing.T) {
	setBuildVersion(t, "9.9.9-test")
	ds, _ := bootGroupAuthoringStack(t)

	rec := apiCall(t, apiRouterLocal(t, ds), http.MethodGet, "/api/v1/health", nil)

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, `{"status":"ok","version":"9.9.9-test","apiVersion":1}`+"\n", rec.Body.String())
	assert.Equal(t, apidto.Health{Status: "ok", Version: "9.9.9-test", APIVersion: apidto.APIVersion}, apiJSON[apidto.Health](t, rec))
}

// A regular (non-admin) caller reaches the same handler through the real
// router with the same answer: /health has no authorization.
func TestHealthVersionWiring_RegularUserThroughRealRouter(t *testing.T) {
	setBuildVersion(t, "9.9.9-test")
	ds, _ := bootGroupAuthoringStack(t)

	rec := apiCall(t, apiRouterAs(t, ds, apiRegular(apiRegularUser)), http.MethodGet, "/api/v1/health", nil)

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, `{"status":"ok","version":"9.9.9-test","apiVersion":1}`+"\n", rec.Body.String())
}
