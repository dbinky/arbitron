package main

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/arbitron/arbitron/adapter/arbcli"
	adapthttp "github.com/arbitron/arbitron/adapter/http"
	adaptsqlite "github.com/arbitron/arbitron/adapter/sqlite"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/stretchr/testify/require"
)

type roleRaceReleaseKey struct{}

// Keep the real SQLite reads and writes, but hold both callers after their
// count read. Separate services ensure a process-local mutex cannot fix this.
type roleRaceRepo struct {
	*adaptsqlite.UserRepo
	arrived chan struct{}
}

func (r *roleRaceRepo) CountAdmins(ctx context.Context) (int, error) {
	n, err := r.UserRepo.CountAdmins(ctx)
	if err != nil {
		return 0, err
	}
	r.arrived <- struct{}{}
	select {
	case <-ctx.Value(roleRaceReleaseKey{}).(<-chan struct{}):
		return n, nil
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

func TestUserRoleConcurrentDemotionKeepsLastAdmin(t *testing.T) {
	for _, transport := range []string{"REST", "MCP", "arb"} {
		t.Run(transport, func(t *testing.T) {
			ds, workspace := bootShapeStack(t)
			admSeedMember(t, ds)
			require.NoError(t, ds.userRepo.UpdateRole(context.Background(), admMemberID, "admin"))
			repo := &roleRaceRepo{UserRepo: adaptsqlite.NewUserRepo(ds.db), arrived: make(chan struct{}, 2)}
			bootstrap := instance.NewProvisioner(repo, nil, identity.GroupConfig{DefaultGroup: "default"})
			winner := instance.NewUserService(repo, bootstrap)
			ds.userSvc = instance.NewUserService(repo, bootstrap)

			ctx, cancel := context.WithTimeout(adminCtxForLocalUser(t, ds), 10*time.Second)
			defer cancel()
			first, second := make(chan struct{}), make(chan struct{})
			var firstOnce, secondOnce sync.Once
			releaseFirst := func() { firstOnce.Do(func() { close(first) }) }
			releaseSecond := func() { secondOnce.Do(func() { close(second) }) }
			defer releaseFirst()
			defer releaseSecond()
			firstCtx := context.WithValue(ctx, roleRaceReleaseKey{}, (<-chan struct{})(first))
			secondCtx := context.WithValue(ctx, roleRaceReleaseKey{}, (<-chan struct{})(second))
			winnerDone := make(chan error, 1)
			loserDone := make(chan struct {
				status int
				body   string
			}, 1)
			router := shapeRouter(ds)
			mcp := newMCPServer(ds)
			// arb uses the real HTTP client and router with the same captured admin
			// identity as the direct REST and MCP requests.
			srv := serveArbRouter(t, ds, workspace, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				router.ServeHTTP(w, r.WithContext(secondCtx))
			}))
			go func() { winnerDone <- winner.SetRole(firstCtx, admMemberID, "user") }()
			go func() {
				var status int
				var body string
				switch transport {
				case "REST":
					code, raw := restDo(t, router, secondCtx, shapeREST{Method: http.MethodPut,
						Target: "/users/" + localDefaultUser.String() + "/role", Body: map[string]any{"role": "user"}})
					status, body = code, string(raw)
				case "MCP":
					res := callMCPTool(t, mcp, secondCtx, "user_set_role", map[string]any{"id": localDefaultUser.String(), "role": "user"})
					if res.IsError {
						status = http.StatusConflict
					}
					body = mcpText(t, res)
				case "arb":
					_, stderr, code := runArb(t, srv.URL, "", nil, "user", "set-role", localDefaultUser.String(), "--role", "user")
					status, body = code, stderr
				}
				loserDone <- struct {
					status int
					body   string
				}{status, body}
			}()
			for i := 0; i < 2; i++ {
				select {
				case <-repo.arrived:
				case <-ctx.Done():
					t.Fatal("both demotions must reach the count/write boundary")
				}
			}
			releaseFirst()
			select {
			case err := <-winnerDone:
				require.NoError(t, err)
			case <-ctx.Done():
				t.Fatal("first demotion did not finish")
			}
			releaseSecond()
			select {
			case got := <-loserDone:
				want := http.StatusConflict
				if transport == "arb" {
					want = arbcli.ExitRejected
				}
				require.Equal(t, want, got.status, got.body)
				if transport == "MCP" {
					require.Equal(t, "LAST_ADMIN", decodeToolErrorText(t, got.body).Code)
				} else if transport == "arb" {
					require.Equal(t, "LAST_ADMIN", decodeArbError(t, got.body).Code)
				} else {
					var detail adapthttp.ErrorResponse
					require.NoError(t, json.Unmarshal([]byte(got.body), &detail))
					require.Equal(t, "LAST_ADMIN", detail.Code)
				}
			case <-ctx.Done():
				t.Fatal("second demotion did not finish")
			}
			remaining, err := ds.userRepo.CountAdmins(ctx)
			require.NoError(t, err)
			require.Equal(t, 1, remaining)
			admin, err := ds.userRepo.GetByID(ctx, localDefaultUser)
			require.NoError(t, err)
			require.Equal(t, identity.RoleAdmin, admin.Role)
		})
	}
}
