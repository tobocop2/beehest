package flow

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// roundWithPass runs the round item once and then pass 1 of a new round of it. The agents fail the first run when firstFails is set.
func roundWithPass(t *testing.T, h *storeCase, firstFails bool) (pass string) {
	t.Helper()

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

	return passID(testRoundBase, 1, 1)
}

// canceledUserOf cancels the run with SQL and returns who uses its worktree.
func canceledUserOf(t *testing.T, h *storeCase, id string) string {
	t.Helper()

	h.exec(t, "UPDATE %sworkflow_status SET status = 'CANCELLED' WHERE workflow_uuid = '"+id+"'")
	h.beside(t)

	user, err := userOf(h.client(t, testVersion).store(), &attempt{id: id, in: ItemInput{Item: testRound, Project: testProject}}, "owner")
	require.NoError(t, err)

	return user
}

func TestUserOf_ALaterPassOfARoundUsesTheWorktree(t *testing.T) {
	t.Parallel()

	onNoticeStores(t, func(t *testing.T, c *storeCase) {
		t.Helper()
		roundWithPass(t, c, false)

		assert.Equal(t, "a newer run of the item uses the worktree", canceledUserOf(t, c, testRoundRun))
	})
}

func TestUserOf_ACanceledPassWithNoLaterRunUsesNoOtherRun(t *testing.T) {
	t.Parallel()

	onNoticeStores(t, func(t *testing.T, c *storeCase) {
		t.Helper()
		pass := roundWithPass(t, c, false)

		assert.Empty(t, canceledUserOf(t, c, pass))
	})
}

func TestFailedRuns_LeavesOutARunOfARoundThatALaterPassFollows(t *testing.T) {
	t.Parallel()

	onNoticeStores(t, func(t *testing.T, h *storeCase) {
		t.Helper()
		roundWithPass(t, h, true)
		h.beside(t)

		failed, unreadable, err := h.client(t, testVersion).FailedRuns(FailedFilter{})

		require.NoError(t, err)
		assert.Empty(t, unreadable)
		assert.Empty(t, failedIDs(failed))
	})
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
