package flow

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// membersRig is a library rig with members 1 to count, each adding a file of its own. A member listed in red adds bad.txt, which the gate rejects.
func membersRig(t *testing.T, count int, red ...int) *batchRig {
	t.Helper()

	rig := libRig(t)
	states := map[int]string{}

	for i := 1; i <= count; i++ {
		files := map[string]string{fmt.Sprintf("member%d.txt", i): "member\n"}

		for _, r := range red {
			if r == i {
				files = map[string]string{"bad.txt": "bad\n"}
			}
		}

		rig.heads[strconv.Itoa(i)] = rig.branchOn(t, fmt.Sprintf("x%d", i), files)
		states[i] = issueClosed
	}

	rig.h.queue = &fakeQueue{issueStates: states}

	return rig
}

// itemsUpTo lists the items 1 to count, as the call of the library takes them.
func itemsUpTo(count int) string {
	var items []string

	for i := 1; i <= count; i++ {
		items = append(items, strconv.Itoa(i))
	}

	return strings.Join(items, " ")
}

// itemList lists the items from to to, except the skipped ones.
func itemList(from, to int, skip ...int) []string {
	var out []string

	for i := from; i <= to; i++ {
		if !slices.Contains(skip, i) {
			out = append(out, strconv.Itoa(i))
		}
	}

	return out
}

// flakyLines are the flaky lines that a call printed with its command `flaky`.
func flakyLines(rig *batchRig) []string {
	var out []string

	for _, line := range rig.h.commands.ran() {
		if strings.HasPrefix(line, "flaky ") {
			out = append(out, strings.TrimPrefix(line, "flaky "))
		}
	}

	return out
}

// flakyCall is the call of the library that also prints the flaky lines of the result.
func (r *batchRig) flakyCall(items, extra string) string {
	return r.libCall(items, extra) + "    command(name = \"flaky\", run = [\"flaky\", \"|\".join(out.flaky)])\n"
}

func TestBatchLibrary_ARedMemberAtTheStartOfEightCostsSixGates(t *testing.T) {
	t.Parallel()

	rig := membersRig(t, 8, 1)

	require.NoError(t, rig.libWalk(t, rig.libCall(itemsUpTo(8), "")))

	assert.Equal(t, itemList(2, 8), rig.merger.landed(), "every member but the red one lands")
	assert.Len(t, rig.gate.ran(), 6, "the batch, its first half, the first quarter, the red member, its confirm run, then the seven that waited")
	assert.Contains(t, rig.libReport(t), " 1:red ", "the red member is rejected")
}

func TestBatchLibrary_ARedMemberAtTheEndOfEightCostsFiveGates(t *testing.T) {
	t.Parallel()

	rig := membersRig(t, 8, 8)

	require.NoError(t, rig.libWalk(t, rig.libCall(itemsUpTo(8), "")))

	assert.Equal(t, itemList(1, 7), rig.merger.landed())
	assert.Len(t, rig.gate.ran(), 5, "the batch, the first half and the third quarter land, the red member is gated alone, then its confirm run")
}

func TestBatchLibrary_TheHeldBackHalvesAreGatedTogetherAfterARejection(t *testing.T) {
	t.Parallel()

	rig := membersRig(t, 8, 1)

	require.NoError(t, rig.libWalk(t, rig.libCall(itemsUpTo(8), "")))

	gated := rig.gate.ran()
	require.Len(t, gated, 6)
	assert.Equal(t, gated[3], gated[4], "the red member is gated on its tree twice")
	assert.Equal(t, rig.mainTree(t), gated[5], "the members 2 to 8, held back at three levels, are gated once as one union, and that union is what landed")
}

func TestBatchLibrary_TwoRedMembersOfEightCostAtMostNineGates(t *testing.T) {
	t.Parallel()

	rig := membersRig(t, 8, 1, 8)

	require.NoError(t, rig.libWalk(t, rig.libCall(itemsUpTo(8), "")))

	assert.Equal(t, itemList(2, 7), rig.merger.landed())
	assert.LessOrEqual(t, len(rig.gate.ran()), 9)
}

func TestBatchLibrary_AFlakyRedOfTheWholeBatchLandsEveryMember(t *testing.T) {
	t.Parallel()

	rig := membersRig(t, 4)
	rig.gate.flakyAt = []int{1}

	require.NoError(t, rig.libWalk(t, rig.flakyCall(itemsUpTo(4), "")))

	assert.Equal(t, itemList(1, 4), rig.merger.landed(), "the red of the whole batch was by chance, so every member lands")
	assert.Len(t, rig.gate.ran(), 4, "the batch, the first half, the third member, and the confirm run of the fourth, on the tree that the memo held red")
	assert.Empty(t, rig.host.posts(), "no member shows a failure")
}

func TestBatchLibrary_ARedMemberOfOneIsGatedTwiceBeforeItIsRejected(t *testing.T) {
	t.Parallel()

	rig := membersRig(t, 1, 1)

	require.NoError(t, rig.libWalk(t, rig.libCall("1", "")))

	gated := rig.gate.ran()
	require.Len(t, gated, 2)
	assert.Equal(t, gated[0], gated[1], "the confirm run gates the same tree")
	assert.Equal(t, "report  1:red  2  "+noLandingNote, rig.libReport(t))
	assert.Equal(t, []string{"1 beehest/gate failure " + rig.heads["1"]}, rig.host.posts())
}

func TestBatchLibrary_AConfirmRunThatIsGreenLandsTheMemberAndNamesTheFlakyStep(t *testing.T) {
	t.Parallel()

	rig := membersRig(t, 1)
	rig.gate.flakyAt = []int{1}

	require.NoError(t, rig.libWalk(t, rig.flakyCall("1", "")))

	assert.Equal(t, []string{"1"}, rig.merger.landed())
	assert.Len(t, rig.gate.ran(), 2)
	assert.Equal(t, []string{"member 1: the gate failed at command once on its tree and passed on the confirm run"}, flakyLines(rig))
	assert.Empty(t, rig.host.posts(), "a member that passed its confirm run shows no failure")
}

func TestBatchLibrary_AUnionGateIsNeverReusedFromAMemberGate(t *testing.T) {
	t.Parallel()

	rig := membersRig(t, 1)
	body := strings.Replace(rig.libCall("1", ""), "def main(item):\n", "def main(item):\n    command(name = \"checkout\", run = [\"git\", \"checkout\", \"-q\", \"--detach\", \""+rig.heads["1"]+"\"])\n    gate(name = \"item\")\n", 1)

	require.NoError(t, rig.libWalk(t, body))

	gated := rig.gate.ran()
	require.Len(t, gated, 2, "the gate of the member head, then the gate of the union commit that is another commit")
	assert.Equal(t, []string{"1"}, rig.merger.landed())
	assert.Equal(t, "report 1   1  ", rig.libReport(t), "the batch counts its own gate run and no other")
}

func TestBatchLibrary_ALandOfFalseGatesTheUnionAndMergesNothing(t *testing.T) {
	t.Parallel()

	rig := libRig(t)
	before := rig.mainTree(t)

	require.NoError(t, rig.libWalk(t, rig.libCall("1 3", "land = False, ")))

	assert.Empty(t, rig.merger.landed(), "no member reaches the merge")
	assert.Len(t, rig.gate.ran(), 1, "one gate on the union of the two members")
	assert.Equal(t, "report 1,3   1  "+noLandingNote, rig.libReport(t), "the green members are returned, and no read of the landing ran")
	assert.Equal(t, before, rig.mainTree(t))
	assert.Empty(t, rig.host.proofReads(), "nothing landed, so nothing is proven")
}

func TestBatchLibrary_ALandOfFalseSplitsARedUnionAndReturnsTheGreenMembers(t *testing.T) {
	t.Parallel()

	rig := libRig(t)
	before := rig.mainTree(t)

	require.NoError(t, rig.libWalk(t, rig.libCall("3 2 1", "land = False, ")))

	assert.Empty(t, rig.merger.landed())
	assert.Equal(t, "report 1,3 2:red on top of the merged members  5  "+noLandingNote, rig.libReport(t))
	assert.Empty(t, rig.host.posts(), "the union commit is not on the base, so no failure status is posted")
	assert.Equal(t, before, rig.mainTree(t))
}

func TestBatchLibrary_ARedConfirmRunPostsTheFailureOfTheConfirmGateAndNotTheFirstOne(t *testing.T) {
	t.Parallel()

	rig := membersRig(t, 1, 1)
	rig.gate.emptyAt = []int{2}

	require.NoError(t, rig.libWalk(t, rig.libCall("1", "")))

	assert.Len(t, rig.gate.ran(), 2)
	assert.Equal(t, "report  1:red  2  "+noLandingNote, rig.libReport(t), "the confirm run is red too, so the member is rejected")
	assert.Empty(t, rig.host.posts(), "the confirm gate failed no step and judged no code red, so it posts nothing, whatever the first gate failed")
}

func TestBatchLibrary_AFirstRedThatFailedNoStepIsNamedAsSuchWhenTheConfirmRunPasses(t *testing.T) {
	t.Parallel()

	rig := membersRig(t, 1)
	rig.gate.emptyAt = []int{1}

	require.NoError(t, rig.libWalk(t, rig.flakyCall("1", "")))

	assert.Equal(t, []string{"1"}, rig.merger.landed())
	assert.Equal(t, []string{"member 1: the gate failed with no failed step once on its tree and passed on the confirm run"}, flakyLines(rig))
}
