package flow

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// longText is longer than the engine keeps of one refusal.
var longText = strings.Repeat("x", 3000)

func TestReviewFix_ALongWrongReviewListKeepsItsReason(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct{ findings, reason string }{
		"not a list":         {"not json " + longText, "it is not a JSON list. Write the list as JSON text, and [] for none."},
		"not an object":      {`["` + longText + `"]`, "a finding is an object with the keys id, severity, path, text."},
		"a finding, no path": {`[{"id":"","severity":"P2","text":"` + longText + `"}]`, "has no text for the key path."},
		"an unknown id":      {ledgerList(ledgerFinding(longText, "a.go", "a")), "which the ledger does not hold. The ledger holds no finding yet, so leave every id empty."},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			run := runLedgerLoop(t, ledgerScript{review: func(int, []ledgerEntry) string { return c.findings }, fix: noFix, verdict: "approve"}, ledgerExtra)

			require.ErrorContains(t, run.err, c.reason)
			require.Len(t, run.reviews, 2)
			assertCorrected(t, run.reviews[1], c.reason)
		})
	}
}

func TestReviewFix_ALongWrongFixListKeepsItsReason(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		bad    lists
		reason string
	}{
		"resolved does not parse": {lists{"not json " + longText, "[]"}, "it is not a JSON list. Write the list as JSON text, and [] for none."},
		"a wontfix of no object":  {lists{"[]", `["` + longText + `"]`}, "an entry is an object with the text keys id and reason."},
		"an unknown wontfix":      {lists{"[]", `[{"id":"` + longText + `","reason":"r"}]`}, "which the ledger does not hold. List only known ids."},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			run := runLedgerLoop(t, ledgerScript{
				review: raisedOnce(ledgerList(ledgerFinding("", "a.go", "a")), nil).review,
				fix:    func(int, []ledgerEntry) (string, string) { return c.bad.resolved, c.bad.wontfix },
			}, ledgerExtra)

			require.ErrorContains(t, run.err, c.reason)
			require.Len(t, run.fixes, 2)
			assertCorrected(t, run.fixes[1], c.reason)
		})
	}
}

func TestReviewFix_TheCorrectionEndsAReasonWithOneFullStop(t *testing.T) {
	t.Parallel()

	run := runLedgerLoop(t, ledgerScript{
		review:  func(int, []ledgerEntry) string { return ledgerList(ledgerFinding("N1", "a.go", "a")) },
		fix:     noFix,
		verdict: "approve",
	}, ledgerExtra)

	require.Len(t, run.reviews, 2)
	require.NotNil(t, run.reviews[1].Lost)
	assert.Contains(t, run.reviews[1].Lost.Continue, "leave every id empty. Read `git status`")
}

func TestOutputCheck_AReasonOfBlanksRefusesNothing(t *testing.T) {
	t.Parallel()

	rig := newAgentRig(t)
	rig.answers([]string{goodVerdict}, exited)

	_, err := rig.run(t, showVerdict("outputs = [\"verdict\"], output_check = lambda a: \" \\n\", "), againPrompt)

	require.NoError(t, err)
}
