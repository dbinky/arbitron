package main

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/arbcli"
	"github.com/arbitron/arbitron/domain/config"
)

// G-26 (owner decision 2026-12-09): both queue caps accept exactly 1..256 on
// every path: REST, MCP string, MCP number and arb; 0 ("unlimited") is
// refused. Each value is tried in each cap position against the real
// composition root. A refusal returns the same code everywhere and leaves
// both caps (the store queue admission reads) unchanged.
func TestQueueCapBoundsParity(t *testing.T) {
	const initial = 5 // bootGroupAuthoringStack's configured caps
	type outcome struct {
		accepted bool
		arbExit  int // arb's exit code; ExitUsage means refused locally
	}
	for _, tc := range []struct {
		name, value string
		want        outcome
	}{
		{"one", "1", outcome{true, arbcli.ExitOK}},
		{"max 256", "256", outcome{true, arbcli.ExitOK}},
		{"zero is no longer unlimited", "0", outcome{false, arbcli.ExitRejected}},
		{"257", "257", outcome{false, arbcli.ExitRejected}},
		{"max int32 plus one", "2147483648", outcome{false, arbcli.ExitRejected}},
		{"past int64", "99999999999999999999", outcome{false, arbcli.ExitUsage}},
		{"fraction", "1.5", outcome{false, arbcli.ExitUsage}},
		{"minus one", "-1", outcome{false, arbcli.ExitRejected}},
	} {
		for _, key := range []string{"globalCap", "perUserCap"} {
			t.Run(tc.name+"/"+key, func(t *testing.T) {
				srv := startArbServer(t)
				ds := srv.DS
				ctx := adminCtxForLocalUser(t, ds)
				router := apiRouterLocal(t, ds)
				mcp := newMCPServer(ds)
				caps := func() config.QueueConfig {
					var c config.QueueConfig
					ds.systemAdmin.ReadConfigLocked(func() { c = ds.cfg.Queue })
					return c
				}
				reset := func() {
					_, err := ds.systemAdmin.UpdateQueueConfig(ctx, initial, initial)
					require.NoError(t, err)
				}
				expect := func(transport string) {
					t.Helper()
					want := config.QueueConfig{GlobalCap: initial, PerUserCap: initial}
					if tc.want.accepted {
						var n int
						require.NoError(t, json.Unmarshal([]byte(tc.value), &n))
						if key == "globalCap" {
							want.GlobalCap = n
						} else {
							want.PerUserCap = n
						}
					}
					assert.Equal(t, want, caps(), "%s: caps after %s=%s", transport, key, tc.value)
					reset()
				}
				other := map[string]string{"globalCap": "perUserCap", "perUserCap": "globalCap"}[key]

				// REST: the raw JSON number in the body.
				rec := apiCall(t, router, http.MethodPut, "/api/v1/system/config/queue",
					[]byte(`{"`+key+`":`+tc.value+`,"`+other+`":5}`))
				if tc.want.accepted {
					require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
				} else {
					require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
					var e struct{ Code string }
					require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &e))
					assert.Equal(t, "BAD_REQUEST", e.Code)
				}
				expect("REST")

				// MCP: the schema's string form and an untyped JSON number.
				for transport, v := range map[string]any{"MCP string": tc.value, "MCP number": json.Number(tc.value)} {
					res := callMCPTool(t, mcp, ctx, "system_update_queue_config", map[string]any{key: v, other: "5"})
					text := mcpText(t, res)
					if tc.want.accepted {
						require.False(t, res.IsError, "%s: %s", transport, text)
					} else {
						require.True(t, res.IsError, "%s: %s", transport, text)
						assert.Equal(t, "BAD_REQUEST", decodeToolErrorText(t, text).Code, transport)
					}
					expect(transport)
				}

				// arb: the flag value as typed.
				flag := map[string]string{"globalCap": "--global-cap", "perUserCap": "--per-user-cap"}
				srv.Reset()
				stdout, stderr, code := runArb(t, srv.URL, "", nil, "system", "update-queue-config",
					flag[key]+"="+tc.value, flag[other]+"=5")
				require.Equal(t, tc.want.arbExit, code, "stdout=%s stderr=%s", stdout, stderr)
				switch tc.want.arbExit {
				case arbcli.ExitOK:
				case arbcli.ExitRejected:
					assert.Equal(t, "BAD_REQUEST", decodeArbError(t, stderr).Code)
					requireArbMirrorsREST(t, srv.LastAPI(t), stdout, stderr, code)
				case arbcli.ExitUsage:
					assert.Empty(t, stdout)
				}
				expect("arb")
			})
		}
	}
}
