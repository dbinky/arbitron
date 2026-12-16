package arbcli

import (
	"bytes"
	"errors"
	"io"
	"testing"
)

// rejectingWriter records the accepted prefix, even when the sink fails.
type rejectingWriter struct {
	bytes.Buffer
	err   error
	calls int
}

func (w *rejectingWriter) Write(p []byte) (int, error) {
	w.calls++
	n, _ := w.Buffer.Write(p[:len(p)-1])
	return n, w.err
}

func TestWriteSinkFailures(t *testing.T) {
	writers := map[string]func(io.Writer) error{
		"json compact":  func(w io.Writer) error { return WriteJSONValue(w, []byte(`{"id":"one"}`), false) },
		"json terminal": func(w io.Writer) error { return WriteJSONValue(w, []byte(`{"id":"one"}`), true) },
		"quiet string":  func(w io.Writer) error { return writeQuiet(w, []byte(`{"id":"one"}`), "id") },
		"quiet number":  func(w io.Writer) error { return writeQuiet(w, []byte(`{"id":1.50}`), "id") },
		"quiet nested":  func(w io.Writer) error { return writeQuiet(w, []byte(`{"profile":{"alias":"chat"}}`), "profile.alias") },
		"table":         func(w io.Writer) error { return WriteTable(w, []byte(`[{"id":"one"}]`)) },
		"empty table":   func(w io.Writer) error { return WriteTable(w, []byte(`[]`)) },
		"envelope":      func(w io.Writer) error { return writeErrorEnvelope(w, NewUsageError("bad input")) },
	}
	broken := errors.New("synthetic sink failure")
	for name, write := range writers {
		t.Run(name, func(t *testing.T) {
			var complete bytes.Buffer
			if err := write(&complete); err != nil || complete.Len() == 0 {
				t.Fatalf("baseline output=%q error=%v", complete.String(), err)
			}
			for _, sinkError := range []error{broken, nil} {
				w := &rejectingWriter{err: sinkError}
				err := write(w)
				want := sinkError
				if want == nil {
					want = io.ErrShortWrite
				}
				if !errors.Is(err, want) {
					t.Errorf("sink error %v: got %v, want %v", sinkError, err, want)
				}
				if w.calls != 1 || w.String() != complete.String()[:complete.Len()-1] {
					t.Errorf("sink calls=%d bytes=%q, full=%q", w.calls, w.String(), complete.String())
				}
			}
		})
	}
}

const lexemeBody = `{"b":[1.50,2e3,12345678901234567890],"a":"x<y","empty":[]}` + "\n"

func TestWriteJSONValueTerminalIndents(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteJSONValue(&buf, []byte(lexemeBody), true); err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"b\": [\n    1.50,\n    2e3,\n    12345678901234567890\n  ],\n  \"a\": \"x<y\",\n  \"empty\": []\n}\n"
	if buf.String() != want {
		t.Fatalf("got %q\nwant %q", buf.String(), want)
	}
}

func TestWriteJSONValueRedirectedCompacts(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteJSONValue(&buf, []byte("  "+lexemeBody), false); err != nil {
		t.Fatal(err)
	}
	want := `{"b":[1.50,2e3,12345678901234567890],"a":"x<y","empty":[]}` + "\n"
	if buf.String() != want {
		t.Fatalf("got %q\nwant %q", buf.String(), want)
	}
}

func TestWriteJSONValueEmptyListAsREST(t *testing.T) {
	for _, terminal := range []bool{true, false} {
		var buf bytes.Buffer
		if err := WriteJSONValue(&buf, []byte("[]\n"), terminal); err != nil || buf.String() != "[]\n" {
			t.Fatalf("terminal=%v: %q %v", terminal, buf.String(), err)
		}
	}
}

func TestWriteJSONValueRejectsInvalidAndEmpty(t *testing.T) {
	for _, body := range []string{"", "  \n", "<html>ok</html>", `{"a":`, `{"a":1} {"b":2}`} {
		var buf bytes.Buffer
		err := WriteJSONValue(&buf, []byte(body), false)
		var ce *CLIError
		if !errors.As(err, &ce) || ce.Code != CodeInternal || ce.Exit != ExitError {
			t.Fatalf("body %q: err = %v", body, err)
		}
		if buf.Len() != 0 {
			t.Fatalf("body %q: wrote %q", body, buf.String())
		}
	}
}

func TestWriteQuiet(t *testing.T) {
	cases := []struct {
		body, field, want string
		ok                bool
	}{
		{`{"id":"inst-123","x":1}`, "id", "inst-123\n", true},
		{`{"revision":12}`, "revision", "12\n", true},
		{`{"profile":{"alias":"chat"}}`, "profile.alias", "chat\n", true},
		{`{"profile":{"revision":12345678901234567890}}`, "profile.revision", "12345678901234567890\n", true},
		{`{"profile":null}`, "profile.alias", "", false},
		{`{"profile":{"alias":null}}`, "profile.alias", "", false},
		{`{"profile":{"alias":"chat"}}`, "profile..alias", "", false},
		{`{"id":"inst-123"}`, "", "", false},
		{`{"x":1}`, "id", "", false},
		{`{"id":{"nested":1}}`, "id", "", false},
		{`{"id":""}`, "id", "", false},
		{`[{"id":"a"}]`, "id", "", false},
		{`null`, "id", "", false},
	}
	for _, tc := range cases {
		var buf bytes.Buffer
		err := writeQuiet(&buf, []byte(tc.body), tc.field)
		if tc.ok != (err == nil) || buf.String() != tc.want {
			t.Errorf("writeQuiet(%s, %q) = %q, %v", tc.body, tc.field, buf.String(), err)
		}
		var ce *CLIError
		if err != nil && (!errors.As(err, &ce) || ce.Exit != ExitError) {
			t.Errorf("writeQuiet(%s): err %v is not an INTERNAL CLIError", tc.body, err)
		}
	}
}

func TestWriteQuietResultRunNowSkip(t *testing.T) {
	for _, tc := range []struct {
		body, want string
		ok         bool
	}{
		{`{"fired":false}`, "", true},
		{`{"fired":true,"instanceId":"run-1"}`, "run-1\n", true},
		{`{"fired":true}`, "", false},
		{`{}`, "", false},
		{`null`, "", false},
		{`{"fired":null}`, "", false},
		{`{"fired":"false"}`, "", false},
	} {
		var out bytes.Buffer
		err := writeQuietResult(&out, []byte(tc.body), "instanceId", "fired")
		if (err == nil) != tc.ok || out.String() != tc.want {
			t.Fatalf("body %s: output=%q error=%v", tc.body, out.String(), err)
		}
	}
}
