package arbcli

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func tableLines(t *testing.T, body string) []string {
	t.Helper()
	var buf bytes.Buffer
	if err := WriteTable(&buf, []byte(body)); err != nil {
		t.Fatalf("WriteTable(%s): %v", body, err)
	}
	if strings.Contains(buf.String(), "\x1b") {
		t.Fatalf("table contains an escape sequence: %q", buf.String())
	}
	return strings.Split(strings.TrimRight(buf.String(), "\n"), "\n")
}

func TestWriteTableArrayOfObjects(t *testing.T) {
	lines := tableLines(t, `[{"name":"a","n":1.50},{"name":"b","extra":{"x":1}}]`)
	if len(lines) != 3 {
		t.Fatalf("lines = %q", lines)
	}
	if got := strings.Fields(lines[0]); strings.Join(got, " ") != "extra n name" {
		t.Fatalf("header = %q", lines[0])
	}
	if got := strings.Fields(lines[1]); strings.Join(got, " ") != "1.50 a" {
		t.Fatalf("row 1 = %q", lines[1])
	}
	if got := strings.Fields(lines[2]); strings.Join(got, " ") != `{"x":1} b` {
		t.Fatalf("row 2 = %q", lines[2])
	}
	if strings.Index(lines[0], "name") != strings.Index(lines[1], "a") {
		t.Fatalf("columns not aligned:\n%s\n%s", lines[0], lines[1])
	}
}

func TestWriteTableSingleObject(t *testing.T) {
	lines := tableLines(t, `{"status":"ok","apiVersion":1,"tags":["x","y"]}`)
	want := [][]string{{"FIELD", "VALUE"}, {"apiVersion", "1"}, {"status", "ok"}, {"tags", `["x","y"]`}}
	if len(lines) != len(want) {
		t.Fatalf("lines = %q", lines)
	}
	for i, w := range want {
		if got := strings.Fields(lines[i]); strings.Join(got, " ") != strings.Join(w, " ") {
			t.Fatalf("line %d = %q, want %q", i, lines[i], w)
		}
	}
}

func TestWriteTableScalarsEmptyAndControlCharacters(t *testing.T) {
	if lines := tableLines(t, `[]`); len(lines) != 1 || lines[0] != "(no rows)" {
		t.Fatalf("empty = %q", lines)
	}
	if lines := tableLines(t, `["a","b"]`); strings.Join(lines, "|") != "VALUE|a|b" {
		t.Fatalf("scalars = %q", lines)
	}
	if lines := tableLines(t, `"just text"`); strings.Join(lines, "|") != "VALUE|just text" {
		t.Fatalf("scalar = %q", lines)
	}
	lines := tableLines(t, `[{"msg":"line1\nline2\u001b[31mred"}]`)
	if len(lines) != 2 || strings.Contains(lines[1], "\n") || !strings.Contains(lines[1], "line1 line2") {
		t.Fatalf("control chars = %q", lines)
	}
	long := strings.Repeat("z", 100)
	lines = tableLines(t, `{"k":"`+long+`"}`)
	if !strings.HasSuffix(lines[1], "…") || strings.Contains(lines[1], long) {
		t.Fatalf("long cell = %q", lines[1])
	}
}

func TestWriteTableHostileKeysKeepValues(t *testing.T) {
	long := strings.Repeat("界", 100)
	lines := tableLines(t, `[{"line\nbreak":"first","line\tbreak":"second","`+long+`":"third"}]`)
	if len(lines) != 2 || !strings.Contains(lines[1], "first") || !strings.Contains(lines[1], "second") || !strings.Contains(lines[1], "third") {
		t.Fatalf("sanitized keys lost their values: %q", lines)
	}
	if strings.Count(lines[0], "界") != 59 || !strings.Contains(lines[0], "…") {
		t.Fatalf("header must be capped at 60 runes: %q", lines[0])
	}
	lines = tableLines(t, `{"k":"`+long+`"}`)
	if strings.Count(lines[1], "界") != 59 || !strings.HasSuffix(lines[1], "…") {
		t.Fatalf("value must be capped at 60 runes: %q", lines[1])
	}
}

func TestWriteTableRejectsInvalidJSON(t *testing.T) {
	for _, body := range []string{"", "<html>", `{"a":1} trailing`} {
		var buf bytes.Buffer
		err := WriteTable(&buf, []byte(body))
		var ce *CLIError
		if !errors.As(err, &ce) || ce.Code != CodeInternal || buf.Len() != 0 {
			t.Fatalf("body %q: err=%v out=%q", body, err, buf.String())
		}
	}
}
