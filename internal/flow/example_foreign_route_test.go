package flow

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/preflight"
)

// foreignReviewMarker is a phrase of the prompt of the foreign review agent.
const foreignReviewMarker = "belongs to somebody else"

// routeRig is the example rig over a pull request that `author` wrote, in the state `state`. The forge shows the head of the rig for the pull request, and the foreign review agent writes the findings `findings`.
func routeRig(t *testing.T, author, state, findings string) (*agentRig, *shipWorld, string) {
	t.Helper()

	rig, file := exampleRig(t, func(int) string { return "approve" })
	world := &shipWorld{pull: preflightPull(t, rig.head, map[string]any{"author": map[string]any{"login": author}, "state": state})}
	rig.h.preflight = preflightOver{world}
	rig.h.forge.checks = PullChecks{Number: testPull, Head: rig.head}
	rig.h.forge.fetchHead = rig.head

	answered := rig.h.agents.result
	rig.h.agents.result = func(request AgentRequest) agent.Result {
		result := answered(request)
		if strings.Contains(request.Prompt, foreignReviewMarker) {
			rig.put(request.OutputFile, `{"findings":`+findings+`}`)
		}

		return result
	}

	return rig, world, file
}

// routeRun runs the entry pipeline of the example over a pull request that `author` wrote and that is open.
func routeRun(t *testing.T, author, findings string) (*agentRig, ItemResult) {
	t.Helper()

	rig, _, file := routeRig(t, author, "OPEN", findings)
	result, err := runPipeline(rig.h.engine(t), file)
	require.NoError(t, err, "a stop is a result and not an error")

	return rig, result
}

func reviewAgents(rig *agentRig) int {
	count := 0

	for _, request := range rig.h.agents.seen() {
		if strings.Contains(request.Prompt, foreignReviewMarker) {
			count++
		}
	}

	return count
}

func TestForeignRoute_AForeignPullRequestGetsOneReviewAtItsHead(t *testing.T) {
	t.Parallel()

	rig, _ := routeRun(t, "dev", foreignFindings)

	assert.Equal(t, 1, reviewAgents(rig), "the foreign review agent starts once")
	require.Len(t, rig.h.agents.seen(), 1, "no other agent starts: the pull request does not enter the lane")
	assert.Equal(t, rig.head, rig.h.agents.seen()[0].At, "the review agent opens the files of the pull request")
	require.Len(t, rig.h.forge.reviewed, 1, "one review is posted on the foreign pull request")
	assert.Contains(t, rig.h.forge.reviewed[0], "|"+rig.head+"|request_changes|", "the review stands at the head of the pull request and requests changes for a finding")
	assert.Contains(t, rig.h.forge.reviewed[0], "found 2 findings", "the review holds the count of the findings")
	assert.NotContains(t, rig.h.forge.reviewed[0], "the retry never stops", "the review holds no text of the agent")
}

func TestForeignRoute_AForeignReviewWithNoFindingIsAComment(t *testing.T) {
	t.Parallel()

	rig, _ := routeRun(t, "dev", "[]")

	require.Len(t, rig.h.forge.reviewed, 1)
	assert.Contains(t, rig.h.forge.reviewed[0], "|"+rig.head+"|comment|")
}

func TestForeignRoute_TheForeignRunReturnsReasonForeignAndNoApprovedHead(t *testing.T) {
	t.Parallel()

	_, result := routeRun(t, "dev", foreignFindings)

	value := childOf(t, result)

	assert.Equal(t, "foreign", value.Reason, "the queue reads the reason as a foreign review")
	assert.False(t, value.Approved, "a foreign pull request is never approved for landing")
	assert.Empty(t, value.Head, "no head is offered to the landing")
	assert.Equal(t, testPull, value.PR)
	require.Len(t, value.Findings, 2, "the value carries the findings of the review")
	assert.Equal(t, "fix not proven", value.Findings[0]["class"])
	assert.Nil(t, result.Stopped, "the run is not a stop")
}

// The schema of the output findings is checked by the engine, so a value that does not fit it ends the run and no review is posted.
func TestForeignRoute_FindingsThatDoNotFitTheSchemaStopTheRunAndPostNoReview(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"a class that is no heading":      `[{"id":"f-1","severity":"P1","path":"a.go","text":"t","class":"style"}]`,
		"a severity that is no level":     `[{"id":"f-1","severity":"P9","path":"a.go","text":"t","class":"dead code"}]`,
		"a field of the wrong type":       `[{"id":1,"severity":["P1"],"path":null,"text":{},"class":"dead code"}]`,
		"an object in place of a list":    `{"id":"f-1"}`,
		"an entry that is no object":      `["f-1"]`,
		"an entry without a class":        `[{"id":"f-1","severity":"P1","path":"a.go","text":"t"}]`,
		"a text in place of a JSON value": `"[]"`,
	}

	for name, findings := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig, _, file := routeRig(t, "dev", "OPEN", findings)

			_, err := runPipeline(rig.h.engine(t), file)

			require.ErrorContains(t, err, `the output "findings" does not fit its schema`, "the engine refuses the output for its shape and for no other cause")
			assert.Empty(t, rig.h.forge.reviewed, "no review is posted for findings that the schema refuses")
		})
	}
}

// The review stands at the head that the agent read. An author who pushes after the fetch moves the head that the forge shows, and the review still names the fetched head.
func TestForeignRoute_TheReviewNamesTheFetchedHeadAndNotAHeadPushedAfterTheFetch(t *testing.T) {
	t.Parallel()

	rig, _, file := routeRig(t, "dev", "OPEN", foreignFindings)
	moved := strings.Repeat("b", len(rig.head))
	require.NotEqual(t, rig.head, moved)

	answered := rig.h.agents.result
	rig.h.agents.result = func(request AgentRequest) agent.Result {
		if strings.Contains(request.Prompt, foreignReviewMarker) {
			rig.h.forge.mu.Lock()
			rig.h.forge.checks = PullChecks{Number: testPull, Head: moved}
			rig.h.forge.mu.Unlock()
		}

		return answered(request)
	}

	_, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	require.Len(t, rig.h.forge.reviewed, 1)
	assert.Contains(t, rig.h.forge.reviewed[0], "|"+rig.head+"|", "the review names the head that the fetch returned")
	assert.NotContains(t, rig.h.forge.reviewed[0], moved, "the review never names the head that the author pushed after the fetch")
}

func TestForeignRoute_AnOwnPullRequestStartsTheOwnerLaneAndNoForeignReview(t *testing.T) {
	t.Parallel()

	rig, result := routeRun(t, "owner", "[]")

	assert.Zero(t, reviewAgents(rig), "the foreign review agent does not start for an own pull request")
	assert.NotEmpty(t, rig.h.agents.seen(), "the owner lane starts its agents")
	assert.True(t, childOf(t, result).Approved, "the owner lane approves as before")
	assert.Empty(t, rig.h.forge.reviewed, "an own item posts no review")
}

func TestForeignRoute_AnOwnLoginThatDiffersInCaseOnlyIsOwn(t *testing.T) {
	t.Parallel()

	rig, result := routeRun(t, "OWNER", "[]")

	assert.Zero(t, reviewAgents(rig))
	assert.True(t, childOf(t, result).Approved)
}

func TestForeignRoute_AnItemWithNoPullRequestStartsTheOwnerLane(t *testing.T) {
	t.Parallel()

	rig, file := exampleRig(t, func(int) string { return "approve" })

	result, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	assert.Zero(t, reviewAgents(rig))
	assert.True(t, childOf(t, result).Approved)
}

// answerTheFollowUp sets the queue and the tracker fakes that the follow-up reads. The engine takes them when it starts, so the test calls this before it makes the engine.
func answerTheFollowUp(rig *agentRig) *fakeWriter {
	writer := newFakeWriter()
	rig.h.queue, rig.h.writer = &fakeQueue{states: map[int]string{testPull: "MERGED"}}, writer

	return writer
}

// mergeTheForeignPull makes the pull request of the rig merged.
func mergeTheForeignPull(t *testing.T, rig *agentRig, world *shipWorld) {
	t.Helper()

	world.pull = preflightPull(t, rig.head, map[string]any{"author": map[string]any{"login": "dev"}, "state": "MERGED"})
	rig.setRound("base", "integration")
}

func TestForeignRoute_AMergedPullRequestWithRecordedFindingsFilesOneFollowUpIssue(t *testing.T) {
	t.Parallel()

	rig, world, file := routeRig(t, "dev", "OPEN", foreignFindings)
	writer := answerTheFollowUp(rig)
	engine := rig.h.engine(t)

	_, err := runPipeline(engine, file)
	require.NoError(t, err)

	mergeTheForeignPull(t, rig, world)
	agentsBefore := len(rig.h.agents.seen())

	result, err := runPipeline(engine, file)
	require.NoError(t, err)

	require.Len(t, writer.created, 1, "one issue is filed")
	assert.Equal(t, []string{"foreign:o/r:" + strconv.Itoa(testPull)}, createdKeys(writer), "the key holds the repository and the number")
	assert.Contains(t, writer.created[0], "Open findings: 2.")
	assert.Len(t, rig.h.agents.seen(), agentsBefore, "the second visit starts no agent")
	assert.Len(t, rig.h.forge.reviewed, 1, "the second visit posts no second review")

	value := childOf(t, result)

	assert.Equal(t, "followed-up", value.Reason, "the value is not a foreign review any more, so the queue offers the item no more")
	assert.Empty(t, value.Findings)
	assert.Empty(t, value.Head)

	// A third visit finds the last run followed up: the lane stops it as merged and files nothing.
	third, err := runPipeline(engine, file)
	require.NoError(t, err)
	require.NotNil(t, third.Stopped)
	assert.Len(t, writer.created, 1, "a later visit files no second issue")
}

func TestForeignRoute_AMergedPullRequestWithNoRecordedFindingStopsAsMergedAndFilesNothing(t *testing.T) {
	t.Parallel()

	rig, world, file := routeRig(t, "dev", "OPEN", "[]")
	writer := answerTheFollowUp(rig)
	engine := rig.h.engine(t)

	_, err := runPipeline(engine, file)
	require.NoError(t, err)

	mergeTheForeignPull(t, rig, world)

	result, err := runPipeline(engine, file)
	require.NoError(t, err)

	require.NotNil(t, result.Stopped, "the lane stops the merged pull request")
	assert.Contains(t, result.Stopped.Output, "MERGED")
	assert.Empty(t, writer.created, "no finding is open, so nothing is filed")
}

func TestForeignRoute_AMergedPullRequestWithNoEarlierRunStopsAsMerged(t *testing.T) {
	t.Parallel()

	rig, world, file := routeRig(t, "dev", "MERGED", "[]")
	writer := answerTheFollowUp(rig)
	mergeTheForeignPull(t, rig, world)

	result, err := runPipeline(rig.h.engine(t), file)
	require.NoError(t, err)

	require.NotNil(t, result.Stopped)
	assert.Empty(t, writer.created)
	assert.Zero(t, reviewAgents(rig))
}

// A foreign pull request that the intake of the lane stops gets no review: the route runs the same checks before the agent.
func TestForeignRoute_AForeignPullRequestThatTheIntakeStopsGetsNoReview(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		over map[string]any
		step string
		stop codeOfStop
	}{
		"a draft":                    {map[string]any{"isDraft": true}, "claim_stop:route-intake", stopDraft},
		"a pull request with a hold": {map[string]any{"labels": []any{map[string]any{"name": "hold"}}}, "claim_stop:route-intake", stopHeld},
		"another base":               {map[string]any{"baseRefName": "main"}, "preflight:route-intake", preflight.BaseChanged},
	}

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig, world, file := routeRig(t, "dev", "OPEN", foreignFindings)
			world.pull = preflightPull(t, rig.head, mergeOver(c.over, map[string]any{"author": map[string]any{"login": "dev"}, "state": "OPEN"}))

			result, err := runPipeline(rig.h.engine(t), file)

			require.NoError(t, err, "a stop is a result and not an error")
			require.NotNil(t, result.Stopped)
			assert.Equal(t, c.step, result.Stopped.Step)
			assert.Equal(t, c.stop.Code(), result.Stopped.RC)
			assert.Empty(t, rig.h.agents.seen(), "a stop starts no agent")
			assert.Empty(t, rig.h.forge.reviewed, "a stop posts no review")
		})
	}
}

// mergeOver returns the first map with the keys of the second added where the first has none.
func mergeOver(first, second map[string]any) map[string]any {
	merged := map[string]any{}
	maps.Copy(merged, second)
	maps.Copy(merged, first)

	return merged
}

// A foreign pull request that was closed after a review with findings gets no follow-up: only a merged one owns its findings.
func TestForeignRoute_AClosedPullRequestAfterARecordedReviewStopsAndFilesNothing(t *testing.T) {
	t.Parallel()

	rig, world, file := routeRig(t, "dev", "OPEN", foreignFindings)
	writer := newFakeWriter()
	rig.h.queue, rig.h.writer = &fakeQueue{states: map[int]string{testPull: "CLOSED"}}, writer
	engine := rig.h.engine(t)

	_, err := runPipeline(engine, file)
	require.NoError(t, err)

	world.pull = preflightPull(t, rig.head, map[string]any{"author": map[string]any{"login": "dev"}, "state": "CLOSED"})

	result, err := runPipeline(engine, file)
	require.NoError(t, err)

	require.NotNil(t, result.Stopped, "the lane stops the closed pull request")
	assert.Contains(t, result.Stopped.Output, "CLOSED")
	assert.Empty(t, writer.created, "a closed pull request files no follow-up")
}

// resumedRouteRun starts the entry pipeline over an own pull request and stops the engine while the plan agent holds, which is after the route. With `before` set, the example file of that first start is the file before the route existed (the patched call false).
// The run then moves onto the file as it is and ends. It returns the names of its steps.
func resumedRouteRun(t *testing.T, before bool) []string {
	t.Helper()

	rig, _, file := routeRig(t, "owner", "OPEN", "[]")

	guard := ""
	if before {
		guard = `if patched("foreign-route"):`
	}

	return resumedPipelineRun(t, rig, file, guard, "if False:")
}

// resumedPipelineRun is resumedRouteRun for any patched call of the entry pipeline: the first start runs the example file with the text `guard` replaced by `old`. An empty guard starts the file as it is.
func resumedPipelineRun(t *testing.T, rig *agentRig, file, guard, old string) []string {
	t.Helper()

	h := rig.h

	current, err := os.ReadFile(filepath.Clean(file))
	require.NoError(t, err)

	if guard != "" {
		earlier := strings.Replace(string(current), guard, old, 1)
		require.NotEqual(t, string(current), earlier, "the example holds the patched call")
		require.NoError(t, os.WriteFile(file, []byte(earlier), 0o600)) //nolint:gosec // the example copy of this test
	}

	h.agents.hangAt = 1 // the plan agent is the first agent of the lane, and it holds, so the run is open after the route

	stopCtx, stop := context.WithCancel(t.Context())
	first, err := NewEngine(stopCtx, h.opts, h.deps())
	require.NoError(t, err)
	require.NoError(t, first.Launch())

	in, err := pinnedInput(first.checker, testItem, testProject, file, modeOff())
	require.NoError(t, err)

	in.Entry = "pipeline"

	go func() { _, _ = first.run(in) }() //nolint:errcheck // the stop of the engine ends the run, and the test reads the store

	waitOn(t, conditionOf(runOfEngine(t, first), func() bool { return len(h.agents.seen()) >= 1 }))
	stop()
	require.NoError(t, first.Shutdown(t.Context()))
	expireLease(h)

	require.NoError(t, os.WriteFile(file, current, 0o600)) //nolint:gosec // the example copy of this test

	h.agents.hangAt = 0
	require.NoError(t, h.client(t, testVersion).ResumeOnThisFile(testItem))

	engine := h.engine(t)

	waitOn(t, conditionOf(runOfEngine(t, engine), func() bool {
		last, found, readErr := latestRun(engine.store(), testItem)

		return readErr == nil && found && last.terminal()
	}))

	last, found, err := latestRun(engine.store(), testItem)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, runDone, stateOf(last.Status.Status), "the run ends done: %v", last.Status.Error)

	return stepNamesOf(t, engine, testRun)
}

func TestForeignRoute_ARunOfTheOldFileThatPassedTheRoutePointResumesWithNoRoute(t *testing.T) {
	t.Parallel()

	names := resumedRouteRun(t, true)

	assert.Zero(t, countPrefixed(names, "pr_read:route#"), "a run that passed the point recorded no read of the route: %v", names)
	assert.Zero(t, countPrefixed(names, "DBOS.patch-foreign-route"), "a run that passed the point records no marker: %v", names)
}

func TestForeignRoute_ARunOfTheCurrentFileKeepsItsRouteOnResume(t *testing.T) {
	t.Parallel()

	names := resumedRouteRun(t, false)

	assert.Equal(t, 1, countPrefixed(names, "pr_read:route#"), "the run read the route once, and the resume replays it: %v", names)
}

// The head of a foreign pull request comes to the item folder through the engine and never through a command step, which a foreign run sends to a host with no item folder.
func TestForeignRoute_TheEngineFetchesTheForeignHeadAndNoCommandRuns(t *testing.T) {
	t.Parallel()

	rig, result := routeRun(t, "dev", "[]")

	assert.Equal(t, []string{testProject + "|" + testItem + "|" + strconv.Itoa(testPull)}, rig.h.forge.fetched, "the engine fetches the head of the pull request once")

	for _, request := range rig.h.commands.requests {
		assert.NotContains(t, strings.Join(request.Run, " "), "refs/pull", "no command step fetches the head in a foreign run")
	}

	assert.Equal(t, "foreign", childOf(t, result).Reason)
}

// A fetch that fails ends the run before the review agent starts, so no review is posted on a head that the agent never read.
func TestForeignRoute_AFetchThatFailsStartsNoReviewAgentAndPostsNoReview(t *testing.T) {
	t.Parallel()

	rig, _, file := routeRig(t, "dev", "OPEN", "[]")
	rig.h.forge.fetchErr = errFake

	_, err := runPipeline(rig.h.engine(t), file)

	require.ErrorIs(t, err, errFake)
	assert.Zero(t, reviewAgents(rig))
	assert.Empty(t, rig.h.forge.reviewed)
}
