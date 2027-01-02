package flow

import (
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
)

// These tests count the gates, the reviews and the fixes of the example when one more fix is certain, and when a review finds a fault that the base has too.

// scopedReviews is MAX_INNER of the library: the most scoped reviews of one candidate.
const scopedReviews = 3

// overwriteReview answers each review of the rig with the outputs that answer returns, over what the rig wrote. A nil answer leaves a clean approve. The reply text of the review is its findings.
func overwriteReview(rig *agentRig, inner func(AgentRequest) agent.Result, answer func() map[string]string) func(AgentRequest) agent.Result {
	return func(request AgentRequest) agent.Result {
		done := inner(request)

		if !strings.Contains(request.Prompt, reviewMarker) {
			return done
		}

		outputs := answer()
		if outputs == nil {
			outputs = reviewOutputs("approve", "[]")
		}

		done.Text = outputs["findings"]
		rig.putOutputs(promptOutput(request.Prompt), outputs)

		return done
	}
}

// reviewOutputs are the outputs of a review with the verdict and the findings.
func reviewOutputs(verdict, findings string) map[string]string {
	return map[string]string{"verdict": verdict, "regressions": "0", "open": openOf(findings), "findings": findings, "fixes": "full", "mechanism": "", "dependency": ""}
}

// severityFinding is the output findings of a review with one finding of the severity.
func severityFinding(id, severity, text string) string {
	return ledgerList(jsonText(map[string]string{"id": id, "severity": severity, "path": "a.go", "text": text}))
}

func TestExample_ABlockingFindingOfTheLastScopedReviewStartsNoGate(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		severity string
		// fullAt is the number of the review that is the first full review: every review before it is scoped.
		fullAt, fixes int
	}{
		"a blocking finding gets one more fix and one more scoped review": {"blocking", 5, 3},
		"a minor finding goes to the gate":                                {"minor", 4, 2},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			base, file := exampleRigWithFindings(t, changesThrough(scopedReviews), func(review int) string {
				switch {
				case review == 1:
					return severityFinding("", tc.severity, "the retry never stops")
				case review <= scopedReviews:
					return severityFinding("f-1", tc.severity, "the retry never stops")
				}

				return "[]"
			})
			rig := newCommittingRig(t, base, onlyImplementMarker, fixMarker)

			result, err := runPipeline(rig.h.engine(t), file)
			require.NoError(t, err)

			reviews := requestsWith(rig.agentRig, reviewMarker)
			require.Len(t, reviews, tc.fullAt)
			assert.Contains(t, reviews[tc.fullAt-1].Prompt, fullReview)
			assert.Len(t, requestsWith(rig.agentRig, fullReview), 1)
			assert.Len(t, fixPrompts(rig.agentRig), tc.fixes)
			assert.Equal(t, 1, gatesOfRig(rig.agentRig), "the gate runs once, for the head that the full review judges")
			assert.True(t, childOf(t, result).Approved)
			assert.Equal(t, rig.heads[len(rig.heads)-1], childOf(t, result).Head, "the approved head is the last commit, which the gate and the full review judged")
		})
	}
}

func TestExample_ABlockingFindingAtTheCapHoldsTheItemWithNoGateAndShowsTheFinding(t *testing.T) {
	t.Parallel()

	rig, file := exampleRigWithFindings(t, func(int) string { return "changes" }, func(review int) string {
		if review == 1 {
			return newFinding
		}

		return movedFinding
	})
	rig.setRound("fix_rounds", oneFixRound)
	newCommittingRig(t, rig, fixMarker)

	done := pipelineInBackground(rig.h.engine(t), file)
	waitOn(t, ownerAsks(t, rig.h))

	client := rig.h.client(t, testVersion)
	infos, err := client.Status()
	require.NoError(t, err)
	require.Len(t, infos, 1)
	assert.Contains(t, infos[0].Question, "- f-1 (b.go): the retry never stops, now in b.go", "the owner reads the open finding")
	assert.Zero(t, gatesOfRig(rig), "no gate ran for a head that needs one more fix")
	assert.Len(t, requestsWith(rig, reviewMarker), 2*scopedReviews, "the cap on the candidates stays")

	require.NoError(t, client.Reply(testItem, Reply{Text: "park it"}))

	outcome := receive(t, done)
	require.NoError(t, outcome.err)
	assert.False(t, childOf(t, outcome.result).Approved)
}

const olderFault = "the script finds no rename when diff.renames is false"

// olderRig is the example rig with a tracker writer, in which every review writes the one older fault, with the verdict changes and an empty output open.
func olderRig(t *testing.T, text string) (*agentRig, *fakeWriter, string) {
	t.Helper()

	rig, file := exampleRigWithFindings(t, func(int) string { return "changes" }, func(review int) string {
		if review == 1 {
			return severityFinding("", "pre-existing", text)
		}

		return severityFinding("f-1", "pre-existing", text)
	})

	writer := newFakeWriter()
	rig.h.writer = writer

	return rig, writer, file
}

func TestExample_AnOlderFaultBecomesAnIssueAndNoFix(t *testing.T) {
	t.Parallel()

	rig, writer, file := olderRig(t, olderFault)
	rig.setRound("issue_headings", []any{"## Problem", "## Solution"})

	result, err := runPipeline(rig.h.engine(t), file)
	require.NoError(t, err)

	assert.Empty(t, fixPrompts(rig), "no fix gets the older fault")
	assert.Equal(t, 1, gatesOfRig(rig))
	assert.True(t, childOf(t, result).Approved)

	require.Len(t, writer.created, 1)
	assert.Contains(t, writer.created[0], ":older-f-1|"+olderFault+"|## Problem\n\n"+olderFault+"\n\nPath: a.go\n\n## Solution\n\n")
	assert.Contains(t, writer.created[0], "## How it was found\n\nA review of pull request o/r#")
	assert.Equal(t, []string{testRun + ":older-f-1|P2"}, writer.severities)

	note := noteWith(rig, "older-faults")
	assert.Contains(t, note, "The issues for them: n-1.", "the draft names the issue")
	assert.NotContains(t, note, "Needs the owner")
}

// noteWith is the comment on the pull request that holds the text, or an empty text.
func noteWith(rig *agentRig, text string) string {
	for _, note := range rig.h.forge.notes {
		if strings.Contains(note, text) {
			return note
		}
	}

	return ""
}

func TestExample_AnOlderFaultThatCannotBeFiledStaysInTheLedgerAndTheDraftNamesIt(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		text    string
		tracker error
	}{
		"the text holds a private name": {"the script fails for Acme-Corp", nil},
		"the tracker refuses the write": {olderFault, errors.New("the tracker cannot write")},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig, writer, file := olderRig(t, tc.text)
			rig.project.Vars["private_names"] = []any{"acme-corp"}
			writer.err = tc.tracker

			result, err := runPipeline(rig.h.engine(t), file)
			require.NoError(t, err)

			assert.Empty(t, writer.created)
			assert.True(t, childOf(t, result).Approved, "the refused issue does not stop the item")

			note := noteWith(rig, "older-faults")
			assert.Contains(t, note, "Needs the owner: no issue could be opened for these older faults: f-1.")
			assert.NotContains(t, note, tc.text, "the comment holds no text of the finding")
			assert.NotContains(t, note, "The issues for them")
		})
	}
}

func TestExample_ARefusedCommentAboutTheOlderFaultsDoesNotStopTheItem(t *testing.T) {
	t.Parallel()

	rig, writer, file := olderRig(t, strings.Repeat("a long line ", 20)+"\nand a second line")
	// The comment about the older faults names its pull request, and the approval does not, so the forge refuses the first one only.
	rig.h.forge.failPR = true

	result, err := runPipeline(rig.h.engine(t), file)
	require.NoError(t, err)
	assert.True(t, childOf(t, result).Approved)

	require.Len(t, writer.created, 1)

	title := strings.Split(writer.created[0], "|")[2]
	assert.Len(t, title, 100, "the title is the start of the first line")
	assert.True(t, strings.HasSuffix(title, "..."))
}

// case1747 plays the agents of the run that issue #1855 reports. The reviewer and the fixer go by what they read, not by the number of the call, so one script serves the old and the new rules.
// The first review finds a fault. The first report has a wrong table. The next review of that commit asks for one line in a document. Then a review finds an older fault, and a fix that repairs it brings a blocking fault.
type case1747 struct {
	*committingRig

	counted, approved, documented, older, regressed bool
	// olderID is the id that the ledger gave the older fault, and empty until a review raised it.
	olderID string
}

const (
	countFault = "the count is wrong"
	docFault   = "the document misses one line"
	newFault   = "the new test uses a stub that hides the fault"
)

func (c *case1747) review() map[string]string {
	switch {
	case !c.counted:
		return reviewOutputs("changes", severityFinding("", "minor", countFault))
	case !c.approved:
		c.approved = true

		return nil
	case !c.documented:
		return reviewOutputs("changes", severityFinding("", "minor", docFault))
	case c.regressed:
		return reviewOutputs("changes", severityFinding("", "blocking", newFault))
	case !c.older:
		id := c.olderID
		c.olderID = "f-3"

		return reviewOutputs("changes", severityFinding(id, "pre-existing", olderFault))
	}

	return nil
}

// fix repairs what the prompt names and commits, and a prompt about the report alone gets no commit. The reviewer of the rig puts the open findings into its reply text, which the prompt of the fix holds.
func (c *case1747) fix(t *testing.T, prompt string) {
	t.Helper()

	switch {
	case !c.counted:
		c.counted = true
	case !c.documented && strings.Contains(prompt, docFault):
		c.documented = true
	case c.regressed:
		c.regressed = false
	case !c.older && strings.Contains(prompt, olderFault):
		c.older, c.regressed = true, true
	default:
		return
	}

	c.commit(t)
}

func TestExample_TheRunOfTheIssueNeedsFewerReviewsAndFixesThanWithTheOldRules(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		missing                       []string
		reviews, fixes, gates, issues int
	}{
		"the old rules": {[]string{gateWhenReady}, 8, 5, 2, 0},
		"the new rules": {nil, 5, 3, 2, 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			base, file := exampleRig(t, func(int) string { return "approve" })
			oldExample(t, file, tc.missing...)

			writer := newFakeWriter()
			base.h.writer = writer
			run := &case1747{committingRig: newCommittingRig(t, base, onlyImplementMarker)}
			replyToReports(base, badColumns(), CommandOutput{RC: 0})

			inner := base.h.agents.result
			base.h.agents.result = overwriteReview(base, func(request AgentRequest) agent.Result {
				if strings.Contains(request.Prompt, fixMarker) {
					run.fix(t, request.Prompt)
				}

				return inner(request)
			}, run.review)

			result, err := runPipeline(base.h.engine(t), file)
			require.NoError(t, err)

			assert.Len(t, requestsWith(base, reviewMarker), tc.reviews, "reviews")
			assert.Len(t, fixPrompts(base), tc.fixes, "fixes")
			assert.Equal(t, tc.gates, gatesOfRig(base), "gates")
			assert.Len(t, writer.created, tc.issues, "issues")
			assert.True(t, childOf(t, result).Approved)
			assert.Equal(t, run.heads[len(run.heads)-1], childOf(t, result).Head)
		})
	}
}
