package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	adaptcrypto "github.com/arbitron/arbitron/adapter/crypto"
	adaptsqlite "github.com/arbitron/arbitron/adapter/sqlite"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/arbitron/arbitron/domain/runner"
	"github.com/arbitron/arbitron/domain/runneragent"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const p3PreparedWaitManifest = `{
  "name":"p3-prepared-wait", "inputs":[],
  "nodes":[
    {"id":"spawn", "type":"spawn_workflow", "entrypoint":true,
     "config":{"childWorkflow":"p3-prepared-child", "spawnMode":"wait_for_child", "model_profile":"p3-preparer", "inputs":{"gateDir":"{{gateDir}}"}}},
    {"id":"done", "type":"transform", "config":{"operations":[{"variable":"received", "operation":"set", "value":"{{spawn.childOutput.n}}"}]}},
    {"id":"failed", "type":"transform", "config":{"operations":[{"variable":"wrongBranch", "operation":"set", "value":true}]}}
  ],
  "edges":[{"source":"spawn", "target":"done", "output":"success"}, {"source":"spawn", "target":"failed", "output":"failure"}]
}`

// A real routed preparation must release the sole built-in slot before a
// child can use it. The remote variant also proves restart adoption under cap
// one; neither restart may prepare inputs again or create another child link.
func TestPhase3E2E_AwaitedSpawnPreparationReleasesOnlySlot(t *testing.T) {
	for _, remote := range []bool{false, true} {
		name := "builtin-child"
		if remote {
			name = "remote-child"
		}
		t.Run(name, func(t *testing.T) {
			childManifest := fmt.Sprintf(`{
  "name":"p3-prepared-child",
  "inputs":[{"name":"gateDir", "type":"string", "required":true}, {"name":"n", "type":"number", "required":true}],
  "nodes":[{"id":"gate", "type":"tool_call", "entrypoint":true,
    "config":{"portable":%t, "command":"sh", "args":["-c", "echo run >> \"$1/child.calls\"; printf '%%s' \"$2\" > \"$1/child.input\"; touch \"$1/child.reached\"; while [ ! -f \"$1/child.release\" ]; do sleep .05; done; printf '{\"seen\":%%s}' \"$2\"", "sh", "{{gateDir}}", "{{n}}"]}}],
  "edges":[]
}`, remote)
			st := bootP3Stack(t, map[string]p3Workflow{
				"p3-prepared-wait":  {manifest: p3PreparedWaitManifest},
				"p3-prepared-child": {manifest: childManifest},
			}, "")
			const model = "deepseek/deepseek-v4-flash"
			var calls atomic.Int32
			var validRequest atomic.Bool
			preparing, releasePreparation := make(chan struct{}, 1), make(chan struct{})
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				body, err := io.ReadAll(r.Body)
				var req struct {
					Model    string `json:"model"`
					Messages []struct {
						Content string `json:"content"`
					} `json:"messages"`
				}
				if err != nil || json.Unmarshal(body, &req) != nil || req.Model != model || len(req.Messages) == 0 {
					http.Error(w, "invalid preparation request", http.StatusBadRequest)
					return
				}
				prompt := req.Messages[len(req.Messages)-1].Content
				if !strings.Contains(prompt, "n (number) [REQUIRED]") || !strings.Contains(prompt, "p3-prepared-child") {
					http.Error(w, "missing child input contract", http.StatusBadRequest)
					return
				}
				validRequest.Store(true)
				select {
				case preparing <- struct{}{}:
				default:
				}
				select {
				case <-releasePreparation:
				case <-r.Context().Done():
					return
				}
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprintf(w, `{"model":%q,"choices":[{"message":{"role":"assistant","content":"{\"n\":7}"}}]}`, model)
			}))
			t.Cleanup(upstream.Close)
			t.Cleanup(func() {
				select {
				case <-releasePreparation:
				default:
					close(releasePreparation)
				}
			})
			ctx := adminCtxForLocalUser(t, st.ds)
			crypto, err := adaptcrypto.NewAESGCM(bytes.Repeat([]byte{0x5d}, 32))
			require.NoError(t, err)
			conns := newSyncingConnStore(adaptsqlite.NewConnectionRepoWithPolicy(st.ds.db, crypto, provider.AllowAnyURLPolicy), st.ds.runners.refreshInventory)
			require.NoError(t, conns.Create(ctx, provider.Connection{Name: "p3-prep-api", Provider: "openrouter", BaseURL: upstream.URL}, "prep-secret"))
			_, _, err = st.ds.profileSvc.Create(ctx, provider.Profile{Alias: "p3-preparer", Kind: provider.ProfileKindChat, ConnectionRef: "p3-prep-api", Model: model})
			require.NoError(t, err)
			var mac *p3Runner
			childRunner := string(runner.BuiltInRunnerID)
			if remote {
				mac = startWorkspaceRunner(t, st, "spawn-mac", runneragent.OpProcess)
				childRunner = mac.id
			}
			for _, id := range []string{string(runner.BuiltInRunnerID), childRunner} {
				assert.Equal(t, []string{"1"}, rrStrings(t, st.ds, `SELECT CAST(step_limit AS TEXT) FROM runners WHERE id = ?`, id))
			}
			parentID, _, err := st.ds.eng.Trigger(ctx, "p3-prepared-wait", map[string]any{"gateDir": st.gateDir}, "normal")
			require.NoError(t, err)
			t.Cleanup(func() { st.release(t, "child"); _ = st.ds.eng.Cancel(adminCtxForLocalUser(t, st.ds), parentID) })
			select {
			case <-preparing:
			case <-time.After(30 * time.Second):
				t.Fatal("routed child-input preparation never reached the provider")
			}
			assert.Equal(t, []string{"chat:running:builtin"}, rrStrings(t, st.ds, `SELECT op || ':' || state || ':' || runner_id FROM runner_jobs WHERE run_id = ?`, parentID.String()), "real preparation owns the sole slot before suspension")
			if remote {
				// The preparation already owns builtin's sole slot. Cordon it
				// before returning so the portable child must use the real runner.
				require.NoError(t, st.ds.runners.registry.SetCordoned(ctx, runner.BuiltInRunnerID, true))
			}
			close(releasePreparation)
			require.Eventually(t, func() bool {
				var count int
				err := st.ds.db.QueryRow(`SELECT COUNT(*) FROM step_suspensions s JOIN node_invocations i ON i.id = s.invocation_id WHERE i.run_id = ?`, parentID.String()).Scan(&count)
				parent, readErr := st.ds.instanceRepo.Get(context.Background(), parentID)
				return err == nil && count == 1 || readErr == nil && parent.State.IsTerminal()
			}, 30*time.Second, 20*time.Millisecond, "parent never persisted its suspension or reached a terminal state")
			var invocation, prepJob, childLink string
			require.NoError(t, st.ds.db.QueryRow(`SELECT s.invocation_id, o.job_id, s.child_link_id FROM step_suspensions s
 JOIN node_invocations i ON i.id = s.invocation_id
 JOIN step_commit_operations o ON o.invocation_id = i.id
 JOIN runner_jobs j ON j.id = o.job_id AND j.runner_id = o.job_runner_id AND j.generation = o.job_generation
 WHERE i.run_id = ? AND i.committed_at IS NULL AND j.state = 'completed'`, parentID.String()).Scan(&invocation, &prepJob, &childLink), "SINK: suspension durably consumes the exact preparation assignment without advancing")
			st.awaitFile(t, "child.reached", 30*time.Second)
			waitForState(t, st.ds, parentID, instance.StateWaiting)
			children := childrenOf(t, st.ds, parentID)
			require.Len(t, children, 1)
			childID := children[0].ID
			input, err := os.ReadFile(filepath.Join(st.gateDir, "child.input"))
			require.NoError(t, err)
			assert.Equal(t, "7", string(input), "SINK: actual child process consumes the prepared input")
			assert.True(t, validRequest.Load())
			assert.Equal(t, int32(1), calls.Load())
			assert.Equal(t, []string{"chat:completed"}, rrStrings(t, st.ds, `SELECT op || ':' || state FROM runner_jobs WHERE run_id = ?`, parentID.String()))
			assert.Empty(t, rrStrings(t, st.ds, `SELECT id FROM runner_jobs WHERE run_id = ? AND state IN ('offered','running')`, parentID.String()), "waiting parent holds zero slots")
			assert.Equal(t, []string{childRunner}, rrStrings(t, st.ds, `SELECT runner_id FROM runner_jobs WHERE run_id = ? AND state = 'running'`, childID.String()))
			assert.Equal(t, childID.String(), childLink, "suspension belongs to the exact durable child")
			assert.Empty(t, rrStrings(t, st.ds, `SELECT job_id FROM runner_job_attempts WHERE job_id = ? AND ended_at IS NULL`, prepJob), "suspension closes the preparation attempt")
			assert.Empty(t, rrStrings(t, st.ds, `SELECT invocation_id FROM step_commits WHERE invocation_id = ?`, invocation), "suspension never advances the parent")

			if mac != nil {
				mac.conn.cut()
			}
			require.NoError(t, os.Remove(filepath.Join(st.gateDir, "child.reached")))
			st.crashAndRestart(t)
			t.Cleanup(func() {
				st.release(t, "child")
				_ = st.ds.eng.Cancel(adminCtxForLocalUser(t, st.ds), childID)
				_ = st.ds.eng.Cancel(adminCtxForLocalUser(t, st.ds), parentID)
			})
			if mac != nil {
				mac.conn.allow()
			} else {
				st.awaitFile(t, "child.reached", 30*time.Second)
			}
			st.release(t, "child")
			p3RequireCompleted(t, st.ds, childID, 60*time.Second)
			p3RequireCompleted(t, st.ds, parentID, 60*time.Second)
			assert.Equal(t, int32(1), calls.Load(), "SINK: restart must not repeat preparation")
			after := childrenOf(t, st.ds, parentID)
			require.Len(t, after, 1)
			assert.Equal(t, childID, after[0].ID, "SINK: restart reuses the exact child link")
			parent, err := st.ds.instanceRepo.Get(context.Background(), parentID)
			require.NoError(t, err)
			assert.Equal(t, "7", parent.Variables["received"], "SINK: prepared value survives restart and returns through the success edge")
			child, err := st.ds.instanceRepo.Get(context.Background(), childID)
			require.NoError(t, err)
			assert.Equal(t, float64(7), child.Variables["n"], "preparation retains the child's declared numeric type")
			assert.NotContains(t, parent.Variables, "wrongBranch")
			assert.Contains(t, p3Output(t, st.ds, childID, "gate"), `"seen":7`)
			assert.Equal(t, []string{prepJob}, rrStrings(t, st.ds, `SELECT id FROM runner_jobs WHERE run_id = ? AND state = 'completed'`, parentID.String()))
			assert.Equal(t, []string{invocation}, rrStrings(t, st.ds, `SELECT invocation_id FROM step_commits WHERE invocation_id = ?`, invocation))
			assert.Empty(t, rrStrings(t, st.ds, `SELECT id FROM runner_jobs WHERE run_id IN (?, ?) AND state IN ('offered','running')`, parentID.String(), childID.String()))
			wantChildCalls := 2 // interrupted built-in work repeats on its committed base
			if remote {
				wantChildCalls = 1 // remote work is adopted without another command
			}
			assert.Equal(t, wantChildCalls, p3CountLines(t, filepath.Join(st.gateDir, "child.calls")))
		})
	}
}
