package flow

import (
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPastSteps_AJobIsPastOnlyWhenTheRunTookItsEndAndFinishedAStep(t *testing.T) {
	t.Parallel()

	start := dbos.StepInfo{StepName: exclusiveName, ChildWorkflowID: "g"}
	stop := dbos.StepInfo{StepName: "gate:stop", Output: "[]"}
	passed := dbos.StepInfo{StepName: resultStepName, ChildWorkflowID: "g", Output: "{}"}
	refused := dbos.StepInfo{StepName: resultStepName, ChildWorkflowID: "g", Output: `{"failure":{}}`}
	other := dbos.StepInfo{StepName: resultStepName, ChildWorkflowID: "other", Output: "{}"}
	work := dbos.StepInfo{StepName: "command:x#1", Output: "{}"}
	failed := dbos.StepInfo{StepName: "command:x#1", Error: errFake}

	for name, tc := range map[string]struct {
		steps []dbos.StepInfo
		want  int
	}{
		"a gate that stopped older jobs passed":          {[]dbos.StepInfo{start, stop, passed, work}, 3},
		"a gate that passed":                             {[]dbos.StepInfo{start, passed, work}, 2},
		"only a failed step follows":                     {[]dbos.StepInfo{start, stop, passed, failed}, 0},
		"the gate was refused":                           {[]dbos.StepInfo{start, stop, refused, work}, 0},
		"the result is the one of another job":           {[]dbos.StepInfo{start, stop, other, work}, 0},
		"the run never read the result":                  {[]dbos.StepInfo{start, stop}, 0},
		"the work follows the cancel for a lost claim":   {[]dbos.StepInfo{start, passed, {StepName: gateCutStepName}, work}, 0},
		"the work follows the start of the release":      {[]dbos.StepInfo{start, passed, {StepName: treeStepName}, work}, 0},
		"control: the same work with no cancel is taken": {[]dbos.StepInfo{start, passed, work, {StepName: gateCutStepName}}, 2},
	} {
		for i := range tc.steps {
			tc.steps[i].StepID = i
		}

		assert.Len(t, pastSteps(tc.steps), tc.want, name)
	}
}

func TestCanceledStep_AWaitForTheEarlierProgramCountsOnlyWhenItFailed(t *testing.T) {
	t.Parallel()

	client := newHarness(t).client(t, testVersion)

	for name, tc := range map[string]struct {
		step dbos.StepInfo
		want bool
	}{
		"it ended":  {dbos.StepInfo{StepName: jobStopStepName}, false},
		"it failed": {dbos.StepInfo{StepName: jobStopStepName, Error: errFake}, true},
	} {
		got, err := client.canceledStep(tc.step)
		require.NoError(t, err, name)
		assert.Equal(t, tc.want, got, name)
	}
}
