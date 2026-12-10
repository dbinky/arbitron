package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	adapthttp "github.com/arbitron/arbitron/adapter/http"
	adaptmcp "github.com/arbitron/arbitron/adapter/mcp"
	adaptsqlite "github.com/arbitron/arbitron/adapter/sqlite"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/workflow"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// TestMaintenanceHold_WriteFence_Root is the HOLD-S3 root test. It drives the
// real composition root (initDomain, Start, the production router with the
// real auth middleware, and MCP over the real POST /mcp session) against the
// maintenance flag file: while the flag exists only the token it names may
// write workflows or libraries, over REST and over MCP, across a restart; a
// held start registers an id-less workflow without rewriting its manifest;
// and the scope, restore and pending-destination facts promotion must plan
// around are pinned against the shipped read and write surfaces.
func TestMaintenanceHold_WriteFence_Root(t *testing.T) {
	ctx := context.Background()

	root := t.TempDir()
	workspaceDir := filepath.Join(root, "workspaces")
	require.NoError(t, os.MkdirAll(workspaceDir, 0o700))
	flagPath := filepath.Join(root, "maintenance-hold")

	// Setup: boot the first stack through the real composition root, with the
	// initDomain call in this test body.
	s := &holdFenceStack{
		t:            t,
		workspaceDir: workspaceDir,
		flagPath:     flagPath,
		configPath:   maintenanceHoldConfig(t, root, workspaceDir, flagPath),
	}
	ds, err := initDomain(ctx, s.configPath)
	require.NoError(t, err)
	s.wireBooted(t, ds)

	// Setup: mint tokens A and B, keeping each plaintext and id.
	tokenA := s.mintToken(t, "fence-a")
	tokenB := s.mintToken(t, "fence-b")
	madeUpBearer := "arb_0123456789ab_0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	// Setup, fixtures made while clear.
	s.restCreate(t, holdFenceScriptManifest("fx", "fence fixture"), "", http.StatusCreated)
	s.restWriteFile(t, "fx", "ok.sh", []byte("printf 'ok\\n'\n"), "", http.StatusOK)
	s.restWriteFile(t, "fx", "notes.md", []byte("fx notes\n"), "", http.StatusOK)
	s.restWriteFile(t, "fx", ".notes", []byte("fx dotfile\n"), "", http.StatusOK)
	s.restWriteFile(t, "fx", "sub/layout.json", []byte(`{"panes":[]}`), "", http.StatusOK)
	sharedLibBytes := []byte("# shared fence lib file\n")
	privateLibBytes := []byte("# private fence lib file\n")
	s.restWriteLib(t, "shared", "hold-shared.md", sharedLibBytes, "", http.StatusOK)
	s.restWriteLib(t, "private", "hold-priv.md", privateLibBytes, "", http.StatusOK)

	// Setup, a paused run made while clear.
	s.restCreate(t, holdFenceTwoStepManifest, "", http.StatusCreated)
	s.restWriteFile(t, "two-step", "wait.sh", []byte("while [ ! -f release ]; do sleep 0.05; done\nprintf '{}\\n'\n"), "", http.StatusOK)
	s.restWriteFile(t, "two-step", "ok.sh", []byte("printf '{}\\n'\n"), "", http.StatusOK)
	pausedID := s.triggerAndWaitRunning(t, "two-step")
	code, _ := s.rest(http.MethodPost, "/api/v1/instances/"+pausedID.String()+"/pause", nil, "")
	require.Equal(t, http.StatusOK, code, "pausing the running row must be 2xx")
	releasePath := filepath.Join(workspaceDir, "users", localDefaultUser.String(), "two-step", "release")
	// Registered after the boot cleanups, so it runs before them: whatever
	// else fails, wait.sh must be able to return before the engine drains.
	t.Cleanup(func() { _ = os.WriteFile(releasePath, []byte("released"), 0o600) })
	require.NoError(t, os.WriteFile(releasePath, []byte("released"), 0o600))
	require.Eventually(t, func() bool {
		return s.row(t, pausedID).State == instance.StatePaused && !s.hasWalker(pausedID)
	}, 20*time.Second, 25*time.Millisecond, "the paused run must park with no walker once its node returns")

	fxNotes := []byte("fx notes\n")

	t.Run("clear admits every caller", func(t *testing.T) {
		for name, bearer := range map[string]string{
			"no bearer":      "",
			"bearer A":       tokenA.plaintext,
			"made-up bearer": madeUpBearer,
		} {
			s.restCreate(t, holdFenceTransformManifest("clear-"+strings.ReplaceAll(name, " ", "-"), "clear start"), bearer, http.StatusCreated)
		}
	})

	t.Run("no token is refused over REST, MCP and stdio, writing nothing", func(t *testing.T) {
		s.replaceFlag(t, holdFenceFlagBytes(tokenA.id.String()))
		before := s.fenceState()
		// The capture must see the fixture, not pass by capturing nothing.
		for _, key := range []string{
			"file:P:fx/workflow.json", "file:P:fx/notes.md", "file:P:fx/.notes",
			"file:P:fx/sub/layout.json", "file:P:_lib/hold-priv.md", "file:S:_lib/hold-shared.md",
		} {
			require.Contains(t, before, key, "the fenceState capture must see the fixture")
		}

		// REST: create, update, file write, file delete and delete.
		s.restCreate(t, holdFenceTransformManifest("refused-create", "refused"), "", http.StatusServiceUnavailable, "MAINTENANCE_HOLD")
		s.restUpdate(t, "fx", holdFenceScriptManifest("fx", "refused update"), "", http.StatusServiceUnavailable, "MAINTENANCE_HOLD")
		s.restWriteFile(t, "fx", ".notes", []byte("overwritten\n"), "", http.StatusServiceUnavailable, "MAINTENANCE_HOLD")
		s.restDeleteFile(t, "fx", ".notes", "", http.StatusServiceUnavailable, "MAINTENANCE_HOLD")
		s.rest(http.MethodDelete, "/api/v1/workflows/fx", nil, "")
		s.requireMaintenanceHold(t, "a refused delete")

		// MCP: workflow_create, workflow_rename, workflow_archive and a valid
		// workflow_group_upsert, plus @lib writes and deletes in both scopes.
		for _, call := range []struct {
			tool string
			args map[string]any
			text string
		}{
			{"workflow_create", map[string]any{"manifest": holdFenceTransformManifest("mcp-refused", "refused")}, workflow.ErrWriteFenced.Error()},
			{"workflow_rename", map[string]any{"name": "fx", "newName": "fx-2"}, workflow.ErrWriteFenced.Error()},
			{"workflow_archive", map[string]any{"name": "fx"}, workflow.ErrWriteFenced.Error()},
			{"workflow_group_upsert", map[string]any{"name": "fx", "group": holdFenceValidGroup}, workflow.ErrWriteFenced.Error()},
			{"workflow_write_file", map[string]any{"name": "@lib", "scope": "private", "path": "new-priv.md", "content": "nope"}, "failed to write library file"},
			{"workflow_write_file", map[string]any{"name": "@lib", "scope": "shared", "path": "new-shared.md", "content": "nope"}, "failed to write library file"},
			{"workflow_delete_file", map[string]any{"name": "@lib", "scope": "private", "path": "hold-priv.md"}, "failed to delete library file"},
			{"workflow_delete_file", map[string]any{"name": "@lib", "scope": "shared", "path": "hold-shared.md"}, "failed to delete library file"},
		} {
			isError, text := s.mcpCall(call.tool, call.args, "")
			require.True(t, isError, "%s must refuse while held", call.tool)
			require.Contains(t, text, call.text, "%s must carry its refusal text", call.tool)
		}

		require.Equal(t, before, s.fenceState(), "a refused caller must change nothing on disk")
	})

	t.Run("wrong token and stdio are refused the same way", func(t *testing.T) {
		before := s.fenceState()

		s.restCreate(t, holdFenceTransformManifest("refused-b", "refused"), tokenB.plaintext, http.StatusServiceUnavailable, "MAINTENANCE_HOLD")
		s.restUpdate(t, "fx", holdFenceScriptManifest("fx", "refused update b"), tokenB.plaintext, http.StatusServiceUnavailable, "MAINTENANCE_HOLD")
		s.restWriteFile(t, "fx", ".notes", []byte("overwritten\n"), tokenB.plaintext, http.StatusServiceUnavailable, "MAINTENANCE_HOLD")
		s.restDeleteFile(t, "fx", ".notes", tokenB.plaintext, http.StatusServiceUnavailable, "MAINTENANCE_HOLD")
		s.rest(http.MethodDelete, "/api/v1/workflows/fx", nil, tokenB.plaintext)
		s.requireMaintenanceHold(t, "a refused delete with bearer B")

		for _, call := range []struct {
			tool string
			args map[string]any
			text string
		}{
			{"workflow_create", map[string]any{"manifest": holdFenceTransformManifest("mcp-refused-b", "refused")}, workflow.ErrWriteFenced.Error()},
			{"workflow_rename", map[string]any{"name": "fx", "newName": "fx-3"}, workflow.ErrWriteFenced.Error()},
			{"workflow_archive", map[string]any{"name": "fx"}, workflow.ErrWriteFenced.Error()},
			{"workflow_group_upsert", map[string]any{"name": "fx", "group": holdFenceValidGroup}, workflow.ErrWriteFenced.Error()},
			{"workflow_write_file", map[string]any{"name": "@lib", "scope": "private", "path": "new-priv.md", "content": "nope"}, "failed to write library file"},
			{"workflow_write_file", map[string]any{"name": "@lib", "scope": "shared", "path": "new-shared.md", "content": "nope"}, "failed to write library file"},
			{"workflow_delete_file", map[string]any{"name": "@lib", "scope": "private", "path": "hold-priv.md"}, "failed to delete library file"},
			{"workflow_delete_file", map[string]any{"name": "@lib", "scope": "shared", "path": "hold-shared.md"}, "failed to delete library file"},
		} {
			isError, text := s.mcpCall(call.tool, call.args, tokenB.plaintext)
			require.True(t, isError, "%s must refuse token B", call.tool)
			require.Contains(t, text, call.text, "%s must carry its refusal text for token B", call.tool)
		}

		// The stdio MCP transport carries no token, so it cannot write while held.
		stdioCtx, err := s.ds.stdioContext(ctx)
		require.NoError(t, err)
		err = s.ds.workflowSvc.Create(stdioCtx, "stdio-probe", &workflow.Workflow{Name: "stdio-probe"})
		require.ErrorIs(t, err, workflow.ErrWriteFenced, "stdio carries no token and must be fenced")

		require.Equal(t, before, s.fenceState(), "a wrong token must change nothing on disk")
	})

	t.Run("the token writes through REST and MCP", func(t *testing.T) {
		// REST create, update, file write and file delete answer 2xx.
		updated := holdFenceTransformManifest("tok-wf", "updated by the token")
		s.restCreate(t, holdFenceTransformManifest("tok-wf", "created by the token"), tokenA.plaintext, http.StatusCreated)
		code, _ := s.rest(http.MethodPut, "/api/v1/workflows/tok-wf", []byte(updated), tokenA.plaintext)
		require.Equal(t, http.StatusOK, code, "the token's update must pass")

		fxNotes = []byte("notes rewritten by the token\n")
		s.restWriteFile(t, "fx", "notes.md", fxNotes, tokenA.plaintext, http.StatusOK)
		code, _ = s.rest(http.MethodDelete, "/api/v1/workflows/fx/files/.notes", nil, tokenA.plaintext)
		require.Equal(t, http.StatusNoContent, code, "the token's file delete must pass")

		// Each change is read back from disk.
		stored := s.storedManifest(t, "tok-wf")
		want := s.manifestFields(t, []byte(updated))
		require.Equal(t, want.name, stored.name)
		require.Equal(t, want.description, stored.description)
		require.Equal(t, want.nodes, stored.nodes)
		require.Equal(t, want.edges, stored.edges)
		require.NotEqual(t, uuid.Nil, stored.id, "a stored manifest carries a stamped id")
		require.NotEmpty(t, stored.revision, "a stored manifest carries a stamped revision")
		got, err := os.ReadFile(filepath.Join(workspaceDir, "users", localDefaultUser.String(), "fx", "notes.md"))
		require.NoError(t, err)
		require.Equal(t, string(fxNotes), string(got))
		_, err = os.Stat(filepath.Join(workspaceDir, "users", localDefaultUser.String(), "fx", ".notes"))
		require.True(t, os.IsNotExist(err), "the deleted dotfile must be absent")

		// MCP: create with a receipt, an @lib write and its delete, and a delete.
		isError, text := s.mcpCall("workflow_create", map[string]any{"manifest": holdFenceTransformManifest("mcp-tok", "created over mcp")}, tokenA.plaintext)
		require.False(t, isError, text)
		var receipt struct {
			Status string `json:"status"`
			Name   string `json:"name"`
		}
		require.NoError(t, json.Unmarshal([]byte(text), &receipt), "create receipt: %s", text)
		require.Equal(t, "created", receipt.Status)
		require.Equal(t, "mcp-tok", receipt.Name)

		isError, text = s.mcpCall("workflow_create", map[string]any{"manifest": holdFenceTransformManifest("mcp-tok", "created over mcp")}, tokenA.plaintext)
		require.True(t, isError, "the second create of the same name must fail")
		require.NotContains(t, text, `"status":"created"`, "a failed create yields no receipt")

		isError, text = s.mcpCall("workflow_write_file", map[string]any{"name": "@lib", "scope": "shared", "path": "tok-lib.md", "content": "token lib bytes"}, tokenA.plaintext)
		require.False(t, isError, text)
		got, err = os.ReadFile(filepath.Join(workspaceDir, "shared", "_lib", "tok-lib.md"))
		require.NoError(t, err)
		require.Equal(t, "token lib bytes", string(got))
		isError, text = s.mcpCall("workflow_delete_file", map[string]any{"name": "@lib", "scope": "shared", "path": "tok-lib.md"}, tokenA.plaintext)
		require.False(t, isError, text)
		_, err = os.Stat(filepath.Join(workspaceDir, "shared", "_lib", "tok-lib.md"))
		require.True(t, os.IsNotExist(err), "the deleted library file must be absent")

		isError, text = s.mcpCall("workflow_delete", map[string]any{"name": "mcp-tok"}, tokenA.plaintext)
		require.False(t, isError, text)
		_, err = os.Stat(filepath.Join(workspaceDir, "users", localDefaultUser.String(), "mcp-tok"))
		require.True(t, os.IsNotExist(err), "the deleted workflow folder must be absent")
	})

	t.Run("revoking the token fences the same MCP session", func(t *testing.T) {
		isError, text := s.mcpCall("workflow_write_file", map[string]any{"name": "fx", "path": "revoked.md", "content": "written while valid"}, tokenA.plaintext)
		require.False(t, isError, text)

		code, _ := s.rest(http.MethodDelete, "/api/v1/tokens/"+tokenA.id.String(), nil, "")
		require.Equal(t, http.StatusNoContent, code, "revoking a token is 2xx while held")

		isError, text = s.mcpCall("workflow_write_file", map[string]any{"name": "fx", "path": "revoked.md", "content": "written while valid"}, tokenA.plaintext)
		require.True(t, isError, "the same session with a revoked token must be refused")
		require.Contains(t, text, workflow.ErrWriteFenced.Error())

		s.rest(http.MethodPut, "/api/v1/workflows/fx/files/revoked.md", []byte("overwritten\n"), tokenA.plaintext)
		s.requireMaintenanceHold(t, "a REST write with a revoked bearer is held, not 401")
		code, _ = s.rest(http.MethodGet, "/api/v1/workflows/fx", nil, tokenA.plaintext)
		require.Equal(t, http.StatusOK, code, "a revoked bearer still reads as the local admin")
		got, err := os.ReadFile(filepath.Join(workspaceDir, "users", localDefaultUser.String(), "fx", "revoked.md"))
		require.NoError(t, err)
		require.Equal(t, "written while valid", string(got), "the refused write must not change the file")
	})

	t.Run("a malformed flag names nobody, a well-formed one names C without a restart", func(t *testing.T) {
		tokenC := s.mintToken(t, "fence-c")

		bad := map[string][]byte{
			"empty object":      []byte("{}\n"),
			"invalid json":      []byte("{\"by\":\n"),
			"plaintext token":   holdFenceFlagBytes(tokenC.plaintext),
			"upper-case id":     holdFenceFlagBytes(strings.ToUpper(tokenC.id.String())),
			"TOKEN_ID key":      []byte(`{"TOKEN_ID":"` + tokenC.id.String() + `"}`),
			"two token_id keys": []byte(`{"token_id":"` + tokenB.id.String() + `","token_id":"` + tokenC.id.String() + `"}`),
			"empty file":        {},
		}
		for name, content := range bad {
			s.replaceFlag(t, content)
			code, body := s.rest(http.MethodPost, "/api/v1/workflows", []byte(holdFenceTransformManifest("malformed-probe", "probe")), tokenC.plaintext)
			require.Equal(t, http.StatusServiceUnavailable, code, "flag variant %q: %s", name, body)
			require.Equal(t, "MAINTENANCE_HOLD", restErrorCode(t, body), "flag variant %q", name)
		}

		s.replaceFlag(t, holdFenceFlagBytes(tokenC.id.String()))
		s.restCreate(t, holdFenceTransformManifest("malformed-probe", "probe"), tokenC.plaintext, http.StatusCreated)
		s.flagToken = tokenC
	})

	t.Run("reads and non-workflow writes still work while held", func(t *testing.T) {
		// Reads.
		code, body := s.rest(http.MethodGet, "/api/v1/workflows", nil, "")
		require.Equal(t, http.StatusOK, code)
		var list []map[string]any
		require.NoError(t, json.Unmarshal(body, &list))
		found := false
		for _, row := range list {
			if row["name"] == "fx" {
				found = true
			}
		}
		require.True(t, found, "the list must still name fx")

		code, body = s.rest(http.MethodGet, "/api/v1/workflows/fx", nil, "")
		require.Equal(t, http.StatusOK, code)
		var def struct {
			Name string `json:"name"`
		}
		require.NoError(t, json.Unmarshal(body, &def))
		require.Equal(t, "fx", def.Name)

		code, body = s.rest(http.MethodGet, "/api/v1/workflows/fx/files/notes.md", nil, "")
		require.Equal(t, http.StatusOK, code)
		require.Equal(t, string(fxNotes), string(body))

		code, body = s.rest(http.MethodPost, "/api/v1/workflows/fx/validate", nil, "")
		require.Equal(t, http.StatusOK, code)
		var validation struct {
			Valid  bool `json:"valid"`
			Errors []struct {
				Severity string `json:"severity"`
			} `json:"errors"`
		}
		require.NoError(t, json.Unmarshal(body, &validation))
		require.True(t, validation.Valid)
		for _, e := range validation.Errors {
			require.Equal(t, "warning", e.Severity, "no hard finding may appear: %s", body)
		}

		isError, _ := s.mcpCall("workflow_get", map[string]any{"name": "fx"}, "")
		require.False(t, isError)
		isError, text := s.mcpCall("workflow_read_file", map[string]any{"name": "@lib", "path": "hold-shared.md"}, "")
		require.False(t, isError)
		require.Equal(t, string(sharedLibBytes), text)

		// Other writes: tokens mint and revoke; a trigger queues.
		tokenD := s.mintToken(t, "fence-d")
		code, _ = s.rest(http.MethodDelete, "/api/v1/tokens/"+tokenD.id.String(), nil, "")
		require.Equal(t, http.StatusNoContent, code, "revoking is 2xx while held")

		code, body = s.rest(http.MethodPost, "/api/v1/workflows/fx/trigger", nil, "")
		require.Equal(t, http.StatusAccepted, code, "a trigger is accepted while held: %s", body)
		var trig struct {
			InstanceID string `json:"instanceId"`
			State      string `json:"state"`
		}
		require.NoError(t, json.Unmarshal(body, &trig))
		require.Equal(t, "queued", trig.State)
		fxRun, err := uuid.Parse(trig.InstanceID)
		require.NoError(t, err)
		require.Equal(t, instance.StateQueued, s.row(t, fxRun).State)
		require.Never(t, func() bool {
			return s.row(t, fxRun).State != instance.StateQueued
		}, 2*time.Second, 50*time.Millisecond, "the held queue must not admit the row")
		s.fxRun = fxRun
	})

	t.Run("a rollback delete is refused for running instances, not by the fence", func(t *testing.T) {
		bearer := s.flagToken.plaintext
		s.restCreate(t, holdFenceTransformManifest("busy", "rollback fixture"), bearer, http.StatusCreated)
		code, body := s.rest(http.MethodPost, "/api/v1/workflows/busy/trigger", nil, bearer)
		require.Equal(t, http.StatusAccepted, code, "body: %s", body)

		code, body = s.rest(http.MethodDelete, "/api/v1/workflows/busy", nil, bearer)
		require.Equal(t, http.StatusConflict, code, "today's running-instances answer, not the fence and not 2xx: %s", body)
		require.Equal(t, "CONFLICT", restErrorCode(t, body))
		_, err := os.Stat(filepath.Join(workspaceDir, "users", localDefaultUser.String(), "busy", "workflow.json"))
		require.NoError(t, err, "the refused delete must leave the folder on disk")
	})

	t.Run("an explicit resume runs while held", func(t *testing.T) {
		require.Equal(t, instance.StatePaused, s.row(t, pausedID).State)
		require.False(t, s.hasWalker(pausedID), "the parked run lists no walker")

		code, body := s.rest(http.MethodPost, "/api/v1/instances/"+pausedID.String()+"/resume", nil, "")
		require.Equal(t, http.StatusOK, code, "body: %s", body)
		require.Eventually(t, func() bool {
			return s.row(t, pausedID).State == instance.StateCompleted
		}, 20*time.Second, 25*time.Millisecond, "the resumed run must complete")
		execs, err := s.ds.nodeExecRepo.ListByInstance(ctx, pausedID)
		require.NoError(t, err)
		nodes := map[string]bool{}
		for _, e := range execs {
			nodes[e.NodeID] = true
		}
		require.True(t, nodes["w1"], "the first node has an execution record")
		require.True(t, nodes["w2"], "the second node has an execution record")

		_, err = os.Stat(s.flagPath)
		require.NoError(t, err, "the flag file still exists")
		require.Equal(t, instance.StateQueued, s.row(t, s.fxRun).State, "the fx row is still queued")
	})

	t.Run("a held restart keeps the fence and the token", func(t *testing.T) {
		s.restart(t)
		s.restCreate(t, holdFenceTransformManifest("restart-probe", "probe"), "", http.StatusServiceUnavailable, "MAINTENANCE_HOLD")
		s.restCreate(t, holdFenceTransformManifest("restart-tok", "created after the restart"), s.flagToken.plaintext, http.StatusCreated)
		code, body := s.rest(http.MethodGet, "/api/v1/workflows/fx/files/notes.md", nil, "")
		require.Equal(t, http.StatusOK, code)
		require.Equal(t, string(fxNotes), string(body), "the file read returns the bytes last written")
	})

	// The held-backfill and scope cases run on a second stack with its own
	// directories; it stays up for the "taken" case, so it is booted on the
	// parent test with its flag already present.
	secondRoot := t.TempDir()
	secondWorkspace := filepath.Join(secondRoot, "workspaces")
	require.NoError(t, os.MkdirAll(secondWorkspace, 0o700))
	secondFlag := filepath.Join(secondRoot, "maintenance-hold")
	require.NoError(t, os.WriteFile(secondFlag, holdFenceFlagBytes(""), 0o600))
	// legacy goes on disk BEFORE the second stack's first initDomain, so its
	// held start boots against an id-less private workflow.
	legacyDir := filepath.Join(secondWorkspace, "users", localDefaultUser.String(), "legacy")
	require.NoError(t, os.MkdirAll(legacyDir, 0o700))
	legacyBytes := []byte(holdFenceLegacyManifest)
	require.NoError(t, os.WriteFile(filepath.Join(legacyDir, "workflow.json"), legacyBytes, 0o600))
	second := holdFenceBoot(t, secondRoot, secondWorkspace, secondFlag)
	s.second = second

	t.Run("two held starts register without rewriting, a clear start stores the id", func(t *testing.T) {
		got, err := os.ReadFile(filepath.Join(legacyDir, "workflow.json"))
		require.NoError(t, err)
		require.Equal(t, string(legacyBytes), string(got), "a held start must not rewrite the manifest")
		registry := second.registry(t)
		entry, err := registry.Resolve(ctx, "legacy")
		require.NoError(t, err, "the held backfill must register the name")
		require.NotEqual(t, uuid.Nil, entry.ID)
		wf, err := second.ds.workflowSvc.Load(adminCtxForLocalUser(t, second.ds), "legacy")
		require.NoError(t, err)
		require.Equal(t, entry.ID, wf.ID, "a load adopts the registered id without writing")
		id, started, err := second.ds.eng.Trigger(adminCtxForLocalUser(t, second.ds), "legacy", map[string]any{}, "normal")
		require.NoError(t, err, "a held trigger needs the registry row the backfill created")
		require.False(t, started)
		require.Equal(t, instance.StateQueued, second.row(t, id).State)

		// A second held start: still identical bytes, still the same id.
		second.restart(t)
		got, err = os.ReadFile(filepath.Join(legacyDir, "workflow.json"))
		require.NoError(t, err)
		require.Equal(t, string(legacyBytes), string(got), "the second held start must not rewrite the manifest either")
		entry2, err := second.registry(t).Resolve(ctx, "legacy")
		require.NoError(t, err)
		require.Equal(t, entry.ID, entry2.ID)

		// The scope fixtures go on disk before the clear start.
		holdFenceWriteSharedFallback(t, secondWorkspace)

		// A clear start: the manifest now carries the same id, and the queued
		// row the held starts left behind runs.
		second.close(t)
		require.NoError(t, os.Remove(secondFlag))
		second.bootAgain(t)
		got, err = os.ReadFile(filepath.Join(legacyDir, "workflow.json"))
		require.NoError(t, err)
		stored := second.manifestFields(t, got)
		authored := second.manifestFields(t, legacyBytes)
		require.Equal(t, entry.ID, stored.id, "the clear start stores the id the held start registered")
		require.Equal(t, authored.name, stored.name)
		require.Equal(t, authored.description, stored.description)
		require.Equal(t, authored.nodes, stored.nodes)
		require.Equal(t, authored.edges, stored.edges)
		require.Eventually(t, func() bool {
			return second.row(t, id).State == instance.StateCompleted
		}, 20*time.Second, 25*time.Millisecond, "the queued row must run on the clear start")

		// Case scope, file fallback: a private workflow and a shared workflow of
		// one name; the manifest is the private one, the file falls back.
		code, body := second.rest(http.MethodGet, "/api/v1/workflows/dup", nil, "")
		require.Equal(t, http.StatusOK, code)
		var dupDef struct {
			Description string `json:"description"`
		}
		require.NoError(t, json.Unmarshal(body, &dupDef))
		require.Equal(t, "private copy", dupDef.Description, "the manifest read returns the private copy")
		code, body = second.rest(http.MethodGet, "/api/v1/workflows/dup/files/only-shared.md", nil, "")
		require.Equal(t, http.StatusOK, code)
		require.Equal(t, "shared only file", string(body), "a supporting file falls back per file")

		// Case scope, fallback without a shared manifest: a shared folder with
		// a supporting file and no workflow.json is still read by fallback.
		code, body = second.rest(http.MethodGet, "/api/v1/workflows/half", nil, "")
		require.Equal(t, http.StatusOK, code)
		var halfDef struct {
			Description string `json:"description"`
		}
		require.NoError(t, json.Unmarshal(body, &halfDef))
		require.Equal(t, "private half", halfDef.Description, "the manifest read returns the private copy")
		code, _ = second.rest(http.MethodGet, "/api/v1/workflows/half?workflowScope=shared", nil, "")
		require.Equal(t, http.StatusNotFound, code, "the shared scope lists no half")
		code, body = second.rest(http.MethodGet, "/api/v1/workflows/half/files/stray.md", nil, "")
		require.Equal(t, http.StatusOK, code)
		require.Equal(t, "shared stray bytes", string(body))
	})

	t.Run("restore bytes MCP cannot carry are lossy", func(t *testing.T) {
		// While clear, over the real POST /mcp.
		require.NoError(t, os.Remove(s.flagPath))
		rawBytes := []byte{0x61, 0xff, 0xfe, 0x62}
		s.restWriteFile(t, "fx", "raw.bin", rawBytes, "", http.StatusOK)
		code, body := s.rest(http.MethodGet, "/api/v1/workflows/fx/files/raw.bin", nil, "")
		require.Equal(t, http.StatusOK, code)
		require.Equal(t, rawBytes, body)

		isError, text := s.mcpCall("workflow_read_file", map[string]any{"name": "fx", "path": "raw.bin"}, "")
		require.False(t, isError)
		require.Contains(t, text, "�", "the MCP read returns replacement characters")
		require.NotEqual(t, rawBytes, []byte(text), "the MCP text differs from the stored bytes")
		isError, _ = s.mcpCall("workflow_write_file", map[string]any{"name": "fx", "path": "raw.bin", "content": text}, "")
		require.False(t, isError)
		got, err := os.ReadFile(filepath.Join(workspaceDir, "users", localDefaultUser.String(), "fx", "raw.bin"))
		require.NoError(t, err)
		require.Equal(t, []byte(text), got, "writing the MCP text back changes the bytes on disk")
		isError, text2 := s.mcpCall("workflow_read_file", map[string]any{"name": "fx", "path": "raw.bin"}, "")
		require.False(t, isError)
		require.Equal(t, text, text2, "a second MCP read equals the first")

		// The same for a shared @lib file seeded on disk with those bytes.
		require.NoError(t, os.WriteFile(filepath.Join(workspaceDir, "shared", "_lib", "raw-lib.bin"), rawBytes, 0o600))
		isError, text = s.mcpCall("workflow_read_file", map[string]any{"name": "@lib", "path": "raw-lib.bin"}, "")
		require.False(t, isError)
		require.Contains(t, text, "�")
		require.NotEqual(t, rawBytes, []byte(text))
		isError, _ = s.mcpCall("workflow_write_file", map[string]any{"name": "@lib", "scope": "shared", "path": "raw-lib.bin", "content": text}, "")
		require.False(t, isError)
		got, err = os.ReadFile(filepath.Join(workspaceDir, "shared", "_lib", "raw-lib.bin"))
		require.NoError(t, err)
		require.Equal(t, []byte(text), got)
		isError, text2 = s.mcpCall("workflow_read_file", map[string]any{"name": "@lib", "path": "raw-lib.bin"}, "")
		require.False(t, isError)
		require.Equal(t, text, text2)
	})

	t.Run("a file over the write limit can be deleted but not restored", func(t *testing.T) {
		big := bytes.Repeat([]byte("a"), (10<<20)+1)
		fxBig := filepath.Join(workspaceDir, "users", localDefaultUser.String(), "fx", "big.bin")
		require.NoError(t, os.WriteFile(fxBig, big, 0o600))
		libBig := filepath.Join(workspaceDir, "shared", "_lib", "big-lib.bin")
		require.NoError(t, os.WriteFile(libBig, big, 0o600))

		code, body := s.rest(http.MethodGet, "/api/v1/workflows/fx/files/big.bin", nil, "")
		require.Equal(t, http.StatusOK, code)
		require.Equal(t, big, body, "the REST read returns the whole file")

		isError, text := s.mcpCall("workflow_write_file", map[string]any{"name": "fx", "path": "big.bin", "content": string(big)}, "")
		require.True(t, isError, "the MCP write of over-limit content is refused")
		require.Contains(t, text, "content too large")
		isError, text = s.mcpCall("workflow_write_file", map[string]any{"name": "@lib", "scope": "shared", "path": "big-lib.bin", "content": string(big)}, "")
		require.True(t, isError)
		require.Contains(t, text, "content too large")

		code, _ = s.rest(http.MethodPut, "/api/v1/workflows/fx/files/big.bin", big, "")
		require.Equal(t, http.StatusBadRequest, code, "the REST write of over-limit content is refused by the body limit")
		code, _ = s.rest(http.MethodPut, "/api/v1/workflows/@lib/files/big-lib.bin?scope=shared", big, "")
		require.Equal(t, http.StatusBadRequest, code)

		got, err := os.ReadFile(fxBig)
		require.NoError(t, err)
		require.Equal(t, big, got, "the supporting file is unchanged")
		got, err = os.ReadFile(libBig)
		require.NoError(t, err)
		require.Equal(t, big, got, "the library file is unchanged")

		// The deletion with no restore the rule stops.
		isError, text = s.mcpCall("workflow_delete_file", map[string]any{"name": "fx", "path": "big.bin"}, "")
		require.False(t, isError, text)
		_, err = os.Stat(fxBig)
		require.True(t, os.IsNotExist(err), "the over-limit supporting file is gone for good")
	})

	t.Run("a name owned elsewhere is invisible but not creatable", func(t *testing.T) {
		otherUser := uuid.MustParse("00000000-0000-0000-0000-0000000000ee")
		takenDir := filepath.Join(secondWorkspace, "users", otherUser.String(), "taken")
		require.NoError(t, os.MkdirAll(takenDir, 0o700))
		takenBytes := []byte(`{"name":"taken","description":"another owner's workflow","inputs":[]}` + "\n")
		require.NoError(t, os.WriteFile(filepath.Join(takenDir, "workflow.json"), takenBytes, 0o600))
		entry := workflow.RegistryEntry{ID: uuid.New(), Name: "taken", Scope: workflow.ScopePrivate, OwnerID: otherUser}
		require.NoError(t, second.registry(t).Register(ctx, entry))

		code, _ := second.rest(http.MethodGet, "/api/v1/workflows/taken", nil, "")
		require.Equal(t, http.StatusNotFound, code, "another owner's private workflow is not visible")
		code, _ = second.rest(http.MethodPost, "/api/v1/workflows", []byte(holdFenceTransformManifest("taken", "a local take-over")), "")
		require.Equal(t, http.StatusConflict, code, "the globally unique name is refused as already existing, not 201")
		got, err := os.ReadFile(filepath.Join(takenDir, "workflow.json"))
		require.NoError(t, err)
		require.Equal(t, string(takenBytes), string(got), "the other owner's folder is byte-identical")
		// The test never deletes "taken": a recorded not-found authorizes no
		// rollback deletion, because the name resolves in the registry.
	})

	t.Run("a pending destination answers pending for reads and writes", func(t *testing.T) {
		// Held again, naming C.
		s.replaceFlag(t, holdFenceFlagBytes(s.flagToken.id.String()))
		bearer := s.flagToken.plaintext
		s.restCreate(t, holdFenceTransformManifest("pend", "pending fixture"), bearer, http.StatusCreated)
		s.restWriteFile(t, "pend", "notes.md", []byte("pend notes\n"), bearer, http.StatusOK)

		owner := workflow.Private(localDefaultUser)
		_, err := s.ds.layout.journal.BeginRelocation(ctx, owner, "pend", owner, "pend-dst", uuid.New())
		require.NoError(t, err)

		// Reads: both endpoints answer pending, never not-found, never stale.
		for _, name := range []string{"pend", "pend-dst"} {
			code, body := s.rest(http.MethodGet, "/api/v1/workflows/"+name, nil, bearer)
			require.Equal(t, http.StatusServiceUnavailable, code, "body: %s", body)
			require.Equal(t, "UNAVAILABLE", restErrorCode(t, body))
			isError, text := s.mcpCall("workflow_get", map[string]any{"name": name}, bearer)
			require.True(t, isError)
			require.Equal(t, "workflow destination is awaiting durable mutation recovery; retry shortly", text)
		}

		// The existing endpoint: the file is still readable, the writes answer
		// pending for the token and held for everybody else, and nothing changes.
		code, body := s.rest(http.MethodGet, "/api/v1/workflows/pend/files/notes.md", nil, bearer)
		require.Equal(t, http.StatusOK, code)
		require.Equal(t, "pend notes\n", string(body))
		pendManifest, err := os.ReadFile(filepath.Join(workspaceDir, "users", localDefaultUser.String(), "pend", "workflow.json"))
		require.NoError(t, err)

		s.rest(http.MethodPut, "/api/v1/workflows/pend", []byte(holdFenceTransformManifest("pend", "must not land")), bearer)
		s.requireUnavailable(t, "the token's write to the pending endpoint")
		s.rest(http.MethodPut, "/api/v1/workflows/pend/files/notes.md", []byte("overwritten\n"), bearer)
		s.requireUnavailable(t, "the token's file write to the pending endpoint")
		s.rest(http.MethodPut, "/api/v1/workflows/pend", []byte(holdFenceTransformManifest("pend", "must not land")), "")
		s.requireMaintenanceHold(t, "a no-bearer write to a pending destination is held first")
		s.rest(http.MethodPut, "/api/v1/workflows/pend/files/notes.md", []byte("overwritten\n"), "")
		s.requireMaintenanceHold(t, "a no-bearer file write to a pending destination is held first")

		got, err := os.ReadFile(filepath.Join(workspaceDir, "users", localDefaultUser.String(), "pend", "notes.md"))
		require.NoError(t, err)
		require.Equal(t, "pend notes\n", string(got), "the pending destination's file is unchanged")
		got, err = os.ReadFile(filepath.Join(workspaceDir, "users", localDefaultUser.String(), "pend", "workflow.json"))
		require.NoError(t, err)
		require.Equal(t, string(pendManifest), string(got))

		// The absent endpoint: the target probe runs before settlement, so a
		// write answers not-found for the token while a no-bearer write is held.
		s.rest(http.MethodPut, "/api/v1/workflows/pend-dst", []byte(holdFenceTransformManifest("pend-dst", "must not land")), bearer)
		s.requireNotFound(t, "the token's write to the absent endpoint")
		s.rest(http.MethodPut, "/api/v1/workflows/pend-dst/files/notes.md", []byte("overwritten\n"), bearer)
		s.requireNotFound(t, "the token's file write to the absent endpoint")
		s.rest(http.MethodPut, "/api/v1/workflows/pend-dst", []byte(holdFenceTransformManifest("pend-dst", "must not land")), "")
		s.requireMaintenanceHold(t, "a no-bearer write to the absent endpoint is held first")
		s.rest(http.MethodPut, "/api/v1/workflows/pend-dst/files/notes.md", []byte("overwritten\n"), "")
		s.requireMaintenanceHold(t, "a no-bearer file write to the absent endpoint is held first")
		_, err = os.Stat(filepath.Join(workspaceDir, "users", localDefaultUser.String(), "pend-dst"))
		require.True(t, os.IsNotExist(err), "no pend-dst folder may exist")

		// After a restart the intent is still undecided: boot cannot settle it.
		s.restart(t)
		matches, err := filepath.Glob(filepath.Join(workspaceDir, ".arbitron-layout-journal", "relocations", "*.json"))
		require.NoError(t, err)
		require.NotEmpty(t, matches, "the intent file must survive the restart")

		for _, name := range []string{"pend", "pend-dst"} {
			code, body := s.rest(http.MethodGet, "/api/v1/workflows/"+name, nil, bearer)
			require.Equal(t, http.StatusServiceUnavailable, code)
			require.Equal(t, "UNAVAILABLE", restErrorCode(t, body))
			isError, text := s.mcpCall("workflow_get", map[string]any{"name": name}, bearer)
			require.True(t, isError)
			require.Equal(t, "workflow destination is awaiting durable mutation recovery; retry shortly", text)
		}
		s.rest(http.MethodPut, "/api/v1/workflows/pend", []byte(holdFenceTransformManifest("pend", "must not land")), bearer)
		s.requireUnavailable(t, "the token's write to the pending endpoint after the restart")
		s.rest(http.MethodPut, "/api/v1/workflows/pend-dst", []byte(holdFenceTransformManifest("pend-dst", "must not land")), bearer)
		s.requireNotFound(t, "the token's write to the absent endpoint after the restart")
		got, err = os.ReadFile(filepath.Join(workspaceDir, "users", localDefaultUser.String(), "pend", "notes.md"))
		require.NoError(t, err)
		require.Equal(t, "pend notes\n", string(got))
		_, err = os.Stat(filepath.Join(workspaceDir, "users", localDefaultUser.String(), "pend-dst"))
		require.True(t, os.IsNotExist(err), "no pend-dst folder may exist after the restart")
	})

	t.Run("removing the flag reopens writes without a restart", func(t *testing.T) {
		require.NoError(t, os.Remove(s.flagPath))
		s.restCreate(t, holdFenceTransformManifest("after-clear", "created once the flag is gone"), "", http.StatusCreated)
	})

	t.Run("an unset hold path ignores the flag file", func(t *testing.T) {
		// A file naming no token exists at the path the first stack used.
		require.NoError(t, os.WriteFile(flagPath, []byte("{\"by\":\"unset\",\"reason\":\"not configured\"}\n"), 0o600))
		thirdRoot := t.TempDir()
		thirdWorkspace := filepath.Join(thirdRoot, "workspaces")
		require.NoError(t, os.MkdirAll(thirdWorkspace, 0o700))
		third := holdFenceBoot(t, thirdRoot, thirdWorkspace, "")
		third.restCreate(t, holdFenceTransformManifest("no-flag-path", "created with no hold path"), "", http.StatusCreated)
	})
}

// holdFenceToken is one minted API token: its id (as the flag file names it)
// and its plaintext (as a caller presents it).
type holdFenceToken struct {
	id        uuid.UUID
	plaintext string
}

// holdFenceStack drives one real composition root: initDomain, Start, the
// production router with the real auth middleware, and one MCP session over
// the real POST /mcp route. Every request in the root test goes through the
// router, so the identity the middleware attaches is what the handlers and
// tools see.
type holdFenceStack struct {
	t            *testing.T
	ds           *domainStack
	workspaceDir string
	flagPath     string
	configPath   string
	router       http.Handler
	session      string
	mcpID        int
	mcpMu        sync.Mutex
	// flagToken is the token the flag file currently names.
	flagToken holdFenceToken
	// fxRun is the row the trigger of fx queued while held.
	fxRun uuid.UUID
	// second points at the second stack once booted; the held-backfill and
	// scope cases share it.
	second *holdFenceStack
	// lastRestCode and lastRestBody record the most recent bare rest call, so
	// the assertion helpers can name what they check.
	lastRestCode int
	lastRestBody []byte
}

// holdFenceBoot writes the real composition-root config on the given
// directories and boots the stack. An empty flagPath omits
// queue.holdflagpath; the flag file itself, when used, is created by the test.
func holdFenceBoot(t *testing.T, root, workspaceDir, flagPath string) *holdFenceStack {
	t.Helper()
	s := &holdFenceStack{
		t:            t,
		workspaceDir: workspaceDir,
		flagPath:     flagPath,
		configPath:   maintenanceHoldConfig(t, root, workspaceDir, flagPath),
	}
	s.bootAgain(t)
	return s
}

// bootAgain runs initDomain and Start on the stack's config, then rebuilds the
// router and opens a fresh MCP session. The boot cleanup is registered on the
// stack's own parent test (s.t), never on a subtest's t: a stack that a
// subtest restarts must survive that subtest's cleanup.
func (s *holdFenceStack) bootAgain(t *testing.T) {
	t.Helper()
	ds, err := initDomain(context.Background(), s.configPath)
	require.NoError(t, err)
	s.wireBooted(t, ds)
}

// wireBooted finishes a boot: it registers the close cleanup on the stack's
// own parent test, starts the stack, and rebuilds the router and the MCP
// session on the freshly built domain stack.
func (s *holdFenceStack) wireBooted(t *testing.T, ds *domainStack) {
	t.Helper()
	s.ds = ds
	s.t.Cleanup(func() { ds.Close(context.Background()) })
	ds.disableAutomaticDiscovery()
	require.NoError(t, ds.Start(context.Background()))

	mcpSrv := adaptmcp.NewServerWithDeps("arbitron", "test", ds.mcpDeps())
	adaptmcp.RegisterAllTools(mcpSrv)
	deps := ds.httpDeps()
	deps.MCPHandler = mcpSrv.HTTPHandler()
	s.router = adapthttp.NewRouterFromDeps(deps)
	s.initMCPSession(t)
}

// restart closes the stack and boots it again on the same config.
func (s *holdFenceStack) restart(t *testing.T) {
	t.Helper()
	s.ds.Close(context.Background())
	s.bootAgain(t)
}

// close closes the stack without booting again.
func (s *holdFenceStack) close(t *testing.T) {
	t.Helper()
	s.ds.Close(context.Background())
}

// rest serves one request through the real router. An empty bearer sends no
// Authorization header. It records the status and body for the assertion
// helpers.
func (s *holdFenceStack) rest(method, target string, body []byte, bearer string) (int, []byte) {
	s.t.Helper()
	var req *http.Request
	if body == nil {
		req = httptest.NewRequest(method, target, nil)
	} else {
		req = httptest.NewRequest(method, target, bytes.NewReader(body))
	}
	if body != nil && !strings.Contains(target, "/files/") {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	w := httptest.NewRecorder()
	s.router.ServeHTTP(w, req)
	s.lastRestCode = w.Code
	s.lastRestBody = w.Body.Bytes()
	return w.Code, w.Body.Bytes()
}

// restErrorCode decodes the shared error envelope's code.
func restErrorCode(t *testing.T, body []byte) string {
	t.Helper()
	var out struct {
		Code string `json:"code"`
	}
	require.NoError(t, json.Unmarshal(body, &out), "body: %s", body)
	return out.Code
}

// requireMaintenanceHold asserts the last recorded rest answer is the fence's
// 503 with the MAINTENANCE_HOLD code and the fixed client-safe message.
func (s *holdFenceStack) requireMaintenanceHold(t *testing.T, what string) {
	t.Helper()
	require.Equal(t, http.StatusServiceUnavailable, s.lastRestCode, "%s must be refused by the fence", what)
	require.Equal(t, "MAINTENANCE_HOLD", restErrorCode(t, s.lastRestBody), "%s: %s", what, s.lastRestBody)
	var out struct {
		Error string `json:"error"`
	}
	require.NoError(t, json.Unmarshal(s.lastRestBody, &out))
	require.Equal(t, "workflow and library writes are held for maintenance", out.Error)
}

// requireUnavailable asserts the last recorded rest answer is the pending
// destination's 503 UNAVAILABLE.
func (s *holdFenceStack) requireUnavailable(t *testing.T, what string) {
	t.Helper()
	require.Equal(t, http.StatusServiceUnavailable, s.lastRestCode, "%s must answer pending", what)
	require.Equal(t, "UNAVAILABLE", restErrorCode(t, s.lastRestBody), "%s: %s", what, s.lastRestBody)
}

// requireNotFound asserts the last recorded rest answer is 404.
func (s *holdFenceStack) requireNotFound(t *testing.T, what string) {
	t.Helper()
	require.Equal(t, http.StatusNotFound, s.lastRestCode, "%s must answer not-found", what)
}

// restCreate creates a workflow over REST and asserts both the status and,
// when wantCode is set, the error code and the fixed message.
func (s *holdFenceStack) restCreate(t *testing.T, manifest, bearer string, wantStatus int, wantCode ...string) {
	t.Helper()
	code, body := s.rest(http.MethodPost, "/api/v1/workflows", []byte(manifest), bearer)
	require.Equal(t, wantStatus, code, "create: %s", body)
	if len(wantCode) > 0 {
		require.Equal(t, wantCode[0], restErrorCode(t, body))
		var out struct {
			Error string `json:"error"`
		}
		require.NoError(t, json.Unmarshal(body, &out))
		require.Equal(t, "workflow and library writes are held for maintenance", out.Error)
	}
}

// restUpdate updates a workflow over REST with the same assertion shape.
func (s *holdFenceStack) restUpdate(t *testing.T, name, manifest, bearer string, wantStatus int, wantCode ...string) {
	t.Helper()
	code, body := s.rest(http.MethodPut, "/api/v1/workflows/"+name, []byte(manifest), bearer)
	require.Equal(t, wantStatus, code, "update %s: %s", name, body)
	if len(wantCode) > 0 {
		require.Equal(t, wantCode[0], restErrorCode(t, body))
		var out struct {
			Error string `json:"error"`
		}
		require.NoError(t, json.Unmarshal(body, &out))
		require.Equal(t, "workflow and library writes are held for maintenance", out.Error)
	}
}

// restWriteFile writes a supporting file over REST.
func (s *holdFenceStack) restWriteFile(t *testing.T, name, path string, data []byte, bearer string, wantStatus int, wantCode ...string) {
	t.Helper()
	code, body := s.rest(http.MethodPut, "/api/v1/workflows/"+name+"/files/"+path, data, bearer)
	require.Equal(t, wantStatus, code, "write %s/%s: %s", name, path, body)
	if len(wantCode) > 0 {
		require.Equal(t, wantCode[0], restErrorCode(t, body))
	}
}

// restDeleteFile deletes a supporting file over REST.
func (s *holdFenceStack) restDeleteFile(t *testing.T, name, path, bearer string, wantStatus int, wantCode ...string) {
	t.Helper()
	code, body := s.rest(http.MethodDelete, "/api/v1/workflows/"+name+"/files/"+path, nil, bearer)
	require.Equal(t, wantStatus, code, "delete %s/%s: %s", name, path, body)
	if len(wantCode) > 0 {
		require.Equal(t, wantCode[0], restErrorCode(t, body))
	}
}

// restWriteLib writes a library file over REST in the given scope.
func (s *holdFenceStack) restWriteLib(t *testing.T, scope, path string, data []byte, bearer string, wantStatus int) {
	t.Helper()
	code, body := s.rest(http.MethodPut, "/api/v1/workflows/@lib/files/"+path+"?scope="+scope, data, bearer)
	require.Equal(t, wantStatus, code, "write @lib/%s (%s): %s", path, scope, body)
}

// mintToken creates a personal API token over REST and returns its id and
// plaintext.
func (s *holdFenceStack) mintToken(t *testing.T, label string) holdFenceToken {
	t.Helper()
	code, body := s.rest(http.MethodPost, "/api/v1/tokens", []byte(fmt.Sprintf(`{"label":%q}`, label)), "")
	require.Equal(t, http.StatusCreated, code, "body: %s", body)
	var created struct {
		Token struct {
			ID string `json:"id"`
		} `json:"token"`
		Plaintext string `json:"plaintext"`
	}
	require.NoError(t, json.Unmarshal(body, &created))
	id, err := uuid.Parse(created.Token.ID)
	require.NoError(t, err)
	return holdFenceToken{id: id, plaintext: created.Plaintext}
}

// replaceFlag writes the flag bytes to a temporary file in the flag's
// directory and renames it over the path, never unlinking the old flag first.
func (s *holdFenceStack) replaceFlag(t *testing.T, content []byte) {
	t.Helper()
	if s.flagPath == "" {
		t.Fatal("this stack has no hold flag path")
	}
	tmp := filepath.Join(filepath.Dir(s.flagPath), ".flag-replace-tmp")
	require.NoError(t, os.WriteFile(tmp, content, 0o600))
	require.NoError(t, os.Rename(tmp, s.flagPath))
}

// initMCPSession opens one MCP session over the real POST /mcp route.
func (s *holdFenceStack) initMCPSession(t *testing.T) {
	t.Helper()
	payload := map[string]any{
		"jsonrpc": "2.0", "id": 0, "method": "initialize",
		"params": map[string]any{
			"protocolVersion": "2025-03-26",
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": "hold-fence-test", "version": "0"},
		},
	}
	w := s.postMCP(t, payload, "")
	session := w.Header().Get("Mcp-Session-Id")
	require.NotEmpty(t, session, "initialize must return a session id")
	s.session = session
}

// postMCP serves one JSON-RPC request against /mcp with an optional bearer.
func (s *holdFenceStack) postMCP(t *testing.T, payload map[string]any, bearer string) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(payload)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	if s.session != "" {
		req.Header.Set("Mcp-Session-Id", s.session)
	}
	w := httptest.NewRecorder()
	s.router.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, "mcp body: %s", w.Body.String())
	return w
}

// mcpCall invokes one tool over the real POST /mcp session and returns the
// result's isError flag and its text.
func (s *holdFenceStack) mcpCall(tool string, args map[string]any, bearer string) (bool, string) {
	s.t.Helper()
	s.mcpMu.Lock()
	s.mcpID++
	id := s.mcpID
	s.mcpMu.Unlock()
	w := s.postMCP(s.t, map[string]any{
		"jsonrpc": "2.0", "id": id, "method": "tools/call",
		"params": map[string]any{"name": tool, "arguments": args},
	}, bearer)
	return holdFenceMCPResult(s.t, w.Body.Bytes())
}

// holdFenceMCPResult parses one MCP tool-call answer, whether the streamable
// transport replied with plain JSON or an SSE event.
func holdFenceMCPResult(t *testing.T, body []byte) (isError bool, text string) {
	t.Helper()
	payload := bytes.TrimSpace(body)
	if !bytes.HasPrefix(payload, []byte("{")) {
		lines := bytes.Split(body, []byte("\n"))
		for i := len(lines) - 1; i >= 0; i-- {
			line := bytes.TrimSpace(lines[i])
			if bytes.HasPrefix(line, []byte("data: ")) {
				payload = bytes.TrimSpace(line[len("data: "):])
				break
			}
		}
	}
	var resp struct {
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
		Error any `json:"error"`
	}
	require.NoError(t, json.Unmarshal(payload, &resp), "mcp body: %s", body)
	require.Nil(t, resp.Error, "mcp error: %s", body)
	var sb strings.Builder
	for _, c := range resp.Result.Content {
		sb.WriteString(c.Text)
	}
	return resp.Result.IsError, sb.String()
}

// row reads one instance row through the stack's repository.
func (s *holdFenceStack) row(t *testing.T, id uuid.UUID) *instance.Instance {
	t.Helper()
	inst, err := s.ds.instanceRepo.Get(context.Background(), id)
	require.NoError(t, err)
	return inst
}

// hasWalker reports whether the engine lists a walker for the instance.
func (s *holdFenceStack) hasWalker(id uuid.UUID) bool {
	for _, w := range s.ds.eng.Walkers() {
		if w.InstanceID == id {
			return true
		}
	}
	return false
}

// triggerAndWaitRunning triggers over REST and waits until the row is running.
func (s *holdFenceStack) triggerAndWaitRunning(t *testing.T, name string) uuid.UUID {
	t.Helper()
	code, body := s.rest(http.MethodPost, "/api/v1/workflows/"+name+"/trigger", nil, "")
	require.Equal(t, http.StatusCreated, code, "body: %s", body)
	var trig struct {
		InstanceID string `json:"instanceId"`
	}
	require.NoError(t, json.Unmarshal(body, &trig))
	id, err := uuid.Parse(trig.InstanceID)
	require.NoError(t, err)
	require.Equal(t, instance.StateRunning, s.row(t, id).State)
	return id
}

// registry returns the workflow identity registry the stack wires.
func (s *holdFenceStack) registry(t *testing.T) workflow.Registry {
	t.Helper()
	return adaptsqlite.NewWorkflowIdentityRepo(s.ds.db)
}

// storedManifest reads one workflow's stored manifest bytes from the default
// user's private scope.
func (s *holdFenceStack) storedManifest(t *testing.T, name string) holdFenceManifestFields {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(s.workspaceDir, "users", localDefaultUser.String(), name, "workflow.json"))
	require.NoError(t, err)
	return s.manifestFields(t, raw)
}

// holdFenceManifestFields is the authored projection the root test compares
// stored manifests on, plus the stamped id and revision.
type holdFenceManifestFields struct {
	name        string
	description string
	nodes       []string
	edges       []string
	id          uuid.UUID
	revision    string
}

func (s *holdFenceStack) manifestFields(t *testing.T, raw []byte) holdFenceManifestFields {
	t.Helper()
	var wf struct {
		ID          uuid.UUID `json:"id"`
		Name        string    `json:"name"`
		Description string    `json:"description"`
		Nodes       []struct {
			ID   string `json:"id"`
			Type string `json:"type"`
		} `json:"nodes"`
		Edges []struct {
			Source string `json:"source"`
			Target string `json:"target"`
		} `json:"edges"`
		Presentation *struct {
			Revision string `json:"revision"`
		} `json:"presentation"`
	}
	require.NoError(t, json.Unmarshal(raw, &wf), "manifest: %s", raw)
	out := holdFenceManifestFields{
		name:        wf.Name,
		description: wf.Description,
		id:          wf.ID,
	}
	if wf.Presentation != nil {
		out.revision = wf.Presentation.Revision
	}
	for _, n := range wf.Nodes {
		out.nodes = append(out.nodes, n.ID+":"+n.Type)
	}
	for _, e := range wf.Edges {
		out.edges = append(out.edges, e.Source+"->"+e.Target)
	}
	return out
}

// fenceState captures everything a promotion snapshot would compare: the bytes
// of every workflow.json and supporting file under both scope roots, every
// file in both _lib roots, and the folder names of both scope roots. Each
// workflow tree is read inside that destination's mutation lock, taken
// through the coordinator initDomain wires for the service, so the layout
// worker's cache publication (and its .write-*.tmp sibling) can never appear
// mid-capture. Only the server's own artifacts are skipped: a layout.json
// directly in a workflow's root, and the lock, journal, tree-commit and
// tree-copy artifacts. A .write-*.tmp seen during a capture fails the test.
func (s *holdFenceStack) fenceState() map[string]string {
	t := s.t
	t.Helper()
	state := map[string]string{}
	type scopeRoot struct {
		dir   string
		label string
		scope workflow.Scope
	}
	roots := []scopeRoot{
		{filepath.Join(s.workspaceDir, "users", localDefaultUser.String()), "P", workflow.Private(localDefaultUser)},
		{filepath.Join(s.workspaceDir, "shared"), "S", workflow.Shared()},
	}
	coord, ok := s.ds.workflowRepo.(workflow.MutationCoordinator)
	require.True(t, ok, "the repository must be the service's mutation coordinator")
	for _, root := range roots {
		entries, err := os.ReadDir(root.dir)
		require.NoError(t, err, "reading %s", root.dir)
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		sort.Strings(names)
		state["dirs:"+root.label] = strings.Join(names, ",")
		for _, name := range names {
			if holdFenceInternalArtifact(name) {
				continue
			}
			dir := filepath.Join(root.dir, name)
			if name == "_lib" {
				holdFenceCaptureTree(t, state, root.label+":_lib/", dir, true)
				continue
			}
			err := coord.WithMutations(context.Background(), []workflow.MutationTarget{{Scope: root.scope, Name: name}}, func(context.Context) error {
				holdFenceCaptureTree(t, state, root.label+":"+name+"/", dir, true)
				return nil
			})
			require.NoError(t, err, "locking %s for the capture", name)
		}
	}
	return state
}

// holdFenceCaptureTree records every file under dir into state, keyed by the
// given path prefix. skipRootLayout skips a layout.json directly in dir: the
// server's own arrangement artifact. Every other name, including dot-names
// and a layout.json in a subfolder, is compared.
func holdFenceCaptureTree(t *testing.T, state map[string]string, prefix, dir string, skipRootLayout bool) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err, "reading %s", dir)
	for _, e := range entries {
		name := e.Name()
		if holdFenceInternalArtifact(name) {
			continue
		}
		if strings.HasPrefix(name, ".write-") && strings.HasSuffix(name, ".tmp") {
			t.Fatalf("a durable-write temp file %q was present during a capture of %s", name, dir)
		}
		if skipRootLayout && !e.IsDir() && name == "layout.json" {
			continue
		}
		if e.IsDir() {
			holdFenceCaptureTree(t, state, prefix+name+"/", filepath.Join(dir, name), false)
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, name))
		require.NoError(t, err)
		state["file:"+prefix+name] = hex.EncodeToString(data)
	}
}

// holdFenceInternalArtifact recognizes the server's own lock, journal and
// tree-copy artifacts by name, exactly as the repository's internalArtifact
// does: the three dot-directories and a dot-name ending in .tmp- or .old-
// followed by a UUID.
func holdFenceInternalArtifact(name string) bool {
	lower := strings.ToLower(name)
	if lower == ".arbitron-locks" || lower == ".arbitron-layout-journal" || lower == ".arbitron-tree-commits" {
		return true
	}
	if !strings.HasPrefix(lower, ".") {
		return false
	}
	for _, marker := range []string{".tmp-", ".old-"} {
		if i := strings.LastIndex(lower, marker); i >= 0 {
			if _, err := uuid.Parse(lower[i+len(marker):]); err == nil {
				return true
			}
		}
	}
	return false
}

// holdFenceScriptManifest is a one-script-node workflow manifest.
func holdFenceScriptManifest(name, description string) string {
	return fmt.Sprintf(`{
  "name": %q,
  "description": %q,
  "inputs": [],
  "nodes": [
    {"id": "ok", "type": "script", "entrypoint": true,
     "config": {"scriptFile": "ok.sh"}}
  ],
  "edges": []
}`, name, description)
}

// holdFenceTransformManifest is a one-transform-node workflow manifest that
// runs without supporting files or models.
func holdFenceTransformManifest(name, description string) string {
	return fmt.Sprintf(`{
  "name": %q,
  "description": %q,
  "inputs": [],
  "nodes": [
    {"id": "t1", "type": "transform", "entrypoint": true,
     "config": {"operations": [{"variable": "done", "operation": "set", "value": true}]}}
  ],
  "edges": []
}`, name, description)
}

// holdFenceTwoStepManifest parks between two script nodes so a run can be
// paused inside the first and resumed into the second.
const holdFenceTwoStepManifest = `{
  "name": "two-step",
  "description": "a two-node run a pause can park",
  "inputs": [],
  "nodes": [
    {"id": "w1", "type": "script", "entrypoint": true,
     "config": {"scriptFile": "wait.sh"}},
    {"id": "w2", "type": "script",
     "config": {"scriptFile": "ok.sh"}}
  ],
  "edges": [{"source": "w1", "target": "w2"}]
}`

// holdFenceLegacyManifest is the id-less private workflow the held-backfill
// cases boot against.
const holdFenceLegacyManifest = `{
  "name": "legacy",
  "description": "an id-less private workflow",
  "inputs": [],
  "nodes": [
    {"id": "t1", "type": "transform", "entrypoint": true,
     "config": {"operations": [{"variable": "done", "operation": "set", "value": true}]}}
  ],
  "edges": []
}`

// holdFenceValidGroup is a well-formed group upsert against a workflow whose
// only node is "ok", so a refusal can only come from the fence.
const holdFenceValidGroup = `{"nodeId":"fan",
 "config":{"form":"branches","tasks":[{"key":"a","entry":"ok"}],
           "completionRule":"all_succeed","unfinishedBehavior":"wait_for_remaining","gatherMode":"results"},
 "successTarget":"ok","failureTarget":"ok"}`

// holdFenceFlagBytes builds the flag file's JSON object, naming tokenID when
// it is not empty.
func holdFenceFlagBytes(tokenID string) []byte {
	flag := `{"by":"hold-fence-root","reason":"promotion window","started_at":"2026-02-03T04:05:06Z","build":"test"`
	if tokenID != "" {
		flag += `,"token_id":"` + tokenID + `"`
	}
	return []byte(flag + "}\n")
}

// holdFenceWriteSharedFallback writes the scope fixtures the fallback cases
// pin: a private dup and a shared dup of one name, a private half and a
// shared half folder with no workflow.json.
func holdFenceWriteSharedFallback(t *testing.T, workspaceDir string) {
	t.Helper()
	privateDup := filepath.Join(workspaceDir, "users", localDefaultUser.String(), "dup")
	require.NoError(t, os.MkdirAll(privateDup, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(privateDup, "workflow.json"), []byte(`{"name":"dup","description":"private copy","inputs":[],"nodes":[{"id":"a","type":"transform","entrypoint":true,"config":{"operations":[{"variable":"x","operation":"set","value":1}]}}],"edges":[]}`), 0o600))
	sharedDup := filepath.Join(workspaceDir, "shared", "dup")
	require.NoError(t, os.MkdirAll(sharedDup, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(sharedDup, "workflow.json"), []byte(`{"name":"dup","description":"shared copy","inputs":[],"nodes":[{"id":"a","type":"transform","entrypoint":true,"config":{"operations":[{"variable":"x","operation":"set","value":1}]}}],"edges":[]}`), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(sharedDup, "only-shared.md"), []byte("shared only file"), 0o600))

	privateHalf := filepath.Join(workspaceDir, "users", localDefaultUser.String(), "half")
	require.NoError(t, os.MkdirAll(privateHalf, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(privateHalf, "workflow.json"), []byte(`{"name":"half","description":"private half","inputs":[],"nodes":[{"id":"a","type":"transform","entrypoint":true,"config":{"operations":[{"variable":"x","operation":"set","value":1}]}}],"edges":[]}`), 0o600))
	sharedHalf := filepath.Join(workspaceDir, "shared", "half")
	require.NoError(t, os.MkdirAll(sharedHalf, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(sharedHalf, "stray.md"), []byte("shared stray bytes"), 0o600))
}
