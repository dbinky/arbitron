package http

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func decodeEnvelope(t *testing.T, rec *httptest.ResponseRecorder) ErrorResponse {
	t.Helper()
	var env ErrorResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &env), rec.Body.String())
	return env
}

func TestAPIErrors_ParseWindowAcceptsAndRejects(t *testing.T) {
	rec := httptest.NewRecorder()
	win, ok := parseWindow(rec, httptest.NewRequest(http.MethodGet, "/x?limit=2&offset=1", nil))
	require.True(t, ok)
	require.NotNil(t, win.Limit)
	assert.Equal(t, 2, *win.Limit)
	assert.Equal(t, 1, win.Offset)
	assert.Equal(t, 200, rec.Code, "nothing written on success")
	assert.Empty(t, rec.Body.String())

	for target, msg := range map[string]string{
		"/x?limit=0":   "invalid list window: limit must be an integer >= 1",
		"/x?offset=-2": "invalid list window: offset must be an integer >= 0",
	} {
		rec := httptest.NewRecorder()
		_, ok := parseWindow(rec, httptest.NewRequest(http.MethodGet, target, nil))
		require.False(t, ok, target)
		assert.Equal(t, http.StatusBadRequest, rec.Code, target)
		env := decodeEnvelope(t, rec)
		assert.Equal(t, "BAD_REQUEST", env.Code, target)
		assert.Equal(t, msg, env.Error, target)
	}
}

func TestAPIErrors_WriteClassifiedErrorHidesUnknownErrors(t *testing.T) {
	rec := httptest.NewRecorder()
	writeClassifiedError(rec, errors.New("dial https://user:SYNTHETIC-PW@example.invalid/x"), "connection request failed")

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	env := decodeEnvelope(t, rec)
	assert.Equal(t, "INTERNAL_ERROR", env.Code)
	assert.Equal(t, "internal server error", env.Error)
	assert.NotContains(t, rec.Body.String(), "SYNTHETIC-PW")
}

func TestAPIErrors_URLParamDecodesEscapes(t *testing.T) {
	var got string
	r := chi.NewRouter()
	r.Get("/x/{name}", func(w http.ResponseWriter, r *http.Request) { got = urlParam(r, "name") })
	for target, want := range map[string]string{
		"/x/plain":      "plain",
		"/x/conn%2Done": "conn-one",
		"/x/a%40b":      "a@b",
		"/x/a%20b":      "a b",
	} {
		got = ""
		r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, target, nil))
		assert.Equal(t, want, got, target)
	}
}

func TestAPIErrors_WindowRequested(t *testing.T) {
	assert.False(t, windowRequested(httptest.NewRequest(http.MethodGet, "/x", nil)))
	assert.False(t, windowRequested(httptest.NewRequest(http.MethodGet, "/x?scope=private", nil)))
	assert.True(t, windowRequested(httptest.NewRequest(http.MethodGet, "/x?limit=", nil)))
	assert.True(t, windowRequested(httptest.NewRequest(http.MethodGet, "/x?offset=0", nil)))
}
