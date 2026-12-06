package flow

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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
