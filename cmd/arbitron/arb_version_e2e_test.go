package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/adapter/arbcli"
)

func TestArbVersionReportsRealServer(t *testing.T) {
	srv := startArbServer(t)

	stdout, stderr, code := runArb(t, srv.URL, "", nil, "version")

	require.Equal(t, arbcli.ExitOK, code, stderr)
	all := srv.All()
	require.Len(t, all, 1, "arb version sends exactly one request")
	require.Equal(t, "GET", all[0].Method)
	require.Equal(t, "/api/v1/health", all[0].Path)
	require.Equal(t, 200, all[0].Status)
	var health apidto.Health
	require.NoError(t, json.Unmarshal(all[0].RespBody, &health))
	require.NotEmpty(t, health.Version, "real root must feed the health producer")
	require.Equal(t, apidto.APIVersion, health.APIVersion)
	var got struct {
		CLI struct {
			Version string `json:"version"`
			Commit  string `json:"commit"`
			Date    string `json:"date"`
		} `json:"cli"`
		Server struct {
			Version    string  `json:"version"`
			APIVersion float64 `json:"apiVersion"`
		} `json:"server"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &got))
	require.Equal(t, "test-cli", got.CLI.Version)
	require.Equal(t, "test-commit", got.CLI.Commit)
	require.Equal(t, "2026-12-04T00:00:00Z", got.CLI.Date)
	require.Equal(t, health.Version, got.Server.Version, "server version is what /health reported")
	require.Equal(t, float64(apidto.APIVersion), got.Server.APIVersion)
}

func TestArbCommandsAndHelpSendNoRequest(t *testing.T) {
	srv := startArbServer(t)

	stdout, stderr, code := runArb(t, srv.URL, "", nil, "commands", "--json")
	require.Equal(t, arbcli.ExitOK, code, stderr)
	var entries []struct {
		Path string `json:"path"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &entries))
	table := arbcli.CommandTable()
	require.Len(t, entries, len(table))
	for i, c := range table {
		require.Equal(t, strings.Join(c.Path, " "), entries[i].Path)
	}

	stdout, stderr, code = runArb(t, srv.URL, "", nil, "workflow", "list", "--help")
	require.Equal(t, arbcli.ExitOK, code, stderr)
	require.Contains(t, stdout, "--limit")

	require.Empty(t, srv.All(), "commands and --help never contact the server")
}
