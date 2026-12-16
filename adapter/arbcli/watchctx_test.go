package arbcli

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStopError(t *testing.T) {
	for _, source := range []string{"explicit timeout", "parent deadline", "interrupt channel", "plain cancellation"} {
		for _, interruptIsSuccess := range []bool{false, true} {
			t.Run(source+map[bool]string{false: "/instance", true: "/system"}[interruptIsSuccess], func(t *testing.T) {
				parent := context.Background()
				var timeout time.Duration
				env := &Env{}
				switch source {
				case "explicit timeout":
					timeout = time.Millisecond
				case "parent deadline":
					var cancel context.CancelFunc
					parent, cancel = context.WithDeadline(parent, time.Now().Add(-time.Second))
					defer cancel()
				case "interrupt channel":
					interrupt := make(chan struct{})
					env.Interrupt = interrupt
					close(interrupt)
				case "plain cancellation":
					var cancel context.CancelFunc
					parent, cancel = context.WithCancel(parent)
					cancel()
				}
				ctx, cancel := watchContext(parent, env, timeout)
				defer cancel()
				select {
				case <-ctx.Done():
				case <-time.After(time.Second):
					t.Fatal("watch context did not end")
				}
				err := stopError(ctx, ctx.Err(), interruptIsSuccess)
				deadline := source == "explicit timeout" || source == "parent deadline"
				if interruptIsSuccess && !deadline {
					require.NoError(t, err)
					return
				}
				var ce *CLIError
				require.ErrorAs(t, err, &ce)
				if deadline {
					assert.Equal(t, CodeTimeout, ce.Code)
					assert.Equal(t, ExitTimeout, ce.Exit)
				} else {
					assert.Equal(t, CodeInterrupted, ce.Code)
					assert.Equal(t, ExitInterrupted, ce.Exit)
				}
			})
		}
	}
	t.Run("live errors and nil pass through", func(t *testing.T) {
		failure := errors.New("read failed")
		assert.Same(t, failure, stopError(context.Background(), failure, false))
		assert.NoError(t, stopError(context.Background(), nil, false))
	})
}
