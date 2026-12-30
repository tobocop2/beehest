package flow

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"

	"github.com/tobocop2/beehest/internal/model"
)

// heldField is the field of the record of remote_branch that says whether the next run starts with the commits.
const heldField = "held"

// remoteBranchKind is the step kind and the builtin name of the read of the branch of an item on the remote.
const remoteBranchKind = "remote_branch"

// remoteBranchPatch marks a run that reads the branch of an item. A run that passed the call with no read keeps no read, and one run can read twice.
const remoteBranchPatch = "remote-branch"

// remoteBranch reads whether the remote holds the branch of the item, and whether the next run of the item starts with the commits of that branch.
// The read is a recorded step.
func (s *script) remoteBranch(b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	var id, label string

	if err := unpack(b, args, kwargs, map[string]any{idKeyword: &id, nameKeyword: &label}); err != nil {
		return nil, err
	}

	item, err := s.itemOf(id)
	if err != nil {
		return nil, err
	}

	return s.branchStep(item, label)
}

// branchStep reads the branch of the item in a recorded step, in a run that reads it.
func (s *script) branchStep(item, label string) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	patched, err := dbos.Patch(s.ctx, remoteBranchPatch)
	if err != nil || !patched {
		value, valueErr := remoteBranchValue(model.RemoteBranch{Branch: model.ItemBranch(item)})

		// The workflow library names the patch in its error.
		return value, errors.Join(err, valueErr)
	}

	return s.durable(remoteBranchKind, label, func(ctx context.Context, _ string) (stepResult, error) {
		return s.readRemoteBranch(ctx, item)
	})
}

// remoteBranchValue is the value of a read that no step records.
func remoteBranchValue(read model.RemoteBranch) (starlark.Value, error) { //nolint:ireturn // the builtin contract of starlark-go
	values, err := fields(remoteBranchOutputs(read))

	return starlarkstruct.FromStringDict(starlarkstruct.Default, values), err
}

// readRemoteBranch is the step of remoteBranch. A remote that cannot be read is no stop of the item: the result says that the branch is unread.
// An end of the run is an error.
func (s *script) readRemoteBranch(ctx context.Context, item string) (stepResult, error) {
	read := model.RemoteBranch{Branch: model.ItemBranch(item)}

	bounded, cancel := ReleaseDeps{Clock: s.e.deps.Clock}.limit(ctx)
	defer cancel()

	if err := s.fillBranch(bounded, item, &read); err != nil {
		if ctx.Err() != nil {
			return stepResult{}, fmt.Errorf("read the branch of item %s on the remote: %w", item, err)
		}

		s.e.logger.WarnContext(ctx, "cannot read the branch of the item on the remote; the run goes on, and the push at the end refuses a branch that holds other commits",
			"item", item, "error", err)

		read = model.RemoteBranch{Branch: read.Branch, Unread: true}
	}

	return stepResult{Outputs: remoteBranchOutputs(read)}, nil
}

// fillBranch reads the branches of the remote once. Only a branch of the item that is there needs the clone of the project.
func (s *script) fillBranch(ctx context.Context, item string, read *model.RemoteBranch) error {
	heads, err := s.e.deps.Trees.RemoteHeads(ctx, s.in.Project)
	if err != nil {
		return err //nolint:wrapcheck // the caller logs or wraps the read
	}

	if read.SHA, read.Found = branchTip(heads, read.Branch); !read.Found {
		return nil
	}

	base, err := s.baseOf(item)
	if err != nil {
		return err
	}

	held, err := s.e.deps.Trees.Holds(ctx, s.in.Project, item, base, read.SHA)
	read.Held = held

	return err //nolint:wrapcheck // the caller logs or wraps the read
}

// baseOf is the base of the next run of the item: the base of this run for its own item, else the base of the last run of the item, and none with no run.
func (s *script) baseOf(item string) (string, error) {
	if item == s.in.Item {
		return s.in.Base, nil
	}

	last, found, err := latestRun(s.e.store(), item)
	if err != nil {
		return "", err
	}

	next, err := ItemInput{}.withBaseOf(last, found)

	return next.Base, err //nolint:wrapcheck // withBaseOf returns the error of the stored input, which names it
}

// branchTip finds the commit of the branch in the lines of git ls-remote --heads.
func branchTip(heads, branch string) (string, bool) {
	for line := range strings.Lines(heads) {
		sha, ref, found := strings.Cut(strings.TrimSpace(line), "\t")
		if found && ref == "refs/heads/"+branch {
			return sha, true
		}
	}

	return "", false
}
