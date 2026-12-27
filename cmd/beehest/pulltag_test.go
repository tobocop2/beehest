package main

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/flow"
	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

// tagForge is a forge with the labels and the milestones of a repository and the tags of some issues. It records each read as read|number and each write as kind|number|text.
// The methods of the forge that it does not define panic. fail makes the method of that name fail with errFake: Tags, Require, AddLabels, RemoveLabels or SetMilestone.
type tagForge struct {
	*editForge

	repoLabels     []string
	repoMilestones []string
	tags           map[int]model.Tags
	reads          []string
	changes        []string
	failing        map[string]bool
}

func newTagForge() *tagForge {
	return &tagForge{editForge: newEditForge(), tags: map[int]model.Tags{}, failing: map[string]bool{}}
}

func (f *tagForge) Tags(_ context.Context, number int) (model.Tags, error) {
	f.reads = append(f.reads, fmt.Sprintf("read|%d", number))

	tags, ok := f.tags[number]
	if !ok || f.failing["Tags"] {
		return model.Tags{}, errFake
	}

	return tags, nil
}

func (f *tagForge) Require(_ context.Context, labels []string, milestone string) error {
	if f.failing["Require"] {
		return errFake
	}

	for _, name := range labels {
		if !slices.ContainsFunc(f.repoLabels, func(have string) bool { return strings.EqualFold(have, name) }) {
			return forge.Refuse("the label %q does not exist", name)
		}
	}

	if milestone != "" && !slices.Contains(f.repoMilestones, milestone) {
		return forge.Refuse("the milestone %q does not exist", milestone)
	}

	return nil
}

func (f *tagForge) AddLabels(_ context.Context, number int, names []string) error {
	if f.failing["AddLabels"] {
		return errFake
	}

	tags := f.tags[number]
	tags.Labels = append(slices.Clone(tags.Labels), names...)
	f.tags[number] = tags
	f.changes = append(f.changes, fmt.Sprintf("add|%d|%s", number, strings.Join(names, ",")))

	return nil
}

func (f *tagForge) RemoveLabels(_ context.Context, number int, names []string) error {
	if f.failing["RemoveLabels"] {
		return errFake
	}

	tags := f.tags[number]
	tags.Labels = slices.DeleteFunc(slices.Clone(tags.Labels), func(have string) bool { return slices.Contains(names, have) })
	f.tags[number] = tags
	f.changes = append(f.changes, fmt.Sprintf("remove|%d|%s", number, strings.Join(names, ",")))

	return nil
}

func (f *tagForge) SetMilestone(_ context.Context, number int, title string) error {
	if f.failing["SetMilestone"] {
		return errFake
	}

	tags := f.tags[number]
	tags.Milestone = title
	f.tags[number] = tags
	f.changes = append(f.changes, fmt.Sprintf("milestone|%d|%s", number, title))

	return nil
}

// taggedForge is a repository with the labels bug, wip and Docs, the milestones v1 and v2, and an item bb-1 whose open pull request is 9.
func taggedForge() *tagForge {
	f := newTagForge()
	f.open["bb-1"] = 9
	f.repoLabels, f.repoMilestones = []string{"bug", "wip", "Docs", "keep"}, []string{"v1", "v2"}
	f.tags[9] = model.Tags{Labels: []string{"keep"}}

	return f
}

func TestPullsTag_AnItemWithNoOpenPullRequestIsRefusedAndWritesNothing(t *testing.T) {
	t.Parallel()

	f := taggedForge()
	delete(f.open, "bb-1")

	got, err := openOver(f).Tag(t.Context(), "p", "bb-1", flow.TagRequest{Add: []string{"bug"}})

	require.ErrorIs(t, err, forge.ErrNoPull)
	assert.Equal(t, flow.TagResult{}, got)
	assert.Empty(t, f.changes)
	assert.Empty(t, f.reads, "no read of the labels runs for a pull request that is not there")

	f = taggedForge()
	f.fail["BranchPulls"] = true

	_, err = openOver(f).Tag(t.Context(), "p", "bb-1", flow.TagRequest{Add: []string{"bug"}})

	require.ErrorIs(t, err, errFake, "a failed list is no missing pull request")
	assert.Empty(t, f.changes)

	got, err = openOver(taggedForge()).Tag(t.Context(), "p", "bb-1", flow.TagRequest{Number: 9, Add: []string{"bug"}})

	require.NoError(t, err, "a number needs no pull request of the item")
	assert.Equal(t, 9, got.Number)
}

func TestPullsTag_ALabelThatTheRepositoryLacksIsRefusedAndWritesNothing(t *testing.T) {
	t.Parallel()

	f := taggedForge()

	got, err := openOver(f).Tag(t.Context(), "p", "bb-1", flow.TagRequest{Add: []string{"bug", "nope"}, Milestone: "v1"})

	require.ErrorContains(t, err, `the label "nope" does not exist`)
	assert.Equal(t, flow.TagResult{}, got)
	assert.Empty(t, f.changes, "the label bug and the milestone v1 exist, and none of them is written")
}

func TestPullsTag_AMilestoneThatTheRepositoryLacksIsRefusedAndWritesNothing(t *testing.T) {
	t.Parallel()

	f := taggedForge()

	_, err := openOver(f).Tag(t.Context(), "p", "bb-1", flow.TagRequest{Add: []string{"bug"}, Milestone: "v9"})

	require.ErrorContains(t, err, `the milestone "v9" does not exist`)
	assert.Empty(t, f.changes, "the label that exists is not written before the refusal")
}

func TestPullsTag_CopyFromAddsTheLabelsAndSetsTheMilestoneOfTheSourceAndKeepsTheLabelsOfTheTarget(t *testing.T) {
	t.Parallel()

	f := taggedForge()
	f.tags[12] = model.Tags{Labels: []string{"bug", "keep"}, Milestone: "v1"}

	got, err := openOver(f).Tag(t.Context(), "p", "bb-1", flow.TagRequest{CopyFrom: 12})

	require.NoError(t, err)
	assert.Equal(t, flow.TagResult{Number: 9, Changed: true, Labels: []string{"keep", "bug"}, Milestone: "v1", Added: []string{"bug"}}, got, "keep is on the target already, and nothing is removed")
	assert.Equal(t, []string{"add|9|bug", "milestone|9|v1"}, f.changes)
	assert.Equal(t, model.Tags{Labels: []string{"bug", "keep"}, Milestone: "v1"}, f.tags[12], "the source is only read")
}

func TestPullsTag_AnExplicitMilestoneBeatsTheMilestoneOfTheSource(t *testing.T) {
	t.Parallel()

	f := taggedForge()
	f.tags[12] = model.Tags{Milestone: "v1"}
	f.tags[9] = model.Tags{Milestone: "v0"}

	got, err := openOver(f).Tag(t.Context(), "p", "bb-1", flow.TagRequest{CopyFrom: 12, Milestone: "v2"})

	require.NoError(t, err)
	assert.Equal(t, []string{"milestone|9|v2"}, f.changes)
	assert.Equal(t, "v0", got.OldMilestone, "the call replaced v0")
	assert.Equal(t, "v2", got.Milestone)
}

func TestPullsTag_LabelNamesAreComparedWithoutCase(t *testing.T) {
	t.Parallel()

	f := taggedForge()
	f.tags[9] = model.Tags{Labels: []string{"Docs", "keep"}}

	got, err := openOver(f).Tag(t.Context(), "p", "bb-1", flow.TagRequest{Add: []string{"docs", "DOCS", "bug", "Bug"}, Remove: []string{"KEEP"}})

	require.NoError(t, err)
	assert.Equal(t, []string{"add|9|bug", "remove|9|keep"}, f.changes, "docs is on as Docs, bug is asked once, and keep is removed in the spelling of the target")
	assert.Equal(t, flow.TagResult{Number: 9, Changed: true, Labels: []string{"Docs", "bug"}, Added: []string{"bug"}, Removed: []string{"keep"}}, got)
}

func TestPullsTag_ARemovedLabelThatTheIssueLacksWritesNothing(t *testing.T) {
	t.Parallel()

	f := taggedForge()

	got, err := openOver(f).Tag(t.Context(), "p", "bb-1", flow.TagRequest{Remove: []string{"wip", "nothing-like-it"}})

	require.NoError(t, err, "a name that is no label of the repository is no refusal for a removal")
	assert.False(t, got.Changed)
	assert.Equal(t, flow.TagResult{Number: 9, Labels: []string{"keep"}}, got)
	assert.Empty(t, f.changes)
}

func TestPullsTag_AForgeWithNoTaggerIsRefusedWithNoCapability(t *testing.T) {
	t.Parallel()

	f := newEditForge()
	f.open["bb-1"] = 9

	_, err := openOver(f).Tag(t.Context(), "p", "bb-1", flow.TagRequest{Add: []string{"bug"}})

	require.ErrorIs(t, err, forge.ErrNoCapability)
	assert.Empty(t, f.writes)

	p := openOver(f)
	p.forge = func(model.Project) (forge.Forge, error) { return nil, errFake }

	_, err = p.Tag(t.Context(), "p", "bb-1", flow.TagRequest{Add: []string{"bug"}})

	require.ErrorIs(t, err, errFake, "a project with no forge is an error")
}

func TestPullsTag_ASourceOfAnotherRepositoryIsRefused(t *testing.T) {
	t.Parallel()

	f := taggedForge()

	_, err := openOver(f).Tag(t.Context(), "p", "bb-1", flow.TagRequest{Add: []string{"bug"}, CopyFrom: 99})

	require.ErrorIs(t, err, errFake, "the repository has no issue 99, so the read of its tags fails")
	require.ErrorContains(t, err, "copy_from #99", "the error names the number")
	assert.Empty(t, f.changes, "the add is not written before the source is read")

	f = taggedForge()
	f.failing["Tags"] = true

	_, err = openOver(f).Tag(t.Context(), "p", "bb-1", flow.TagRequest{Add: []string{"bug"}})

	require.ErrorContains(t, err, "#9", "a failed read of the target names its number")
}

func TestPullsTag_ARepeatAfterAFailureBetweenTwoWritesWritesOnlyTheMissingPart(t *testing.T) {
	t.Parallel()

	f := taggedForge()
	f.failing["SetMilestone"] = true
	req := flow.TagRequest{Add: []string{"bug"}, Milestone: "v1"}

	got, err := openOver(f).Tag(t.Context(), "p", "bb-1", req)

	require.ErrorIs(t, err, errFake)
	assert.Equal(t, flow.TagResult{Number: 9, Changed: true, Labels: []string{"keep", "bug"}, Added: []string{"bug"}}, got, "the result shows the labels that went through")

	f.failing["SetMilestone"] = false

	got, err = openOver(f).Tag(t.Context(), "p", "bb-1", req)

	require.NoError(t, err)
	assert.Equal(t, []string{"add|9|bug", "milestone|9|v1"}, f.changes, "the repeat wrote the milestone only")
	assert.Equal(t, flow.TagResult{Number: 9, Changed: true, Labels: []string{"keep", "bug"}, Milestone: "v1"}, got)
}

func TestPullsTag_AFailedWriteWithNoEarlierWriteGivesNoResult(t *testing.T) {
	t.Parallel()

	for _, failing := range []string{"AddLabels", "Require"} {
		f := taggedForge()
		f.failing[failing] = true

		got, err := openOver(f).Tag(t.Context(), "p", "bb-1", flow.TagRequest{Add: []string{"bug"}})

		require.ErrorIs(t, err, errFake, failing)
		assert.Equal(t, flow.TagResult{}, got, failing)
		assert.Empty(t, f.changes, failing)
	}

	f := taggedForge()
	f.failing["RemoveLabels"] = true

	got, err := openOver(f).Tag(t.Context(), "p", "bb-1", flow.TagRequest{Add: []string{"bug"}, Remove: []string{"keep"}})

	require.ErrorIs(t, err, errFake)
	assert.Equal(t, flow.TagResult{Number: 9, Changed: true, Labels: []string{"keep", "bug"}, Added: []string{"bug"}}, got, "the add went through before the remove failed")

	f = taggedForge()

	got, err = openOver(f).Tag(t.Context(), "p", "bb-1", flow.TagRequest{Remove: []string{"keep"}})

	require.NoError(t, err)
	assert.Equal(t, flow.TagResult{Number: 9, Changed: true, Labels: []string{}, Removed: []string{"keep"}}, got)
}

func TestPullsTag_AMilestoneThatTheTargetHasAlreadyWritesNothingAndGivesChangedFalse(t *testing.T) {
	t.Parallel()

	f := taggedForge()
	f.tags[9] = model.Tags{Labels: []string{"keep"}, Milestone: "v1"}

	got, err := openOver(f).Tag(t.Context(), "p", "bb-1", flow.TagRequest{Milestone: "v1"})

	require.NoError(t, err)
	assert.Empty(t, f.changes, "the milestone is set already, so no write runs")
	assert.Equal(t, flow.TagResult{Number: 9, Labels: []string{"keep"}, Milestone: "v1"}, got)
}

func TestPullsTag_ARemovedLabelIsOffTheTargetWhetherTheTargetHoldsItOrTheSourceBringsIt(t *testing.T) {
	t.Parallel()

	held := taggedForge()
	held.tags[9] = model.Tags{Labels: []string{"keep", "bug"}}
	held.tags[12] = model.Tags{Labels: []string{"bug"}}

	gotHeld, err := openOver(held).Tag(t.Context(), "p", "bb-1", flow.TagRequest{CopyFrom: 12, Remove: []string{"bug"}})
	require.NoError(t, err)

	brought := taggedForge()
	brought.tags[12] = model.Tags{Labels: []string{"bug"}}

	gotBrought, err := openOver(brought).Tag(t.Context(), "p", "bb-1", flow.TagRequest{CopyFrom: 12, Remove: []string{"BUG"}})
	require.NoError(t, err)

	assert.Equal(t, []string{"keep"}, gotHeld.Labels, "the target held the label, and it is removed")
	assert.Equal(t, []string{"keep"}, gotBrought.Labels, "the source brings the label, and the removal wins")
	assert.Equal(t, []string{"remove|9|bug"}, held.changes)
	assert.Empty(t, brought.changes, "the label is not added and then removed: it is never written")
}
