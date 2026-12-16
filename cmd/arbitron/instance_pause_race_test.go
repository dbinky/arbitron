package main

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/adapter/arbcli"
	adapthttp "github.com/arbitron/arbitron/adapter/http"
	adaptmcp "github.com/arbitron/arbitron/adapter/mcp"
	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/instance"
)

// Insert cancellation precisely between Pause's authorized read and SQL write.
// This decorator schedules the race; it delegates every write to real SQLite.
type instancePauseRaceRepo struct {
	instance.InstanceRepository
	beforePause func(context.Context, uuid.UUID) error
}

func (r *instancePauseRaceRepo) UpdateState(ctx context.Context, id uuid.UUID, state instance.State) error {
	if state == instance.StatePaused && r.beforePause != nil {
		if err := r.beforePause(ctx, id); err != nil {
			return err
		}
	}
	return r.InstanceRepository.UpdateState(ctx, id, state)
}

func TestInstancePauseCancelOrderingAcrossTransports(t *testing.T) {
	ds, workspace := bootShapeStack(t)
	repo := &instancePauseRaceRepo{InstanceRepository: ds.instanceRepo}
	// Use the real engine and storage with a scheduling seam at the SQL write.
	eng := engine.NewEngine(ds.workflowRepo, repo, ds.nodeExecRepo, ds.snapshotRepo,
		ds.userRepo, nil, ds.bus, ds.queueMgr, ds.queueRepo, "")
	eng.SetSpawnLinks(ds.instanceRepo.(instance.SpawnLinkRepository))
	deps := ds.httpDeps()
	deps.Service = eng
	router := adapthttp.NewRouterFromDeps(deps)
	srv := serveArbRouter(t, ds, workspace, router)
	mcpDeps := ds.mcpDeps()
	mcpDeps.Engine = eng
	mcp := adaptmcp.NewServerWithDeps("pause-race", "test", mcpDeps)
	adaptmcp.RegisterInstanceTools(mcp)
	ctx := adminCtxForLocalUser(t, ds)

	for _, initial := range []instance.State{instance.StateRunning, instance.StateWaiting} {
		for _, cancelFirst := range []bool{true, false} {
			order := "pause then cancel"
			if cancelFirst {
				order = "cancel wins before pause write"
			}
			for _, transport := range []string{"REST", "MCP", "arb"} {
				t.Run(string(initial)+"/"+order+"/"+transport, func(t *testing.T) {
					runID := uuid.New()
					require.NoError(t, ds.instanceRepo.Create(ctx, &instance.Instance{
						ID: runID, OwnerID: localDefaultUser, WorkflowName: "pause-race", State: initial,
						Priority: instance.PriorityNormal, ModelPins: map[string]string{},
						ModelPinsVersion: instance.ModelPinsVersionSnapshot,
					}))
					repo.beforePause = nil
					wantStatus := http.StatusOK
					if cancelFirst {
						repo.beforePause = eng.Cancel
						wantStatus = http.StatusConflict
					}
					switch transport {
					case "REST":
						rec := apiCall(t, router, http.MethodPost, "/api/v1/instances/"+runID.String()+"/pause", nil)
						require.Equal(t, wantStatus, rec.Code, rec.Body.String())
						if cancelFirst {
							require.Equal(t, "CONFLICT", apiJSON[adapthttp.ErrorResponse](t, rec).Code)
						}
					case "MCP":
						args := map[string]any{"id": runID.String()}
						if cancelFirst {
							require.Equal(t, "CONFLICT", mcpErr(t, mcp, ctx, "instance_pause", args).Code)
						} else {
							require.Equal(t, map[string]any{"status": "paused"}, mcpValue(t, mcp, ctx, "instance_pause", args))
						}
					case "arb":
						srv.Reset()
						stdout, stderr, code := runArb(t, srv.URL, "", nil, "instance", "pause", runID.String())
						ex := srv.LastAPI(t)
						require.Equal(t, wantStatus, ex.Status)
						requireArbMirrorsREST(t, ex, stdout, stderr, code)
						if cancelFirst {
							require.Equal(t, arbcli.ExitRejected, code, stderr)
							require.Equal(t, "CONFLICT", decodeArbError(t, stderr).Code)
						} else {
							require.Equal(t, arbcli.ExitOK, code, stderr)
						}
					}
					if !cancelFirst {
						paused, err := ds.instanceRepo.Get(ctx, runID)
						require.NoError(t, err)
						require.Equal(t, instance.StatePaused, paused.State)
						require.NoError(t, eng.Cancel(ctx, runID), "pause then cancel are both legal")
					}
					got, err := ds.instanceRepo.Get(ctx, runID)
					require.NoError(t, err)
					require.Equal(t, instance.StateCancelled, got.State, "cancellation must survive either ordering")
				})
			}
		}
	}
}
