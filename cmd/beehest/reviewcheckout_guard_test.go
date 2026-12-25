package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/gitexec"
	"github.com/tobocop2/beehest/internal/proc/gitexec/gitexectest"
	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
)

const writeBitsOfAMode = 0o222

func TestSandboxPlan_TheCheckoutOfAReviewDeniesWriteOfTheRefsOfItsLane(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t)

	for _, item := range []string{"7", roundItem} {
		t.Run(model.SafeName(item), func(t *testing.T) {
			t.Parallel()

			_, err := lanesOf(rig.trees).Ensure(t.Context(), "p", item, "", "")
			require.NoError(t, err)

			common := filepath.Join(worktree.LaneOf(rig.clone(), item), ".git")

			r := newSandboxRig(t)
			r.f.agents.trees = rig.trees
			r.f.agents.repos = gitexec.NewRepositories(filepath.Dir(rig.clone()), gitexectest.Guard())
			req := request()
			req.Item, req.NoEdits, req.Sandbox = item, true, &model.Sandbox{}

			_, err = r.f.agents.Run(t.Context(), req)
			require.NoError(t, err)

			plan := r.f.spec.Sandbox
			require.NotNil(t, plan)
			assert.Contains(t, plan.GitDirs, common, "control: the shell of the checkout reads the git folder of the lane")
			assert.Contains(t, plan.DenyWrite, filepath.Join(common, "refs"), "a ref of the lane cannot move from the checkout of the review")
			assert.Contains(t, plan.DenyWrite, filepath.Join(common, "packed-refs"), "a packed ref of the lane cannot move either")

			edits := request()
			edits.Item, edits.Sandbox = item, &model.Sandbox{}

			_, err = r.f.agents.Run(t.Context(), edits)
			require.NoError(t, err)
			assert.NotContains(t, r.f.spec.Sandbox.DenyWrite, filepath.Join(common, "refs"), "control: a step with edits moves the branch of its item")
		})
	}
}

func TestWorktrees_ReviewCheckoutOfAStepWithNoSandboxHasNoWriteBitAndTheResultSaysSo(t *testing.T) {
	t.Parallel()

	r := newSandboxRig(t)

	var dir string

	var modes []os.FileMode

	inner := r.f.agents.run
	r.f.agents.run = func(ctx context.Context, spec agent.Spec) agent.Result {
		dir, modes = spec.Dir, nil

		for _, path := range []string{spec.Dir, filepath.Join(spec.Dir, ".git")} {
			info, err := os.Stat(path)
			require.NoError(t, err)

			modes = append(modes, info.Mode().Perm())
		}

		return inner(ctx, spec)
	}

	plain := request()
	plain.NoEdits = true

	result, err := r.f.agents.Run(t.Context(), plain)
	require.NoError(t, err)

	require.Len(t, modes, 2)

	for _, mode := range modes {
		assert.Zero(t, mode&writeBitsOfAMode, "the checkout of a step with no sandbox has no write bit")
	}

	assert.Contains(t, result.Note, "no sandbox", "the result warns that isolation needs the sandbox")
	assert.Contains(t, result.Note, "Isolation needs the sandbox")
	assert.NoDirExists(t, dir, "a read-only checkout is discarded when the step ends")

	boxed := request()
	boxed.NoEdits, boxed.Sandbox = true, &model.Sandbox{}

	result, err = r.f.agents.Run(t.Context(), boxed)
	require.NoError(t, err)

	for _, mode := range modes {
		assert.NotZero(t, mode&writeBitsOfAMode, "control: the plan of the sandbox denies the write, so the mode stays")
	}

	assert.NotContains(t, result.Note, "no sandbox", "control: a sandboxed step has no warning")
}

func TestWorktrees_ReviewCheckoutDiscardsTheCheckoutThatAKilledRunLeft(t *testing.T) {
	t.Parallel()

	r := newSandboxRig(t)
	req := request()
	req.NoEdits, req.Sandbox = true, &model.Sandbox{}

	folder, err := reviewsOf(r.f.agents).Folder(reviewCheckoutOf(req))
	require.NoError(t, err)

	stale := filepath.Join(folder, "work", "stale.txt")
	require.NoError(t, os.MkdirAll(filepath.Dir(stale), 0o700))
	require.NoError(t, os.WriteFile(stale, []byte("left by a killed run"), 0o600))

	var seen bool

	inner := r.f.agents.run
	r.f.agents.run = func(ctx context.Context, spec agent.Spec) agent.Result {
		_, statErr := os.Stat(filepath.Join(spec.Dir, "stale.txt"))
		seen = statErr == nil

		return inner(ctx, spec)
	}

	_, err = r.f.agents.Run(t.Context(), req)

	require.NoError(t, err, "a checkout at the path of the step does not stop the next run of the step")
	assert.False(t, seen, "the next run starts in a fresh checkout")
}
