package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/host/program"
	"github.com/tobocop2/beehest/internal/model"
)

func TestProjectGate_RefusesAnItemWithNoWorktree(t *testing.T) {
	t.Parallel()

	calls := &gateCalls{}
	gate := projectGate{projects: localProject(), programs: program.Programs{Trees: treeAt(""), Local: gateRunner(calls, model.CommandResult{Stdout: "abc"}, model.CommandResult{})}}

	_, err := gate.Run(t.Context(), "p", "1", "", flow.GateJob{})

	require.ErrorIs(t, err, errNoGateFolder)
	assert.Empty(t, calls.binaries, "the gate never runs in the folder of the beehest process")
}

// goneTree is a worktree that someone removed: Path finds no folder.
type goneTree struct{}

func (goneTree) Path(context.Context, string, string) (string, error) { return "", nil }

func (goneTree) Holds(context.Context, string, string, string, string) (model.BranchPlace, error) {
	return model.BranchPlace{}, nil
}

func (goneTree) Ensure(context.Context, string, string, string, string) (string, error) {
	return "", nil
}
