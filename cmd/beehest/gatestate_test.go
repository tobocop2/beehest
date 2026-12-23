package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	igate "github.com/tobocop2/beehest/internal/gate"
	"github.com/tobocop2/beehest/internal/host/program"
	"github.com/tobocop2/beehest/internal/model"
)

func TestProjectGate_StateReadsTheHeadTheTreeAndTheChangesOfTheWorktreeOfTheItem(t *testing.T) {
	t.Parallel()

	calls := &gateCalls{status: " M README\n"}
	gate := projectGate{projects: localProject(), programs: program.Programs{Trees: treeAt("/tree"), Local: gateRunner(calls, model.CommandResult{Stdout: "abc123\n"}, model.CommandResult{})}}

	dir, state, err := gateWithState{gate}.State(t.Context(), "p", "1")

	require.NoError(t, err)
	assert.Equal(t, "/tree", dir)
	assert.Equal(t, igate.State{Head: "abc123", Tree: "tree-of-abc123", Changes: "M README"}, state, "a worktree with a change is not clean")
	assert.Equal(t, []string{"/tree", "/tree"}, calls.dirs, "both reads run in the worktree of the item")
}

func TestProjectGate_StateFailsWhenTheItemHasNoWorktreeOrTheReadFails(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		trees program.Trees
		head  model.CommandResult
		want  string
	}{
		"no_folder":  {goneTree{}, model.CommandResult{Stdout: "abc123\n"}, "has no worktree, so the gate cannot read the commit its program judges"},
		"find_fails": {treeFails{}, model.CommandResult{Stdout: "abc123\n"}, "find the folder of item 1"},
		"git_fails":  {treeAt("/tree"), model.CommandResult{ExitCode: 128, Stderr: "not a repository"}, "not a repository"},
	}

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			gate := projectGate{projects: localProject(), programs: program.Programs{Trees: c.trees, Local: gateRunner(&gateCalls{}, c.head, model.CommandResult{})}}

			_, _, err := gateWithState{gate}.State(t.Context(), "p", "1")

			require.ErrorContains(t, err, c.want)
		})
	}
}
