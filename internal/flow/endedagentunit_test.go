package flow

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/require"
)

func TestEndedAgent_ALaterResumeKeepsWhatItDoesNotReplace(t *testing.T) {
	t.Parallel()

	was := endedAgent{Step: "agent:a#1/read1", Record: "read 1", Commit: "commit 1"}

	require.Equal(t, was, endedAgent{}.or(was))
	require.Equal(t, endedAgent{Step: "agent:a#1/read1", Record: "read 2", Commit: "commit 1", Retry: true}, endedAgent{Record: "read 2", Retry: true}.or(was))
}

// placeAt is the place of the call number nth with the label at one line of a workflow file.
func placeAt(label string, nth int) callPlace {
	return callPlace{At: "workflow.star:4:8", Label: label, Nth: nth}
}

func TestEndedAgent_TheRunsOfACallComeInTheOrderOfItsTries(t *testing.T) {
	t.Parallel()

	place := placeAt("a", 1)
	inLoop := place
	inLoop.Loop = true

	// The ids sort the other way round, so only the try and the limit give the order.
	ended := endedAgents{
		"1 tenth": {Run: testRun, Place: place, Step: "agent:a#3/read10"}, "3 second": {Run: testRun, Place: place, Step: "agent:a#2/read2"},
		"4 refused": {Run: testRun, Place: place, Step: "agent:a#3/read1"}, "6 limited": {Run: testRun, Place: place, Step: "agent:a#3/limit1.0"},
		"5 limited again": {Run: testRun, Place: place, Step: "agent:a#3/limit1.1"}, "2 spent": {Run: testRun, Place: place, Step: "agent:a#3/spent3"},
		"taken": {Run: testRun, Place: place, Step: "agent:a#1/read1"}, "no step": {Run: testRun, Place: place, Retry: true},
		"no end": {Run: testRun, Place: place, Step: "agent:a#1/clear1"}, "source of the fork": {Run: "source", Place: place, Step: "agent:a#1/read1"},
		"other round": {Run: testRun, Place: placeAt("a", 2), Step: "agent:a#3/read1"}, "other label": {Run: testRun, Place: placeAt("b", 1), Step: "agent:a#3/read1"},
		"in a loop": {Run: testRun, Place: inLoop, Step: "agent:a#3/read1"}, "no place": {Run: testRun, Step: "agent:a#3/read1"},
	}

	require.Equal(t, []string{"6 limited", "5 limited again", "4 refused", "3 second", "2 spent", "1 tenth"}, ended.endedRuns(testRun, place, []string{"taken"}))
}

func TestEndedAgent_AKeptRunAtAnotherPlaceIsElsewhere(t *testing.T) {
	t.Parallel()

	ended := endedAgents{"phase-1": {Run: testRun, Place: placeAt("a", 1), Step: "agent:a#1/read1"}}

	require.True(t, ended.elsewhere(testRun, placeAt("a", 2), nil))
	require.False(t, ended.elsewhere(testRun, placeAt("a", 2), []string{"phase-1"}), "the walk took it")
	require.False(t, ended.elsewhere(testRun, placeAt("a", 1), nil), "it is the run of this call")
	require.False(t, ended.elsewhere(testRun, placeAt("b", 1), nil), "it has another label")
	require.False(t, ended.elsewhere("fork", placeAt("a", 2), nil), "it is of another run")
}

// TestEndedAgent_ALabelCanHoldThePartsOfAStepName holds calls whose names look like the end of a step name.
func TestEndedAgent_ALabelCanHoldThePartsOfAStepName(t *testing.T) {
	t.Parallel()

	for _, call := range []string{"agent:a#b#1", "agent:a/spent1#1", "agent:a#2/read1#1", "agent:a\nb#1", "agent#1"} {
		steps := []dbos.StepInfo{{StepID: 1, StepName: phaseName, ChildWorkflowID: "phase-1"}, {StepID: 2, StepName: call + "/read1", Output: "the record"}}
		ended := endedAgents{}
		ended.add(testRun, droppedAgents(steps, 0))

		require.Equal(t, endedAgents{"phase-1": {Run: testRun, Step: call + "/read1", Record: "the record"}}, ended, call)

		end, isEnd := agentRunEndOf(call + "/read1")
		require.True(t, isEnd, call)
		require.Equal(t, call, end.call)
	}
}

// TestEndedAgent_ACallThatStartedAnewReplacesItsOldRuns holds a call that a walk started anew after a changed prompt. Its old runs go, and each other call keeps its own.
func TestEndedAgent_ACallThatStartedAnewReplacesItsOldRuns(t *testing.T) {
	t.Parallel()

	first, second := placeAt("a", 1), placeAt("a", 2)
	ended := endedAgents{
		"old limit": {Place: first, Step: "agent:a#1/limit1.0"}, "old read": {Place: first, Step: "agent:a#1/read1"}, "other": {Place: second, Step: "agent:a#2/read1"}, "mark": {Place: second, Retry: true},
	}

	ended.dropReplaced(endedAgents{"other": {Place: second, Step: "agent:a#2/read1"}, "mark": {Place: second, Retry: true}})
	require.Len(t, ended, 4, "the same runs replace nothing")

	ended.dropReplaced(endedAgents{"next try": {Place: first, Step: "agent:a#1/read2"}, "moved": {Place: placeAt("b", 1), Step: "agent:a#1/read1"}})
	require.Len(t, ended, 4, "another try and another place replace nothing")

	ended.dropReplaced(endedAgents{"new": {Place: first, Step: "agent:a#7/read1"}})
	require.Equal(t, []string{"mark", "other"}, slices.Sorted(maps.Keys(ended)), "the number of the call does not count")
}

// TestEndedAgent_ALimitedRunWhoseLimitStepFailedKeepsNoRecord holds the step that records only the cost of a limited run. The limit step runs again, so it must not read that record.
func TestEndedAgent_ALimitedRunWhoseLimitStepFailedKeepsNoRecord(t *testing.T) {
	t.Parallel()

	require.Equal(t, endedAgents{"phase-1": {Step: "agent:a#1/spent1"}}, droppedAgents([]dbos.StepInfo{
		{StepID: 1, StepName: phaseName, ChildWorkflowID: "phase-1"},
		{StepID: 2, StepName: "agent:a#1/limit1.0", Error: errFake},
		{StepID: 3, StepName: "agent:a#1/spent1", Output: `{"outputs":{"cost_usd":1}}`},
	}, 0))
}

// TestEndedAgent_ACallTakesItsRunsFromTheFirst has a model that changed between two tries: the second one answers the ask, and the call takes the first one before it.
func TestEndedAgent_ACallTakesItsRunsFromTheFirst(t *testing.T) {
	t.Parallel()

	rig := newAgainRig(t, newAgentRig(t), map[string][]string{"12 a": {endBad}})
	flow := againFlow(againCall("a", ""))
	engine, client, file := rig.fails(t, flow, "output")
	require.NoError(t, os.WriteFile(file, []byte(strings.ReplaceAll(flow, `model = "m"`, `model = "m2"`)), 0o600))
	require.NoError(t, client.ResumeOnThisFile(testItem))

	handle, err := dbos.RetrieveWorkflow[ItemResult](engine.ctx, testRun)
	require.NoError(t, err)

	_, err = resultOfHandle(t, engine.ctx, handle)
	require.NoError(t, err)

	starts := phaseRows(t, engine, testRun)
	require.Len(t, starts, 2)

	var in PhaseInput

	require.NoError(t, json.Unmarshal([]byte(fmt.Sprint(starts[1].Input)), &in))
	require.True(t, answersOther(starts[0], in), "the two tries have different asks")

	first, second := starts[0].ID, starts[1].ID
	in.finished = []string{first, second}

	id, err := engine.finishedPhaseID(in)
	require.NoError(t, err)
	require.Equal(t, first, id)

	in.finished = []string{second}
	id, err = engine.finishedPhaseID(in)
	require.NoError(t, err)
	require.Equal(t, second, id)

	in.finished, in.Prompt = []string{first, second}, "A third prompt."
	id, err = engine.finishedPhaseID(in)
	require.NoError(t, err)
	require.Empty(t, id)
}

// TestEndedAgent_AStepNumberThatMovedOntoATakenRunStartsAnother has a new try at the step number of an earlier try of the same call.
func TestEndedAgent_AStepNumberThatMovedOntoATakenRunStartsAnother(t *testing.T) {
	t.Parallel()

	rig := newAgainRig(t, newAgentRig(t), nil)
	engine := rig.h.engine(t)
	_, err := engine.RunFile(testItem, testProject, flowFile(t, againFlow(againCall("a", "")), againPrompt), modeOff())
	require.NoError(t, err)

	phases, err := startedPhases(engine.store(), dbos.WithFilterParentWorkflowID(testRun))
	require.NoError(t, err)

	id, in := phaseRows(t, engine, testRun)[0].ID, phases[0].PhaseInput

	free, err := engine.freePhaseID(id, in)
	require.NoError(t, err)
	require.Equal(t, id, free, "a replay finds the run of its step")

	in.taken = []string{id}
	free, err = engine.freePhaseID(id, in)
	require.NoError(t, err)
	require.Equal(t, id+"-again2", free)
}

func TestEndedAgent_AKeptRecordThatIsNoRecordIsRefused(t *testing.T) {
	t.Parallel()

	_, err := keptOr("no record", func() (stepResult, error) { return stepResult{}, errors.New("the step ran") })

	require.ErrorContains(t, err, "invalid character")
}

// TestEndedAgent_ASecondResumeKeepsTheCommitOfTheFirst holds the walk that stopped between the read and the commit of a finished call: the second resume drops a read and no commit.
func TestEndedAgent_ASecondResumeKeepsTheCommitOfTheFirst(t *testing.T) {
	t.Parallel()

	client := failedAtAnOutput(t)
	first := []dbos.StepInfo{
		{StepID: 1, StepName: phaseName, ChildWorkflowID: "phase-1"},
		{StepID: 2, StepName: "agent:a#1/read1", Output: `{"text":"done"}`},
		{StepID: 3, StepName: "agent:a#1/commit", Output: `{"text":"committed"}`},
	}

	require.NoError(t, client.addEnded(testRun, droppedAgents(first, 0)))
	require.NoError(t, client.addEnded(testRun, droppedAgents(first[:2], 0)))

	row, err := client.row(testRun)
	require.NoError(t, err)

	ended, err := endedAgentsOf(row)
	require.NoError(t, err)
	require.Equal(t, endedAgent{Run: testRun, Step: "agent:a#1/read1", Record: `{"text":"done"}`, Commit: `{"text":"committed"}`}, ended["phase-1"])
}

func TestEndedAgent_AStoreThatFailsStopsTheResumeBeforeItsRewind(t *testing.T) {
	t.Parallel()

	client := failedAtAnOutput(t)
	plain := client.flow
	kept := endedAgents{"phase-1": {Retry: true}}

	client.flow = (&forkFault{failList: 1}).over(plain)
	require.ErrorContains(t, client.addEnded(testRun, kept), "read workflow "+testRun)

	client.flow = (&forkFault{set: errors.New("the store failed")}).over(plain)
	require.ErrorContains(t, client.addEnded(testRun, kept), "keep the finished agent runs of run "+testRun+": the store failed")

	before, err := dbos.GetWorkflowSteps(plain, testRun)
	require.NoError(t, err)
	require.ErrorContains(t, client.reopen(testRun), "keep the finished agent runs of run "+testRun)
	require.ErrorContains(t, client.replayClosed(testRun, ""), "keep the finished agent runs of run "+testRun)

	client.flow = (&forkFault{failList: 1}).over(plain)
	_, err = client.keepAgents(testRun, before, 1)
	require.ErrorContains(t, err, "list the agent phases: the store failed", "a kept agent run with no place would be lost")

	after, err := dbos.GetWorkflowSteps(plain, testRun)
	require.NoError(t, err)
	require.Len(t, after, len(before), "the run keeps its steps")
}

func TestEndedAgent_ARowWithNoReadableRecordNamesTheRun(t *testing.T) {
	t.Parallel()

	client := failedAtAnOutput(t)
	require.NoError(t, dbos.SetWorkflowAttributes(client.flow, testRun, map[string]any{endedAttribute: 7}, dbos.WithMergeAttributes()))

	require.ErrorContains(t, client.addEnded(testRun, endedAgents{"phase-1": {}}), "read the finished agent runs of run "+testRun)
}

func TestEndedAgent_ALookupThatFailsNamesThePhase(t *testing.T) {
	t.Parallel()

	engine := newAgentRig(t).h.engine(t)
	in := PhaseInput{Call: "agent:a#2", finished: []string{"phase-1"}}

	_, err := (&Engine{ctx: &failingRead{Context: engine.ctx, at: 1}}).finishedPhaseID(in)
	require.ErrorContains(t, err, "read the finished phase phase-1: the store failed")

	id, err := (&Engine{ctx: engine.ctx}).finishedPhaseID(in)
	require.NoError(t, err)
	require.Empty(t, id, "a finished phase whose row is gone answers nothing")
}

// TestEndedAgent_ARecordWithNoAgentRunBeforeItNamesNone has a read whose agent run has no start in the records.
func TestEndedAgent_ARecordWithNoAgentRunBeforeItNamesNone(t *testing.T) {
	t.Parallel()

	steps := []dbos.StepInfo{{StepID: 1, StepName: phaseName}, {StepID: 2, StepName: "agent:a#1/read1"}, {StepID: 3, StepName: phaseName, ChildWorkflowID: "phase-3"}}

	require.Empty(t, agentRunBefore(steps, 1))
	require.Equal(t, "phase-3", agentRunBefore(steps, 3))
}

// TestEndedAgent_TheDeadlineOfAWaitReadsNoFailure has the two steps of a gather with a timeout: the deadline is a number, and only the wait reads the child.
func TestEndedAgent_TheDeadlineOfAWaitReadsNoFailure(t *testing.T) {
	t.Parallel()

	wait := dbos.StepInfo{StepName: gatherKind + "#1", Output: `{"outcomes":[{"item":"21","ok":false}]}`}
	deadline := dbos.StepInfo{StepName: gatherKind + "#1" + deadlineSuffix, Output: "1700000000000"}

	require.True(t, readsFailureOf(wait, "21"))
	require.False(t, readsFailureOf(wait, "22"))
	require.False(t, readsFailureOf(deadline, "21"))
}

// failedAtAnOutput returns a client of a store whose test run failed because its agent wrote no output file.
func failedAtAnOutput(t *testing.T) *Client {
	t.Helper()

	rig := newAgainRig(t, newAgentRig(t), map[string][]string{"12 a": {endNone}})
	_, client, _ := rig.fails(t, againFlow(againCall("a", "")), noFile)

	return client
}
