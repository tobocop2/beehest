package flow

import (
	"context"
	"fmt"

	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"

	"github.com/tobocop2/beehest/internal/workflow"
)

// The step kind and the keywords of pr_checks, and the result fields that only it has.
const (
	prChecksKind   = "pr_checks"
	requireKeyword = "require"
	headField      = "head"
	totalField     = "total"
	passedField    = "passed"
	failedField    = "failed"
	pendingField   = "pending"
	skippedField   = "skipped"
	missingField   = "missing"
	checksField    = "checks"
)

// checksCall is a pr_checks call after its arguments passed the checks.
type checksCall struct {
	require []string
	label   string
	pr      int
}

// checksArguments unpacks the keywords of a pr_checks call and refuses a negative pull request number.
func checksArguments(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (checksCall, error) {
	var (
		call    checksCall
		require starlark.Value
	)

	if err := unpack(b, args, kwargs, map[string]any{prKeyword: &call.pr, requireKeyword: &require, nameKeyword: &call.label}); err != nil {
		return checksCall{}, err
	}

	if call.pr < 0 {
		return checksCall{}, fmt.Errorf("pr_checks: pr is %d. Give the number of a pull request, or leave pr out to read the pull request of the item", call.pr)
	}

	var err error
	if call.require, err = workflow.Words(requireKeyword, require); err != nil {
		return checksCall{}, err
	}

	return call, nil
}

// prChecks reads the checks and the commit statuses of the head of the pull request of the item, or of the pull request pr, and folds them to one state.
// The call never waits: a workflow that waits for the CI reads again after a sleep. An item with no pull request is an error, so a wait loop never spins on a run that opened none.
// The read is a recorded step, so a replay returns the first answer, and a failed read ends the run.
func (s *script) prChecks(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	call, err := checksArguments(b, args, kwargs)
	if err != nil {
		return nil, err
	}

	fields, err := s.durableFields(prChecksKind, call.label, nil, func(ctx context.Context, _ string) (stepResult, error) {
		return s.readChecks(ctx, call)
	})
	if err != nil {
		return nil, err
	}

	rows, err := structRows(fields[checksField])
	if err != nil {
		return nil, err
	}

	fields[checksField] = rows

	return starlarkstruct.FromStringDict(starlarkstruct.Default, fields), nil
}

// readChecks reads the checks of the call from the forge and folds them. An item with no pull request is an error.
func (s *script) readChecks(ctx context.Context, call checksCall) (stepResult, error) {
	got, err := s.e.deps.Forge.Checks(ctx, s.in.Project, s.in.Item, call.pr)
	if err != nil {
		return stepResult{}, fmt.Errorf("read the checks of the pull request of item %s: %w", s.in.Item, err)
	}

	if got.Number == 0 {
		return stepResult{}, fmt.Errorf("pr_checks: item %s has no pull request. Open the pull request first, or give pr", s.in.Item)
	}

	got.SkippedPass = s.Project().AllowNoChecks()

	return stepResult{Outputs: prChecksOutputs(got, foldChecks(got, call.require, s.e.withholdForeign(ctx, s.in, got.Foreign)))}, nil
}

// structRows turns the rows of the checks, which the record holds as dicts, into structs, so a workflow reads a row as c.state and c.engine.
func structRows(rows starlark.Value) (*starlark.List, error) {
	list, ok := rows.(*starlark.List)
	if !ok {
		return nil, fmt.Errorf("pr_checks: the checks are a %s, not a list", rows.Type())
	}

	out := make([]starlark.Value, list.Len())

	for i := range out {
		row, ok := list.Index(i).(*starlark.Dict)
		if !ok {
			return nil, fmt.Errorf("pr_checks: a check is a %s, not a dict", list.Index(i).Type())
		}

		out[i] = structOfDict(row)
	}

	return starlark.NewList(out), nil
}

// structOfDict makes a struct from a dict with text keys.
func structOfDict(row *starlark.Dict) *starlarkstruct.Struct {
	dict := starlark.StringDict{}

	for _, item := range row.Items() {
		key, _ := starlark.AsString(item[0])
		dict[key] = item[1]
	}

	return starlarkstruct.FromStringDict(starlarkstruct.Default, dict)
}
