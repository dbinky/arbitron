package main

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/adapter/arbcli"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A read removes userinfo without leaving a marker. Accepting that URL back
// would silently erase credentials; refusal must also prevent key rotation.
func TestConnectionUserinfoWritebackRefusedAcrossTransports(t *testing.T) {
	pinSinkRootEnv(t)
	srv := startArbServer(t)
	ctx := adminCtxForLocalUser(t, srv.DS)
	h := apiRouterLocal(t, srv.DS)
	mcp := newMCPServer(srv.DS)
	for _, transport := range []string{"REST", "MCP", "arb"} {
		for _, location := range []string{"base", "extra"} {
			t.Run(transport+"/"+location, func(t *testing.T) {
				c := provider.Connection{
					Name: transport + "-" + location, Provider: "openrouter",
					BaseURL: "https://example.invalid/v1", Extras: map[string]string{"region": "old"},
				}
				if location == "base" {
					c.BaseURL = "https://user:SYNTHETIC-PW@example.invalid/v1"
				} else {
					c.Extras["proxy"] = "https://user:SYNTHETIC-PW@proxy.example.invalid/p"
				}
				require.NoError(t, srv.DS.connSvc.Create(ctx, c, cliKeyOne))
				before, err := srv.DS.connStore.Get(ctx, c.Name)
				require.NoError(t, err)

				var read apidto.Connection
				switch transport {
				case "REST":
					rec := apiCall(t, h, http.MethodGet, "/api/v1/connections/"+c.Name, nil)
					require.Equal(t, http.StatusOK, rec.Code)
					read = apiJSON[apidto.Connection](t, rec)
				case "MCP":
					res := callMCPTool(t, mcp, ctx, "connection_get", map[string]any{"name": c.Name})
					require.False(t, res.IsError, mcpText(t, res))
					require.NoError(t, json.Unmarshal([]byte(mcpText(t, res)), &read))
				case "arb":
					stdout, stderr, code := runArb(t, srv.URL, "", nil, "connection", "get", c.Name)
					require.Equal(t, arbcli.ExitOK, code, stderr)
					require.NoError(t, json.Unmarshal([]byte(stdout), &read))
				}
				readJSON, err := json.Marshal(read)
				require.NoError(t, err)
				require.NotContains(t, string(readJSON), "SYNTHETIC-PW")
				read.Extras["region"] = "new"
				switch transport {
				case "REST":
					body, err := json.Marshal(map[string]any{"provider": read.Provider, "baseUrl": read.BaseURL, "extras": read.Extras, "apiKey": cliKeyTwo})
					require.NoError(t, err)
					rec := apiCall(t, h, http.MethodPut, "/api/v1/connections/"+c.Name, body)
					assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
					code, _ := connRouteErr(t, rec.Body.Bytes())
					assert.Equal(t, "BAD_REQUEST", code)
				case "MCP":
					res := callMCPTool(t, mcp, ctx, "connection_update", map[string]any{
						"name": c.Name, "provider": read.Provider, "base_url": read.BaseURL, "extras": read.Extras, "api_key": cliKeyTwo,
					})
					assert.True(t, res.IsError, mcpText(t, res))
					assert.Contains(t, mcpText(t, res), `"code":"BAD_REQUEST"`)
				case "arb":
					extras, err := json.Marshal(read.Extras)
					require.NoError(t, err)
					srv.Reset()
					stdout, stderr, code := runArb(t, srv.URL, "", map[string]string{"ARB_API_KEY": cliKeyTwo},
						"connection", "update", c.Name, "--provider", read.Provider, "--base-url", read.BaseURL,
						"--file", writeArbTempFile(t, "extras.json", string(extras)))
					assert.Equal(t, arbcli.ExitRejected, code, stderr)
					assert.Empty(t, stdout)
					assert.Equal(t, "BAD_REQUEST", decodeArbError(t, stderr).Code)
					assert.Equal(t, http.StatusBadRequest, srv.LastAPI(t).Status)
					requireNoArbSecret(t, cliKeyTwo, stdout, stderr)
				}
				after, err := srv.DS.connStore.Get(ctx, c.Name)
				require.NoError(t, err)
				assert.Equal(t, before, after, "refusal must preserve all metadata and its revision")
				key, err := srv.DS.connStore.Reveal(ctx, c.Name)
				require.NoError(t, err)
				assert.Equal(t, cliKeyOne, key, "a refused write must not rotate the sealed key")
			})
		}
	}
}
