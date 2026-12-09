package workflow

import (
	"context"
	"encoding/json"
	"fmt"
)

// ManifestRepository captures stored manifest bytes, including number lexemes,
// under the repository's ordinary read settlement and mutation locks.
type ManifestRepository interface {
	LoadManifest(context.Context, Scope, string) ([]byte, error)
}

// ReadManifest applies the same authorization, scope resolution and identity
// allocation as Load/LoadExact, while capturing the exact bytes of that load.
// It does not change the numeric types in the returned executable workflow.
func (s *Service) ReadManifest(ctx context.Context, name string, scope *Scope) (*Workflow, []byte, error) {
	repo := &manifestCapture{Repository: s.repo}
	var wf *Workflow
	var err error
	if scope == nil {
		wf, err = s.load(ctx, name, repo)
	} else {
		wf, err = s.loadExact(ctx, *scope, name, repo)
	}
	if err != nil {
		return nil, nil, err
	}
	return wf, repo.data, nil
}

// Only Load is decorated: the existing visibility resolver still owns the
// private/shared fallback policy, and every other repository operation is shared.
type manifestCapture struct {
	Repository
	data []byte
}

func (r *manifestCapture) Load(ctx context.Context, scope Scope, name string) (*Workflow, error) {
	source, ok := r.Repository.(ManifestRepository)
	if !ok {
		return nil, ErrScopedReadUnavailable
	}
	data, err := source.LoadManifest(ctx, scope, name)
	if err != nil {
		return nil, err
	}
	var wf Workflow
	if err := json.Unmarshal(data, &wf); err != nil {
		return nil, fmt.Errorf("parsing workflow %q: %w", name, err)
	}
	r.data = data
	return &wf, nil
}
