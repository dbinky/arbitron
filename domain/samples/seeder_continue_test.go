package samples_test

import (
	"context"
	"errors"
	"testing"

	"github.com/arbitron/arbitron/domain/samples"
	"github.com/arbitron/arbitron/domain/workflow"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type cancelingSeedSource struct {
	*fakeSource
	cancel context.CancelFunc
	reads  []string
}

func (s *cancelingSeedSource) Read(ctx context.Context, name string) (*workflow.Workflow, map[string][]byte, error) {
	s.reads = append(s.reads, name)
	wf, files, err := s.fakeSource.Read(ctx, name)
	s.cancel()
	return wf, files, err
}

func TestSeed_FailedSampleDoesNotStopTheRest_Root(t *testing.T) {
	const first, second = "ARB-slice", "sample"
	ctx := context.Background()
	newFixture := func(t *testing.T) *seedFixture {
		t.Helper()
		f := newSeedFixture(t, true)
		f.source.names = []string{first, second}
		for _, name := range f.source.names {
			f.source.wf[name] = &workflow.Workflow{
				Name: name,
				Nodes: []workflow.Node{{
					ID: "start", Type: workflow.NodeTypeTransform, Entrypoint: true,
				}},
			}
		}
		return f
	}
	assertSecondSeeded := func(t *testing.T, f *seedFixture) {
		t.Helper()
		_, err := f.repo.Load(ctx, workflow.Shared(), second)
		assert.NoError(t, err, "the second sample should be loadable from the shared scope")
		assert.Equal(t, map[string]bool{second: true}, f.ledger.names, "the ledger should record only the second sample")
	}

	t.Run("taken name first", func(t *testing.T) {
		f := newFixture(t)
		require.NoError(t, f.registry.Register(ctx, workflow.RegistryEntry{
			ID: uuid.New(), Name: first, Scope: workflow.ScopePrivate, OwnerID: uuid.New(),
		}))

		err := f.s.Seed(ctx)
		assert.ErrorIs(t, err, workflow.ErrAlreadyExists)
		assertSecondSeeded(t, f)
	})

	t.Run("read failure first", func(t *testing.T) {
		f := newFixture(t)
		readErr := errors.New("first sample read failed")
		f.source.readErr = map[string]error{first: readErr}

		err := f.s.Seed(ctx)
		assert.ErrorIs(t, err, readErr)
		assertSecondSeeded(t, f)
	})

	t.Run("two failures", func(t *testing.T) {
		f := newFixture(t)
		firstErr := errors.New("first sample read failed")
		secondErr := errors.New("second sample read failed")
		f.source.readErr = map[string]error{first: firstErr, second: secondErr}

		err := f.s.Seed(ctx)
		assert.ErrorIs(t, err, firstErr)
		assert.ErrorIs(t, err, secondErr)
		assert.Empty(t, f.ledger.names)
	})

	t.Run("cancelled context", func(t *testing.T) {
		f := newFixture(t)
		seedCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		source := &cancelingSeedSource{fakeSource: f.source, cancel: cancel}
		seeder := samples.NewSeeder(source, f.repo, f.publications, f.ledger, f.owner, discardLogger())
		seeder.SetRevisionStamper(f.stamper)
		seeder.SetMutationCoordinator(f.locks)
		seeder.SetRegistry(f.registry)

		err := seeder.Seed(seedCtx)
		assert.ErrorIs(t, err, context.Canceled)
		assert.Equal(t, []string{first}, source.reads)
	})

	t.Run("listing failure", func(t *testing.T) {
		f := newFixture(t)
		listErr := errors.New("sample listing failed")
		f.source.listErr = listErr

		err := f.s.Seed(ctx)
		assert.ErrorIs(t, err, listErr)
		assert.Empty(t, f.events)
		assert.Empty(t, f.ledger.names)
	})
}
