package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/notification"
	"github.com/arbitron/arbitron/domain/workflow"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func paritySuccessSink(t *testing.T, tool string, in caseInput, w *parityWorld) func(*parityWorld) []string {
	t.Helper()
	args := in.Args
	s := func(key string) string { v, _ := args[key].(string); return v }
	problem := func(ok bool, message string) []string {
		if !ok {
			return []string{message}
		}
		return nil
	}
	switch tool {
	case "connection_create", "connection_update":
		beforeRevision := int64(0)
		if tool == "connection_update" {
			before, err := w.ds.connStore.Get(w.admin, s("name"))
			require.NoError(t, err)
			beforeRevision = before.ConfigRevision
		}
		return func(w *parityWorld) []string {
			conn, err := w.ds.connStore.Get(w.admin, s("name"))
			if err != nil {
				return []string{err.Error()}
			}
			key, err := w.ds.connStore.Reveal(w.admin, s("name"))
			return problem(err == nil && conn.Provider == s("provider") && conn.BaseURL == s("base_url") && key == s("api_key") && conn.ConfigRevision > beforeRevision, "connection metadata/key/revision not persisted")
		}
	case "connection_delete":
		return func(w *parityWorld) []string {
			_, err := w.ds.connStore.Get(w.admin, s("name"))
			return problem(err != nil, "deleted connection remains")
		}
	case "profile_create", "profile_update":
		beforeRevision := int64(0)
		if tool == "profile_update" {
			p, err := w.ds.profileSvc.Get(w.admin, s("alias"))
			require.NoError(t, err)
			beforeRevision = p.Revision
		}
		return func(w *parityWorld) []string {
			p, err := w.ds.profileSvc.Get(w.admin, s("alias"))
			return problem(err == nil && string(p.Kind) == s("kind") && p.ConnectionRef == s("connection_ref") && p.Model == s("model") && p.Revision > beforeRevision, "profile fields/revision not persisted")
		}
	case "profile_delete":
		return func(w *parityWorld) []string {
			_, err := w.ds.profileSvc.Get(w.admin, s("alias"))
			return problem(err != nil, "deleted profile remains")
		}
	case "instance_pause", "instance_resume", "instance_cancel", "instance_set_priority":
		id := uuid.MustParse(s("id"))
		return func(w *parityWorld) []string {
			want := map[string]instance.State{"instance_pause": instance.StatePaused, "instance_resume": instance.StateWaiting, "instance_cancel": instance.StateCancelled, "instance_set_priority": instance.StateWaiting}[tool]
			w.waitState(id, want)
			inst, err := w.ds.instanceRepo.Get(w.admin, id)
			if err != nil {
				return []string{err.Error()}
			}
			if tool == "instance_set_priority" && string(inst.Priority) != s("priority") {
				return []string{"priority not persisted"}
			}
			ivs, err := w.ds.eng.GetInterventions(w.admin, id)
			// domain/instance.Intervention records non-owner actions only. These
			// fixtures act as the owner, so attribution must remain empty.
			return problem(err == nil && len(ivs) == 0, "owner self-action unexpectedly attributed as an intervention")
		}
	case "instance_trigger", "instance_rerun", "schedule_run_now":
		before := preSplitInstanceCount(t, w.ds)
		return func(w *parityWorld) []string {
			require.Eventually(t, func() bool { return preSplitInstanceCount(t, w.ds) == before+1 }, 20*time.Second, 50*time.Millisecond)
			var id, workflowName, state string
			err := w.ds.db.QueryRow("SELECT id,workflow_name,state FROM instances ORDER BY rowid DESC LIMIT 1").Scan(&id, &workflowName, &state)
			if err != nil {
				return []string{err.Error()}
			}
			w.waitState(uuid.MustParse(id), instance.StateCompleted)
			vars, err := w.ds.eng.GetVariables(w.admin, uuid.MustParse(id))
			return problem(err == nil && workflowName == "fx-basic" && vars["done"] == true, "new run did not persist the expected workflow/variables")
		}
	case "instance_retry":
		id := uuid.MustParse(s("id"))
		before, err := w.ds.eng.GetTrace(w.admin, id)
		require.NoError(t, err)
		return func(w *parityWorld) []string {
			require.Eventually(t, func() bool { rows, err := w.ds.eng.GetTrace(w.admin, id); return err == nil && len(rows) > len(before) }, 20*time.Second, 50*time.Millisecond)
			w.waitState(id, instance.StateFailed)
			return nil
		}
	case "interactive_send_message":
		id := uuid.MustParse(s("instanceId"))
		before, err := w.ds.eng.GetTrace(w.admin, id)
		require.NoError(t, err)
		return func(w *parityWorld) []string {
			rows, err := w.ds.eng.GetTrace(w.admin, id)
			if err != nil {
				return []string{err.Error()}
			}
			encoded, _ := json.Marshal(rows)
			return problem(len(rows) >= len(before) && bytes.Contains(encoded, []byte(s("content"))) && bytes.Contains(encoded, []byte("fixture reply")), "interactive conversation did not persist the user message and exact upstream reply")
		}
	case "interactive_end_session":
		id := uuid.MustParse(s("instanceId"))
		return func(w *parityWorld) []string {
			w.waitState(id, instance.StateCompleted)
			vars, err := w.ds.eng.GetVariables(w.admin, id)
			return problem(err == nil && vars["work"] != nil, "end-session output not persisted")
		}
	case "notification_mark_read", "notification_dismiss":
		return func(w *parityWorld) []string {
			rows, err := w.ds.notifRepo.List(w.admin, notification.ListFilters{})
			if err != nil {
				return []string{err.Error()}
			}
			found := false
			for _, n := range rows {
				if tool == "notification_mark_read" {
					if !n.Read {
						return []string{"notification remains unread"}
					}
					found = true
				} else if n.ID.String() == s("id") {
					found = n.Dismissed
				}
			}
			return problem(found, "notification effect absent")
		}
	case "schedule_create", "schedule_update":
		return func(w *parityWorld) []string {
			rows, err := w.ds.scheduleSvc.List(w.admin)
			if err != nil {
				return []string{err.Error()}
			}
			for _, row := range rows {
				if row.WorkflowName == s("workflowName") {
					return problem(row.CronExpr == s("cronExpr") && row.Timezone == s("timezone") && !row.Enabled, "schedule fields not persisted")
				}
			}
			return []string{"schedule missing"}
		}
	case "schedule_delete":
		return func(w *parityWorld) []string {
			_, err := w.ds.scheduleSvc.Get(w.admin, uuid.MustParse(s("id")))
			return problem(err != nil, "deleted schedule remains")
		}
	case "system_settings_update":
		return func(w *parityWorld) []string {
			v, err := w.ds.SystemSettings.ReadInternal(w.admin)
			return problem(err == nil && v.CatalogURL == s("catalogUrl") && v.TeamsWebhookURL == s("teamsWebhookUrl"), "settings raw values not persisted")
		}
	case "system_update_queue_config":
		return func(w *parityWorld) []string {
			return problem(w.ds.cfg.Queue.GlobalCap == 4 && w.ds.cfg.Queue.PerUserCap == 2, "queue caps not updated")
		}
	case "system_update_teams_config":
		return func(w *parityWorld) []string {
			v := w.ds.settings.GetTeams()
			return problem(v.Enabled && v.WebhookURL == s("webhookUrl"), "teams config not persisted")
		}
	case "model_identity_policy_update":
		before, err := w.ds.IdentityPolicy.Get(w.admin)
		require.NoError(t, err)
		return func(w *parityWorld) []string {
			p, err := w.ds.IdentityPolicy.Get(w.admin)
			return problem(err == nil && p.Revision == before.Revision+1 && len(p.Rules) == 1 && p.Rules[0].Tier == "deepseek-flash", "identity policy rules/revision not persisted")
		}
	case "model_catalog_refresh":
		before, err := w.ds.catalogStore.Snapshot(w.admin)
		require.NoError(t, err)
		return func(w *parityWorld) []string {
			after, err := w.ds.catalogStore.Snapshot(w.admin)
			if err != nil {
				return []string{err.Error()}
			}
			if len(after.Reports) != len(before.Reports)+1 {
				return []string{"refresh report not persisted"}
			}
			report := after.Reports[len(after.Reports)-1]
			return problem(regexp.MustCompile(`^refresh-[0-9a-f]{16}$`).MatchString(report.ID), "refresh id format differs from producer")
		}
	case "token_create":
		return func(w *parityWorld) []string {
			rows, err := w.ds.tokenSvc.List(w.admin)
			if err != nil {
				return []string{err.Error()}
			}
			for _, r := range rows {
				if r.Label == s("label") {
					return problem(r.TokenHash != "" && r.ID != uuid.Nil, "token hash/id not persisted")
				}
			}
			return []string{"token absent"}
		}
	case "token_revoke":
		return func(w *parityWorld) []string {
			rows, err := w.ds.tokenSvc.List(w.admin)
			if err != nil {
				return []string{err.Error()}
			}
			for _, r := range rows {
				if r.ID.String() == s("id") {
					return []string{"revoked token remains"}
				}
			}
			return nil
		}
	case "user_set_role":
		return func(w *parityWorld) []string {
			u, err := w.ds.userRepo.GetByID(w.admin, uuid.MustParse(s("id")))
			return problem(err == nil && string(u.Role) == s("role"), "user role not persisted")
		}
	}
	if strings.HasPrefix(tool, "workflow_") {
		return parityWorkflowSink(t, tool, in, w)
	}
	return nil
}

func parityWorkflowSink(t *testing.T, tool string, in caseInput, w *parityWorld) func(*parityWorld) []string {
	t.Helper()
	args := in.Args
	s := func(key string) string { v, _ := args[key].(string); return v }
	name := s("name")
	var expectedDefinition *workflow.Workflow
	var transferDefinition []byte
	destination, destinationOwner, shared := name, localDefaultUser, false
	switch tool {
	case "workflow_create", "workflow_update":
		expectedDefinition = new(workflow.Workflow)
		require.NoError(t, json.Unmarshal([]byte(s("manifest")), expectedDefinition))
		destination = expectedDefinition.Name
	case "workflow_transfer_ownership":
		var err error
		transferDefinition, err = os.ReadFile(filepath.Join(w.ds.cfg.Workspace.Path, "users", localDefaultUser.String(), name, "workflow.json"))
		require.NoError(t, err)
	case "workflow_copy", "workflow_duplicate", "workflow_rename", "workflow_publish":
		var err error
		expectedDefinition, err = w.ds.workflowSvc.Load(w.admin, name)
		require.NoError(t, err)
		if tool == "workflow_publish" {
			destination, shared = s("publishedName"), true
		} else {
			destination = s("newName")
		}
		expectedDefinition.Name = destination
	case "workflow_group_upsert", "workflow_group_delete":
		expectedDefinition = new(workflow.Workflow)
		require.NoError(t, json.Unmarshal([]byte(parityManifests["fx-group"]), expectedDefinition))
		if tool == "workflow_group_upsert" {
			var up workflow.GroupUpsert
			require.NoError(t, json.Unmarshal([]byte(s("group")), &up))
			expectedDefinition.Nodes[0].Config.Group = &up.Config
		} else {
			expectedDefinition.Nodes = expectedDefinition.Nodes[1:]
			expectedDefinition.Edges = []workflow.Edge{}
		}
	}
	if expectedDefinition != nil {
		reason := map[string]workflow.SaveReason{
			"workflow_create": workflow.SaveReasonCreate, "workflow_update": workflow.SaveReasonUpdate,
			"workflow_copy": workflow.SaveReasonCopy, "workflow_duplicate": workflow.SaveReasonDuplicate,
			"workflow_rename": workflow.SaveReasonRename, "workflow_publish": workflow.SaveReasonPublish,
			"workflow_group_upsert": workflow.SaveReasonUpdate, "workflow_group_delete": workflow.SaveReasonUpdate,
		}[tool]
		scope, owner := workflow.ScopeLabelPrivate, localDefaultUser
		if shared {
			scope, owner = workflow.ScopeLabelShared, uuid.Nil
		}
		expectedDefinition.Presentation = &workflow.Presentation{Reason: reason, Scope: scope, OwnerID: owner, Name: destination, Retained: workflow.RetainedLayout{Source: workflow.RetainedNone}}
		if tool == "workflow_copy" || tool == "workflow_duplicate" || tool == "workflow_publish" {
			expectedDefinition.ID = uuid.Nil
		}
	}
	beforeAudit := int(0)
	require.NoError(t, w.ds.db.QueryRow("SELECT COUNT(*) FROM audit_events").Scan(&beforeAudit))
	return func(w *parityWorld) []string {
		var problems []string
		expect := func(ok bool, msg string) {
			if !ok {
				problems = append(problems, msg)
			}
		}
		switch tool {
		case "workflow_create", "workflow_update":
			if name == "" {
				name = "fx-new"
			}
			wf, err := w.ds.workflowSvc.Load(w.admin, name)
			expect(err == nil, "workflow missing")
			if err == nil {
				want := "created"
				if tool == "workflow_update" {
					want = "updated"
				}
				expect(wf.Description == want, "definition bytes/description not saved")
			}
		case "workflow_delete":
			_, err := w.ds.workflowSvc.Load(w.admin, name)
			expect(err != nil, "deleted workflow remains")
		case "workflow_write_file", "workflow_delete_file":
			var data []byte
			var err error
			if name == "@lib" {
				scope := workflow.Private(localDefaultUser)
				data, err = w.ds.workflowSvc.LibraryRead(w.admin, &scope, s("path"))
			} else {
				data, err = w.ds.fileReader.ReadFile(localDefaultUser, name, s("path"))
			}
			if tool == "workflow_delete_file" {
				expect(err != nil, "deleted file remains")
			} else {
				expect(err == nil && string(data) == s("content"), "file bytes not persisted")
			}
		case "workflow_copy", "workflow_duplicate", "workflow_rename":
			wf, err := w.ds.workflowSvc.Load(w.admin, s("newName"))
			expect(err == nil && wf != nil && wf.Name == s("newName"), "destination definition missing/wrong")
			if tool == "workflow_rename" {
				_, err = w.ds.workflowSvc.Load(w.admin, name)
				expect(err != nil, "rename left source visible")
			}
		case "workflow_publish":
			wf, err := w.ds.workflowSvc.Load(w.admin, s("publishedName"))
			expect(err == nil && wf != nil, "published definition missing")
		case "workflow_unpublish":
			wf, err := w.ds.workflowSvc.Load(w.admin, name)
			expect(err != nil || wf == nil, "unpublished shared definition remains")
		case "workflow_set_visibility", "workflow_archive", "workflow_unarchive":
			var archived bool
			var visibility string
			var err error
			if tool == "workflow_set_visibility" {
				err = w.ds.db.QueryRow("SELECT visibility FROM published_workflows WHERE name = ?", name).Scan(&visibility)
			} else {
				err = w.ds.db.QueryRow("SELECT archived FROM workflow_identity WHERE name = ?", name).Scan(&archived)
			}
			expect(err == nil, "workflow identity/publication missing")
			if tool == "workflow_set_visibility" {
				expect(visibility == s("visibility"), "visibility not persisted")
			} else {
				expect(archived == (tool == "workflow_archive"), "archive state not persisted")
			}
		case "workflow_transfer_ownership":
			owner := uuid.MustParse(s("newOwner"))
			data, err := os.ReadFile(filepath.Join(w.ds.cfg.Workspace.Path, "users", owner.String(), name, "workflow.json"))
			expect(err == nil && bytes.Equal(data, transferDefinition), "transferred definition bytes differ at new owner")
			_, err = w.ds.workflowSvc.LoadAs(w.admin, owner, name)
			expect(err == nil, "new owner cannot load definition")
			_, err = os.Stat(filepath.Join(w.ds.cfg.Workspace.Path, "users", localDefaultUser.String(), name))
			expect(os.IsNotExist(err), "old owner's folder remains")
		case "workflow_group_upsert", "workflow_group_delete":
			wf, err := w.ds.workflowSvc.Load(w.admin, name)
			expect(err == nil, "group workflow missing")
			if err == nil {
				found := false
				for _, n := range wf.Nodes {
					if n.ID == "fan" {
						found = true
						expect(n.Type == workflow.NodeTypeParallelGroup, "group node type changed")
					}
				}
				expect(found == (tool == "workflow_group_upsert"), "group graph mutation not saved")
			}
		default:
			return []string{"missing explicit workflow sink for " + tool}
		}
		if expectedDefinition != nil {
			path := filepath.Join(w.ds.cfg.Workspace.Path, "users", destinationOwner.String(), destination, "workflow.json")
			if shared {
				path = filepath.Join(w.ds.cfg.Workspace.Path, "shared", destination, "workflow.json")
			}
			data, err := os.ReadFile(path)
			expect(err == nil, "destination definition bytes missing")
			if err == nil {
				var got workflow.Workflow
				require.NoError(t, json.Unmarshal(data, &got))
				problems = append(problems, parityDefinitionProblems(path, *expectedDefinition, &got)...)
			}
		}
		var afterAudit int
		require.NoError(t, w.ds.db.QueryRow("SELECT COUNT(*) FROM audit_events").Scan(&afterAudit))
		// Private updates, file edits and copying are intentionally unaudited:
		// workflow/service.go, service_revision.go and library_service.go emit only
		// shared overrides. Lifecycle operations, and create plus group upsert and
		// delete (G-19, owner decision 2026-12-09), emit one named audit event.
		switch tool {
		case "workflow_update", "workflow_write_file", "workflow_delete_file", "workflow_copy":
			expect(afterAudit == beforeAudit, "private edit unexpectedly emitted an audit event")
		default:
			expect(afterAudit == beforeAudit+1, "workflow lifecycle did not emit exactly one audit event")
		}
		return problems
	}
}
