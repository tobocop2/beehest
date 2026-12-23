package flow

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// noVerdictReason is what the mutation command says about a run that passed its time limit.
const noVerdictReason = "the time limit of 3600s ended in the test run of ./internal/a"

// noVerdict is a mutation run that ended at its time limit: tool output, then the no verdict line, and an exit code other than 0.
func noVerdict() CommandOutput {
	return CommandOutput{RC: 1, Stdout: "Starting the tool\nGathering coverage\nmutation-pr: no verdict: " + noVerdictReason + "\n"}
}

// setVoidLimits sets how often a run with no verdict runs again at once, and how often a person is asked.
func setVoidLimits(rig *agentRig, reruns, asks string) {
	rig.setRound("void_reruns", json.Number(reruns))
	rig.setRound("void_asks", json.Number(asks))
}

// answerEachQuestion answers count questions of the open run and returns their texts. The questions of one run differ, so an answer never goes to a question twice.
func answerEachQuestion(t *testing.T, h *harness, count int) []string {
	t.Helper()

	client := h.client(t, testVersion)
	h.announces.Store(true)

	var asked []string

	for range count {
		asked = append(asked, waitOn(t, waiting[string]{what: "the open run to show its next question", run: runOfClient(t, client), read: func() (string, bool, error) {
			infos, err := client.Status()
			if err != nil || len(infos) != 1 || infos[0].Question == "" || (len(asked) > 0 && infos[0].Question == asked[len(asked)-1]) {
				return "", false, nil //nolint:nilerr // a read that fails is read again until the deadline of the wait
			}

			return infos[0].Question, client.Reply(testItem, Reply{Text: "run it again"}) == nil, nil
		}}))
	}

	return asked
}

func TestMutationVerdict_ARunThatPassedItsTimeLimitRunsAgainAndStartsNoFixAgent(t *testing.T) {
	t.Parallel()

	rig, file := exampleRig(t, func(int) string { return "approve" })
	replyInOrder(rig, noVerdict(), CommandOutput{Stdout: wholeCleanLog})

	engine := rig.h.engine(t)
	result, err := runPipelineWithin(t, engine, file, stopLoopBound)

	require.NoError(t, err)
	assert.True(t, childOf(t, result).Approved, "the second run is green, so the review approves the head")
	assert.Empty(t, fixPrompts(rig), "a run with no verdict says nothing about the change")

	runs := mutationRuns(rig)
	require.Len(t, runs, 2)
	assert.Equal(t, runs[0].Run, runs[1].Run, "the rerun is the same command")
	assert.Equal(t, []string{rig.head, rig.head}, []string{runs[0].At, runs[1].At}, "the rerun is at the commit that the gate tested")
	assert.Equal(t, runs[0].Host, runs[1].Host)

	names := stepNamesOf(t, engine, testRun)
	assert.Equal(t, 1, stepsNamed(names, "command:mutation#"), "%v", names)
	assert.Equal(t, 1, stepsNamed(names, "command:mutation-again-1#"), "%v", names)
}

func TestMutationVerdict_AfterTheRerunsAPersonIsAskedAndEachAnswerRunsTheCommandAgain(t *testing.T) {
	t.Parallel()

	rig, file := exampleRig(t, func(int) string { return "approve" })
	setVoidLimits(rig, "1", "2")
	replyInOrder(rig, noVerdict(), noVerdict(), noVerdict(), CommandOutput{Stdout: wholeCleanLog})

	engine := rig.h.engine(t)
	done := make(chan runOutcome, 1)

	go func() {
		result, err := runPipeline(engine, file)
		done <- runOutcome{result: result, err: err}
	}()

	asked := answerEachQuestion(t, rig.h, 2)
	outcome := receive(t, done)

	require.NoError(t, outcome.err)
	assert.True(t, childOf(t, outcome.result).Approved)
	assert.Contains(t, asked[0], noVerdictReason, "the question names the limit, the package and the step")
	assert.Contains(t, asked[0], "in 2 runs")
	assert.Contains(t, asked[1], "in 3 runs")
	assert.Len(t, mutationRuns(rig), 4)
	assert.Empty(t, fixPrompts(rig))
}

func TestMutationVerdict_OnlyThePeopleOfTheRoundMayAnswerTheQuestion(t *testing.T) {
	t.Parallel()

	rig, file := exampleRig(t, func(int) string { return "approve" })
	setVoidLimits(rig, "0", "1")
	rig.setRound("hold_people", []any{"ann"})
	replyInOrder(rig, noVerdict(), CommandOutput{Stdout: wholeCleanLog})

	engine := rig.h.engine(t)
	client := rig.h.client(t, testVersion)
	done := pipelineInBackground(engine, file)

	waitOn(t, conditionOf(runOfEngine(t, engine), func() bool { return askedOf(t, client) != nil }))
	require.Error(t, client.Reply(testItem, Reply{Text: "run it again"}), "an answer with no name does not count")
	assert.Len(t, mutationRuns(rig), 1)

	rig.h.forge.say(12, "ann", "run it again")
	require.NoError(t, receive(t, done).err)
	assert.Len(t, mutationRuns(rig), 2)
}

func TestMutationVerdict_ARunThatNeverReachesAVerdictStopsTheItemAtTheLimit(t *testing.T) {
	t.Parallel()

	rig, file := exampleRig(t, func(int) string { return "approve" })
	setVoidLimits(rig, "1", "0")
	replyInOrder(rig, noVerdict())

	_, err := runPipelineWithin(t, rig.h.engine(t), file, stopLoopBound)

	require.ErrorContains(t, err, "REFUSE: the mutation run reached no verdict for "+testItem)
	require.ErrorContains(t, err, "after 1 reruns and 0 questions")
	require.ErrorContains(t, err, noVerdictReason)
	assert.Len(t, mutationRuns(rig), 2)
	assert.Empty(t, fixPrompts(rig))
}

func TestMutationVerdict_ARunThatHasAVerdictIsJudgedAndDoesNotRunAgain(t *testing.T) {
	t.Parallel()

	const line = "mutation-pr: no verdict: " + noVerdictReason + "\n"

	for name, tc := range map[string]struct {
		out     CommandOutput
		finding string
	}{
		"a mutant lived before the time ended":  {CommandOutput{RC: 1, Stdout: "finding: internal/a/a.go:12: a mutant lived: ARITHMETIC_BASE\n" + line}, "- internal/a/a.go:12: a mutant lived: ARITHMETIC_BASE\n"},
		"the line at exit code 0":               {CommandOutput{Stdout: line}, "The log of the mutation command is cut"},
		"another result line comes after it":    {CommandOutput{RC: 1, Stdout: line + "mutation-pr: gremlins exited with status 2\n"}, "exited with code 1 and printed no finding"},
		"the line stands in the middle of text": {CommandOutput{RC: 1, Stdout: "the tool says " + line}, "exited with code 1 and printed no finding"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig, file := exampleRig(t, func(int) string { return "approve" })
			replyInOrder(rig, tc.out, CommandOutput{Stdout: wholeCleanLog})

			engine := rig.h.engine(t)
			_, err := runPipeline(engine, file)

			require.NoError(t, err)

			fixes := fixPrompts(rig)
			require.Len(t, fixes, 1)
			assert.Contains(t, fixes[0], tc.finding)
			assert.Zero(t, stepsNamed(stepNamesOf(t, engine, testRun), "mutation-again-"))
		})
	}
}

// The implement session is full when the mutation run finds the first lived mutant. The fix of it ends in a fresh session that gets the finding, and the fix of the next lived mutant goes on in that session.
func TestMutationVerdict_AFixAfterAMutationRunWithAFullSessionEndsInAFreshOne(t *testing.T) {
	t.Parallel()

	lived := func(line string) CommandOutput {
		return CommandOutput{RC: 1, Stdout: "finding: internal/a/a.go:" + line + ": a mutant lived: ARITHMETIC_BASE\n"}
	}

	for name, tc := range map[string]struct {
		logs    []CommandOutput
		markers []string
	}{
		"each run has a verdict":          {logs: []CommandOutput{lived("12"), lived("34"), {Stdout: wholeCleanLog}}},
		"each verdict comes from a rerun": {logs: []CommandOutput{noVerdict(), lived("12"), noVerdict(), lived("34"), {Stdout: wholeCleanLog}}, markers: []string{"DBOS.patch-mutation-no-verdict-1", "DBOS.patch-mutation-no-verdict-2"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig, file := exampleRig(t, func(int) string { return "approve" })
			writer := newFakeWriter()
			rig.h.writer = writer
			sessions := growSessions(rig, growth(150, 30))
			replyInOrder(rig, tc.logs...)

			engine := rig.h.engine(t)
			result, err := runPipelineWithin(t, engine, file, stopLoopBound)

			require.NoError(t, err)
			assert.True(t, childOf(t, result).Approved)
			assert.Empty(t, writer.notes, "the item does not go on hold")
			assert.Len(t, mutationRuns(rig), len(tc.logs))

			fixes := sessions.fixes()
			require.Len(t, fixes, 3, "the full session, its replacement and the fix of the second mutant")
			assert.True(t, fixes[0].resumed)
			assert.True(t, fixes[0].capped)
			assert.False(t, fixes[1].resumed)
			assert.False(t, fixes[1].capped)
			assert.True(t, fixes[2].resumed)
			assert.False(t, fixes[2].capped)
			assert.Equal(t, fixes[1].session, fixes[2].session, "the full session is not resumed again")

			prompts := fixPrompts(rig)
			require.Len(t, prompts, 3)
			assert.Contains(t, prompts[1], "internal/a/a.go:12: a mutant lived", "the fresh session gets the finding of the mutation run")
			assert.Contains(t, prompts[1], "## Hand-off from the agent before you")
			assert.Contains(t, prompts[2], "internal/a/a.go:34: a mutant lived")

			names := stepNamesOf(t, engine, testRun)
			assert.Equal(t, tc.markers, stepsWithPrefix(names, "DBOS.patch-mutation-no-verdict-"))
			assert.Equal(t, []string{"DBOS.patch-handoff-resumed-1"}, stepsWithPrefix(names, "DBOS.patch-handoff-resumed-"))
		})
	}
}

// alpha11Remediation is the workflow file of the release v0.1.0-alpha.11. Its mutation step is the last one before a run with no verdict had its own path, so it stands for each older open run.
const alpha11Remediation = "testdata/remediation_alpha11.star"

// replayOnTheNewExample starts the run on the old workflow file, stops the engine while the agent start number hang holds, installs the example as it is now over the open run,
// and lets another engine finish the run. It returns the names of the recorded steps.
func replayOnTheNewExample(t *testing.T, rig *agentRig, file, old string, hang int) []string {
	t.Helper()

	now := mustRead(t, file)
	require.NoError(t, os.WriteFile(file, mustRead(t, old), 0o600))

	rig.h.agents.hangAt = hang
	stopCtx, stop := context.WithCancel(t.Context())
	first, err := NewEngine(stopCtx, rig.h.opts, rig.h.deps())
	require.NoError(t, err)
	require.NoError(t, first.Launch())

	go func() { _, _ = runPipeline(first, file) }() //nolint:errcheck // the stop of the engine ends the run, and the test reads the store

	waitOn(t, conditionOf(runOfEngine(t, first), func() bool { return len(rig.h.agents.seen()) >= hang }))
	stop()
	require.NoError(t, first.Shutdown(t.Context()))
	expireLease(rig.h)
	require.NoError(t, os.WriteFile(file, now, 0o600))

	rig.h.agents.hangAt = 0
	require.NoError(t, rig.h.client(t, testVersion).ResumeOnThisFile(testItem))

	engine := rig.h.engine(t)
	require.NoError(t, acc933Last(t, engine, run.terminal).Status.Error, "the recorded steps replay")

	return stepNamesOf(t, engine, testRun)
}

// stepsWithPrefix returns the step names that start with the prefix, in order.
func stepsWithPrefix(names []string, prefix string) []string {
	var found []string

	for _, name := range names {
		if strings.HasPrefix(name, prefix) {
			found = append(found, name)
		}
	}

	return found
}

func TestMutationVerdict_AnOpenRunOfAnOldWorkflowGoesOnOnTheNewOne(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		logs    []CommandOutput
		hang    int
		fixes   int
		runs    int
		markers []string
	}{
		// The agents start in this order: plan, implement, sweep, scoped review, and then the fix or the full review.
		// The old workflow gave the time limit to a fix agent. The run replays that fix, and its next run with no verdict takes the new path.
		"in the fix after a run with no verdict": {logs: []CommandOutput{noVerdict(), noVerdict(), {Stdout: wholeCleanLog}}, hang: 5, fixes: 1, runs: 3, markers: []string{"DBOS.patch-mutation-no-verdict-2"}},
		"before its mutation run":                {logs: []CommandOutput{noVerdict(), {Stdout: wholeCleanLog}}, hang: 4, fixes: 0, runs: 2, markers: []string{"DBOS.patch-mutation-no-verdict-1"}},
		"in the review after a green run":        {logs: []CommandOutput{{Stdout: wholeCleanLog}}, hang: 5, fixes: 0, runs: 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig, file := exampleRig(t, func(int) string { return "approve" })
			replyInOrder(rig, tc.logs...)

			names := replayOnTheNewExample(t, rig, file, alpha11Remediation, tc.hang)

			assert.Equal(t, tc.markers, stepsWithPrefix(names, "DBOS.patch-mutation-no-verdict-"))
			assert.Len(t, mutationRuns(rig), tc.runs)
			assert.Len(t, slices.DeleteFunc(stepsWithPrefix(names, "agent:fix"), func(name string) bool { return !strings.HasSuffix(name, "/clear1") }), tc.fixes, "%v", names)
		})
	}
}
