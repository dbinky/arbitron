package apimap

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/domain/layout"
)

// Happy path: a view with EVERY field populated encodes byte-identically
// through the apidto copy, so no nested field is dropped or renamed.
func TestLayoutView_FullyPopulatedMatchesDomainJSON(t *testing.T) {
	var v layout.View
	fillAll(t, reflect.ValueOf(&v).Elem(), "View")
	want, err := json.Marshal(v)
	require.NoError(t, err)
	got, err := json.Marshal(LayoutView(v))
	require.NoError(t, err)
	assert.JSONEq(t, string(want), string(got))
	assert.Equal(t, string(want), string(got), "field order must match the domain type too")
}

// Edge: the zero view keeps nil findings as null and omits every optional
// pointer, exactly like the domain encoding.
func TestLayoutView_ZeroValueMatchesDomainJSON(t *testing.T) {
	want, err := json.Marshal(layout.View{})
	require.NoError(t, err)
	got, err := json.Marshal(LayoutView(layout.View{}))
	require.NoError(t, err)
	assert.Equal(t, string(want), string(got))
	assert.Contains(t, string(got), `"findings":null`)
	assert.NotContains(t, string(got), `"geometry"`)
}

// Edge: the handler's unavailable fallback (empty findings, no evidence)
// keeps "findings":[].
func TestLayoutView_UnavailableFallbackKeepsEmptyFindings(t *testing.T) {
	v := layout.View{DisplayStatus: layout.DisplayUnavailable, Findings: []layout.Finding{}, Provenance: layout.ProvenanceLegacy, Unreviewed: true, AvailabilityError: "layout service not configured"}
	got, err := json.Marshal(LayoutView(v))
	require.NoError(t, err)
	want, err := json.Marshal(v)
	require.NoError(t, err)
	assert.Equal(t, string(want), string(got))
	assert.Contains(t, string(got), `"findings":[]`)
}

// Success: a retry acknowledgement keeps its four fields.
func TestLayoutRetryAck_MatchesDomainJSON(t *testing.T) {
	var a layout.RetryAck
	fillAll(t, reflect.ValueOf(&a).Elem(), "RetryAck")
	want, err := json.Marshal(a)
	require.NoError(t, err)
	got, err := json.Marshal(LayoutRetryAck(a))
	require.NoError(t, err)
	assert.Equal(t, string(want), string(got))
}
