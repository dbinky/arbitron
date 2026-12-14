package main

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/identity"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// captureAliases registers only persisted or seed-produced identities. Paths
// below are explicitly fixture-owned; no prompt, user map or embedded text is
// eligible. Raw assertions and durable observers run before this function.
func captureAliases(t *testing.T, c parityCase, in caseInput, w *parityWorld, raw []byte, started, ended time.Time) parityAliases {
	t.Helper()
	a := parityAliases{Values: map[string]string{}, Paths: map[string]bool{}}
	paths := func(names ...string) {
		for _, name := range names {
			a.Paths[name] = true
		}
	}
	value := func(v, alias string) {
		if v != "" {
			a.Values[v] = alias
		}
	}
	stamp := func(at time.Time) {
		if at.IsZero() {
			return
		}
		value(at.UTC().Format(time.RFC3339Nano), "generated:timestamp")
		value(at.UTC().Format(time.RFC3339), "generated:timestamp")
		value(at.Format(time.RFC3339Nano), "generated:timestamp")
	}
	// Schedule mutations echo the service's nanosecond clock, while SQLite
	// independently writes whole-second timestamps. Validate the echo against
	// the actual request interval before registering only these named fields.
	requestStamp := func(text string) {
		at, err := time.Parse(time.RFC3339Nano, text)
		require.NoError(t, err)
		require.False(t, at.Before(started) || at.After(ended), "generated timestamp must belong to this request")
		value(text, "generated:timestamp")
	}
	switch c.Tool {
	case "schedule_create", "schedule_update", "schedule_get", "schedule_list":
		rows, err := w.ds.scheduleSvc.List(w.admin)
		require.NoError(t, err)
		for _, s := range rows {
			value(s.ID.String(), "schedule:"+s.WorkflowName)
			value(s.WorkflowID.String(), "workflow:"+s.WorkflowName)
			stamp(s.CreatedAt)
			stamp(s.UpdatedAt)
		}
		if c.Tool == "schedule_create" || c.Tool == "schedule_update" {
			var response struct{ CreatedAt, UpdatedAt string }
			require.NoError(t, decodeParityValue(raw, &response))
			if c.Tool == "schedule_create" {
				requestStamp(response.CreatedAt)
			}
			requestStamp(response.UpdatedAt)
		}
		prefix := "$."
		if c.Tool == "schedule_list" {
			prefix = "$.schedules[]."
		}
		for _, field := range []string{"id", "workflowId", "createdAt", "updatedAt"} {
			paths(prefix + field)
		}
	case "schedule_delete", "token_revoke":
		paths("$.id")
		value(in.Path["id"], "request:entity")
	case "schedule_run_now":
		paths("$.instanceId")
		var id string
		require.NoError(t, w.ds.db.QueryRow("SELECT id FROM instances ORDER BY rowid DESC LIMIT 1").Scan(&id))
		value(id, "result:run")
	case "workflow_transfer_ownership":
		paths("$.newOwner")
		value(w.userID.String(), "user:fixture")
	case "workflow_layout_retry", "instance_layout_retry":
		if strings.HasSuffix(c.Name, "/retry-success") {
			paths("$.savedRevision")
			value(w.memo["retry-revision"], "workflow:retry-revision")
		}
	case "interactive_abandon_session":
		paths("$.instanceId")
		value(in.Path["id"], "request:run")
	case "model_catalog_list", "model_catalog_refresh":
		view, err := w.ds.catalogStore.Snapshot(w.admin)
		require.NoError(t, err)
		for i, r := range view.Reports {
			require.Regexp(t, `^refresh-[0-9a-f]{16}$`, r.ID, "stored refresh report must use the real producer format")
			value(r.ID, fmt.Sprintf("refresh:%d", i))
			stamp(r.At)
		}
		if c.Tool == "model_catalog_refresh" {
			paths("$.id", "$.at")
			var response struct{ ID string }
			require.NoError(t, decodeParityValue(raw, &response))
			require.Contains(t, a.Values, response.ID, "response refresh id must be persisted")
		} else {
			paths("$.reports[].id", "$.reports[].at")
		}
	case "token_create":
		// The plaintext may be volatile only after it has proved the persisted hash,
		// returned prefix/id, subsequent metadata-only reads and secret-free log.
		var response struct {
			Plaintext string
			Token     struct{ ID, Prefix string }
		}
		require.NoError(t, decodeParityValue(raw, &response))
		require.True(t, regexp.MustCompile(`^arb_[0-9a-f]{12}_[0-9a-f]{64}$`).MatchString(response.Plaintext), "minted token format")
		rows, err := w.ds.tokenSvc.List(w.admin)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		stored := rows[0]
		require.True(t, stored.ID != uuid.Nil && stored.ID.String() == response.Token.ID, "minted token id must match stored row")
		require.True(t, identity.HashToken(response.Plaintext) == stored.TokenHash, "one-time plaintext must verify against stored hash")
		require.True(t, stored.Prefix == response.Token.Prefix && strings.HasPrefix(response.Plaintext, identity.TokenScheme+"_"+stored.Prefix+"_"), "minted prefix must match stored row and plaintext")
		mcp := w.mcpOK("token_list", map[string]any{})
		status, _, rest := doParityRequest(t, "GET", w.adminURL+"/api/v1/tokens", nil, "")
		require.Equal(t, 200, status)
		metadata, _ := json.Marshal(stored)
		log, err := os.ReadFile(w.ds.cfg.Logging.File)
		if !os.IsNotExist(err) {
			require.NoError(t, err)
		}
		for _, text := range []string{mcp, string(rest), string(metadata), string(log)} {
			require.False(t, strings.Contains(text, response.Plaintext), "one-time plaintext escaped into metadata or logs")
			require.False(t, strings.Contains(text, stored.TokenHash), "token hash escaped into metadata or logs")
		}
		value(stored.ID.String(), "token:created")
		value(stored.Prefix, "token:prefix")
		value(response.Plaintext, "token:one-time-plaintext")
		paths("$.token.id", "$.token.prefix", "$.plaintext")
	}
	return a
}
