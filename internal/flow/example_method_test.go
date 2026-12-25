package flow

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
)

// These tests run the example file and hold rules of the method that examples/remediation/CONFORMANCE.md lists.

// callsOf returns the requests whose agent call has the given name, in the order they started.
func callsOf(requests []AgentRequest, name string) []AgentRequest {
	return slices.DeleteFunc(slices.Clone(requests), func(r AgentRequest) bool {
		return !strings.HasPrefix(r.Call, "agent:"+name+"#")
	})
}

func TestExampleMethod_ThePlanAndTheImplementStepsStartWithNoEarlierSession(t *testing.T) {
	t.Parallel()

	rig, file := exampleRig(t, func(int) string { return "approve" })

	_, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)

	for _, name := range []string{"plan", "implement"} {
		calls := callsOf(rig.h.agents.seen(), name)
		require.Len(t, calls, 1, "the run has one %s step", name)
		assert.Empty(t, calls[0].Resume, "the %s step starts from files, in a fresh session", name)
	}
}

func TestExampleMethod_EveryAgentStepNamesItsModel(t *testing.T) {
	t.Parallel()

	rig, file := exampleRig(t, func(review int) string {
		if review == 1 {
			return "changes"
		}

		return "approve"
	})

	_, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)

	requests := rig.h.agents.seen()
	require.NotEmpty(t, requests)

	for _, request := range requests {
		assert.NotEmpty(t, request.Model, "the step %s names no model", request.Call)
	}
}

func TestExampleMethod_AFindingGoesToTheSessionOfTheAuthorAndNoReviewIsPostedOnOurPullRequest(t *testing.T) {
	t.Parallel()

	const authorSession = "session-of-the-author"

	rig, file := exampleRig(t, func(review int) string {
		if review == 1 {
			return "changes"
		}

		return "approve"
	})

	answer := rig.h.agents.result
	rig.h.agents.result = func(request AgentRequest) agent.Result {
		result := answer(request)
		if strings.HasPrefix(request.Call, "agent:implement#") {
			result.Session = authorSession
		}

		return result
	}

	_, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)

	requests := rig.h.agents.seen()
	fix := slices.IndexFunc(requests, func(r AgentRequest) bool { return strings.HasPrefix(r.Call, "agent:fix-scoped-") })
	require.GreaterOrEqual(t, fix, 0, "the review with changes starts a fix")
	assert.Equal(t, authorSession, requests[fix].Resume, "the fix goes on in the session that wrote the code")
	assert.Empty(t, rig.h.forge.reviewed, "our own pull request gets no posted review")
}

func TestExampleMethod_NoStepWritesTheClaimToTheTracker(t *testing.T) {
	t.Parallel()

	rig, file := exampleRig(t, func(int) string { return "approve" })
	writer := newFakeWriter()
	rig.h.writer = writer

	_, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)

	for _, note := range slices.Concat(writer.notes, rig.h.forge.notes, rig.h.forge.reviewed) {
		assert.NotContains(t, strings.ToLower(note), "claim", "the lock stays in the claim store")
	}
}

func TestExampleMethod_AHumanCoAuthorLineDoesNotStopTheMerge(t *testing.T) {
	t.Parallel()

	rig, forge := landingRound(t, map[string]any{"body": "Fix the cache.\n\nCo-Authored-By: Pat Doe <pat@example.com>"})
	one := forge.worlds["1"]

	_, err := rig.run(t)

	require.NoError(t, err)
	require.Len(t, one.writes, 1, "item 1 lands: %s", forge.said("1"))
	assert.Contains(t, one.writes[0], rig.heads["1"])
	assert.Empty(t, heldOf(rig.writer))
}
