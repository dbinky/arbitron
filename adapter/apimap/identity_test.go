package apimap

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"

	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/instance"
)

func tokenFixture() identity.Token {
	used := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	return identity.Token{ID: uuid.MustParse("00000000-0000-0000-0000-0000000000d1"), UserID: uuid.MustParse("00000000-0000-0000-0000-000000000001"), Label: "ci", Prefix: "arb_abcd", TokenHash: "SYNTHETIC-TOKEN-HASH", CreatedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), LastUsedAt: &used}
}

func TestToken_LegacyBytes(t *testing.T) {
	assert.Equal(t, `{"id":"00000000-0000-0000-0000-0000000000d1","label":"ci","prefix":"arb_abcd","created_at":"2026-01-01T00:00:00Z","last_used_at":"2026-01-02T03:04:05Z"}`, mustJSON(t, Token(tokenFixture())))
}

func TestToken_NeverCarriesHash(t *testing.T) {
	tok := tokenFixture()
	for _, v := range []any{Token(tok), Tokens([]identity.Token{tok}), TokenCreated(tok, "arb_SYNTHETIC")} {
		b := mustJSON(t, v)
		assert.NotContains(t, b, "SYNTHETIC-TOKEN-HASH")
		assert.NotContains(t, b, "token_hash")
	}
}

func TestToken_NilLastUsedOmittedAndEmptyListIsArray(t *testing.T) {
	tok := tokenFixture()
	tok.LastUsedAt = nil
	assert.NotContains(t, mustJSON(t, Token(tok)), "last_used_at")
	assert.Equal(t, "[]", mustJSON(t, Tokens(nil)))
}

func TestTokenCreated_LegacyShape(t *testing.T) {
	tok := tokenFixture()
	tok.LastUsedAt = nil
	assert.Equal(t, `{"token":{"id":"00000000-0000-0000-0000-0000000000d1","label":"ci","prefix":"arb_abcd","created_at":"2026-01-01T00:00:00Z"},"plaintext":"arb_SYNTHETIC"}`, mustJSON(t, TokenCreated(tok, "arb_SYNTHETIC")))
}

func TestUser_LegacyBytesWithoutSubjectOrEmail(t *testing.T) {
	sub, email := "SYNTHETIC-SUBJECT", "user@example.invalid"
	u := instance.User{ID: uuid.MustParse("00000000-0000-0000-0000-0000000000c1"), Subject: &sub, Email: &email, Username: "peer", Role: identity.RoleUser}
	assert.Equal(t, `{"id":"00000000-0000-0000-0000-0000000000c1","username":"peer","role":"user"}`, mustJSON(t, User(u)))
	assert.Equal(t, "[]", mustJSON(t, Users(nil)))
}
