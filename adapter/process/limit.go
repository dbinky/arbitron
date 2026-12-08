package process

import "bytes"

// maxOutputBytes is the maximum size of stdout/stderr captured from script and
// tool_call executors. Output beyond this limit is silently discarded.
const maxOutputBytes = 1 << 20 // 1 MiB

// limitedWriter wraps a bytes.Buffer and stops writing once limit bytes have
// been written. Excess writes are silently discarded (no error returned) to
// avoid breaking exec pipelines.
type limitedWriter struct {
	buf   *bytes.Buffer
	limit int
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	n := len(p)
	remaining := w.limit - w.buf.Len()
	if remaining <= 0 {
		return n, nil // discard
	}
	if n > remaining {
		p = p[:remaining]
	}
	w.buf.Write(p)
	// Report the full length, not what was kept: a short count is
	// io.ErrShortWrite to exec's copy loop, which then stops reading and fails
	// the run (and the child dies of SIGPIPE on its next write).
	return n, nil
}
