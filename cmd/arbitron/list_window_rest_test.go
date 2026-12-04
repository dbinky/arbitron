package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/schedule"
)

// seedListWindowFixtures gives every windowed admin list at least two items:
// a second file in legacy-orphan, a second user row (apiRegularUser), two
// admin tokens and two admin schedules. It returns the local admin context.
func seedListWindowFixtures(t *testing.T, ds *domainStack, workspaceDir string) context.Context {
	t.Helper()
	admin := adminCtxForLocalUser(t, ds)
	for _, name := range []string{"a.md", "notes.md"} {
		require.NoError(t, os.WriteFile(filepath.Join(workspaceDir, "users", localDefaultUser.String(), "legacy-orphan", name), []byte("synthetic notes\n"), 0o600))
	}
	require.NoError(t, os.WriteFile(filepath.Join(workspaceDir, "users", groupOtherUser.String(), "hidden-child", "own.md"), []byte("private\n"), 0o600))
	require.NoError(t, ds.userRepo.Create(context.Background(), &instance.User{ID: apiRegularUser, Username: "regular", Role: identity.RoleUser}))
	for i, label := range []string{"window-a", "window-b"} {
		_, tok, err := ds.tokenSvc.Mint(admin, label)
		require.NoError(t, err)
		_, err = ds.db.Exec(`UPDATE api_tokens SET created_at = ? WHERE id = ?`, fmt.Sprintf("2020-01-02T03:04:0%dZ", i), tok.ID.String())
		require.NoError(t, err)
	}
	for i, cron := range []string{"0 9 * * *", "0 10 * * *"} {
		s, err := ds.scheduleSvc.Create(admin, schedule.CreateInput{WorkflowName: "legacy-orphan", CronExpr: cron, Timezone: "UTC"})
		require.NoError(t, err)
		_, err = ds.db.Exec(`UPDATE schedules SET created_at = ? WHERE id = ?`, fmt.Sprintf("2020-01-02T03:04:0%dZ", i), s.ID.String())
		require.NoError(t, err)
	}
	return admin
}

// jsonItems decodes a JSON array (or the array under field) into raw items.
func jsonItems(t *testing.T, body []byte, field string) []json.RawMessage {
	t.Helper()
	raw := json.RawMessage(body)
	if field != "" {
		var obj map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(body, &obj), string(body))
		var ok bool
		raw, ok = obj[field]
		require.True(t, ok, "missing %q in %s", field, body)
	}
	var items []json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &items), string(body))
	require.NotNil(t, items, "a list must encode as [], never null: %s", body)
	return items
}

// windowOf is the reference window: full[offset : offset+limit], clamped.
func windowOf(full []json.RawMessage, offset, limit int) []json.RawMessage {
	if offset > len(full) {
		offset = len(full)
	}
	end := len(full)
	if limit < end-offset {
		end = offset + limit
	}
	return append([]json.RawMessage{}, full[offset:end]...)
}

// itemNames extracts the "name" key of each item.
func itemNames(t *testing.T, items []json.RawMessage) []string {
	t.Helper()
	names := make([]string, 0, len(items))
	for _, it := range items {
		var v struct {
			Name string `json:"name"`
		}
		require.NoError(t, json.Unmarshal(it, &v))
		names = append(names, v.Name)
	}
	return names
}

// listWindowErr decodes the REST error envelope.
func listWindowErr(t *testing.T, body []byte) (code, message string) {
	t.Helper()
	var env struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	require.NoError(t, json.Unmarshal(body, &env), string(body))
	return env.Code, env.Error
}

func getItems(t *testing.T, h http.Handler, target, field string) []json.RawMessage {
	t.Helper()
	rec := apiCall(t, h, http.MethodGet, target, nil)
	require.Equal(t, http.StatusOK, rec.Code, "%s: %s", target, rec.Body.String())
	return jsonItems(t, rec.Body.Bytes(), field)
}

func TestListWindowREST_WorkflowsSliceTheVisibleList(t *testing.T) {
	ds, ws := bootGroupAuthoringStack(t)
	seedListWindowFixtures(t, ds, ws)
	h := apiRouterLocal(t, ds)

	full := getItems(t, h, "/api/v1/workflows", "")
	require.GreaterOrEqual(t, len(full), 2)
	assert.Equal(t, []string{"group-child", "legacy-orphan"}, itemNames(t, full))
	for _, tc := range []struct {
		query         string
		offset, limit int
	}{
		{"?limit=1", 0, 1},
		{"?limit=1&offset=1", 1, 1},
		{"?offset=1", 1, len(full)},
		{"?limit=1000", 0, 1000},
		{"?offset=99", 99, 1},
	} {
		assert.Equal(t, windowOf(full, tc.offset, tc.limit), getItems(t, h, "/api/v1/workflows"+tc.query, ""), tc.query)
	}
	rec := apiCall(t, h, http.MethodGet, "/api/v1/workflows?offset=99", nil)
	assert.Equal(t, "[]\n", rec.Body.String(), "an empty window is [] not null")
}

func TestListWindowREST_RegularUserWindowAppliesAfterVisibility(t *testing.T) {
	ds, ws := bootGroupAuthoringStack(t)
	seedListWindowFixtures(t, ds, ws)
	other := apiRouterAs(t, ds, apiRegular(groupOtherUser))

	full := getItems(t, other, "/api/v1/workflows", "")
	names := itemNames(t, full)
	assert.Equal(t, []string{"hidden-child"}, names)
	assert.Contains(t, names, "hidden-child", "the owner sees their private workflow")
	assert.NotContains(t, names, "group-child", "another user's private workflow is never listed")
	assert.NotContains(t, names, "legacy-orphan")
	assert.Equal(t, windowOf(full, 0, 1), getItems(t, other, "/api/v1/workflows?limit=1", ""))
	for _, q := range []string{"?limit=1000", "?offset=1", "?limit=1&offset=1"} {
		assert.NotContains(t, itemNames(t, getItems(t, other, "/api/v1/workflows"+q, "")), "group-child", q)
	}

	adminNames := itemNames(t, getItems(t, apiRouterLocal(t, ds), "/api/v1/workflows?limit=1000", ""))
	assert.NotContains(t, adminNames, "hidden-child", "even an admin's window never includes another user's private workflow")
}

func TestListWindowREST_WorkflowFilesWindowAndOwnership(t *testing.T) {
	ds, ws := bootGroupAuthoringStack(t)
	seedListWindowFixtures(t, ds, ws)
	h := apiRouterLocal(t, ds)

	full := getItems(t, h, "/api/v1/workflows/legacy-orphan/files", "")
	var paths []string
	for _, raw := range full {
		var path string
		require.NoError(t, json.Unmarshal(raw, &path))
		paths = append(paths, path)
	}
	assert.Equal(t, []string{"a.md", "notes.md"}, paths)
	require.GreaterOrEqual(t, len(full), 2)
	assert.Equal(t, windowOf(full, 1, 1), getItems(t, h, "/api/v1/workflows/legacy-orphan/files?limit=1&offset=1", ""))
	assert.Equal(t, windowOf(full, 0, 1), getItems(t, h, "/api/v1/workflows/legacy-orphan/files?limit=1", ""))

	rec := apiCall(t, h, http.MethodGet, "/api/v1/workflows/legacy-orphan/files?offset=-1", nil)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	code, msg := listWindowErr(t, rec.Body.Bytes())
	assert.Equal(t, "BAD_REQUEST", code)
	assert.Equal(t, "invalid list window: offset must be an integer >= 0", msg)

	other := apiRouterAs(t, ds, apiRegular(groupOtherUser))
	rec = apiCall(t, other, http.MethodGet, "/api/v1/workflows/legacy-orphan/files?limit=1", nil)
	assert.Equal(t, http.StatusNotFound, rec.Code, "another user's private workflow is invisible: %s", rec.Body.String())
	own := getItems(t, other, "/api/v1/workflows/hidden-child/files?limit=1", "")
	assert.Len(t, own, 1, "the owner (a regular user) may window their own files")
}

func TestListWindowREST_UsersAdminOnlyAndInvalidWindow(t *testing.T) {
	ds, ws := bootGroupAuthoringStack(t)
	seedListWindowFixtures(t, ds, ws)
	h := apiRouterLocal(t, ds)

	full := getItems(t, h, "/api/v1/users", "")
	require.GreaterOrEqual(t, len(full), 2)
	assert.Equal(t, windowOf(full, 1, 1), getItems(t, h, "/api/v1/users?limit=1&offset=1", ""))
	assert.Equal(t, windowOf(full, 5, 1), getItems(t, h, "/api/v1/users?offset=5", ""))

	rec := apiCall(t, h, http.MethodGet, "/api/v1/users?limit=0", nil)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	code, msg := listWindowErr(t, rec.Body.Bytes())
	assert.Equal(t, "BAD_REQUEST", code)
	assert.Equal(t, "invalid list window: limit must be an integer >= 1", msg)

	// No regular user may list users: refused by the service, through the real router.
	rec = apiCall(t, apiRouterAs(t, ds, apiRegular(apiRegularUser)), http.MethodGet, "/api/v1/users?limit=1", nil)
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	code, _ = listWindowErr(t, rec.Body.Bytes())
	assert.Equal(t, "FORBIDDEN", code)
	_, err := ds.userSvc.List(identity.WithIdentity(context.Background(), apiRegular(apiRegularUser)))
	assert.ErrorIs(t, err, identity.ErrForbidden, "authorization lives in the service")
}

func TestListWindowREST_TokensAndSchedulesWindowOnlyTheCallersItems(t *testing.T) {
	ds, ws := bootGroupAuthoringStack(t)
	seedListWindowFixtures(t, ds, ws)
	h := apiRouterLocal(t, ds)

	tokens := getItems(t, h, "/api/v1/tokens", "")
	require.GreaterOrEqual(t, len(tokens), 2)
	assert.Equal(t, windowOf(tokens, 1, 1), getItems(t, h, "/api/v1/tokens?limit=1&offset=1", ""))

	regularCtx := identity.WithIdentity(context.Background(), apiRegular(apiRegularUser))
	_, _, err := ds.tokenSvc.Mint(regularCtx, "regular-a")
	require.NoError(t, err)
	regular := apiRouterAs(t, ds, apiRegular(apiRegularUser))
	own := getItems(t, regular, "/api/v1/tokens?limit=5", "")
	require.Len(t, own, 1, "a regular user windows only their own tokens")
	var tok struct {
		Label string `json:"label"`
	}
	require.NoError(t, json.Unmarshal(own[0], &tok))
	assert.Equal(t, "regular-a", tok.Label)
	svcToks, err := ds.tokenSvc.List(regularCtx)
	require.NoError(t, err)
	assert.Len(t, svcToks, 1, "the service scopes tokens to the caller before any window")

	scheds := getItems(t, h, "/api/v1/schedules", "schedules")
	require.GreaterOrEqual(t, len(scheds), 2)
	assert.Equal(t, windowOf(scheds, 1, 1), getItems(t, h, "/api/v1/schedules?limit=1&offset=1", "schedules"))
	assert.Equal(t, windowOf(scheds, 0, 1), getItems(t, h, "/api/v1/schedules?workflowName=legacy-orphan&limit=1", "schedules"))
	rec := apiCall(t, h, http.MethodGet, "/api/v1/schedules?offset=99", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.JSONEq(t, `{"schedules":[]}`, rec.Body.String(), "the window applies to the inner array; the envelope stays")

	otherScheds := getItems(t, apiRouterAs(t, ds, apiRegular(groupOtherUser)), "/api/v1/schedules?limit=5", "schedules")
	assert.Empty(t, otherScheds, "a regular user's window never includes another creator's schedules")
	svcScheds, err := ds.scheduleSvc.List(identity.WithIdentity(context.Background(), apiRegular(groupOtherUser)))
	require.NoError(t, err)
	assert.Empty(t, svcScheds)
}
