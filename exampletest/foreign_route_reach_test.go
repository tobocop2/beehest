package examples_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

const remediationFile = "examples/remediation/workflow.star"

// reachedFunctions lists the functions of the repository that an entry of a workflow file reaches.
func reachedFunctions(t *testing.T) map[contractFunc]bool {
	t.Helper()

	return contractReach(contractParse(t, contractRepo))
}

func TestForeignRoute_TheEntryPipelineReachesTheReviewAndNotTheTake(t *testing.T) {
	t.Parallel()

	reached := reachedFunctions(t)

	assert.True(t, reached[contractFunc{remediationFile, "review_foreign"}], "no entry reaches review_foreign")
	assert.False(t, reached[contractFunc{remediationFile, "take_over"}], "an entry reaches take_over, so the pr_take rows of contractUnreached must go")
}

func TestForeignRoute_TheEntryPipelineReachesTheFollowUpOfAMergedPullRequest(t *testing.T) {
	t.Parallel()

	assert.True(t, reachedFunctions(t)[contractFunc{remediationFile, "foreign_followup"}], "no entry reaches foreign_followup")
}

func TestForeignRoute_TheReachReadSeesReachedFunctionsAndNoOtherName(t *testing.T) {
	t.Parallel()

	reached := reachedFunctions(t)

	assert.True(t, reached[contractFunc{remediationFile, "round_work"}], "round_work is reached from round")
	assert.True(t, reached[contractFunc{remediationFile, "_lane"}], "_lane is reached from pipeline")
	assert.False(t, reached[contractFunc{remediationFile, "no_such_function"}], "a name that does not exist is not reached")
}
