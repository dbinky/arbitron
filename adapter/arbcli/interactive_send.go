package arbcli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/adapter/apiparity"
	"github.com/arbitron/arbitron/adapter/restclient"
)

// turnPollInterval bounds how long a waiting send goes without re-reading its
// turn when no live event wakes it (a missed event never hangs it).
var turnPollInterval = time.Second

const interactiveSendUsage = "usage: arb interactive send <id> <message> | arb interactive send <id> --file <path|-> [--no-wait] [--timeout <duration>]"

func interactiveSendCommand() Command {
	return Command{
		Path:   []string{"interactive", "send"},
		Tool:   "interactive_send_message",
		Marker: MarkerComposite,
		Short:  "Send a message to a waiting interactive step and print the completed turn (--no-wait prints the 202 receipt)",
		Args: []Arg{
			{Name: "instanceId", Type: "string", Required: true, Description: "Instance UUID", Source: SourcePositional, Dest: DestPath, DestName: "id"},
			{Name: "content", Type: "string", Required: true, Description: "User message content: the second positional argument, or --file <path> (--file - reads stdin)", Source: SourceContent, Flag: "file", Dest: DestBody, DestName: "content"},
			{Name: "noWait", Type: "boolean", Description: "Return right after the server accepts the message (prints the 202 receipt, opens no websocket)", Source: SourceFlag, Flag: "no-wait", Dest: DestNone},
			{Name: "timeout", Type: "string", Description: "Stop waiting after this duration (for example 2m) with exit 8; the turn keeps running on the server", Source: SourceFlag, Flag: "timeout", Dest: DestNone},
		},
		Run: runInteractiveSend,
	}
}

type interactiveSend struct {
	rc     *RunContext
	id     string
	turnID string
	result apiparity.Binding
	get    apiparity.Binding
}

func runInteractiveSend(ctx context.Context, rc *RunContext, _ []string) error {
	a, err := parseCommandArgs(rc.Env.Args, []string{"interactive", "send"},
		flagSpec{Values: []string{"file", "timeout"}, Bools: []string{"no-wait"}})
	if err != nil {
		return err
	}
	id, content, err := interactiveSendInput(rc, a)
	if err != nil {
		return err
	}
	timeout, err := parseTimeoutFlag(a.Values)
	if err != nil {
		return err
	}
	accept, err := compositeBinding("interactive_send_message", "accept")
	if err != nil {
		return err
	}
	result, err := compositeBinding("interactive_send_message", "result")
	if err != nil {
		return err
	}
	get, err := compositeBinding("instance_get", "")
	if err != nil {
		return err
	}
	body, err := json.Marshal(map[string]string{"content": content})
	if err != nil {
		return err
	}

	ctx, cancel := watchContext(ctx, rc.Env, timeout)
	defer cancel()
	if err := compositeSession(ctx, rc, a); err != nil {
		return stopError(ctx, err, false)
	}
	path := map[string]string{"id": id}

	if a.Bools["no-wait"] {
		resp, err := rc.Call(ctx, accept, path, nil, body)
		if err != nil {
			return stopError(ctx, err, false)
		}
		if resp.Status >= 200 && resp.Status <= 299 {
			if _, err := interactiveReceipt(resp, id); err != nil {
				return err
			}
		}
		return rc.Emit(resp, "")
	}

	// Open the socket first so wake-ups for this turn are not missed; it is
	// only a latency optimisation — the turn result is the source of truth.
	stream, err := rc.Client.OpenInstanceStream(ctx, id, false)
	if err != nil {
		return stopError(ctx, upgradeFailure(err), false)
	}
	resp, err := rc.Call(ctx, accept, path, nil, body)
	if err != nil {
		_ = stream.Close()
		return stopError(ctx, err, false) // never reposted: acceptance may already have happened
	}
	if resp.Status < 200 || resp.Status > 299 {
		_ = stream.Close()
		return rc.Emit(resp, "") // 404 → 3, 403 → 4, 409 → 5
	}
	receipt, err := interactiveReceipt(resp, id)
	if err != nil {
		_ = stream.Close()
		return err
	}
	s := &interactiveSend{rc: rc, id: id, turnID: receipt.TurnID, result: result, get: get}
	return s.wait(ctx, stream)
}

// interactiveReceipt applies the same acceptance contract in both send modes.
func interactiveReceipt(resp *restclient.Response, id string) (apidto.InteractiveTurnReceipt, error) {
	var receipt apidto.InteractiveTurnReceipt
	if err := json.Unmarshal(resp.Body, &receipt); err != nil || resp.Status != 202 || !receipt.Accepted || receipt.InstanceID != id || receipt.TurnID == "" {
		return receipt, &CLIError{Code: "INTERNAL", Message: "the server returned an invalid acceptance receipt", Exit: ExitError}
	}
	return receipt, nil
}

// interactiveSendInput validates the id and reads the message from the second
// positional or --file (path or "-" for stdin), before any request.
func interactiveSendInput(rc *RunContext, a commandArgs) (string, string, error) {
	file, hasFile := a.Values["file"]
	var content string
	switch {
	case len(a.Positionals) == 2 && !hasFile:
		content = a.Positionals[1]
	case len(a.Positionals) == 1 && hasFile:
		var b []byte
		var err error
		if file == "-" {
			b, err = io.ReadAll(rc.Env.Stdin)
		} else {
			b, err = os.ReadFile(file)
		}
		if err != nil {
			return "", "", compositeUsage(fmt.Sprintf("cannot read --file %s: %v", file, err))
		}
		content = string(b)
	default:
		return "", "", compositeUsage(interactiveSendUsage)
	}
	if strings.TrimSpace(a.Positionals[0]) == "" {
		return "", "", compositeUsage(interactiveSendUsage)
	}
	if !utf8.ValidString(content) {
		return "", "", compositeUsage("the message is not valid UTF-8")
	}
	if strings.TrimSpace(content) == "" {
		return "", "", compositeUsage("the message is empty")
	}
	return a.Positionals[0], content, nil
}

func (s *interactiveSend) open(ctx context.Context) (*restclient.Stream, error) {
	return s.rc.Client.OpenInstanceStream(ctx, s.id, false)
}

// wait reads the accepted turn immediately, then again on each relevant live
// event and on every poll tick, until it is final. A run-terminal signal is
// interpreted only after re-reading the turn, so a recorded result wins.
func (s *interactiveSend) wait(ctx context.Context, stream *restclient.Stream) error {
	events, stop := pumpFrames(ctx, stream)
	defer func() { stop() }()
	poll := time.NewTicker(turnPollInterval)
	defer poll.Stop()
	checkRun := false
	for {
		if done, err := s.readTurn(ctx); done {
			return stopError(ctx, err, false)
		}
		if checkRun {
			if done, err := s.runEnded(ctx); done {
				return stopError(ctx, err, false)
			}
			checkRun = false
		}
	wake:
		for {
			select {
			case <-ctx.Done():
				return stopError(ctx, ctx.Err(), false)
			case <-poll.C:
				checkRun = true
				break wake
			case ev := <-events:
				if ev.err == nil {
					if s.ignored(ev.frame) {
						continue
					}
					if _, end := terminalFrameState(ev.frame); end {
						checkRun = true
					}
					break wake
				}
				if ctx.Err() != nil {
					return stopError(ctx, ctx.Err(), false)
				}
				stop()
				// The per-instance stream closes once the run ends: settle the
				// turn and the run before treating the close as a drop.
				if done, err := s.readTurn(ctx); done {
					return stopError(ctx, err, false)
				}
				if done, err := s.runEnded(ctx); done {
					return stopError(ctx, err, false)
				}
				next, done, err := s.reconnect(ctx, poll.C)
				if done || err != nil {
					return stopError(ctx, err, false)
				}
				events, stop = pumpFrames(ctx, next)
				break wake // re-read the same turn after the gap
			}
		}
	}
}

// reconnect keeps the durable result and run-state polls live while the shared
// reconnect policy sleeps or dials. Join its worker before returning so it
// cannot write diagnostics or leave an unused socket after the command exits.
func (s *interactiveSend) reconnect(ctx context.Context, poll <-chan time.Time) (*restclient.Stream, bool, error) {
	reconnectCtx, cancel := context.WithCancel(ctx)
	finished := make(chan struct{})
	var next *restclient.Stream
	var reconnectErr error
	go func() {
		defer close(finished)
		next, reconnectErr = reconnectStream(reconnectCtx, s.rc, s.rc.rawErr(), s.open)
	}()
	transferred := false
	defer func() {
		cancel()
		<-finished
		if next != nil && !transferred {
			_ = next.Close()
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return nil, true, ctx.Err()
		case <-finished:
			transferred = reconnectErr == nil
			return next, false, reconnectErr
		case <-poll:
			if done, err := s.readTurn(ctx); done {
				return nil, true, err
			}
			if done, err := s.runEnded(ctx); done {
				return nil, true, err
			}
		}
	}
}

// ignored drops frames that cannot concern this turn: token streaming and
// frames that name a different turnId.
func (s *interactiveSend) ignored(f restclient.Frame) bool {
	if f.Type == "interactive.token" {
		return true
	}
	var d struct {
		TurnID string `json:"turnId"`
	}
	return json.Unmarshal(f.Data, &d) == nil && d.TurnID != "" && d.TurnID != s.turnID
}

// readTurn reads the accepted turn by turnId. done is true for a final
// answer: completed (printed; nil error) or failed (coded error), or a read
// error.
func (s *interactiveSend) readTurn(ctx context.Context) (bool, error) {
	resp, err := s.rc.Call(ctx, s.result, map[string]string{"id": s.id, "turnId": s.turnID}, nil, nil)
	if err != nil {
		return true, err
	}
	if resp.Status < 200 || resp.Status > 299 {
		return true, s.rc.Emit(resp, "")
	}
	var turn apidto.InteractiveTurnResult
	if err := json.Unmarshal(resp.Body, &turn); err != nil {
		return true, &CLIError{Code: "INTERNAL", Message: "the turn result is not valid JSON", Exit: ExitError}
	}
	if turn.TurnID != s.turnID || turn.InstanceID != s.id || turn.NodeID == "" {
		return true, &CLIError{Code: "INTERNAL", Message: fmt.Sprintf("asked for turn %s, the server returned turn %s", s.turnID, turn.TurnID), Exit: ExitError}
	}
	switch turn.Status {
	case "pending":
		return false, nil
	case "completed":
		if turn.Reply == nil && !turn.SessionCompleted {
			return true, &CLIError{Code: "INTERNAL", Message: "the completed turn has neither a reply nor session completion", Exit: ExitError}
		}
		return true, s.rc.Emit(resp, "")
	case "failed":
		return true, turnFailure(turn)
	}
	return true, &CLIError{Code: "INTERNAL", Message: fmt.Sprintf("turn %s has unknown status %q", s.turnID, turn.Status), Exit: ExitError}
}

// runEnded reports whether the run ended before the turn did. A result
// recorded before the run transition wins; otherwise the run end is exit 7.
func (s *interactiveSend) runEnded(ctx context.Context) (bool, error) {
	resp, err := s.rc.Call(ctx, s.get, map[string]string{"id": s.id}, nil, nil)
	if err != nil {
		return true, err
	}
	if resp.Status < 200 || resp.Status > 299 {
		return true, s.rc.Emit(resp, "")
	}
	var inst struct {
		State string `json:"state"`
	}
	if err := json.Unmarshal(resp.Body, &inst); err != nil || inst.State == "" {
		return true, &CLIError{Code: "INTERNAL", Message: fmt.Sprintf("GET /instances/%s returned no run state", s.id), Exit: ExitError}
	}
	if !isTerminalRunState(inst.State) {
		return false, nil
	}
	if done, err := s.readTurn(ctx); done {
		return true, err
	}
	return true, &CLIError{
		Code:    "RUN_FAILED",
		Message: fmt.Sprintf("instance %s reached %s before turn %s completed", s.id, inst.State, s.turnID),
		Exit:    ExitRunFailed,
	}
}

// turnFailure maps a recorded failure by its stored status (apimap-style:
// 4xx keep their meaning, UPSTREAM_ERROR/5xx → 6). A missing status is 500.
func turnFailure(t apidto.InteractiveTurnResult) error {
	code, msg, status := "INTERNAL_ERROR", "the turn failed", 500
	if t.Error != nil {
		if t.Error.Code != "" {
			code = t.Error.Code
		}
		if t.Error.Message != "" {
			msg = t.Error.Message
		}
		if t.Error.Status != 0 {
			status = t.Error.Status
		}
	}
	return &CLIError{Code: code, Message: msg, Status: status, Exit: ExitForStatus(status)}
}
