package arbcli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/arbitron/arbitron/adapter/restclient"
)

// ReconnectDelays are the waits before each reconnection attempt after a live
// stream drops: three attempts, increasing delays (design §3.4).
var ReconnectDelays = []time.Duration{1 * time.Second, 2 * time.Second, 4 * time.Second}

const (
	lineTypeState        = "arb.state"
	lineTypeReconnecting = "arb.reconnecting"
)

// arbLine is the envelope of lines arb writes itself; it matches the server's
// event envelope (type, timestamp, data).
type arbLine struct {
	Type      string          `json:"type"`
	Timestamp string          `json:"timestamp"`
	Data      json.RawMessage `json:"data"`
}

type reconnectData struct {
	Attempt     int   `json:"attempt"`
	MaxAttempts int   `json:"maxAttempts"`
	DelayMs     int64 `json:"delayMs"`
}

// streamOpener opens (or reopens) the stream a command follows.
type streamOpener func(ctx context.Context) (*restclient.Stream, error)

// streamEvent is one frame, or the error that ended the stream.
type streamEvent struct {
	frame restclient.Frame
	err   error
}

func writeArbLine(w io.Writer, env *Env, typ string, data []byte) error {
	var compact bytes.Buffer
	if err := json.Compact(&compact, data); err != nil {
		return &CLIError{Code: "INTERNAL", Message: "the server returned a body that is not JSON", Exit: ExitError}
	}
	b, err := json.Marshal(arbLine{Type: typ, Timestamp: compositeNow(env).Format(time.RFC3339), Data: compact.Bytes()})
	if err != nil {
		return err
	}
	return writeOutput(w, append(b, '\n'))
}

// writeFrameLine prints one server frame as one compact NDJSON line with the
// server's values unchanged (no decode/re-encode).
func writeFrameLine(w io.Writer, f restclient.Frame) error {
	var buf bytes.Buffer
	if err := json.Compact(&buf, f.Raw); err != nil {
		return &CLIError{Code: "INTERNAL", Message: "the server sent an event that is not JSON", Exit: ExitError}
	}
	buf.WriteByte('\n')
	return writeOutput(w, buf.Bytes())
}

// reconnectStream makes up to len(ReconnectDelays) attempts, writing an
// arb.reconnecting line to lines before each delay. An upgrade refused with
// 401/403/404 is classified by status and not retried; when every attempt
// fails it returns UNREACHABLE (exit 6) naming the server URL. A finished ctx
// returns ctx.Err() for stopError.
func reconnectStream(ctx context.Context, rc *RunContext, lines io.Writer, open streamOpener) (*restclient.Stream, error) {
	var last error
	for i, d := range ReconnectDelays {
		data, err := json.Marshal(reconnectData{Attempt: i + 1, MaxAttempts: len(ReconnectDelays), DelayMs: d.Milliseconds()})
		if err != nil {
			return nil, err
		}
		if err := writeArbLine(lines, rc.Env, lineTypeReconnecting, data); err != nil {
			return nil, err
		}
		if err := compositeSleep(ctx, rc.Env, d); err != nil {
			return nil, err
		}
		s, err := open(ctx)
		if err == nil {
			return s, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if refusal := upgradeRefusal(err); refusal != nil {
			return nil, refusal
		}
		last = err
	}
	return nil, &CLIError{
		Code:    "UNREACHABLE",
		Message: fmt.Sprintf("lost the event stream from %s; %d reconnection attempts failed (last error: %v)", rc.Server.URL, len(ReconnectDelays), last),
		Exit:    ExitUnavailable,
	}
}

func upgradeCLIError(ue *restclient.UpgradeError) *CLIError {
	code := "HTTP_ERROR"
	switch {
	case ue.Status == http.StatusUnauthorized:
		code = "UNAUTHORIZED"
	case ue.Status == http.StatusForbidden:
		code = "FORBIDDEN"
	case ue.Status == http.StatusNotFound:
		code = "NOT_FOUND"
	case ue.Status >= 500:
		code = "UNAVAILABLE"
	}
	msg := fmt.Sprintf("the server refused the event stream (HTTP %d)", ue.Status)
	if ue.Envelope != nil {
		if ue.Envelope.Code != "" {
			code = ue.Envelope.Code
		}
		if ue.Envelope.Error != "" {
			msg = ue.Envelope.Error
		}
	}
	exit := ExitForStatus(ue.Status)
	if ue.Status < 400 {
		exit = ExitUnavailable // a non-upgrading 1xx/2xx/3xx answer is a server/proxy failure
	}
	return &CLIError{Code: code, Message: msg, Status: ue.Status, Exit: exit}
}

// upgradeFailure classifies any refused upgrade by its status; other errors
// (unreachable, context) pass through.
func upgradeFailure(err error) error {
	var ue *restclient.UpgradeError
	if errors.As(err, &ue) {
		return upgradeCLIError(ue)
	}
	return err
}

// upgradeRefusal returns the classified error for 401/403/404, which are never
// retried as a dropped connection; nil otherwise.
func upgradeRefusal(err error) *CLIError {
	var ue *restclient.UpgradeError
	if errors.As(err, &ue) {
		switch ue.Status {
		case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
			return upgradeCLIError(ue)
		}
	}
	return nil
}

// pumpFrames reads s on a goroutine so frames keep buffering while the caller
// reads snapshots. stop cancels the reader and closes the stream; it is safe
// to call more than once.
func pumpFrames(ctx context.Context, s *restclient.Stream) (<-chan streamEvent, func()) {
	pctx, cancel := context.WithCancel(ctx)
	ch := make(chan streamEvent, 64)
	go func() {
		for {
			f, err := s.Next(pctx)
			select {
			case ch <- streamEvent{frame: f, err: err}:
			case <-pctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	var once sync.Once
	return ch, func() {
		once.Do(func() {
			cancel()
			_ = s.Close()
		})
	}
}

// transientReadError reports failures worth retrying on the next reconcile:
// an unreachable server or a 5xx.
func transientReadError(err error) bool {
	var ue *restclient.UnreachableError
	if errors.As(err, &ue) {
		return true
	}
	var ce *CLIError
	return errors.As(err, &ce) && ce.Exit == ExitUnavailable
}

func isTerminalRunState(state string) bool {
	return state == "completed" || state == "failed" || state == "cancelled"
}

// terminalFrameState recognises the run-ending frames the server sends:
// instance.completed/failed/cancelled and a terminal state_changed (data is a
// state string or {"state": …}).
func terminalFrameState(f restclient.Frame) (string, bool) {
	switch f.Type {
	case "instance.completed":
		return "completed", true
	case "instance.failed":
		return "failed", true
	case "instance.cancelled":
		return "cancelled", true
	case "state_changed":
		st := frameDataState(f.Data)
		return st, isTerminalRunState(st)
	}
	return "", false
}

func frameDataState(data json.RawMessage) string {
	var s string
	if json.Unmarshal(data, &s) == nil {
		return s
	}
	var m struct {
		State string `json:"state"`
	}
	if json.Unmarshal(data, &m) == nil {
		return m.State
	}
	return ""
}
