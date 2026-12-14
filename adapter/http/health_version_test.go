package http_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apidto"
	adapthttp "github.com/arbitron/arbitron/adapter/http"
	"github.com/arbitron/arbitron/domain/config"
)

func healthRouter(version string) http.Handler {
	return adapthttp.NewRouterFromDeps(adapthttp.RouterDeps{Config: &config.Config{}, Version: version})
}

// Pins the exact wire bytes: integer apiVersion, camelCase key, trailing newline.
func TestHealth_ReportsVersionAndAPIVersion(t *testing.T) {
	rec := restDo(t, healthRouter("1.2.3"), http.MethodGet, "/api/v1/health", nil)

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "application/json", rec.Header().Get("Content-Type"))
	assert.Equal(t, `{"status":"ok","version":"1.2.3","apiVersion":1}`+"\n", rec.Body.String())
	assert.Equal(t, apidto.Health{Status: "ok", Version: "1.2.3", APIVersion: apidto.APIVersion}, restJSON[apidto.Health](t, rec))
	assert.Equal(t, 1, apidto.APIVersion, "apiVersion starts at 1 and is bumped only on an incompatible REST change")
}

// /health has no authorization: every identity gets the same body.
func TestHealth_SameBodyForAdminRegularAndOtherDepartment(t *testing.T) {
	router := healthRouter("1.2.3")
	want := `{"status":"ok","version":"1.2.3","apiVersion":1}` + "\n"
	for name, h := range map[string]http.Handler{
		"admin":            restAs(router, restAdmin),
		"regular":          restAs(router, restUser),
		"other department": restAs(router, restOther),
	} {
		t.Run(name, func(t *testing.T) {
			rec := restDo(t, h, http.MethodGet, "/api/v1/health", nil)
			require.Equal(t, http.StatusOK, rec.Code)
			assert.Equal(t, want, rec.Body.String())
		})
	}
}

// No fallback: a router whose composition root forgot the version says so.
func TestHealth_EmptyVersionIsReportedVerbatim(t *testing.T) {
	rec := restDo(t, healthRouter(""), http.MethodGet, "/api/v1/health", nil)

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, `{"status":"ok","version":"","apiVersion":1}`+"\n", rec.Body.String())
}

// /health is read-only: other methods are refused by the router.
func TestHealth_PostIsMethodNotAllowed(t *testing.T) {
	rec := restDo(t, healthRouter("1.2.3"), http.MethodPost, "/api/v1/health", []byte(`{}`))

	assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)
}
