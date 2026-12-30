package apimap

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/arbitron/arbitron/domain/instance"
)

// An expired workspace has its own code, so a client can offer rerun instead
// of treating the refusal as an ordinary state conflict.
func TestClassify_WorkspaceExpired(t *testing.T) {
	err := fmt.Errorf("instance x: %w", instance.ErrWorkspaceExpired)
	want := Classification{Status: http.StatusConflict, Code: "WORKSPACE_EXPIRED"}
	assert.Equal(t, want, Classify(err))
	assert.Equal(t, want, ClassifyKnown(err, instance.ErrNotFailed, instance.ErrWorkspaceExpired))
}
