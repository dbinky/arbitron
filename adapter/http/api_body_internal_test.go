package http

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func bodyReq(body string) *http.Request {
	return httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(body))
}

func TestAPIBody_DecodeJSONObject(t *testing.T) {
	for _, body := range []string{"", "   \n\t"} {
		rec := httptest.NewRecorder()
		fields, ok := decodeJSONObject(rec, bodyReq(body))
		require.True(t, ok, "%q", body)
		assert.NotNil(t, fields)
		assert.Empty(t, fields)
	}

	rec := httptest.NewRecorder()
	fields, ok := decodeJSONObject(rec, bodyReq(`{"a":"x","b":{"c":1}}`))
	require.True(t, ok)
	assert.JSONEq(t, `"x"`, string(fields["a"]))
	assert.JSONEq(t, `{"c":1}`, string(fields["b"]))

	for body, msg := range map[string]string{
		`[1,2]`:            "request body must be a JSON object",
		`null`:             "request body must be a JSON object",
		`"text"`:           "request body must be a JSON object",
		`{"a":`:            "request body must be a JSON object",
		`{"a":1} {"b":2}`:  "unexpected data after the JSON object",
		`{"a":1} trailing`: "unexpected data after the JSON object",
		`{"a":"` + strings.Repeat("x", maxAPIBodyBytes) + `"}`: "request body exceeds 1 MiB",
	} {
		rec := httptest.NewRecorder()
		_, ok := decodeJSONObject(rec, bodyReq(body))
		require.False(t, ok, "%.40q", body)
		assert.Equal(t, http.StatusBadRequest, rec.Code)
		env := decodeEnvelope(t, rec)
		assert.Equal(t, "BAD_REQUEST", env.Code)
		assert.Equal(t, msg, env.Error, "%.40q", body)
	}
}

func TestAPIBody_RequireKnownFieldsReportsFirstUnknownSorted(t *testing.T) {
	fields := map[string]json.RawMessage{"name": nil, "zeta": nil, "alpha": nil}
	rec := httptest.NewRecorder()
	assert.False(t, requireKnownFields(rec, fields, "name"))
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Equal(t, `unknown field "alpha"`, decodeEnvelope(t, rec).Error)

	rec = httptest.NewRecorder()
	assert.True(t, requireKnownFields(rec, fields, "name", "zeta", "alpha"))
	assert.Empty(t, rec.Body.String())
}

func TestAPIBody_TypedFields(t *testing.T) {
	f := map[string]json.RawMessage{
		"s": json.RawMessage(`"v"`), "sNull": json.RawMessage(`null`), "sNum": json.RawMessage(`1`),
		"m": json.RawMessage(`{"a":"1"}`), "mNull": json.RawMessage(`null`), "mBad": json.RawMessage(`{"a":1}`), "mArr": json.RawMessage(`[]`), "mNullVal": json.RawMessage(`{"a":null}`),
		"l": json.RawMessage(`["a","b"]`), "lNull": json.RawMessage(`null`), "lBad": json.RawMessage(`["a",2]`),
		"i": json.RawMessage(`42`), "iNeg": json.RawMessage(`-3`), "iFrac": json.RawMessage(`1.5`), "iExp": json.RawMessage(`1e3`), "iStr": json.RawMessage(`"4"`), "iNull": json.RawMessage(`null`),
		"o": json.RawMessage(`{"x":[1]}`), "oNull": json.RawMessage(`null`), "oBad": json.RawMessage(`"x"`),
	}

	s, present, err := stringField(f, "s")
	assert.Equal(t, "v", s)
	assert.True(t, present)
	assert.NoError(t, err)
	_, present, err = stringField(f, "missing")
	assert.False(t, present)
	assert.NoError(t, err)
	for _, k := range []string{"sNull", "sNum"} {
		_, present, err = stringField(f, k)
		assert.True(t, present)
		assert.EqualError(t, err, k+" must be a string")
	}

	m, present, err := stringMapField(f, "m")
	assert.Equal(t, map[string]string{"a": "1"}, m)
	assert.True(t, present)
	assert.NoError(t, err)
	m, present, err = stringMapField(f, "mNull")
	assert.Nil(t, m)
	assert.True(t, present)
	assert.NoError(t, err)
	for _, k := range []string{"mBad", "mArr", "mNullVal"} {
		_, _, err = stringMapField(f, k)
		assert.EqualError(t, err, k+" must be an object of strings")
	}

	l, present, err := stringSliceField(f, "l")
	assert.Equal(t, []string{"a", "b"}, l)
	assert.True(t, present)
	assert.NoError(t, err)
	l, present, err = stringSliceField(f, "lNull")
	assert.Nil(t, l)
	assert.True(t, present)
	assert.NoError(t, err)
	_, _, err = stringSliceField(f, "lBad")
	assert.EqualError(t, err, "lBad must be an array of strings")

	i, present, err := int64Field(f, "i")
	assert.Equal(t, int64(42), i)
	assert.True(t, present)
	assert.NoError(t, err)
	i, _, err = int64Field(f, "iNeg")
	assert.Equal(t, int64(-3), i)
	assert.NoError(t, err)
	for _, k := range []string{"iFrac", "iExp", "iStr", "iNull"} {
		_, present, err = int64Field(f, k)
		assert.True(t, present)
		assert.EqualError(t, err, k+" must be an integer")
	}

	o, present, err := objectField(f, "o")
	assert.JSONEq(t, `[1]`, string(o["x"]))
	assert.True(t, present)
	assert.NoError(t, err)
	o, present, err = objectField(f, "oNull")
	assert.Nil(t, o)
	assert.True(t, present)
	assert.NoError(t, err)
	_, _, err = objectField(f, "oBad")
	assert.EqualError(t, err, "oBad must be an object")
}
