package arbcli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInteractiveSend_InvalidReceipt(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"null", 202, `null`},
		{"empty object", 202, `{}`},
		{"not accepted", 202, strings.Replace(p4Receipt, `true`, `false`, 1)},
		{"missing accepted", 202, strings.Replace(p4Receipt, `"accepted":true,`, ``, 1)},
		{"wrong instance", 202, strings.Replace(p4Receipt, p4RootID, p4ChildID, 1)},
		{"missing instance", 202, `{"accepted":true,"turnId":"turn-1"}`},
		{"missing turn", 202, `{"accepted":true,"instanceId":"` + p4RootID + `"}`},
		{"empty turn", 202, strings.Replace(p4Receipt, p4TurnID, ``, 1)},
		{"malformed", 202, `{"accepted":`},
		{"trailing JSON", 202, p4Receipt + `{}`},
		{"OK instead of accepted", 200, p4Receipt},
		{"created instead of accepted", 201, p4Receipt},
		{"no content", 204, ``},
	} {
		for _, noWait := range []bool{false, true} {
			mode := "wait"
			if noWait {
				mode = "no-wait"
			}
			t.Run(tc.name+"/"+mode, func(t *testing.T) {
				srv := newP4Server(t)
				srv.handle("GET "+p4WSPath(p4RootID), p4ServeFrames(t))
				srv.handle("POST "+p4MessagesPath, p4AcceptMessage(t, "my answer", tc.status, tc.body))
				// A mistaken acceptance must finish promptly and be observable as
				// a forbidden result read, rather than hang on an unhandled route.
				srv.handle("GET "+p4TurnPath(p4TurnID), p4Sequence(p4Completed))
				args := []string{"interactive", "send", p4RootID, "my answer"}
				if noWait {
					args = append(args, "--no-wait")
				}
				res := p4Run(t, srv.URL, p4Opts{}, args...)
				require.Equal(t, ExitError, res.Code, "stderr: %s", res.Stderr)
				assert.Equal(t, "INTERNAL", p4ErrorEnvelope(t, res.Stderr).Code)
				assert.Empty(t, res.Stdout)
				p4AssertNoCancellation(t, srv)
				for _, req := range srv.requests() {
					assert.NotContains(t, req.Path, "/interact/turns/", "invalid receipt must not query any result")
				}
				if noWait {
					assert.Zero(t, srv.count("WS "+p4WSPath(p4RootID)))
				}
			})
		}
	}
}

func TestInteractiveSend_InvalidResult(t *testing.T) {
	without := func(key string) string {
		var obj map[string]json.RawMessage
		require.NoError(t, json.Unmarshal([]byte(p4Completed), &obj))
		delete(obj, key)
		b, err := json.Marshal(obj)
		require.NoError(t, err)
		return string(b)
	}
	for name, body := range map[string]string{
		"null":                            `null`,
		"empty":                           `{}`,
		"malformed":                       `{"turnId":`,
		"missing instance":                without("instanceId"),
		"wrong instance":                  strings.Replace(p4Completed, p4RootID, p4ChildID, 1),
		"missing turn":                    without("turnId"),
		"wrong turn":                      strings.Replace(p4Completed, p4TurnID, "turn-other", 1),
		"missing node":                    without("nodeId"),
		"empty node":                      strings.Replace(p4Completed, `"nodeId":"talk"`, `"nodeId":""`, 1),
		"missing status":                  without("status"),
		"empty status":                    strings.Replace(p4Completed, `"status":"completed"`, `"status":""`, 1),
		"unknown status":                  strings.Replace(p4Completed, `"status":"completed"`, `"status":"mystery"`, 1),
		"missing reply and no completion": without("reply"),
		"null reply and no completion":    strings.Replace(p4Completed, `"reply":"Hello back"`, `"reply":null`, 1),
		"trailing JSON":                   p4Completed + `{}`,
	} {
		t.Run(name, func(t *testing.T) {
			srv := newP4InteractiveServer(t, p4ServeFrames(t), p4Sequence(body))
			res := p4Run(t, srv.URL, p4Opts{}, "interactive", "send", p4RootID, "my answer")
			require.Equal(t, ExitError, res.Code, "stderr: %s", res.Stderr)
			assert.Equal(t, "INTERNAL", p4ErrorEnvelope(t, res.Stderr).Code)
			assert.Empty(t, res.Stdout)
			assert.Equal(t, 1, srv.count("GET "+p4TurnPath(p4TurnID)))
			p4AssertNoCancellation(t, srv)
		})
	}
}

func TestInteractiveSend_ValidCompletedShapes(t *testing.T) {
	for name, body := range map[string]string{
		"empty reply pointer":              strings.Replace(p4Completed, `"reply":"Hello back"`, `"reply":""`, 1),
		"session completion without reply": strings.Replace(p4Turn("completed", `,"output":{"summary":"done"}`), `"sessionCompleted":false`, `"sessionCompleted":true`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			srv := newP4InteractiveServer(t, p4ServeFrames(t), p4Sequence(body))
			res := p4Run(t, srv.URL, p4Opts{}, "interactive", "send", p4RootID, "my answer")
			require.Equal(t, ExitOK, res.Code, "stderr: %s", res.Stderr)
			assert.Equal(t, p4Compact(t, body)+"\n", res.Stdout)
			assert.Equal(t, 1, srv.count("GET "+p4TurnPath(p4TurnID)))
			p4AssertNoCancellation(t, srv)
		})
	}
}

func TestInteractiveSend_InvalidRunState(t *testing.T) {
	p4WithPoll(t, time.Hour)
	for name, body := range map[string]string{
		"null": `null`, "empty body": ``, "missing state": `{}`, "empty state": `{"state":""}`,
	} {
		t.Run(name, func(t *testing.T) {
			srv := newP4Server(t)
			srv.handle("GET "+p4WSPath(p4RootID), p4ServeFrames(t, p4Event("instance.failed", `{}`)))
			srv.handle("POST "+p4MessagesPath, p4AcceptMessage(t, "my answer", 202, p4Receipt))
			srv.handle("GET "+p4TurnPath(p4TurnID), p4Sequence(p4Pending))
			srv.handle("GET "+p4InstPath(p4RootID), p4Sequence(body))
			res := p4Run(t, srv.URL, p4Opts{}, "interactive", "send", p4RootID, "my answer", "--timeout", "500ms")
			require.Equal(t, ExitError, res.Code, "invalid state must fail, not wait for timeout; stderr: %s", res.Stderr)
			assert.Equal(t, "INTERNAL", p4ErrorEnvelope(t, res.Stderr).Code)
			assert.Empty(t, res.Stdout)
			assert.Equal(t, 1, srv.count("GET "+p4InstPath(p4RootID)))
			p4AssertNoCancellation(t, srv)
		})
	}
}

func TestInteractiveSend_InvalidUTF8SendsNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "invalid.txt")
	invalid := string([]byte{'h', 'i', 0xff})
	require.NoError(t, os.WriteFile(path, []byte(invalid), 0o600))
	for _, source := range []struct{ name, path string }{{"file", path}, {"stdin", "-"}} {
		for _, noWait := range []bool{false, true} {
			mode := "wait"
			if noWait {
				mode = "no-wait"
			}
			t.Run(source.name+"/"+mode, func(t *testing.T) {
				srv := newP4InteractiveServer(t, p4ServeFrames(t), p4Sequence(p4Completed))
				args := []string{"interactive", "send", p4RootID, "--file", source.path}
				if noWait {
					args = append(args, "--no-wait")
				}
				res := p4Run(t, srv.URL, p4Opts{Stdin: invalid}, args...)
				require.Equal(t, ExitUsage, res.Code, "stderr: %s", res.Stderr)
				assert.Equal(t, "USAGE", p4ErrorEnvelope(t, res.Stderr).Code)
				assert.Empty(t, res.Stdout)
				assert.Empty(t, srv.requests(), "invalid UTF-8 rejected even before handshake")
			})
		}
	}
}
