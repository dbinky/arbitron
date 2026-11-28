package executor

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/arbitron/arbitron/domain/runner"
	"github.com/arbitron/arbitron/domain/runneragent"
)

const sessWorkDir = "/srv/arbitron/workspaces/r1"

type fakeStreams struct {
	mu       sync.Mutex
	bindings []provider.ResolvedBinding
	p        *fakeProvider
}

func (s *fakeStreams) StreamProviderFor(b provider.ResolvedBinding) (engine.ChatProvider, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bindings = append(s.bindings, b)
	return s.p, nil
}

type fakeSyncer struct {
	mu                      sync.Mutex
	root                    string
	pulls, dirty, pushes    int
	pushErr                 error
	pulled, dirtied, pushed []runneragent.WorkspaceJob
}

func (s *fakeSyncer) LocalPath(workDir string) (string, error) {
	rel, ok := strings.CutPrefix(workDir, "/srv/arbitron/workspaces/")
	if !ok {
		return "", errors.New("outside the workspace root")
	}
	return filepath.Join(s.root, rel), nil
}

func (s *fakeSyncer) Pull(_ context.Context, ws runneragent.WorkspaceJob) (string, error) {
	s.mu.Lock()
	s.pulls++
	s.pulled = append(s.pulled, ws)
	s.mu.Unlock()
	p, err := s.LocalPath(ws.WorkDir)
	if err != nil {
		return "", err
	}
	return p, os.MkdirAll(p, 0o755)
}

func (s *fakeSyncer) MarkDirty(_ context.Context, ws runneragent.WorkspaceJob) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dirty++
	s.dirtied = append(s.dirtied, ws)
	return nil
}

func (s *fakeSyncer) Push(_ context.Context, ws runneragent.WorkspaceJob) (runner.CheckpointRef, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pushes++
	s.pushed = append(s.pushed, ws)
	return runner.CheckpointRef{Version: ws.CheckpointVersion + 1}, s.pushErr
}

type fakeSessionTransfer struct {
	mu               sync.Mutex
	puts             map[string][]byte
	putTokens        []string
	putErr           error
	getData          []byte
	getToken, getJob string
}

func (f *fakeSessionTransfer) PutSession(_ context.Context, token, jobID string, data []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.putErr != nil {
		return f.putErr
	}
	if f.puts == nil {
		f.puts = map[string][]byte{}
	}
	f.puts[jobID] = data
	f.putTokens = append(f.putTokens, token)
	return nil
}

func (f *fakeSessionTransfer) GetSession(_ context.Context, token, jobID string, size int64) ([]byte, error) {
	f.getToken, f.getJob = token, jobID
	if int64(len(f.getData)) != size {
		return nil, fmt.Errorf("got %d bytes, announced %d", len(f.getData), size)
	}
	return f.getData, nil
}

type fakePortability struct {
	mu         sync.Mutex
	exported   engine.SessionBundle
	exportDirs []string
	exportIDs  []string
	imported   []engine.SessionBundle
	importDirs []string
	importID   string
	importErr  error
}

func (p *fakePortability) Export(_ context.Context, sessionID, workDir string) (engine.SessionBundle, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.exportDirs = append(p.exportDirs, workDir)
	p.exportIDs = append(p.exportIDs, sessionID)
	return p.exported, nil
}

func (p *fakePortability) Import(_ context.Context, b engine.SessionBundle, workDir string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.imported = append(p.imported, b)
	p.importDirs = append(p.importDirs, workDir)
	return p.importID, p.importErr
}

func sessionStreamDispatch(kind string) runneragent.Dispatch {
	return runneragent.Dispatch{JobID: job, Generation: 3, Op: runneragent.OpStream, Chat: &runneragent.ChatJob{
		Model: "claude-opus-5-5", Prompt: "next turn", SessionID: "s-1", Stream: true, CredentialKind: "anthropic_subscription",
		Backend: "claude-code", WorkDir: sessWorkDir, ProfileKind: kind, Tools: []string{"Read"}}}
}

func turnChunks() []engine.ChatChunk {
	return []engine.ChatChunk{{Token: "Hel"}, {Token: "lo"}, {Done: true, SessionID: "s-1", TokensIn: 3, TokensOut: 2}}
}

func TestExecuteSessionStream_RunsAtTheStableWorkDirAcrossTurns(t *testing.T) {
	root := t.TempDir()
	p := &fakeProvider{chunks: turnChunks()}
	streams := &fakeStreams{p: p}
	e, err := New(&fakeSelector{}, Config{ScratchRoot: t.TempDir(), Streams: streams, Syncer: &fakeSyncer{root: root}})
	require.NoError(t, err)
	d := sessionStreamDispatch("chat")
	ok, reason := e.Supports(d)
	require.True(t, ok, reason)

	var toks []string
	res := e.Execute(context.Background(), d, func(_ context.Context, tok string) error { toks = append(toks, tok); return nil })
	require.True(t, res.OK, res.ErrorText)
	assert.Equal(t, "Hello", res.Chat.Output)
	assert.Equal(t, "s-1", res.Chat.SessionID)
	assert.Equal(t, []string{"Hel", "lo"}, toks)
	res = e.Execute(context.Background(), d, noEmit)
	require.True(t, res.OK, res.ErrorText)

	want := filepath.Join(root, "r1")
	require.Len(t, p.reqs, 2)
	for _, r := range p.reqs {
		assert.Equal(t, want, r.WorkDir, "every turn runs at the same stable workdir, never a per-job scratch dir")
		assert.Equal(t, "s-1", r.SessionID)
		assert.Equal(t, []string{"Read"}, r.ToolScope)
	}
	_, statErr := os.Stat(want)
	assert.NoError(t, statErr, "the session dir survives between turns")
	assert.Equal(t, provider.ProfileKindChat, streams.bindings[0].Kind)
}

func TestExecuteSessionStream_ChatOnlyRunnerUsesAStableScratchSessionDir(t *testing.T) {
	scratch := t.TempDir()
	p := &fakeProvider{chunks: turnChunks()}
	e, err := New(&fakeSelector{}, Config{ScratchRoot: scratch, Streams: &fakeStreams{p: p}})
	require.NoError(t, err)
	d := sessionStreamDispatch("chat")
	require.True(t, e.Execute(context.Background(), d, noEmit).OK)
	require.True(t, e.Execute(context.Background(), d, noEmit).OK)
	require.Len(t, p.reqs, 2)
	assert.Equal(t, p.reqs[0].WorkDir, p.reqs[1].WorkDir)
	assert.Equal(t, filepath.Join(scratch, "sessions"), filepath.Dir(p.reqs[0].WorkDir))
	_, statErr := os.Stat(p.reqs[0].WorkDir)
	assert.NoError(t, statErr)
}

func agentDispatch() runneragent.Dispatch {
	d := sessionStreamDispatch("agent")
	d.Workspace = &runneragent.WorkspaceJob{RunID: "0f8fad5b-d9cb-469f-a165-70867728950e", WorkDir: sessWorkDir, HomeGeneration: 2,
		CheckpointVersion: 4, ManifestHash: "mh", PullToken: "rtt_pull", PushToken: "rtt_push", PartBytes: 1 << 20}
	d.Resource = &runneragent.ResourceJob{ID: d.Workspace.RunID, Kind: "workspace", WorkDir: sessWorkDir, FenceKey: "run:" + d.Workspace.RunID,
		FenceOwner: "mac-a", FenceGeneration: 2, FenceToken: "7c9e6679-7425-40de-944b-e07fc1f90ae7"}
	return d
}

func TestExecuteAgentSessionStream_PullsThenPushesAfterSuccess(t *testing.T) {
	root := t.TempDir()
	p := &fakeProvider{chunks: turnChunks()}
	streams := &fakeStreams{p: p}
	sync := &fakeSyncer{root: root}
	e, err := New(&fakeSelector{}, Config{ScratchRoot: t.TempDir(), Streams: streams, Syncer: sync})
	require.NoError(t, err)
	res := e.Execute(context.Background(), agentDispatch(), noEmit)
	require.True(t, res.OK, res.ErrorText)
	assert.Equal(t, 1, sync.pulls)
	assert.Equal(t, 1, sync.dirty)
	assert.Equal(t, 1, sync.pushes, "the turn's workspace is pushed (the per-turn checkpoint) before success is reported")
	assert.Equal(t, filepath.Join(root, "r1"), p.reqs[0].WorkDir)
	assert.Equal(t, []runneragent.WorkspaceJob{*agentDispatch().Workspace}, sync.pulled)
	assert.Equal(t, sync.pulled, sync.dirtied)
	assert.Equal(t, sync.pulled, sync.pushed, "pull, dirty and push consume the exact tokens/base/resource plan")
	assert.Equal(t, provider.ProfileKindAgent, streams.bindings[0].Kind)
	assert.Equal(t, "claude-code", streams.bindings[0].Backend)
}

func TestExecuteAgentSessionStream_InterruptedTurnIsNotPushed(t *testing.T) {
	root := t.TempDir()
	exhausted := runner.WithOutcome(errors.New("usage limit"), runner.SourceOutcome{Class: runner.OutcomeExhausted})
	p := &fakeProvider{chunks: []engine.ChatChunk{{Token: "par"}, {Done: true, Error: exhausted}}}
	sync := &fakeSyncer{root: root}
	e, err := New(&fakeSelector{}, Config{ScratchRoot: t.TempDir(), Streams: &fakeStreams{p: p}, Syncer: sync})
	require.NoError(t, err)
	res := e.Execute(context.Background(), agentDispatch(), noEmit)
	assert.False(t, res.OK)
	assert.Equal(t, runner.OutcomeExhausted, res.Outcome.Class)
	assert.Zero(t, sync.pushes, "interrupted edits are never pushed: the next pull restores the prior committed workspace")

	sync.pushErr = errors.New("status 503")
	p.chunks = turnChunks()
	res = e.Execute(context.Background(), agentDispatch(), noEmit)
	assert.False(t, res.OK, "a turn whose workspace cannot be committed is not complete")
	assert.Contains(t, res.ErrorText, "workspace push")
}

func sessionsExecutor(t *testing.T, root string, port *fakePortability, xfer *fakeSessionTransfer) *Executor {
	t.Helper()
	e, err := New(&fakeSelector{}, Config{ScratchRoot: t.TempDir(), Syncer: &fakeSyncer{root: root}, Transfer: xfer,
		Sessions: runner.NewSessionPortabilityRegistry(map[string]engine.SessionPortability{"claude-code": port})})
	require.NoError(t, err)
	return e
}

func TestExecuteNativeSessionStream_ExportsAndUploadsBeforeTheResult(t *testing.T) {
	root := t.TempDir()
	data := []byte("jsonl-bytes")
	port := &fakePortability{exported: engine.SessionBundle{Backend: "claude-code", SessionID: "s-1", HarnessVersion: "2.1.3",
		OriginWorkDir: sessWorkDir, Checksum: engine.BundleChecksum(data), Data: data}}
	xfer := &fakeSessionTransfer{}
	p := &fakeProvider{chunks: turnChunks()}
	e, err := New(&fakeSelector{}, Config{ScratchRoot: t.TempDir(), Streams: &fakeStreams{p: p}, Syncer: &fakeSyncer{root: root},
		Transfer: xfer, Sessions: runner.NewSessionPortabilityRegistry(map[string]engine.SessionPortability{"claude-code": port})})
	require.NoError(t, err)
	d := sessionStreamDispatch("chat")
	d.Chat.NativeCheckpoint, d.Chat.SessionExportToken = true, "rtt_session"
	ok, reason := e.Supports(d)
	require.True(t, ok, reason)

	res := e.Execute(context.Background(), d, noEmit)
	require.True(t, res.OK, res.ErrorText)
	assert.Equal(t, data, xfer.puts[job], "uploaded under the PARENT job's session token, inside this assignment")
	assert.Equal(t, []string{"rtt_session"}, xfer.putTokens)
	assert.Equal(t, &runneragent.SessionBundleMeta{Backend: "claude-code", SessionID: "s-1", HarnessVersion: "2.1.3",
		OriginWorkDir: sessWorkDir, Checksum: engine.BundleChecksum(data), Size: int64(len(data))}, res.Chat.Session)
	assert.Equal(t, []string{filepath.Join(root, "r1")}, port.exportDirs, "the export reads the session where its turn ran")
	assert.Equal(t, []string{"s-1"}, port.exportIDs, "export the session returned by the native turn")

	xfer.putErr = errors.New("status 503")
	res = e.Execute(context.Background(), d, noEmit)
	assert.False(t, res.OK, "an upload failure is a failed turn: no successful Done, nothing committed (P4 T6)")
	assert.Contains(t, res.ErrorText, "session bundle upload")

	stateless := sessionStreamDispatch("chat")
	xfer.putErr, xfer.putTokens = nil, nil
	res = e.Execute(context.Background(), stateless, noEmit)
	require.True(t, res.OK)
	assert.Nil(t, res.Chat.Session, "no native checkpoint requested, none invented")
	assert.Empty(t, xfer.putTokens)
}

func importDispatch(data []byte) runneragent.Dispatch {
	return runneragent.Dispatch{JobID: job, Generation: 2, Op: runneragent.OpSessionImport, Session: &runneragent.SessionJob{
		Backend: "claude-code", SessionID: "s-old", WorkDir: sessWorkDir, TransferToken: "rtt_session",
		Bundle: &runneragent.SessionBundleMeta{Backend: "claude-code", SessionID: "s-old", HarnessVersion: "2.1.3",
			OriginWorkDir: sessWorkDir, Checksum: engine.BundleChecksum(data), Size: int64(len(data))}}}
}

func TestExecuteSessionImport_DownloadsVerifiesAndImports(t *testing.T) {
	root := t.TempDir()
	data := []byte("jsonl-bytes")
	port := &fakePortability{importID: "s-new"}
	xfer := &fakeSessionTransfer{getData: data}
	e := sessionsExecutor(t, root, port, xfer)
	res := e.Execute(context.Background(), importDispatch(data), noEmit)
	require.True(t, res.OK, res.ErrorText)
	assert.Equal(t, &runneragent.SessionResult{SessionID: "s-new"}, res.Session)
	require.Len(t, port.imported, 1)
	assert.Equal(t, data, port.imported[0].Data)
	assert.Equal(t, "2.1.3", port.imported[0].HarnessVersion)
	assert.Equal(t, filepath.Join(root, "r1"), port.importDirs[0])
	assert.Equal(t, "rtt_session", xfer.getToken)
	assert.Equal(t, job, xfer.getJob, "import downloads the exact assigned job's bundle")
}

func TestExecuteSessionImport_CorruptOrUnrestorableBundleFails(t *testing.T) {
	root := t.TempDir()
	data := []byte("jsonl-bytes")
	port := &fakePortability{importID: "s-new"}
	e := sessionsExecutor(t, root, port, &fakeSessionTransfer{getData: []byte("jsonl-bytez")})
	res := e.Execute(context.Background(), importDispatch(data), noEmit)
	assert.False(t, res.OK)
	assert.Contains(t, res.ErrorText, "checksum")
	assert.Empty(t, port.imported, "a corrupt bundle never reaches the harness")

	port.importErr = fmt.Errorf("%w: transcript references a foreign project dir", engine.ErrBundleRequiresRebuild)
	e = sessionsExecutor(t, root, port, &fakeSessionTransfer{getData: data})
	res = e.Execute(context.Background(), importDispatch(data), noEmit)
	assert.False(t, res.OK, "RR-13: a cross-HOME Claude bundle fails the import; the mover rebuilds visibly")
	assert.Contains(t, res.ErrorText, "rebuild")
}

func TestSupports_SessionWorkNeedsItsCapabilities(t *testing.T) {
	root := t.TempDir()
	port := &fakePortability{}
	full := sessionsExecutor(t, root, port, &fakeSessionTransfer{})
	export := importDispatch([]byte("x")) // a session_import move job (name kept for the cases below)

	bare, err := New(&fakeSelector{}, Config{ScratchRoot: t.TempDir()})
	require.NoError(t, err)
	ok, _ := bare.Supports(export)
	assert.False(t, ok, "no portability registry")

	unknown := export
	unknown.Session = &runneragent.SessionJob{Backend: "pi", SessionID: "s", WorkDir: sessWorkDir, TransferToken: "t", Bundle: export.Session.Bundle}
	ok, _ = full.Supports(unknown)
	assert.False(t, ok, "no portability adapter for the backend")

	noBundle := export
	noBundle.Session = &runneragent.SessionJob{Backend: "claude-code", SessionID: "s", WorkDir: sessWorkDir, TransferToken: "t"}
	ok, _ = full.Supports(noBundle)
	assert.False(t, ok)

	ok, _ = bare.Supports(sessionStreamDispatch("chat"))
	assert.False(t, ok, "no interactive stream selector")

	streamOnly, err := New(&fakeSelector{}, Config{ScratchRoot: t.TempDir(), Streams: &fakeStreams{p: &fakeProvider{}}})
	require.NoError(t, err)
	native := sessionStreamDispatch("chat")
	native.Chat.NativeCheckpoint, native.Chat.SessionExportToken = true, "rtt_session"
	ok, _ = streamOnly.Supports(native)
	assert.False(t, ok, "a native checkpoint needs the portability registry and the transfer client")

	streamer, err := New(&fakeSelector{}, Config{ScratchRoot: t.TempDir(), Streams: &fakeStreams{p: &fakeProvider{}}})
	require.NoError(t, err)
	codex := sessionStreamDispatch("agent")
	codex.Chat.CredentialKind, codex.Chat.Backend = "openai_subscription", "codex"
	ok, reason := streamer.Supports(codex)
	assert.True(t, ok, reason)
	lr := sessionStreamDispatch("agent")
	lr.Chat.CredentialKind, lr.Chat.Backend = "lunaroute", "codex"
	ok, _ = streamer.Supports(lr)
	assert.False(t, ok, "LunaRoute agent profiles have no interactive stream")
	ws := agentDispatch()
	ok, _ = streamer.Supports(ws)
	assert.False(t, ok, "an agent session with a workspace needs the syncer")
}
