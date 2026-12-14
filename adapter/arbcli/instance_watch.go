package arbcli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/arbitron/arbitron/adapter/apiparity"
	"github.com/arbitron/arbitron/adapter/restclient"
)

// subtreeInactiveType is the server's final subtree frame
// (adapter/http.SubtreeInactiveEventType; arbcli may not import adapter/http).
const subtreeInactiveType = "subtree.inactive"

// watchReconcileInterval is how often instance watch re-reads the watched run
// so a dropped terminal event cannot hang the watch. Tests shorten it.
var watchReconcileInterval = 5 * time.Second

func instanceWatchCommand() Command {
	return Command{
		Path:   []string{"instance", "watch"},
		Marker: MarkerCLIOnly,
		Short:  "Watch a run until it finishes, one JSON event per line (exit 0 completed, 7 failed or cancelled, 8 timeout)",
		Args: []Arg{
			{Name: "id", Type: "string", Required: true, Description: "Instance UUID", Source: SourcePositional, Dest: DestPath, DestName: "id"},
			{Name: "subtree", Type: "boolean", Description: "Include events from spawned descendants; only the watched run's own end finishes the watch", Source: SourceFlag, Flag: "subtree", Dest: DestQuery, DestName: "subtree"},
			{Name: "timeout", Type: "string", Description: "Give up after this duration (for example 90s or 5m) with exit 8; omitted means no deadline", Source: SourceFlag, Flag: "timeout", Dest: DestNone},
		},
		Run: runInstanceWatch,
	}
}

type instanceWatch struct {
	rc      *RunContext
	id      string
	subtree bool
	get     apiparity.Binding
}

type runSnapshot struct {
	body  []byte
	state string
}

func runInstanceWatch(ctx context.Context, rc *RunContext, _ []string) error {
	a, err := parseCommandArgs(rc.Env.Args, []string{"instance", "watch"}, flagSpec{Values: []string{"timeout"}, Bools: []string{"subtree"}})
	if err != nil {
		return err
	}
	if len(a.Positionals) != 1 || strings.TrimSpace(a.Positionals[0]) == "" {
		return compositeUsage("usage: arb instance watch <id> [--subtree] [--timeout <duration>]")
	}
	timeout, err := parseTimeoutFlag(a.Values)
	if err != nil {
		return err
	}
	get, err := compositeBinding("instance_get", "")
	if err != nil {
		return err
	}
	ctx, cancel := watchContext(ctx, rc.Env, timeout)
	defer cancel()
	if err := compositeSession(ctx, rc, a); err != nil {
		return stopError(ctx, err, false)
	}
	w := &instanceWatch{rc: rc, id: a.Positionals[0], subtree: a.Bools["subtree"], get: get}
	return w.run(ctx)
}

func (w *instanceWatch) open(ctx context.Context) (*restclient.Stream, error) {
	return w.rc.Client.OpenInstanceStream(ctx, w.id, w.subtree)
}

func (w *instanceWatch) run(ctx context.Context) error {
	// Open the socket first (the non-subtree server subscribes after the
	// upgrade, so this is not a readiness ack), then read the snapshot while
	// the pump buffers frames.
	stream, err := w.open(ctx)
	if err != nil {
		return stopError(ctx, upgradeFailure(err), false)
	}
	events, stop := pumpFrames(ctx, stream)
	defer func() { stop() }()

	snap, err := w.snapshot(ctx)
	if err != nil {
		return stopError(ctx, err, false)
	}
	if isTerminalRunState(snap.state) {
		return w.finish(snap)
	}

	ticker := time.NewTicker(watchReconcileInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return stopError(ctx, ctx.Err(), false)

		case <-ticker.C:
			snap, err := w.snapshot(ctx)
			if err != nil {
				if transientReadError(err) && ctx.Err() == nil {
					continue
				}
				return stopError(ctx, err, false)
			}
			if isTerminalRunState(snap.state) {
				return w.finish(snap)
			}

		case ev := <-events:
			if ev.err == nil {
				if err := writeFrameLine(w.rc.jsonOut(), ev.frame); err != nil {
					return err
				}
				if state, ok := w.rootTerminal(ev.frame); ok {
					return runOutcome(w.id, state)
				}
				if ev.frame.Type == subtreeInactiveType {
					snap, err := w.snapshot(ctx)
					if err != nil {
						// Like the ticker: a transient read is retried by reconciliation.
						if transientReadError(err) && ctx.Err() == nil {
							continue
						}
						return stopError(ctx, err, false)
					}
					if isTerminalRunState(snap.state) {
						return w.finish(snap)
					}
				}
				continue
			}
			if ctx.Err() != nil {
				return stopError(ctx, ctx.Err(), false)
			}
			stop()
			if errors.Is(ev.err, restclient.ErrStreamClosed) {
				// A normal close is not a transport failure: re-read the root.
				snap, err := w.snapshot(ctx)
				if err == nil && isTerminalRunState(snap.state) {
					return w.finish(snap)
				}
				if err != nil && !transientReadError(err) {
					return stopError(ctx, err, false)
				}
			}
			stream, err := reconnectStream(ctx, w.rc, w.rc.rawOut(), w.open)
			if err != nil {
				return stopError(ctx, err, false)
			}
			events, stop = pumpFrames(ctx, stream)
			// Events in the gap are not replayed: re-read the root.
			snap, err := w.snapshot(ctx)
			if err != nil {
				// The stream recovered even if the snapshot service has not.
				// Keep buffered events and let the ticker retry transient reads.
				if transientReadError(err) && ctx.Err() == nil {
					continue
				}
				return stopError(ctx, err, false)
			}
			if isTerminalRunState(snap.state) {
				return w.finish(snap)
			}
		}
	}
}

// rootTerminal reports the watched run's own end. With --subtree only a frame
// whose sourceInstanceId is the watched root counts; a child's terminal event
// never ends the watch.
func (w *instanceWatch) rootTerminal(f restclient.Frame) (string, bool) {
	if w.subtree && !strings.EqualFold(f.SourceInstanceID, w.id) {
		return "", false
	}
	return terminalFrameState(f)
}

func (w *instanceWatch) snapshot(ctx context.Context) (runSnapshot, error) {
	resp, err := w.rc.Call(ctx, w.get, map[string]string{"id": w.id}, nil, nil)
	if err != nil {
		return runSnapshot{}, err
	}
	if resp.Status < 200 || resp.Status > 299 {
		return runSnapshot{}, w.rc.Emit(resp, "")
	}
	var inst struct {
		State string `json:"state"`
	}
	if err := json.Unmarshal(resp.Body, &inst); err != nil || inst.State == "" {
		return runSnapshot{}, &CLIError{Code: "INTERNAL", Message: fmt.Sprintf("GET /instances/%s returned no run state", w.id), Exit: ExitError}
	}
	return runSnapshot{body: resp.Body, state: inst.State}, nil
}

// finish prints the terminal snapshot as one arb.state line and maps it.
func (w *instanceWatch) finish(s runSnapshot) error {
	// The arb.state envelope is arb's own; only the server snapshot is filtered.
	if err := writeArbLine(w.rc.rawOut(), w.rc.Env, lineTypeState, w.rc.redactDocument(s.body)); err != nil {
		return err
	}
	return runOutcome(w.id, s.state)
}

// runOutcome: completed → success; failed or cancelled → exit 7.
func runOutcome(id, state string) error {
	if state == "completed" {
		return nil
	}
	return &CLIError{Code: "RUN_FAILED", Message: fmt.Sprintf("instance %s %s", id, state), Exit: ExitRunFailed}
}
