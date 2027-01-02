package flow

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
)

// These tests read the title and the text of the draft that the example opens and edits, and who the prompts name for an answer to a hold.

// The condition that turns the text of the lanes on, and the condition of a file that has no such rule.
const (
	draftTextRule = `patched("draft-text") and not foreign`
	noDraftRule   = `False and not foreign`
	addsBothForms = "The change adds both forms of the key."
	addsDotted    = "The change adds the dotted form of the key. It leaves out the flat form."
	neutralText   = "The implement step wrote no description of this change. The commits and the review say what it does."

	editFailedText = "The last edit of the title and the text of the pull request failed, so they can be words that no lane of this run wrote."
)

// laneWords makes each lane of the rig write the title and the text that words returns for the kind of its call: "implement", "answer" or "fix".
func laneWords(rig *agentRig, words func(kind string) (string, string)) {
	rig.words = func(request AgentRequest) (string, string) {
		switch {
		case strings.Contains(request.Prompt, answerMarker):
			return words("answer")
		case strings.Contains(request.Prompt, fixMarker):
			return words("fix")
		case strings.Contains(request.Prompt, settleMarker):
			return words("settle")
		}

		return words("implement")
	}
}

// keepsTheDraft makes the forge of the rig hold the title and the body of the draft that the run opened, so an edit reads them.
func keepsTheDraft(rig *agentRig) {
	forge := rig.h.forge
	forge.onCreate = func(string) {
		opened := strings.Split(forge.opened[len(forge.opened)-1], "|")
		forge.pullTitle, forge.pullBody = opened[2], opened[3]
	}
}

// editsAtEachReview records how many texts the forge took before each review of the rig started.
func editsAtEachReview(rig *agentRig) func() []int {
	var (
		mu     sync.Mutex
		counts []int
	)

	inner := rig.h.agents.result
	rig.h.agents.result = func(request AgentRequest) agent.Result {
		if strings.Contains(request.Prompt, reviewMarker) {
			rig.h.forge.mu.Lock()
			edits := len(rig.h.forge.editWrites)
			rig.h.forge.mu.Unlock()

			mu.Lock()
			counts = append(counts, edits)
			mu.Unlock()
		}

		return inner(request)
	}

	return func() []int {
		mu.Lock()
		defer mu.Unlock()

		return slices.Clone(counts)
	}
}

// fixedDraftRig is the committing example rig with one fix, whose lanes write the words. The forge keeps the draft.
func fixedDraftRig(t *testing.T, words func(kind string) (string, string)) (*committingRig, string) {
	t.Helper()

	base, file := exampleRig(t, changesThrough(1))
	rig := newCommittingRig(t, base, onlyImplementMarker, fixMarker)
	laneWords(rig.agentRig, words)
	keepsTheDraft(rig.agentRig)

	return rig, file
}

func TestExampleDraft_TheDraftSaysWhatTheImplementStepWroteAndNotWhatTheIssueAsks(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct{ title, text, want string }{
		"the words of the lane":           {"Add both forms\nmore", addsBothForms + "\n", "|Add both forms|" + addsBothForms + "\n\nCloses #12|"},
		"no words give a neutral text":    {" ", "", "|Work on o/r#12|" + neutralText + "\n\nCloses #12|"},
		"no title keeps the neutral one":  {"", addsBothForms, "|Work on o/r#12|" + addsBothForms + "\n\nCloses #12|"},
		"no text keeps the neutral text":  {"Add both forms", "", "|Add both forms|" + neutralText + "\n\nCloses #12|"},
		"a bar in the words stays a word": {"Add `a` and `b`", addsBothForms, "|Add `a` and `b`|" + addsBothForms + "\n\nCloses #12|"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig, file := exampleRig(t, func(int) string { return "approve" })
			rig.h.items.fields["body"] = "The issue asks for three forms."
			laneWords(rig, func(string) (string, string) { return tc.title, tc.text })

			_, err := runPipeline(rig.h.engine(t), file)

			require.NoError(t, err)
			require.Len(t, rig.h.forge.opened, 1)
			assert.Contains(t, rig.h.forge.opened[0], tc.want)
			assert.NotContains(t, rig.h.forge.opened[0], "three forms")
			assert.Empty(t, rig.h.forge.editAsked, "words that did not change are not written again")
		})
	}
}

func TestExampleDraft_AnAnswerThatTakesAPartOutReachesTheDraftAndTheReviews(t *testing.T) {
	t.Parallel()

	rig, _, file := holdingRigAnswered(t, "implement", holdNote, func(int) string { return "approve" }, designReviewLimit, "[]", false)
	laneWords(rig.agentRig, func(kind string) (string, string) {
		if kind == "answer" {
			return "Add the dotted form", addsDotted
		}

		return "Add both forms", addsBothForms
	})

	engine := rig.h.engine(t)

	_, err := answerHoldsWhileRunning(t, rig.h, holdAnswer, func() (ItemResult, error) { return runPipeline(engine, file) })

	require.NoError(t, err)
	require.Len(t, rig.h.forge.opened, 1)
	assert.Contains(t, rig.h.forge.opened[0], "|Add the dotted form|"+addsDotted+"\n\nCloses #12|")
	assert.Contains(t, dataOf(t, rig.agentRig, reviewMarker), `"draft":{"text":"`+addsDotted+`","title":"Add the dotted form"}`)
}

func TestExampleDraft_AFixThatChangesTheCauseEditsTheDraftBeforeTheFullReview(t *testing.T) {
	t.Parallel()

	rig, file := fixedDraftRig(t, func(kind string) (string, string) {
		if kind == "fix" {
			return "", addsDotted
		}

		return "Add both forms", addsBothForms
	})
	edits := editsAtEachReview(rig.agentRig)
	engine := rig.h.engine(t)

	_, err := runPipeline(engine, file)

	require.NoError(t, err)
	assert.Equal(t, []EditRequest{{
		Title: "Add both forms", ExpectTitle: "Add both forms",
		Body: addsDotted + "\n\nCloses #12", ExpectBody: addsBothForms + "\n\nCloses #12",
	}}, rig.h.forge.editAsked, "an empty title of the fix keeps the last one")
	assert.Equal(t, addsDotted+"\n\nCloses #12", rig.h.forge.pullBody)

	counts := edits()
	require.Len(t, counts, 3, "a scoped review before the fix, one after it, and the full review")
	assert.Equal(t, 1, counts[2], "the full review starts after the edit")
	assert.Contains(t, stepNamesOf(t, engine, testRun), "pr_edit:draft-text-1#1")
	assert.Contains(t, dataOf(t, rig.agentRig, reviewMarker), addsDotted)
}

func TestExampleDraft_AClosingKeywordInTheWordsGoesBackToAFix(t *testing.T) {
	t.Parallel()

	base, file := exampleRig(t, func(int) string { return "approve" })
	rig := newCommittingRig(t, base, onlyImplementMarker, fixMarker)
	keepsTheDraft(rig.agentRig)
	laneWords(rig.agentRig, func(kind string) (string, string) {
		if kind == "fix" {
			return "", addsDotted
		}

		return "Add both forms", "Fixes #12. " + addsBothForms
	})

	_, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	require.Len(t, rig.h.forge.opened, 1)
	assert.Contains(t, rig.h.forge.opened[0], "|Work on o/r#12|"+neutralText+"\n\nCloses #12|", "the draft opens with no keyword")

	fixes := requestsWith(rig.agentRig, fixMarker)
	require.Len(t, fixes, 1)
	assert.Contains(t, fixes[0].Prompt+dataOf(t, rig.agentRig, fixMarker), "closes #12 with a closing keyword")
	assert.Equal(t, addsDotted+"\n\nCloses #12", rig.h.forge.pullBody)
	assert.Equal(t, "Add both forms", rig.h.forge.pullTitle)
}

func TestExampleDraft_TheTextThatAPersonWroteOnTheForgeStays(t *testing.T) {
	t.Parallel()

	rig, file := fixedDraftRig(t, func(kind string) (string, string) { return "Change the key", "words of " + kind })
	rig.h.forge.onCreate = func(string) {
		rig.h.forge.pullTitle, rig.h.forge.pullBody = "Change the key", "words of a person\r\n\r\nCloses #12"
	}
	rig.h.forge.editNumber = 7

	_, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err, "an edit that the forge refuses does not stop the item")
	assert.NotEmpty(t, rig.h.forge.editAsked)
	assert.Empty(t, rig.h.forge.editWrites)
	assert.Contains(t, rig.h.forge.pullBody, "words of a person")

	data := dataOf(t, rig.agentRig, reviewMarker)
	assert.Contains(t, data, `"draft":{"edit_failed":true,"text":"words of a person","title":"Change the key"}`, "the full review reads the words on the forge")
	assert.NotContains(t, data, "words of fix")
	assert.Contains(t, noteWith(rig.agentRig, "approved the head"), editFailedText)
}

// A person owns the text of the draft, so each edit of the run is refused. The review follows the rule of its prompt: a prompt that asks for a finding gets one, three times at most.
// The run then has the one fix that the scoped review asked for, and the approval names the wrong sentence to the owner.
func TestExampleDraft_ATextThatAPersonOwnsCostsNoFixAndTheApprovalNamesTheWrongSentence(t *testing.T) {
	t.Parallel()

	const (
		noFindingRule = "a wrong or a missing sentence there is no finding"
		wrongSentence = "Approve. The text says \"It retries twice.\", and the change retries once."
	)

	for name, tc := range map[string]struct{ reply, says, not string }{
		"the reply of the review":   {wrongSentence, wrongSentence, "only in the run record"},
		"a reply with a bad word":   {wrongSentence + " " + privateText, "only in the run record, because it matches the forbidden pattern", wrongSentence},
		"a review without any word": {" ", editFailedText, "The reply of the last review"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig, file := fixedDraftRig(t, func(kind string) (string, string) { return "Change the key", "words of " + kind })
			rig.project.Vars["private_names"] = []any{privateName}
			rig.h.forge.onCreate = func(string) {
				rig.h.forge.pullTitle, rig.h.forge.pullBody = "Change the key", "It retries twice.\n\nCloses #12"
			}
			rig.h.forge.editNumber = 7

			var listed atomic.Int64

			answer := rig.h.agents.result
			rig.h.agents.result = func(request AgentRequest) agent.Result {
				result := answer(request)
				if !strings.Contains(request.Prompt, reviewMarker) {
					return result
				}

				data, err := os.ReadFile(filepath.Clean(request.DataFile))
				if err != nil || !strings.Contains(string(data), `"edit_failed":true`) {
					return result
				}

				result.Text = tc.reply

				if !strings.Contains(request.Prompt, noFindingRule) && listed.Add(1) <= 3 {
					rig.putOutputs(promptOutput(request.Prompt), map[string]string{
						"verdict": "changes", "fixes": "full", "regressions": "0", "open": "a wrong sentence", "mechanism": "", "dependency": "",
						"findings": `[{"id":"","severity":"blocking","path":"the text of the pull request","text":"a wrong sentence"}]`,
					})
				}

				return result
			}

			_, err := runPipeline(rig.h.engine(t), file)

			require.NoError(t, err)
			assert.Len(t, requestsWith(rig.agentRig, fixMarker), 1, "the text of the person starts no fix")
			assert.Empty(t, rig.h.forge.editWrites)
			assert.Equal(t, "It retries twice.\n\nCloses #12", rig.h.forge.pullBody)

			note := noteWith(rig.agentRig, "approved the head")
			assert.Contains(t, note, editFailedText)
			assert.Contains(t, note, tc.says)
			assert.NotContains(t, note, tc.not)
		})
	}
}

// The forge failed the edit and gave no text, so the full review gets no words, and the approval says that the edit failed without the cause.
func TestExampleDraft_AFailedEditWithNoTextGivesTheFullReviewNoWords(t *testing.T) {
	t.Parallel()

	rig, file := fixedDraftRig(t, func(kind string) (string, string) { return "Change the key", "words of " + kind })
	rig.h.forge.editErr = errors.New("the forge is down")

	_, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	assert.NotContains(t, dataOf(t, rig.agentRig, reviewMarker), `"draft":`)

	note := noteWith(rig.agentRig, "approved the head")
	assert.Contains(t, note, editFailedText)
	assert.NotContains(t, note, "the forge is down")
}

// twoFixRig is the committing example rig with a fix after the first scoped review and a fix after the first full review. The words of a fix hold its number, and before runs at the start of the second fix.
func twoFixRig(t *testing.T, words func(fix int) (string, string), before func(forge *fakeForge)) (*committingRig, string) {
	t.Helper()

	base, file := exampleRig(t, func(review int) string {
		if review == 1 || review == 3 {
			return "changes"
		}

		return "approve"
	})
	rig := newCommittingRig(t, base, onlyImplementMarker, fixMarker)

	var fixes atomic.Int64

	laneWords(rig.agentRig, func(kind string) (string, string) {
		if kind != "fix" {
			return words(0)
		}

		n := int(fixes.Add(1))
		if n == 2 {
			rig.h.forge.mu.Lock()
			before(rig.h.forge)
			rig.h.forge.mu.Unlock()
		}

		return words(n)
	})
	keepsTheDraft(rig.agentRig)
	rig.h.forge.editNumber = 7

	return rig, file
}

// The second fix returns to the words of the implement step. The run wrote these last, but a person changed the draft since then, so the run must still ask the forge.
func TestExampleDraft_AFailedEditIsTriedAgainAlsoForTheWordsThatTheRunWroteLast(t *testing.T) {
	t.Parallel()

	rig, file := twoFixRig(t, func(fix int) (string, string) {
		return "Change the key", []string{"first words", "other words", "first words"}[fix]
	}, func(*fakeForge) {})
	rig.h.forge.onCreate = func(string) { rig.h.forge.pullTitle, rig.h.forge.pullBody = "Change the key", "words of a person" }

	_, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	assert.Len(t, rig.h.forge.editAsked, 4, "each of the two fix rounds asks the forge before its scoped review and before its full review")
	assert.Contains(t, dataOf(t, rig.agentRig, reviewMarker), `"text":"words of a person"`)
	assert.Contains(t, noteWith(rig.agentRig, "approved the head"), editFailedText)
}

// The first edit writes the body and fails at the title. The next edit expects the new body and the old title, so it goes through.
func TestExampleDraft_AnEditThatWroteTheBodyOnlyIsFinishedByTheNextOne(t *testing.T) {
	t.Parallel()

	rig, file := twoFixRig(t, func(fix int) (string, string) {
		return []string{"title 0", "title 1", "title 2"}[fix], []string{"words 0", "words 1", "words 2"}[fix]
	}, func(forge *fakeForge) { forge.editTitleErr = nil })
	rig.h.forge.editTitleErr = errors.New("the title is refused")

	_, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	require.Len(t, rig.h.forge.editAsked, 3, "the failed edit, its second try before the scoped review, and the words of the second fix")
	assert.Equal(t, EditRequest{Title: "title 2", ExpectTitle: "title 0", Body: "words 2\n\nCloses #12", ExpectBody: "words 1\n\nCloses #12"}, rig.h.forge.editAsked[2])
	assert.Equal(t, "title 2", rig.h.forge.pullTitle)
	assert.Equal(t, "words 2\n\nCloses #12", rig.h.forge.pullBody)
	assert.NotContains(t, noteWith(rig.agentRig, "approved the head"), editFailedText, "the last edit went through")
}

// The fix of the last round is followed by no lane check, so the words of the lanes reach the draft before the question to the owner, and the words of the settle step after its push.
func TestExampleDraft_TheWordsOfTheLastFixAndOfTheSettleStepReachTheDraftAtTheCap(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		fix, settle, body, question string
		editErr                     error
	}{
		"clean words":                 {"words of the fix", "words of the settle step", "words of the fix", "", nil},
		"a closing keyword":           {"Fixes #12.", "words of the settle step", "words of the implementer", "closes #12 with a closing keyword", nil},
		"a failed edit":               {"words of the fix", "words of the settle step", "words of the implementer", editFailedText, errors.New("the forge is down")},
		"a bad text of the last lane": {"words of the fix", "Fixes #12.", "words of the fix", "", nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			base, file := exampleRig(t, func(int) string { return "changes" })
			rig := newCommittingRig(t, base, onlyImplementMarker, fixMarker)
			rig.setRound("fix_rounds", oneFixRound)
			keepsTheDraft(rig.agentRig)
			laneWords(rig.agentRig, func(kind string) (string, string) {
				return "Change the key", map[string]string{"implement": "words of the implementer", "fix": tc.fix, "settle": tc.settle}[kind]
			})

			forge := rig.h.forge
			forge.editErr = tc.editErr

			done := pipelineInBackground(rig.h.engine(t), file)
			question := waitOn(t, ownerQuestion(t, rig.h))

			forge.mu.Lock()
			body := forge.pullBody
			forge.editErr = nil
			forge.mu.Unlock()

			// A run with no approval leaves Refs. The forge that is down at the cap refuses that edit too, so the line that the draft opened with stays.
			closing := "\n\nRefs #12"
			if tc.editErr != nil {
				closing = "\n\nCloses #12"
			}

			assert.Equal(t, tc.body+closing, body)

			if tc.question == "" {
				assert.NotContains(t, question, "of the pull request")
			} else {
				assert.Contains(t, question, tc.question)
			}

			require.NoError(t, rig.h.client(t, testVersion).Reply(testItem, Reply{Text: "park all"}))
			require.NoError(t, receive(t, done).err)

			settles := requestsWith(rig.agentRig, settleMarker)
			require.Len(t, settles, 1)
			assert.Contains(t, settles[0].Prompt, tc.fix, "the settle step reads the last words")

			want := tc.settle
			if name == "a bad text of the last lane" {
				want = tc.fix
			}

			assert.Equal(t, want+closing, forge.pullBody)
		})
	}
}

// A pull request that an earlier run opened keeps its old words when the call finds it, so the first check writes the words of this run.
func TestExampleDraft_ADraftThatWasOpenGetsTheWordsOfThisRun(t *testing.T) {
	t.Parallel()

	rig, file := exampleRig(t, func(int) string { return "approve" })
	rig.h.forge.opened = []string{"an earlier run"}
	rig.h.forge.pullTitle, rig.h.forge.pullBody = "old", "old words"
	laneWords(rig, func(string) (string, string) { return "Add both forms", addsBothForms })

	counts := editsAtEachReview(rig)

	_, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	require.NotEmpty(t, counts())
	assert.Equal(t, 2, counts()[0], "the title and the body of this run are on the pull request before the first review")
	assert.Equal(t, "Add both forms", rig.h.forge.pullTitle)
	assert.Equal(t, addsBothForms+"\n\nCloses #12", rig.h.forge.pullBody)
}

// The text of a lane that no public text may hold is work for a fix, not the end of the run.
func TestExampleDraft_AForbiddenTextOfALaneGoesToAFixAndNeverReachesTheForge(t *testing.T) {
	t.Parallel()

	const attribution = "Generated with [Claude Code](https://claude.com/claude-code)"

	for name, tc := range map[string]struct {
		title, implement string
		first            string
		opens, position  string
		fixes            int
	}{
		"a private name in the title of the implement step": {privateText, addsBothForms, addsDotted, "|Work on o/r#12|" + neutralText, "counted from 1: 6.", 1},
		"an attribution line of the implement step":         {"Add both forms", attribution, addsDotted, "|Work on o/r#12|" + neutralText, "counted from 1: 4.", 1},
		"a private name in the text of a fix":               {"Add both forms", "Fixes #12.", privateText, "|Work on o/r#12|" + neutralText, "counted from 1: 6.", 2},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			base, file := exampleRig(t, func(int) string { return "approve" })
			rig := newCommittingRig(t, base, onlyImplementMarker, fixMarker)
			rig.project.Vars["private_names"] = []any{privateName}
			keepsTheDraft(rig.agentRig)

			var fixes atomic.Int64

			laneWords(rig.agentRig, func(kind string) (string, string) {
				switch {
				case kind != "fix":
					return tc.title, tc.implement
				case fixes.Add(1) == 1:
					return "Add the dotted form", tc.first
				}

				return "Add the dotted form", addsDotted
			})

			result, err := runPipeline(rig.h.engine(t), file)

			require.NoError(t, err)
			assert.True(t, childOf(t, result).Approved)
			require.Len(t, rig.h.forge.opened, 1)
			assert.Contains(t, rig.h.forge.opened[0], tc.opens)

			sent := fixPrompts(rig.agentRig)
			require.Len(t, sent, tc.fixes)

			last := sent[tc.fixes-1]
			assert.Contains(t, last, tc.position)
			assert.NotContains(t, strings.ToLower(last), "acme", "the finding gives the position and not the name")

			public := strings.ToLower(strings.Join(slices.Concat(rig.h.forge.opened, rig.h.forge.editWrites, rig.h.forge.notes), "\n"))
			assert.NotContains(t, public, "acme")
			assert.NotContains(t, public, "generated with")
			assert.Equal(t, addsDotted+"\n\nCloses #12", rig.h.forge.pullBody)
		})
	}
}

func TestExampleDraft_AForeignItemDeclaresNoTextAndKeepsTheFixedSentence(t *testing.T) {
	t.Parallel()

	run := runForeignWrite(t, foreignWriteCases()[1], true)

	assert.Equal(t, []string{"Work on o/r#" + testItem}, openedTitles(run))
	assert.Equal(t, []EditRequest{{Body: "Closes #12", ExpectBody: "Closes #12"}}, run.rig.h.forge.editAsked, "the run writes the closing line and no words of a lane")
	assert.NotContains(t, dataOf(t, run.rig, reviewMarker), `"draft":`)

	for _, request := range run.rig.h.agents.seen() {
		assert.NotContains(t, request.Outputs, "pr_text")
		assert.NotContains(t, request.Prompt, "Write the outputs `pr_title`")
	}
}

func TestExampleHold_AnAnswerWithNoNameNeverSaysWhoDecided(t *testing.T) {
	t.Parallel()

	for _, kind := range []string{"implement", "fix"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()

			rig, _, file := holdingRigAnswered(t, kind, holdNote, changesThrough(1), designReviewLimit, "[]", false)
			engine := rig.h.engine(t)

			_, err := answerHoldsWhileRunning(t, rig.h, holdAnswer, func() (ItemResult, error) { return runPipeline(engine, file) })
			require.NoError(t, err)

			answered := requestsWith(rig.agentRig, answerMarker)
			require.Len(t, answered, 1)
			assert.Contains(t, answered[0].Prompt, "A person answered your question. The record names nobody")
			// The note of the lane is quoted with its heading, which says who was asked and not who decided.
			require.Equal(t, 1, strings.Count(answered[0].Prompt, "Needs the owner: "))
			assert.NotContains(t, strings.ToLower(strings.Replace(answered[0].Prompt, "Needs the owner: ", "", 1)), "the owner")

			data := dataOf(t, rig.agentRig, reviewMarker)
			assert.Contains(t, data, `"by":""`)
			assert.NotContains(t, data, "owner_answers")
		})
	}
}

func TestExampleHold_AnAnswerOnTheIssueReachesThePromptsWithTheName(t *testing.T) {
	t.Parallel()

	rig, _, file := holdingRigAnswered(t, "implement", holdNote, func(int) string { return "approve" }, designReviewLimit, "[]", false)
	rig.setRound("hold_people", []any{"ann", "bo"})

	engine := rig.h.engine(t)
	client := rig.h.client(t, testVersion)
	done := pipelineInBackground(engine, file)

	waitOn(t, conditionOf(runOfEngine(t, engine), func() bool { return askedOf(t, client) != nil }))
	require.Error(t, client.Reply(testItem, Reply{Text: holdAnswer}), "an answer with no name does not count")
	rig.h.forge.say(12, "ann", holdAnswer)
	require.NoError(t, receive(t, done).err)

	answered := requestsWith(rig.agentRig, answerMarker)
	require.Len(t, answered, 1)
	assert.Contains(t, answered[0].Prompt, "ann answered your question. You stopped with a `hold` note")
	assert.Contains(t, dataOf(t, rig.agentRig, reviewMarker), `"by":"ann"`)
}

func TestExampleHold_AnItemThatIsNoIssueIsRefusedBeforeAnyAgentWhenTheRoundNamesPeople(t *testing.T) {
	t.Parallel()

	rig, file := exampleRig(t, func(int) string { return "approve" })
	rig.setRound("hold_people", []any{"ann"})
	rig.h.items = &fakeItems{fields: map[string]string{"id": "bb-4", "title": "a title", "body": "a body"}}

	_, err := runPipelineOf(rig.h.engine(t), "bb-4", file)

	require.ErrorContains(t, err, "the item bb-4 is no issue number")
	assert.Empty(t, rig.h.agents.seen())
}

// A run that opened its draft on the older file declared no text of a lane, so it resumes with none and keeps the text of the issue.
func TestExampleDraft_ARunOfTheOldFileKeepsItsDraftAndItsOutputs(t *testing.T) {
	t.Parallel()

	rig, file := fixedDraftRig(t, func(string) (string, string) { return "Add both forms", addsBothForms })
	h := rig.h

	now, err := os.ReadFile(file) //nolint:gosec // the file lies in the temp folder of this test
	require.NoError(t, err)
	require.Equal(t, 1, strings.Count(string(now), draftTextRule), "the workflow turns the rule on once")
	require.NoError(t, os.WriteFile(file, []byte(strings.Replace(string(now), draftTextRule, noDraftRule, 1)), 0o600)) //nolint:gosec // the file lies in the temp folder of this test

	h.agents.hangAt = 5 // the plan, the implementer, the sweep and the scoped review come before the fix

	stopCtx, stop := context.WithCancel(t.Context())
	first, err := NewEngine(stopCtx, h.opts, h.deps())
	require.NoError(t, err)
	require.NoError(t, first.Launch())

	done := pipelineInBackground(first, file)

	waitOn(t, conditionOf(runOfEngine(t, first), func() bool { return len(requestsWith(rig.agentRig, fixMarker)) > 0 }))
	stop()
	require.NoError(t, first.Shutdown(t.Context()))
	receive(t, done)
	expireLease(h)

	require.NoError(t, os.WriteFile(file, now, 0o600)) //nolint:gosec // the file lies in the temp folder of this test

	h.agents.hangAt = 0
	client := h.client(t, testVersion)
	require.NoError(t, client.ResumeOnThisFile(testItem))

	last := acc933Last(t, h.engine(t), run.terminal)
	require.Equal(t, runDone, stateOf(last.Status.Status), "the run ends done: %v", last.Status.Error)

	names, err := client.stepNames(testRun)
	require.NoError(t, err)

	assert.NotContains(t, names, "DBOS.patch-draft-text", "a run that passed the call records no marker")
	assert.Contains(t, h.forge.opened[0], "|a title|a body\n\nCloses #12|", "the draft has the text of the issue")
	assert.Equal(t, []EditRequest{{Body: "Closes #12", ExpectBody: "Closes #12"}}, h.forge.editAsked, "the run writes the closing line and no words of a lane")

	for _, request := range h.agents.seen() {
		assert.NotContains(t, request.Outputs, "pr_text")
	}
}
