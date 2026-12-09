package apimap_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/settings"
)

func TestClassifyPhase2_SystemAdminRows(t *testing.T) {
	assert.Equal(t, apimap.Classification{Status: http.StatusServiceUnavailable, Code: "UNAVAILABLE"}, apimap.Classify(settings.ErrQueueUnavailable))
	assert.Equal(t, apimap.Classification{Status: http.StatusServiceUnavailable, Code: "UNAVAILABLE"}, apimap.Classify(settings.ErrTeamsUnavailable))
	assert.Equal(t, apimap.Classification{Status: http.StatusBadRequest, Code: "INVALID_SETTINGS"},
		apimap.Classify(fmt.Errorf("%w: globalCap must be >= 0 (0 = unlimited)", settings.ErrInvalid)))
}
