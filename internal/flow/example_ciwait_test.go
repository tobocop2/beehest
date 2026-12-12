package flow

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

// The rows of the CI wait of the remediation example. Each top-level test is one row: it sets the answers of the forge, runs the example unchanged, and reads the steps and the prompts.

// ciwWait is the value of vars.ci_wait that a row sets: the check names that CI must post, the time between two reads, and the most reads.
func ciwWait(require []any, every string, reads int) map[string]any {
	return map[string]any{"require": require, "every": every, "rounds": json.Number(strconv.Itoa(reads))}
}

// ciwRig is the example rig with the setting ci_wait. A row sets the answers of the forge: checksSeq in order, then checks, which repeats.
func ciwRig(t *testing.T, wait map[string]any) (*agentRig, string) {
	t.Helper()

	rig, file := exampleRig(t, func(int) string { return "approve" })

	if wait != nil {
		rig.project.Vars["ci_wait"] = wait
	}

	return rig, file
}

// ciwAnswer is one answer of the forge for the head of the rig.
func ciwAnswer(rig *agentRig, rows ...model.Check) PullChecks {
	return PullChecks{Number: testPull, Head: rig.head, Rows: rows}
}

// ciwRun runs the pipeline of the example and returns the result, the error and the names of the steps.
func ciwRun(t *testing.T, rig *agentRig, file string) (ItemResult, []string, error) {
	t.Helper()

	engine := rig.h.engine(t)
	result, err := runPipeline(engine, file)

	return result, stepNamesOf(t, engine, testRun), err
}

// ciwSleeps counts the sleeps of the wait loop that a run recorded.
func ciwSleeps(names []string) int {
	count := 0

	for _, name := range names {
		if strings.HasPrefix(name, "sleep:ci-wait#") && !strings.Contains(name, "/") {
			count++
		}
	}

	return count
}

// ciwReads counts the reads of pr_checks that a run recorded.
func ciwReads(names []string) int {
	count := 0

	for _, name := range names {
		if strings.HasPrefix(name, "pr_checks:ci#") && !strings.Contains(name, "/") {
			count++
		}
	}

	return count
}

// ciwBefore says whether the first step with the prefix `first` comes before the first step with the prefix `second`, and both exist.
func ciwBefore(names []string, first, second string) bool {
	one, two := -1, -1

	for i, name := range names {
		if one < 0 && strings.HasPrefix(name, first) {
			one = i
		}

		if two < 0 && strings.HasPrefix(name, second) {
			two = i
		}
	}

	return one >= 0 && two >= 0 && one < two
}

// ciwNoPullCall asserts that every read of the forge named a pull request.
func ciwNoPullCall(t *testing.T, rig *agentRig) {
	t.Helper()

	for _, asked := range rig.h.forge.checksAsked {
		assert.False(t, strings.HasSuffix(asked, "|0"), "the read names the pull request that the run opened: %s", asked)
	}
}

// Row A1: no ci_wait in the vars. The run reads no checks and sleeps no time. It equals the base.
func TestCIWaitAccept_A1_NoSettingMeansNoReadAndNoSleep(t *testing.T) {
	t.Parallel()

	rig, file := ciwRig(t, nil)

	result, names, err := ciwRun(t, rig, file)

	require.NoError(t, err)
	assert.True(t, childOf(t, result).Approved)
	assert.Empty(t, rig.h.forge.checksAsked, "no read of the checks")
	assert.Zero(t, ciwReads(names)+ciwSleeps(names), "no pr_checks step and no sleep step")
}

// Row S1: the first read is a success. The run reads once, sleeps never, and the read comes before the mutation run.
func TestCIWaitAccept_S1_SuccessGoesOnAtTheFirstRead(t *testing.T) {
	t.Parallel()

	rig, file := ciwRig(t, ciwWait([]any{}, "1s", 3))
	rig.h.forge.checks = ciwAnswer(rig, checkOf("build", model.CheckPass, "SUCCESS"))

	result, names, err := ciwRun(t, rig, file)

	require.NoError(t, err)
	assert.True(t, childOf(t, result).Approved)
	assert.Equal(t, 1, ciwReads(names), "one read")
	assert.Zero(t, ciwSleeps(names), "no sleep")
	assert.True(t, ciwBefore(names, "pr_checks:ci#1", "command:mutation#"), "the wait comes before the mutation run: %v", names)
	assert.True(t, ciwBefore(names, "gate:candidate-gate#1", "pr_checks:ci#1"), "the wait comes after the gate of the candidate: %v", names)
	ciwNoPullCall(t, rig)
}

// Row P1: two pending reads, then a success. The run sleeps twice and goes on.
func TestCIWaitAccept_P1_PendingWaitsThenSuccessGoesOn(t *testing.T) {
	t.Parallel()

	rig, file := ciwRig(t, ciwWait([]any{}, "1s", 5))
	rig.h.forge.checksSeq = []PullChecks{
		ciwAnswer(rig, checkOf("build", model.CheckPending, "IN_PROGRESS")),
		ciwAnswer(rig, checkOf("build", model.CheckPending, "IN_PROGRESS")),
	}
	rig.h.forge.checks = ciwAnswer(rig, checkOf("build", model.CheckPass, "SUCCESS"))

	result, names, err := ciwRun(t, rig, file)

	require.NoError(t, err)
	assert.True(t, childOf(t, result).Approved)
	assert.Equal(t, 3, ciwReads(names), "three reads")
	assert.Equal(t, 2, ciwSleeps(names), "two sleeps")
	assert.Empty(t, fixPrompts(rig), "a pending check sends nothing to the fix step")
}

// Row F1: a failure goes to the fix step with the name, the conclusion and the link of each failing check, and with nothing else.
func TestCIWaitAccept_F1_FailureGoesToTheFixStepWithTheFailingChecks(t *testing.T) {
	t.Parallel()

	rig, file := ciwRig(t, ciwWait([]any{}, "1s", 3))
	rig.h.forge.checksSeq = []PullChecks{
		ciwAnswer(rig, checkOf("build", model.CheckFail, "FAILURE"), checkOf("lint", model.CheckPass, "SUCCESS"), bareStatusOf(model.ContextGate, model.CheckFail, "failure")),
	}
	rig.h.forge.checks = ciwAnswer(rig, checkOf("build", model.CheckPass, "SUCCESS"), checkOf("lint", model.CheckPass, "SUCCESS"))

	result, names, err := ciwRun(t, rig, file)

	require.NoError(t, err)
	assert.True(t, childOf(t, result).Approved, "the fixed head passes the CI and the review approves it")

	fixes := fixPrompts(rig)
	require.Len(t, fixes, 1, "the failure sends the lane back once")
	assert.Contains(t, fixes[0], "CI failed", "the finding says what failed")
	assert.Contains(t, fixes[0], "- build (FAILURE): https://ci.example/build", "the name, the conclusion and the link of the failing check")
	assert.NotContains(t, fixes[0], "lint", "a check that passed is no finding")
	assert.NotContains(t, fixes[0], model.ContextGate, "a status of the engine is no finding")
	assert.Equal(t, 2, ciwReads(names), "one read for each candidate")
	assert.Zero(t, ciwSleeps(names), "a failure needs no wait")
	assert.Len(t, mutationRuns(rig), 1, "the red head gets no mutation run, and the fixed head gets one")
}

// Row F2: a canceled check is a failure and goes to the fix step with its name.
func TestCIWaitAccept_F2_ACanceledCheckGoesToTheFixStep(t *testing.T) {
	t.Parallel()

	rig, file := ciwRig(t, ciwWait([]any{}, "1s", 3))
	rig.h.forge.checksSeq = []PullChecks{ciwAnswer(rig, checkOf("deploy", model.CheckCancel, "CANCELLED"))} //nolint:misspell // GitHub's spelling of the check conclusion
	rig.h.forge.checks = ciwAnswer(rig, checkOf("deploy", model.CheckPass, "SUCCESS"))

	_, _, err := ciwRun(t, rig, file)

	require.NoError(t, err)

	fixes := fixPrompts(rig)
	require.Len(t, fixes, 1)
	assert.Contains(t, fixes[0], "- deploy (CANCELLED): https://ci.example/deploy") //nolint:misspell // GitHub's spelling of the check conclusion
}

// Row F3: a failure outranks a pending check, so the run does not wait for the pending one.
func TestCIWaitAccept_F3_AFailureOutranksAPendingCheck(t *testing.T) {
	t.Parallel()

	rig, file := ciwRig(t, ciwWait([]any{}, "1s", 3))
	rig.h.forge.checksSeq = []PullChecks{ciwAnswer(rig, checkOf("build", model.CheckFail, "FAILURE"), checkOf("slow", model.CheckPending, "IN_PROGRESS"))}
	rig.h.forge.checks = ciwAnswer(rig, checkOf("build", model.CheckPass, "SUCCESS"), checkOf("slow", model.CheckPass, "SUCCESS"))

	_, names, err := ciwRun(t, rig, file)

	require.NoError(t, err)
	assert.Zero(t, ciwSleeps(names), "the run sleeps for no pending check when another check failed")

	fixes := fixPrompts(rig)
	require.Len(t, fixes, 1)
	assert.Contains(t, fixes[0], "- build (FAILURE)")
	assert.NotContains(t, fixes[0], "slow")
}

// Row F4: the names of a foreign pull request are withheld, as empty text. The finding still goes to the fix step and the run does not fail.
func TestCIWaitAccept_F4_AFailureWithWithheldTextStillGoesToTheFixStep(t *testing.T) {
	t.Parallel()

	rig, file := ciwRig(t, ciwWait([]any{}, "1s", 3))
	rig.h.forge.checksSeq = []PullChecks{ciwAnswer(rig, model.Check{Bucket: model.CheckFail})}
	rig.h.forge.checks = ciwAnswer(rig, checkOf("build", model.CheckPass, "SUCCESS"))

	_, _, err := ciwRun(t, rig, file)

	require.NoError(t, err)

	fixes := fixPrompts(rig)
	require.Len(t, fixes, 1, "a failing check with no name is a finding")
	assert.Contains(t, fixes[0], "CI failed")
}

// Row F5: a check in a bucket that the example does not know is a failure for the tally of the engine, so the list that the fix step gets names it too.
func TestCIWaitAccept_F5_ACheckInAnUnknownBucketIsNamedForTheFixStep(t *testing.T) {
	t.Parallel()

	for name, bucket := range map[string]model.CheckBucket{"a bucket the forge adds later": "surprise", "no bucket": ""} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig, file := ciwRig(t, ciwWait([]any{}, "1s", 3))
			rig.h.forge.checksSeq = []PullChecks{ciwAnswer(rig, checkOf("odd", bucket, "WEIRD"), checkOf("lint", model.CheckPass, "SUCCESS"), checkOf("docs", model.CheckSkipping, "SKIPPED"))}
			rig.h.forge.checks = ciwAnswer(rig, checkOf("odd", model.CheckPass, "SUCCESS"))

			_, _, err := ciwRun(t, rig, file)

			require.NoError(t, err)

			fixes := fixPrompts(rig)
			require.Len(t, fixes, 1, "the unknown bucket sends the lane back once")
			assert.Contains(t, fixes[0], "- odd (WEIRD): https://ci.example/odd", "the check in the unknown bucket is named")
			assert.NotContains(t, fixes[0], "lint", "a check that passed is no finding")
			assert.NotContains(t, fixes[0], "docs", "a skipped check is no finding")
		})
	}
}

// Row R1: one round. A failure at the first read goes to the fix step with no sleep, and each candidate gets one read.
func TestCIWaitAccept_R1_OneRoundReadsOnceAndAFailureGoesToTheFixStep(t *testing.T) {
	t.Parallel()

	rig, file := ciwRig(t, ciwWait([]any{}, "1s", 1))
	rig.h.forge.checksSeq = []PullChecks{ciwAnswer(rig, checkOf("build", model.CheckFail, "FAILURE"))}
	rig.h.forge.checks = ciwAnswer(rig, checkOf("build", model.CheckPass, "SUCCESS"))

	_, names, err := ciwRun(t, rig, file)

	require.NoError(t, err)

	fixes := fixPrompts(rig)
	require.Len(t, fixes, 1, "the failure at the one read sends the lane back")
	assert.Contains(t, fixes[0], "- build (FAILURE)")
	assert.Equal(t, 2, ciwReads(names), "one read for each candidate and no second read of the first")
	assert.Zero(t, ciwSleeps(names), "one round never sleeps")
}

// Row R2: one round with a pending read ends the run at once: one read, no sleep, and the message names one read.
func TestCIWaitAccept_R2_OneRoundThatReadsPendingStopsWithoutASecondRead(t *testing.T) {
	t.Parallel()

	rig, file := ciwRig(t, ciwWait([]any{}, "1s", 1))
	rig.h.forge.checks = ciwAnswer(rig, checkOf("build", model.CheckPending, "IN_PROGRESS"))

	_, names, err := ciwRun(t, rig, file)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "still pending after 1 read, 1s apart")
	assert.NotContains(t, err.Error(), "1 reads", "one read is written in the singular")
	assert.Equal(t, 1, ciwReads(names), "one read and no second")
	assert.Zero(t, ciwSleeps(names), "one round never sleeps")
	assert.Empty(t, fixPrompts(rig), "a pending CI is no finding for the fix step")
}

// Row C1: the cap. Pending on every read ends the run with a message that names the pending state and the number of reads. The run sleeps one time fewer than it reads.
func TestCIWaitAccept_C1_TheCapStopsTheWaitWithAClearMessage(t *testing.T) {
	t.Parallel()

	rig, file := ciwRig(t, ciwWait([]any{}, "1s", 3))
	rig.h.forge.checks = ciwAnswer(rig, checkOf("build", model.CheckPending, "IN_PROGRESS"), bareStatusOf(model.ContextGate, model.CheckPending, "pending"))

	_, names, err := ciwRun(t, rig, file)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "REFUSE")
	assert.Contains(t, err.Error(), "still pending")
	assert.Contains(t, err.Error(), "still pending after 3 reads, 1s apart")
	assert.Contains(t, err.Error(), "Pending: build.", "the message names the pending check and no other")
	assert.NotContains(t, err.Error(), model.ContextGate, "a pending status of the engine is no pending check")
	assert.Contains(t, err.Error(), "beehest resume", "a resume replays this stop, so the message tells how to start the item again")
	assert.Equal(t, 3, ciwReads(names), "the loop reads at most the cap")
	assert.Equal(t, 2, ciwSleeps(names), "the loop sleeps between reads and never after the last")
	assert.Empty(t, fixPrompts(rig), "a pending CI is no finding for the fix step")
	assert.Empty(t, mutationRuns(rig), "no mutation run follows a CI that did not finish")
	assert.Equal(t, []string{"opus", "sonnet", "opus"}, rig.models(), "no full review judges a head whose CI did not finish")
}

// Row C2: a required name that no check has keeps the state pending, and the message at the cap names it.
func TestCIWaitAccept_C2_ARequiredNameThatNoCheckHasIsNamedAtTheCap(t *testing.T) {
	t.Parallel()

	rig, file := ciwRig(t, ciwWait([]any{"build"}, "1s", 2))
	rig.h.forge.checks = ciwAnswer(rig, checkOf("lint", model.CheckPass, "SUCCESS"))

	_, names, err := ciwRun(t, rig, file)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "still pending")
	assert.Contains(t, err.Error(), "build", "the message names the required check that no read found")
	assert.Equal(t, 2, ciwReads(names))
}

// Row C3: a head with only the statuses of the engine is pending. The run never waits for the gate that runs it, and the cap ends it.
func TestCIWaitAccept_C3_OnlyEngineStatusesAreNeverASuccess(t *testing.T) {
	t.Parallel()

	rig, file := ciwRig(t, ciwWait([]any{}, "1s", 2))
	rig.h.forge.checks = ciwAnswer(rig, bareStatusOf(model.ContextGate, model.CheckPass, "success"))

	_, names, err := ciwRun(t, rig, file)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "still pending")
	assert.Equal(t, 2, ciwReads(names))
}

// Row E1: a read that fails ends the run with the error of the read. The loop does not retry.
func TestCIWaitAccept_E1_AFailedReadEndsTheRunWithoutALoop(t *testing.T) {
	t.Parallel()

	rig, file := ciwRig(t, ciwWait([]any{}, "1s", 3))
	rig.h.forge.checksErr = errors.New("forge down")

	_, names, err := ciwRun(t, rig, file)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "forge down")
	assert.Zero(t, ciwSleeps(names), "no sleep after a failed read")
	assert.Len(t, rig.h.forge.checksAsked, 1, "one read and no retry")
}

// ciwInvalid is one setting that the example refuses, and the words that its refusal holds.
type ciwInvalid struct {
	name string
	wait any
	text string
}

// Row V1: a setting that is not valid is refused before any agent starts, and the refusal names the key and the part that is wrong.
func TestCIWaitAccept_V1_AnInvalidSettingIsRefusedBeforeAnyAgentStarts(t *testing.T) {
	t.Parallel()

	const shape = "Write a dict with the three keys"

	settings := []ciwInvalid{
		{"no reads", ciwWait([]any{}, "1s", 0), "has rounds"},
		{"a bad time", ciwWait([]any{}, "soon", 3), "has every"},
		{"a text for names", map[string]any{"require": "build", "every": "1s", "rounds": json.Number("3")}, "has require"},
		{"a text for reads", map[string]any{"require": []any{}, "every": "1s", "rounds": "3"}, "has rounds"},
		{"a list", []any{"build"}, shape},
		{"reads above the limit", ciwWait([]any{}, "1s", 101), "has rounds"},
		{"a time of zero", ciwWait([]any{}, "0s", 3), "has every"},
		{"a unit that is no unit", ciwWait([]any{}, "3d", 3), "has every"},
		{"a name that is no text", map[string]any{"require": []any{json.Number("5")}, "every": "1s", "rounds": json.Number("3")}, "has require"},
		{"a key that is missing", map[string]any{"require": []any{}, "rounds": json.Number("3")}, shape},
		{"a key that is not a key", map[string]any{"require": []any{}, "every": "1s", "rounds": json.Number("3"), "extra": "x"}, shape},
	}

	for _, setting := range settings {
		t.Run(setting.name, func(t *testing.T) {
			t.Parallel()

			rig, file := ciwRig(t, nil)
			rig.project.Vars["ci_wait"] = setting.wait

			_, _, err := ciwRun(t, rig, file)

			require.Error(t, err)
			assert.Contains(t, err.Error(), "vars.ci_wait")
			assert.Contains(t, err.Error(), setting.text, "the refusal names the part that is wrong")
			assert.Empty(t, rig.models(), "no agent started")
			assert.Empty(t, rig.h.forge.checksAsked, "no read of the checks")
		})
	}
}

// ciwSleepSpans returns, for each sleep that the wait loop made, the milliseconds from the start of the record of the library to the wake time that it recorded.
func ciwSleepSpans(t *testing.T, engine *Engine) []int64 {
	t.Helper()

	steps, err := dbos.GetWorkflowSteps(engine.ctx, testRun)
	require.NoError(t, err)

	var spans []int64

	for i, step := range steps {
		if i == 0 || step.StepName != sleepStep || !strings.HasPrefix(steps[i-1].StepName, "sleep:ci-wait#") || !strings.HasSuffix(steps[i-1].StepName, sleepMark) {
			continue
		}

		wake, parseErr := strconv.ParseInt(strings.Trim(fmt.Sprint(step.Output), `"`), 10, 64)
		require.NoError(t, parseErr)

		spans = append(spans, wake-step.StartedAt.UnixMilli())
	}

	return spans
}

// The sleep of the wait lasts the time of the setting: the wake time that the library records is `every` after the start of the sleep.
func TestCIWait_TheSleepBetweenTwoReadsLastsTheTimeOfTheSetting(t *testing.T) {
	t.Parallel()

	rig, file := ciwRig(t, ciwWait([]any{}, "2s", 3))
	rig.h.forge.checksSeq = []PullChecks{ciwAnswer(rig, checkOf("build", model.CheckPending, "IN_PROGRESS"))}
	rig.h.forge.checks = ciwAnswer(rig, checkOf("build", model.CheckPass, "SUCCESS"))

	engine := rig.h.engine(t)
	_, err := runPipeline(engine, file)

	require.NoError(t, err)
	assert.Equal(t, 2, ciwReads(stepNamesOf(t, engine, testRun)), "a pending read, then a success")

	spans := ciwSleepSpans(t, engine)
	require.Len(t, spans, 1, "one sleep between the two reads")
	t.Logf("sleep span %d ms", spans[0])
	assert.InDelta(t, 2000, spans[0], 400, "the sleep is the time of the setting (2s) and not another time")
}
