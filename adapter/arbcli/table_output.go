package arbcli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"unicode"
	"unicode/utf8"
)

const maxCellRunes = 60

// WriteTable renders JSON as a plain, uncoloured table. Object arrays have
// sorted key columns, objects have FIELD/VALUE rows, and other values have a
// VALUE column. Nested values are compact JSON; cells are sanitized and capped.
func WriteTable(w io.Writer, body []byte) error {
	return writeTable(w, body, nil)
}

// writeTable filters cell text before sanitizing or truncating it: either
// transformation could otherwise leave an unrecognizable credential fragment.
func writeTable(w io.Writer, body []byte, filter func(string) string) error {
	cell := func(v any) string { return tableCell(v, filter) }
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return NewInternalError("server returned a success response that is not valid JSON")
	}
	if _, err := dec.Token(); err != io.EOF {
		return NewInternalError("server returned a success response that is not valid JSON")
	}
	var buf bytes.Buffer
	tw := tabwriter.NewWriter(&buf, 0, 0, 2, ' ', 0)
	switch t := v.(type) {
	case []any:
		if len(t) == 0 {
			return writeOutput(w, []byte("(no rows)\n"))
		}
		if rows, ok := objectRows(t); ok {
			cols := columnsOf(rows)
			headers := make([]string, len(cols))
			for i, c := range cols {
				headers[i] = cell(c)
			}
			writeRow(tw, headers)
			for _, r := range rows {
				cells := make([]string, len(cols))
				for i, c := range cols {
					if val, ok := r[c]; ok {
						cells[i] = cell(val)
					}
				}
				writeRow(tw, cells)
			}
		} else {
			writeRow(tw, []string{"VALUE"})
			for _, e := range t {
				writeRow(tw, []string{cell(e)})
			}
		}
	case map[string]any:
		keys := columnsOf([]map[string]any{t})
		writeRow(tw, []string{"FIELD", "VALUE"})
		for _, k := range keys {
			writeRow(tw, []string{cell(k), cell(t[k])})
		}
	default:
		writeRow(tw, []string{"VALUE"})
		writeRow(tw, []string{cell(t)})
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	return writeOutput(w, buf.Bytes())
}

func objectRows(items []any) ([]map[string]any, bool) {
	rows := make([]map[string]any, 0, len(items))
	for _, it := range items {
		m, ok := it.(map[string]any)
		if !ok {
			return nil, false
		}
		rows = append(rows, m)
	}
	return rows, true
}

// Keep raw keys for lookups, even when their displayed cells are sanitized.
func columnsOf(rows []map[string]any) []string {
	set := map[string]bool{}
	for _, r := range rows {
		for k := range r {
			set[k] = true
		}
	}
	cols := make([]string, 0, len(set))
	for k := range set {
		cols = append(cols, k)
	}
	sort.Strings(cols)
	return cols
}

// Rows are buffered in memory; only WriteTable's final write touches the sink.
func writeRow(w io.Writer, cells []string) { fmt.Fprintln(w, strings.Join(cells, "\t")) }

func tableCell(v any, filter func(string) string) string {
	var s string
	switch x := v.(type) {
	case nil:
		s = ""
	case string:
		s = x
	case json.Number:
		s = x.String()
	case bool:
		s = strconv.FormatBool(x)
	default:
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(x); err != nil {
			s = fmt.Sprint(x)
		} else {
			s = strings.TrimRight(buf.String(), "\n")
		}
	}
	if filter != nil {
		s = filter(s)
	}
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	if utf8.RuneCountInString(s) > maxCellRunes {
		s = string([]rune(s)[:maxCellRunes-1]) + "…"
	}
	return s
}
