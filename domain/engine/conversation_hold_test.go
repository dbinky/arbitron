package engine_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/arbitron/arbitron/domain/engine"
	"github.com/arbitron/arbitron/domain/identity"
	"github.com/arbitron/arbitron/domain/instance"
	"github.com/arbitron/arbitron/domain/queue"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// maintenanceHeldConversationHandler is the composition-root seam on the
// concrete conversation handler. Neither setter is part of the
// ConversationHandler interface.
type maintenanceHeldConversationHandler interface {
	SetMaintenanceHold(queue.Hold)
	ActiveTurns() []uuid.UUID
}

func conversationHandlerSeam(t *testing.T, h engine.ConversationHandler) maintenanceHeldConversationHandler {
	t.Helper()
	seam, ok := h.(maintenanceHeldConversationHandler)
	require.True(t, ok, "the concrete conversation handler must expose the hold and turn report")
	return seam
}

// gatedHold blocks its Held call until released, then answers the value set
// while it was blocked. It models a send paused at its clear/held read.
type gatedHold struct {
	mu      sync.Mutex
	held    bool
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func newGatedHold(held bool) *gatedHold {
	return &gatedHold{held: held, entered: make(chan struct{}), release: make(chan struct{})}
}

func (h *gatedHold) Held(context.Context) bool {
	h.once.Do(func() { close(h.entered) })
	<-h.release
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.held
}

func (h *gatedHold) setHeld(held bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.held = held
}

func (h *gatedHold) letGo() {
	h.mu.Lock()
	defer h.mu.Unlock()
	select {
	case <-h.release:
	default:
		close(h.release)
	}
}

func waitForTurnCount(t *testing.T, seam maintenanceHeldConversationHandler, want int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if got := len(seam.ActiveTurns()); got == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("active turns want %d, got %d", want, len(seam.ActiveTurns()))
		}
		time.Sleep(time.Millisecond)
	}
}

func TestHandleMessage_MaintenanceHold(t *testing.T) {
	t.Run("held from the start persists nothing and never calls the provider", func(t *testing.T) {
		instRepo, nodeExecRepo, llmProvider, eventBus, queueMgr, instanceID := conversationTestSetup(t)
		handler := buildConversationHandler(instRepo, nodeExecRepo, llmProvider, eventBus, queueMgr)
		seam := conversationHandlerSeam(t, handler)

		hold := &scriptedHold{fallback: true}
		seam.SetMaintenanceHold(hold)

		err := handler.HandleMessage(convoCtx(), instanceID, "hello")
		require.Error(t, err)
		assert.True(t, errors.Is(err, engine.ErrMaintenanceHold), "send refused by the hold, got %v", err)

		assert.Empty(t, llmProvider.getCapturedReqs(), "the provider is never called")
		assert.Empty(t, eventBus.eventsOfType(instanceID, engine.EventTypeInteractiveMessage), "no message event is published")
		assert.Empty(t, seam.ActiveTurns(), "a refused send registers no turn")

		nodeExec, gerr := nodeExecRepo.GetByInstanceAndNode(context.Background(), instanceID, "interact")
		require.NoError(t, gerr)
		assert.Len(t, extractMessages(t, nodeExec.LLMConversation), 2, "the conversation is not persisted")

		inst, gerr := instRepo.Get(context.Background(), instanceID)
		require.NoError(t, gerr)
		assert.Equal(t, instance.StateWaiting, inst.State, "the instance state is unchanged")
		assert.NotContains(t, inst.Variables, "interact", "no output was written")
		assert.Equal(t, 1, hold.callCount())
	})

	t.Run("while held, existing authorization errors keep their order", func(t *testing.T) {
		instRepo, nodeExecRepo, llmProvider, eventBus, queueMgr, instanceID := conversationTestSetup(t)
		handler := buildConversationHandler(instRepo, nodeExecRepo, llmProvider, eventBus, queueMgr)
		seam := conversationHandlerSeam(t, handler)

		hold := &scriptedHold{fallback: true}
		seam.SetMaintenanceHold(hold)

		assert.ErrorIs(t, handler.HandleMessage(context.Background(), instanceID, "hidden"), instance.ErrNotFound,
			"a caller with no identity is still hidden as not found")
		assert.ErrorIs(t, handler.HandleMessage(otherConvoCtx(), instanceID, "hidden"), instance.ErrNotFound,
			"a non-viewer is still hidden as not found")

		instRepo.mu.Lock()
		instRepo.instances[instanceID].Department = "engineering"
		instRepo.instances[instanceID].Visibility = instance.VisibilityDepartment
		instRepo.mu.Unlock()
		peerCtx := identity.WithIdentity(context.Background(), identity.Identity{
			UserID:      uuid.New(),
			Username:    "peer",
			Role:        identity.RoleUser,
			Departments: []string{"engineering"},
		})
		assert.ErrorIs(t, handler.HandleMessage(peerCtx, instanceID, "peer"), instance.ErrForbidden,
			"a viewing peer is still forbidden")

		assert.Equal(t, 0, hold.callCount(), "the hold is read only after the existing checks")
		assert.Empty(t, llmProvider.getCapturedReqs())
	})

	t.Run("an admitted turn stays active after the hold is raised", func(t *testing.T) {
		instRepo, nodeExecRepo, llmProvider, eventBus, queueMgr, instanceID := conversationTestSetup(t)
		handler := buildConversationHandler(instRepo, nodeExecRepo, llmProvider, eventBus, queueMgr)
		seam := conversationHandlerSeam(t, handler)

		entered := make(chan struct{}, 1)
		release := make(chan struct{})
		llmProvider.streamCallFn = func(_ context.Context, _ engine.ChatRequest) (<-chan engine.ChatChunk, error) {
			entered <- struct{}{}
			<-release
			ch := make(chan engine.ChatChunk, 1)
			ch <- engine.ChatChunk{Done: true}
			close(ch)
			return ch, nil
		}

		hold := &scriptedHold{fallback: false}
		seam.SetMaintenanceHold(hold)

		errCh := make(chan error, 1)
		go func() { errCh <- handler.HandleMessage(convoCtx(), instanceID, "first") }()
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			close(release)
			t.Fatal("the send never reached the provider")
		}

		assert.Equal(t, []uuid.UUID{instanceID}, seam.ActiveTurns(), "the admitted turn is reported")

		hold.setHeld(true)
		assert.Equal(t, []uuid.UUID{instanceID}, seam.ActiveTurns(), "raising the hold does not drop an admitted turn")

		// The hold read comes before the in-flight check under the same lock, so a
		// second send is refused for the hold rather than reported as an overlap.
		refused := handler.HandleMessage(convoCtx(), instanceID, "second")
		require.Error(t, refused)
		assert.ErrorIs(t, refused, engine.ErrMaintenanceHold,
			"a held send is refused for the hold even while an admitted turn streams")
		assert.Equal(t, []uuid.UUID{instanceID}, seam.ActiveTurns(), "a refused send adds no turn")
		assert.Len(t, llmProvider.getCapturedReqs(), 1, "a refused send never reaches the provider")

		close(release)
		require.NoError(t, <-errCh)
		assert.Empty(t, seam.ActiveTurns(), "the turn ends when the provider returns")
	})

	t.Run("a held server still lets EndSession and AbandonSession through", func(t *testing.T) {
		t.Run("EndSession", func(t *testing.T) {
			instRepo, nodeExecRepo, llmProvider, eventBus, queueMgr, instanceID := conversationTestSetup(t)
			handler := buildConversationHandler(instRepo, nodeExecRepo, llmProvider, eventBus, queueMgr)
			seam := conversationHandlerSeam(t, handler)

			hold := &scriptedHold{fallback: true}
			seam.SetMaintenanceHold(hold)

			_, err := handler.EndSession(convoCtx(), instanceID)
			require.NoError(t, err, "EndSession is an operator escape hatch, not work started by hand")
			assert.Zero(t, hold.callCount(), "EndSession must not consult the hold")

			inst, gerr := instRepo.Get(context.Background(), instanceID)
			require.NoError(t, gerr)
			assert.Equal(t, instance.StateQueued, inst.State)
		})

		t.Run("AbandonSession", func(t *testing.T) {
			f := newGroupConvoFixture(t, true, true)
			seam := conversationHandlerSeam(t, f.handler)

			hold := &scriptedHold{fallback: true}
			seam.SetMaintenanceHold(hold)

			require.NoError(t, f.handler.AbandonSession(convoCtx(), f.parentID),
				"AbandonSession is an operator escape hatch, not work started by hand")
			assert.Zero(t, hold.callCount(), "AbandonSession must not consult the hold")
			assert.Equal(t, []completerCall{{instanceID: f.parentID, nodeID: "g1", abandoned: true}}, f.completer.all())
		})
	})

	t.Run("a snapshot racing the clear read sees the turn or the send is refused", func(t *testing.T) {
		for _, held := range []bool{false, true} {
			name := "clear"
			if held {
				name = "held"
			}
			t.Run(name, func(t *testing.T) {
				instRepo, nodeExecRepo, llmProvider, eventBus, queueMgr, instanceID := conversationTestSetup(t)
				handler := buildConversationHandler(instRepo, nodeExecRepo, llmProvider, eventBus, queueMgr)
				seam := conversationHandlerSeam(t, handler)

				providerEntered := make(chan struct{}, 1)
				providerRelease := make(chan struct{})
				llmProvider.streamCallFn = func(_ context.Context, _ engine.ChatRequest) (<-chan engine.ChatChunk, error) {
					providerEntered <- struct{}{}
					<-providerRelease
					ch := make(chan engine.ChatChunk, 1)
					ch <- engine.ChatChunk{Done: true}
					close(ch)
					return ch, nil
				}

				hold := newGatedHold(held)
				seam.SetMaintenanceHold(hold)
				t.Cleanup(func() {
					hold.letGo()
					select {
					case <-providerRelease:
					default:
						close(providerRelease)
					}
				})

				errCh := make(chan error, 1)
				go func() { errCh <- handler.HandleMessage(convoCtx(), instanceID, "first") }()
				select {
				case <-hold.entered:
				case <-time.After(2 * time.Second):
					t.Fatal("the send never reached its hold read")
				}

				snapshot := make(chan []uuid.UUID, 1)
				go func() { snapshot <- seam.ActiveTurns() }()
				select {
				case turns := <-snapshot:
					t.Fatalf("ActiveTurns returned %v while the send held the turn lock at its read", turns)
				case <-time.After(50 * time.Millisecond):
				}

				hold.letGo()

				if held {
					err := <-errCh
					require.Error(t, err)
					assert.ErrorIs(t, err, engine.ErrMaintenanceHold)
					assert.Empty(t, <-snapshot, "a refused send registers no turn")
					assert.Empty(t, llmProvider.getCapturedReqs(), "the provider is never called")
					return
				}

				select {
				case <-providerEntered:
				case <-time.After(2 * time.Second):
					t.Fatal("the clear send never reached the provider")
				}
				assert.Equal(t, []uuid.UUID{instanceID}, <-snapshot,
					"a send that passed its clear read registers its turn before the snapshot can run")

				close(providerRelease)
				require.NoError(t, <-errCh)
				waitForTurnCount(t, seam, 0)
			})
		}
	})

	t.Run("a clear hold proceeds as today", func(t *testing.T) {
		instRepo, nodeExecRepo, llmProvider, eventBus, queueMgr, instanceID := conversationTestSetup(t)
		llmProvider.streamCallFn = cannedStream([]string{"Sure", ", I can help."}, 10, 20)
		handler := buildConversationHandler(instRepo, nodeExecRepo, llmProvider, eventBus, queueMgr)
		seam := conversationHandlerSeam(t, handler)

		hold := &scriptedHold{reads: []bool{false}, fallback: true}
		seam.SetMaintenanceHold(hold)

		require.NoError(t, handler.HandleMessage(convoCtx(), instanceID, "What is the weather?"))
		assert.Equal(t, 1, hold.callCount())
		assert.Len(t, llmProvider.getCapturedReqs(), 1)

		nodeExec, err := nodeExecRepo.GetByInstanceAndNode(context.Background(), instanceID, "interact")
		require.NoError(t, err)
		messages := extractMessages(t, nodeExec.LLMConversation)
		require.Len(t, messages, 4)
		assert.Equal(t, "What is the weather?", messages[2]["content"])
		assert.Equal(t, "Sure, I can help.", messages[3]["content"])
		assert.Empty(t, seam.ActiveTurns(), "the completed turn is no longer active")
	})
}
