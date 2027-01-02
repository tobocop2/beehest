package flow

import (
	"context"
	"fmt"
	"slices"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/workflow"
)

const (
	// baseFetchKind is the step kind and the builtin name of the fetch of a base.
	baseFetchKind = "base_fetch"
	// baseFetchPatch marks a run that fetches the base that the call names. A run that passed the call with no fetch keeps none, and one run can call twice.
	baseFetchPatch = "base-fetch"
	// fetchedField is the result field of base_fetch.
	fetchedField = "fetched"
)

// baseFetch fetches a base branch into the worktree of the item in a recorded step, so the steps after it read that base as the remote holds it.
// A file that an agent brings in from the base unchanged is then no change of the agent.
func (s *script) baseFetch(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	var base, label string

	if err := unpack(b, args, kwargs, map[string]any{baseKeyword: &base, nameKeyword: &label}); err != nil {
		return nil, err
	}

	if err := workflow.NotEmpty(baseKeyword, base); err != nil {
		return nil, fmt.Errorf("%s: %w", b.Name(), err)
	}

	value, err := s.baseFetchStep(base, label)
	if err != nil {
		return nil, err
	}

	s.fetchedBases = append(s.fetchedBases, base)

	return value, nil
}

// baseFetchStep fetches the base in a recorded step, in a run that fetches it.
func (s *script) baseFetchStep(base, label string) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	patched, err := dbos.Patch(s.ctx, baseFetchPatch)
	if err != nil || !patched {
		return starlarkstruct.FromStringDict(starlarkstruct.Default, starlark.StringDict{fetchedField: starlark.False}), err //nolint:wrapcheck // the workflow library names the patch in its error
	}

	return s.durable(baseFetchKind, label, func(ctx context.Context, _ string) (stepResult, error) {
		return s.fetchBase(ctx, base)
	})
}

// fetchBase is the step of baseFetch. It makes the worktree of the item when it has none, which fetches the base of the item.
func (s *script) fetchBase(ctx context.Context, base string) (stepResult, error) {
	own := s.ownBase()
	if model.IsRoundItem(s.in.Item) && base != own {
		return stepResult{}, fmt.Errorf("the round item %s reads only the base of its round. Use base = %q", s.in.Item, own)
	}

	if _, err := s.tree(ctx); err != nil {
		return stepResult{}, fmt.Errorf("find the folder of item %s: %w", s.in.Item, err)
	}

	if base == own {
		return stepResult{Outputs: baseFetchOutputs(false)}, nil
	}

	return stepResult{Outputs: baseFetchOutputs(true)}, s.e.deps.Trees.Refresh(ctx, s.in.Project, s.in.Item, base)
}

// ownBase is the base of the item: the base of its round, else the base that the run names, else the base branch of the project.
func (s *script) ownBase() string {
	if base, round := model.RoundBase(s.in.Item); round {
		return base
	}

	if s.in.Base != "" {
		return s.in.Base
	}

	return s.Project().BaseBranch
}

// committed returns the committedPaths of the run: a path that came with the base of the item, or with a base that the run fetched, is no change of the item.
func (s *script) committed() committedPaths {
	bases := slices.Compact(slices.Sorted(slices.Values(append([]string{s.ownBase()}, s.fetchedBases...))))

	return func(ctx context.Context, start, head string) ([]string, error) {
		return s.e.deps.Trees.Committed(ctx, s.in.Project, s.in.Item, bases, start, head)
	}
}
