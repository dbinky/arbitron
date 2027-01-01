package http

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/domain/runner"
)

func TestReadinessErrors_StaticUnavailableWithoutLeakingDependencyDetail(t *testing.T) {
	const marker = "dependency-detail-marker"
	for name, err := range map[string]error{
		"direct":  runner.ErrRunnerInventoryNotReady,
		"wrapped": fmt.Errorf("%s: %w", marker, runner.ErrRunnerInventoryNotReady),
	} {
		t.Run(name, func(t *testing.T) {
			for _, write := range map[string]func(http.ResponseWriter, error){
				"classified": func(w http.ResponseWriter, err error) { writeClassifiedError(w, err, "fallback detail") },
				"runner":     writeRunnerError,
			} {
				rec := httptest.NewRecorder()
				write(rec, err)
				assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
				var env ErrorResponse
				require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &env), rec.Body.String())
				assert.Equal(t, ErrorResponse{Error: "runner inventory not ready", Code: "UNAVAILABLE"}, env)
				assert.NotContains(t, rec.Body.String(), marker)
				assert.NotContains(t, rec.Body.String(), "fallback detail")
			}

			assert.Equal(t, "runner inventory not ready", discoveryErrorMessage("missing", err))
			assert.Equal(t, "runner inventory not ready", modelCatalogErrorMessage(err))
			assert.Equal(t, "runner inventory not ready", profileErrorMessage(err))
		})
	}
}
