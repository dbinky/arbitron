package apidto

import (
	"encoding/json"
	"testing"
)

func encode(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Edge: optional acknowledgement members are omitted when empty.
func TestStatusResult_OmitsEmptyMembers(t *testing.T) {
	if got := encode(t, StatusResult{Status: "paused"}); got != `{"status":"paused"}` {
		t.Fatalf("got %s", got)
	}
	if got := encode(t, StatusResult{Status: "cancelled", State: "cancelled"}); got != `{"status":"cancelled","state":"cancelled"}` {
		t.Fatalf("got %s", got)
	}
}

// Edge: an empty (non-nil) list is [], and the embedded summaries flatten.
func TestInstanceList_EmptyIsArrayAndRowsFlatten(t *testing.T) {
	if got := encode(t, InstanceList{}); got != `[]` {
		t.Fatalf("empty list = %s", got)
	}
	row := EnrichedInstanceListItem{EnrichedInstanceSummary: EnrichedInstanceSummary{InstanceSummary: InstanceSummary{ID: "i"}, RunName: "r"}, Dismissed: true}
	var m map[string]any
	if err := json.Unmarshal([]byte(encode(t, row)), &m); err != nil {
		t.Fatal(err)
	}
	if m["id"] != "i" || m["runName"] != "r" || m["dismissed"] != true {
		t.Fatalf("row did not flatten: %v", m)
	}
}

// Edge: a nil session output must be replaced by the handler; the type itself
// encodes nil as null, which is why apimap/handlers pass {}.
func TestInteractiveEndResult_EmptyOutputObject(t *testing.T) {
	if got := encode(t, InteractiveEndResult{Output: map[string]any{}}); got != `{"output":{}}` {
		t.Fatalf("got %s", got)
	}
}

// Success: run-creating and abandon acknowledgements keep their legacy keys.
func TestRunAndAbandonResults_LegacyBytes(t *testing.T) {
	if got := encode(t, TriggerResult{InstanceID: "i", State: "queued"}); got != `{"instanceId":"i","state":"queued"}` {
		t.Fatalf("trigger = %s", got)
	}
	if got := encode(t, RerunResult{InstanceID: "i", State: "running"}); got != `{"instanceId":"i","state":"running"}` {
		t.Fatalf("rerun = %s", got)
	}
	if got := encode(t, InteractiveAbandonResult{Status: "abandoned", InstanceID: "i"}); got != `{"status":"abandoned","instanceId":"i"}` {
		t.Fatalf("abandon = %s", got)
	}
}
