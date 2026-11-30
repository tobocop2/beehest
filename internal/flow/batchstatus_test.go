package flow

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// statusesGiven lists each status that the merge calls were given, as "context state sha", in the order of the calls.
func (m *landMerger) statusesGiven() []string {
	m.mu.Lock()
	defer m.mu.Unlock()

	var got []string

	for _, settings := range m.given {
		for _, status := range settings.Statuses {
			got = append(got, status.Context+" "+string(status.State)+" "+status.SHA)
		}
	}

	return got
}

func TestMerge_EachMergeOfAGreenUnionCarriesTheGateStatusOfItsHeadAndTheReviewStatusOfAnApprovedOne(t *testing.T) {
	t.Parallel()

	rig := newBatchRig(t)
	rig.foldOf("1", "3")
	members := `[struct(item = "1", head = "` + rig.heads["1"] + `", approved = True, closes = []), struct(item = "3", head = "` + rig.heads["3"] + `", closes = [])]`

	_, err := rig.walk(t, rig.membersCall(members, ""))

	require.NoError(t, err)
	assert.Equal(t, []string{
		"beehest/review success " + rig.heads["1"],
		"beehest/gate success " + rig.heads["1"],
		"beehest/gate success " + rig.heads["3"],
	}, rig.merger.statusesGiven(), "the merge run of each member posts these after its guards")
	assert.Equal(t, []string{"1", "3"}, rig.merger.landed())
}

func TestMerge_AMemberThatFailsTheGateGetsAFailureStatusOnItsHeadAndNoMerge(t *testing.T) {
	t.Parallel()

	rig := newBatchRig(t)

	_, err := rig.walk(t, rig.call("2", ""))

	require.NoError(t, err)
	assert.Equal(t, []string{"2 beehest/gate failure " + rig.heads["2"]}, rig.host.posts(), "the red gate shows on the pull request as a failure")
	assert.Empty(t, rig.merger.statusesGiven(), "no merge runs, so no merge carries a status")
	assert.Empty(t, rig.merger.landed())
	assert.Contains(t, rig.reportLine(t), " 2:the gate failed on the union commit ")
}

func TestMerge_AFailureStatusThatWasSkippedSaysWhyInTheReasonOfTheMember(t *testing.T) {
	t.Parallel()

	rig := newBatchRig(t)
	rig.host.skipped = "no commit status was posted"

	_, err := rig.walk(t, rig.call("2", ""))

	require.NoError(t, err)
	assert.Contains(t, rig.reportLine(t), ". no commit status was posted ")
}

func TestMerge_AFailureStatusThatTheForgeRefusesEndsTheCall(t *testing.T) {
	t.Parallel()

	rig := newBatchRig(t)
	rig.host.postErr = errFake

	_, err := rig.walk(t, rig.call("2", ""))

	require.ErrorContains(t, err, "merge 2: ")
	assert.Empty(t, rig.merger.landed())
}

func TestMerge_ARedUnionOfSeveralMembersRejectsThemAllAndPostsNoStatus(t *testing.T) {
	t.Parallel()

	rig := newBatchRig(t)

	_, err := rig.walk(t, rig.call("1 2", ""))

	require.NoError(t, err)
	assert.Empty(t, rig.host.posts(), "the gate of the union blames no member, so no green pull request gets a failure")
	assert.Empty(t, rig.merger.landed())
	assert.Contains(t, rig.reportLine(t), "which holds several members, so no member is blamed and no status is posted.")
}
