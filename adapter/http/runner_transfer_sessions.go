package http

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/arbitron/arbitron/adapter/runnerproto"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/runner"
)

// SessionBlobStore stages session bundle bytes by job fence (*runner.SessionBlobs).
type SessionBlobStore interface {
	Put(f runner.Fence, data []byte) error
	Get(f runner.Fence) ([]byte, bool)
}

// sessionScope authorises a /sessions/{jobId} request: runner key, a
// "session" token, and the token's job must be the job in the path.
func (h *RunnerTransferHandler) sessionScope(w http.ResponseWriter, r *http.Request) (runner.Fence, bool) {
	if h.d.Sessions == nil {
		WriteError(w, http.StatusServiceUnavailable, "UNAVAILABLE", "session transfers are not enabled on this server")
		return runner.Fence{}, false
	}
	sess, _, ok := h.authorize(w, r, runner.TransferSessionData)
	if !ok {
		return runner.Fence{}, false
	}
	if chi.URLParam(r, "jobId") != sess.JobID.String() {
		WriteError(w, http.StatusForbidden, "FORBIDDEN", "transfer token is not valid for this job")
		return runner.Fence{}, false
	}
	h.extendDeadlines(w)
	return fenceOf(sess), true
}

func (h *RunnerTransferHandler) putSession(w http.ResponseWriter, r *http.Request) {
	f, ok := h.sessionScope(w, r)
	if !ok {
		return
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, h.d.PartBytes+1))
	if err != nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "session bundle upload interrupted")
		return
	}
	if int64(len(data)) > h.d.PartBytes {
		WriteError(w, http.StatusRequestEntityTooLarge, "SESSION_BUNDLE_TOO_LARGE", "session bundle exceeds the transfer part limit")
		return
	}
	if r.Header.Get(runnerproto.SessionChecksumHeader) != engine.BundleChecksum(data) {
		WriteError(w, http.StatusBadRequest, "CHECKSUM_MISMATCH", "session bundle checksum does not match its bytes")
		return
	}
	if err := h.d.Sessions.Put(f, data); err != nil {
		if errors.Is(err, runner.ErrSessionBlobTooLarge) {
			WriteError(w, http.StatusRequestEntityTooLarge, "SESSION_BUNDLE_TOO_LARGE", err.Error())
			return
		}
		slog.Warn("session bundle staging refused", "job", f.JobID, "error", err)
		WriteError(w, http.StatusServiceUnavailable, "UNAVAILABLE", "session bundle staging is full")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *RunnerTransferHandler) getSession(w http.ResponseWriter, r *http.Request) {
	f, ok := h.sessionScope(w, r)
	if !ok {
		return
	}
	data, ok := h.d.Sessions.Get(f)
	if !ok {
		WriteError(w, http.StatusNotFound, "NOT_FOUND", "no session bundle is staged for this job")
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set(runnerproto.SessionChecksumHeader, engine.BundleChecksum(data))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}
