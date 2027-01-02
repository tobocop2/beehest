package flow

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// pushedTagV1 is the record of a push of the tag v1 at the head aaa by the test item.
const pushedTagV1 = testProject + "|" + testItem + "|v1|aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func TestPushTag_RecordsTheTagAndTheHeadAndAReplayPushesOnce(t *testing.T) {
	t.Parallel()

	h, f := prHarness(t)

	_, err := walkBody(t, h, `pushed = push_tag(name = "t", tag = "v1", head = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
command(name = "seen", run = [pushed.tag, pushed.head])
`)
	require.NoError(t, err)
	assert.Equal(t, []string{pushedTagV1}, f.pushedTags, "the step names the tag and the head")
	assert.Contains(t, h.commands.ran(), "v1 aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "push_tag returns the tag and the head")

	h, f = prHarness(t)
	deps := h.deps()
	deps.Forge = &crashForge{forge: f, crash: newCrash(t, h), on: "comment"}

	crashAndResume(t, h, deps, `push_tag(name = "t", tag = "v1", head = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
pr_comment(text = "x", key = "k", name = "c")
`)
	assert.Equal(t, []string{pushedTagV1}, f.pushedTags, "the resume reads the recorded push and does not push again")

	h, f = prHarness(t)
	deps = h.deps()
	deps.Forge = &crashForge{forge: f, crash: newCrash(t, h), on: "push_tag"}

	crashAndResume(t, h, deps, `push_tag(name = "t", tag = "v1", head = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
`)
	assert.Equal(t, []string{pushedTagV1, pushedTagV1}, f.pushedTags, "a crash between the push and the record pushes the same tag at the same head again, and git passes it")
}

func TestPushTag_ARunThatLostItsClaimPushesNothing(t *testing.T) {
	t.Parallel()

	tag := stepWrite{"push_tag", `push_tag(name = "t", tag = "v1", head = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")`, func(h *harness, _ *fakeWriter) []string { return h.forge.pushedTags }}

	written, err := writeAfter(t, tag, true)

	require.ErrorIs(t, err, errClaimLost)
	assert.Empty(t, written, "the claim was lost before the tag step, so the forge pushes no tag")

	written, err = writeAfter(t, tag, false)

	require.NoError(t, err)
	assert.Len(t, written, 1, "control: with the claim kept, the same tag reaches the forge")
}

func TestPushTag_IsNoPushStepForAFork(t *testing.T) {
	t.Parallel()

	assert.True(t, isPushStep("push#1"), "control: a push with no name is a push step")
	assert.True(t, isPushStep("push:p#1"), "control: a push with a name is a push step")
	assert.False(t, isPushStep("push_tag#1"), "a tag with no name is no push step")
	assert.False(t, isPushStep("push_tag:t#1"), "a tag with a name is no push step")

	push := dbos.StepInfo{StepName: "push#1", Output: `{"outputs":{"branch":"b1","head":"` + headA + `"}}`}
	// The record of a tag step has no branch. The test adds one, so that only the name of the step keeps the record out of the rule.
	tag := dbos.StepInfo{StepName: "push_tag#1", Output: `{"outputs":{"branch":"b1","tag":"v1","head":"` + headA + `"}}`}

	assert.Len(t, recordedPushes("r1", []dbos.StepInfo{push}), 1, "control: a push step gives its head to the fork rule")
	assert.Empty(t, recordedPushes("r1", []dbos.StepInfo{tag}), "a tag step gives no head to the fork rule")
}

func TestPushTag_IsNotHeldByAMergePin(t *testing.T) {
	t.Parallel()

	rig := newBatchRig(t)
	rig.foldOf("1", "3")

	held := &pinHeld{landMerger: rig.merger, member: "1", entered: make(chan struct{}, 1), release: make(chan struct{})}
	deps := rig.deps()
	deps.Batch, deps.Merge = &pinHost{repoHost: rig.host, heads: rig.heads}, held

	engine, err := NewEngine(t.Context(), rig.h.opts, deps)
	require.NoError(t, err)
	require.NoError(t, engine.Launch())
	t.Cleanup(func() { require.NoError(t, engine.Shutdown(t.Context())) })

	merging := writeFlow(t, bodyFlow(rig.membersCall(rig.members("1 3"), "")))
	done := make(chan error, 1)

	go func() {
		_, runErr := engine.RunFile(testItem, testProject, merging, modeOff())
		done <- runErr
	}()

	receive(t, held.entered)

	_, err = pushFrom(t, engine, rig, "pin-a", "1", otherHead)
	require.ErrorIs(t, err, errPushPinned, "control: the push of another head on the pinned branch is refused")

	_, err = engine.RunFile("pin-t", testProject, writeFlow(t, bodyFlow(fmt.Sprintf(`push_tag(name = "t", tag = "1", head = %q)`, otherHead))), modeOff())
	require.NoError(t, err, "a tag at another head is no push to the pinned branch")

	forge := rig.h.forge

	forge.mu.Lock()
	tagged := append([]string{}, forge.pushedTags...)
	forge.mu.Unlock()

	assert.Equal(t, []string{testProject + "|pin-t|1|" + otherHead}, tagged, "the tag reached the forge while the merge held the pin")

	close(held.release)
	require.NoError(t, receive(t, done), "the held merge ends")
}

func TestPushTag_DryRunPushesNothing(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	body := "def main(item):\n    pushed = push_tag(tag = \"v1\", head = \"cccccccccccccccccccccccccccccccccccccccc\", name = \"t\")\n    command(run = [pushed.tag, pushed.head], name = \"seen\")\n"
	require.NoError(t, DryRun(t.Context(), flowModules(), dryFile(t, body), "12", map[string]string{}, &out), out.String())

	assert.Contains(t, out.String(), "push_tag:t#1")
	assert.Contains(t, out.String(), "command:seen#1")
	require.NoError(t, dryForge{}.PushTag(t.Context(), "p", "12", "v1", "cccccccccccccccccccccccccccccccccccccccc"), "the dry forge shows the tag as pushed and has no remote to write")
}

// releaseTagBody is the body of the release-tag example: it tags the head that the gate passed. A copy keeps this core test off the examples folder.
const releaseTagBody = `check = gate(name = "check")

if check.passed:
    push_tag(name = "tag", tag = "release-" + item.id, head = check.head)
`

func TestPushTag_AGateThatPassedGivesTheHeadOfTheTagAndARedGateGivesNone(t *testing.T) {
	t.Parallel()

	h, f := prHarness(t)
	h.gate.results = []GateResult{{Passed: true, Head: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Tree: exampleTree}}

	_, err := walkBody(t, h, releaseTagBody)
	require.NoError(t, err)
	assert.Equal(t, []string{testProject + "|" + testItem + "|release-" + testItem + "|aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}, f.pushedTags, "the tag is the prefix and the id of the item, at the head of the gate")

	h, f = prHarness(t)
	h.gate.results = []GateResult{{Passed: false, Head: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Tree: exampleTree}}

	_, err = walkBody(t, h, releaseTagBody)
	require.NoError(t, err)
	assert.Empty(t, f.pushedTags, "a red gate pushes no tag")
}

func TestPushTag_ARefusedTagStopsTheItem(t *testing.T) {
	t.Parallel()

	h, f := prHarness(t)
	f.pushTagErr = errFake

	_, err := walkBody(t, h, `push_tag(name = "t", tag = "v1", head = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")
command(run = ["after"])
`)
	require.ErrorIs(t, err, errFake)
	assert.Empty(t, h.commands.ran(), "no step runs after a refused tag")
}

// pushTagPins pins the claims of the help text of push_tag to the tests that prove them.
func pushTagPins() []docPin {
	return []docPin{
		{"builtin push_tag", "The push never moves a tag: a tag that is at the head already is no error, and a tag at another commit stops the step.", []string{
			"TestPusher_PushTagAgainAtTheSameCommitPasses",
			"TestPusher_PushTagAtAnotherCommitIsRefusedAndTheRemoteKeepsItsTag",
			"TestPushTag_ARefusedTagStopsTheItem",
		}},
		{"keyword push_tag.head", "the full 40-character commit id of the clone that the tag names, in lower-case hexadecimal.", []string{
			"TestPushTag_ATagOrAHeadThatIsComputedEmptyOrNoFullCommitIdIsRefusedBeforeThePush",
			"TestCheck_PushTagNeedsATagAndAHeadAndTakesNoBranch",
		}},
		{"keyword push_tag.tag", "Git refuses a name that is not valid.", []string{"TestPusher_PushTagRefusesAHostileTagName"}},
	}
}

func TestPushTag_ATagOrAHeadThatIsComputedEmptyOrNoFullCommitIdIsRefusedBeforeThePush(t *testing.T) {
	t.Parallel()

	const full = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

	for name, tc := range map[string]struct{ call, want string }{
		"computed empty tag":     {`push_tag(tag = empty, head = "` + full + `")`, "tag must not be empty"},
		"computed empty head":    {`push_tag(tag = "v1", head = empty)`, "head must be a full 40-character commit id"},
		"a ref name as the head": {`push_tag(tag = "v1", head = "refs/heads/" + "side")`, "head must be a full 40-character commit id"},
		"a short id":             {`push_tag(tag = "v1", head = "aaaaaaa" + "")`, "head must be a full 40-character commit id"},
		"an upper-case id":       {`push_tag(tag = "v1", head = "` + strings.ToUpper(full) + `" + "")`, "head must be a full 40-character commit id"},
	} {
		h, f := prHarness(t)

		_, err := walkBody(t, h, "empty = \"\"\n"+tc.call+"\n")
		require.ErrorContains(t, err, tc.want, name)
		assert.Empty(t, f.pushedTags, name)
	}
}
