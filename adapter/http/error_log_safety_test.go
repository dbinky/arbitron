package http_test

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	adapthttp "github.com/arbitron/arbitron/adapter/http"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWriteError_InternalDetailNeverLogged(t *testing.T) {
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	const secret = "sk-test-SYNTHETIC-0001"
	for _, status := range []int{500, 502, 503} {
		logs.Reset()
		w := httptest.NewRecorder()
		adapthttp.WriteError(w, status, "INTERNAL_ERROR", "private-store-cause https://user:"+secret+"@example.invalid/x")
		require.Equal(t, status, w.Code)
		assert.JSONEq(t, `{"error":"internal server error","code":"INTERNAL_ERROR"}`, w.Body.String())
		var record map[string]any
		require.NoError(t, json.Unmarshal(bytes.TrimSpace(logs.Bytes()), &record), "one structured error record is required")
		assert.Equal(t, float64(status), record["status"])
		assert.Equal(t, "INTERNAL_ERROR", record["code"])
		assert.NotContains(t, record, "detail")
		for _, forbidden := range []string{secret, "private-store-cause", "https://user:"} {
			assert.NotContains(t, logs.String()+w.Body.String(), forbidden)
		}
	}
	logs.Reset()
	w := httptest.NewRecorder()
	adapthttp.WriteError(w, 400, "BAD_REQUEST", "invalid input")
	assert.JSONEq(t, `{"error":"invalid input","code":"BAD_REQUEST"}`, w.Body.String())
	assert.Empty(t, strings.TrimSpace(logs.String()), "4xx behavior stays unchanged")
}
