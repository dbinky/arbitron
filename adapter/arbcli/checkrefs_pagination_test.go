package arbcli

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"
)

// The repeated-page and duplicate-identity checks overlap. Assert the reported
// cause and request boundary so a fallback error cannot hide a broken guard.
func TestCheckRefs_PaginationFailuresStopBeforeScanning(t *testing.T) {
	for _, tc := range []struct {
		name, first, next, cause string
		requests                 int
	}{
		{
			name:  "oversized page",
			first: `[{"name":"wf-a","scope":"private"},{"name":"wf-a","scope":"shared"},{"name":"wf-b","scope":"private"}]`,
			cause: "returned 3 entries for limit=2", requests: 1,
		},
		{
			name:  "repeated first page with different whitespace",
			first: `[{"name":"wf-a","scope":"private"},{"name":"wf-a","scope":"shared"}]`,
			next:  "[\n {\"name\":\"wf-a\",\"scope\":\"private\"},\n {\"name\":\"wf-a\",\"scope\":\"shared\"}\n]",
			cause: "returned the first page again for offset=2", requests: 2,
		},
		{
			name:  "duplicate within first page",
			first: `[{"name":"wf-a","scope":"private"},{"name":"wf-a","scope":"private"}]`,
			cause: "workflow wf-a (private) was listed twice", requests: 1,
		},
		{
			name:  "overlapping second page",
			first: `[{"name":"wf-a","scope":"private"},{"name":"wf-a","scope":"shared"}]`,
			next:  `[{"name":"wf-a","scope":"shared"},{"name":"wf-b","scope":"private"}]`,
			cause: "workflow wf-a (shared) was listed twice", requests: 2,
		},
		{
			name:  "reordered repeated page",
			first: `[{"name":"wf-a","scope":"private"},{"name":"wf-a","scope":"shared"}]`,
			next:  `[{"name":"wf-a","scope":"shared"},{"name":"wf-a","scope":"private"}]`,
			cause: "workflow wf-a (shared) was listed twice", requests: 2,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			crWithPageSize(t, 2)
			fx := crFindingsFixture()
			fx.Reply = func(r *http.Request) (string, bool) {
				if r.URL.Path != "/api/v1/workflows" {
					return "", false
				}
				switch r.URL.Query().Get("offset") {
				case "0":
					return tc.first, true
				case "2":
					return tc.next, true
				default:
					return "[]", true
				}
			}
			srv := newCRServer(t, fx)
			res := p4Run(t, srv.URL, p4Opts{}, "workflow", "check-refs")
			require.Equal(t, ExitError, res.Code, res.Stderr)
			env := p4ErrorEnvelope(t, res.Stderr)
			require.Equal(t, "INTERNAL", env.Code)
			require.Contains(t, env.Message, "scan incomplete:")
			require.Contains(t, env.Message, tc.cause)
			require.Empty(t, res.Stdout)
			require.Nil(t, crMetaFrom(t, res.Stderr))
			var queries []url.Values
			for _, req := range srv.requests() {
				require.Equal(t, http.MethodGet, req.Method)
				if req.Path != "/api/v1/health" && req.Path != "/api/v1/me" {
					require.Equal(t, "/api/v1/workflows", req.Path, "do not scan after a broken list")
					q, err := url.ParseQuery(req.Query)
					require.NoError(t, err)
					queries = append(queries, q)
				}
			}
			require.Len(t, queries, tc.requests)
			require.Equal(t, url.Values{"limit": {"2"}, "offset": {"0"}}, queries[0])
			if tc.requests == 2 {
				require.Equal(t, url.Values{"limit": {"2"}, "offset": {"2"}}, queries[1])
			}
		})
	}
}

func TestCheckRefs_ExactFullPageTerminatesOnEmptyPage(t *testing.T) {
	crWithPageSize(t, 2)
	fx := crFindingsFixture()
	fx.Workflows = fx.Workflows[:2] // same name in different scopes is valid
	srv := newCRServer(t, fx)
	res := p4Run(t, srv.URL, p4Opts{}, "workflow", "check-refs")
	require.Equal(t, ExitRejected, res.Code, res.Stderr)
	require.Equal(t, "FINDINGS", p4ErrorEnvelope(t, res.Stderr).Code)
	meta := crMetaFrom(t, res.Stderr)
	require.NotNil(t, meta)
	require.True(t, meta.CheckRefs.Complete)
	require.Len(t, meta.CheckRefs.Workflows, 2)
	require.Equal(t, 6, meta.CheckRefs.FilesScanned)
	require.Equal(t, 5, meta.CheckRefs.Findings)
	var queries []string
	for _, req := range srv.requests() {
		if req.Path == "/api/v1/workflows" {
			queries = append(queries, req.Query)
		}
	}
	require.Equal(t, []string{"limit=2&offset=0", "limit=2&offset=2"}, queries)
}
