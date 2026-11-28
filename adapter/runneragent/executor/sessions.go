package executor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"

	"github.com/google/uuid"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/arbitron/arbitron/domain/runner"
	"github.com/arbitron/arbitron/domain/runneragent"
	"github.com/arbitron/arbitron/domain/workflow"
)

// SessionSyncer is the slice of the P3 T9 workspace syncer sessions use.
type SessionSyncer interface {
	LocalPath(workDir string) (string, error)
	Pull(ctx context.Context, ws runneragent.WorkspaceJob) (string, error)
	MarkDirty(ctx context.Context, ws runneragent.WorkspaceJob) error
	Push(ctx context.Context, ws runneragent.WorkspaceJob) (runner.CheckpointRef, error)
}

// SessionTransfer moves session bundle bytes (P3 T9 transfer client).
type SessionTransfer interface {
	PutSession(ctx context.Context, token, jobID string, data []byte) error
	GetSession(ctx context.Context, token, jobID string, size int64) ([]byte, error)
}

// checkResource validates a mutable turn's resource before any harness launch.
func checkResource(d runneragent.Dispatch) error {
	r := d.Resource
	if d.Workspace == nil {
		if r != nil && d.Chat != nil && d.Chat.WorkDir != r.WorkDir {
			return errors.New("turn workdir is not the resource's workdir")
		}
		return nil
	}
	switch {
	case r == nil:
		return errors.New("an agent workspace turn carries no resource descriptor")
	case r.ID != d.Workspace.RunID:
		return fmt.Errorf("pulled workspace %s is not resource %s", d.Workspace.RunID, r.ID)
	case d.Chat == nil || d.Chat.WorkDir != r.WorkDir || d.Workspace.WorkDir != r.WorkDir || path.Clean(r.WorkDir) != r.WorkDir:
		return errors.New("turn workdir is not the resource's canonical workdir")
	case r.Kind != "workspace" && r.Kind != "resolution":
		return fmt.Errorf("resource kind %q", r.Kind)
	case r.FenceKey == "" || r.FenceOwner == "" || r.FenceGeneration < 1:
		return errors.New("resource fence is incomplete")
	}
	if tok, err := uuid.Parse(r.FenceToken); err != nil || tok == uuid.Nil {
		return errors.New("resource fence token is invalid")
	}
	return nil
}

// validateStandaloneGit refuses resolution copies referring to backing objects.
func validateStandaloneGit(ctx context.Context, dir string) error {
	if _, err := os.Stat(filepath.Join(dir, ".git", "objects", "info", "alternates")); err == nil {
		return errors.New("resolution copy still has objects/info/alternates")
	}
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "-c", "core.hooksPath=/dev/null", "rev-parse", "--verify", "HEAD")
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("resolution copy is not a standalone repository: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

func isSessionOp(op string) bool { return op == runneragent.OpSessionImport }

// isSessionStream: an interactive turn carries its stable session workdir.
func isSessionStream(d runneragent.Dispatch) bool {
	return d.Op == runneragent.OpStream && d.Chat != nil && d.Chat.WorkDir != ""
}

func sessionBackend(b string) string {
	if b == "" {
		return workflow.BackendClaudeCode
	}
	return b
}

func (e *Executor) supportsSessionOp(d runneragent.Dispatch) (bool, string) {
	s := d.Session
	switch {
	case s == nil:
		return false, "session operation without a session payload"
	case e.cfg.Sessions == nil:
		return false, "session portability is not configured on this runner"
	case e.cfg.Transfer == nil:
		return false, "session bundle transfer is not configured on this runner"
	case s.Bundle == nil:
		return false, "session import without a bundle"
	}
	if _, ok := e.cfg.Sessions.For(sessionBackend(s.Backend)); !ok {
		return false, fmt.Sprintf("no session portability for backend %q on this runner", s.Backend)
	}
	return true, ""
}

func (e *Executor) supportsSessionStream(d runneragent.Dispatch) (bool, string) {
	c := d.Chat
	if e.cfg.Streams == nil {
		return false, "interactive session streams are not configured on this runner"
	}
	if d.Workspace != nil && e.cfg.Syncer == nil {
		return false, "workspace sync is not configured on this runner"
	}
	if c.NativeCheckpoint {
		if e.cfg.Sessions == nil || e.cfg.Transfer == nil {
			return false, "native session checkpoints need session portability and the transfer client"
		}
		if _, ok := e.cfg.Sessions.For(sessionBackend(c.Backend)); !ok {
			return false, fmt.Sprintf("no session portability for backend %q on this runner", c.Backend)
		}
	}
	agent := c.ProfileKind == string(provider.ProfileKindAgent)
	switch runner.CredentialKind(c.CredentialKind) {
	case runner.CredAnthropicSubscription:
		if c.Backend != "" && c.Backend != workflow.BackendClaudeCode {
			return false, fmt.Sprintf("anthropic_subscription sessions run only on the claude harness, not %q", c.Backend)
		}
	case runner.CredOpenAISubscription:
		if !agent || c.Backend != workflow.BackendCodex {
			return false, "openai_subscription sessions run only as codex interactive agents"
		}
	case runner.CredLunaRoute:
		if agent {
			return false, "LunaRoute agent profiles have no interactive streaming path"
		}
		if e.cfg.LunaRoute == nil {
			return false, "no LunaRoute key is configured on this runner"
		}
	default:
		return false, fmt.Sprintf("credential kind %q cannot run on this runner", c.CredentialKind)
	}
	return e.supportsAdvertisedChat(d)
}

// sessionDir is the stable local directory of a session: the runner's copy
// of the server workdir when it lies under this runner's workspace root,
// otherwise a per-workdir directory under the scratch root that is never
// removed between turns.
func (e *Executor) sessionDir(workDir string) (string, error) {
	if e.cfg.Syncer != nil {
		if p, err := e.cfg.Syncer.LocalPath(workDir); err == nil {
			return p, os.MkdirAll(p, 0o755)
		}
	}
	sum := sha256.Sum256([]byte(workDir))
	p := filepath.Join(e.cfg.ScratchRoot, "sessions", hex.EncodeToString(sum[:16]))
	return p, os.MkdirAll(p, 0o700)
}

// sessionStream runs one interactive turn at the session's stable workdir.
// Agent turns pull the run workspace first and push it after success; a
// failed or interrupted turn is never pushed. A native-checkpoint turn then
// exports and uploads its session before the result is returned (§24).
func (e *Executor) sessionStream(ctx context.Context, d runneragent.Dispatch, emit runneragent.EmitFunc) runneragent.Result {
	if err := checkResource(d); err != nil {
		return failure(runner.SourceOutcome{Class: runner.OutcomeOther}, "resource: "+err.Error())
	}
	c := d.Chat
	var dir string
	var err error
	if d.Workspace != nil {
		if dir, err = e.cfg.Syncer.Pull(ctx, *d.Workspace); err != nil {
			return failure(runner.SourceOutcome{Class: runner.OutcomeOther}, "workspace pull failed: "+err.Error())
		}
		if err := e.cfg.Syncer.MarkDirty(ctx, *d.Workspace); err != nil {
			return failure(runner.SourceOutcome{Class: runner.OutcomeOther}, "workspace copy state: "+err.Error())
		}
	} else if dir, err = e.sessionDir(c.WorkDir); err != nil {
		return failure(runner.SourceOutcome{Class: runner.OutcomeOther}, "session directory unavailable")
	}
	if d.Resource != nil && d.Resource.Kind == "resolution" {
		if err := validateStandaloneGit(ctx, dir); err != nil {
			return failure(runner.SourceOutcome{Class: runner.OutcomeOther}, "resource: "+err.Error())
		}
	}
	b := e.binding(c)
	if c.ProfileKind == string(provider.ProfileKindAgent) {
		b.Kind, b.Backend = provider.ProfileKindAgent, c.Backend
	}
	p, err := e.cfg.Streams.StreamProviderFor(b)
	if err != nil {
		return e.errResult(err)
	}
	req := engine.ChatRequest{Model: c.Model, SystemPrompt: c.SystemPrompt, Prompt: c.Prompt, MaxTokens: c.MaxTokens,
		Temperature: c.Temperature, WorkDir: dir, SessionID: c.SessionID, ToolScope: c.Tools, RequireExecutedModel: c.RequireExecutedModel}
	res := e.stream(ctx, p, req, emit)
	if !res.OK {
		return res
	}
	if d.Workspace != nil {
		if _, err := e.cfg.Syncer.Push(ctx, *d.Workspace); err != nil {
			return failure(runner.SourceOutcome{Class: runner.OutcomeOther}, "workspace push failed: "+err.Error())
		}
	}
	if c.NativeCheckpoint {
		return e.exportTurn(ctx, d, dir, res)
	}
	return res
}

// exportTurn exports the harness session after the turn finished and its
// workspace was pushed, uploads it under the parent assignment's session
// token, and only then reports success with the bundle descriptor
// (contracts §24). Any failure is a failed turn.
func (e *Executor) exportTurn(ctx context.Context, d runneragent.Dispatch, dir string, res runneragent.Result) runneragent.Result {
	c := d.Chat
	other := runner.SourceOutcome{Class: runner.OutcomeOther}
	p, ok := e.cfg.Sessions.For(sessionBackend(c.Backend))
	if !ok || res.Chat == nil || res.Chat.SessionID == "" {
		return failure(other, "session export: no resumable session for this turn")
	}
	b, err := p.Export(ctx, res.Chat.SessionID, dir)
	if err != nil {
		return failure(other, "session export: "+err.Error())
	}
	if err := b.Verify(); err != nil || b.SessionID != res.Chat.SessionID {
		return failure(other, "session export: exported bundle does not verify for the turn session")
	}
	b.OriginWorkDir = c.WorkDir // the server-side identity of the session workdir
	if err := e.cfg.Transfer.PutSession(ctx, c.SessionExportToken, d.JobID, b.Data); err != nil {
		return failure(other, "session bundle upload: "+err.Error())
	}
	res.Chat.Session = &runneragent.SessionBundleMeta{Backend: b.Backend, SessionID: b.SessionID, HarnessVersion: b.HarnessVersion,
		OriginWorkDir: b.OriginWorkDir, Checksum: b.Checksum, Size: int64(len(b.Data))}
	return res
}

// sessionOp imports a session bundle (a move target) through the linked
// portability adapter; bytes move over the job's session transfer token.
func (e *Executor) sessionOp(ctx context.Context, d runneragent.Dispatch) runneragent.Result {
	s := d.Session
	other := runner.SourceOutcome{Class: runner.OutcomeOther}
	p, _ := e.cfg.Sessions.For(sessionBackend(s.Backend))
	dir, err := e.sessionDir(s.WorkDir)
	if err != nil {
		return failure(other, "session directory unavailable")
	}
	m := s.Bundle
	data, err := e.cfg.Transfer.GetSession(ctx, s.TransferToken, d.JobID, m.Size)
	if err != nil {
		return failure(other, "session bundle download: "+err.Error())
	}
	b := engine.SessionBundle{Backend: m.Backend, SessionID: m.SessionID, HarnessVersion: m.HarnessVersion,
		OriginWorkDir: m.OriginWorkDir, Checksum: m.Checksum, Data: data}
	if err := b.Verify(); err != nil {
		return failure(other, "session import: "+err.Error())
	}
	id, err := p.Import(ctx, b, dir)
	if err != nil {
		return failure(other, "session import: "+err.Error())
	}
	return runneragent.Result{OK: true, Session: &runneragent.SessionResult{SessionID: id}}
}
