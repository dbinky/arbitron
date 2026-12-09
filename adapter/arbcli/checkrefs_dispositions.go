package arbcli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
)

// refDisposition records an operator's triage of one candidate finding.
type refDisposition struct {
	Kind     string `json:"kind"`
	Workflow string `json:"workflow"`
	Scope    string `json:"scope"`
	File     string `json:"file"`
	Tool     string `json:"tool"`
	Token    string `json:"token"`
	Reason   string `json:"reason"`
}

// dispositionFile is the --dispositions document.
type dispositionFile struct {
	Dispositions []refDisposition `json:"dispositions"`
}

func dispositionKey(kind, workflow, scope, file, tool, token string) string {
	return strings.Join([]string{kind, workflow, scope, file, tool, token}, "\x00")
}

// loadDispositions reads path ("-" = stdin). An empty path means none.
func loadDispositions(rc *RunContext, path string) (map[string]bool, error) {
	if path == "" {
		return nil, nil
	}
	var data []byte
	var err error
	if path == "-" {
		data, err = io.ReadAll(rc.Env.Stdin)
	} else {
		data, err = os.ReadFile(path)
	}
	if err != nil {
		return nil, compositeUsage("--dispositions: cannot read " + path)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var f dispositionFile
	if err := dec.Decode(&f); err != nil {
		return nil, compositeUsage("--dispositions: invalid JSON: " + err.Error())
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, compositeUsage("--dispositions: expected exactly one JSON object")
	}
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) || f.Dispositions == nil {
		return nil, compositeUsage("--dispositions: expected an object with a dispositions array")
	}
	keys := make(map[string]bool, len(f.Dispositions))
	for i, d := range f.Dispositions {
		if d.Kind == "" || d.Workflow == "" || d.Scope == "" || d.File == "" || d.Tool == "" || d.Token == "" {
			return nil, compositeUsage(fmt.Sprintf("--dispositions: entry %d needs kind, workflow, scope, file, tool and token", i))
		}
		if strings.TrimSpace(d.Reason) == "" {
			return nil, compositeUsage(fmt.Sprintf("--dispositions: entry %d needs a non-empty reason", i))
		}
		keys[dispositionKey(d.Kind, d.Workflow, d.Scope, d.File, d.Tool, d.Token)] = true
	}
	return keys, nil
}

// applyDispositions removes recorded CANDIDATE findings only; confirmed
// findings are always kept.
func applyDispositions(fs []refFinding, keys map[string]bool) ([]refFinding, int) {
	if len(keys) == 0 {
		return fs, 0
	}
	kept := make([]refFinding, 0, len(fs))
	retired := 0
	for _, f := range fs {
		if f.Confidence == confidenceCandidate && keys[dispositionKey(f.Kind, f.Workflow, f.Scope, f.File, f.Tool, f.Token)] {
			retired++
			continue
		}
		kept = append(kept, f)
	}
	return kept, retired
}
