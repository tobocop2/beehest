package flow

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/agent"
)

// namedOtherwise is a finding with the keys title and body where the loop reads path and text.
const namedOtherwise = `[{"id":"","severity":"minor","title":"a.go","body":"the retry never stops"}]`

// secondReview raises the finding f-1, then writes bad in the next review, then approves.
func secondReview(bad func(seen []ledgerEntry) string) ledgerScript {
	return raisedOnce(ledgerList(ledgerFinding("", "a.go", "a")), func(n int, seen []ledgerEntry) string {
		if n == 1 {
			return bad(seen)
		}

		return "[]"
	})
}

func assertCorrected(t *testing.T, request AgentRequest, reason string) {
	t.Helper()

	require.NotNil(t, request.Lost, "the try after a refused file goes on in the session")
	assert.Equal(t, "sess-1", request.Lost.Session)
	assert.Contains(t, request.Lost.Continue, reason)
}

func TestReviewFix_AnApprovedFindingWithOtherKeysIsCorrectedAndTheItemGoesToItsGate(t *testing.T) {
	t.Parallel()

	run := runLedgerLoop(t, ledgerScript{
		review: func(n int, _ []ledgerEntry) string {
			if n == 0 {
				return namedOtherwise
			}

			return ledgerList(ledgerFinding("", "a.go", "the retry never stops"))
		},
		fix:     noFix,
		verdict: "approve",
	}, ledgerExtra)

	require.NoError(t, run.err)
	require.Len(t, run.reviews, 2)
	assertCorrected(t, run.reviews[1], "has no text for the key path and text. A finding is an object with the text keys id, severity, path, text.")
	assert.Equal(t, 1, run.gates)
	require.Len(t, run.ledger, 1)
	assert.Equal(t, "a.go", run.ledger[0].Path)
}

func TestReviewFix_WithNoTryLeftAFindingWithOtherKeysStopsTheItemWithTheReason(t *testing.T) {
	t.Parallel()

	run := runLedgerLoop(t, ledgerScript{
		review:  func(int, []ledgerEntry) string { return namedOtherwise },
		fix:     noFix,
		verdict: "approve",
	}, ledgerExtra)

	require.ErrorContains(t, run.err, "REFUSE: a finding in the output findings has no text for the key path and text.")
	assert.Len(t, run.reviews, 2)
	assert.Zero(t, run.gates)
}

func TestReviewFix_AWrongFindingsOutputIsCorrectedInTheReview(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		bad    func(seen []ledgerEntry) string
		reason string
	}{
		"not a list":    {func([]ledgerEntry) string { return "not json" }, "it is not a JSON list"},
		"not an object": {func([]ledgerEntry) string { return `["a finding"]` }, "a finding is an object with the keys id, severity, path, text."},
		"an unknown id": {func([]ledgerEntry) string { return ledgerList(ledgerFinding("zz-9", "a.go", "a")) }, "the review names the id zz-9"},
		"an id twice": {func(seen []ledgerEntry) string {
			return ledgerList(ledgerFinding(seen[0].ID, "a.go", "a"), ledgerFinding(seen[0].ID, "a.go", "a"))
		}, "the review raised the id f-1 twice"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			run := runLedgerLoop(t, secondReview(c.bad), ledgerExtra)

			require.NoError(t, run.err)
			require.Greater(t, len(run.reviews), 2)
			assertCorrected(t, run.reviews[2], c.reason)
		})
	}
}

// lists is the outputs resolved and wontfix of one fix.
type lists struct{ resolved, wontfix string }

func TestReviewFix_AWrongLedgerOutputOfAFixIsCorrectedInTheFix(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		bad    lists
		reason string
	}{
		"resolved is no list":    {lists{"not json", "[]"}, "the output resolved is"},
		"an unknown resolved":    {lists{`["zz-8"]`, "[]"}, "the output resolved names the id zz-8"},
		"wontfix is no list":     {lists{"[]", "not json"}, "the output wontfix is"},
		"a wontfix of no object": {lists{"[]", `["f-1"]`}, "an entry is an object with the text keys id and reason"},
		"an unknown wontfix":     {lists{"[]", `[{"id":"zz-7","reason":"r"}]`}, "the output wontfix names the id zz-7"},
		"a wontfix, no reason":   {lists{"[]", `[{"id":"f-1","reason":" "}]`}, "gives no reason for the id f-1"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			run := runLedgerLoop(t, ledgerScript{
				review: raisedOnce(ledgerList(ledgerFinding("", "a.go", "a")), nil).review,
				fix: func(n int, _ []ledgerEntry) (string, string) {
					if n == 1 {
						return c.bad.resolved, c.bad.wontfix
					}

					return "[]", "[]"
				},
			}, ledgerExtra)

			require.NoError(t, run.err)
			require.Len(t, run.fixes, 2)
			assertCorrected(t, run.fixes[1], c.reason)
		})
	}
}

func TestReviewFix_AnAnsweredFixWithAWrongLedgerOutputIsCorrected(t *testing.T) {
	t.Parallel()

	answered := `, lane_asks = lambda fix: "which one?" if fix.resolved == "ASK" else "", ` +
		`lane_answers = lambda fix, asked, n, resume: agent(name = "answered", prompt = "prompts/fix.md", resume = fix.session, **resume)`

	run := runLedgerLoop(t, ledgerScript{
		review: raisedOnce(ledgerList(ledgerFinding("", "a.go", "a")), nil).review,
		fix: func(n int, _ []ledgerEntry) (string, string) {
			return []string{"ASK", `["zz-8"]`, "[]"}[min(n, 3)-1], "[]"
		},
	}, answered)

	require.NoError(t, run.err)
	require.Len(t, run.fixes, 3, "the fix that asks is not checked, and the answered fix is corrected")
	assertCorrected(t, run.fixes[2], "the output resolved names the id zz-8")
}

// An answer of the caller's own agent call carries no output_check, and the ledger still refuses its lists.
func TestReviewFix_AnAnsweredFixWithNoOutputCheckStillStopsTheItemOnAWrongLedgerOutput(t *testing.T) {
	t.Parallel()

	answered := `, lane_asks = lambda fix: "which one?" if fix.resolved == "ASK" else "", ` +
		`lane_answers = lambda fix, asked, n, resume: agent(name = "answered", prompt = "prompts/fix.md", model = "sonnet", resume = fix.session, outputs = resume["outputs"])`

	run := runLedgerLoop(t, ledgerScript{
		review: raisedOnce(ledgerList(ledgerFinding("", "a.go", "a")), nil).review,
		fix: func(n int, _ []ledgerEntry) (string, string) {
			return []string{"ASK", `["zz-8"]`}[min(n, 2)-1], "[]"
		},
	}, answered)

	require.ErrorContains(t, run.err, "REFUSE: the output resolved names the id zz-8")
	assert.Len(t, run.fixes, 2)
}

func TestExample_ADecisionThatIsNotListedIsCorrectedInTheDesignStep(t *testing.T) {
	t.Parallel()

	rig, file := exampleRigWithDesign(t, alwaysChanges, noFindings, sameMechanism, `{"decision":"rewrite","reason":"x"}`)
	inner := rig.h.agents.result

	var designs []AgentRequest

	rig.h.agents.result = func(request AgentRequest) agent.Result {
		result := inner(request)
		if strings.Contains(request.Prompt, designMarker) {
			designs = append(designs, request)
			if len(designs) > 1 {
				rig.put(promptOutput(request.Prompt), `{"decision":"replace","reason":"x"}`)
			}
		}

		return result
	}
	rig.h.writer = newFakeWriter()

	_, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	require.Len(t, designs, 2)
	assertCorrected(t, designs[1], "the design step wrote the decision")
}
