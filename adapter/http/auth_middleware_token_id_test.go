package http

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// These tests pin identity.Identity.TokenID: the id of the API token that
// authenticated the request, uuid.Nil for every other way of authenticating.

// seedTokenForUser registers a personal API token owned by userID and returns
// its id and plaintext.
func seedTokenForUser(t *testing.T, tokens *fakeTokenRepo, userID uuid.UUID) (uuid.UUID, string) {
	t.Helper()
	plaintext, prefix, hash, err := identity.GenerateToken()
	require.NoError(t, err)
	tokenID := uuid.New()
	tokens.byHash[hash] = &identity.Token{ID: tokenID, UserID: userID, Label: "cli", Prefix: prefix, TokenHash: hash}
	return tokenID, plaintext
}

// newLocalMW builds a local-mode middleware holding the given token repository.
func newLocalMW(users instance.UserRepository, tokens identity.TokenRepository) *AuthMiddleware {
	return NewAuthMiddleware(identity.ModeLocal, "arbitron_session", nil, tokens, users, identity.GroupConfig{DefaultGroup: "default"})
}

// failingTokenRepo is a fakeTokenRepo whose GetByHash returns a plain (non
// ErrNotFound) repository error, the way a broken store would.
type failingTokenRepo struct {
	*fakeTokenRepo
	err error
}

func newFailingTokenRepo(err error) *failingTokenRepo {
	return &failingTokenRepo{fakeTokenRepo: newFakeTokenRepo(), err: err}
}

func (r *failingTokenRepo) GetByHash(context.Context, string) (*identity.Token, error) {
	r.getByHashN++
	return nil, r.err
}

// lookups reports the GetByHash call count of the fake repositories used here.
func lookups(repo identity.TokenRepository) int {
	switch r := repo.(type) {
	case *fakeTokenRepo:
		return r.getByHashN
	case *failingTokenRepo:
		return r.getByHashN
	default:
		return 0
	}
}

// noTouch fails the test when any TouchLastUsed reached the fake repository.
// Local mode never records last use.
func noTouch(t *testing.T, repo identity.TokenRepository) {
	t.Helper()
	switch r := repo.(type) {
	case *fakeTokenRepo:
		select {
		case id := <-r.touchedIDs:
			t.Fatalf("local mode must not record last use; TouchLastUsed got %v", id)
		default:
		}
	case *failingTokenRepo:
		select {
		case id := <-r.fakeTokenRepo.touchedIDs:
			t.Fatalf("local mode must not record last use; TouchLastUsed got %v", id)
		default:
		}
	}
}

// TestAuthMiddleware_Local_Bearer pins the local-mode bearer rule: the local
// admin is established exactly as before (including the 500 when the default
// user cannot be resolved), and a bearer only adds its token's id to the
// identity when that token belongs to the local default user.
func TestAuthMiddleware_Local_Bearer(t *testing.T) {
	type row struct {
		name string
		// newRepo builds the token repository this row is sent to (nil means no
		// repository is wired), the Authorization header to send and the
		// TokenID the answer must carry.
		newRepo func(t *testing.T, users *fakeUserRepo) (repo identity.TokenRepository, header string, want uuid.UUID)
		// wantLookups is the exact GetByHash call count.
		wantLookups int
	}

	rows := []row{
		{
			name: "valid token of the default user names the token",
			newRepo: func(t *testing.T, users *fakeUserRepo) (identity.TokenRepository, string, uuid.UUID) {
				tokens := newFakeTokenRepo()
				tokenID, plaintext := seedTokenForUser(t, tokens, users.defaultID)
				return tokens, "Bearer " + plaintext, tokenID
			},
			wantLookups: 1,
		},
		{
			name: "no header",
			newRepo: func(t *testing.T, users *fakeUserRepo) (identity.TokenRepository, string, uuid.UUID) {
				return nil, "", uuid.Nil
			},
		},
		{
			name: "another scheme",
			newRepo: func(t *testing.T, users *fakeUserRepo) (identity.TokenRepository, string, uuid.UUID) {
				return nil, "Basic x", uuid.Nil
			},
		},
		{
			name: "bearer with nothing after it",
			newRepo: func(t *testing.T, users *fakeUserRepo) (identity.TokenRepository, string, uuid.UUID) {
				return nil, "Bearer ", uuid.Nil
			},
		},
		{
			name: "bearer with a value that is not token-shaped",
			newRepo: func(t *testing.T, users *fakeUserRepo) (identity.TokenRepository, string, uuid.UUID) {
				return newFakeTokenRepo(), "Bearer not-a-token", uuid.Nil
			},
			wantLookups: 0,
		},
		{
			name: "token-shaped value the repository does not know",
			newRepo: func(t *testing.T, users *fakeUserRepo) (identity.TokenRepository, string, uuid.UUID) {
				tokens := newFakeTokenRepo()
				unknown, _, _, err := identity.GenerateToken()
				require.NoError(t, err)
				return tokens, "Bearer " + unknown, uuid.Nil
			},
			wantLookups: 1,
		},
		{
			name: "token created then deleted (revoked)",
			newRepo: func(t *testing.T, users *fakeUserRepo) (identity.TokenRepository, string, uuid.UUID) {
				tokens := newFakeTokenRepo()
				tokenID, plaintext := seedTokenForUser(t, tokens, users.defaultID)
				require.NoError(t, tokens.Delete(context.Background(), tokenID, users.defaultID))
				return tokens, "Bearer " + plaintext, uuid.Nil
			},
			wantLookups: 1,
		},
		{
			name: "token whose user is another user",
			newRepo: func(t *testing.T, users *fakeUserRepo) (identity.TokenRepository, string, uuid.UUID) {
				tokens := newFakeTokenRepo()
				_, plaintext := seedTokenForUser(t, tokens, uuid.New())
				return tokens, "Bearer " + plaintext, uuid.Nil
			},
			wantLookups: 1,
		},
		{
			name: "repository returns a nil token with a nil error",
			newRepo: func(t *testing.T, users *fakeUserRepo) (identity.TokenRepository, string, uuid.UUID) {
				tokens := newFakeTokenRepo()
				_, plaintext := seedTokenForUser(t, tokens, users.defaultID)
				// A broken store maps the hash to no row at all: GetByHash answers
				// (nil, nil). The lookup must yield uuid.Nil, not a nil deref.
				tokens.byHash[identity.HashToken(plaintext)] = nil
				return tokens, "Bearer " + plaintext, uuid.Nil
			},
			wantLookups: 1,
		},
		{
			name: "repository returns a plain error",
			newRepo: func(t *testing.T, users *fakeUserRepo) (identity.TokenRepository, string, uuid.UUID) {
				tokens := newFailingTokenRepo(errors.New("token store down"))
				shaped, _, _, err := identity.GenerateToken()
				require.NoError(t, err)
				return tokens, "Bearer " + shaped, uuid.Nil
			},
			wantLookups: 1,
		},
		{
			name: "nil repository",
			newRepo: func(t *testing.T, users *fakeUserRepo) (identity.TokenRepository, string, uuid.UUID) {
				shaped, _, _, err := identity.GenerateToken()
				require.NoError(t, err)
				return nil, "Bearer " + shaped, uuid.Nil
			},
		},
		{
			name: "a whitespace-padded bearer value names the token",
			newRepo: func(t *testing.T, users *fakeUserRepo) (identity.TokenRepository, string, uuid.UUID) {
				tokens := newFakeTokenRepo()
				tokenID, plaintext := seedTokenForUser(t, tokens, users.defaultID)
				return tokens, "Bearer    " + plaintext + "  ", tokenID
			},
			wantLookups: 1,
		},
		{
			name: "a lower-case bearer scheme is not a bearer",
			newRepo: func(t *testing.T, users *fakeUserRepo) (identity.TokenRepository, string, uuid.UUID) {
				tokens := newFakeTokenRepo()
				_, plaintext := seedTokenForUser(t, tokens, users.defaultID)
				return tokens, "bearer " + plaintext, uuid.Nil
			},
		},
		{
			name: "a tab after Bearer is not the scheme separator",
			newRepo: func(t *testing.T, users *fakeUserRepo) (identity.TokenRepository, string, uuid.UUID) {
				tokens := newFakeTokenRepo()
				_, plaintext := seedTokenForUser(t, tokens, users.defaultID)
				return tokens, "Bearer\t" + plaintext, uuid.Nil
			},
		},
	}

	for _, tc := range rows {
		t.Run(tc.name, func(t *testing.T) {
			users := newFakeUserRepo()
			repo, header, want := tc.newRepo(t, users)
			mw := newLocalMW(users, repo)

			// Baseline: same middleware, no header. Every other identity field of
			// the row's answer must match this one.
			baseline := &identityProbe{}
			baseReq := httptest.NewRequest(http.MethodGet, "/api/v1/instances", nil)
			baseRec := httptest.NewRecorder()
			mw.Handler(baseline.handler()).ServeHTTP(baseRec, baseReq)
			require.Equal(t, http.StatusOK, baseRec.Code)
			require.True(t, baseline.called)
			assert.Equal(t, uuid.Nil, baseline.id.TokenID, "a request with no bearer carries no token id")

			probe := &identityProbe{}
			req := httptest.NewRequest(http.MethodGet, "/api/v1/instances", nil)
			if header != "" {
				req.Header.Set("Authorization", header)
			}
			rec := httptest.NewRecorder()
			mw.Handler(probe.handler()).ServeHTTP(rec, req)

			assert.Equal(t, http.StatusOK, rec.Code, "local mode never answers 401")
			require.True(t, probe.called)
			assert.Equal(t, want, probe.id.TokenID)
			assert.Equal(t, baseline.id.UserID, probe.id.UserID)
			assert.Equal(t, baseline.id.Username, probe.id.Username)
			assert.Equal(t, baseline.id.Role, probe.id.Role)
			assert.Equal(t, baseline.id.Departments, probe.id.Departments)
			assert.Equal(t, tc.wantLookups, lookups(repo), "exactly one lookup per token-shaped value, none for the rest")
			noTouch(t, repo)
		})
	}

	// One middleware instance, four requests in order: the cached local admin is
	// never changed by a bearer, and a revoked token stops naming anything on the
	// next request without a restart.
	t.Run("one middleware, four requests in order", func(t *testing.T) {
		users := newFakeUserRepo()
		tokens := newFakeTokenRepo()
		tokenA, plaintextA := seedTokenForUser(t, tokens, users.defaultID)
		mw := newLocalMW(users, tokens)

		serve := func(header string) identity.Identity {
			probe := &identityProbe{}
			req := httptest.NewRequest(http.MethodGet, "/api/v1/instances", nil)
			req.Header.Set("Authorization", header)
			rec := httptest.NewRecorder()
			mw.Handler(probe.handler()).ServeHTTP(rec, req)
			require.Equal(t, http.StatusOK, rec.Code)
			require.True(t, probe.called)
			return probe.id
		}

		first := serve("Bearer " + plaintextA)
		assert.Equal(t, tokenA, first.TokenID, "bearer A names A")
		assert.Equal(t, identity.RoleAdmin, first.Role)

		second := serve("")
		assert.Equal(t, uuid.Nil, second.TokenID, "the cached local admin was not changed by the previous request")
		assert.Equal(t, first.UserID, second.UserID)

		require.NoError(t, tokens.Delete(context.Background(), tokenA, users.defaultID))
		third := serve("Bearer " + plaintextA)
		assert.Equal(t, uuid.Nil, third.TokenID, "a revoked token names nothing")
		assert.Equal(t, first.UserID, third.UserID, "the caller is still the local admin")
		assert.Equal(t, identity.RoleAdmin, third.Role)
	})

	// A revoked bearer must not turn a browser navigation into a 401 or a
	// redirect: local mode has no login flow.
	t.Run("browser navigation with a revoked bearer is 200", func(t *testing.T) {
		users := newFakeUserRepo()
		tokens := newFakeTokenRepo()
		tokenID, plaintext := seedTokenForUser(t, tokens, users.defaultID)
		require.NoError(t, tokens.Delete(context.Background(), tokenID, users.defaultID))
		mw := newLocalMW(users, tokens)
		probe := &identityProbe{}

		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set("Accept", "text/html,application/xhtml+xml")
		req.Header.Set("Authorization", "Bearer "+plaintext)
		rec := httptest.NewRecorder()
		mw.Handler(probe.handler()).ServeHTTP(rec, req)

		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Empty(t, rec.Header().Get("Location"), "local mode never redirects")
		require.True(t, probe.called)
		assert.Equal(t, uuid.Nil, probe.id.TokenID)
	})

	// The default user is established before any token read: when it cannot be
	// resolved the answer is today's 500 and the repository is never consulted.
	t.Run("default user cannot be resolved", func(t *testing.T) {
		users := &errUserRepo{newFakeUserRepo()}
		tokens := newFakeTokenRepo()
		_, plaintext := seedTokenForUser(t, tokens, users.defaultID)
		mw := newLocalMW(users, tokens)
		probe := &identityProbe{}

		req := httptest.NewRequest(http.MethodGet, "/api/v1/instances", nil)
		req.Header.Set("Authorization", "Bearer "+plaintext)
		rec := httptest.NewRecorder()
		mw.Handler(probe.handler()).ServeHTTP(rec, req)

		assert.Equal(t, http.StatusInternalServerError, rec.Code)
		assert.False(t, probe.called)
		assert.Equal(t, 0, tokens.getByHashN, "the token is not read when no identity could be established")
	})
}

// TestAuthMiddleware_Org_TokenID pins the org-mode half: a bearer names its
// token, a session cookie does not, and a cookie that wins does not read the
// token repository at all.
func TestAuthMiddleware_Org_TokenID(t *testing.T) {
	t.Run("bearer request carries the token id", func(t *testing.T) {
		users := newFakeUserRepo()
		tokens := newFakeTokenRepo()
		uid, tokenID, plaintext := seedOrgBearer(t, users, tokens)
		mw := NewAuthMiddleware(identity.ModeOrg, "arbitron_session", newFakeSessionRepo(), tokens, users, identity.GroupConfig{DefaultGroup: "default"})

		got := serveOrg(t, mw, func(r *http.Request) {
			r.Header.Set("Authorization", "Bearer "+plaintext)
		})
		assert.Equal(t, uid, got.UserID)
		assert.Equal(t, tokenID, got.TokenID)
	})

	t.Run("session cookie carries no token id", func(t *testing.T) {
		users := newFakeUserRepo()
		uid := uuid.New()
		users.byID[uid] = &instance.User{ID: uid, Username: "bob", Role: identity.RoleUser}
		sessions := newFakeSessionRepo()
		sessions.byToken["cookie-token"] = &identity.Session{ID: "cookie-token", UserID: uid, ExpiresAt: time.Now().Add(time.Hour)}
		tokens := newFakeTokenRepo()
		mw := NewAuthMiddleware(identity.ModeOrg, "arbitron_session", sessions, tokens, users, identity.GroupConfig{DefaultGroup: "default"})

		got := serveOrg(t, mw, func(r *http.Request) {
			r.AddCookie(&http.Cookie{Name: "arbitron_session", Value: "cookie-token"})
		})
		assert.Equal(t, uid, got.UserID)
		assert.Equal(t, uuid.Nil, got.TokenID)
		assert.Equal(t, 0, tokens.getByHashN)
	})

	t.Run("valid cookie wins over a valid bearer", func(t *testing.T) {
		users := newFakeUserRepo()
		cookieUID := uuid.New()
		users.byID[cookieUID] = &instance.User{ID: cookieUID, Username: "bob", Role: identity.RoleUser}
		sessions := newFakeSessionRepo()
		sessions.byToken["cookie-token"] = &identity.Session{ID: "cookie-token", UserID: cookieUID, ExpiresAt: time.Now().Add(time.Hour)}
		tokens := newFakeTokenRepo()
		_, _, plaintext := seedOrgBearer(t, users, tokens)
		mw := NewAuthMiddleware(identity.ModeOrg, "arbitron_session", sessions, tokens, users, identity.GroupConfig{DefaultGroup: "default"})

		got := serveOrg(t, mw, func(r *http.Request) {
			r.AddCookie(&http.Cookie{Name: "arbitron_session", Value: "cookie-token"})
			r.Header.Set("Authorization", "Bearer "+plaintext)
		})
		assert.Equal(t, cookieUID, got.UserID, "the cookie's user wins")
		assert.Equal(t, uuid.Nil, got.TokenID, "a cookie-authenticated request carries no token id")
		assert.Equal(t, 0, tokens.getByHashN, "the bearer is not looked up when the cookie matched")
	})

	t.Run("invalid org bearer is still 401", func(t *testing.T) {
		users := newFakeUserRepo()
		tokens := newFakeTokenRepo()
		mw := NewAuthMiddleware(identity.ModeOrg, "arbitron_session", newFakeSessionRepo(), tokens, users, identity.GroupConfig{DefaultGroup: "default"})
		probe := &identityProbe{}

		unknown, _, _, err := identity.GenerateToken()
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/instances", nil)
		req.Header.Set("Authorization", "Bearer "+unknown)
		rec := httptest.NewRecorder()
		mw.Handler(probe.handler()).ServeHTTP(rec, req)

		assert.Equal(t, http.StatusUnauthorized, rec.Code)
		assert.False(t, probe.called)
	})
}

// seedOrgBearer registers an org-mode user and a token owned by them.
func seedOrgBearer(t *testing.T, users *fakeUserRepo, tokens *fakeTokenRepo) (uid, tokenID uuid.UUID, plaintext string) {
	t.Helper()
	uid = uuid.New()
	users.byID[uid] = &instance.User{ID: uid, Username: "carol", Role: identity.RoleUser}
	plaintext, prefix, hash, err := identity.GenerateToken()
	require.NoError(t, err)
	tokenID = uuid.New()
	tokens.byHash[hash] = &identity.Token{ID: tokenID, UserID: uid, Label: "cli", Prefix: prefix, TokenHash: hash}
	return uid, tokenID, plaintext
}

// serveOrg drives one request through mw and returns the identity it carried.
func serveOrg(t *testing.T, mw *AuthMiddleware, decorate func(*http.Request)) identity.Identity {
	t.Helper()
	probe := &identityProbe{}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/instances", nil)
	decorate(req)
	rec := httptest.NewRecorder()
	mw.Handler(probe.handler()).ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.True(t, probe.called)
	return probe.id
}

// TestAuthMiddleware_Edge_TokenID pins that edge mode never sets TokenID, even
// when the request also carries a token-shaped bearer: edge mode consults no
// token repository.
func TestAuthMiddleware_Edge_TokenID(t *testing.T) {
	users := newFakeUserRepo()
	verifier := &fakeEdgeVerifier{email: "alice@example.com"}
	mw := newEdgeMW(t, users, verifier)
	probe := &identityProbe{}

	shaped, _, _, err := identity.GenerateToken()
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/instances", nil)
	req.Header.Set(cfHeader, "good.jwt")
	req.Header.Set("Authorization", "Bearer "+shaped)
	rec := httptest.NewRecorder()
	mw.Handler(probe.handler()).ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.True(t, probe.called)
	assert.Equal(t, "alice@example.com", probe.id.Username, "the edge user is the caller")
	assert.Equal(t, uuid.Nil, probe.id.TokenID, "edge mode never carries a token id")
}
