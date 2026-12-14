package flow

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/takeover"
)

func TestHandOff_OnlyMergedRejectedAndMovedHoldDataAndEveryOtherFieldIsEmpty(t *testing.T) {
	t.Parallel()

	const rest = `command(name = "rest", run = ["rest", str(out.deferred), out.tip, out.tree, str(out.gates), str(out.findings), out.note, str(out.unproven), str(out.host_loss), str(out.host_losses)])
`

	// Each case ends the member on another path of the call. report is the line that the report command gets on that path.
	cases := map[string]struct {
		views  func(rig *handRig) []fakePull
		report func(rig *handRig) string
	}{
		"merged": {
			func(r *handRig) []fakePull {
				return []fakePull{r.view("1", "OPEN", true), r.view("1", "OPEN", false), r.view("1", "MERGED", false)}
			},
			func(*handRig) string { return "report 1   0" },
		},
		"closed": {
			func(r *handRig) []fakePull {
				return []fakePull{r.view("1", "OPEN", true), r.view("1", "CLOSED", false)}
			},
			func(*handRig) string { return "report   1:the pull request is closed 0" },
		},
		"a draft during the watch": {
			func(r *handRig) []fakePull {
				return []fakePull{r.view("1", "OPEN", true), r.view("1", "OPEN", true)}
			},
			func(*handRig) string { return "report   1:it is a draft 0" },
		},
		"a draft that is not marked ready": {
			func(r *handRig) []fakePull {
				return []fakePull{r.standing("1", true, func(v *fakePull) { v.Conflicting = true })}
			},
			func(*handRig) string { return "report   1:not marked ready: it conflicts with its base branch 0" },
		},
		"a ready pull request that is drafted again": {
			func(r *handRig) []fakePull {
				return []fakePull{r.standing("1", false, func(v *fakePull) { v.Conflicting = true })}
			},
			func(*handRig) string { return "report   1:drafted again: it conflicts with its base branch 0" },
		},
		"moved": {
			func(r *handRig) []fakePull {
				return []fakePull{r.view("1", "OPEN", true), r.view("1", "OPEN", false, "moved1")}
			},
			func(r *handRig) string {
				return "report  1@moved1 1:the head moved to moved1 after the head " + r.heads["1"] + " was marked ready 0"
			},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newHandRig(t)
			rig.script("1", tc.views(rig)...)

			_, err := rig.walk(t, rig.body("1", "")+rest)

			require.NoError(t, err)

			var ran []string

			for _, line := range rig.h.commands.ran() {
				if strings.HasPrefix(line, "rest ") {
					ran = append(ran, line)
				}
			}

			assert.Equal(t, []string{strings.Join([]string{"rest", "[]", "", "", "0", "[]", "", "[]", "[]", "0"}, " ")}, ran, "deferred, tip, tree, gates, findings, note, unproven, host_loss and host_losses hold no data")
			assert.Equal(t, []string{tc.report(rig)}, filterReport(rig.h.commands.ran()))
		})
	}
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
