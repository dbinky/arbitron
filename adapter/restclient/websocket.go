package restclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"nhooyr.io/websocket"
)

// ErrStreamClosed is returned by Stream.Next when the server closed the
// stream normally (websocket status 1000). Any other end is a dropped stream.
var ErrStreamClosed = errors.New("restclient: stream closed by the server")

// streamReadLimit bounds one inbound frame. The library default (32 KiB) is
// smaller than an interactive.history frame for a long conversation.
const streamReadLimit = 16 << 20

// Frame is one decoded event envelope. Raw holds the exact bytes the server
// sent. The decoded fields keep bare, subtree and system envelopes distinct.
type Frame struct {
	Raw              json.RawMessage
	Type             string
	Timestamp        string
	SourceInstanceID string
	InstanceID       string
	Data             json.RawMessage
}

// UpgradeError reports an HTTP response that refused the websocket upgrade.
// Status is authoritative; Envelope is the flat REST error body, when present.
type UpgradeError struct {
	Status   int
	Envelope *ErrorEnvelope
}

func (e *UpgradeError) Error() string {
	return fmt.Sprintf("restclient: websocket upgrade refused: HTTP %d", e.Status)
}

// Stream is one open event stream. It never reconnects; commands own that.
type Stream struct {
	conn      *websocket.Conn
	url       string
	closeOnce sync.Once
	closeErr  error
}

// wsDialer carries the HTTP client's server, trust and token settings over to
// websocket dials.
type wsDialer struct {
	base   string // ws:// or wss:// URL ending in /api/v1
	client *http.Client
	token  string
}

func newWSDialer(base string, transport http.RoundTripper, token string) *wsDialer {
	// New supplies its normalized root and already-validated TLS transport.
	base += APIPrefix
	if strings.HasPrefix(base, "https://") {
		base = "wss://" + strings.TrimPrefix(base, "https://")
	} else {
		base = "ws://" + strings.TrimPrefix(base, "http://")
	}
	// Stream lifetime is bounded by context, not http.Client.Timeout.
	return &wsDialer{base: base, client: &http.Client{Transport: transport, CheckRedirect: noRedirect}, token: token}
}

// OpenInstanceStream opens GET /api/v1/instances/{id}/ws, with ?subtree=1
// when subtree is set.
func (c *Client) OpenInstanceStream(ctx context.Context, id string, subtree bool) (*Stream, error) {
	path := "/instances/" + url.PathEscape(id) + "/ws"
	if subtree {
		path += "?subtree=1"
	}
	return c.openStream(ctx, path)
}

// OpenSystemStream opens GET /api/v1/ws.
func (c *Client) OpenSystemStream(ctx context.Context) (*Stream, error) {
	return c.openStream(ctx, "/ws")
}

func (c *Client) openStream(ctx context.Context, path string) (*Stream, error) {
	if c.ws == nil {
		return nil, errors.New("restclient: client was not built by New")
	}
	target := c.ws.base + path
	header := http.Header{}
	if c.ws.token != "" {
		header.Set("Authorization", "Bearer "+c.ws.token)
	}
	conn, resp, err := websocket.Dial(ctx, target, &websocket.DialOptions{HTTPClient: c.ws.client, HTTPHeader: header})
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if resp != nil && resp.StatusCode != http.StatusSwitchingProtocols {
			return nil, upgradeError(resp)
		}
		return nil, &UnreachableError{URL: target, Err: err}
	}
	conn.SetReadLimit(streamReadLimit)
	return &Stream{conn: conn, url: target}, nil
}

func upgradeError(resp *http.Response) *UpgradeError {
	ue := &UpgradeError{Status: resp.StatusCode}
	if resp.Body == nil {
		return ue
	}
	defer resp.Body.Close()
	// Dial already limits refused-upgrade bodies to 1 KiB. Keep that bound
	// here too when decoding a response supplied directly.
	const maxUpgradeBody = 1024
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxUpgradeBody))
	ue.Envelope = decodeEnvelope(body)
	return ue
}

// Next reads one frame. A normal server close returns ErrStreamClosed; a
// cancelled ctx returns ctx.Err(); anything else is a dropped/invalid stream.
func (s *Stream) Next(ctx context.Context) (Frame, error) {
	typ, data, err := s.conn.Read(ctx)
	if err != nil {
		if websocket.CloseStatus(err) == websocket.StatusNormalClosure {
			return Frame{}, ErrStreamClosed
		}
		if ctx.Err() != nil {
			return Frame{}, ctx.Err()
		}
		return Frame{}, fmt.Errorf("restclient: stream %s dropped: %w", s.url, err)
	}
	if typ != websocket.MessageText {
		return Frame{}, fmt.Errorf("restclient: stream %s sent a binary frame", s.url)
	}
	var env struct {
		Type             string          `json:"type"`
		Timestamp        string          `json:"timestamp"`
		SourceInstanceID string          `json:"sourceInstanceId"`
		InstanceID       string          `json:"instanceId"`
		Data             json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(data, &env); err != nil {
		return Frame{}, fmt.Errorf("restclient: stream %s sent a malformed frame: %w", s.url, err)
	}
	if env.Type == "" || env.Timestamp == "" {
		return Frame{}, fmt.Errorf("restclient: stream %s sent an incomplete event envelope", s.url)
	}
	return Frame{
		Raw:              append(json.RawMessage(nil), data...),
		Type:             env.Type,
		Timestamp:        env.Timestamp,
		SourceInstanceID: env.SourceInstanceID,
		InstanceID:       env.InstanceID,
		Data:             env.Data,
	}, nil
}

// Close ends the stream with a normal closure. It is safe to call twice.
func (s *Stream) Close() error {
	s.closeOnce.Do(func() {
		s.closeErr = s.conn.Close(websocket.StatusNormalClosure, "")
	})
	return s.closeErr
}
