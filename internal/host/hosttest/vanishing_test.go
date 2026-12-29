package hosttest_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/host/hosttest"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/proctest"
)

func TestVanishing_HoldsTheCommitAtTheFirstLookOnly(t *testing.T) {
	t.Parallel()

	h := hosttest.Vanishing(proctest.Always(model.CommandResult{Stdout: "inner"}), "/w/job")
	run := func(args ...string) model.CommandResult { return h.Run(t.Context(), args) }

	assert.Equal(t, "/w/job/tree/.git\x00", run("'find'", "'-H'", "/w").Stdout)
	assert.Contains(t, run("git", "for-each-ref", "refs/heads").Stdout, hosttest.VanishedCommit)
	assert.Empty(t, run("git", "for-each-ref", "refs/heads").Stdout)
	assert.Empty(t, run("git", "for-each-ref", "refs/stash").Stdout)
	assert.Empty(t, run("git", "worktree", "list").Stdout)
	assert.Equal(t, 1, run("git", "config", "--get-regexp", "url").ExitCode)
	assert.Equal(t, 4, run("git", "cat-file", "-e", "x").ExitCode)
	assert.Equal(t, "inner", run("hostname").Stdout)
}
