package flow

import (
	"context"
	"errors"
	"fmt"

	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"

	"github.com/tobocop2/beehest/internal/landing"
	"github.com/tobocop2/beehest/internal/workflow"
)

// baseTipKind is the step kind and the builtin name of base_tip.
const baseTipKind = "base_tip"

var (
	errNoBaseTipReader = &absentError{message: "this build cannot read the tip of a base. Use a build that sets a batch host", step: "read the tip of a base"}
	errEmptyTip        = errors.New("the forge gave no commit")
)

// baseTip reads the tip commit of the base on the forge and the tree of that commit, after it fetches the branches of the remote into the worktree of the item.
// It judges each member of a batch before that fetch and lists the refused ones, because the library builds the branches of the members in this worktree.
// The read is a recorded step, so a replay returns the first read and the first judgement. A read that fails ends the step, and a tip with no commit is a failed read.
func (s *script) baseTip(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	base, members, label, err := baseTipArgs(b, args, kwargs)
	if err != nil {
		return nil, err
	}

	if s.e.deps.Batch == nil {
		return nil, errNoBaseTipReader
	}

	outputs, err := s.durableOutputs(baseTipKind, label, nil, func(ctx context.Context, _ string) (stepResult, error) { return s.readBaseTip(ctx, base, members) })
	if err != nil {
		return nil, err
	}

	return baseTipResult(outputs)
}

// baseTipArgs reads the base, the members and the step name of a base_tip call.
func baseTipArgs(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (base string, members []string, label string, err error) {
	var given starlark.Value

	if err = unpack(b, args, kwargs, map[string]any{baseKeyword: &base, membersKeyword: &given, nameKeyword: &label}); err != nil {
		return "", nil, "", err
	}

	if members, err = batchMembers(given); err != nil {
		return "", nil, "", fmt.Errorf("%s: %w", b.Name(), err)
	}

	return base, members, label, nil
}

// batchMembers reads the members keyword of base_tip: a list of item ids, which is empty for a run that folds no pull request.
func batchMembers(given starlark.Value) ([]string, error) {
	members, err := workflow.TipMembers(given)
	if err != nil {
		return nil, err
	}

	for _, member := range members {
		if err := checkItemID(member); err != nil {
			return nil, err
		}
	}

	return members, nil
}

// baseTipResult is the result of base_tip from the outputs of its step: a first run and a replay decode the same way.
func baseTipResult(outputs map[string]any) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	var tip struct {
		Commit  string            `json:"commit"`
		Tree    string            `json:"tree"`
		Refused []landing.Outcome `json:"refused"`
	}

	if err := readRecord(baseTipKind, outputs, &tip); err != nil {
		return nil, err
	}

	return starlarkstruct.FromStringDict(starlarkstruct.Default, starlark.StringDict{
		commitField: starlark.String(tip.Commit), treeName: starlark.String(tip.Tree), refusedField: outcomes(tip.Refused),
	}), nil
}

// readBaseTip makes the worktree of the item when it has none, judges the members, then reads the tip of the base into it. A tip with no commit is a failed read.
// The git commands of the batch library run in that worktree, so the library reads the tip before its first git command.
func (s *script) readBaseTip(ctx context.Context, base string, members []string) (stepResult, error) {
	if _, err := s.tree(ctx); err != nil {
		return stepResult{}, fmt.Errorf("find the folder of item %s: %w", s.in.Item, err)
	}

	refused := s.refusedMembers(ctx, members)

	tip, err := s.e.deps.Batch.Tip(ctx, s.in.Project, s.in.Item, base)
	if err == nil && tip.Commit == "" {
		err = errEmptyTip
	}

	if err != nil {
		return stepResult{}, fmt.Errorf("read the tip of %s: %w", base, err)
	}

	return stepResult{Outputs: baseTipOutputs(tip.Commit, tip.Tree, refused)}, nil
}
