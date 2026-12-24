package flow

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/merge"
	"github.com/tobocop2/beehest/internal/takeover"
)

func TestHandOff_OnlyMergedRejectedDeferredNoteAndMovedHoldDataOnEveryPath(t *testing.T) {
	t.Parallel()

	const rest = `command(name = "rest", run = ["rest", out.tip, out.tree, str(out.gates), str(out.findings), str(out.unproven), str(out.host_loss), str(out.host_losses)])
command(name = "held", run = ["held", ",".join([r.item + ":" + r.reason for r in out.deferred]), out.note])
`

	open := func(r *handRig, draft bool) fakePull { return r.view("1", "OPEN", draft) }
	conflicting := func(v *fakePull) { v.Conflicting = true }

	// Each case ends the member on another path of the call. report is the line of merged, moved and rejected, and held is the line of deferred and note.
	cases := map[string]struct {
		set    func(rig *handRig)
		report func(rig *handRig) string
		held   string
	}{
		"merged": {
			set:    func(r *handRig) { r.script("1", open(r, true), open(r, false), r.view("1", "MERGED", false)) },
			report: fixedLine("report 1   0"),
			held:   "held  ",
		},
		"closed": {
			set:    func(r *handRig) { r.script("1", open(r, true), r.view("1", "CLOSED", false)) },
			report: fixedLine("report   1:the pull request is closed 0"),
			held:   "held  ",
		},
		"a draft during the watch": {
			set:    func(r *handRig) { r.script("1", open(r, true), open(r, true)) },
			report: fixedLine("report   1:it is a draft 0"),
			held:   "held  ",
		},
		"a draft that is not marked ready": {
			set:    func(r *handRig) { r.script("1", r.standing("1", true, conflicting)) },
			report: fixedLine("report   1:not marked ready: it conflicts with its base branch 0"),
			held:   "held  ",
		},
		"a ready pull request that is drafted again": {
			set:    func(r *handRig) { r.script("1", r.standing("1", false, conflicting)) },
			report: fixedLine("report   1:drafted again: it conflicts with its base branch 0"),
			held:   "held  ",
		},
		"moved": {
			set: func(r *handRig) { r.script("1", open(r, true), r.view("1", "OPEN", false, "moved1")) },
			report: func(r *handRig) string {
				return "report  1@moved1 1:the head moved to moved1 after the head " + r.heads["1"] + " was marked ready 0"
			},
			held: "held  ",
		},
		"refused by a guard": {
			set: func(r *handRig) {
				r.script("1", open(r, true))
				r.merger.verdicts["1"] = refusedAs(merge.Plain, "REFUSE: no")
			},
			report: fixedLine("report   1:REFUSE: no 0"),
			held:   "held  ",
		},
		"deferred by a guard": {
			set: func(r *handRig) {
				r.script("1", open(r, true))
				r.merger.verdicts["1"] = refusedAs(merge.Transient, "REFUSE: later")
			},
			report: fixedLine("report    0"),
			held:   "held 1:REFUSE: later ",
		},
		"marked ready with a note": {
			set: func(r *handRig) {
				r.script("1", open(r, true), r.view("1", "MERGED", false))
				r.merger.verdicts["1"] = merge.Result{Notes: []string{"a child is open"}}
			},
			report: fixedLine("report 1   0"),
			held:   "held  item 1: a child is open",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newHandRig(t)
			tc.set(rig)

			_, err := rig.walk(t, rig.body("1", "")+rest)

			require.NoError(t, err)

			ran := rig.h.commands.ran()

			assert.Equal(t, []string{strings.Join([]string{"rest", "", "", "0", "[]", "[]", "[]", "0"}, " ")}, linesOf(ran, "rest "), "tip, tree, gates, findings, unproven, host_loss and host_losses hold no data")
			assert.Equal(t, []string{tc.report(rig)}, filterReport(ran))
			assert.Equal(t, []string{tc.held}, linesOf(ran, "held "))
		})
	}
}

// fixedLine is the report of a case that does not depend on the rig.
func fixedLine(line string) func(*handRig) string {
	return func(*handRig) string { return line }
}

// linesOf lists the commands that ran and start with prefix.
func linesOf(ran []string, prefix string) []string {
	var lines []string

	for _, line := range ran {
		if strings.HasPrefix(line, prefix) {
			lines = append(lines, line)
		}
	}

	return lines
}

func TestPRTakeStep_TheResultHoldsTheLinesAndThePullRequestOfTheCall(t *testing.T) {
	t.Parallel()

	spy := &spyRounds{take: takeover.Result{Lines: []string{"a", "b"}}}

	h, _, _, err := runRound(t, spy, roundCall(`pr_take(pr = 7, me = "owner", idle = "1", grace = "1", step = "apply")`, "lines"))

	require.NoError(t, err)
	assert.Equal(t, `["a", "b"]`, strings.Join(seenBy(t, h), " "))

	h, _, _, err = runRound(t, &spyRounds{take: takeover.Result{Lines: []string{"a"}}}, roundCall(`pr_take(pr = 7, me = "owner", idle = "1", grace = "1", step = "apply")`, "pr"))

	require.NoError(t, err)
	assert.Equal(t, []string{"7"}, seenBy(t, h))
}
