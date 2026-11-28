package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/arbitron/arbitron/adapter/claudecli"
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

// The real root must download and install an imported transcript, resume it
// with the native stream adapter in the canonical local copy, and upload the
// changed transcript under the parent stream job's token before success.
func TestBuildAgent_SessionImportResumeAndParentExportReachRealSinks(t *testing.T) {
	t.Setenv("PATH", "/usr/bin:/bin")
	t.Setenv(codexInteractiveEnv, "false")
	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	ws := filepath.Join(home, "workspaces")
	require.NoError(t, os.MkdirAll(ws, 0700))
	workDir := filepath.Join(ws, "instances", uuid.NewString())
	sid := uuid.NewString()
	targetConfig := filepath.Join(home, "claude-target")
	t.Setenv("CLAUDE_CONFIG_DIR", targetConfig)
	project := filepath.Join("projects", claudecli.EncodeProjectDir(workDir))
	transcriptPath := filepath.Join(targetConfig, project, sid+".jsonl")
	originConfig := filepath.Join(home, "claude-origin")
	require.NoError(t, os.MkdirAll(filepath.Join(originConfig, project), 0700))
	seed := fmt.Sprintf("{\"type\":\"user\",\"sessionId\":%q,\"cwd\":%q,\"message\":{\"role\":\"user\",\"content\":\"Remember PERIWINKLE\"}}\n", sid, workDir)
	require.NoError(t, os.WriteFile(filepath.Join(originConfig, project, sid+".jsonl"), []byte(seed), 0600))
	port, err := claudecli.NewSessionPortability(claudecli.SessionPortabilityOptions{
		Env: []string{"CLAUDE_CONFIG_DIR=" + originConfig}, HarnessVersion: func(context.Context) (string, error) { return "2.1.400", nil },
	})
	require.NoError(t, err)
	bundle, err := port.Export(context.Background(), sid, workDir)
	require.NoError(t, err)

	bin := writeFakeClaude(t, home)
	script, err := os.ReadFile(bin)
	require.NoError(t, err)
	// Ordinary model-verification calls still execute the same configured CLI.
	// The actual resumed turn checks all load-bearing inputs, then changes bytes.
	resumeScript := fmt.Sprintf(`prompt=$(cat)
case "$prompt" in
 'continue PERIWINKLE')
   [ "$PWD" = %q ] || exit 41
   case " $* " in *' --resume %s '*) ;; *) exit 42 ;; esac
   case " $* " in *' --model claude-sonnet-4-5 '*) ;; *) exit 43 ;; esac
   grep -q PERIWINKLE %q || exit 44
   printf '%%s\n' "$prompt" > turn-output.txt
   printf '%%s\n' '{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"resumed PERIWINKLE"}]}}' >> %q
   echo '{"type":"assistant","message":{"content":[{"type":"text","text":"resumed PERIWINKLE"}]}}'
   echo '{"type":"result","is_error":false,"result":"resumed PERIWINKLE","session_id":"%s","modelUsage":{"claude-sonnet-4-5":{}},"usage":{"input_tokens":2,"output_tokens":2}}'
   exit 0 ;;
esac
`, workDir, sid, transcriptPath, transcriptPath, sid)
	script = []byte(strings.Replace(string(script), "cat > /dev/null\n", resumeScript, 1))
	require.NoError(t, os.WriteFile(bin, script, 0700))

	importID, turnID := uuid.NewString(), uuid.NewString()
	results := make(chan runnerproto.Result, 2)
	uploads := make(chan []byte, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/v1/runners/transfers/sessions/") {
			assert.Equal(t, "Runner "+testRunnerKey, r.Header.Get("Authorization"))
			assert.Equal(t, "session-root", r.Header.Get("X-Root-Session"))
			switch r.Method {
			case http.MethodGet:
				assert.Equal(t, "/api/v1/runners/transfers/sessions/"+importID, r.URL.Path)
				assert.Equal(t, "import-token", r.Header.Get("X-Arbitron-Transfer"))
				_, _ = w.Write(bundle.Data)
			case http.MethodPut:
				assert.Equal(t, "/api/v1/runners/transfers/sessions/"+turnID, r.URL.Path)
				assert.Equal(t, "parent-export-token", r.Header.Get("X-Arbitron-Transfer"))
				data, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				assert.Equal(t, engine.BundleChecksum(data), r.Header.Get(runnerproto.SessionChecksumHeader))
				uploads <- data
				w.WriteHeader(http.StatusNoContent)
			default:
				http.Error(w, "unexpected method", http.StatusMethodNotAllowed)
			}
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
		dispatched := false
		for {
			_, data, err := c.Read(r.Context())
			if err != nil {
				return
			}
			e, err := runnerproto.Decode(data)
			require.NoError(t, err)
			switch e.Kind {
			case runnerproto.KindHello:
				var hello runnerproto.Hello
				require.NoError(t, runnerproto.DecodePayload(e, &hello))
				assert.Contains(t, hello.Capabilities, runnerproto.OpSessionImport)
				assert.NotContains(t, hello.Capabilities, "session_export")
				send(runnerproto.NewEnvelope(runnerproto.KindAdmitted, runnerproto.Admitted{RunnerID: "mac-test", ProtocolVersion: runnerproto.ProtocolVersion, HeartbeatSeconds: 1, ClaudeModels: []string{"claude-sonnet-4-5"}}))
			case runnerproto.KindHeartbeat:
				if dispatched {
					continue
				}
				var hb runnerproto.Heartbeat
				require.NoError(t, runnerproto.DecodePayload(e, &hb))
				ready := false
				for _, s := range hb.Sources {
					for _, cap := range s.Capabilities {
						if cap.Op == "agent" && cap.Backend == "claude-code" {
							ready = true
						}
					}
				}
				if !ready {
					continue
				}
				dispatched = true
				send(runnerproto.NewJobEnvelope(runnerproto.KindSessionImport, importID, 1, 0, runnerproto.Dispatch{Op: runnerproto.OpSessionImport, LeaseUntil: time.Now().Add(time.Minute), Session: &runnerproto.WireSessionOp{
					Backend: bundle.Backend, SessionID: sid, WorkDir: workDir, TransferToken: "import-token", Bundle: &runnerproto.WireSessionBundle{Backend: bundle.Backend, SessionID: sid, HarnessVersion: bundle.HarnessVersion, OriginWorkDir: workDir, Checksum: bundle.Checksum, Size: int64(len(bundle.Data))},
				}}))
			case runnerproto.KindReject:
				t.Errorf("root rejected session job: %s", e.Payload)
				results <- runnerproto.Result{}
				return
			case runnerproto.KindResult:
				var result runnerproto.Result
				require.NoError(t, runnerproto.DecodePayload(e, &result))
				results <- result
				send(runnerproto.NewJobEnvelope(runnerproto.KindAck, e.JobID, e.Generation, 0, runnerproto.Ack{Result: true}))
				if !result.OK || e.JobID == turnID {
					_, _, _ = c.Read(r.Context())
					return
				}
				fp, err := runner.EndpointFingerprint(provider.ResolvedBinding{Provider: "claude-cli", Backend: "claude-code"})
				require.NoError(t, err)
				send(runnerproto.NewJobEnvelope(runnerproto.KindDispatch, turnID, 1, 0, runnerproto.Dispatch{Op: "stream", LeaseUntil: time.Now().Add(time.Minute), Chat: &runnerproto.WireChat{
					Model: "claude-sonnet-4-5", Prompt: "continue PERIWINKLE", Stream: true, SessionID: sid, WorkDir: workDir, ProfileKind: "agent", Backend: "claude-code", Provider: "claude-cli", EndpointFingerprint: fp, CredentialKind: "anthropic_subscription", RequireExecutedModel: true, NativeCheckpoint: true, SessionExportToken: "parent-export-token",
				}}))
			}
		}
	}))
	defer srv.Close()
	cfg := config.Config{ServerURL: srv.URL, RunnerKey: testRunnerKey, ConfigDir: home, WorkspaceRoot: ws, ScratchRoot: filepath.Join(home, "scratch"), SpoolDir: filepath.Join(home, "spool"), ClaudeBinary: bin, CodexBinary: filepath.Join(home, "no-codex"), Heartbeat: time.Second, ProbeInterval: time.Hour, OutputBufferFrames: 64, ExtraHeaders: http.Header{"X-Root-Session": {"session-root"}}}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	agent, err := buildAgent(ctx, cfg, slog.New(slog.DiscardHandler))
	require.NoError(t, err)
	stopped := make(chan error, 1)
	go func() { stopped <- agent.Run(ctx) }()
	defer func() { cancel(); <-stopped }()
	var turn runnerproto.Result
	for i := 0; i < 2; i++ {
		select {
		case result := <-results:
			require.True(t, result.OK, result.ErrorText)
			if i == 0 {
				require.NotNil(t, result.Session)
				assert.Equal(t, sid, result.Session.SessionID)
			} else {
				turn = result
			}
		case <-ctx.Done():
			t.Fatal("no session result reached server")
		}
	}
	require.NotNil(t, turn.Chat)
	assert.Equal(t, "resumed PERIWINKLE", turn.Chat.Output)
	require.NotNil(t, turn.Chat.Session)
	assert.Equal(t, "2.1.400", turn.Chat.Session.HarnessVersion, "version comes from the actual inventory")
	assert.Equal(t, workDir, turn.Chat.Session.OriginWorkDir)
	b, err := os.ReadFile(filepath.Join(workDir, "turn-output.txt"))
	require.NoError(t, err, "the real syncer must map to the canonical copy, not scratch")
	assert.Equal(t, "continue PERIWINKLE\n", string(b))
	select {
	case data := <-uploads:
		assert.Equal(t, turn.Chat.Session.Checksum, engine.BundleChecksum(data))
		assert.Equal(t, turn.Chat.Session.Size, int64(len(data)))
		zr, err := gzip.NewReader(bytes.NewReader(data))
		require.NoError(t, err)
		defer zr.Close()
		tr := tar.NewReader(zr)
		found := false
		for {
			h, err := tr.Next()
			if err == io.EOF {
				break
			}
			require.NoError(t, err)
			b, err := io.ReadAll(tr)
			require.NoError(t, err)
			if h.Name == "session.jsonl" {
				found = true
				assert.Contains(t, string(b), "Remember PERIWINKLE")
				assert.Contains(t, string(b), "resumed PERIWINKLE")
			}
		}
		assert.True(t, found, "SINK: uploaded bundle contains the resumed transcript")
	case <-ctx.Done():
		t.Fatal("no parent-scoped native bundle reached transfer sink")
	}
}
