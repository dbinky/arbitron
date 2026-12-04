package http

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apidto"
	"github.com/arbitron/arbitron/domain/identity"
)

func mintTestToken(t *testing.T, h *TokenHandler, uid uuid.UUID) string {
	t.Helper()
	w := httptest.NewRecorder()
	h.Create(w, tokenReq(http.MethodPost, "/tokens", `{"label":"ci"}`, uid, ""))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var created apidto.TokenCreated
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	return created.Token.ID
}

func TestTokenRevoke_CanonicalJSON_Roles(t *testing.T) {
	t.Run("owner revokes with a JSON result", func(t *testing.T) {
		h, repo := newTokenHandler()
		uid := uuid.New()
		id := mintTestToken(t, h, uid)
		w := httptest.NewRecorder()
		h.Revoke(w, tokenReq(http.MethodDelete, "/tokens/"+id+"?result=json", "", uid, id))
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		assert.JSONEq(t, `{"status":"revoked","id":"`+id+`"}`, w.Body.String())
		assert.Empty(t, repo.toks)
	})
	t.Run("another user cannot revoke (404, token kept)", func(t *testing.T) {
		h, repo := newTokenHandler()
		id := mintTestToken(t, h, uuid.New())
		w := httptest.NewRecorder()
		h.Revoke(w, tokenReq(http.MethodDelete, "/tokens/"+id+"?result=json", "", uuid.New(), id))
		require.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
		assert.Len(t, repo.toks, 1)
	})
	t.Run("an admin cannot revoke another user's personal token", func(t *testing.T) {
		h, repo := newTokenHandler()
		id := mintTestToken(t, h, uuid.New())
		req := tokenReq(http.MethodDelete, "/tokens/"+id+"?result=json", "", uuid.New(), id)
		req = req.WithContext(identity.WithIdentity(req.Context(), identity.Identity{UserID: uuid.New(), Username: "admin", Role: identity.RoleAdmin}))
		w := httptest.NewRecorder()
		h.Revoke(w, req)
		require.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
		assert.Len(t, repo.toks, 1)
	})
	t.Run("unsupported result value revokes nothing", func(t *testing.T) {
		h, repo := newTokenHandler()
		uid := uuid.New()
		id := mintTestToken(t, h, uid)
		w := httptest.NewRecorder()
		h.Revoke(w, tokenReq(http.MethodDelete, "/tokens/"+id+"?result=yaml", "", uid, id))
		require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
		assert.Len(t, repo.toks, 1)
	})
}
