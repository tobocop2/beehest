package flow

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/merge"
	"github.com/tobocop2/beehest/internal/model"
)

// addressRead is the command that reads the address that git commits with in the folder of the item.
var addressRead = []string{"git", "config", "user.email"}

// answerAddress gives the reply for the read of the address, and leaves every other command to the rig.
func (rig *agentRig) answerAddress(out CommandOutput) {
	previous := rig.h.commands.reply
	rig.h.commands.reply = func(request CommandRequest) (CommandOutput, error) {
		if slices.Equal(request.Run, addressRead) {
			return out, nil
		}

		if previous == nil {
			return CommandOutput{}, nil
		}

		return previous(request)
	}
}

func TestExampleAddress_AWrongOrAMissingAddressStopsTheItemBeforeTheFirstAgent(t *testing.T) {
	t.Parallel()

	const fix = "Run `git config user.email owner@example.com` in the clone, or correct vars.round.owner_email if it is the wrong value. Then run the item again."

	for name, tc := range map[string]struct {
		out  CommandOutput
		want string
	}{
		"another address": {CommandOutput{Stdout: "old@example.com\n"}, "REFUSE: git commits as old@example.com in the folder of the item, and vars.round.owner_email is owner@example.com. " + fix},
		"no address":      {CommandOutput{RC: 1}, "REFUSE: git has no commit address in the folder of the item, and vars.round.owner_email is owner@example.com. " + fix},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig, file := exampleRig(t, func(int) string { return "approve" })
			rig.answerAddress(tc.out)

			_, err := runPipeline(rig.h.engine(t), file)

			require.ErrorContains(t, err, tc.want)
			assert.Empty(t, rig.h.agents.seen(), "no agent starts for commits that cannot land")
			assert.Empty(t, rig.h.agents.audited(), "the domain audit is an agent too")
		})
	}
}

func TestExampleAddress_TheAddressOfTheOwnerPassesAndARoundWithNoOwnerAddressReadsNone(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		owner string
		out   CommandOutput
		reads int
	}{
		"the address of the owner": {"owner@example.com", CommandOutput{Stdout: "owner@example.com\n"}, 1},
		"the address in capitals":  {"owner@example.com", CommandOutput{Stdout: "Owner@Example.COM\n"}, 1},
		"no owner address":         {"", CommandOutput{Stdout: "old@example.com\n"}, 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rig, file := exampleRig(t, func(int) string { return "approve" })
			rig.setRound("owner_email", tc.owner)
			rig.answerAddress(tc.out)

			result, err := runPipeline(rig.h.engine(t), file)

			require.NoError(t, err)
			assert.True(t, childOf(t, result).Approved)

			reads := 0

			for _, line := range rig.h.commands.ran() {
				if line == "git config user.email" {
					reads++
				}
			}

			assert.Equal(t, tc.reads, reads)
		})
	}
}

// handOffRound is a round of item 1 that hands its pull request to the owner. The views are the reads of that pull request.
func handOffRound(t *testing.T, views ...fakePull) *roundRig {
	t.Helper()

	rig := newRoundRig(t, "1")
	rig.setRound("hand_off", true)

	for i := range views {
		views[i].Head = rig.heads["1"]
	}

	rig.host.pr = &handForge{views: map[string][]fakePull{"1": views}, reads: map[string]int{}, draftErr: map[bool]error{}}

	return rig
}

func TestExampleHandOver_AMemberThatAGuardRefusesGetsTheReasonAndTheHold(t *testing.T) {
	t.Parallel()

	rig := handOffRound(t, fakePull{State: "OPEN", Draft: true})
	rig.merger.verdicts["1"] = refusedAs(merge.Plain, "REFUSE: a commit has no linked account")

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.Empty(t, rig.host.pr.marked())
	assert.Equal(t, []string{testProject + "|1|hold"}, heldOf(rig.writer))
	require.Len(t, notesWithKey(rig.writer, "rejected"), 1)
	assert.Contains(t, notesWithKey(rig.writer, "rejected")[0], "REFUSE: a commit has no linked account")
}

func TestExampleHandOver_ADeferredMemberGetsNoCommentAndNoHoldAndTheMessageOfTheRoundSaysWhy(t *testing.T) {
	t.Parallel()

	rig := handOffRound(t, fakePull{State: "OPEN", Draft: true})
	rig.merger.verdicts["1"] = refusedAs(merge.Transient, "REFUSE: a check still runs")

	printed := runLogged(t, rig, nil)

	const line = "item 1 is deferred: REFUSE: a check still runs"

	assert.Contains(t, printed, line)
	require.NotEmpty(t, rig.questions)
	assert.Contains(t, rig.questions[len(rig.questions)-1], "\n"+line, "the message of the waiting round names the item and the reason")
	assert.Empty(t, rig.host.pr.marked())
	assert.Empty(t, heldOf(rig.writer))
	assert.Empty(t, notesWithKey(rig.writer, "rejected"))
}

func TestExampleRound_TheMessageNamesAnItemThatTheMergeOfTheRoundDeferred(t *testing.T) {
	t.Parallel()

	rig := newRoundRig(t, "1")
	rig.merger.script["1"] = []merge.Result{refusedAs(merge.Transient, "REFUSE: a check still runs")}

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.Equal(t, "README", rig.mainFiles(t), "nothing landed")
	require.NotEmpty(t, rig.questions)
	assert.Contains(t, rig.questions[len(rig.questions)-1], "\nitem 1 is deferred: REFUSE: a check still runs")
	assert.Empty(t, heldOf(rig.writer))
}

func TestExampleHandOver_ARoundWithCIOnceSweepsTheMergedLaneAndNotTheIntegrationBranch(t *testing.T) {
	t.Parallel()

	rig := handOffRound(t, fakePull{State: "OPEN", Draft: true}, fakePull{State: "MERGED"})
	rig.project.Vars[model.CIOnceVar] = true
	rig.project.BaseBranch = "trunk"
	rig.h.forge.workflows = 1

	_, err := rig.run(t)

	require.NoError(t, err)
	require.Len(t, rig.merger.handed, 1)

	names := stepNames(t, rig.last)

	assert.Len(t, cioStepsWith(names, "ci_sweep:ci-sweep-merged-"), 1, "one merged lane, one sweep")
	assert.Empty(t, cioStepsWith(names, "ci_sweep:ci-sweep-land-"), "the owner merges, so the round moved no integration branch")
}

func TestExampleHandOver_TheGuardsReadTheOwnerTheHoldLabelAndTheForbiddenTextAndTheRoundPrintsTheirNotes(t *testing.T) {
	t.Parallel()

	rig := handOffRound(t, fakePull{State: "OPEN", Draft: true}, fakePull{State: "MERGED"})
	rig.merger.verdicts["1"] = merge.Result{Notes: []string{"no check passed on the head"}}

	printed := runLogged(t, rig, nil)

	assert.Contains(t, printed, "item 1: no check passed on the head")
	require.Len(t, rig.merger.handed, 1)

	got := rig.merger.handed[0].settings
	assert.Equal(t, []string{shipOwner}, got.Logins)
	assert.Equal(t, []string{shipMail}, got.Emails)
	assert.Equal(t, "hold", got.Hold)
	assert.NotEmpty(t, got.ForbidText)
	assert.Equal(t, "main", got.Base)
}
