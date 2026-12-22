package flow

import (
	"context"
	"fmt"

	"go.starlark.net/starlark"
)

// prFetchKind is the step kind and the builtin name of pr_fetch.
const prFetchKind = "pr_fetch"

// prFetch puts the head of the pull request with the number pr in the item folder of the run, from the engine process: it fetches the head from the remote of the project
// with the hooks off and checks it out detached. The program of the pull request never runs, and no workflow command touches the remote.
// A run that is not pinned to a credential-free build host fetches only a pull request of the owner (admitPull).
// The call is a recorded step, so a replay returns the head of the first call and judges nothing again. The run must hold a trusted claim.
func (s *script) prFetch(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	pr, label, err := s.prFetchArgs(b, args, kwargs)
	if err != nil {
		return nil, err
	}

	return s.durable(prFetchKind, label, func(ctx context.Context, _ string) (stepResult, error) { return s.fetchPull(ctx, pr) })
}

// fetchPull checks who wrote the pull request, then fetches its head. A refused pull request is not fetched.
func (s *script) fetchPull(ctx context.Context, pr int) (stepResult, error) {
	admitted, refusal := s.admitPull(ctx, s.in.Item, pr)
	if refusal != nil {
		return stepResult{}, refusal.ofFetch(pr)
	}

	head, err := s.writes().FetchPull(ctx, s.in.Project, s.in.Item, admitted)
	if err != nil {
		return stepResult{}, fmt.Errorf("fetch the head of pull request %d: %w", pr, err)
	}

	return stepResult{Outputs: prFetchOutputs(head)}, nil
}

// prFetchArgs reads the number and the step name of a pr_fetch call. A number below 1 is refused before any fetch.
func (s *script) prFetchArgs(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (int, string, error) {
	var (
		pr    int
		label string
	)

	if err := unpack(b, args, kwargs, map[string]any{"pr": &pr, nameKeyword: &label}); err != nil {
		return 0, "", err
	}

	if pr < 1 {
		return 0, "", fmt.Errorf("`pr` is %d. Pass the number of a pull request, such as the pr of the preflight that reviewed it", pr)
	}

	return pr, label, nil
}
