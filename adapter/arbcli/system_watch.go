package arbcli

import (
	"context"

	"github.com/arbitron/arbitron/adapter/restclient"
)

func systemWatchCommand() Command {
	return Command{
		Path:   []string{"system", "watch"},
		Marker: MarkerCLIOnly,
		Short:  "Print every server event visible to you as one JSON line until interrupted (Ctrl-C exits 0)",
		Run:    runSystemWatch,
	}
}

// runSystemWatch prints each frame the server's system-stream visibility
// predicate admits, unchanged, until interrupted. A dropped or normally closed
// live stream is reconnected under the shared policy; the CLI never filters.
func runSystemWatch(ctx context.Context, rc *RunContext, _ []string) error {
	a, err := parseCommandArgs(rc.Env.Args, []string{"system", "watch"}, flagSpec{})
	if err != nil {
		return err
	}
	if len(a.Positionals) != 0 {
		return compositeUsage("usage: arb system watch (takes no arguments)")
	}
	ctx, cancel := watchContext(ctx, rc.Env, 0)
	defer cancel()
	if err := compositeSession(ctx, rc, a); err != nil {
		return stopError(ctx, err, true)
	}
	open := func(ctx context.Context) (*restclient.Stream, error) { return rc.Client.OpenSystemStream(ctx) }
	stream, err := open(ctx)
	if err != nil {
		return stopError(ctx, upgradeFailure(err), true)
	}
	events, stop := pumpFrames(ctx, stream)
	defer func() { stop() }()
	for {
		select {
		case <-ctx.Done():
			return stopError(ctx, ctx.Err(), true)
		case ev := <-events:
			if ev.err == nil {
				if err := writeFrameLine(rc.jsonOut(), ev.frame); err != nil {
					return err
				}
				continue
			}
			if ctx.Err() != nil {
				return stopError(ctx, ctx.Err(), true)
			}
			stop()
			next, err := reconnectStream(ctx, rc, rc.rawOut(), open)
			if err != nil {
				return stopError(ctx, err, true)
			}
			events, stop = pumpFrames(ctx, next)
		}
	}
}
