package flow

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/roundintegration"
)

// mergedBodies is the pull requests of the items as the forge holds them after the run: the body of the last edit that names the item, else the body that opened the pull request.
func mergedBodies(t *testing.T, rig *roundRig, items ...string) []model.PullRequest {
	t.Helper()

	merged := []model.PullRequest{}

	for number, item := range items {
		body := ""

		for _, opened := range rig.h.forge.opened {
			if fields := strings.Split(opened, "|"); fields[1] == item {
				body = fields[3]
			}
		}

		for _, edit := range rig.h.forge.editAsked {
			if strings.HasSuffix(edit.Body, " #"+item) {
				body = edit.Body
			}
		}

		require.NotEmpty(t, body, item)

		title := "item " + item
		merged = append(merged, model.PullRequest{Number: number + 1, Title: title, Body: body})
	}

	return merged
}

func TestExample_ARoundOfAFullFixAndAPartWritesClosesAndRefsInTheIntegrationBody(t *testing.T) {
	t.Parallel()

	// The round branch is main. It is the trunk in the first case and another branch in the second.
	for name, trunk := range map[string]string{"on the trunk": "main", "off the trunk": "trunk"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newRoundRig(t, "1 3")
			rig.project.BaseBranch = trunk
			rig.agents.partial = []string{"3"}
			// The closing line of the part says Refs, so the forge leaves its issue open.
			rig.q.issueStates[3] = issueOpen

			_, err := rig.run(t)

			require.NoError(t, err)
			assert.Equal(t, []string{"1", "3"}, rig.merger.landed(), "a part merges as a full fix does")
			assert.Equal(t, "closed", rig.writer.statusOf("1"))
			assert.Equal(t, "hold", rig.writer.statusOf("3"), "the part stays open, on hold")

			body := roundintegration.Body("o/r", "main", "trunk", mergedBodies(t, rig, "1", "3"))

			assert.Contains(t, body, "- Closes #1\n")
			assert.Contains(t, body, "- Refs #3\n")
			assert.NotContains(t, body, "Closes #3")

			require.NotEmpty(t, rig.merger.given)
			rules := rig.merger.given[0].ForbidText
			assert.False(t, matchesARule(t, rules, "Closes #1"), "the merge accepts the closing line of the run")

			if trunk != "main" {
				assert.True(t, matchesARule(t, rules, "Fixes octo/other#9"), "off the trunk a keyword that names a repository is refused")
			}
		})
	}
}

// matchesARule says whether a pattern of the list matches the text.
func matchesARule(t *testing.T, rules []string, text string) bool {
	t.Helper()

	return slices.ContainsFunc(rules, func(rule string) bool {
		pattern, err := regexp.Compile(rule)
		require.NoError(t, err)

		return pattern.MatchString(text)
	})
}

// firstAnswerWrong makes the first answer of a step that declares the output name, and whose prompt holds marker, write value for it. Every other answer stays as the rig writes it.
// A scoped review shares the prompt of the full review and does not declare the output regressions, so the first answer with that prompt is not enough.
func firstAnswerWrong(rig *agentRig, marker, name, value string) {
	inner := rig.h.agents.result
	done := false

	rig.h.agents.result = func(request AgentRequest) agent.Result {
		result := inner(request)

		rig.mu.Lock()
		first := !done && strings.Contains(request.Prompt, marker) && slices.Contains(request.Outputs, name)
		done = done || first
		rig.mu.Unlock()

		if first {
			replaceOutput(rig, request.OutputFile, name, value)
		}

		return result
	}
}

// replaceOutput writes value for the output name in the file of outputs that the fake agent wrote.
func replaceOutput(rig *agentRig, path, name, value string) {
	data, err := os.ReadFile(filepath.Clean(path))
	outputs := map[string]string{}
	rig.mu.Lock()
	rig.failed = append(rig.failed, err, json.Unmarshal(data, &outputs))
	rig.mu.Unlock()

	outputs[name] = value
	rig.putOutputs(path, outputs)
}

func TestExample_AWrongAnswerOfAReviewOrAPlanGetsASecondTryWithTheReason(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		marker, name, value, reason string
	}{
		"regressions of the review": {reviewMarker, "regressions", "2 (one is new)", "The output `regressions` is not a whole number."},
		"regressions of the plan":   {planMarker, "regressions", "2 (one is new)", "The output `regressions` is not a whole number."},
		"an unknown severity":       {reviewMarker, "findings", severityFinding("", "low", "the retry never stops"), "Use one of: blocking, deferred, pre-existing, minor"},
		"an empty finding":          {reviewMarker, "findings", severityFinding("", "blocking", " "), "A finding has an empty text"},
	}

	for label, tc := range cases {
		t.Run(label, func(t *testing.T) {
			t.Parallel()

			rig, file := exampleRig(t, func(int) string { return "approve" })
			firstAnswerWrong(rig, tc.marker, tc.name, tc.value)

			result, err := runPipeline(rig.h.engine(t), file)

			require.NoError(t, err)
			assert.True(t, childOf(t, result).Approved, "the second answer is right, so nothing holds the item")

			told := 0

			for _, request := range rig.h.agents.seen() {
				if request.Lost != nil {
					told += strings.Count(request.Lost.Continue, tc.reason)
				}
			}

			assert.Equal(t, 1, told, "one second try, with the reason")
		})
	}
}

func TestExample_ARunThatEndsWithNoApprovalLeavesRefsOnTheDraft(t *testing.T) {
	t.Parallel()

	t.Run("rejected", func(t *testing.T) {
		t.Parallel()

		rig, file := exampleRig(t, func(int) string { return "reject" })
		rig.h.writer = newFakeWriter()

		_, err := runPipeline(rig.h.engine(t), file)

		require.NoError(t, err)
		require.NotEmpty(t, rig.h.forge.editAsked)
		assert.True(t, strings.HasSuffix(rig.h.forge.editAsked[len(rig.h.forge.editAsked)-1].Body, "Refs #"+testItem))
	})

	t.Run("out of rounds", func(t *testing.T) {
		t.Parallel()

		base, file := exampleRig(t, func(int) string { return "changes" })
		rig := newCommittingRig(t, base, onlyImplementMarker, fixMarker)
		rig.setRound("fix_rounds", oneFixRound)
		keepsTheDraft(rig.agentRig)

		done := pipelineInBackground(rig.h.engine(t), file)
		waitOn(t, ownerQuestion(t, rig.h))

		rig.h.forge.mu.Lock()
		body := rig.h.forge.pullBody
		rig.h.forge.mu.Unlock()

		assert.True(t, strings.HasSuffix(body, "Refs #"+testItem), body)

		require.NoError(t, rig.h.client(t, testVersion).Reply(testItem, Reply{Text: "park all"}))
		require.NoError(t, receive(t, done).err)
		assert.True(t, strings.HasSuffix(rig.h.forge.pullBody, "Refs #"+testItem), rig.h.forge.pullBody)
	})
}

func TestExamplePrivateNames_ATitleThatChangedBeforeTheMergeHoldsTheMember(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1 3")
	rig.project.Vars["private_names"] = []any{privateName}
	rig.h.forge.historyOf = map[string][]model.PriorPull{"1": {{Number: 5, State: "OPEN", Branch: "1", Title: privateText}}}

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.Equal(t, []string{"3"}, rig.merger.landed(), "only the member with a clean title merges")
}

// askedRounds is the round writer of a test that reads what each integration_pull was given.
type askedRounds struct {
	fakeRounds
	mu    *sync.Mutex
	asked *[]roundintegration.Request
}

func (r askedRounds) Integrate(ctx context.Context, project string, req roundintegration.Request) (roundintegration.Result, error) {
	r.mu.Lock()
	*r.asked = append(*r.asked, req)
	r.mu.Unlock()

	return r.fakeRounds.Integrate(ctx, project, req)
}

func TestExamplePrivateNames_TheIntegrationBodyGetsTheRulesThatItsTitlesMustPass(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1 3")
	rig.project.Vars["private_names"] = []any{privateName}

	var mu sync.Mutex

	var asked []roundintegration.Request

	rig.h.rounds = askedRounds{fakeRounds: fakeRounds{commands: rig.h.commands}, mu: &mu, asked: &asked}

	_, err := rig.run(t)

	require.NoError(t, err)
	require.NotEmpty(t, asked)

	for _, req := range asked {
		assert.True(t, slices.ContainsFunc(req.Forbid, func(rule *regexp.Regexp) bool { return rule.MatchString(privateText) }), "a title that holds a name is not copied")
	}
}

func TestExamplePrivateNames_AnOpenPullRequestWithAWithheldTitleHoldsTheMember(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1 3")
	rig.project.Vars["private_names"] = []any{privateName}
	// The run may not read the title of a row of another account, so no check can pass it.
	rig.h.forge.historyOf = map[string][]model.PriorPull{"1": {{Number: 5, State: "OPEN", Branch: "1", Title: ""}}}

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.Equal(t, []string{"3"}, rig.merger.landed())
}

func TestExamplePrivateNames_AnItemIdThatHoldsANameIsRefusedBeforeAnyAgent(t *testing.T) {
	t.Parallel()

	const id = "fix-acme-bank"

	rig, file := exampleRig(t, func(int) string { return "approve" })
	rig.project.Vars["private_names"] = []any{privateName}
	rig.h.items.fields["id"] = id
	engine := rig.h.engine(t)
	in, err := pinnedInput(engine.checker, id, testProject, file, modeOff())
	require.NoError(t, err)

	in.Entry = "pipeline"
	_, err = engine.run(in)

	require.ErrorContains(t, err, "the id of the item holds the entry 1 of vars.private_names")
	assert.NotContains(t, err.Error(), "Acme")
	assert.Empty(t, rig.h.agents.seen())
	assert.Empty(t, rig.h.forge.pushed)
}

func TestRound_AnItemOfTheOwnerIsReadyAndAnItemOfAnotherPersonNamesTheAssignee(t *testing.T) {
	t.Parallel()

	t.Run("the owner", func(t *testing.T) {
		t.Parallel()

		rig := newRoundRig(t, "1")
		rig.q.items[0].Assignee, rig.q.items[0].HeldBy = shipOwner, shipOwner

		_, err := rig.run(t)

		require.NoError(t, err)
		assert.Equal(t, []string{"1"}, rig.merger.landed())
	})

	t.Run("another person", func(t *testing.T) {
		t.Parallel()

		rig := newRoundRig(t, "1")
		rig.q.items[0].Assignee, rig.q.items[0].HeldBy = "somebody", "somebody"

		result, err := rig.run(t)

		said := string(result.Value)
		if err != nil {
			said += err.Error()
		}

		assert.Empty(t, rig.merger.landed())
		assert.Contains(t, said, "Listed item 1 is on hold: it is assigned to somebody, and vars.round.owner is "+shipOwner+".")
	})
}

// A job at its time limit shows as a canceled run that counts as failed. Right after a rerun it is the run of before, so the wait reads again.
func TestCIOnceAccept_ATimedOutPushRunRightAfterARerunIsNoRedCI(t *testing.T) {
	t.Parallel()

	timedOut := PullChecks{Number: 9, Rows: []model.Check{checkOf("build", model.CheckFail, "CANCELLED"), checkOf("build", model.CheckPass, "SUCCESS")}} //nolint:misspell // GitHub's spelling of the conclusion

	for _, reads := range []int{1, 3} {
		t.Run(strconv.Itoa(reads), func(t *testing.T) {
			t.Parallel()

			rig := cioRerunRound(t)
			for range reads {
				rig.h.forge.checksSeq = append(rig.h.forge.checksSeq, timedOut)
			}

			_, err := rig.run(t)

			if reads == 1 {
				require.NoError(t, err)
				assert.Len(t, rig.h.forge.checksAsked, 2)

				return
			}

			require.ErrorContains(t, err, "has a red CI", "a run that stays at its time limit is a red CI")
		})
	}
}
