package flow

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/workflow"
)

func TestMerge_ARunThatEndedAfterTheAnswerOfAPersonAndResumesMergesWithTheSameAnsweredLogin(t *testing.T) {
	t.Parallel()

	rig := newBatchRig(t)
	rig.host.tipErrs = []error{errFake, errFake, errFake}
	engine := rig.engine(t)
	done := rig.runFlowAs(t, engine, "1", rig.approveFlow())
	client := rig.h.client(t, testVersion)

	waitOn(t, waiting[struct{}]{what: "the run to show who it asks", run: runOfEngine(t, engine), read: func() (struct{}, bool, error) {
		return struct{}{}, askedOf(t, client) != nil, nil
	}})

	rig.h.forge.say(7, "ann", "approve "+rig.heads["1"])

	require.ErrorIs(t, receive(t, done).err, errFake, "the tip read of the merge fails after the answer was recorded")
	assert.Empty(t, rig.merger.given)

	_, err := resultOfHandle(t, engine.ctx, resumeRunOf(t, engine, client, "1"))

	require.NoError(t, err)
	require.Len(t, rig.merger.given, 1)
	assert.Equal(t, []string{"ann"}, rig.merger.given[0].Answered, "the read of the answers is no step, so the replay of the recorded steps reads the record again and finds the same login")
}

func TestMerge_AnApprovalThatCannotBeReadEndsTheMemberWithTheErrorOfTheRead(t *testing.T) {
	t.Parallel()

	engine, err := NewEngine(t.Context(), newHarness(t).opts, Deps{})
	require.NoError(t, err)
	require.NoError(t, engine.Shutdown(t.Context()))

	s := &script{e: engine, in: ItemInput{Item: testItem}}

	_, err = s.approvedByAnswer("approve-1", "h1")
	require.ErrorContains(t, err, "list the earlier runs of item 12")

	_, err = (&batchBase{s: s}).mergeMember(t.Context(), workflow.PullRequest{Item: "1", Head: "h1"}, "", "", nil)
	require.ErrorContains(t, err, "list the earlier runs of item 12")
}

func TestApprovers_ListsTheForgeLoginOfEachAnswerThatSaysApproveAtTheHead(t *testing.T) {
	t.Parallel()

	proofs := map[string]forgeProof{"bo": {Login: "bo-login"}, "ann": {Login: "ann-login"}, "cy": {Login: "cy-login"}}

	cases := map[string]struct {
		read waitRead
		want []string
	}{
		"two answers in the order of the names": {
			read: waitRead{Answers: map[string]string{"bo": "approve h1", "ann": "approve h1"}, Verified: proofs},
			want: []string{"ann-login", "bo-login"},
		},
		"an answer of another head": {
			read: waitRead{Answers: map[string]string{"ann": "approve h2"}, Verified: proofs},
		},
		"an answer that is not an approval": {
			read: waitRead{Answers: map[string]string{"ann": "reject"}, Verified: proofs},
		},
		"an answer that the forge did not show": {
			read: waitRead{Answers: map[string]string{"ann": "approve h1"}, Verified: map[string]forgeProof{"bo": {Login: "bo-login"}}},
		},
		"an answer of a wait that timed out": {
			read: waitRead{Answers: map[string]string{"ann": "approve h1"}, Verified: proofs, TimedOut: true},
		},
		"a record from before the proof existed": {
			read: waitRead{Answer: "approve h1"},
		},
	}

	for name, one := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, one.want, one.read.approvers("h1"))
		})
	}
}

// approveFlow waits for the approval of item 1 by ann on pull request 7, then merges item 1 at its head.
func (r *batchRig) approveFlow() string {
	head := r.heads["1"]

	return "def main(item):\n" +
		"    wait(\"Approve?\", name = \"approve-1\", to = [\"ann\"], via = 7, choices = [\"approve " + head + "\", \"reject\"], timeout = \"1h\")\n" +
		"    merge(members = [struct(item = \"1\", head = \"" + head + "\", closes = [])], base = \"main\", repo = \"o/r\", name = \"b\")\n"
}

// answerApproval runs approveFlow as item 1, lets the person ann say the text on pull request 7, and returns the outcome of the run.
func (r *batchRig) answerApproval(t *testing.T, say string) runOutcome {
	t.Helper()

	engine := r.engine(t)
	done := r.runFlowAs(t, engine, "1", r.approveFlow())
	client := r.h.client(t, testVersion)

	waitOn(t, waiting[struct{}]{what: "the run to show who it asks", run: runOfEngine(t, engine), read: func() (struct{}, bool, error) {
		return struct{}{}, askedOf(t, client) != nil, nil
	}})

	r.h.forge.say(7, "ann", say)

	return receive(t, done)
}

func TestMerge_ThePersonWhoAnsweredApproveAtTheHeadReachesTheMergeAsAnsweredLogin(t *testing.T) {
	t.Parallel()

	rig := newBatchRig(t)
	out := rig.answerApproval(t, "approve "+rig.heads["1"])

	require.NoError(t, out.err)
	require.Len(t, rig.merger.given, 1)
	assert.Equal(t, []string{"ann"}, rig.merger.given[0].Answered)
}

func TestMerge_AnAnswerThatIsNotAnApprovalReachesTheMergeWithNoAnsweredLogin(t *testing.T) {
	t.Parallel()

	rig := newBatchRig(t)
	out := rig.answerApproval(t, "reject")

	require.NoError(t, out.err)
	require.Len(t, rig.merger.given, 1)
	assert.Empty(t, rig.merger.given[0].Answered)
}
