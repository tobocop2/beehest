package flow

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
)

// commandsWith returns the commands that the rig ran for which keep is true.
func commandsWith(rig *roundRig, keep func(CommandRequest) bool) []CommandRequest {
	var found []CommandRequest

	for _, request := range rig.h.commands.requests {
		if keep(request) {
			found = append(found, request)
		}
	}

	return found
}

func TestExampleUses_TheDraftPullRequestCarriesTheBodyOfTheItem(t *testing.T) {
	t.Parallel()

	rig, file := exampleRig(t, func(int) string { return "approve" })

	_, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	require.Len(t, rig.h.forge.opened, 1)
	assert.Contains(t, rig.h.forge.opened[0], "|a title|a body\n\nCloses #12|integration|")
}

// A full fix keeps the line Closes that the draft opened with, and a part changes it to Refs, on the trunk and off it. The words of the draft hold no keyword with a named repository off the trunk.
func TestExample_TheClosingLineFollowsTheReviewAndNamedClosingKeywordsAreForbiddenOffTheTrunk(t *testing.T) {
	t.Parallel()

	for _, base := range []string{"main", "integration"} {
		for _, part := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s part=%t", base, part), func(t *testing.T) {
				t.Parallel()

				rig, file := exampleRig(t, func(int) string { return "approve" })
				rig.h.writer = newFakeWriter()
				setRoundOf(&rig.project, "base", base)
				rig.baseAt(t, base)

				line := "Closes #12"
				if part {
					rig.partial, line = []string{testItem}, "Refs #12"
				}

				result, err := runPipeline(rig.h.engine(t), file)

				require.NoError(t, err)
				require.Len(t, rig.h.forge.opened, 1)
				assert.Contains(t, rig.h.forge.opened[0], "|a title|a body\n\nCloses #12|"+base+"|")

				child := childOf(t, result)
				assert.True(t, child.Approved)

				if !part {
					assert.Empty(t, rig.h.forge.editAsked, "the line is right already")
					assert.Equal(t, []int{12}, child.Closes)

					return
				}

				require.Len(t, rig.h.forge.editAsked, 1)
				assert.Equal(t, "a body\n\n"+line, rig.h.forge.editAsked[0].Body)
				assert.Empty(t, child.Closes)
				require.Len(t, rig.h.forge.notes, 1)
				assert.Contains(t, rig.h.forge.notes[0], "The review says that this change fixes a part of the item, so the item stays open.")
			})
		}
	}
}

// The draft holds the words of the implement step, so a closing keyword in the text of the item closes no issue, on the trunk or off it.
func TestExampleUses_AClosingKeywordInTheBodyOfTheItemReachesNoPullRequest(t *testing.T) {
	t.Parallel()

	for _, base := range []string{"main", "integration"} {
		t.Run(base, func(t *testing.T) {
			t.Parallel()

			rig, file := exampleRig(t, func(int) string { return "approve" })
			rig.h.items = &fakeItems{fields: map[string]string{"id": testItem, "title": "a title", "body": "Closes #9"}}
			setRoundOf(&rig.project, "base", base)
			rig.baseAt(t, base)

			_, err := runPipeline(rig.h.engine(t), file)

			require.NoError(t, err)
			require.Len(t, rig.h.forge.opened, 1)
			assert.Contains(t, rig.h.forge.opened[0], "|a title|a body\n\nCloses #12|"+base+"|")
			assert.NotContains(t, rig.h.forge.opened[0], "#9")
		})
	}
}

// A run that began before the lanes wrote the words of the draft opens it with the text of the item. Off the trunk that text may close nothing.
func TestExampleUses_ARunWithNoWordsForTheDraftRefusesAClosingKeywordOfTheItemOffTheTrunk(t *testing.T) {
	t.Parallel()

	rig, file := exampleRig(t, func(int) string { return "approve" })
	rig.h.items = &fakeItems{fields: map[string]string{"id": testItem, "title": "a title", "body": "Closes #9"}}
	setRoundOf(&rig.project, "base", "integration")
	rig.baseAt(t, "integration")

	text := string(mustRead(t, file))
	require.Equal(t, 1, strings.Count(text, draftTextRule), "the workflow turns the rule on once")
	require.NoError(t, os.WriteFile(file, []byte(strings.Replace(text, draftTextRule, noDraftRule, 1)), 0o600)) //nolint:gosec // the file lies in the temp folder of this test

	_, err := runPipeline(rig.h.engine(t), file)

	require.ErrorContains(t, err, "with a closing keyword, and only the closing line of the run may close an issue")
	assert.Empty(t, rig.h.forge.opened)
}

func TestExampleUses_AnApprovedItemGetsTheApprovalAndThePlanAsOneKeyedCommentOnItsPullRequest(t *testing.T) {
	t.Parallel()

	rig, file := exampleRig(t, func(int) string { return "approve" })
	withPlanText(rig, "Fix the retry."+planPoints)

	result, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	assert.True(t, childOf(t, result).Approved)
	require.Len(t, rig.h.forge.notes, 1)
	assert.True(t, strings.HasPrefix(rig.h.forge.notes[0], testProject+"|12|"), rig.h.forge.notes[0])
	assert.Contains(t, rig.h.forge.notes[0], ":approved|The review approved the head ")
	assert.Contains(t, rig.h.forge.notes[0], "\n\nThe plan above its section `## Points`:\n\nFix the retry.")
	assert.NotContains(t, rig.h.forge.notes[0], "one point")
}

func TestExampleUses_AnItemThatTheReviewDoesNotApproveGetsNoApprovalComment(t *testing.T) {
	t.Parallel()

	rig, file := exampleRig(t, func(int) string { return "reject" })
	rig.h.writer = newFakeWriter()

	_, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	assert.Empty(t, rig.h.forge.notes)
}

func TestExampleUses_ARoundThatSetsAUnionGateLandsItsBatchesUnderThatProgram(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1 3")
	rig.setRound("union_gate", []any{"make", "union"})

	_, err := rig.run(t)

	require.NoError(t, err)

	ran := commandsWith(rig, func(request CommandRequest) bool { return slices.Equal(request.Run, []string{"make", "union"}) })
	require.NotEmpty(t, ran, "the gate of the union is the program of the round")
	assert.True(t, ran[0].Gate)
}

func TestExampleUses_ARoundThatSetsNoUnionGateRunsNoProgramForTheUnion(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1 3")

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.Empty(t, commandsWith(rig, func(request CommandRequest) bool { return request.Gate }), "the project gate judges the union")
}

func TestExampleUses_ARoundThatSetsAnAcceptanceScriptRunsItOnTheBuildHostAfterTheBatchLanded(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1 3")
	rig.setRound("acceptance", "scripts/accept.sh")

	_, err := rig.run(t)

	require.NoError(t, err)

	ran := commandsWith(rig, func(request CommandRequest) bool {
		return slices.Equal(request.Run, []string{"sh", "scripts/accept.sh"})
	})
	require.NotEmpty(t, ran)
	assert.Equal(t, "build", ran[0].Host)
	assert.Equal(t, 30*time.Minute, ran[0].Timeout)
	assert.True(t, ran[0].Gate)
}

func TestExampleUses_ARedAcceptanceScriptStopsTheRoundAndNamesTheScript(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1 3")
	rig.setRound("acceptance", "scripts/accept.sh")

	previous := rig.h.commands.reply
	rig.h.commands.reply = func(request CommandRequest) (CommandOutput, error) {
		if len(request.Run) == 2 && request.Run[1] == "scripts/accept.sh" {
			return CommandOutput{RC: 1, Stdout: "check 4 failed"}, nil
		}

		if previous == nil {
			return CommandOutput{}, nil
		}

		return previous(request)
	}

	_, err := rig.run(t)

	require.ErrorContains(t, err, "the acceptance script scripts/accept.sh failed")
	assert.Contains(t, err.Error(), "check 4 failed")
}

func TestExampleUses_ARoundWithNoAcceptanceScriptRunsNone(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1 3")

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.Empty(t, commandsWith(rig, func(request CommandRequest) bool { return request.Host == "build" && request.Gate }))
}

// planPoints is the end of a plan: the section that the approval comment leaves out.
const planPoints = "\n\n## Points\n\n- the body: one point"

// withPlanText makes the plan step of the example rig answer with the text.
func withPlanText(rig *agentRig, text string) {
	answer := rig.h.agents.result

	rig.h.agents.result = func(request AgentRequest) agent.Result {
		result := answer(request)
		if !strings.Contains(request.Prompt, reviewMarker) && slices.Contains(request.Outputs, "regressions") {
			result.Text = text
		}

		return result
	}
}

func TestExampleUses_ThePlanThatClosesAnIssueIsRefusedInTheApprovalCommentWhenTheBaseIsNotTheTrunk(t *testing.T) {
	t.Parallel()

	rig, file := exampleRig(t, func(int) string { return "approve" })
	withPlanText(rig, "Fix the retry.\n\nCloses #9"+planPoints)

	_, err := runPipeline(rig.h.engine(t), file)

	require.ErrorContains(t, err, "forbid_text", "only the pull request into the trunk may close an issue")
	assert.Empty(t, rig.h.forge.notes)
}

func TestExampleUses_ThePlanThatClosesAnIssueIsPostedInTheApprovalCommentWhenTheBaseIsTheTrunk(t *testing.T) {
	t.Parallel()

	rig, file := exampleRig(t, func(int) string { return "approve" })
	withPlanText(rig, "Fix the retry.\n\nCloses #9"+planPoints)
	setRoundOf(&rig.project, "base", "main")
	rig.baseAt(t, "main")

	_, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	require.Len(t, rig.h.forge.notes, 1)
	assert.Contains(t, rig.h.forge.notes[0], "Closes #9")
}

func TestExampleUses_ThePlanWithAPhaseNumberIsRefusedInTheApprovalComment(t *testing.T) {
	t.Parallel()

	rig, file := exampleRig(t, func(int) string { return "approve" })
	withPlanText(rig, "Fix the retry.\n\nThis is Phase 2 of the plan."+planPoints)
	setRoundOf(&rig.project, "base", "main")
	rig.baseAt(t, "main")

	_, err := runPipeline(rig.h.engine(t), file)

	require.ErrorContains(t, err, "a line of the text matches the forbidden pattern")
	assert.NotContains(t, err.Error(), "Phase 2", "the refusal never quotes the text")
	assert.Empty(t, rig.h.forge.notes, "the comment with the phase number is not posted")
}

func TestExampleUses_ThePlanWithAnAttributionLineIsRefusedInTheApprovalComment(t *testing.T) {
	t.Parallel()

	rig, file := exampleRig(t, func(int) string { return "approve" })
	withPlanText(rig, "Fix the retry.\n\nGenerated with [Claude Code](https://claude.com/claude-code)"+planPoints)
	setRoundOf(&rig.project, "base", "main")
	rig.baseAt(t, "main")

	_, err := runPipeline(rig.h.engine(t), file)

	require.ErrorContains(t, err, "a line of the text matches the forbidden pattern", "the forbid_text of the comment refuses the attribution line")
	assert.Empty(t, rig.h.forge.notes, "the comment with the attribution is not posted")
}

func TestExampleUses_TheTeardownOfTheRoundNamesTheBuildHostOfTheProject(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1")
	rig.project.BuildHost = "box"

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.Equal(t, []string{"box"}, rig.hosts.clusters)
}
