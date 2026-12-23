package flow

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// whenReady turns on the rules of gate_when_ready for a ledger test.
const whenReady = ", gate_when_ready = True"

func olderFinding(id, severity string) string {
	return jsonText(map[string]string{"id": id, "severity": severity, "path": "a.go", "text": "an older fault"})
}

func TestReviewFix_AnOlderFaultStaysInTheLedgerWhenTheNextReviewOmitsItAndNoFixGetsIt(t *testing.T) {
	t.Parallel()

	run := runLedgerLoop(t, raisedOnce(ledgerList(olderFinding("", "pre-existing"), ledgerFinding("", "b.go", "a fault of the change")), nil), whenReady)

	require.NoError(t, run.err)
	require.Len(t, run.fixes, 1)
	require.Len(t, run.fixSaw[0], 1, "the ledger of the fix holds the finding of the change only")
	assert.Equal(t, "f-2", run.fixSaw[0][0].ID)
	assert.Contains(t, run.fixes[0].Prompt, "FIX")
	assert.Equal(t, "older", byID(run.reviewSaw[1], "f-1").State, "the next review sees the older fault")
	assert.Equal(t, "older", byID(run.ledger, "f-1").State)
	assert.Equal(t, "fixed", byID(run.ledger, "f-2").State)
}

func TestReviewFix_AReviewWithOlderFaultsOnlyApprovesAndOneWithAnotherFindingDoesNot(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		first string
		extra string
		fixes int
	}{
		"older faults only":                    {ledgerList(olderFinding("", "pre-existing"), olderFinding("", "pre-existing")), whenReady, 0},
		"an older fault and another finding":   {ledgerList(olderFinding("", "pre-existing"), olderFinding("", "minor")), whenReady, 1},
		"older faults only with the old rules": {ledgerList(olderFinding("", "pre-existing")), "", 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			run := runLedgerLoop(t, raisedOnce(tc.first, nil), tc.extra)
			require.NoError(t, run.err)
			assert.Len(t, run.fixes, tc.fixes)
		})
	}
}

func TestReviewFix_AnOlderFaultThatAReviewRaisesWithAnotherSeverityIsOpenAgain(t *testing.T) {
	t.Parallel()

	run := runLedgerLoop(t, raisedOnce(ledgerList(olderFinding("", "pre-existing")), func(n int, _ []ledgerEntry) string {
		if n == 1 {
			return ledgerList(olderFinding("f-1", "blocking"))
		}

		return "[]"
	}), whenReady)

	require.NoError(t, run.err)
	require.Len(t, run.ledger, 1)
	assert.Equal(t, "open", run.ledger[0].State, "the change makes the fault worse, so it is a finding of the item")
}

// The list of a review holds one older fault, and its output open names a fault of the change. The number of the lines does not say which fault a line names, so any line stops the approval.
func TestExample_AReviewWithAnOpenLineDoesNotApproveWhenItsListHoldsOlderFaultsOnly(t *testing.T) {
	t.Parallel()

	for name, open := range map[string]string{
		"a line about another fault": "the retry never stops",
		"more lines than findings":   olderFault + "\n\nthe retry never stops",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig, _, file := olderRig(t, olderFault)
			inner := rig.h.agents.result
			reviews := 0

			rig.h.agents.result = overwriteReview(rig, inner, func() map[string]string {
				reviews++
				if reviews > 1 {
					return nil
				}

				return map[string]string{"verdict": "changes", "regressions": "0", "open": open, "findings": severityFinding("", "pre-existing", olderFault), "mechanism": "", "dependency": ""}
			})

			result, err := runPipeline(rig.h.engine(t), file)
			require.NoError(t, err)

			require.Len(t, fixPrompts(rig), 1, "the finding that the list lacks gets its fix")
			assert.Contains(t, fixPrompts(rig)[0], "Do not fix these findings: the base has them too, and they are not part of this item: f-1 (a.go).")
			assert.True(t, childOf(t, result).Approved)
		})
	}
}

// The first review lists an older fault and a fault of the change. The fix repairs the second and writes the first off, which is not its decision.
func TestExample_AWontfixOfAFixDoesNotHideAnOlderFault(t *testing.T) {
	t.Parallel()

	base, file := exampleRigWithFindings(t, changesThrough(1), findingsOf(map[int]string{1: ledgerList(
		jsonText(map[string]string{"id": "", "severity": "pre-existing", "path": "a.go", "text": olderFault}),
		jsonText(map[string]string{"id": "", "severity": "blocking", "path": "b.go", "text": "the retry never stops"}),
	)}))
	rig := newCommittingRig(t, base, onlyImplementMarker, fixMarker)
	writer := newFakeWriter()
	rig.h.writer = writer
	wontfixOnTheFirstFix(rig.agentRig, `[{"id":"f-1","reason":"the base has it too"}]`)

	result, err := runPipeline(rig.h.engine(t), file)
	require.NoError(t, err)

	assert.True(t, childOf(t, result).Approved)
	require.Len(t, writer.created, 1, "the older fault gets its issue")
	assert.Contains(t, writer.created[0], ":older-f-1|"+olderFault)
	assert.Contains(t, noteWith(rig.agentRig, "older faults")+noteWith(rig.agentRig, "The issues for them"), "The issues for them: n-1.")
	assert.NotContains(t, strings.Join(rig.h.forge.notes, "\n"), "wontfix", "the approval does not list the older fault as a wontfix")
}

func TestReviewFix_AWontfixOfAnOlderFaultKeepsItsStateAndStillNeedsAReason(t *testing.T) {
	t.Parallel()

	script := raisedOnce(ledgerList(olderFinding("", "pre-existing"), ledgerFinding("", "b.go", "a fault of the change")), nil)
	script.fix = func(int, []ledgerEntry) (string, string) {
		return "[]", `[{"id":"f-1","reason":"the base has it too"}]`
	}
	run := runLedgerLoop(t, script, whenReady)

	require.NoError(t, run.err)
	assert.Equal(t, "older", byID(run.ledger, "f-1").State)
	assert.Empty(t, byID(run.ledger, "f-1").Reason)

	script.fix = func(int, []ledgerEntry) (string, string) { return "[]", `[{"id":"f-1","reason":" "}]` }
	run = runLedgerLoop(t, script, whenReady)

	require.ErrorContains(t, run.err, "the output wontfix gives no reason for the id f-1")
}
