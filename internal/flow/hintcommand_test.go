package flow

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/proc/gitexec/worktree"
)

// Another process changed a child during the resume: the command that goes on is the resume of the run above it.
func TestHints_AChangedChildNamesTheResumeOfTheRunAboveIt(t *testing.T) {
	t.Parallel()

	rig := newHalfRig(t, newAgentRig(t), map[string]int{"21": 1})
	rig.start(t, halfShapes()["one item"].flow)

	child, err := rig.client.row(childOne)
	require.NoError(t, err)

	err = rig.client.changedRun(child)

	require.ErrorIs(t, err, ErrWrongState)
	require.ErrorContains(t, err, "another process changed "+childOne+" during the resume, and it is now failed. Run beehest resume "+testItem+" to continue it from its last finished step")
}

func TestAdvice_AMissingCommitNamesTheProjectOfTheRun(t *testing.T) {
	t.Parallel()

	engine, _ := waitedJob(t, newHarness(t))
	missing := &worktree.MissingCommitError{Item: testItem, At: "c0ffee", Err: errFake}

	engine.adviseMissingCommit(missing, testRun)

	require.ErrorContains(t, missing, "Start the item again: beehest cancel "+testItem+", then beehest run "+testItem+" "+testProject)
}

func TestClient_RunCommandNamesTheProjectOfTheRun(t *testing.T) {
	t.Parallel()

	rig := newHalfRig(t, newAgentRig(t), map[string]int{"21": 1})
	rig.start(t, halfShapes()["one item"].flow)

	want := "beehest run " + testItem + " " + testProject

	require.Equal(t, want, rig.client.RunCommand(testItem))
	require.Equal(t, want, rig.client.RunCommand(testRun))
	require.Equal(t, "beehest run 99", rig.client.RunCommand("99"), "an item with no run has no project")
}
