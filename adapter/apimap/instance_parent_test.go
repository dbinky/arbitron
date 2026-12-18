package apimap

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arbitron/arbitron/domain/instance"
)

type fakeInstanceGetter struct {
	calls  int
	gotCtx context.Context
	get    func(ctx context.Context, id uuid.UUID) (*instance.Instance, error)
}

func (f *fakeInstanceGetter) GetInstance(ctx context.Context, id uuid.UUID) (*instance.Instance, error) {
	f.calls++
	f.gotCtx = ctx
	return f.get(ctx, id)
}

func TestVisibleParentID(t *testing.T) {
	t.Run("root run does not call the getter", func(t *testing.T) {
		getter := &fakeInstanceGetter{get: func(context.Context, uuid.UUID) (*instance.Instance, error) {
			t.Fatal("a root run must not look up a parent")
			return nil, nil
		}}
		got, err := VisibleParentID(context.Background(), getter, &instance.Instance{})
		require.NoError(t, err)
		assert.Nil(t, got)
		assert.Zero(t, getter.calls)
	})

	t.Run("visible parent returns its id", func(t *testing.T) {
		parent := uuid.New()
		getter := &fakeInstanceGetter{get: func(_ context.Context, id uuid.UUID) (*instance.Instance, error) {
			require.Equal(t, parent, id)
			return &instance.Instance{ID: id}, nil
		}}
		got, err := VisibleParentID(context.Background(), getter, &instance.Instance{ParentInstanceID: &parent})
		require.NoError(t, err)
		require.NotNil(t, got)
		assert.Equal(t, parent.String(), *got)
	})

	t.Run("missing parent is hidden as a root", func(t *testing.T) {
		parent := uuid.New()
		getter := &fakeInstanceGetter{get: func(context.Context, uuid.UUID) (*instance.Instance, error) {
			return nil, fmt.Errorf("instance %s: %w", parent, instance.ErrNotFound)
		}}
		got, err := VisibleParentID(context.Background(), getter, &instance.Instance{ParentInstanceID: &parent})
		require.NoError(t, err)
		assert.Nil(t, got)
	})

	t.Run("other lookup error is ErrParentLookup", func(t *testing.T) {
		parent := uuid.New()
		cause := errors.New("storage unavailable")
		getter := &fakeInstanceGetter{get: func(context.Context, uuid.UUID) (*instance.Instance, error) {
			return nil, cause
		}}
		got, err := VisibleParentID(context.Background(), getter, &instance.Instance{ParentInstanceID: &parent})
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrParentLookup)
		assert.ErrorIs(t, err, cause)
		assert.Nil(t, got)
	})

	t.Run("getter receives the caller context unchanged", func(t *testing.T) {
		parent := uuid.New()
		type ctxKey struct{}
		ctx := context.WithValue(context.Background(), ctxKey{}, "request")
		getter := &fakeInstanceGetter{get: func(_ context.Context, id uuid.UUID) (*instance.Instance, error) {
			return &instance.Instance{ID: id}, nil
		}}
		_, err := VisibleParentID(ctx, getter, &instance.Instance{ParentInstanceID: &parent})
		require.NoError(t, err)
		assert.Same(t, ctx, getter.gotCtx)
		assert.Equal(t, "request", getter.gotCtx.Value(ctxKey{}))
	})
}

func TestVisibleParentID_Edges(t *testing.T) {
	t.Run("no parent instance without an error is ErrParentLookup", func(t *testing.T) {
		parent := uuid.New()
		getter := &fakeInstanceGetter{get: func(context.Context, uuid.UUID) (*instance.Instance, error) {
			return nil, nil
		}}
		got, err := VisibleParentID(context.Background(), getter, &instance.Instance{ParentInstanceID: &parent})
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrParentLookup)
		assert.Nil(t, got)
	})

	t.Run("not-found wrapping another cause is still hidden", func(t *testing.T) {
		parent := uuid.New()
		cause := errors.New("authorization scope refreshed")
		getter := &fakeInstanceGetter{get: func(context.Context, uuid.UUID) (*instance.Instance, error) {
			return nil, fmt.Errorf("%w: %w", instance.ErrNotFound, cause)
		}}
		got, err := VisibleParentID(context.Background(), getter, &instance.Instance{ParentInstanceID: &parent})
		require.NoError(t, err)
		assert.Nil(t, got)
	})
}

// TestInstanceProjectionNeverCarriesStoredParent keeps the authorization step
// impossible to bypass: the general projection must not copy the stored parent
// link. Only the detail handlers may set it, after VisibleParentID has checked
// that the caller may view that parent.
func TestInstanceProjectionNeverCarriesStoredParent(t *testing.T) {
	parent := uuid.New()
	inst := &instance.Instance{ID: uuid.New(), ParentInstanceID: &parent}
	assert.Nil(t, Instance(inst).ParentInstanceID)
}
