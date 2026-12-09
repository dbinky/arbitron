package restclient

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"nhooyr.io/websocket"
)

const wsTestToken = "sk-test-SYNTHETIC-0001"

func wsTestServer(t *testing.T, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv
}

func wsTestClient(t *testing.T, baseURL, token string) *Client {
	t.Helper()
	c, err := New(Config{BaseURL: baseURL, Token: token})
	require.NoError(t, err)
	return c
}

func wsTestCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func TestOpenInstanceStream_SendsPathTokenAndDecodesBareEvents(t *testing.T) {
	const id = "7f1c2a4e-0000-4000-8000-000000000001"
	frame := `{"type":"node.started","timestamp":"2026-12-04T12:00:00Z","data":{"nodeId":"n1"}}`
	srv := wsTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/instances/"+id+"/ws" || r.URL.RawQuery != "" {
			t.Errorf("upgrade target = %s?%s", r.URL.Path, r.URL.RawQuery)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer "+wsTestToken {
			t.Errorf("Authorization = %q, want the ARB_TOKEN bearer header", got)
		}
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Errorf("accept: %v", err)
			return
		}
		defer c.CloseNow()
		_ = c.Write(r.Context(), websocket.MessageText, []byte(frame))
		_ = c.Close(websocket.StatusNormalClosure, "instance reached terminal state")
	})

	s, err := wsTestClient(t, srv.URL, wsTestToken).OpenInstanceStream(wsTestCtx(t), id, false)
	require.NoError(t, err)
	defer s.Close()

	f, err := s.Next(wsTestCtx(t))
	require.NoError(t, err)
	assert.Equal(t, "node.started", f.Type)
	assert.Equal(t, "2026-12-04T12:00:00Z", f.Timestamp)
	assert.JSONEq(t, `{"nodeId":"n1"}`, string(f.Data))
	assert.Equal(t, frame, string(f.Raw), "Raw is the exact server bytes")
	assert.Empty(t, f.SourceInstanceID)
	assert.Empty(t, f.InstanceID)

	_, err = s.Next(wsTestCtx(t))
	assert.ErrorIs(t, err, ErrStreamClosed, "a status-1000 close is a normal end, not a drop")
}

func TestOpenInstanceStream_SubtreeQueryAndSourceInstanceID(t *testing.T) {
	const root = "7f1c2a4e-0000-4000-8000-0000000000aa"
	const child = "7f1c2a4e-0000-4000-8000-0000000000bb"
	srv := wsTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/instances/"+root+"/ws" || r.URL.Query().Get("subtree") != "1" {
			t.Errorf("upgrade target = %s?%s, want ?subtree=1", r.URL.Path, r.URL.RawQuery)
		}
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		_ = c.Write(r.Context(), websocket.MessageText,
			[]byte(`{"type":"instance.completed","timestamp":"2026-12-04T12:00:01Z","data":{},"sourceInstanceId":"`+child+`"}`))
		<-c.CloseRead(r.Context()).Done()
	})

	s, err := wsTestClient(t, srv.URL, "").OpenInstanceStream(wsTestCtx(t), root, true)
	require.NoError(t, err)
	defer s.Close()
	f, err := s.Next(wsTestCtx(t))
	require.NoError(t, err)
	assert.Equal(t, "instance.completed", f.Type)
	assert.Equal(t, child, f.SourceInstanceID, "subtree frames keep their source instance")
	assert.Empty(t, f.InstanceID)
}

func TestOpenSystemStream_DecodesInstanceIDAndSendsNoTokenWhenUnset(t *testing.T) {
	srv := wsTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/ws" || r.URL.RawQuery != "" {
			t.Errorf("upgrade target = %s?%s, want /api/v1/ws", r.URL.Path, r.URL.RawQuery)
		}
		if got := r.Header.Get("Authorization"); got != "" {
			t.Errorf("Authorization = %q, want none without a token", got)
		}
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		_ = c.Write(r.Context(), websocket.MessageText,
			[]byte(`{"instanceId":"i-1","type":"node.completed","timestamp":"2026-12-04T12:00:02Z","data":null}`))
		<-c.CloseRead(r.Context()).Done()
	})

	s, err := wsTestClient(t, srv.URL+"/", "").OpenSystemStream(wsTestCtx(t))
	require.NoError(t, err, "a trailing slash on the base URL must not double the path")
	defer s.Close()
	f, err := s.Next(wsTestCtx(t))
	require.NoError(t, err)
	assert.Equal(t, "i-1", f.InstanceID, "system frames keep their instance id")
	assert.Equal(t, "node.completed", f.Type)
	assert.Equal(t, "null", string(f.Data))
}

func TestOpenStream_UpgradeRefusalCarriesStatusAndEnvelope(t *testing.T) {
	for _, tc := range []struct {
		status int
		code   string
	}{
		{http.StatusNotFound, "NOT_FOUND"},
		{http.StatusForbidden, "FORBIDDEN"},
		{http.StatusUnauthorized, "UNAUTHORIZED"},
		{http.StatusServiceUnavailable, ""},
	} {
		t.Run(http.StatusText(tc.status), func(t *testing.T) {
			var requests atomic.Int32
			srv := wsTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
				requests.Add(1)
				if tc.code == "" {
					http.Error(w, "<html>proxy says no</html>", tc.status)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "refused", "code": tc.code})
			})

			_, err := wsTestClient(t, srv.URL, wsTestToken).OpenInstanceStream(wsTestCtx(t), "abc", false)
			var ue *UpgradeError
			require.ErrorAs(t, err, &ue)
			assert.Equal(t, tc.status, ue.Status, "status is authoritative")
			if tc.code == "" {
				assert.Nil(t, ue.Envelope, "a non-JSON body yields no envelope")
			} else {
				require.NotNil(t, ue.Envelope)
				assert.Equal(t, tc.code, ue.Envelope.Code)
				assert.Equal(t, "refused", ue.Envelope.Error)
			}
			assert.NotContains(t, err.Error(), wsTestToken)
			assert.EqualValues(t, 1, requests.Load(), "refused upgrades must not be retried")
		})
	}
}

func TestOpenStream_UnreachableNamesTheURLItTried(t *testing.T) {
	dead := httptest.NewServer(http.NotFoundHandler())
	base := dead.URL
	dead.Close()

	_, err := wsTestClient(t, base, wsTestToken).OpenInstanceStream(wsTestCtx(t), "abc", true)
	var ue *UnreachableError
	require.ErrorAs(t, err, &ue)
	assert.Equal(t, "ws"+strings.TrimPrefix(base, "http")+"/api/v1/instances/abc/ws?subtree=1", ue.URL)
	assert.NotContains(t, err.Error(), wsTestToken)
}

func TestOpenStream_PrivateCAIsTrustedOnlyWhenSupplied(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		_ = c.Write(r.Context(), websocket.MessageText,
			[]byte(`{"instanceId":"i-tls","type":"node.started","timestamp":"2026-12-04T12:00:03Z","data":{}}`))
		<-c.CloseRead(r.Context()).Done()
	}))
	t.Cleanup(srv.Close)
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})

	without, err := New(Config{BaseURL: srv.URL})
	require.NoError(t, err)
	_, err = without.OpenSystemStream(wsTestCtx(t))
	var ue *UnreachableError
	require.ErrorAs(t, err, &ue, "an untrusted certificate must fail: verification cannot be skipped")
	assert.True(t, strings.HasPrefix(ue.URL, "wss://"), "https base URLs dial wss, got %s", ue.URL)

	with, err := New(Config{BaseURL: srv.URL, CACertPEM: caPEM, Transport: http.DefaultTransport.(*http.Transport).Clone()})
	require.NoError(t, err)
	s, err := with.OpenSystemStream(wsTestCtx(t))
	require.NoError(t, err, "the extra CA that HTTP trusts is trusted by the websocket too")
	defer s.Close()
	require.Equal(t, with.http.Transport, with.ws.client.Transport, "HTTP and WS must consume the same validated transport")
	f, err := s.Next(wsTestCtx(t))
	require.NoError(t, err)
	assert.Equal(t, "i-tls", f.InstanceID)
}

func TestStream_AbruptDropIsNotErrStreamClosed(t *testing.T) {
	srv := wsTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		_ = c.CloseNow()
	})
	s, err := wsTestClient(t, srv.URL, "").OpenSystemStream(wsTestCtx(t))
	require.NoError(t, err)
	defer s.Close()
	_, err = s.Next(wsTestCtx(t))
	require.Error(t, err)
	assert.False(t, errors.Is(err, ErrStreamClosed), "a dropped connection must be distinguishable from a normal close")
}

func TestStream_ReadsFramesLargerThanTheLibraryDefault(t *testing.T) {
	big := strings.Repeat("x", 100*1024)
	srv := wsTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		_ = c.Write(r.Context(), websocket.MessageText,
			[]byte(`{"type":"interactive.history","timestamp":"2026-12-04T12:00:04Z","data":{"text":"`+big+`"}}`))
		<-c.CloseRead(r.Context()).Done()
	})
	s, err := wsTestClient(t, srv.URL, "").OpenInstanceStream(wsTestCtx(t), "abc", false)
	require.NoError(t, err)
	defer s.Close()
	f, err := s.Next(wsTestCtx(t))
	require.NoError(t, err)
	assert.Equal(t, "interactive.history", f.Type)
	assert.Greater(t, len(f.Raw), 100*1024)
}

// Decoder regressions use the public constructor and stream-opening path so
// malformed-frame handling cannot pass with the real dialer wiring absent.
func TestStream_RejectsMalformedEventEnvelopes(t *testing.T) {
	for _, payload := range []string{
		`null`, `{}`, `[]`, ``, `{"timestamp":"2026-12-04T12:00:00Z"}`,
		`{"type":"node.started"}`, `{"type":"","timestamp":"now"}`,
		`{"type":"node.started","timestamp":""}`, `{"type":12,"timestamp":"now"}`,
		`{"type":"node.started",`,
	} {
		t.Run(payload, func(t *testing.T) {
			s := wsDecoderStream(t, websocket.MessageText, payload)
			f, err := s.Next(wsTestCtx(t))
			require.Error(t, err, "invalid event must not become printable output")
			assert.Empty(t, f.Raw)
			assert.NotErrorIs(t, err, ErrStreamClosed)
		})
	}
}

func wsDecoderStream(t *testing.T, typ websocket.MessageType, payload string) *Stream {
	t.Helper()
	srv := wsTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Errorf("accept: %v", err)
			return
		}
		defer c.CloseNow()
		if err := c.Write(r.Context(), typ, []byte(payload)); err != nil {
			t.Errorf("write: %v", err)
			return
		}
		<-c.CloseRead(r.Context()).Done()
	})
	s, err := wsTestClient(t, srv.URL, "").OpenSystemStream(wsTestCtx(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestStream_OptionalDataAndAdditiveFields(t *testing.T) {
	payload := `{"type":"node.started","timestamp":"2026-12-04T12:00:00Z","future":{"keep":true}}`
	s := wsDecoderStream(t, websocket.MessageText, payload)
	f, err := s.Next(wsTestCtx(t))
	require.NoError(t, err)
	assert.Equal(t, "node.started", f.Type)
	assert.Equal(t, "2026-12-04T12:00:00Z", f.Timestamp)
	assert.Nil(t, f.Data, "data is optional")
	assert.Equal(t, payload, string(f.Raw), "unknown fields survive unchanged")
}

func TestStream_BinaryIsNotAnEventOrNormalClosure(t *testing.T) {
	s := wsDecoderStream(t, websocket.MessageBinary, `{"type":"node.started","timestamp":"now"}`)
	f, err := s.Next(wsTestCtx(t))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "binary frame")
	assert.NotErrorIs(t, err, ErrStreamClosed)
	assert.Empty(t, f.Raw)
}

type wsTrackingBody struct {
	io.Reader
	closed bool
}

func (b *wsTrackingBody) Close() error { b.closed = true; return nil }

func TestOpenStream_RefusedUpgradeClosesBody(t *testing.T) {
	for _, payload := range []string{`{"error":"refused","code":"FORBIDDEN"}`, `not JSON`} {
		body := &wsTrackingBody{Reader: strings.NewReader(payload)}
		err := upgradeError(&http.Response{StatusCode: http.StatusForbidden, Body: body})
		assert.True(t, body.closed, "refused HTTP body must be closed even on invalid JSON")
		assert.Equal(t, http.StatusForbidden, err.Status)
		if json.Valid([]byte(payload)) {
			require.NotNil(t, err.Envelope)
			assert.Equal(t, "FORBIDDEN", err.Envelope.Code)
		} else {
			assert.Nil(t, err.Envelope)
		}
	}
}

func TestStream_NextHonoursContextCancellation(t *testing.T) {
	srv := wsTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		<-c.CloseRead(r.Context()).Done()
	})
	s, err := wsTestClient(t, srv.URL, "").OpenSystemStream(wsTestCtx(t))
	require.NoError(t, err)
	defer s.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = s.Next(ctx)
	assert.ErrorIs(t, err, context.Canceled)
}

func TestOpenStream_DoesNotFollowRedirectsOrForwardTheToken(t *testing.T) {
	var targetHits atomic.Int32
	var targetAuth atomic.Value
	target := wsTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		targetAuth.Store(r.Header.Get("Authorization"))
		w.WriteHeader(http.StatusOK)
	})
	origin := wsTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+r.URL.Path, http.StatusTemporaryRedirect)
	})

	_, err := wsTestClient(t, origin.URL, wsTestToken).OpenSystemStream(wsTestCtx(t))
	var ue *UpgradeError
	require.ErrorAs(t, err, &ue)
	assert.Equal(t, http.StatusTemporaryRedirect, ue.Status)
	assert.EqualValues(t, 0, targetHits.Load(), "the redirect target must never be contacted")
	assert.Nil(t, targetAuth.Load())
}
