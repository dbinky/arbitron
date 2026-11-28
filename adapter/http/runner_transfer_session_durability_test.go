package http

import (
	"bytes"
	"net/http"
	"testing"

	"github.com/arbitron/arbitron/adapter/checkpoint"
	"github.com/arbitron/arbitron/adapter/runnerproto"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRunnerTransfers_SessionUploadSurvivesSealAndServerRestart(t *testing.T) {
	dir := t.TempDir()
	staging, err := checkpoint.OpenSessionBlobs(dir, 64, 256)
	require.NoError(t, err)
	f := newTransferFixture(t, func(d *TransferHandlerDeps) { d.Sessions = staging })
	data := []byte("actual native session from runner")
	token := f.sessionToken(t)
	resp := f.do(t, http.MethodPut, "/sessions/"+f.fence.JobID.String(), "ark_mac1", token,
		bytes.NewReader(data), map[string]string{runnerproto.SessionChecksumHeader: engine.BundleChecksum(data)})
	require.Equal(t, http.StatusNoContent, resp.StatusCode, readAll(t, resp))
	ref, err := staging.Seal(f.fence, engine.BundleChecksum(data), int64(len(data)))
	require.NoError(t, err)
	reopened, err := checkpoint.OpenSessionBlobs(dir, 64, 256)
	require.NoError(t, err)
	got, err := reopened.Open(ref)
	require.NoError(t, err)
	assert.Equal(t, data, got, "SINK: authenticated HTTP bytes, not an empty or test-only intermediate hop, survive restart")
}
