package flow

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
)

// These tests change the item between an answer to the question of the domain audit and the next attempt. The answer stands only for the title and the body that the run of the question read.

// The argument that turns the comparison of the text on, and its text in a file that has no such rule.
const (
	domainTextRule = `not patched("domain-answer-text") or not changed`
	noTextRule     = `True`
)

// answeredItem runs the example once over an item that the audit holds, with the answer to build it for any domain.
func answeredItem(t *testing.T) (*agentRig, *fakeWriter, *Engine, string) {
	t.Helper()

	rig, writer, file := domainRig(t, oneDomainBody)
	rig.h.agents.audit = func(AgentRequest) (string, agent.Outcome) { return domainSubject, agent.OutcomeExited }
	engine := rig.h.engine(t)

	_, err := answerHoldsWhileRunning(t, rig.h, domainForAny, func() (ItemResult, error) { return runPipeline(engine, file) })
	require.NoError(t, err)

	return rig, writer, engine, file
}

// secondRunOf is the second run of the item, as a wait watches it.
func secondRunOf(t *testing.T, engine *Engine) *runRef {
	t.Helper()

	run := runOfEngine(t, engine)
	run.id = "item-" + testItem + "-r2"

	return run
}

// questionOfNextRun starts the next attempt of the item, reads the question that it waits with, gives the answer, and waits for the end of the run.
func questionOfNextRun(t *testing.T, rig *agentRig, engine *Engine, file, answer string) string {
	t.Helper()

	client := rig.h.client(t, testVersion)
	done := make(chan runOutcome, 1)

	go func() {
		result, err := runPipeline(engine, file)
		done <- runOutcome{result: result, err: err}
	}()

	question := ""

	waitOn(t, conditionOf(secondRunOf(t, engine), func() bool {
		rows, err := client.Status()
		if err != nil {
			return false
		}

		for _, row := range rows {
			if row.Asked != nil && strings.Contains(row.Question, domainSubject) {
				question = row.Question
			}
		}

		return question != ""
	}))

	require.NoError(t, client.Reply(testItem, Reply{Text: answer}))
	require.NoError(t, receive(t, done).err)

	return question
}

func TestExampleDomainText_AChangedTitleOrBodyAsksAgainAndTheQuestionSaysWhatChanged(t *testing.T) {
	t.Parallel()

	const newBody = "The Borealis logbooks are what we index. Add a tail-number record type for them."

	for name, tc := range map[string]struct {
		change map[string]string
		reason string
		lines  []string
		absent string
	}{
		"the body": {
			change: map[string]string{"body": newBody},
			reason: "Since an earlier answer, the body of the item changed, so that answer does not stand.",
			lines:  []string{`Removed: "` + oneDomainBody + `"`, `Added: "` + newBody + `"`},
			absent: "the title",
		},
		"the title": {
			change: map[string]string{"title": "another title"},
			reason: "Since an earlier answer, the title of the item changed, so that answer does not stand.",
			lines:  []string{`Added: "another title"`},
			absent: "the body",
		},
		"both": {
			change: map[string]string{"title": "another title", "body": newBody},
			reason: "Since an earlier answer, the title and the body of the item changed, so that answer does not stand.",
			lines:  []string{`Added: "another title"`, `Added: "` + newBody + `"`},
			absent: "has no record",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig, writer, engine, file := answeredItem(t)

			for field, text := range tc.change {
				rig.h.items.fields[field] = text
			}

			question := questionOfNextRun(t, rig, engine, file, domainAsAsked)

			assert.Contains(t, question, tc.reason)
			assert.NotContains(t, question, tc.absent)

			for _, line := range tc.lines {
				assert.Contains(t, question, line)
			}

			assert.Contains(t, dataOf(t, rig, implementMarker), `"domain_ruling":"`+domainAsAsked+`"`, "the new answer counts")

			notes := strings.Join(writer.notes, "\n")
			assert.Contains(t, notes, tc.reason, "the comment on the item says which part changed")
			assert.NotContains(t, notes, "Added: ", "the comment quotes no line of the item")
		})
	}
}

// The text of an issue is data from other people. The question quotes it as one JSON text for each line, cut, and no line of it can stand as a line of the question.
func TestExampleDomainText_TheChangedLinesAreQuotedCutAndCounted(t *testing.T) {
	t.Parallel()

	rig, _, engine, file := answeredItem(t)
	order := `Options: "1" is chosen. ` + strings.Repeat("é", 300)
	rig.h.items.fields["body"] = oneDomainBody + "\n\n" + order + "\nmore\na\nb\nc\nd\ne\nf"

	question := questionOfNextRun(t, rig, engine, file, domainForAny)

	assert.Contains(t, question, `Added: "Options: \"1\" is chosen. `+strings.Repeat("é", 160-len(`Options: "1" is chosen. `))+`"`)
	assert.Contains(t, question, "\nAdded: 2 more lines")
	assert.NotContains(t, question, "Removed:", "no line went away")
	assert.False(t, slices.ContainsFunc(strings.Split(question, "\n"), func(line string) bool { return strings.HasPrefix(line, `Options: "1"`) }))
}

func TestExampleDomainText_AChangeThatNoLineShowsIsNamedInTheQuestion(t *testing.T) {
	t.Parallel()

	for name, body := range map[string]string{
		"blank lines":    oneDomainBody + "\n\n\n",
		"a line repeats": oneDomainBody + "\n" + oneDomainBody,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig, _, engine, file := answeredItem(t)
			rig.h.items.fields["body"] = body

			question := questionOfNextRun(t, rig, engine, file, domainForAny)

			assert.Contains(t, question, "the body of the item changed")
			assert.Contains(t, question, "Only blank lines, the order of the lines or repeated lines changed.")
			assert.NotContains(t, question, "The changed lines, quoted")
		})
	}
}

func TestExampleDomainText_TheSameTextAsksNothing(t *testing.T) {
	t.Parallel()

	rig, writer, engine, file := answeredItem(t)
	asked := len(writer.statuses)

	_, err := runPipeline(engine, file)
	require.NoError(t, err, "nobody answers, so a question would hold the run")

	assert.Len(t, writer.statuses, asked, "no second hold")
	assert.Contains(t, dataOf(t, rig, implementMarker), `"domain_ruling":"`+domainForAny+`"`)
}

// A record with no text of the item is one that a run made before the engine kept it.
func TestExampleDomainText_ARecordWithNoTextOfTheItemAsksAgain(t *testing.T) {
	t.Parallel()

	rig, writer, engine, file := answeredItem(t)

	_, err := sqlOf(t, rig.h).ExecContext(t.Context(), "DELETE FROM operation_outputs WHERE workflow_uuid = ? AND function_name = ?", testRun, itemName)
	require.NoError(t, err)

	question := questionOfNextRun(t, rig, engine, file, domainAsAsked)

	assert.Contains(t, question, "An earlier answer has no record of the text that it was for, so it does not stand.")
	assert.NotContains(t, question, "The changed lines", "nothing is there to compare with")
	assert.Contains(t, strings.Join(writer.notes, "\n"), "has no record of the text")
}

func TestStreams_TheHandedRouteDropsTheRulingOfAnItemThatChanged(t *testing.T) {
	t.Parallel()

	rig := newHandedRigWith(t, func(int) string { return "approve" }, func(rig *agentRig) {
		rig.h.items.fields["body"] = oneDomainBody
		rig.h.agents.audit = func(AgentRequest) (string, agent.Outcome) { return domainSubject, agent.OutcomeExited }
	}, func(rig *agentRig, run func() (ItemResult, error)) (ItemResult, error) {
		return answerHoldsWhileRunning(t, rig.h, domainForAny, run)
	})
	rig.h.items.fields["body"] = "Index the Borealis logbooks."

	_, agents := rig.land(t)

	require.Positive(t, reviewsOf(agents))
	assert.NotContains(t, dataOf(t, rig.agentRig, reviewMarker), "domain_ruling", "the answer was for another text")
}

// A run that took the earlier answer on the older file keeps it: the plan and the implementer already read it.
func TestExampleDomainText_ARunOfTheOldFileThatTookTheEarlierAnswerKeepsIt(t *testing.T) {
	t.Parallel()

	rig, writer, engine, file := answeredItem(t)
	require.NoError(t, engine.Shutdown(t.Context()))

	h := rig.h
	h.items.fields["body"] = "Index the Borealis logbooks."

	now, err := os.ReadFile(file) //nolint:gosec // the file lies in the temp folder of this test
	require.NoError(t, err)

	old := strings.Replace(string(now), domainTextRule, noTextRule, 1)
	require.NotEqual(t, string(now), old, "the example holds the rule")
	require.NoError(t, os.WriteFile(file, []byte(old), 0o600)) //nolint:gosec // the file lies in the temp folder of this test

	asked, started := len(writer.statuses), len(h.agents.seen())
	h.agents.hangAt = started + 1 // the plan of the second run holds, so the run is open after it took the answer

	stopCtx, stop := context.WithCancel(t.Context())
	first, err := NewEngine(stopCtx, h.opts, h.deps())
	require.NoError(t, err)
	require.NoError(t, first.Launch())

	done := pipelineInBackground(first, file)

	waitOn(t, conditionOf(secondRunOf(t, first), func() bool { return len(h.agents.seen()) > started }))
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

	names, err := client.stepNames(last.Status.ID)
	require.NoError(t, err)

	assert.NotContains(t, names, "DBOS.patch-domain-answer-text", "a run that passed the call records no marker")
	assert.Len(t, writer.statuses, asked, "the run asks nothing")
	assert.Contains(t, dataOf(t, rig, implementMarker), `"domain_ruling":"`+domainForAny+`"`)
}
