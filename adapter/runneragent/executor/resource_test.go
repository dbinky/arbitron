package executor

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/domain/runneragent"
)

const resID = "0f8fad5b-d9cb-469f-a165-70867728950e"
const resWorkDir = "/srv/arbitron/workspaces/.runner-resources/resolutions/" + resID

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
}

// gitSyncer materializes a standalone resolution copy (as P4 T11's
// ExportResolution produced it) on Pull and records the resource it was asked for.
type gitSyncer struct {
	fakeSyncer
	alternates bool
	pulled     []string
}

func (s *gitSyncer) Pull(ctx context.Context, ws runneragent.WorkspaceJob) (string, error) {
	dir, err := s.fakeSyncer.Pull(ctx, ws)
	if err != nil {
		return "", err
	}
	s.pulled = append(s.pulled, ws.RunID)
	run := func(args ...string) error {
		full := append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)
		if out, err := exec.Command("git", full...).CombinedOutput(); err != nil {
			return fmt.Errorf("git %v: %v: %s", args, err, out)
		}
		return nil
	}
	if err := run("init", "-q"); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("<<<<<<< ours\nx\n=======\ny\n>>>>>>> theirs\n"), 0o644); err != nil {
		return "", err
	}
	if err := run("add", "a.txt"); err != nil {
		return "", err
	}
	if err := run("commit", "-qm", "base"); err != nil {
		return "", err
	}
	if s.alternates {
		if err := os.WriteFile(filepath.Join(dir, ".git", "objects", "info", "alternates"), []byte("/srv/arbitron/server-backing/objects\n"), 0o644); err != nil {
			return "", err
		}
	}
	return dir, nil
}

func resolutionDispatch() runneragent.Dispatch {
	d := sessionStreamDispatch("agent")
	d.Chat.WorkDir = resWorkDir
	d.Workspace = &runneragent.WorkspaceJob{RunID: resID, WorkDir: resWorkDir, HomeGeneration: 1, CheckpointVersion: 3,
		ManifestHash: "mh", PullToken: "rtt_pull", PushToken: "rtt_push", PartBytes: 1 << 20}
	d.Resource = &runneragent.ResourceJob{ID: resID, Kind: "resolution", WorkDir: resWorkDir, FenceKey: "resolution:" + resID,
		FenceOwner: "mac-a", FenceGeneration: 2, FenceToken: "7c9e6679-7425-40de-944b-e07fc1f90ae7", CheckpointRef: resID + "@3:mh"}
	return d
}

func TestRemoteResolution_StandaloneGitMovesAndCommitsResource(t *testing.T) {
	root := t.TempDir()
	p := &fakeProvider{chunks: turnChunks()}
	sync := &gitSyncer{fakeSyncer: fakeSyncer{root: root}}
	e, err := New(&fakeSelector{}, Config{ScratchRoot: t.TempDir(), Streams: &fakeStreams{p: p}, Syncer: sync})
	require.NoError(t, err)
	res := e.Execute(context.Background(), resolutionDispatch(), noEmit)
	require.True(t, res.OK, res.ErrorText)

	want := filepath.Join(root, ".runner-resources", "resolutions", resID)
	require.Len(t, p.reqs, 1)
	assert.Equal(t, want, p.reqs[0].WorkDir, "the harness runs in the confined resource copy, never the parent workspace")
	assert.Equal(t, []string{resID}, sync.pulled, "pull is keyed by the resource ID, not the parent run")
	assert.Equal(t, 1, sync.pushes, "the resolved staging is pushed as the resource's prepared candidate")
	git(t, want, "rev-parse", "--verify", "HEAD") // standalone: works with no server backing store
}

func TestRemoteResolution_NilOrMismatchedDescriptorNeverLaunches(t *testing.T) {
	for name, mutate := range map[string]func(*runneragent.Dispatch){
		"nil descriptor on an agent workspace turn":      func(d *runneragent.Dispatch) { d.Resource = nil },
		"descriptor ID differs from the pulled resource": func(d *runneragent.Dispatch) { d.Resource.ID = "7c9e6679-7425-40de-944b-e07fc1f90ae7" },
		"workdir outside the descriptor":                 func(d *runneragent.Dispatch) { d.Chat.WorkDir = sessWorkDir },
		"incomplete fence":                               func(d *runneragent.Dispatch) { d.Resource.FenceGeneration = 0 },
	} {
		t.Run(name, func(t *testing.T) {
			p := &fakeProvider{chunks: turnChunks()}
			sync := &gitSyncer{fakeSyncer: fakeSyncer{root: t.TempDir()}}
			e, err := New(&fakeSelector{}, Config{ScratchRoot: t.TempDir(), Streams: &fakeStreams{p: p}, Syncer: sync})
			require.NoError(t, err)
			d := resolutionDispatch()
			mutate(&d)
			res := e.Execute(context.Background(), d, noEmit)
			assert.False(t, res.OK)
			assert.Empty(t, p.reqs, "the harness is never launched")
			assert.Zero(t, sync.pushes)
		})
	}
	p := &fakeProvider{chunks: turnChunks()}
	sync := &gitSyncer{fakeSyncer: fakeSyncer{root: t.TempDir()}, alternates: true}
	e, err := New(&fakeSelector{}, Config{ScratchRoot: t.TempDir(), Streams: &fakeStreams{p: p}, Syncer: sync})
	require.NoError(t, err)
	res := e.Execute(context.Background(), resolutionDispatch(), noEmit)
	assert.False(t, res.OK, "a copy that still points at the server backing objects is not standalone")
	assert.Contains(t, res.ErrorText, "alternates")
	assert.Empty(t, p.reqs)
}
