package apimap_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/arbitron/arbitron/adapter/apimap"
	"github.com/arbitron/arbitron/domain/runner"
)

func TestClassify_RunnerInventoryNotReadyIsUnavailable(t *testing.T) {
	want := apimap.Classification{Status: http.StatusServiceUnavailable, Code: "UNAVAILABLE"}
	assert.Equal(t, want, apimap.Classify(runner.ErrRunnerInventoryNotReady))
	assert.Equal(t, want, apimap.Classify(fmt.Errorf("prepare profile: %w", runner.ErrRunnerInventoryNotReady)))
}
