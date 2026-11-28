package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/runner"
	"github.com/arbitron/arbitron/domain/runneragent"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Drain must materialize the committed bytes without dispatching another step.
// Hold the real target's HTTP download so neither a fast transfer nor a later
// workflow operation can conceal an early handoff or a missing receipt.
func TestDrain_NoFutureStepRequiredForVerifiedTargetPull(t *testing.T) {
	for _, failPull := range []bool{false, true} {
		name := "verified_target_before_completion"
		if failPull {
			name = "failed_pull_keeps_source_and_visible_blocker"
		}
		t.Run(name, func(t *testing.T) {
			st := bootP3Stack(t, map[string]p3Workflow{
				"p3-wait-end":   {manifest: p3WaitEndManifest, files: p3Files(nil)},
				"p3-gate-child": {manifest: p3GateChildManifest},
			}, "")
			source := startWorkspaceRunner(t, st, "drain-source", runneragent.OpAgent)
			id, _, err := st.ds.eng.Trigger(adminCtxForLocalUser(t, st.ds), "p3-wait-end", map[string]any{"gateDir": st.gateDir}, "normal")
			require.NoError(t, err)
			p3CancelRetryOnCleanup(t, st, id)
			defer st.release(t, "child")
			st.awaitFile(t, "child.reached", 30*time.Second)
			home, err := st.ds.mobility.Homes.GetHome(context.Background(), id)
			require.NoError(t, err)
			require.Equal(t, runner.RunnerID(source.id), home.RunnerID)
			ref, found, err := st.ds.mobility.Checkpoints.Latest(context.Background(), id)
			require.NoError(t, err)
			require.True(t, found)
			require.False(t, ref.IsZero())
			target := startWorkspaceRunner(t, st, "drain-target", runneragent.OpAgent)
			require.NoFileExists(t, filepath.Join(target.localCopy(id), "agent.log"))

			entered := make(chan runner.TransferSession, 1)
			release := make(chan struct{})
			var once sync.Once
			unblock := func() { once.Do(func() { close(release) }) }
			defer unblock()
			original := *st.handler.Load()
			var gated http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/v1/runners/transfers/manifest" {
					session, err := st.ds.mobility.Tokens.Session(r.Context(), r.Header.Get("X-Arbitron-Transfer"), runner.RunnerID(target.id))
					if err == nil && session.MaintenanceOperationID != "" && session.RunID == id {
						select {
						case entered <- session:
						default:
						}
						select {
						case <-release:
						case <-r.Context().Done():
							return
						}
						if failPull {
							http.Error(w, "injected target download failure", http.StatusServiceUnavailable)
							return
						}
					}
				}
				original.ServeHTTP(w, r)
			})
			st.handler.Store(&gated)

			// POST performs a drain pass. Keep it alive while independently
			// reading the real REST projection during the missing receipt.
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, st.srv.URL+"/api/v1/runners/"+source.id+"/drain", nil)
			require.NoError(t, err)
			type response struct {
				status int
				body   []byte
				err    error
			}
			done := make(chan response, 1)
			go func() {
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					done <- response{err: err}
					return
				}
				defer resp.Body.Close()
				body, err := io.ReadAll(resp.Body)
				done <- response{status: resp.StatusCode, body: body, err: err}
			}()
			var session runner.TransferSession
			select {
			case session = <-entered:
			case <-time.After(30 * time.Second):
				t.Fatal("the production drain did not request the target's committed checkpoint")
			}
			// Join this pass before runner cleanup, including on an assertion
			// failure. Otherwise a stopped agent could strand the drain waiter.
			defer func() {
				unblock()
				assert.Eventually(t, func() bool {
					return errors.Is(st.ds.mobility.Leases.Check(context.Background(), session.Resource), runner.ErrResourceFenced)
				}, 20*time.Second, 50*time.Millisecond, "the transfer releases its exact claim before agents stop")
			}()
			assert.Equal(t, ref.String(), session.BaseRef)
			assert.Equal(t, uuid.Nil, session.JobID, "maintenance is not an execution job")
			assert.Equal(t, runner.TransferPull, session.Direction)
			assert.Equal(t, runner.RunnerID(target.id), session.RunnerID)
			assert.Equal(t, "run:"+id.String(), session.Resource.Key)
			assert.Equal(t, target.id, session.Resource.Owner)
			assert.Equal(t, runner.PullOperationID(session.Resource), session.MaintenanceOperationID)
			assert.NoError(t, st.ds.mobility.Leases.Check(context.Background(), session.Resource))
			assert.Equal(t, []string{"moving"}, rrStrings(t, st.ds, `SELECT state FROM drain_items WHERE runner_id = ? AND run_id = ?`, source.id, id.String()))
			current, err := st.ds.mobility.Homes.GetHome(context.Background(), id)
			require.NoError(t, err)
			assert.Equal(t, home, current, "no home handoff before verified target receipt")
			assert.Empty(t, rrStrings(t, st.ds, `SELECT kind FROM pool_events WHERE runner_id = ? AND kind = ?`, source.id, runner.EventRunnerDrained))
			sourceBytes, err := os.ReadFile(filepath.Join(source.localCopy(id), "agent.log"))
			require.NoError(t, err)
			assert.Equal(t, "step1\n", string(sourceBytes))
			require.NoFileExists(t, filepath.Join(target.localCopy(id), "agent.log"))

			// A missing receipt must not wedge the pool's REST view for the
			// coordinator's ten-minute transfer timeout.
			client := &http.Client{Timeout: 5 * time.Second}
			resp, err := client.Get(st.srv.URL + "/api/v1/runners/" + source.id)
			require.NoError(t, err, "SINK: drain remains visible and incomplete while the target has not acknowledged")
			var view struct {
				Drain struct {
					Complete        bool `json:"complete"`
					HomedWorkspaces int  `json:"homedWorkspaces"`
				} `json:"drain"`
			}
			err = json.NewDecoder(resp.Body).Decode(&view)
			resp.Body.Close()
			require.NoError(t, err)
			require.Equal(t, http.StatusOK, resp.StatusCode)
			assert.False(t, view.Drain.Complete)
			assert.Equal(t, 1, view.Drain.HomedWorkspaces)
			unblock()
			select {
			case result := <-done:
				require.NoError(t, result.err)
				require.Equal(t, http.StatusOK, result.status, string(result.body))
			case <-ctx.Done():
				t.Fatal("drain did not finish its pass after the target replied")
			}

			if failPull {
				require.Eventually(t, func() bool {
					var state string
					err := st.ds.db.QueryRow(`SELECT state FROM drain_items WHERE runner_id = ? AND run_id = ?`, source.id, id.String()).Scan(&state)
					return err == nil && state == "blocked"
				}, 40*time.Second, 50*time.Millisecond, "failed target receipt is projected durably")
				r, ok := rrRunner(st.srv, source.id)
				require.True(t, ok)
				drain, ok := r["drain"].(map[string]any)
				require.True(t, ok)
				assert.Equal(t, false, drain["complete"])
				assert.NotEmpty(t, drain["blocked"])
				assert.Equal(t, []string{"blocked"}, rrStrings(t, st.ds, `SELECT state FROM drain_items WHERE runner_id = ? AND run_id = ?`, source.id, id.String()))
				current, err = st.ds.mobility.Homes.GetHome(context.Background(), id)
				require.NoError(t, err)
				assert.Equal(t, home, current)
				kept, err := os.ReadFile(filepath.Join(source.localCopy(id), "agent.log"))
				require.NoError(t, err)
				assert.Equal(t, sourceBytes, kept)
				assert.Empty(t, rrStrings(t, st.ds, `SELECT kind FROM pool_events WHERE runner_id = ? AND kind = ?`, source.id, runner.EventRunnerDrained))
			} else {
				require.Eventually(t, func() bool {
					r, ok := rrRunner(st.srv, source.id)
					if !ok {
						return false
					}
					drain, ok := r["drain"].(map[string]any)
					return ok && drain["complete"] == true
				}, 40*time.Second, 50*time.Millisecond, "verified target receipt completes the drain without a future step")
				r, ok := rrRunner(st.srv, source.id)
				require.True(t, ok)
				drain, ok := r["drain"].(map[string]any)
				require.True(t, ok)
				require.Equal(t, true, drain["complete"], "drain: %#v; items: %v; homes: %v", drain,
					rrStrings(t, st.ds, `SELECT state || ':' || reason FROM drain_items WHERE runner_id = ?`, source.id),
					rrStrings(t, st.ds, `SELECT run_id || ':' || runner_id FROM workspace_homes WHERE runner_id = ?`, source.id))
				// The child is still held; no future workspace job can have
				// fetched these bytes on the target's behalf.
				copied, err := os.ReadFile(filepath.Join(target.localCopy(id), "agent.log"))
				require.NoError(t, err, "SINK: target bytes exist when drain reports Complete:true")
				assert.Equal(t, sourceBytes, copied)
				current, err = st.ds.mobility.Homes.GetHome(context.Background(), id)
				require.NoError(t, err)
				assert.Equal(t, runner.RunnerID(target.id), current.RunnerID)
				assert.Equal(t, home.Generation+1, current.Generation)
				require.Eventually(t, func() bool { _, err := os.Stat(source.localCopy(id)); return os.IsNotExist(err) }, 20*time.Second, 50*time.Millisecond)
			}
			assert.Equal(t, 1, st.tagCount(t, "P3-STEP-ONE"))
			assert.Zero(t, st.tagCount(t, "P3-STEP-TWO"))
			assert.Equal(t, []string{source.id}, p3CompletedOn(t, st.ds, id, "one"))
			assert.Empty(t, rrStrings(t, st.ds, `SELECT id FROM runner_jobs WHERE run_id = ? AND runner_id = ?`, id.String(), target.id), "no future target execution materialized the bytes")
			require.NoFileExists(t, filepath.Join(st.gateDir, "child.release"))
			latest, ok, err := st.ds.mobility.Checkpoints.Latest(context.Background(), id)
			require.NoError(t, err)
			require.True(t, ok)
			assert.Equal(t, ref, latest, "draining transfers the committed checkpoint, never a new execution")
		})
	}
}
