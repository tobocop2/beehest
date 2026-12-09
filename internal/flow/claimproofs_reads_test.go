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

	rig := newHandRig(t)
	rig.script("1", rig.view("1", "OPEN", true), rig.view("1", "OPEN", false), rig.view("1", "MERGED", false))

	const rest = `command(name = "rest", run = ["rest", str(out.deferred), out.tip, out.tree, str(out.gates), str(out.findings), out.note, str(out.unproven), str(out.host_loss), str(out.host_losses)])
`

	_, err := rig.walk(t, rig.body("1", "")+rest)

	require.NoError(t, err)

	var ran []string

	for _, line := range rig.h.commands.ran() {
		if strings.HasPrefix(line, "rest ") {
			ran = append(ran, line)
		}
	}

	assert.Equal(t, []string{strings.Join([]string{"rest", "[]", "", "", "0", "[]", "", "[]", "[]", "0"}, " ")}, ran, "deferred, tip, tree, gates, findings, note, unproven, host_loss and host_losses hold no data")
	assert.Equal(t, []string{"report 1   0"}, filterReport(rig.h.commands.ran()), "merged holds the item that the owner merged")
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
