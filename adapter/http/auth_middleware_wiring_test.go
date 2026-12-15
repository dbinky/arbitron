package http

import (
	"testing"

	"github.com/arbitron/arbitron/domain/identity"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The per-mode nil-invariant is enforced at construction time: a half-wired mode
// panics at wire time (a startup/programmer error) rather than nil-dereffing on
// the request path. These tests pin that the named sub-structs + assertModeWired
// fallback actually fire.

func wiringGroups() identity.GroupConfig {
	return identity.GroupConfig{DefaultGroup: "default"}
}

func TestAuthMiddleware_EdgeMissingVerifier_PanicsAtWireTime(t *testing.T) {
	assert.Panics(t, func() {
		NewEdgeAuthMiddleware(cfHeader, nil /* verifier */, &fakeEmailProvisioner{}, newFakeUserRepo(), wiringGroups())
	}, "edge mode without a verifier must panic at construction")
}

func TestAuthMiddleware_EdgeMissingProvisioner_PanicsAtWireTime(t *testing.T) {
	assert.Panics(t, func() {
		NewEdgeAuthMiddleware(cfHeader, &fakeEdgeVerifier{}, nil /* provisioner */, newFakeUserRepo(), wiringGroups())
	}, "edge mode without a provisioner must panic at construction")
}

func TestAuthMiddleware_OrgMissingSessions_PanicsAtWireTime(t *testing.T) {
	assert.Panics(t, func() {
		NewAuthMiddleware(identity.ModeOrg, "sid", nil /* sessions */, nil, newFakeUserRepo(), wiringGroups())
	}, "org mode without a session repository must panic at construction")
}

func TestAuthMiddleware_MissingUsers_PanicsAtWireTime(t *testing.T) {
	assert.Panics(t, func() {
		NewAuthMiddleware(identity.ModeLocal, "", nil, nil, nil /* users */, wiringGroups())
	}, "every mode requires a user repository")
}

// Sanity: correctly-wired constructors do NOT panic and select the right mode.
func TestAuthMiddleware_WellWired_NoPanic(t *testing.T) {
	require.NotPanics(t, func() {
		m := NewAuthMiddleware(identity.ModeLocal, "", nil, nil, newFakeUserRepo(), wiringGroups())
		assert.NotNil(t, m.localMode)
		assert.Nil(t, m.org)
		assert.Nil(t, m.edge)
	})
	require.NotPanics(t, func() {
		m := NewEdgeAuthMiddleware(cfHeader, &fakeEdgeVerifier{}, &fakeEmailProvisioner{}, newFakeUserRepo(), wiringGroups())
		assert.NotNil(t, m.edge)
		assert.Nil(t, m.org)
		assert.Nil(t, m.localMode)
	})
}

// The org leg of the same invariant: a well-wired org middleware carries only
// the org sub-struct, and a wired token repository is kept on local mode solely
// for TokenID stamping.
func TestAuthMiddleware_OrgWellWired_NoPanic(t *testing.T) {
	var m *AuthMiddleware
	require.NotPanics(t, func() {
		m = NewAuthMiddleware(identity.ModeOrg, "sid", newFakeSessionRepo(), newFakeTokenRepo(), newFakeUserRepo(), wiringGroups())
		assert.NotNil(t, m.org)
		assert.Nil(t, m.edge)
		assert.Nil(t, m.localMode)
	})
	m.Stop()

	require.NotPanics(t, func() {
		m := NewAuthMiddleware(identity.ModeLocal, "", nil, newFakeTokenRepo(), newFakeUserRepo(), wiringGroups())
		assert.NotNil(t, m.localMode)
		assert.NotNil(t, m.localMode.tokens, "a wired token repository is kept for TokenID stamping")
	})
}

// A mode string outside the three known values is bad wiring input: it must
// panic at construction (every sub-struct would be nil), never build a
// middleware that nil-derefs on the request path.
func TestAuthMiddleware_UnknownMode_PanicsAtWireTime(t *testing.T) {
	assert.PanicsWithValue(t, `auth: unknown mode "bogus"`, func() {
		NewAuthMiddleware(identity.Mode("bogus"), "", nil, nil, newFakeUserRepo(), wiringGroups())
	}, "an unknown mode must panic at construction")
}

// The wire-time fallback the named sub-structs document, exercised directly:
// a ModeLocal AuthMiddleware whose localMode was never set (reachable only by
// bypassing the constructor) still panics rather than nil-dereffing on the
// request path.
func TestAuthMiddleware_LocalModeUnwired_PanicsAtWireTime(t *testing.T) {
	m := &AuthMiddleware{mode: identity.ModeLocal, users: newFakeUserRepo()}
	assert.PanicsWithValue(t, "auth: local mode requires local state", func() {
		m.assertModeWired()
	}, "local mode without local state must panic at wire time")
}
