package executor

import (
	"context"
	"testing"

	"github.com/arbitron/arbitron/domain/runner"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSessionStream_StillRequiresAdvertisedCapability(t *testing.T) {
	p := &fakeProvider{chunks: turnChunks()}
	e, err := New(&fakeSelector{}, Config{ScratchRoot: t.TempDir(), Streams: &fakeStreams{p: p},
		Advertised: func(kind runner.CredentialKind, ref string) []runner.ExecutionCapability {
			assert.Equal(t, runner.CredAnthropicSubscription, kind)
			assert.Empty(t, ref)
			return nil
		}})
	require.NoError(t, err)
	res := e.Execute(context.Background(), sessionStreamDispatch("chat"), noEmit)
	assert.False(t, res.OK)
	assert.Equal(t, ReasonNotAdvertised, res.ErrorText)
	assert.Empty(t, p.reqs, "no native invocation without live capability evidence")
}
