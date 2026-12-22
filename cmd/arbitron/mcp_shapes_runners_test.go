package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/domain/runner"
)

// Runner-pool parity rows: runner_* and runner_key_*. A seeded remote runner
// has fixed fields (including lastContact), so the two stacks of a mutating
// case render it identically; the built-in runner's inventory depends on the
// host and is only read on single-stack cases.

const (
	rnrRemote    = "shape-remote"
	rnrProbeSrc  = "builtin/none/-" // the process-slot source every built-in runner has; no prober runs
	rnrKeyA      = "shape-key-a"
	rnrKeyB      = "shape-key-b"
	rnrMissingID = "shape-missing"
)

var rnrContact = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

// rnrSettleBuiltin waits for the health monitor's first pass over the
// built-in runner. Right after boot it probes each subscription source once
// (the host's harness binaries), which rewrites that source's health; nothing
// changes again until the probe interval (60 s) is due. A case that reads the
// built-in runner must not let that first pass land between its two calls.
func rnrSettleBuiltin(t *testing.T, ds *domainStack) {
	t.Helper()
	ctx := adminCtxForLocalUser(t, ds)
	probed := map[runner.CredentialKind]bool{runner.CredAnthropicSubscription: true, runner.CredOpenAISubscription: true, runner.CredLunaRoute: true}
	require.Eventually(t, func() bool {
		snap, err := ds.runners.registry.Snapshot(ctx)
		if err != nil {
			return false
		}
		for _, s := range snap.Sources {
			if s.RunnerID == runner.BuiltInRunnerID && probed[s.Kind] && s.Health.LastProbeAt == nil {
				return false
			}
		}
		return true
	}, 60*time.Second, 50*time.Millisecond, "the health monitor's first pass over the built-in sources")
}

// rnrSeedRemote registers an offline remote runner with deterministic fields.
func rnrSeedRemote(cordoned bool) func(t *testing.T, ds *domainStack) shapeState {
	return func(t *testing.T, ds *domainStack) shapeState {
		t.Helper()
		ctx := adminCtxForLocalUser(t, ds)
		at := rnrContact
		require.NoError(t, ds.runners.registry.UpsertRunner(ctx, runner.Runner{
			ID: rnrRemote, Name: rnrRemote, StepLimit: 2, Labels: map[string]string{"zone": "a"},
			Liveness: runner.LivenessOffline, LastContact: &at, OS: "linux", RunnerVersion: "1.0.0", CreatedAt: at,
		}))
		if cordoned {
			require.NoError(t, ds.runners.registry.SetCordoned(ctx, rnrRemote, true))
		}
		rnrSettleBuiltin(t, ds)
		return shapeState{}
	}
}

// rnrSeedEvents records operator events through the service (single stack).
func rnrSeedEvents(t *testing.T, ds *domainStack) shapeState {
	t.Helper()
	rnrSeedRemote(false)(t, ds)
	ctx := adminCtxForLocalUser(t, ds)
	require.NoError(t, ds.runners.service.Cordon(ctx, rnrRemote))
	require.NoError(t, ds.runners.service.Uncordon(ctx, rnrRemote))
	return shapeState{}
}

// rnrSeedKeys creates two runner keys; ids are per stack, kept in the state.
func rnrSeedKeys(t *testing.T, ds *domainStack) shapeState {
	t.Helper()
	ctx := adminCtxForLocalUser(t, ds)
	for _, name := range []string{rnrKeyA, rnrKeyB} {
		_, _, err := ds.remote.Keys.Create(ctx, name)
		require.NoError(t, err)
	}
	return shapeState{}
}

// rnrPrepareKeyID captures the per-stack id of key A for a mutating case.
func rnrPrepareKeyID(t *testing.T, ds *domainStack, st shapeState) shapeState {
	t.Helper()
	keys, err := ds.remote.Keys.List(adminCtxForLocalUser(t, ds))
	require.NoError(t, err)
	out := shapeState{}
	for k, v := range st {
		out[k] = v
	}
	for _, k := range keys {
		if k.Name == rnrKeyA {
			out["keyID"] = k.ID.String()
		}
	}
	require.NotEmpty(t, out["keyID"], "key A was seeded")
	return out
}

func rnrRegistered(t *testing.T, o shapeObservation) runner.Runner {
	t.Helper()
	r, _, err := o.Stack.runners.registry.GetRunner(o.Context, rnrRemote)
	require.NoError(t, err)
	return r
}

func rnrKeyNames(t *testing.T, rows any) []string {
	t.Helper()
	var names []string
	for _, row := range rows.([]any) {
		names = append(names, admBody(t, row)["name"].(string))
	}
	return names
}

func init() {
	const get, post, patch, del = http.MethodGet, http.MethodPost, http.MethodPatch, http.MethodDelete
	missingKey := uuid.MustParse("00000000-0000-0000-0000-0000000000ff").String()
	probePath := "/runners/sources/" + strings.ReplaceAll(rnrProbeSrc, "/", "%2F") + "/probe"
	keyArgs := func(ack bool) func(shapeState) map[string]any {
		return func(st shapeState) map[string]any { return map[string]any{"id": st["keyID"], "acknowledge": ack} }
	}
	keyCall := func(ack bool) func(shapeState) shapeREST {
		return func(st shapeState) shapeREST {
			return shapeREST{Method: del, Target: "/runners/keys/" + st["keyID"], Body: map[string]any{"acknowledge": ack}}
		}
	}

	registerShapeCases(
		// --- runner_list ---
		shapeCase{Tool: "runner_list", Name: "built-in and seeded remote", Seed: rnrSeedRemote(false),
			MCPArgs: admArgs(nil), REST: admCall(get, "/runners", nil),
			Check: func(t *testing.T, mcp, _ any) {
				var ids []any
				for _, r := range admBody(t, mcp)["runners"].([]any) {
					ids = append(ids, admBody(t, r)["id"])
				}
				require.Contains(t, ids, rnrRemote)
				require.Contains(t, ids, string(runner.BuiltInRunnerID))
			}},
		shapeCase{Tool: "runner_list", Name: "unauthenticated", Failure: true, Ctx: admNoIdentity,
			MCPArgs: admArgs(nil), REST: admCall(get, "/runners", nil)},

		// --- runner_get ---
		shapeCase{Tool: "runner_get", Name: "seeded remote", Seed: rnrSeedRemote(false),
			MCPArgs: admArgs(map[string]any{"id": rnrRemote}), REST: admCall(get, "/runners/"+rnrRemote, nil),
			Check: func(t *testing.T, mcp, _ any) {
				body := admBody(t, mcp)
				require.Equal(t, rnrRemote, body["id"])
				require.Equal(t, json.Number("2"), body["stepLimit"])
				require.Equal(t, "offline", body["liveness"])
			}},
		shapeCase{Tool: "runner_get", Name: "built-in", Seed: func(t *testing.T, ds *domainStack) shapeState { rnrSettleBuiltin(t, ds); return shapeState{} }, MCPArgs: admArgs(map[string]any{"id": "builtin"}), REST: admCall(get, "/runners/builtin", nil),
			Check: func(t *testing.T, mcp, _ any) { require.Equal(t, true, admBody(t, mcp)["builtIn"]) }},
		shapeCase{Tool: "runner_get", Name: "unknown runner", Failure: true,
			MCPArgs: admArgs(map[string]any{"id": rnrMissingID}), REST: admCall(get, "/runners/"+rnrMissingID, nil)},

		// --- runner_events ---
		shapeCase{Tool: "runner_events", Name: "operator events", Seed: rnrSeedEvents,
			MCPArgs: admArgs(nil), REST: admCall(get, "/runners/events", nil),
			Check: func(t *testing.T, mcp, _ any) {
				var kinds []any
				for _, ev := range admBody(t, mcp)["events"].([]any) {
					kinds = append(kinds, admBody(t, ev)["kind"])
				}
				// The monitor's first pass (settled before the cordon) leaves older
				// source.health_changed events after these, one per probed host harness.
				require.GreaterOrEqual(t, len(kinds), 2)
				require.Equal(t, []any{runner.EventRunnerUncordoned, runner.EventRunnerCordoned}, kinds[:2], "operator events, newest first")
			}},
		shapeCase{Tool: "runner_events", Name: "limit", Seed: rnrSeedEvents,
			MCPArgs: admArgs(map[string]any{"limit": 1}), REST: admCall(get, "/runners/events?limit=1", nil),
			Check: func(t *testing.T, mcp, _ any) { require.Len(t, admBody(t, mcp)["events"], 1) }},
		shapeCase{Tool: "runner_events", Name: "negative limit", Failure: true,
			MCPArgs: admArgs(map[string]any{"limit": -1}), REST: admCall(get, "/runners/events?limit=-1", nil)},

		// --- runner_update ---
		shapeCase{Tool: "runner_update", Name: "step limit and labels", Mutates: true, Seed: rnrSeedRemote(false),
			RawCheck: func(t *testing.T, mcp, rest shapeObservation) {
				for _, o := range []shapeObservation{mcp, rest} {
					r := rnrRegistered(t, o)
					require.Equal(t, 3, r.StepLimit, "step limit must reach the registry")
					require.Equal(t, map[string]string{"zone": "b"}, r.Labels)
				}
			},
			MCPArgs: admArgs(map[string]any{"id": rnrRemote, "stepLimit": 3, "labels": map[string]any{"zone": "b"}}),
			REST:    admCall(patch, "/runners/"+rnrRemote, map[string]any{"stepLimit": 3, "labels": map[string]any{"zone": "b"}})},
		shapeCase{Tool: "runner_update", Name: "step limit out of range", Failure: true, Seed: rnrSeedRemote(false),
			MCPArgs: admArgs(map[string]any{"id": rnrRemote, "stepLimit": 0}),
			REST:    admCall(patch, "/runners/"+rnrRemote, map[string]any{"stepLimit": 0})},
		shapeCase{Tool: "runner_update", Name: "non-admin is forbidden", Failure: true, Ctx: admUserCtx, Seed: rnrSeedRemote(false),
			MCPArgs: admArgs(map[string]any{"id": rnrRemote, "stepLimit": 3}),
			REST:    admCall(patch, "/runners/"+rnrRemote, map[string]any{"stepLimit": 3})},
		shapeCase{Tool: "runner_update", Name: "unknown runner", Failure: true,
			MCPArgs: admArgs(map[string]any{"id": rnrMissingID, "stepLimit": 3}),
			REST:    admCall(patch, "/runners/"+rnrMissingID, map[string]any{"stepLimit": 3})},

		// --- runner_cordon / runner_uncordon ---
		shapeCase{Tool: "runner_cordon", Name: "cordon", Mutates: true, Seed: rnrSeedRemote(false),
			RawCheck: func(t *testing.T, mcp, rest shapeObservation) {
				for _, o := range []shapeObservation{mcp, rest} {
					require.True(t, rnrRegistered(t, o).Cordoned, "cordon must reach the registry")
				}
			},
			MCPArgs: admArgs(map[string]any{"id": rnrRemote}), REST: admCall(post, "/runners/"+rnrRemote+"/cordon?result=json", nil)},
		shapeCase{Tool: "runner_cordon", Name: "unknown runner", Failure: true,
			MCPArgs: admArgs(map[string]any{"id": rnrMissingID}), REST: admCall(post, "/runners/"+rnrMissingID+"/cordon?result=json", nil)},
		shapeCase{Tool: "runner_cordon", Name: "non-admin is forbidden", Failure: true, Ctx: admUserCtx, Seed: rnrSeedRemote(false),
			MCPArgs: admArgs(map[string]any{"id": rnrRemote}), REST: admCall(post, "/runners/"+rnrRemote+"/cordon?result=json", nil)},
		shapeCase{Tool: "runner_uncordon", Name: "uncordon", Mutates: true, Seed: rnrSeedRemote(true),
			RawCheck: func(t *testing.T, mcp, rest shapeObservation) {
				for _, o := range []shapeObservation{mcp, rest} {
					require.False(t, rnrRegistered(t, o).Cordoned, "uncordon must reach the registry")
				}
			},
			MCPArgs: admArgs(map[string]any{"id": rnrRemote}), REST: admCall(post, "/runners/"+rnrRemote+"/uncordon?result=json", nil)},
		shapeCase{Tool: "runner_uncordon", Name: "unknown runner", Failure: true,
			MCPArgs: admArgs(map[string]any{"id": rnrMissingID}), REST: admCall(post, "/runners/"+rnrMissingID+"/uncordon?result=json", nil)},

		// --- runner_drain ---
		shapeCase{Tool: "runner_drain", Name: "idle runner drains at once", Mutates: true, Seed: rnrSeedRemote(false),
			RawCheck: func(t *testing.T, mcp, rest shapeObservation) {
				for _, o := range []shapeObservation{mcp, rest} {
					require.True(t, rnrRegistered(t, o).Draining, "draining must reach the registry")
					require.Equal(t, true, admBody(t, o.Value)["complete"], "nothing to move")
				}
			},
			MCPArgs: admArgs(map[string]any{"id": rnrRemote}), REST: admCall(post, "/runners/"+rnrRemote+"/drain", nil)},
		shapeCase{Tool: "runner_drain", Name: "unknown runner", Failure: true,
			MCPArgs: admArgs(map[string]any{"id": rnrMissingID}), REST: admCall(post, "/runners/"+rnrMissingID+"/drain", nil)},
		shapeCase{Tool: "runner_drain", Name: "non-admin is forbidden", Failure: true, Ctx: admUserCtx, Seed: rnrSeedRemote(false),
			MCPArgs: admArgs(map[string]any{"id": rnrRemote}), REST: admCall(post, "/runners/"+rnrRemote+"/drain", nil)},

		// --- runner_source_probe ---
		shapeCase{Tool: "runner_source_probe", Name: "process-slot source", Mutates: true,
			RawCheck: func(t *testing.T, mcp, rest shapeObservation) {
				for _, o := range []shapeObservation{mcp, rest} {
					src, err := o.Stack.runners.registry.GetSource(o.Context, rnrProbeSrc)
					require.NoError(t, err)
					require.Equal(t, string(src.Health.Capacity), admBody(t, o.Value)["capacity"], "the probe returns the source's recorded health")
				}
			},
			MCPArgs: admArgs(map[string]any{"sourceId": rnrProbeSrc}), REST: admCall(post, probePath, nil)},
		shapeCase{Tool: "runner_source_probe", Name: "unknown source", Failure: true,
			MCPArgs: admArgs(map[string]any{"sourceId": "builtin/none/missing"}), REST: admCall(post, "/runners/sources/builtin%2Fnone%2Fmissing/probe", nil)},
		shapeCase{Tool: "runner_source_probe", Name: "non-admin is forbidden", Failure: true, Ctx: admUserCtx,
			MCPArgs: admArgs(map[string]any{"sourceId": rnrProbeSrc}), REST: admCall(post, probePath, nil)},

		// --- runner_key_create ---
		shapeCase{Tool: "runner_key_create", Name: "create", Mutates: true,
			Volatile: []string{"/key/id", "/key/prefix", "/key/createdAt", "/plaintext"},
			RawCheck: func(t *testing.T, mcp, rest shapeObservation) {
				for _, o := range []shapeObservation{mcp, rest} {
					body := admBody(t, o.Value)
					key := admBody(t, body["key"])
					keys, err := o.Stack.remote.Keys.List(o.Context)
					require.NoError(t, err)
					require.Len(t, keys, 1, "the key must be persisted")
					require.Equal(t, keys[0].ID.String(), key["id"])
					require.Equal(t, keys[0].Prefix, key["prefix"])
					require.Equal(t, keys[0].CreatedAt.UTC().Format(time.RFC3339), key["createdAt"])
					plaintext, _ := body["plaintext"].(string)
					require.True(t, strings.HasPrefix(plaintext, keys[0].Prefix), "the one-time plaintext carries the stored prefix")
				}
			},
			MCPArgs: admArgs(map[string]any{"name": rnrKeyA}), REST: admCall(post, "/runners/keys", map[string]any{"name": rnrKeyA})},
		shapeCase{Tool: "runner_key_create", Name: "invalid name", Failure: true,
			MCPArgs: admArgs(map[string]any{"name": "Not A Name"}), REST: admCall(post, "/runners/keys", map[string]any{"name": "Not A Name"})},
		shapeCase{Tool: "runner_key_create", Name: "name taken", Failure: true, Seed: rnrSeedKeys,
			MCPArgs: admArgs(map[string]any{"name": rnrKeyA}), REST: admCall(post, "/runners/keys", map[string]any{"name": rnrKeyA})},
		shapeCase{Tool: "runner_key_create", Name: "non-admin is forbidden", Failure: true, Ctx: admUserCtx,
			MCPArgs: admArgs(map[string]any{"name": rnrKeyA}), REST: admCall(post, "/runners/keys", map[string]any{"name": rnrKeyA})},

		// --- runner_key_list ---
		shapeCase{Tool: "runner_key_list", Name: "two keys", Seed: rnrSeedKeys,
			MCPArgs: admArgs(nil), REST: admCall(get, "/runners/keys", nil),
			Check: func(t *testing.T, mcp, _ any) {
				require.ElementsMatch(t, []string{rnrKeyA, rnrKeyB}, rnrKeyNames(t, mcp))
				for _, row := range mcp.([]any) {
					require.NotContains(t, admBody(t, row), "plaintext", "a list never returns a secret")
				}
			}},
		shapeCase{Tool: "runner_key_list", Name: "empty",
			MCPArgs: admArgs(nil), REST: admCall(get, "/runners/keys", nil),
			Check: func(t *testing.T, mcp, _ any) { require.Equal(t, []any{}, mcp) }},
		shapeCase{Tool: "runner_key_list", Name: "non-admin is forbidden", Failure: true, Ctx: admUserCtx,
			MCPArgs: admArgs(nil), REST: admCall(get, "/runners/keys", nil)},

		// --- runner_key_revoke ---
		shapeCase{Tool: "runner_key_revoke", Name: "revoke", Mutates: true, Seed: rnrSeedKeys, Prepare: rnrPrepareKeyID,
			Volatile: []string{"/id"},
			RawCheck: func(t *testing.T, mcp, rest shapeObservation) {
				for _, o := range []shapeObservation{mcp, rest} {
					require.Equal(t, o.State["keyID"], admBody(t, o.Value)["id"])
					keys, err := o.Stack.remote.Keys.List(o.Context)
					require.NoError(t, err)
					for _, k := range keys {
						require.Equal(t, k.Name == rnrKeyA, k.RevokedAt != nil, "only the selected key is revoked: %s", k.Name)
					}
				}
			},
			MCPArgs: keyArgs(true), REST: keyCall(true)},
		shapeCase{Tool: "runner_key_revoke", Name: "not acknowledged", Failure: true, Mutates: true, Seed: rnrSeedKeys, Prepare: rnrPrepareKeyID,
			MCPArgs: keyArgs(false), REST: keyCall(false)},
		shapeCase{Tool: "runner_key_revoke", Name: "unknown key", Failure: true,
			MCPArgs: admArgs(map[string]any{"id": missingKey, "acknowledge": true}),
			REST:    admCall(del, "/runners/keys/"+missingKey, map[string]any{"acknowledge": true})},
		shapeCase{Tool: "runner_key_revoke", Name: "malformed id", Failure: true,
			MCPArgs: admArgs(map[string]any{"id": "not-a-uuid", "acknowledge": true}),
			REST:    admCall(del, "/runners/keys/not-a-uuid", map[string]any{"acknowledge": true})},
	)
}
