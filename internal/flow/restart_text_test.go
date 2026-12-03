package flow

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
)

// restartSteps is the order that starts a stopped item again: a resume replays the recorded stop, so the resume comes first, then the cancel, then the run.
func restartSteps(item string) string {
	return "run beehest resume " + item + ", then beehest cancel " + item + ", then beehest run " + item
}

func assertNamesTheRestartSteps(t *testing.T, err error) {
	t.Helper()

	require.Error(t, err)
	assert.Contains(t, err.Error(), "REFUSE")
	assert.Contains(t, err.Error(), restartSteps(testItem), "the text names resume, then cancel, then run")
	assert.Contains(t, err.Error(), "A plain beehest resume replays this stop", "the text says why a plain resume is not the instruction")
}

func TestRestartText_ACapStopOfALocalQueueOrResearchExampleNamesResumeThenCancelThenRun(t *testing.T) {
	t.Parallel()

	for _, guard := range capGuards {
		if guard.example == "swarm" {
			continue
		}

		t.Run(guard.step, func(t *testing.T) {
			t.Parallel()

			rig, _, file := guardRig(t, guard)

			_, err := rig.h.engine(t).RunFile(testItem, testProject, file, modeOff())

			assertNamesTheRestartSteps(t, err)
		})
	}
}

func TestRestartText_ACappedPlanOfTheRemediationExampleNamesResumeThenCancelThenRun(t *testing.T) {
	t.Parallel()

	rig, file := capRig(t, func(int) string { return "approve" }, func(r AgentRequest) bool { return r.Model == "opus" }, agent.OutcomeTurnCap)

	_, err := runPipeline(rig.h.engine(t), file)

	assertNamesTheRestartSteps(t, err)
}

func TestRestartText_ACappedImplementOfTheRemediationExampleNamesResumeThenCancelThenRun(t *testing.T) {
	t.Parallel()

	rig, file := capRig(t, func(int) string { return "approve" }, func(r AgentRequest) bool { return r.Model == "sonnet" && r.Resume == "" }, agent.OutcomeTurnCap)

	_, err := runPipeline(rig.h.engine(t), file)

	assertNamesTheRestartSteps(t, err)
}

func TestRestartText_ACappedReviewOfTheReviewLoopNamesResumeThenCancelThenRun(t *testing.T) {
	t.Parallel()

	rig, file := capRig(t, func(int) string { return "changes" }, nthCall(4), agent.OutcomeBudgetCap)

	_, err := runPipeline(rig.h.engine(t), file)

	assertNamesTheRestartSteps(t, err)
}

func TestRestartText_ACappedSettleOfTheRemediationExampleNamesResumeThenCancelThenRun(t *testing.T) {
	t.Parallel()

	settle := 2 + len(capModels(2)) + 1
	rig, file := capRig(t, func(int) string { return "changes" }, nthCall(settle+1), agent.OutcomeTurnCap) // the sweep is one more call than capModels lists
	rig.setRound("fix_rounds", oneFixRound)
	engine := rig.h.engine(t)
	done := pipelineInBackground(engine, file)

	waitOn(t, ownerAsks(t, rig.h))
	require.NoError(t, rig.h.client(t, testVersion).Reply(testItem, Reply{Text: "park all"}))
	outcome := receive(t, done)

	assertNamesTheRestartSteps(t, outcome.err)
}
