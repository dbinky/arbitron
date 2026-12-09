package main

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	adaptsqlite "github.com/arbitron/arbitron/adapter/sqlite"
	"github.com/arbitron/arbitron/domain/instance"
)

// heldOutcomeStore keeps the real SQLite turn store but holds one kind of
// outcome write (Complete or Fail) until released, ignoring its bounded store
// context: it models an outcome write still in flight when shutdown gives up
// joining. The held call then proceeds against whatever database remains.
type heldOutcomeStore struct {
	instance.InteractiveTurnRepository
	holdComplete bool
	entered      chan struct{}
	release      chan struct{}
	done         chan error
	once         sync.Once
}

func newHeldOutcomeStore(real instance.InteractiveTurnRepository, holdComplete bool) *heldOutcomeStore {
	return &heldOutcomeStore{InteractiveTurnRepository: real, holdComplete: holdComplete,
		entered: make(chan struct{}), release: make(chan struct{}), done: make(chan error, 1)}
}

func (s *heldOutcomeStore) hold(write func() error) error {
	held := false
	s.once.Do(func() { held = true })
	if !held {
		return write()
	}
	close(s.entered)
	<-s.release
	err := write()
	s.done <- err
	return err
}

func (s *heldOutcomeStore) Complete(ctx context.Context, turn *instance.InteractiveTurn) error {
	if !s.holdComplete {
		return s.InteractiveTurnRepository.Complete(ctx, turn)
	}
	return s.hold(func() error { return s.InteractiveTurnRepository.Complete(ctx, turn) })
}

func (s *heldOutcomeStore) Fail(ctx context.Context, id uuid.UUID, code, message string, at time.Time) error {
	if s.holdComplete {
		return s.InteractiveTurnRepository.Fail(ctx, id, code, message, at)
	}
	return s.hold(func() error { return s.InteractiveTurnRepository.Fail(ctx, id, code, message, at) })
}

// G-11: shutdown's join is bounded (interactiveTurnShutdownTimeout) and close
// then closes SQLite regardless, so an outcome write can outlive the join.
// Hold the outcome write (a completion after the reply, or the interrupted
// turn's failure) past the join timeout, close the real stack, let the write
// run against the closed database, reopen the database WITHOUT Start and read
// the actual row, then start a new stack and prove its recovery stores the
// pending turn as TURN_INTERRUPTED.
func TestInteractiveTurnShutdown_OutcomeWriteOutlivingJoinIsRecoveredAsInterrupted(t *testing.T) {
	for _, tc := range []struct {
		name         string
		holdComplete bool
	}{
		{"completion-write-held", true},
		{"failure-write-held", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prev := interactiveTurnShutdownTimeout
			interactiveTurnShutdownTimeout = 200 * time.Millisecond
			t.Cleanup(func() { interactiveTurnShutdownTimeout = prev })

			s := bootTurnE2EStack(t)
			store := newHeldOutcomeStore(s.ds.turnRepo, tc.holdComplete)
			s.ds.conversationHandler.(interface {
				SetTurnStore(instance.InteractiveTurnRepository)
			}).SetTurnStore(store)
			released := false
			release := func() {
				if !released {
					released = true
					close(store.release)
				}
			}
			t.Cleanup(release)

			if tc.holdComplete {
				s.up.set("ok", "a reply whose receipt is late")
			} else {
				s.up.set("block", "never sent")
			}
			turnID := s.accept(t, "hello")
			if !tc.holdComplete {
				s.up.waitEntered(t)
			} else {
				waitHeld(t, store)
			}

			start := time.Now()
			s.close() // cancels the lifetime, joins for 200ms, closes SQLite
			assert.Less(t, time.Since(start), 20*time.Second)
			waitHeld(t, store) // the failure path reaches its write only after the cancel
			select {
			case err := <-store.done:
				t.Fatalf("the held outcome write finished before close returned (err=%v); the join did not time out", err)
			default:
			}

			release()
			var lateErr error
			select {
			case lateErr = <-store.done:
			case <-time.After(20 * time.Second):
				t.Fatal("the held outcome write never returned")
			}
			require.Error(t, lateErr, "a write after close must not reach the database")

			dbPath := filepath.Join(filepath.Dir(s.configPath), "arbitron.db")
			db, err := adaptsqlite.Open(dbPath)
			require.NoError(t, err)
			row, err := adaptsqlite.NewInteractiveTurnRepo(db).Get(context.Background(), s.id, turnID)
			require.NoError(t, err)
			assert.Equal(t, instance.TurnPending, row.Status, "the lost outcome leaves the accepted row pending, never a fabricated result")
			assert.Nil(t, row.Reply)
			assert.Empty(t, row.ErrorCode)
			require.NoError(t, db.Close())

			ds2, err := initStartedDomain(context.Background(), s.configPath)
			require.NoError(t, err)
			closeOnce(t, ds2)
			got, err := ds2.turnRepo.Get(context.Background(), s.id, turnID)
			require.NoError(t, err)
			assert.Equal(t, instance.TurnFailed, got.Status)
			assert.Equal(t, "TURN_INTERRUPTED", got.ErrorCode)
			assert.Nil(t, got.Reply, "recovery never invents the reply the lost write carried")
		})
	}
}

func waitHeld(t *testing.T, s *heldOutcomeStore) {
	t.Helper()
	select {
	case <-s.entered:
	case <-time.After(20 * time.Second):
		t.Fatal(errors.New("the outcome write was never reached"))
	}
}
