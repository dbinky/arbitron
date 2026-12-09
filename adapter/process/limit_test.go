package process

import (
	"bytes"
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A write that crosses the limit keeps the head and still reports the whole
// write as accepted: a short count is io.ErrShortWrite to exec's copy loop.
func TestLimitedWriter_WriteCrossingTheLimitReportsFullLength(t *testing.T) {
	var buf bytes.Buffer
	w := &limitedWriter{buf: &buf, limit: 4}
	n, err := w.Write([]byte("abcdef"))
	require.NoError(t, err)
	assert.Equal(t, 6, n)
	assert.Equal(t, "abcd", buf.String())
	n, err = w.Write([]byte("gh"))
	require.NoError(t, err)
	assert.Equal(t, 2, n)
	assert.Equal(t, "abcd", buf.String())
}

// Regression: a script that wrote more than maxOutputBytes to stderr and then
// exited 0 failed with "short write" (the copy goroutine's error).
func TestRun_OutputPastTheLimitIsTruncatedNotAnError(t *testing.T) {
	skipWin(t)
	// The odd-sized first write puts the limit inside a later write (exec copies
	// in 32KB chunks and the limit is a multiple of that).
	script := fmt.Sprintf("printf abc >&2; head -c %d /dev/zero | tr '\\0' x >&2; echo done", maxOutputBytes+4096)
	res, err := run(context.Background(), commandSpec{Name: "/bin/sh", Args: []string{"-c", script}})
	require.NoError(t, err)
	assert.Equal(t, 0, res.ExitCode)
	assert.Len(t, res.Stderr, maxOutputBytes)
	assert.Contains(t, res.Stdout, "done")
}
