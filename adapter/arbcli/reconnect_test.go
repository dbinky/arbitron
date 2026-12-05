package arbcli

import (
	"bytes"
	"errors"
	"io"
	"testing"

	"github.com/arbitron/arbitron/adapter/restclient"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWatchLineSinkFailures(t *testing.T) {
	writers := map[string]func(io.Writer) error{
		"arb line": func(w io.Writer) error {
			return writeArbLine(w, nil, lineTypeState, []byte(`{"state":"completed"}`))
		},
		"server frame": func(w io.Writer) error {
			return writeFrameLine(w, restclient.Frame{Raw: []byte(p4Event("instance.completed", `{}`))})
		},
	}
	broken := errors.New("synthetic sink failure")
	for name, write := range writers {
		t.Run(name, func(t *testing.T) {
			var complete bytes.Buffer
			require.NoError(t, write(&complete))
			require.NotEmpty(t, complete.String())
			for _, sinkError := range []error{broken, nil} {
				w := &rejectingWriter{err: sinkError}
				err := write(w)
				want := sinkError
				if want == nil {
					want = io.ErrShortWrite
				}
				assert.ErrorIs(t, err, want)
				assert.Equal(t, 1, w.calls)
				assert.Equal(t, complete.Len()-1, w.Len())
			}
		})
	}
}
