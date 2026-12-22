package ciruns_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tobocop2/beehest/internal/ciruns"
)

const tip = "tip"

// conclusionCanceled is the word that GitHub gives a run that was canceled.
const conclusionCanceled = "cancelled" //nolint:misspell // GitHub's spelling of the conclusion

func run(id int64, workflow, sha, status, conclusion string) ciruns.Run {
	return ciruns.Run{ID: id, Workflow: workflow, HeadSHA: sha, Status: status, Conclusion: conclusion}
}

func cancel(ids ...int64) []ciruns.Step {
	var steps []ciruns.Step
	for _, id := range ids {
		steps = append(steps, ciruns.Step{Action: ciruns.ActionCancel, ID: id})
	}

	return steps
}

func rerun(ids ...int64) []ciruns.Step {
	var steps []ciruns.Step
	for _, id := range ids {
		steps = append(steps, ciruns.Step{Action: ciruns.ActionRerun, ID: id})
	}

	return steps
}

func TestDecide_ALaneRunThatIsActiveIsCanceled(t *testing.T) {
	t.Parallel()

	runs := []ciruns.Run{
		run(1, "ci", "a", "queued", ""),
		run(2, "ci", "b", "in_progress", ""),
		run(3, "docs", "b", "waiting", ""),
		run(4, "ci", "a", "completed", "failure"),
		run(5, "ci", "a", "completed", "success"),
		run(6, "ci", "a", "completed", conclusionCanceled),
	}

	assert.Equal(t, cancel(1, 2, 3), ciruns.Decide(ciruns.Input{Kind: ciruns.Lane, Tip: tip, Enabled: true, Runs: runs}), "a completed run of a lane is left alone, whatever its end")
	assert.Equal(t, cancel(1, 2, 3), ciruns.Decide(ciruns.Input{Kind: ciruns.Lane, Tip: tip, Enabled: true, GateGreen: true, Runs: runs}), "the gate changes nothing on a lane")
}

func TestDecide_ATrunkRunIsNeverCanceled(t *testing.T) {
	t.Parallel()

	runs := []ciruns.Run{run(1, "ci", tip, "in_progress", ""), run(2, "ci", "old", "queued", ""), run(3, "ci", tip, "completed", conclusionCanceled)}

	for _, green := range []bool{false, true} {
		assert.Empty(t, ciruns.Decide(ciruns.Input{Kind: ciruns.Trunk, Tip: tip, Enabled: true, GateGreen: green, Runs: runs}))
	}
}

func TestDecide_AnUnknownKindAndASettingThatIsOffDoNothing(t *testing.T) {
	t.Parallel()

	runs := []ciruns.Run{run(1, "ci", "old", "queued", ""), run(2, "ci", tip, "completed", conclusionCanceled)}

	assert.Empty(t, ciruns.Decide(ciruns.Input{Kind: "elsewhere", Tip: tip, Enabled: true, GateGreen: true, Runs: runs}))

	for _, kind := range []string{ciruns.Lane, ciruns.Integration, ciruns.Trunk} {
		assert.Empty(t, ciruns.Decide(ciruns.Input{Kind: kind, Tip: tip, Enabled: false, GateGreen: true, Runs: runs}), kind)
	}
}

func TestDecide_AnIntegrationRunAtAnOlderCommitIsCanceled(t *testing.T) {
	t.Parallel()

	runs := []ciruns.Run{run(1, "ci", "old", "in_progress", ""), run(2, "ci", "old", "completed", "success"), run(3, "ci", tip, "completed", "success")}

	for _, green := range []bool{false, true} {
		assert.Equal(t, cancel(1), ciruns.Decide(ciruns.Input{Kind: ciruns.Integration, Tip: tip, Enabled: true, GateGreen: green, Runs: runs}), "green=%v", green)
	}
}

func TestDecide_TheTipRunWaitsForTheGreenGate(t *testing.T) {
	t.Parallel()

	runs := []ciruns.Run{run(1, "ci", tip, "queued", ""), run(2, "docs", tip, "in_progress", ""), run(3, "ci", tip, "completed", conclusionCanceled)}

	assert.Equal(t, cancel(1, 2), ciruns.Decide(ciruns.Input{Kind: ciruns.Integration, Tip: tip, Enabled: true, GateGreen: false, Runs: runs}), "a gate that is not green cancels the active runs of the tip and starts none")
}

func TestDecide_AGreenGateLetsAnActiveTipRunFinish(t *testing.T) {
	t.Parallel()

	runs := []ciruns.Run{run(1, "ci", tip, "in_progress", ""), run(2, "ci", tip, "completed", conclusionCanceled)}

	assert.Empty(t, ciruns.Decide(ciruns.Input{Kind: ciruns.Integration, Tip: tip, Enabled: true, GateGreen: true, Runs: runs}), "the workflow has an active run at the tip, so it is not rerun")
}

func TestDecide_AGreenGateRerunsACanceledTipRunOnce(t *testing.T) {
	t.Parallel()

	two := []ciruns.Run{run(10, "ci", tip, "completed", conclusionCanceled), run(11, "ci", tip, "completed", conclusionCanceled), run(20, "docs", tip, "completed", conclusionCanceled)}
	assert.Equal(t, rerun(11, 20), ciruns.Decide(ciruns.Input{Kind: ciruns.Integration, Tip: tip, Enabled: true, GateGreen: true, Runs: two}), "the newest canceled run of each workflow, once")

	finished := []ciruns.Run{run(10, "ci", tip, "completed", conclusionCanceled), run(11, "ci", tip, "completed", "success"), run(20, "docs", tip, "completed", "failure")}
	assert.Empty(t, ciruns.Decide(ciruns.Input{Kind: ciruns.Integration, Tip: tip, Enabled: true, GateGreen: true, Runs: finished}), "a workflow with a completed run that was not canceled is not rerun")

	older := []ciruns.Run{run(10, "ci", "old", "completed", conclusionCanceled)}
	assert.Empty(t, ciruns.Decide(ciruns.Input{Kind: ciruns.Integration, Tip: tip, Enabled: true, GateGreen: true, Runs: older}), "a canceled run of another commit is not rerun")

	assert.Empty(t, ciruns.Decide(ciruns.Input{Kind: ciruns.Integration, Tip: tip, Enabled: true, GateGreen: false, Runs: two}), "a gate that is not green reruns nothing")
}

func TestDecide_AGreenGateCancelsAnOlderRunAndRerunsTheCanceledTipRunInOneCall(t *testing.T) {
	t.Parallel()

	runs := []ciruns.Run{run(1, "ci", "old", "queued", ""), run(2, "ci", tip, "completed", conclusionCanceled)}

	assert.Equal(t, []ciruns.Step{{Action: ciruns.ActionCancel, ID: 1}, {Action: ciruns.ActionRerun, ID: 2}}, ciruns.Decide(ciruns.Input{Kind: ciruns.Integration, Tip: tip, Enabled: true, GateGreen: true, Runs: runs}))
}
