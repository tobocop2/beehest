package flow

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/merge"
)

// refusedAs is the verdict of a guard that stops, with its cause and its lines.
func refusedAs(reason merge.Reason, lines ...string) merge.Result {
	return merge.Result{Stop: merge.Refused, Reason: reason, Refusal: lines}
}

// stops writes a hand-off call over the listed items and a command that reports the members that the guards stopped, and the notes.
func (r *handRig) stops(items, extra string) string {
	return r.body(items, extra) + `command(name = "stops", run = ["stops", ",".join(out.merged), ",".join([m.item + ":" + m.reason for m in out.rejected]), ",".join([m.item + ":" + m.reason for m in out.deferred]), out.note])
`
}

// stopsOf is the line of the stops command.
func stopsOf(t *testing.T, rig *handRig) string {
	t.Helper()

	var found []string

	for _, line := range rig.h.commands.ran() {
		if strings.HasPrefix(line, "stops ") {
			found = append(found, line)
		}
	}

	require.Len(t, found, 1)

	return found[0]
}

func TestHandOff_AGuardThatRefusesLeavesTheDraftAndRejectsTheMemberWithEveryLine(t *testing.T) {
	t.Parallel()

	rig := newHandRig(t)
	rig.script("1", rig.view("1", "OPEN", true))
	rig.merger.verdicts["1"] = refusedAs(merge.Plain, "REFUSE: first", "  second")

	_, err := rig.walk(t, rig.stops("1", ""))

	require.NoError(t, err)
	assert.Empty(t, rig.host.pr.marked(), "a refused draft stays a draft")
	assert.Empty(t, notifyRequests(rig.h), "no member waits, so no owner is told")
	assert.Equal(t, "stops  1:REFUSE: first\n  second  ", stopsOf(t, rig))
}

func TestHandOff_AReadyPullRequestThatAGuardRefusesGoesBackToDraft(t *testing.T) {
	t.Parallel()

	rig := newHandRig(t)
	rig.script("1", rig.view("1", "OPEN", false))
	rig.merger.verdicts["1"] = refusedAs(merge.Plain, "REFUSE: no")

	_, err := rig.walk(t, rig.stops("1", ""))

	require.NoError(t, err)
	assert.Equal(t, []string{"1:true"}, rig.host.pr.marked())
	assert.Equal(t, "stops  1:REFUSE: no  ", stopsOf(t, rig))
}

func TestHandOff_AGuardThatDefersPutsTheMemberIntoDeferred(t *testing.T) {
	t.Parallel()

	for name, reason := range map[string]merge.Reason{"a cause that can pass": merge.Transient, "a state that is not settled": merge.Unsettled} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig := newHandRig(t)
			rig.script("1", rig.view("1", "OPEN", true))
			rig.merger.verdicts["1"] = refusedAs(reason, "REFUSE: later")

			_, err := rig.walk(t, rig.stops("1", ""))

			require.NoError(t, err)
			assert.Empty(t, rig.host.pr.marked())
			assert.Empty(t, notifyRequests(rig.h))
			assert.Equal(t, "stops   1:REFUSE: later ", stopsOf(t, rig))
		})
	}
}

func TestHandOff_AReadyMarkThatFailsDefersTheMember(t *testing.T) {
	t.Parallel()

	rig := newHandRig(t)
	rig.script("1", rig.view("1", "OPEN", true))
	rig.host.pr.draftErr[false] = errFake

	_, err := rig.walk(t, rig.stops("1", ""))

	require.NoError(t, err)
	assert.Equal(t, "stops   1:REFUSE: cannot mark the pull request ready ", stopsOf(t, rig))
}

func TestHandOff_AMemberThatAGuardRefusesDoesNotStopTheOtherMember(t *testing.T) {
	t.Parallel()

	rig := newHandRig(t)
	rig.script("1", rig.view("1", "OPEN", true))
	rig.script("3", rig.view("3", "OPEN", true), rig.view("3", "OPEN", false), rig.view("3", "MERGED", false))
	rig.merger.verdicts["1"] = refusedAs(merge.Plain, "REFUSE: no")

	_, err := rig.walk(t, rig.stops("1 3", ""))

	require.NoError(t, err)
	assert.Equal(t, []string{"3:false"}, rig.host.pr.marked())
	assert.Len(t, notifyRequests(rig.h), 1, "the owner is told about the member that waits")
	assert.Equal(t, "stops 3 1:REFUSE: no  ", stopsOf(t, rig))
}

func TestHandOff_TheNotesOfTheGuardsReachTheNoticeAndTheResult(t *testing.T) {
	t.Parallel()

	rig := newHandRig(t)
	rig.script("1", rig.view("1", "OPEN", true), rig.view("1", "MERGED", false))
	rig.merger.verdicts["1"] = merge.Result{Notes: []string{"no check passed", "a child is open"}}

	_, err := rig.walk(t, rig.stops("1", ""))

	require.NoError(t, err)

	notices := notifyRequests(rig.h)
	require.Len(t, notices, 1)
	assert.Contains(t, notices[0].Run[len(notices[0].Run)-1], "\nitem 1: no check passed\na child is open")
	assert.Equal(t, "stops 1   item 1: no check passed\na child is open", stopsOf(t, rig))
}

func TestHandOff_APullRequestThatEndedWhileAGuardJudgedItEndsWithItsState(t *testing.T) {
	t.Parallel()

	for state, want := range map[string]string{"MERGED": "stops 1   ", "CLOSED": "stops  1:the pull request is closed  "} {
		t.Run(state, func(t *testing.T) {
			t.Parallel()

			rig := newHandRig(t)
			rig.script("1", rig.view("1", "OPEN", true), rig.view("1", state, false))
			rig.merger.verdicts["1"] = refusedAs(merge.Plain, "REFUSE: state")

			_, err := rig.walk(t, rig.stops("1", ""))

			require.NoError(t, err)
			assert.Empty(t, rig.host.pr.marked())
			assert.Equal(t, want, stopsOf(t, rig))
		})
	}
}

func TestHandOff_ARefusedReadyPullRequestThatCannotBeDraftedTellsTheOwnerToConvertByHand(t *testing.T) {
	t.Parallel()

	rig := newHandRig(t)
	rig.script("1", rig.view("1", "OPEN", false))
	rig.host.pr.draftErr[true] = errFake
	rig.merger.verdicts["1"] = refusedAs(merge.Plain, "REFUSE: no")

	_, err := rig.walk(t, rig.body("1", ""))

	require.ErrorContains(t, err, "cannot make the pull request of item 1 a draft again. If it is open and ready for review, convert it to a draft by hand")
}

func TestHandOff_TheGuardsGetTheSettingsOfTheCallAndTheFactsOfTheMember(t *testing.T) {
	t.Parallel()

	rig := newHandRig(t)
	rig.host.pr.same = map[string]bool{"rewrite1": true}
	rig.script("1", rig.view("1", "OPEN", true, "rewrite1"), rig.view("1", "MERGED", false, "rewrite1"))

	_, err := rig.walk(t, `hand_off(prs = [struct(item = "1", head = "`+rig.heads["1"]+`", closes = [5], own_draft = 9)], base = "main", repo = "o/r", `+ownWork+`hold = "stop", forbid_text = ["x"], name = "b")
`)

	require.NoError(t, err)
	require.Len(t, rig.merger.handed, 1, "the guards run once, at the ready mark")

	got := rig.merger.handed[0]
	assert.Equal(t, "rewrite1", got.head, "the guards judge the head that is marked ready")
	assert.Equal(t, []string{"me"}, got.settings.Logins)
	assert.Equal(t, []string{"me@x"}, got.settings.Emails)
	assert.Equal(t, "stop", got.settings.Hold)
	assert.Equal(t, []string{"x"}, got.settings.ForbidText)
	assert.Equal(t, []int{5}, got.settings.Closes)
	assert.Equal(t, 9, got.settings.OwnDraft)
	assert.Equal(t, "main", got.settings.Base)
	assert.Equal(t, "o/r", got.settings.Repo)
}

func TestHandOff_AResumeAfterTheReadyStepReplaysTheVerdictOfTheGuards(t *testing.T) {
	t.Parallel()

	rig := newHandRig(t)
	rig.script("1", rig.view("1", "OPEN", true))
	rig.script("3", rig.view("3", "OPEN", true), rig.view("3", "OPEN", false), rig.view("3", "MERGED", false))
	rig.merger.verdicts["1"] = refusedAs(merge.Plain, "REFUSE: no")
	rig.host.pr.onRead = func(item string, read int) {
		if item != "3" || read != 2 {
			return
		}

		if err := rig.h.client(t, testVersion).Cancel(testItem); err != nil {
			t.Error(err)
		}

		rig.h.tick(t)
	}
	file := writeFlow(t, bodyFlow(rig.stops("1 3", "")))
	engine := rig.engine(t)

	_, err := engine.RunFile(testItem, testProject, file, modeOff())

	require.Error(t, err)
	_, err = resumeAndJoin(t, engine, rig.h.client(t, testVersion))

	require.NoError(t, err)
	assert.Len(t, rig.merger.handed, 2, "the resume judges no member again")
	assert.Equal(t, "stops 3 1:REFUSE: no  ", stopsOf(t, rig))
}
