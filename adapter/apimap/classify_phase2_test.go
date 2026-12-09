package apimap_test

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/arbitron/arbitron/adapter/apimap"
)

func TestClassify_Phase2RowsComeFirstAndUnknownStaysInternal(t *testing.T) {
	assert.Equal(t, apimap.Classification{Status: http.StatusBadRequest, Code: "BAD_REQUEST"},
		apimap.Classify(apimap.ErrInvalidWindow))
	assert.Equal(t, apimap.Classification{Status: http.StatusBadRequest, Code: "BAD_REQUEST"},
		apimap.Classify(fmt.Errorf("%w: limit must be an integer >= 1", apimap.ErrInvalidWindow)))
	assert.Equal(t, apimap.Classification{Status: http.StatusInternalServerError, Code: "INTERNAL_ERROR"},
		apimap.Classify(errors.New("something unexpected")), "phase-1 fallback is unchanged")
}
