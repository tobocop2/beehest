package flow

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// roundWithPass runs the round item once and then pass 1 of a new round of it. The agents fail the first run when firstFails is set.
func roundWithPass(t *testing.T, firstFails bool) (h *harness, pass string) {
	t.Helper()

	h = roundOfNoRepository(t)
	h.flowIs(t, defaultFlow)
	engine := h.engine(t)

	if firstFails {
		h.agents.err = errFake
	}

	_, err := engine.Run(testRound, testProject)
	require.Equal(t, firstFails, err != nil, "the first run: %v", err)

	h.agents.err = nil

	// The pass only has to exist, so its file has no step.
	in, err := pinnedInput(moduleChecker(t), testRound, testProject, writeFlow(t, "def main(item):\n    pass\n"), modeOff())
	require.NoError(t, err)
	require.NoError(t, engine.runPass(in, 1))

	return h, passID(testRoundBase, 1, 1)
}

// canceledUserOf cancels the run with SQL and returns who uses its worktree.
func canceledUserOf(t *testing.T, h *harness, id string) string {
	t.Helper()

	storeExec(t, h, "UPDATE workflow_status SET status = 'CANCELLED' WHERE workflow_uuid = '"+id+"'")

	user, err := userOf(h.client(t, testVersion).store(), &attempt{id: id, in: ItemInput{Item: testRound, Project: testProject}}, "owner")
	require.NoError(t, err)

	return user
}

func TestUserOf_ALaterPassOfARoundUsesTheWorktree(t *testing.T) {
	t.Parallel()

	h, _ := roundWithPass(t, false)

	assert.Equal(t, "a newer run of the item uses the worktree", canceledUserOf(t, h, testRoundRun))
}

func TestUserOf_ACanceledPassWithNoLaterRunUsesNoOtherRun(t *testing.T) {
	t.Parallel()

	h, pass := roundWithPass(t, false)

	assert.Empty(t, canceledUserOf(t, h, pass))
}

func TestFailedRuns_LeavesOutARunOfARoundThatALaterPassFollows(t *testing.T) {
	t.Parallel()

	h, _ := roundWithPass(t, true)

	failed, unreadable, err := h.client(t, testVersion).FailedRuns(FailedFilter{})

	require.NoError(t, err)
	assert.Empty(t, unreadable)
	assert.Empty(t, failedIDs(failed))
}

func TestUserOf_AnItemWithNoRunUsesNoOtherRun(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.engine(t)

	user, err := userOf(h.client(t, testVersion).store(), &attempt{id: "item-99-r1", in: ItemInput{Item: "99", Project: testProject}}, "owner")

	require.NoError(t, err)
	assert.Empty(t, user)
}

func TestIsRoundRun_OnlyARunOfARoundItem(t *testing.T) {
	t.Parallel()

	assert.True(t, IsRoundRun(testRoundRun))
	assert.False(t, IsRoundRun(testRun))
	assert.False(t, IsRoundRun(""))
}
