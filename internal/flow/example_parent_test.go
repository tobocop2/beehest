package flow

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/preflight"
)

// parentBranch is the item and the branch of the parent in these tests.
const parentBranch = "bb-4"

// parentPull is the pull request of the parent in state.
func parentPull(state string) []model.PriorPull {
	return []model.PriorPull{{Number: 3, State: state, Branch: parentBranch, Base: "main"}}
}

// mergedIntoParent is the pull request #7 of item, merged into the branch of the parent.
func mergedIntoParent(item string) []model.PriorPull {
	return []model.PriorPull{{Number: 7, State: "MERGED", Branch: item, Base: parentBranch}}
}

// intakeRig is the rig of stackedRig with a pull request of the item, as the forge shows it at the intake.
func intakeRig(t *testing.T, parentState string, pull map[string]any) (*agentRig, string, *fakeWriter) {
	t.Helper()

	rig, file := stackedRig(t, parentState)
	over := preflightOver{&shipWorld{pull: preflightPull(t, rig.head, pull)}}
	rig.h.preflight = over

	// The forge finds a merged pull request of an item only when it merged into a base that the check names.
	if pull["state"] == "MERGED" {
		rig.h.preflight = mergedInto{preflightOver: over, base: parentBranch}
	}

	writer := newFakeWriter()
	rig.h.writer = writer

	return rig, file, writer
}

// mergedInto is a forge whose pull request of the item merged into base.
type mergedInto struct {
	preflightOver

	base string
}

func (m mergedInto) Preflight(ctx context.Context, project, item string, req preflight.Request, author bool) (preflight.Result, error) {
	if !slices.Contains(req.Bases(), m.base) {
		return preflight.Result{Stop: preflight.Unchanged, Lines: []string{"OK: the item has no pull request yet."}}, nil
	}

	return m.preflightOver.Preflight(ctx, project, item, req, author)
}

func TestExampleParent_TheIntakeChecksAStackedChildAgainstTheBranchOfItsOpenParent(t *testing.T) {
	t.Parallel()

	rig, file, _ := intakeRig(t, "OPEN", map[string]any{"baseRefName": parentBranch})

	result, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	require.Nil(t, result.Stopped, "the base of the pull request is the branch of the open parent")
	assert.NotEmpty(t, rig.models())
}

func TestExampleParent_AChildThatMergedIntoTheBranchOfAParentThatMergedStopsAtTheIntake(t *testing.T) {
	t.Parallel()

	rig, file, _ := intakeRig(t, "MERGED", map[string]any{"state": "MERGED", "baseRefName": parentBranch})
	rig.h.forge.historyOf[testItem] = mergedIntoParent(testItem)

	result, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	require.NotNil(t, result.Stopped)
	assert.Equal(t, preflight.Merged.Code(), result.Stopped.RC)
	assert.Empty(t, rig.models())
}

func TestExampleParent_AChildThatMergedIntoTheBranchOfAClosedParentIsHeld(t *testing.T) {
	t.Parallel()

	rig, file, writer := intakeRig(t, "CLOSED", map[string]any{"state": "MERGED", "baseRefName": parentBranch})
	rig.h.forge.historyOf[testItem] = mergedIntoParent(testItem)

	result, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	require.NotNil(t, result.Stopped)
	assert.Equal(t, "parent", result.Stopped.Step)
	assert.Contains(t, result.Stopped.Output, "pull request #7")
	assert.Contains(t, result.Stopped.Output, parentBranch)
	assert.Equal(t, []string{testProject + "|" + testItem + "|hold"}, heldOf(writer))
	require.Len(t, writer.notes, 1)
	assert.Contains(t, writer.notes[0], "pull request #7")
	assert.Empty(t, rig.models())
}

// onSibling is a pull request on the branch of another item that names item, in state and based on base.
func onSibling(state, base string) model.PriorPull {
	return model.PriorPull{Number: 9, State: state, Branch: "bb-9", Base: base}
}

func TestExampleParent_ASiblingThatMergedIntoTheBranchOfAClosedParentHoldsNothing(t *testing.T) {
	t.Parallel()

	rig, file := stackedRig(t, "CLOSED")
	writer := newFakeWriter()
	rig.h.writer = writer
	rig.h.forge.historyOf[testItem] = []model.PriorPull{onSibling("MERGED", parentBranch)}

	result, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	require.Nil(t, result.Stopped, "the merged pull request is not on the branch of the item")
	assert.Empty(t, heldOf(writer))
	assert.NotEmpty(t, rig.models())
}

func TestExampleParent_APullRequestOfASiblingDoesNotHideTheMergeIntoAClosedParent(t *testing.T) {
	t.Parallel()

	rig, file, writer := intakeRig(t, "CLOSED", map[string]any{"state": "MERGED", "baseRefName": parentBranch})
	rig.h.forge.historyOf[testItem] = append(mergedIntoParent(testItem), onSibling("OPEN", "main"))

	result, err := runPipeline(rig.h.engine(t), file)

	require.NoError(t, err)
	require.NotNil(t, result.Stopped)
	assert.Equal(t, "parent", result.Stopped.Step)
	assert.Equal(t, []string{testProject + "|" + testItem + "|hold"}, heldOf(writer))
	assert.Empty(t, rig.models())
}

// onBranch is the preflight of the remote branches for items whose pull request is based on another branch than the base of the round.
type onBranch struct {
	*remoteBranches

	mu    sync.Mutex
	bases map[string]string
}

func (b *onBranch) set(item, base string) {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.bases[item] = base
}

func (b *onBranch) Preflight(ctx context.Context, project, item string, req preflight.Request, author bool) (preflight.Result, error) {
	b.mu.Lock()
	base := b.bases[item]
	b.mu.Unlock()

	if base != "" && req.ExpectBase != "" && base != req.ExpectBase && base != req.StackedOn {
		return preflight.Result{Stop: preflight.BaseChanged, Lines: []string{"STOP: the base is " + base}}, nil
	}

	return b.remoteBranches.Preflight(ctx, project, item, req, author)
}

// childRound is a round of the one item 1, a child of bb-4. Its run opens its draft on the branch of the open parent,
// and from the open of the draft on the pull request of the parent is in the state then.
func childRound(t *testing.T, then string) (*roundRig, *onBranch) {
	t.Helper()

	rig := newRoundRig(t, "1")
	rig.h.reader = &fakeReader{parents: map[string]string{"1": parentBranch}}
	rig.h.forge.historyOf = map[string][]model.PriorPull{parentBranch: parentPull("OPEN")}
	branches := &onBranch{remoteBranches: rig.remote, bases: map[string]string{}}
	rig.h.preflight = branches
	rig.h.forge.onCreate = func(item string) {
		branches.set(item, parentBranch)

		// Open holds the lock of the forge while it calls this hook.
		rig.h.forge.historyOf[parentBranch] = parentPull(then)
		rig.h.forge.historyOf[item] = []model.PriorPull{{Number: testPull, State: "OPEN", Branch: item, Base: parentBranch}}
	}

	return rig, branches
}

func TestExampleParent_AnApprovedChildWaitsForItsOpenParentAndLandsAfterIt(t *testing.T) {
	t.Parallel()

	rig, branches := childRound(t, "OPEN")

	result, err := rig.run(t)

	require.NoError(t, err)
	assert.Empty(t, rig.merger.landed())
	assert.Empty(t, heldOf(rig.writer), "the item keeps its approval")
	assert.Empty(t, notesWithKey(rig.writer, "rejected"))
	assert.Contains(t, string(result.Value), "waiting")
	assert.Contains(t, strings.Join(rig.questions, "\n"), "item 1 is deferred: waits for the parent item bb-4, whose pull request is open")

	// The parent merges, and the forge moves the pull request of the child to the base of the round.
	rig.h.forge.mu.Lock()
	rig.h.forge.historyOf[parentBranch] = parentPull("MERGED")
	rig.h.forge.historyOf["1"] = []model.PriorPull{{Number: testPull, State: "OPEN", Branch: "1", Base: "main"}}
	rig.h.forge.mu.Unlock()
	branches.set("1", "main")

	_, err = rig.continueRun(t)

	require.NoError(t, err)
	assert.Equal(t, []string{"1"}, rig.merger.landed())
}

func TestExampleParent_AnApprovedChildOfAParentThatIsClosedWithoutAMergeIsHeld(t *testing.T) {
	t.Parallel()

	rig, _ := childRound(t, "CLOSED")

	_, err := rig.run(t)

	require.NoError(t, err)
	assert.Empty(t, rig.merger.landed())
	assert.Equal(t, []string{testProject + "|1|hold"}, heldOf(rig.writer))
	notes := notesWithKey(rig.writer, "rejected")
	require.Len(t, notes, 1)
	assert.Contains(t, notes[0], "the parent item bb-4 was closed without a merge")
}

func TestExampleParent_TheMergingStreamChecksAStackedPullRequestAgainstTheBranchOfTheOpenParent(t *testing.T) {
	t.Parallel()

	reader := &fakeReader{parents: map[string]string{}}
	rig := newHandedRigWith(t, func(int) string { return "approve" }, func(rig *agentRig) { rig.h.reader = reader },
		func(_ *agentRig, run func() (ItemResult, error)) (ItemResult, error) { return run() })

	// The parent opens its pull request after the hand-off, and the pull request of the item moves onto its branch.
	reader.parents[testItem] = parentBranch
	rig.h.forge.mu.Lock()

	if rig.h.forge.historyOf == nil {
		rig.h.forge.historyOf = map[string][]model.PriorPull{}
	}

	rig.h.forge.historyOf[parentBranch] = parentPull("OPEN")
	rig.h.forge.mu.Unlock()
	rig.world.pull = preflightPull(t, rig.head, map[string]any{"isDraft": true, "baseRefName": parentBranch})

	result, _ := rig.land(t)

	require.Nil(t, result.Stopped, "the base of the pull request is the branch of the open parent")
	assert.True(t, childOf(t, result).Approved)
	assert.Contains(t, string(result.Value), `"parent":"bb-4"`)
}
