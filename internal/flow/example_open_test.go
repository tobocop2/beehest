package flow

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

// The example opens the draft pull request of the item right after the implement step, before the gate and the first review.
func TestExample_TheDraftPullRequestIsOpenedOnceAfterTheImplementStepWithTheClosingLineAndTheBase(t *testing.T) {
	t.Parallel()

	rig, file := exampleRig(t, func(int) string { return "approve" })

	_, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	require.Len(t, rig.h.forge.opened, 1)
	assert.Contains(t, rig.h.forge.opened[0], "|a body\n\nCloses #12|integration|")
}

// stackedRig is the example rig of a trunk round for an item whose parent bb-4 has a pull request in the state parentState.
func stackedRig(t *testing.T, parentState string) (*agentRig, string) {
	t.Helper()

	rig, file := exampleRig(t, func(int) string { return "approve" })
	rig.h.reader = &fakeReader{parents: map[string]string{testItem: "bb-4"}}
	rig.h.forge.historyOf = map[string][]model.PriorPull{"bb-4": {{Number: 3, State: parentState, Branch: "bb-4", Base: "main"}}}
	setRoundOf(&rig.project, "base", "main")
	rig.baseAt(t, "main")

	return rig, file
}

func TestExample_AChildOfAnOpenParentInATrunkRoundClosesItsIssueOnTheBranchOfTheParent(t *testing.T) {
	t.Parallel()

	rig, file := stackedRig(t, "OPEN")

	result, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	require.Len(t, rig.h.forge.opened, 1)
	assert.Contains(t, rig.h.forge.opened[0], "|a body\n\nCloses #12|main|bb-4", "the draft opens with the line of a full fix on the branch of its parent too, and the review sets the line later")
	assert.Equal(t, []int{12}, childOf(t, result).Closes, "the audit of the merge expects the issues that the body lists")
}

func TestExample_AChildWhoseParentMergedClosesTheIssueIntoTheTrunk(t *testing.T) {
	t.Parallel()

	rig, file := stackedRig(t, "MERGED")

	result, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	require.Len(t, rig.h.forge.opened, 1)
	assert.Contains(t, rig.h.forge.opened[0], "|a body\n\nCloses #12|main|bb-4")
	assert.Equal(t, []int{12}, childOf(t, result).Closes)
}

func TestExample_AnOpenPullRequestOfTheParentStacksTheChildAlsoAfterAnEarlierOneMerged(t *testing.T) {
	t.Parallel()

	rig, file := stackedRig(t, "MERGED")
	rig.h.forge.historyOf["bb-4"] = append(rig.h.forge.historyOf["bb-4"], model.PriorPull{Number: 5, State: "OPEN", Branch: "bb-4", Base: "main"})

	result, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	require.Len(t, rig.h.forge.opened, 1)
	assert.Contains(t, rig.h.forge.opened[0], "|a body\n\nCloses #12|main|bb-4")
	assert.Equal(t, []int{12}, childOf(t, result).Closes)
}

func TestExample_AnOpenPullRequestOfAnotherAccountThatNamesTheParentLeavesTheClosingLineAsCloses(t *testing.T) {
	t.Parallel()

	rig, file := stackedRig(t, "MERGED")
	rig.h.forge.historyOf["bb-4"] = append(rig.h.forge.historyOf["bb-4"], model.PriorPull{Number: 4, State: "OPEN", Branch: "other", Base: "main", Foreign: true})

	result, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	require.Len(t, rig.h.forge.opened, 1)
	assert.Contains(t, rig.h.forge.opened[0], "|a body\n\nCloses #12|main|bb-4", "a pull request of another account does not hold the parent open")
	assert.Equal(t, []int{12}, childOf(t, result).Closes)
}

func TestExample_AnOpenPullRequestOfTheOwnerStillCountsWhenAForeignOneComesBeforeIt(t *testing.T) {
	t.Parallel()

	rig, file := stackedRig(t, "OPEN")
	rig.h.forge.historyOf["bb-4"] = []model.PriorPull{
		{Number: 2, State: "OPEN", Branch: "other", Base: "main", Foreign: true},
		{Number: 3, State: "OPEN", Branch: "bb-4", Base: "main"},
	}

	result, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	require.Len(t, rig.h.forge.opened, 1)
	assert.Contains(t, rig.h.forge.opened[0], "|a body\n\nCloses #12|main|bb-4")
	assert.Equal(t, []int{12}, childOf(t, result).Closes)
}

func TestExample_ADependentItemOpensItsPullRequestIntoTheStackOfItsParent(t *testing.T) {
	t.Parallel()

	rig, file := stackedRig(t, "OPEN")

	_, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	require.Len(t, rig.h.forge.opened, 1)
	assert.Contains(t, rig.h.forge.opened[0], "|bb-4")
}

func TestExample_AChildOfAParentWithNoPullRequestOfItsOwnStacksOnNothingAndClosesTheIssue(t *testing.T) {
	t.Parallel()

	for name, pulls := range map[string][]model.PriorPull{
		"an epic with no pull request":            nil,
		"an open pull request names the epic":     {{Number: 2, State: "OPEN", Branch: "other", Base: "main"}},
		"the parent closed its own without merge": {{Number: 3, State: "CLOSED", Branch: "bb-4", Base: "main"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig, file := stackedRig(t, "OPEN")
			rig.h.forge.historyOf["bb-4"] = pulls

			result, err := runPipeline(rig.h.engine(t), file)

			require.NoError(t, err)
			require.Len(t, rig.h.forge.opened, 1)
			assert.True(t, strings.HasSuffix(rig.h.forge.opened[0], "|a body\n\nCloses #12|main|"), "the call gets no parent: %s", rig.h.forge.opened[0])
			assert.Equal(t, []int{12}, childOf(t, result).Closes)
		})
	}
}

func TestExample_AParentPullRequestOfAnotherAccountStillGivesAStack(t *testing.T) {
	t.Parallel()

	rig, file := stackedRig(t, "OPEN")
	rig.h.forge.historyOf["bb-4"][0].Foreign = true

	_, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	require.Len(t, rig.h.forge.opened, 1)
	assert.True(t, strings.HasSuffix(rig.h.forge.opened[0], "|a body\n\nCloses #12|main|bb-4"), "a member of an organization is not the owner, and the pull request on the branch is still the parent's: %s", rig.h.forge.opened[0])
}

// A run of the old example that stopped at the draft goes on with the new file: the new rule takes the parent history that the run recorded.
func TestExample_ARunThatStoppedAtTheDraftUnderAnEpicGoesOnWithTheNewFile(t *testing.T) {
	t.Parallel()

	rig, file := stackedRig(t, "OPEN")
	rig.h.forge.historyOf["bb-4"] = nil
	now, err := os.ReadFile(file) //nolint:gosec // the file lies in the temp folder of this test
	require.NoError(t, err)

	old := strings.Replace(string(now), `parent = parent.id if parent_state else "",`, "parent = parent.id,", 1)
	require.NotEqual(t, string(now), old, "the example holds the rule")
	require.NoError(t, os.WriteFile(file, []byte(old), 0o600)) //nolint:gosec // the file lies in the temp folder of this test

	rig.h.forge.writeErr = errFake
	engine := rig.h.engine(t)
	_, err = runPipeline(engine, file)
	require.ErrorIs(t, err, errFake)

	rig.h.forge.writeErr = nil
	require.NoError(t, os.WriteFile(file, now, 0o600)) //nolint:gosec // the file lies in the temp folder of this test

	client := rig.h.client(t, testVersion)
	require.NoError(t, client.ResumeOnThisFile(testItem))

	last := acc933Last(t, engine, run.terminal)
	require.Equal(t, runDone, stateOf(last.Status.Status), "the run ends done: %v", last.Status.Error)
	require.Len(t, rig.h.forge.opened, 2)
	assert.True(t, strings.HasSuffix(rig.h.forge.opened[0], "|main|bb-4"), rig.h.forge.opened[0])
	assert.True(t, strings.HasSuffix(rig.h.forge.opened[1], "|main|"), rig.h.forge.opened[1])
}
