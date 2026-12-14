package main

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/backendhealth"
	"github.com/arbitron/arbitron/adapter/claudecli"
	adapthttp "github.com/arbitron/arbitron/adapter/http"
	adaptsqlite "github.com/arbitron/arbitron/adapter/sqlite"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/notification"
	"github.com/arbitron/arbitron/domain/schedule"
	"github.com/arbitron/arbitron/domain/settings"
)

// Fixed identities of the arb fixture stack. Fixed UUIDs keep the REST goldens
// readable; the golden normalizer replaces each with its alias.
var (
	arbUserPeer   = uuid.MustParse("00000000-0000-0000-0000-0000000000c1")
	arbUserOwner2 = uuid.MustParse("00000000-0000-0000-0000-0000000000c2")

	arbInstCompleted    = uuid.MustParse("00000000-0000-0000-0000-00000000a001")
	arbInstFailed       = uuid.MustParse("00000000-0000-0000-0000-00000000a002")
	arbInstPaused       = uuid.MustParse("00000000-0000-0000-0000-00000000a003")
	arbInstWaiting      = uuid.MustParse("00000000-0000-0000-0000-00000000a004")
	arbInstCancelled    = uuid.MustParse("00000000-0000-0000-0000-00000000a005")
	arbInstPublic       = uuid.MustParse("00000000-0000-0000-0000-00000000a006")
	arbInstPeer         = uuid.MustParse("00000000-0000-0000-0000-00000000a007")
	arbInstCancelTarget = uuid.MustParse("00000000-0000-0000-0000-00000000a008")
	arbInstResumeTarget = uuid.MustParse("00000000-0000-0000-0000-00000000a009")
	arbInstMissing      = uuid.MustParse("00000000-0000-0000-0000-00000000a0ff")

	arbExecCompleted = uuid.MustParse("00000000-0000-0000-0000-00000000e001")
	arbExecFailed    = uuid.MustParse("00000000-0000-0000-0000-00000000e002")
	arbSnapCompleted = uuid.MustParse("00000000-0000-0000-0000-00000000d001")
	arbIntervention  = uuid.MustParse("00000000-0000-0000-0000-00000000f001")

	arbNotifUnread    = uuid.MustParse("00000000-0000-0000-0000-00000000b001")
	arbNotifRead      = uuid.MustParse("00000000-0000-0000-0000-00000000b002")
	arbNotifDismissed = uuid.MustParse("00000000-0000-0000-0000-00000000b003")
)

// Synthetic secrets seeded into the stack; no response may ever contain them.
const (
	arbWebhookSecretHash = "SYNTHETIC-HASH-0001"
	arbWebhookWaitToken  = "SYNTHETIC-WAIT-TOKEN-0001"
	arbTeamsWebhookURL   = "https://user:SYNTHETIC-PW@example.invalid/x"
	arbOwner2Email       = "owner2@example.invalid"
	arbPeerEmail         = "peer@example.invalid"
	arbPromptBody        = "Hello {{topic}}\nuser revision 00000000-0000-0000-0000-000000000123 at 2026-01-02T03:04:05Z\n"
)

// arbGoldenWorkflow is the private workflow every seeded run snapshots.
const arbGoldenWorkflow = `{
  "name": "arb-golden",
  "description": "REST characterization fixture",
  "inputs": [{"name": "topic", "type": "string", "description": "subject", "required": false}],
  "nodes": [
    {"id": "t1", "type": "transform", "entrypoint": true, "label": "Prepare",
     "config": {"operations": [{"variable": "prepared", "operation": "set", "value": true}]}},
    {"id": "t2", "type": "transform", "label": "Finish",
     "config": {"operations": [{"variable": "finished", "operation": "set", "value": true}]}}
  ],
  "edges": [{"source": "t1", "target": "t2"}]
}`

// arbWaitingSnapshot is a run snapshot parked on an interactive node.
const arbWaitingSnapshot = `{
  "name": "arb-golden",
  "description": "REST characterization fixture",
  "inputs": [],
  "nodes": [
    {"id": "t1", "type": "transform", "entrypoint": true, "label": "Prepare", "config": {}},
    {"id": "chat", "type": "interactive_llm", "label": "Discuss", "config": {"model_profile": "default-chat"}}
  ],
  "edges": [{"source": "t1", "target": "chat"}]
}`

// arbStack is the booted local-mode stack used by REST goldens and, from
// phase 3, by the in-process arb driver.
type arbStack struct {
	ds           *domainStack
	root         string
	workspaceDir string
	// peerToken is a bearer token for arbUserPeer, a non-admin user.
	peerToken string
	// scheduleID is the seeded, disabled schedule.
	scheduleID uuid.UUID
	// aliases maps a golden placeholder name to its concrete value.
	aliases map[string]string
}

// adminRouter is the production router exactly as runServe builds it (minus
// the dashboard and MCP mounts): local-mode auth injects the local admin.
func (s *arbStack) adminRouter() http.Handler {
	return adapthttp.NewRouterFromDeps(s.ds.httpDeps())
}

// peerRouter is the production router behind real bearer authentication, so a
// request carrying peerToken runs as the non-admin peer user.
func (s *arbStack) peerRouter(t *testing.T) http.Handler {
	t.Helper()
	deps := s.ds.httpDeps()
	deps.Auth = adapthttp.NewAuthMiddleware(identity.ModeOrg, "session", s.ds.sessionRepo, s.ds.tokenRepo, s.ds.userRepo, s.ds.groupCfg)
	t.Cleanup(deps.Auth.Stop)
	router := adapthttp.NewRouterFromDeps(deps)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+s.peerToken)
		router.ServeHTTP(w, r)
	})
}

// bootArbStack boots the REAL composition root in local mode and seeds: the
// arb-golden workflow (+ a prompt file), runs in completed, failed, paused,
// waiting-on-interactive and cancelled states, a public run owned by another
// user with an email (submitter redaction), a private peer run, trace,
// variable-history and intervention rows, three notifications, a disabled
// schedule, a Teams webhook, and a non-admin peer user with a bearer token.
func bootArbStack(t *testing.T) *arbStack {
	t.Helper()
	pinLayoutE2EEnv(t)
	root := t.TempDir()
	workspaceDir := filepath.Join(root, "workspaces")
	require.NoError(t, os.MkdirAll(workspaceDir, 0o700))
	writeWorkflow(t, workspaceDir, "arb-golden", arbGoldenWorkflow)
	promptDir := filepath.Join(workspaceDir, "users", localDefaultUser.String(), "arb-golden", "prompts")
	require.NoError(t, os.MkdirAll(promptDir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(promptDir, "hello.md"), []byte(arbPromptBody), 0o600))

	configPath := filepath.Join(root, "config.yaml")
	cfg := "" +
		"server:\n  host: \"127.0.0.1\"\n  port: 0\n" +
		"auth:\n  mode: \"local\"\n" +
		"database:\n  path: " + yamlQuote(filepath.Join(root, "arbitron.db")) + "\n" +
		"workspace:\n  path: " + yamlQuote(workspaceDir) + "\n" +
		"samples:\n  seed: false\n  sourcedir: \"\"\n" +
		"logging:\n  level: \"error\"\n  file: " + yamlQuote(filepath.Join(root, "arbitron.log")) + "\n" +
		"queue:\n  globalcap: 5\n  perusercap: 5\n" +
		"layout:\n  browserpath: " + yamlQuote(filepath.Join(root, "no-such-chromium")) + "\n" +
		groupTestProfilesYAML
	require.NoError(t, os.WriteFile(configPath, []byte(cfg), 0o600))

	ds, err := initStartedDomain(context.Background(), configPath)
	require.NoError(t, err)
	t.Cleanup(func() { ds.Close(context.Background()) })
	// Keep the production checker and httpDeps wiring; replace only its
	// subprocess boundary, so no local installation, login or account is needed.
	ds.backendHealth = backendhealth.NewChecker(arbReadinessRunner{t: t}, time.Hour, nil)

	s := &arbStack{ds: ds, root: root, workspaceDir: workspaceDir}
	s.seed(t)
	return s
}

type arbReadinessRunner struct{ t *testing.T }

func (r arbReadinessRunner) Run(ctx context.Context, spec claudecli.RunSpec) (<-chan string, func() error, error) {
	r.t.Helper()
	require.NoError(r.t, ctx.Err())
	require.Equal(r.t, "codex", filepath.Base(spec.Bin))
	require.NotEmpty(r.t, spec.Env)
	var line string
	switch {
	case len(spec.Args) == 1 && spec.Args[0] == "--version":
		line = "codex-cli 0.137.0"
	case len(spec.Args) == 2 && spec.Args[0] == "login" && spec.Args[1] == "status":
		line = "Logged in using ChatGPT"
	default:
		r.t.Fatalf("unexpected readiness invocation: %v", spec.Args)
	}
	for _, entry := range spec.Env {
		require.False(r.t, strings.HasPrefix(entry, "OPENAI_API_KEY="), "readiness must use the subscription environment")
	}
	lines := make(chan string, 1)
	lines <- line
	close(lines)
	return lines, func() error { return nil }, nil
}

func (s *arbStack) seed(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	admin := adminCtxForLocalUser(t, s.ds)
	db := s.ds.db

	peerEmail, ownerEmail := arbPeerEmail, arbOwner2Email
	require.NoError(t, s.ds.userRepo.Create(ctx, &instance.User{ID: arbUserPeer, Username: "peer", Email: &peerEmail, Role: identity.RoleUser}))
	require.NoError(t, s.ds.userRepo.Create(ctx, &instance.User{ID: arbUserOwner2, Username: "owner2", Email: &ownerEmail, Role: identity.RoleUser}))
	peerCtx := identity.WithIdentity(ctx, identity.Identity{UserID: arbUserPeer, Username: "peer", Role: identity.RoleUser})
	token, _, err := s.ds.tokenSvc.Mint(peerCtx, "peer-golden")
	require.NoError(t, err)
	s.peerToken = token

	goldenSnap := decodeSnapshot(t, arbGoldenWorkflow)
	waitingSnap := decodeSnapshot(t, arbWaitingSnapshot)
	str := func(v string) *string { return &v }
	type seedRun struct {
		id         uuid.UUID
		owner      uuid.UUID
		state      instance.State
		visibility instance.Visibility
		snapshot   map[string]any
		current    *string
		vars       map[string]any
		createdAt  string
	}
	runs := []seedRun{
		{arbInstCompleted, localDefaultUser, instance.StateCompleted, instance.VisibilityPrivate, goldenSnap, str("t2"), map[string]any{"topic": "golden", "prepared": true, "finished": true, "revision": "user-revision", "prefix": "user-prefix", "id": "00000000-0000-0000-0000-000000000123", "when": "2026-01-02T03:04:05Z"}, "2026-01-01T00:00:01Z"},
		{arbInstFailed, localDefaultUser, instance.StateFailed, instance.VisibilityPrivate, goldenSnap, str("t2"), map[string]any{"topic": "golden", "prepared": true}, "2026-01-01T00:00:02Z"},
		{arbInstPaused, localDefaultUser, instance.StatePaused, instance.VisibilityPrivate, goldenSnap, str("t2"), map[string]any{"topic": "golden"}, "2026-01-01T00:00:03Z"},
		{arbInstWaiting, localDefaultUser, instance.StateWaiting, instance.VisibilityPrivate, waitingSnap, str("chat"), map[string]any{"topic": "golden"}, "2026-01-01T00:00:04Z"},
		{arbInstCancelled, localDefaultUser, instance.StateCancelled, instance.VisibilityPrivate, goldenSnap, nil, nil, "2026-01-01T00:00:05Z"},
		{arbInstPublic, arbUserOwner2, instance.StateCompleted, instance.VisibilityPublic, goldenSnap, str("t2"), map[string]any{"topic": "public"}, "2026-01-01T00:00:06Z"},
		{arbInstPeer, arbUserPeer, instance.StateCompleted, instance.VisibilityPrivate, goldenSnap, str("t2"), map[string]any{"topic": "peer"}, "2026-01-01T00:00:07Z"},
		{arbInstCancelTarget, localDefaultUser, instance.StatePaused, instance.VisibilityPrivate, goldenSnap, str("t2"), map[string]any{"topic": "cancel"}, "2026-01-01T00:00:08Z"},
		{arbInstResumeTarget, localDefaultUser, instance.StatePaused, instance.VisibilityPrivate, goldenSnap, str("t2"), map[string]any{"topic": "resume"}, "2026-01-01T00:00:09Z"},
	}
	for _, r := range runs {
		initial := r.state
		if initial == instance.StateCompleted || initial == instance.StateFailed {
			initial = instance.StateRunning // SetCompleted/SetFailed stamp the terminal columns
		}
		require.NoError(t, s.ds.instanceRepo.Create(ctx, &instance.Instance{
			ID: r.id, OwnerID: r.owner, WorkflowName: "arb-golden", WorkflowSnapshot: r.snapshot,
			Visibility: r.visibility, State: initial, Priority: instance.PriorityNormal,
			Variables: r.vars, OriginalVariables: map[string]any{"topic": r.vars["topic"]},
			CurrentNodeID: r.current,
			// A new row must carry a version-1 pin snapshot; the fixture
			// workflow names no profile, so the snapshot is empty.
			ModelPins: map[string]string{}, ModelPinsVersion: 1,
		}))
		switch r.state {
		case instance.StateCompleted:
			require.NoError(t, s.ds.instanceRepo.SetCompleted(ctx, r.id))
		case instance.StateFailed:
			require.NoError(t, s.ds.instanceRepo.SetFailed(ctx, r.id, "t2"))
		}
		_, err := db.ExecContext(ctx, `UPDATE instances SET created_at = ?, updated_at = ? WHERE id = ?`, r.createdAt, r.createdAt, r.id.String())
		require.NoError(t, err)
	}
	require.NoError(t, s.ds.instanceRepo.SetWebhookFields(ctx, arbInstCompleted, str(arbWebhookWaitToken), str(arbWebhookSecretHash)))
	require.NoError(t, s.ds.instanceRepo.SetWebhookReceived(ctx, arbInstCompleted, time.Date(2026, 1, 1, 0, 1, 0, 0, time.UTC)))

	in, out, exit := 12, 34, 2
	started := time.Date(2026, 1, 1, 0, 0, 1, 0, time.UTC)
	done := started.Add(time.Second)
	require.NoError(t, s.ds.nodeExecRepo.Create(ctx, &instance.NodeExecution{
		ID: arbExecCompleted, InstanceID: arbInstCompleted, NodeID: "t1", Attempt: 1, Status: instance.NodeStatusSucceeded,
		ResolvedInputs: map[string]any{"topic": "golden"}, Output: map[string]any{"prepared": true},
		LLMConversation: map[string]any{"turns": []any{}}, LLMModel: str("claude-sonnet-4-5"), LLMTokensIn: &in, LLMTokensOut: &out,
		StartedAt: started, CompletedAt: &done,
	}))
	require.NoError(t, s.ds.nodeExecRepo.Create(ctx, &instance.NodeExecution{
		ID: arbExecFailed, InstanceID: arbInstFailed, NodeID: "t2", Attempt: 2, Status: instance.NodeStatusFailed,
		Error: map[string]any{"message": "boom"}, ScriptStdout: str("out"), ScriptStderr: str("err"), ScriptExitCode: &exit,
		StartedAt: started,
	}))
	require.NoError(t, s.ds.snapshotRepo.Create(ctx, &instance.VariableSnapshot{
		ID: arbSnapCompleted, InstanceID: arbInstCompleted, NodeID: "t1", Variables: map[string]any{"topic": "golden", "prepared": true},
	}))
	require.NoError(t, adaptsqlite.NewInterventionRepo(db).Create(ctx, &instance.Intervention{
		ID: arbIntervention, InstanceID: arbInstCompleted, ActorUserID: arbUserPeer, Action: instance.ActionSetPriority, Detail: str("high"),
	}))

	for _, n := range []struct {
		id              uuid.UUID
		typ             notification.Type
		read, dismissed bool
		createdAt       string
	}{
		{arbNotifUnread, "completed", false, false, "2026-01-01T00:00:13Z"},
		{arbNotifRead, "failed", true, false, "2026-01-01T00:00:12Z"},
		{arbNotifDismissed, "completed", true, true, "2026-01-01T00:00:11Z"},
	} {
		inst := arbInstCompleted
		if n.typ == "failed" {
			inst = arbInstFailed
		}
		require.NoError(t, s.ds.notifRepo.Create(ctx, &notification.Notification{ID: n.id, InstanceID: inst, WorkflowName: "arb-golden", Type: n.typ}))
		_, err := db.ExecContext(ctx, `UPDATE notifications SET read = ?, dismissed = ?, created_at = ? WHERE id = ?`,
			n.read, n.dismissed, n.createdAt, n.id.String())
		require.NoError(t, err)
	}

	sched, err := s.ds.scheduleSvc.Create(admin, schedule.CreateInput{
		WorkflowName: "arb-golden", CronExpr: "0 0 1 1 *", Timezone: "UTC",
		Variables: map[string]any{"topic": "scheduled"}, Enabled: false,
	})
	require.NoError(t, err)
	s.scheduleID = sched.ID

	teams := arbTeamsWebhookURL
	enabled := true
	s.ds.settings.SetTeams(&teams, &enabled)
	_, err = s.ds.SystemSettings.Update(admin, settings.Patch{TeamsWebhookURL: &teams})
	require.NoError(t, err)

	s.aliases = map[string]string{
		"user.local": localDefaultUser.String(), "user.peer": arbUserPeer.String(), "user.owner2": arbUserOwner2.String(),
		"inst.completed": arbInstCompleted.String(), "inst.failed": arbInstFailed.String(), "inst.paused": arbInstPaused.String(),
		"inst.waiting": arbInstWaiting.String(), "inst.cancelled": arbInstCancelled.String(), "inst.public": arbInstPublic.String(),
		"inst.peer": arbInstPeer.String(), "inst.canceltarget": arbInstCancelTarget.String(),
		"inst.resumetarget": arbInstResumeTarget.String(), "inst.missing": arbInstMissing.String(),
		"exec.completed": arbExecCompleted.String(), "exec.failed": arbExecFailed.String(),
		"snap.completed": arbSnapCompleted.String(), "iv.completed": arbIntervention.String(),
		"notif.unread": arbNotifUnread.String(), "notif.read": arbNotifRead.String(), "notif.dismissed": arbNotifDismissed.String(),
		"sched.seeded": sched.ID.String(), "root": s.root,
	}
}

func decodeSnapshot(t *testing.T, manifest string) map[string]any {
	t.Helper()
	var m map[string]any
	require.NoError(t, json.Unmarshal([]byte(manifest), &m))
	return m
}
