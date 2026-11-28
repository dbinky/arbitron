package http

import (
	"bytes"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/runnerproto"
	"github.com/arbitron/arbitron/domain/runner"
)

func withSessions(b *runner.SessionBlobs) func(*TransferHandlerDeps) {
	return func(d *TransferHandlerDeps) { d.Sessions = b }
}

// sessionToken issues the exact session-direction scope: this job's fence and
// live claim, no pinned base or bundle hash (the P3 T7 scope() helper pins one).
func (f *transferFixture) sessionToken(t *testing.T) string {
	t.Helper()
	return f.issueScope(t, runner.TransferScope{Fence: f.fence, RunID: f.runID, Direction: runner.TransferSessionData, Resource: f.res})
}

func TestRunnerTransfers_SessionBundleUploadAndDownload(t *testing.T) {
	blobs := runner.NewSessionBlobs(64, 256)
	f := newTransferFixture(t, withSessions(blobs))
	tok := f.sessionToken(t)
	data := []byte("session-bundle-bytes")
	path := "/sessions/" + f.fence.JobID.String()

	resp := f.do(t, http.MethodPut, path, "ark_mac1", tok, bytes.NewReader(data), map[string]string{runnerproto.SessionChecksumHeader: sha(data)})
	require.Equal(t, http.StatusNoContent, resp.StatusCode, readAll(t, resp))
	got, ok := blobs.Get(f.fence)
	require.True(t, ok, "the upload is staged under the token's job fence")
	assert.Equal(t, data, got)

	resp = f.do(t, http.MethodGet, path, "ark_mac1", tok, nil, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, sha(data), resp.Header.Get(runnerproto.SessionChecksumHeader))
	assert.Equal(t, string(data), readAll(t, resp))
}

func TestRunnerTransfers_SessionRoutesRefuseWrongScope(t *testing.T) {
	blobs := runner.NewSessionBlobs(64, 256)
	f := newTransferFixture(t, withSessions(blobs))
	sessTok := f.sessionToken(t)
	pushTok := f.issue(t, runner.TransferPush)
	data := []byte("bytes")
	hdr := map[string]string{runnerproto.SessionChecksumHeader: sha(data)}
	own := "/sessions/" + f.fence.JobID.String()

	cases := []struct {
		name, method, path, key, token string
		body                           []byte
		hdr                            map[string]string
		want                           int
	}{
		{"workspace push token", http.MethodPut, own, "ark_mac1", pushTok, data, hdr, http.StatusForbidden},
		{"token bound to another job", http.MethodPut, "/sessions/" + uuid.NewString(), "ark_mac1", sessTok, data, hdr, http.StatusForbidden},
		{"another runner's key", http.MethodPut, own, "ark_mac2", sessTok, data, hdr, http.StatusForbidden},
		{"session token on a workspace push", http.MethodPut, "/push/0", "ark_mac1", sessTok, data, map[string]string{"X-Part-SHA256": sha(data)}, http.StatusForbidden},
		{"checksum mismatch", http.MethodPut, own, "ark_mac1", sessTok, data, map[string]string{runnerproto.SessionChecksumHeader: sha([]byte("other"))}, http.StatusBadRequest},
		{"bundle above the transfer limit", http.MethodPut, own, "ark_mac1", sessTok, make([]byte, 65), map[string]string{runnerproto.SessionChecksumHeader: sha(make([]byte, 65))}, http.StatusRequestEntityTooLarge},
		{"nothing staged", http.MethodGet, own, "ark_mac1", sessTok, nil, nil, http.StatusNotFound},
	}
	for _, c := range cases {
		var body *bytes.Reader
		if c.body != nil {
			body = bytes.NewReader(c.body)
		} else {
			body = bytes.NewReader(nil)
		}
		resp := f.do(t, c.method, c.path, c.key, c.token, body, c.hdr)
		assert.Equal(t, c.want, resp.StatusCode, c.name)
	}
	_, ok := blobs.Get(f.fence)
	assert.False(t, ok, "no refused request staged bytes")
}

func TestRunnerTransfers_SessionRoutesUnavailableWithoutStore(t *testing.T) {
	f := newTransferFixture(t)
	tok := f.sessionToken(t)
	resp := f.do(t, http.MethodGet, "/sessions/"+f.fence.JobID.String(), "ark_mac1", tok, nil, nil)
	assert.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
}
