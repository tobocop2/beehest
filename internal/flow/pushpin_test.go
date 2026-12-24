package flow

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tobocop2/dbos-transact-golang/dbos"

	"github.com/tobocop2/beehest/internal/landing"
	"github.com/tobocop2/beehest/internal/merge"
)

// heldStep is one step that a held run records before it waits: the step name and the value that the step returns.
type heldStep struct {
	name string
	out  any
}

// pinHead and otherHead are two heads of one branch.
const (
	pinHead   = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	otherHead = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

// intentOf is the intent step of the merge call call for the member item, with the recorded head.
func intentOf(call, item, head string) heldStep {
	return heldStep{name: "merge:" + call + ".intent#" + item, out: intentRead{Intent: merge.Intent{Head: head}}}
}

// pinTipStep is the tip step that ends the merge call call.
func pinTipStep(call string) heldStep {
	return heldStep{name: "merge:" + call + ".tip", out: landing.Tip{Commit: "c", Tree: "t"}}
}

// holdSteps starts an open item run that records the steps in order and then waits. It returns the engine and the id of the run.
func holdSteps(t *testing.T, steps ...heldStep) (*Engine, string) {
	t.Helper()

	engine := newHarness(t).opened(t)
	ready := make(chan struct{}, 1)
	hold := func(ctx dbos.Context, _ ItemInput) (string, error) {
		for _, step := range steps {
			if _, err := runStep(engine, ctx, step.name, func(context.Context) (any, error) { return step.out, nil }); err != nil {
				return "", err
			}
		}

		ready <- struct{}{}

		<-ctx.Done()

		return "", nil
	}

	dbos.RegisterWorkflow(engine.ctx, hold, dbos.WithWorkflowName(itemName))
	require.NoError(t, dbos.Launch(engine.ctx))

	id := runID("1", 1)
	_, err := dbos.RunWorkflow(engine.ctx, hold, ItemInput{Item: "1", Project: testProject}, dbos.WithWorkflowID(id))
	require.NoError(t, err)
	receive(t, ready)

	return engine, id
}

func TestPushPin_APendingMergePinsTheBranchOfItsMembers(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		steps  []heldStep
		branch string
		head   string
		call   string
	}{
		{"another head on the pinned branch", []heldStep{intentOf("b", "Feat", pinHead)}, "Feat", otherHead, "b"},
		{"the pinned head itself", []heldStep{intentOf("b", "Feat", pinHead)}, "Feat", pinHead, ""},
		{"a branch that differs only by case", []heldStep{intentOf("b", "Feat", pinHead)}, "feat", otherHead, "b"},
		{"a branch that no call pins", []heldStep{intentOf("b", "Feat", pinHead)}, "Other", otherHead, ""},
		{"a member that the call has not reached", []heldStep{intentOf("b", "1", pinHead)}, "3", otherHead, ""},
		{"a call that has ended", []heldStep{intentOf("b", "Feat", pinHead), pinTipStep("b")}, "Feat", otherHead, ""},
		{"a call that ended while another is pending", []heldStep{intentOf("b", "1", pinHead), intentOf("c", "2", pinHead), pinTipStep("b")}, "2", otherHead, "c"},
		{"the branch of an ended call while another is pending", []heldStep{intentOf("b", "1", pinHead), intentOf("c", "2", pinHead), pinTipStep("b")}, "1", otherHead, ""},
		{"a call of the same name that starts after an ended one", []heldStep{intentOf("b", "Feat", pinHead), pinTipStep("b"), intentOf("b", "Feat", pinHead)}, "Feat", otherHead, "b"},
		{"a tip that two intents of one call share", []heldStep{intentOf("b", "Feat", pinHead), intentOf("b", "Feat", pinHead), pinTipStep("b")}, "Feat", otherHead, ""},
		{"an item id that ends with the tip suffix", []heldStep{intentOf("b", "x.tip", pinHead)}, "x.tip", otherHead, "b"},
		{"a member whose pull request was not open", []heldStep{{name: "merge:b.intent#Feat", out: intentRead{Refused: "not open"}}}, "Feat", otherHead, ""},
		{"a poll step of a member", []heldStep{{name: "merge:b.poll#Feat", out: struct{}{}}}, "Feat", otherHead, ""},
		{"a call whose name holds the intent suffix, before its tip", []heldStep{intentOf("a.intent#b", "Feat", pinHead)}, "Feat", otherHead, "a.intent#b"},
		{"a call whose name holds the intent suffix, after its tip", []heldStep{intentOf("a.intent#b", "Feat", pinHead), pinTipStep("a.intent#b")}, "Feat", otherHead, ""},
		{"an intent step whose name names no member", []heldStep{{name: "merge:b", out: intentRead{Intent: merge.Intent{Head: pinHead}}}}, "Feat", otherHead, ""},
		{"a step that is no merge step", []heldStep{{name: "push:p", out: struct{}{}}}, "Feat", otherHead, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			engine, id := holdSteps(t, tt.steps...)

			pin, err := pinAgainst(t.Context(), engine.store(), tt.branch, tt.head)

			require.NoError(t, err)
			assert.Equal(t, tt.call, pin.call)

			if tt.call != "" {
				assert.Equal(t, id, pin.run)
				assert.Equal(t, pinHead, pin.head)
			}
		})
	}
}

func TestPushPin_ARunThatHasEndedPinsNothing(t *testing.T) {
	t.Parallel()

	engine, id := holdSteps(t, intentOf("b", "Feat", pinHead))

	before, err := pinAgainst(t.Context(), engine.store(), "Feat", otherHead)
	require.NoError(t, err)
	require.Equal(t, pinHead, before.head, "the open run pins the branch")

	require.NoError(t, dbos.CancelWorkflow(engine.ctx, id))

	after, err := pinAgainst(t.Context(), engine.store(), "Feat", otherHead)
	require.NoError(t, err)
	assert.Empty(t, after.head, "the canceled run pins nothing")
}

func TestPushPin_ACallNamedWithTheIntentSuffixEndsWithItsTip(t *testing.T) {
	t.Parallel()

	engine, _ := holdSteps(t, intentOf("a.intent#b", "1", pinHead), pinTipStep("a.intent#b"), intentOf("c", "2", pinHead))

	ended, err := pinAgainst(t.Context(), engine.store(), "1", otherHead)
	require.NoError(t, err)
	assert.Empty(t, ended.call, "the tip step of the call ends its pin, whatever the call is named")

	open, err := pinAgainst(t.Context(), engine.store(), "2", otherHead)
	require.NoError(t, err)
	assert.Equal(t, "c", open.call, "another call stays pinned")
}

func TestPushPin_TheRefusalNamesTheBranchTheCallAndTheHeads(t *testing.T) {
	t.Parallel()

	engine, id := holdSteps(t, intentOf("b", "Feat", pinHead))

	err := runWrites{e: engine, run: runID("2", 1), item: "2"}.mayPush(t.Context(), "Feat", otherHead)

	require.ErrorIs(t, err, errPushPinned)
	assert.Contains(t, err.Error(), `push to branch Feat refused: the merge "b" of run `+id+" pins the head "+pinHead)
	assert.Contains(t, err.Error(), "the push of "+otherHead+" would change the head that the gate tested")
	assert.NoError(t, runWrites{e: engine, run: runID("2", 1), item: "2"}.mayPush(t.Context(), "Feat", pinHead))
}

func TestPushPin_AStoreThatFailsToReadStopsThePush(t *testing.T) {
	t.Parallel()

	engine, id := holdSteps(t, intentOf("b", "Feat", pinHead))

	_, err := pinAgainst(t.Context(), viewOf(&failingRead{Context: engine.ctx, at: 1}, engine.dir), "Feat", otherHead)
	require.ErrorContains(t, err, "list the open runs")
	require.ErrorContains(t, err, "the store failed")

	for _, at := range []int{3, 4} {
		_, err = pinAgainst(t.Context(), viewOf(&failingRead{Context: engine.ctx, at: at}, engine.dir), "Feat", otherHead)
		require.ErrorContains(t, err, "read the steps of "+id, "read %d", at)
		require.ErrorContains(t, err, "the store failed", "read %d", at)
	}

	failing := &Engine{ctx: &failingRead{Context: engine.ctx, at: 1}, dir: engine.dir}
	err = runWrites{e: failing}.mayPush(t.Context(), "Feat", otherHead)
	require.ErrorContains(t, err, "list the open runs")
}

// A run with no merge step costs one read of its step names. The read of the outputs is the fourth read of the check, so a store that fails there does not touch such a run.
func TestPushPin_ARunWithNoMergeStepIsReadOnceAndWithoutOutputs(t *testing.T) {
	t.Parallel()

	engine, id := holdSteps(t, heldStep{name: "push:p", out: struct{}{}})

	// The control: the third read is the read of the names, and it fails the check.
	_, err := pinAgainst(t.Context(), viewOf(&failingRead{Context: engine.ctx, at: 3}, engine.dir), "Feat", otherHead)
	require.ErrorContains(t, err, "read the steps of "+id)

	pin, err := pinAgainst(t.Context(), viewOf(&failingRead{Context: engine.ctx, at: 4}, engine.dir), "Feat", otherHead)
	require.NoError(t, err)
	assert.Empty(t, pin.head)
}

// pinHeld is a merger that stops the merge of one member until the test lets it go. Every other call goes to the merger of the rig.
type pinHeld struct {
	*landMerger

	member  string
	entered chan struct{}
	release chan struct{}
}

func (m *pinHeld) Merge(ctx context.Context, project, item, head string, settings MergeSettings) (merge.Result, error) {
	if item == m.member {
		m.entered <- struct{}{}

		<-m.release
	}

	return m.landMerger.Merge(ctx, project, item, head, settings)
}

// pinHost is the batch host of the rig, with an intent that holds the real head of the member, as the forge read gives it.
type pinHost struct {
	*repoHost

	heads map[string]string
}

func (h *pinHost) Intent(ctx context.Context, project, item, repo, base, tipTree string, now time.Time) (merge.Intent, error) {
	got, err := h.repoHost.Intent(ctx, project, item, repo, base, tipTree, now)
	got.Head = h.heads[item]

	return got, err
}

// pushFrom runs one item that pushes head to branch with the push step, and says whether the push reached the forge.
func pushFrom(t *testing.T, engine *Engine, rig *batchRig, item, branch, head string) (reached bool, err error) {
	t.Helper()

	body := fmt.Sprintf(`push(name = "p", branch = %q, head = %q, expect = "")`, branch, head)
	_, err = engine.RunFile(item, testProject, writeFlow(t, bodyFlow(body)), modeOff())

	forge := rig.h.forge

	forge.mu.Lock()
	defer forge.mu.Unlock()

	for _, line := range forge.pushed {
		if strings.HasPrefix(line, testProject+"|"+item+"|"+branch+"|"+head+"|") {
			return true, err
		}
	}

	return false, err
}

func TestPushPin_AMergeCallThatIsHeldRefusesAPushThatMovesTheHeadOfItsMember(t *testing.T) {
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

	pinned := rig.heads["1"]

	reached, err := pushFrom(t, engine, rig, "pin-a", "1", otherHead)
	require.ErrorIs(t, err, errPushPinned, "the push of another head is refused while the merge holds the member")
	assert.False(t, reached, "the refused push never reaches the forge")
	assert.Contains(t, err.Error(), `the merge "b"`)
	assert.Contains(t, err.Error(), "pins the head "+pinned)

	reached, err = pushFrom(t, engine, rig, "pin-b", "1", pinned)
	require.NoError(t, err)
	assert.True(t, reached, "a push of the pinned head changes nothing and passes")

	reached, err = pushFrom(t, engine, rig, "pin-c", "9", otherHead)
	require.NoError(t, err)
	assert.True(t, reached, "a branch that no call pins takes a push")

	reached, err = pushFrom(t, engine, rig, "pin-d", "3", otherHead)
	require.NoError(t, err)
	assert.True(t, reached, "a member that the call has not reached is not pinned")

	close(held.release)
	require.NoError(t, receive(t, done), "the held merge ends")

	reached, err = pushFrom(t, engine, rig, "pin-e", "1", otherHead)
	require.NoError(t, err)
	assert.True(t, reached, "the pin ends with the call")
}
