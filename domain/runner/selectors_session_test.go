package runner

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/provider"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakePins struct {
	pin      RunnerID
	ok       bool
	err      error
	calls    []string
	resPins  map[string]RunnerID
	resCalls []string
}

func (p *fakePins) PinFor(_ context.Context, runID uuid.UUID, nodeID string) (RunnerID, bool, error) {
	p.calls = append(p.calls, runID.String()+"/"+nodeID)
	return p.pin, p.ok, p.err
}

func streamOK() map[OpType]StepOutput {
	ch := make(chan engine.ChatChunk)
	close(ch)
	return map[OpType]StepOutput{"stream": {Stream: ch}}
}

func turnCtx(runID uuid.UUID, op string) context.Context {
	return engine.ContextWithStepIdentity(context.Background(), engine.StepIdentity{
		RunID: runID, NodeID: "n1", InvocationID: uuid.New(), OperationID: op, Kind: engine.OperationTurn, Attempt: 1,
	})
}

func agentBinding() provider.ResolvedBinding {
	return provider.ResolvedBinding{Kind: provider.ProfileKindAgent, Provider: "claude-cli", Model: "claude-sonnet-4-5", Backend: "claude-code"}
}

func TestSessionStream_PinnedTurnCarriesPin(t *testing.T) {
	pins := &fakePins{pin: "mac-a", ok: true}
	d := &recordingDispatcher{out: streamOK()}
	sel := streamSelectorFor(&innerChats{}, d, pins)
	p, err := sel.StreamProviderFor(agentBinding())
	require.NoError(t, err)
	runID := uuid.New()
	_, err = p.StreamChat(turnCtx(runID, "turn/3"), engine.ChatRequest{Prompt: "next", SessionID: "s1"})
	require.NoError(t, err)
	require.Len(t, d.reqs, 1)
	assert.Equal(t, AffinitySession, d.reqs[0].Affinity)
	assert.Equal(t, RunnerID("mac-a"), d.reqs[0].PinnedRunner)
	assert.Equal(t, runID, d.reqs[0].RunID)
	assert.Equal(t, []string{runID.String() + "/n1"}, pins.calls, "looked up by the turn's run and node")
	assert.Equal(t, "s1", d.jobs[0].Chat.SessionID)
}

func TestSessionStream_FirstTurnHasNoPin(t *testing.T) {
	d := &recordingDispatcher{out: streamOK()}
	p, err := streamSelectorFor(&innerChats{}, d, &fakePins{}).StreamProviderFor(agentBinding())
	require.NoError(t, err)
	_, err = p.StreamChat(turnCtx(uuid.New(), "node"), engine.ChatRequest{Prompt: "first"})
	require.NoError(t, err)
	assert.Equal(t, AffinitySession, d.reqs[0].Affinity)
	assert.Empty(t, d.reqs[0].PinnedRunner, "placed like a workspace step by Place")
}

func TestSessionStream_LegacySessionPinsToBuiltIn(t *testing.T) {
	d := &recordingDispatcher{out: streamOK()}
	p, err := streamSelectorFor(&innerChats{}, d, &fakePins{}).StreamProviderFor(subscriptionBinding("claude-sonnet-4-5"))
	require.NoError(t, err)
	_, err = p.StreamChat(turnCtx(uuid.New(), "turn/2"), engine.ChatRequest{Prompt: "x", SessionID: "pre-phase-4"})
	require.NoError(t, err)
	assert.Equal(t, AffinitySession, d.reqs[0].Affinity)
	assert.Equal(t, BuiltInRunnerID, d.reqs[0].PinnedRunner, "its session file lives on the server")
}

func TestSessionStream_StatelessChatAndResolutionTurns(t *testing.T) {
	pins := &fakePins{pin: "mac-a", ok: true}
	d := &recordingDispatcher{out: streamOK()}
	api := provider.ResolvedBinding{Kind: provider.ProfileKindChat, Provider: "openrouter", Model: "gpt-6", ConnectionRef: "openrouter-main"}
	p, err := streamSelectorFor(&innerChats{}, d, pins).StreamProviderFor(api)
	require.NoError(t, err)
	_, _ = p.StreamChat(turnCtx(uuid.New(), "turn/2"), engine.ChatRequest{Prompt: "x"})
	if assert.Len(t, d.reqs, 1) {
		assert.Equal(t, AffinityNone, d.reqs[0].Affinity, "API chat has no session file to pin")
		assert.Empty(t, d.reqs[0].PinnedRunner)
	}
	assert.Empty(t, pins.calls)

	res := testResolutionResource()
	ctx := engine.ContextWithResolutionResource(resolutionTurnCtx(res, "/turn/2"), res)
	si, _ := engine.StepIdentityFromContext(ctx)
	pinKey := si.InvocationID.String() + "/" + res.ID.String()
	pins.resPins = map[string]RunnerID{pinKey: "mac-b"}
	p, err = streamSelectorFor(&innerChats{}, d, pins).StreamProviderFor(agentBinding())
	require.NoError(t, err)
	_, err = p.StreamChat(ctx, engine.ChatRequest{Prompt: "x", SessionID: "s", WorkDir: res.WorkDir})
	require.NoError(t, err)
	assert.Equal(t, AffinitySession, d.reqs[1].Affinity, "no built-in override for resolution turns")
	assert.Equal(t, RunnerID("mac-b"), d.reqs[1].PinnedRunner, "later pin read by exact session invocation")
	require.NotNil(t, d.jobs[1].Resource)
	assert.Equal(t, res.ID, d.jobs[1].Resource.ID)
	assert.Equal(t, ResourceKindResolution, d.jobs[1].Resource.Kind)
	assert.Equal(t, res.WorkDir, d.jobs[1].Resource.WorkDir)
	assert.NotEqual(t, res.ID, d.reqs[1].RunID, "the descriptor never replaces the parent RunID")
	assert.Empty(t, pins.calls, "the run/node pin is never used for a resolution session")
	assert.Equal(t, []string{pinKey}, pins.resCalls)
	assert.Equal(t, si.RunID, d.reqs[1].RunID, "the parent authorization scope is unchanged")
}

// fakePins also implements ResolutionPins.
func (p *fakePins) PinForResolution(_ context.Context, inv uuid.UUID, id engine.GroupResolutionIdentity) (RunnerID, bool, error) {
	key := inv.String() + "/" + engine.ResolutionResourceID(id).String()
	p.resCalls = append(p.resCalls, key)
	pin, ok := p.resPins[key]
	return pin, ok, p.err
}

func resolutionTurnCtx(res engine.ResolutionResource, suffix string) context.Context {
	op := fmt.Sprintf("resolution/%s:%d:%d%s", res.Identity.GroupRunID, res.Identity.MergeIndex, res.Identity.Attempt, suffix)
	return engine.ContextWithStepIdentity(context.Background(), engine.StepIdentity{
		RunID: uuid.New(), NodeID: "g1", InvocationID: uuid.New(), OperationID: op, Kind: engine.OperationTurn, Attempt: 1})
}

func TestSessionStream_ResolutionFirstTurnHasNoPinButCarriesResource(t *testing.T) {
	res := testResolutionResource()
	pins := &fakePins{}
	d := &recordingDispatcher{out: streamOK()}
	p, err := streamSelectorFor(&innerChats{}, d, pins).StreamProviderFor(agentBinding())
	require.NoError(t, err)
	_, err = p.StreamChat(engine.ContextWithResolutionResource(resolutionTurnCtx(res, ""), res), engine.ChatRequest{Prompt: "first", WorkDir: res.WorkDir})
	require.NoError(t, err)
	assert.Equal(t, AffinitySession, d.reqs[0].Affinity)
	assert.Empty(t, d.reqs[0].PinnedRunner, "first pin chosen from eligible same-group sources by Place")
	assert.Len(t, pins.resCalls, 1)
	require.NotNil(t, d.jobs[0].Resource)
}

func TestSessionStream_ResolutionWithoutDescriptorNeverLaunches(t *testing.T) {
	res := testResolutionResource()
	d := &recordingDispatcher{out: streamOK()}
	p, err := streamSelectorFor(&innerChats{}, d, &fakePins{}).StreamProviderFor(agentBinding())
	require.NoError(t, err)
	_, err = p.StreamChat(resolutionTurnCtx(res, "/turn/2"), engine.ChatRequest{Prompt: "x", WorkDir: res.WorkDir})
	require.ErrorIs(t, err, engine.ErrMissingResolutionResource)
	other := testResolutionResource()
	_, err = p.StreamChat(engine.ContextWithResolutionResource(resolutionTurnCtx(res, "/turn/2"), other), engine.ChatRequest{Prompt: "x", WorkDir: other.WorkDir})
	require.ErrorIs(t, err, ErrMissingResourceDescriptor, "a resource of another session is refused")
	_, err = p.StreamChat(engine.ContextWithResolutionResource(resolutionTurnCtx(res, "/turn/2"), res), engine.ChatRequest{Prompt: "x", WorkDir: "/ws/parent"})
	require.ErrorIs(t, err, ErrMissingResourceDescriptor, "the turn must execute in the resource work dir")
	assert.Empty(t, d.reqs, "nothing was dispatched")
}

func TestSessionStream_ResolutionPinsRequireResolutionPinLookup(t *testing.T) {
	res := testResolutionResource()
	d := &recordingDispatcher{out: streamOK()}
	p, err := streamSelectorFor(&innerChats{}, d, runOnlyPins{}).StreamProviderFor(agentBinding())
	require.NoError(t, err)
	_, err = p.StreamChat(engine.ContextWithResolutionResource(resolutionTurnCtx(res, "/turn/2"), res), engine.ChatRequest{Prompt: "x", WorkDir: res.WorkDir})
	require.Error(t, err, "a pin source that cannot read by invocation fails closed")
	assert.Empty(t, d.reqs)
	errPins := &fakePins{err: errors.New("db locked")}
	p, _ = streamSelectorFor(&innerChats{}, d, errPins).StreamProviderFor(agentBinding())
	_, err = p.StreamChat(engine.ContextWithResolutionResource(resolutionTurnCtx(res, "/turn/2"), res), engine.ChatRequest{Prompt: "x", WorkDir: res.WorkDir})
	require.ErrorContains(t, err, "db locked")
	assert.Empty(t, d.reqs)
}

func TestSessionStream_ResolutionRejectsResourceWithForeignID(t *testing.T) {
	res := testResolutionResource()
	res.ID = uuid.New()
	d := &recordingDispatcher{out: streamOK()}
	p, err := streamSelectorFor(&innerChats{}, d, &fakePins{}).StreamProviderFor(agentBinding())
	require.NoError(t, err)
	_, err = p.StreamChat(engine.ContextWithResolutionResource(resolutionTurnCtx(res, "/turn/2"), res), engine.ChatRequest{Prompt: "x", WorkDir: res.WorkDir})
	require.ErrorIs(t, err, ErrMissingResourceDescriptor)
	assert.Empty(t, d.jobs, "a descriptor must be derived from the exact resolution identity")
}

type runOnlyPins struct{}

func (runOnlyPins) PinFor(context.Context, uuid.UUID, string) (RunnerID, bool, error) {
	return "", false, nil
}

func TestSessionStream_PinLookupFailureNeverGuesses(t *testing.T) {
	d := &recordingDispatcher{out: streamOK()}
	p, err := streamSelectorFor(&innerChats{}, d, &fakePins{err: errors.New("db locked")}).StreamProviderFor(agentBinding())
	require.NoError(t, err)
	_, err = p.StreamChat(turnCtx(uuid.New(), "turn/2"), engine.ChatRequest{Prompt: "x", SessionID: "s"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "db locked")
	assert.Empty(t, d.reqs, "no dispatch without the pin")
}

func TestStreamSelectorFor_NilPinsKeepsPhaseOneRouting(t *testing.T) {
	d := &recordingDispatcher{out: streamOK()}
	p, err := streamSelectorFor(&innerChats{}, d, nil).StreamProviderFor(agentBinding())
	require.NoError(t, err)
	_, err = p.StreamChat(turnCtx(uuid.New(), "turn/2"), engine.ChatRequest{Prompt: "x", SessionID: "s"})
	require.NoError(t, err)
	assert.Equal(t, AffinityBuiltIn, d.reqs[0].Affinity)

	_, err = streamSelectorFor(&innerChats{}, d, &fakePins{}).StreamProviderFor(subscriptionBinding("refused"))
	assert.Same(t, errInnerRefused, err, "inner validation still runs first")
}
