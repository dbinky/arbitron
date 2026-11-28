package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/arbitron/arbitron/adapter/runneragent/config"
	"github.com/arbitron/arbitron/adapter/runneragent/wsclient"
	"github.com/arbitron/arbitron/adapter/runnerproto"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/arbitron/arbitron/domain/runner"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"nhooyr.io/websocket"
)

func TestBuildAgent_CodexSessionOptInReachesInventoryResumeAndCheckpoint(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(strconv.FormatBool(enabled), func(t *testing.T) {
			t.Setenv("PATH", "/usr/bin:/bin")
			t.Setenv(codexInteractiveEnv, strconv.FormatBool(enabled))
			jobID, sid := uuid.NewString(), uuid.NewString()
			var workDir string
			completed := make(chan runnerproto.Result, 1)
			uploaded := make(chan []byte, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/v1/runners/transfers/sessions/"+jobID {
					assert.Equal(t, http.MethodPut, r.Method)
					assert.Equal(t, "Runner "+testRunnerKey, r.Header.Get("Authorization"))
					assert.Equal(t, "codex-parent-token", r.Header.Get("X-Arbitron-Transfer"))
					data, err := io.ReadAll(r.Body)
					require.NoError(t, err)
					assert.Equal(t, engine.BundleChecksum(data), r.Header.Get(runnerproto.SessionChecksumHeader))
					uploaded <- data
					w.WriteHeader(http.StatusNoContent)
					return
				}
				if r.URL.Path != wsclient.ConnectPath {
					http.NotFound(w, r)
					return
				}
				c, err := websocket.Accept(w, r, nil)
				if err != nil {
					return
				}
				defer c.CloseNow()
				send := func(e runnerproto.Envelope, err error) {
					require.NoError(t, err)
					data, err := runnerproto.Encode(e)
					require.NoError(t, err)
					require.NoError(t, c.Write(r.Context(), websocket.MessageText, data))
				}
				send(runnerproto.NewEnvelope(runnerproto.KindChallenge, runnerproto.Challenge{KeyID: uuid.NewString(), Nonce: base64.StdEncoding.EncodeToString(make([]byte, 32))}))
				for {
					_, data, err := c.Read(r.Context())
					if err != nil {
						return
					}
					e, err := runnerproto.Decode(data)
					require.NoError(t, err)
					switch e.Kind {
					case runnerproto.KindHello:
						var h runnerproto.Hello
						require.NoError(t, runnerproto.DecodePayload(e, &h))
						foundSource, stream := false, false
						for _, s := range h.Sources {
							if s.Kind != "openai_subscription" {
								continue
							}
							foundSource = true
							for _, cap := range s.Capabilities {
								if cap.Op == "stream" && cap.Backend == "codex" {
									stream = true
									assert.Contains(t, cap.Models, "gpt-6.1-sol")
								}
							}
						}
						assert.True(t, foundSource, "configured Codex discovery must feed hello")
						assert.Equal(t, enabled, stream, "opt-in controls the existing source, not a second source")
						send(runnerproto.NewEnvelope(runnerproto.KindAdmitted, runnerproto.Admitted{RunnerID: "mac-test", ProtocolVersion: runnerproto.ProtocolVersion, HeartbeatSeconds: 1}))
						fp, err := runner.EndpointFingerprint(provider.ResolvedBinding{Provider: "claude-cli", Backend: "codex"})
						require.NoError(t, err)
						send(runnerproto.NewJobEnvelope(runnerproto.KindDispatch, jobID, 1, 0, runnerproto.Dispatch{Op: "stream", LeaseUntil: time.Now().Add(time.Minute), Chat: &runnerproto.WireChat{
							Model: "gpt-6.1-sol", Prompt: "continue codex-root", SessionID: sid, WorkDir: workDir, Stream: true, ProfileKind: "agent", Backend: "codex", Provider: "claude-cli", EndpointFingerprint: fp, CredentialKind: "openai_subscription", RequireExecutedModel: true, NativeCheckpoint: true, SessionExportToken: "codex-parent-token",
						}}))
					case runnerproto.KindReject:
						assert.False(t, enabled, "opted-in source must accept its native stream")
						assert.Contains(t, string(e.Payload), "capability_not_advertised")
						completed <- runnerproto.Result{}
						_, _, _ = c.Read(r.Context())
						return
					case runnerproto.KindResult:
						var result runnerproto.Result
						require.NoError(t, runnerproto.DecodePayload(e, &result))
						completed <- result
						send(runnerproto.NewJobEnvelope(runnerproto.KindAck, jobID, 1, 0, runnerproto.Ack{Result: true}))
						_, _, _ = c.Read(r.Context())
						return
					}
				}
			}))
			defer srv.Close()
			d := newNativeRunnerDir(t, srv.URL, "")
			cfg, err := config.Load(d.cfgPath)
			require.NoError(t, err)
			workDir = filepath.Join(cfg.WorkspaceRoot, "instances", uuid.NewString())
			rolloutDir := filepath.Join(d.codexHome, "sessions", "2026", "11", "28")
			require.NoError(t, os.MkdirAll(rolloutDir, 0700))
			rollout := filepath.Join(rolloutDir, "rollout-2026-11-28T00-00-00-"+sid+".jsonl")
			seed := fmt.Sprintf("{\"type\":\"session_meta\",\"payload\":{\"id\":%q,\"cwd\":%q}}\n{\"type\":\"turn_context\",\"payload\":{\"turn_id\":\"prior\",\"model\":\"gpt-6.1-sol\"}}\n", sid, workDir)
			require.NoError(t, os.WriteFile(rollout, []byte(seed), 0600))
			script, err := os.ReadFile(d.codexBin)
			require.NoError(t, err)
			resume := fmt.Sprintf(`
[ "$1" = exec ] && [ "$2" = resume ] && [ "$3" = %q ] || exit 51
[ "$PWD" = %q ] || exit 52
case " $* " in *' -m gpt-6.1-sol '*) ;; *) exit 53 ;; esac
prompt=$(cat)
[ "$prompt" = 'continue codex-root' ] || exit 54
printf '%%s\n' "$prompt" > codex-turn.txt
printf '%%s\n' '{"type":"turn_context","payload":{"turn_id":"resumed","model":"gpt-6.1-sol"}}' '{"type":"event_msg","payload":{"type":"task_complete","last_agent_message":"continued codex-root"}}' >> %q
echo '{"type":"thread.started","thread_id":"%s"}'
echo '{"type":"item.completed","item":{"type":"agent_message","text":"continued codex-root"}}'
echo '{"type":"turn.completed","usage":{"input_tokens":1,"output_tokens":1}}'
`, sid, workDir, rollout, sid)
			require.NoError(t, os.WriteFile(d.codexBin, []byte(strings.TrimSuffix(string(script), "exit 2\n")+resume), 0700))
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			a, err := buildAgent(ctx, cfg, slog.New(slog.DiscardHandler))
			require.NoError(t, err)
			stopped := make(chan error, 1)
			go func() { stopped <- a.Run(ctx) }()
			defer func() { cancel(); <-stopped }()
			select {
			case result := <-completed:
				if !enabled {
					assert.False(t, result.OK)
					_, err := os.Stat(filepath.Join(workDir, "codex-turn.txt"))
					assert.True(t, os.IsNotExist(err), "no native launch without opt-in")
					select {
					case <-uploaded:
						t.Error("disabled runner uploaded a bundle")
					default:
					}
					return
				}
				require.True(t, result.OK, result.ErrorText)
				require.NotNil(t, result.Chat)
				assert.Equal(t, "continued codex-root", result.Chat.Output)
				require.NotNil(t, result.Chat.Session)
				assert.Equal(t, "0.171.0", result.Chat.Session.HarnessVersion)
				assert.Equal(t, sid, result.Chat.Session.SessionID)
				b, err := os.ReadFile(filepath.Join(workDir, "codex-turn.txt"))
				require.NoError(t, err)
				assert.Equal(t, "continue codex-root\n", string(b))
				select {
				case data := <-uploaded:
					assert.Contains(t, string(data), "continued codex-root")
					assert.Equal(t, engine.BundleChecksum(data), result.Chat.Session.Checksum)
				case <-ctx.Done():
					t.Fatal("no Codex bundle at parent upload sink")
				}
			case <-ctx.Done():
				t.Fatal("no Codex stream outcome reached server")
			}
		})
	}
}
