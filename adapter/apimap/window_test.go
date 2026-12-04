package apimap_test

import (
	"errors"
	"math"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/apimap"
)

func intp(n int) *int { return &n }

func TestParseWindowQuery_OmittedIsUnchangedWindow(t *testing.T) {
	for _, raw := range []string{"", "limit=", "offset=", "limit=&offset=", "workflowName=x"} {
		q, err := url.ParseQuery(raw)
		require.NoError(t, err)
		w, err := apimap.ParseWindowQuery(q)
		require.NoError(t, err, raw)
		assert.Equal(t, apimap.Window{}, w, raw)
		assert.False(t, w.Explicit(), raw)
	}
}

func TestParseWindowQuery_ValidValues(t *testing.T) {
	cases := map[string]apimap.Window{
		"limit=1":                     {Limit: intp(1)},
		"limit=25&offset=50":          {Limit: intp(25), Offset: 50},
		"offset=0":                    {},
		"offset=3":                    {Offset: 3},
		"limit=%2B4":                  {Limit: intp(4)},
		"limit=99999999999":           {Limit: intp(math.MaxInt32)},
		"limit=99999999999999999999":  {Limit: intp(math.MaxInt32)},
		"offset=99999999999":          {Offset: math.MaxInt32},
		"offset=99999999999999999999": {Offset: math.MaxInt32},
	}
	for raw, want := range cases {
		q, err := url.ParseQuery(raw)
		require.NoError(t, err)
		got, err := apimap.ParseWindowQuery(q)
		require.NoError(t, err, raw)
		assert.Equal(t, want, got, raw)
	}
}

func TestParseWindowQuery_RejectsInvalidValues(t *testing.T) {
	cases := map[string]string{
		"limit=0":            "invalid list window: limit must be an integer >= 1",
		"limit=-1":           "invalid list window: limit must be an integer >= 1",
		"limit=abc":          "invalid list window: limit must be an integer >= 1",
		"limit=1.5":          "invalid list window: limit must be an integer >= 1",
		"limit=+4":           "invalid list window: limit must be an integer >= 1",
		"offset=-1":          "invalid list window: offset must be an integer >= 0",
		"offset=x":           "invalid list window: offset must be an integer >= 0",
		"limit=2&offset=0.5": "invalid list window: offset must be an integer >= 0",
	}
	for raw, want := range cases {
		q, err := url.ParseQuery(raw)
		require.NoError(t, err)
		_, err = apimap.ParseWindowQuery(q)
		require.Error(t, err, raw)
		assert.True(t, errors.Is(err, apimap.ErrInvalidWindow), raw)
		assert.Equal(t, want, err.Error(), raw)
	}
}

func TestParseWindowArgs_AcceptsIntegralNumbers(t *testing.T) {
	cases := []struct {
		args map[string]any
		want apimap.Window
	}{
		{nil, apimap.Window{}},
		{map[string]any{}, apimap.Window{}},
		{map[string]any{"name": "x"}, apimap.Window{}},
		{map[string]any{"limit": nil, "offset": nil}, apimap.Window{}},
		{map[string]any{"limit": float64(2)}, apimap.Window{Limit: intp(2)}},
		{map[string]any{"limit": 3, "offset": 4}, apimap.Window{Limit: intp(3), Offset: 4}},
		{map[string]any{"offset": float64(7)}, apimap.Window{Offset: 7}},
		{map[string]any{"limit": float64(1e12)}, apimap.Window{Limit: intp(math.MaxInt32)}},
	}
	for _, tc := range cases {
		got, err := apimap.ParseWindowArgs(tc.args)
		require.NoError(t, err, "%v", tc.args)
		assert.Equal(t, tc.want, got, "%v", tc.args)
	}
}

func TestParseWindowArgs_RejectsNonIntegers(t *testing.T) {
	limitErr := "invalid list window: limit must be an integer >= 1"
	offsetErr := "invalid list window: offset must be an integer >= 0"
	cases := []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"limit": float64(0)}, limitErr},
		{map[string]any{"limit": -1}, limitErr},
		{map[string]any{"limit": 1.5}, limitErr},
		{map[string]any{"limit": "1"}, limitErr},
		{map[string]any{"limit": true}, limitErr},
		{map[string]any{"limit": math.NaN()}, limitErr},
		{map[string]any{"limit": math.Inf(1)}, limitErr},
		{map[string]any{"offset": float64(-1)}, offsetErr},
		{map[string]any{"offset": "0"}, offsetErr},
		{map[string]any{"offset": 0.25}, offsetErr},
	}
	for _, tc := range cases {
		_, err := apimap.ParseWindowArgs(tc.args)
		require.Error(t, err, "%v", tc.args)
		assert.True(t, errors.Is(err, apimap.ErrInvalidWindow))
		assert.Equal(t, tc.want, err.Error(), "%v", tc.args)
	}
}

func TestApplyWindow_OmittedWindowReturnsInputUnchanged(t *testing.T) {
	var nilItems []string
	assert.Nil(t, apimap.ApplyWindow(nilItems, apimap.Window{}), "nil stays nil so callers keep their nil→[] handling")
	items := []string{"a", "b"}
	got := apimap.ApplyWindow(items, apimap.Window{})
	assert.Equal(t, items, got)
	got[0] = "changed"
	assert.Equal(t, "changed", items[0], "the omitted window returns the same backing slice, exactly as before")
}

func TestApplyWindow_SlicesAndNeverReturnsNil(t *testing.T) {
	items := []string{"a", "b", "c", "d"}
	cases := []struct {
		w    apimap.Window
		want []string
	}{
		{apimap.Window{Limit: intp(2)}, []string{"a", "b"}},
		{apimap.Window{Limit: intp(2), Offset: 1}, []string{"b", "c"}},
		{apimap.Window{Limit: intp(10), Offset: 3}, []string{"d"}},
		{apimap.Window{Offset: 2}, []string{"c", "d"}},
		{apimap.Window{Offset: 4}, []string{}},
		{apimap.Window{Limit: intp(1), Offset: 99}, []string{}},
		{apimap.Window{Limit: intp(math.MaxInt32), Offset: 1}, []string{"b", "c", "d"}},
		{apimap.Window{Offset: -5}, []string{"a", "b", "c", "d"}},
	}
	for _, tc := range cases {
		got := apimap.ApplyWindow(items, tc.w)
		require.NotNil(t, got)
		assert.Equal(t, tc.want, got, "%+v", tc.w)
	}
	var nilItems []int
	got := apimap.ApplyWindow(nilItems, apimap.Window{Limit: intp(3)})
	require.NotNil(t, got, "an explicit window over nothing is [] not null")
	assert.Empty(t, got)
}

func TestApplyWindow_ResultDoesNotAliasInput(t *testing.T) {
	items := []string{"a", "b", "c"}
	got := apimap.ApplyWindow(items, apimap.Window{Limit: intp(2)})
	got[0] = "changed"
	assert.Equal(t, "a", items[0])
}

func TestWindowExplicit(t *testing.T) {
	assert.False(t, apimap.Window{}.Explicit())
	assert.True(t, apimap.Window{Limit: intp(1)}.Explicit())
	assert.True(t, apimap.Window{Offset: 1}.Explicit())
}
