package flow

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
)

func alwaysChanges(int) string { return "changes" }

func sameMechanism(int) string { return "internal/x/loop.go:retry" }

func noFindings(int) string { return "[]" }

func TestExample_TheThirdRoundOnOneMechanismRunsTheDesignStepAndAReplaceEndsTheLoop(t *testing.T) {
	t.Parallel()

	rig, file := exampleRigWithDesign(t, alwaysChanges, noFindings, sameMechanism, `{"decision":"replace","reason":"the framework already retries"}`)
	writer := newFakeWriter()
	rig.h.writer = writer

	result, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	assert.Equal(t, []string{"opus", "sonnet", "opus", "sonnet", "opus", "sonnet", "opus", "opus", "opus"}, rig.models(),
		"plan, implement, three scoped reviews with two fixes, the full review of candidate 1, then the design step before the next fix, and no third fix")
	assert.Equal(t, []string{testProject + "|" + testItem + "|hold"}, writer.statuses)
	require.Len(t, writer.notes, 1)
	assert.Contains(t, writer.notes[0], "replace")
	assert.Contains(t, writer.notes[0], "the framework already retries")
	assert.False(t, childOf(t, result).Approved)
}

func TestExample_TheLanesOfTheItemCarryTheLabelsOfTheLoop(t *testing.T) {
	t.Parallel()

	rig, file := exampleRigWithDesign(t, alwaysChanges, noFindings, sameMechanism, `{"decision":"replace","reason":"the framework already retries"}`)
	rig.h.writer = newFakeWriter()

	_, err := runPipeline(rig.h.engine(t), file)
	require.NoError(t, err)

	lanes, err := rig.h.client(t, testVersion).Lanes(testItem)
	require.NoError(t, err)

	var kinds []string
	for _, lane := range lanes.Lanes {
		kinds = append(kinds, lane.Label)
	}

	assert.Equal(t, []string{"domain audit", "plan", "implement", "implement-sweep", "review 1/24", "fix 1/18", "review 2/24", "fix 2/18", "review 3/24", "review 4/24", "design"}, kinds,
		"each step before the loop names itself, the steps of the loop carry its label, and the design step is labeled design")
}

func TestExample_ADeleteDecisionAlsoEndsTheLoop(t *testing.T) {
	t.Parallel()

	rig, file := exampleRigWithDesign(t, alwaysChanges, noFindings, sameMechanism, `{"decision":"delete","reason":"nothing needs it"}`)
	rig.h.writer = newFakeWriter()

	_, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	assert.Len(t, rig.models(), 9, "the loop ends at the design step")
}

func TestExample_AKeepDecisionRunsTheFixWithTheReasonAndDoesNotAskAgainForThatMechanism(t *testing.T) {
	t.Parallel()

	rig, file := exampleRigWithDesign(t, func(review int) string {
		if review <= 5 {
			return "changes"
		}

		return "approve"
	}, noFindings, sameMechanism, `{"decision":"keep","reason":"the retry is the smallest part"}`)

	_, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	assert.Equal(t, []string{"opus", "sonnet", "opus", "sonnet", "opus", "sonnet", "opus", "opus", "opus", "sonnet", "opus", "sonnet", "opus", "opus"}, rig.models(),
		"candidate 1 has two fixes on the mechanism; the design step runs once before the first fix of candidate 2, and the scoped review after that fix gets a plain fix")

	requests := rig.h.agents.requests
	assert.Contains(t, requests[10].Prompt, "the retry is the smallest part", "the fix after the design step gets the reason")
	assert.NotContains(t, requests[12].Prompt, "the retry is the smallest part", "a later fix on the same mechanism is a plain fix")
}

func TestExample_FindingsOnDifferentMechanismsKeepTheNormalFixRounds(t *testing.T) {
	t.Parallel()

	rig, file := exampleRigWithDesign(t, func(review int) string {
		if review <= 3 {
			return "changes"
		}

		return "approve"
	}, noFindings, func(review int) string { return []string{"", "a.go", "b.go", "c.go", "d.go"}[review] }, `{"decision":"replace","reason":"unused"}`)

	_, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	assert.Equal(t, []string{"opus", "sonnet", "opus", "sonnet", "opus", "sonnet", "opus", "opus"}, rig.models(), "no design step: no mechanism had two fixes, and the full review approved")
}

func TestExample_AnEmptyMechanismNeverCountsAsOneMechanism(t *testing.T) {
	t.Parallel()

	rig, file := exampleRigWithDesign(t, func(review int) string {
		if review <= 3 {
			return "changes"
		}

		return "approve"
	}, noFindings, func(int) string { return " " }, `{"decision":"replace","reason":"unused"}`)

	_, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	assert.Equal(t, []string{"opus", "sonnet", "opus", "sonnet", "opus", "sonnet", "opus", "opus"}, rig.models(), "no design step after two fixes on the blank mechanism")
}

func TestExample_WithoutADesignPromptAReviewThatWritesNoMechanismPassesTheLoop(t *testing.T) {
	t.Parallel()

	rig, file := exampleRigWithDesign(t, func(review int) string {
		if review == 1 {
			return "changes"
		}

		return "approve"
	}, noFindings, nil, "")
	withoutDesignPrompt(t, file)

	_, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	assert.Equal(t, []string{"opus", "sonnet", "opus", "sonnet", "opus", "opus"}, rig.models(), "plan, implement, scoped review, fix, scoped review, full review")
}

func TestExample_TheCounterKeysOnTheFileSoAFunctionSuffixDoesNotSplitIt(t *testing.T) {
	t.Parallel()

	// The fixes answer reviews 1 and 2; the full review, review 4, names the mechanism that the design step judges.
	rig, file := exampleRigWithDesign(t, alwaysChanges, noFindings, func(review int) string { return []string{"", "a.go", "a.go:f", "b.go", "a.go : g"}[review] }, `{"decision":"replace","reason":"unused"}`)
	rig.h.writer = newFakeWriter()

	_, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	assert.Equal(t, []string{"opus", "sonnet", "opus", "sonnet", "opus", "sonnet", "opus", "opus", "opus"}, rig.models(), "the full review of candidate 1 reaches the design step")
}

func TestExample_ADesignStepThatFailsFailsTheRunAndIsNotReadAsKeep(t *testing.T) {
	t.Parallel()

	rig, file := exampleRigWithDesign(t, alwaysChanges, noFindings, sameMechanism, `{"decision":"keep","reason":"x"}`)
	inner := rig.h.agents.result
	rig.h.agents.result = func(request AgentRequest) agent.Result {
		result := inner(request)
		if strings.Contains(request.Prompt, designMarker) {
			result.Outcome = agent.OutcomeTimedOut
		}

		return result
	}

	_, err := runPipeline(rig.h.engine(t), file)

	require.Error(t, err)
	assert.Equal(t, []string{"opus", "sonnet", "opus", "sonnet", "opus", "sonnet", "opus", "opus", "opus"}, rig.models(), "the design step is the last agent call: no fix follows it")
}

func TestExample_ADesignStepThatChangedTheFolderStopsTheRun(t *testing.T) {
	t.Parallel()

	rig, file := exampleRigWithDesign(t, alwaysChanges, noFindings, sameMechanism, `{"decision":"keep","reason":"x"}`)
	inner := rig.h.agents.result
	rig.h.agents.result = func(request AgentRequest) agent.Result {
		result := inner(request)
		if strings.Contains(request.Prompt, designMarker) {
			rig.put(filepath.Join(rig.dir, "edited.txt"), "a shell write of the design step")
			gitIn(t, rig.dir, "add", "edited.txt")
		}

		return result
	}

	_, err := runPipeline(rig.h.engine(t), file)

	require.ErrorContains(t, err, "the design step changed the item folder")
}

func TestExample_ADecisionThatIsNotListedStopsTheRun(t *testing.T) {
	t.Parallel()

	rig, file := exampleRigWithDesign(t, alwaysChanges, noFindings, sameMechanism, `{"decision":"rewrite","reason":"x"}`)

	_, err := runPipeline(rig.h.engine(t), file)

	require.ErrorContains(t, err, "rewrite")
}

// dependencyFor makes the reviews up to `through` blame the dependency `name`, and the later reviews blame none.
func dependencyFor(name string, through int) func(review int) string {
	return func(review int) string {
		if review <= through {
			return name
		}

		return ""
	}
}

// designSteps counts the design steps that the rig ran.
func designSteps(rig *agentRig) int {
	count := 0

	for _, request := range rig.h.agents.requests {
		if strings.Contains(request.Prompt, designMarker) {
			count++
		}
	}

	return count
}

func fileOfReview(review int) string {
	return []string{"", "internal/x/a.go", "internal/x/b.go", "internal/x/c.go"}[min(review, 3)]
}

// withoutDesignPrompt rewrites the workflow of the example so that it opts out of the design round, and nothing else.
func withoutDesignPrompt(t *testing.T, file string) {
	t.Helper()

	root, err := os.OpenRoot(filepath.Dir(file))
	require.NoError(t, err)

	t.Cleanup(func() { require.NoError(t, root.Close()) })

	source, err := root.ReadFile("workflow.star")
	require.NoError(t, err)

	plain := strings.Replace(string(source), `, design_prompt = "prompts/design.md"`, "", 1)
	require.NotEqual(t, string(source), plain, "the example opts into the design round")
	require.NoError(t, root.WriteFile("workflow.star", []byte(plain), 0o600))
}

func TestDependencyRoute_AFindingThatBlamesADependencyRunsTheDesignStepBeforeTheFirstFix(t *testing.T) {
	t.Parallel()

	rig, file := exampleRigWithDesign(t, changesThrough(1), noFindings, fileOfReview, `{"decision":"replace","reason":"the library has a retry"}`)
	rig.h.writer = newFakeWriter()
	rig.dependencies = dependencyFor("golang.org/x/net", 1)

	_, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	assert.Equal(t, []string{"opus", "sonnet", "opus", "opus"}, rig.models(), "plan, implement, the scoped review that blames the dependency, then the design step and no fix")
	assert.Contains(t, rig.h.agents.requests[len(rig.h.agents.requests)-1].Prompt, "The dependency: golang.org/x/net", "the design step gets the name of the dependency on its own line, not only as the mechanism")
}

func TestDependencyRoute_AFindingThatBlamesNoDependencyRunsTheFix(t *testing.T) {
	t.Parallel()

	rig, file := exampleRigWithDesign(t, changesThrough(1), noFindings, fileOfReview, `{"decision":"replace","reason":"unused"}`)
	rig.dependencies = dependencyFor("", 0)

	_, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	assert.Equal(t, []string{"opus", "sonnet", "opus", "sonnet", "opus", "opus"}, rig.models(), "plan, implement, review, fix, review, full review: no design step")
}

func TestDependencyRoute_WithNoDesignPromptAFindingThatBlamesADependencyRunsTheFix(t *testing.T) {
	t.Parallel()

	rig, file := exampleRigWithDesign(t, changesThrough(1), noFindings, nil, "")
	rig.dependencies = dependencyFor("golang.org/x/net", 1)
	withoutDesignPrompt(t, file)

	_, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	assert.Equal(t, []string{"opus", "sonnet", "opus", "sonnet", "opus", "opus"}, rig.models(), "no design step in the workflow: the finding goes to the fix")
}

func TestDependencyRoute_AKeepDecisionSendsTheNextFindingOnTheSameDependencyToTheFix(t *testing.T) {
	t.Parallel()

	rig, file := exampleRigWithDesign(t, changesThrough(2), noFindings, fileOfReview, `{"decision":"keep","reason":"the dependency is the smallest part"}`)
	rig.dependencies = dependencyFor("golang.org/x/net", 2)

	_, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	assert.Equal(t, []string{"opus", "sonnet", "opus", "opus", "sonnet", "opus", "sonnet", "opus", "opus"}, rig.models(),
		"plan, implement, review 1, design once, fix, review 2 on the same dependency, a plain fix, review 3 approves, the full review")
}

func TestDependencyRoute_ADependencyFindingOnAMechanismThatTheRepeatedRuleAlsoSendsRunsTheDesignStepOnce(t *testing.T) {
	t.Parallel()

	// The dependency name here equals the mechanism, so both rules use one key: the design step runs once for that key, whichever rule asks first.
	rig, file := exampleRigWithDesign(t, changesThrough(4), noFindings, func(int) string { return "go.mod" }, `{"decision":"keep","reason":"sound"}`)
	rig.dependencies = func(review int) string {
		if review == 4 {
			return "go.mod"
		}

		return ""
	}

	_, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	assert.Equal(t, 1, designSteps(rig), "one design step for the mechanism go.mod, from the repeated-mechanism rule or the dependency rule, never both")
}

func TestDependencyRoute_AKeepForADependencyThatIsNotTheFileDoesNotCoverTheFile(t *testing.T) {
	t.Parallel()

	// Reviews 1 and 2 give two fixes on a.go, and review 3 approves. Review 4 is the full review and blames golang.org/x/net, a name that is not a.go. Review 5 is a plain review of a.go.
	rig, file := exampleRigWithDesign(t, func(review int) string {
		if review == 3 || review > 5 {
			return "approve"
		}

		return "changes"
	}, noFindings, func(int) string { return "a.go" }, `{"decision":"keep","reason":"x"}`)
	rig.dependencies = func(review int) string {
		if review == 4 {
			return "golang.org/x/net"
		}

		return ""
	}

	_, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	assert.Equal(t, 2, designSteps(rig), "the dependency gets one design step in review 4, and its keep does not cover a.go, which gets its own in review 5")
}

func TestDependencyRoute_ADependencyNamedWithAnEmptyMechanismStillRunsTheDesignStep(t *testing.T) {
	t.Parallel()

	rig, file := exampleRigWithDesign(t, changesThrough(1), noFindings, func(int) string { return "" }, `{"decision":"replace","reason":"the library has a retry"}`)
	rig.h.writer = newFakeWriter()
	rig.dependencies = dependencyFor("golang.org/x/net", 1)

	_, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	assert.Equal(t, []string{"opus", "sonnet", "opus", "opus"}, rig.models(), "the dependency name is the mechanism, so the blamed review goes to the design step")
}

func TestDependencyRoute_ADependencyFindingOfTheLastFullReviewEndsTheLoopWithNoDesignStep(t *testing.T) {
	t.Parallel()

	// One candidate: the scoped review of the implementer approves, and the full review blames the dependency. No fix slot follows, so no design step runs.
	rig, file := exampleRigWithDesign(t, func(review int) string {
		if review == 2 {
			return "changes"
		}

		return "approve"
	}, noFindings, fileOfReview, `{"decision":"replace","reason":"unused"}`)
	rig.dependencies = dependencyFor("golang.org/x/net", 2)
	loop := libraryLoop(rig.head, `, design_prompt = "prompts/design.md", rounds = 1`)
	loop = strings.Replace(loop, "def main(item):", "def pipeline(item):", 1)
	loop = strings.Replace(loop, "    review_fix(item", "    loop = review_fix(item", 1)
	loop += "    return {\"exhausted\": loop.exhausted}\n\ndef main(item):\n    return pipeline(item)\n"
	require.NoError(t, os.WriteFile(file, []byte(loop), 0o600))

	result, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	assert.JSONEq(t, `{"exhausted":true}`, string(result.Value), "the dependency finding at the cap ends the loop exhausted")
	assert.Equal(t, []string{"opus", "opus"}, rig.models(), "the scoped review and the full review of the one candidate")
	assert.Zero(t, designSteps(rig), "a design step comes before a fix, and the cap leaves no fix")
}

func TestDependencyRoute_AFindingThatBlamesADependencyInTheFullReviewRunsTheDesignStepBeforeTheNextCandidateFix(t *testing.T) {
	t.Parallel()

	// Review 1 is the scoped review of the implementer and approves. Review 2 is the full review of candidate 1, and it blames the dependency.
	rig, file := exampleRigWithDesign(t, func(review int) string {
		if review == 2 {
			return "changes"
		}

		return "approve"
	}, noFindings, fileOfReview, `{"decision":"replace","reason":"the library has a retry"}`)
	rig.h.writer = newFakeWriter()
	rig.dependencies = dependencyFor("golang.org/x/net", 2)

	_, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	assert.Equal(t, []string{"opus", "sonnet", "opus", "opus", "opus"}, rig.models(), "plan, implement, the scoped review, the full review that blames the dependency, then the design step and no fix")
	assert.Equal(t, 1, designSteps(rig))
}
