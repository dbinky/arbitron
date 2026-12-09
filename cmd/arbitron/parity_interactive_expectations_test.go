package main

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParityFixtures_ValidatesInteractiveCompletion(t *testing.T) {
	c := parityFixtureNamed(t, "interactive_send_message/accept-completion")
	in := caseInput{Path: map[string]string{"id": "run"}}
	good := `{"instanceId":"run","nodeId":"work","status":"completed","reply":"fixture reply","sessionCompleted":false}`
	cp := parityCapture{Accepted: true, RESTStatus: 200, RESTBody: []byte(good)}
	require.Empty(t, validateParityExpected(c, in, cp))
	for _, raw := range []string{
		`{"instanceId":"run","nodeId":"wrong","status":"completed","reply":"fixture reply","sessionCompleted":false}`,
		`{"instanceId":"run","nodeId":"work","status":"completed","reply":"fixture reply","sessionCompleted":true}`,
		`{"instanceId":"run","nodeId":"work","status":"completed","reply":"fixture reply","sessionCompleted":false,"output":{}}`,
		`{"instanceId":"run","nodeId":"work","status":"completed","reply":"fixture reply","sessionCompleted":false,"output":{"unexpected":true}}`,
		`{"instanceId":"run","nodeId":"work","status":"completed","reply":"fixture reply","sessionCompleted":false,"error":{"code":"INTERNAL_ERROR"}}`,
	} {
		cp.RESTBody = []byte(raw)
		require.NotEmpty(t, validateParityExpected(c, in, cp), "accepted completion must match the source-authored output, not merely a reply string")
	}
}
