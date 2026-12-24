package beads_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/proc/proctest"
	"github.com/tobocop2/beehest/internal/store"
	"github.com/tobocop2/beehest/internal/store/beads"
	"github.com/tobocop2/beehest/internal/store/beads/beadstest"
	"github.com/tobocop2/beehest/internal/store/storetest"
)

var _ store.Reader = (*beads.Store)(nil)

func readerOver(t *testing.T, run *proctest.Scripted) *beads.Store {
	t.Helper()

	bd, err := beads.New(run, beadstest.Block("p"))
	require.NoError(t, err)

	return bd
}

func TestComments_ReadsTheTextAndDropsTheMarkerLine(t *testing.T) {
	t.Parallel()

	run := &proctest.Scripted{}
	run.Plan(`[{"id":1,"text":"first"},{"id":2,"text":"second\n\nbeehest-key: run-1:note"}]`, "comments", "p-1", "--json")

	got, err := readerOver(t, run).Comments(t.Context(), "p-1")
	require.NoError(t, err)
	assert.Equal(t, []model.ItemComment{{Text: "first", Association: model.AssociationOwner}, {Text: "second", Association: model.AssociationOwner, Engine: true}}, got, "beads has no author, so each comment is the owner")
	assert.Equal(t, [][]string{{"comments", "p-1", "--json"}}, run.Calls)
}

func TestComments_EveryRowIsTheOwnerWhateverTheBdAnswerHolds(t *testing.T) {
	t.Parallel()

	run := &proctest.Scripted{}
	run.Plan(`[{"id":1,"text":"a","author":"mallory","author_association":"NONE"},{"id":2,"text":"b"},{"id":3,"text":"c"}]`, "comments", "p-1", "--json")

	got, err := readerOver(t, run).Comments(t.Context(), "p-1")
	require.NoError(t, err)
	require.Len(t, got, 3)

	for _, comment := range got {
		assert.False(t, comment.Association.Foreign(), "beads writes only owner text: %q", comment.Text)
	}
}

func TestStore_ConformsToTheFailedReadRulesOfAReader(t *testing.T) {
	t.Parallel()

	storetest.CheckReaderFails(t, beadsOver(t, brokenRunner{}))
}

func TestComments_RefusesAFailedReadAndUnreadableText(t *testing.T) {
	t.Parallel()

	run := &proctest.Scripted{}
	run.PlanFail("boom", "comments")

	_, err := readerOver(t, run).Comments(t.Context(), "p-1")
	require.ErrorContains(t, err, "cannot read the comments of item p-1")

	run = &proctest.Scripted{}
	run.Plan("not json", "comments")

	_, err = readerOver(t, run).Comments(t.Context(), "p-1")
	require.Error(t, err)
}

func TestParent_ReadsTheParentFieldOfBdShow(t *testing.T) {
	t.Parallel()

	run := &proctest.Scripted{}
	run.Plan(`[{"id":"p-1.1","title":"child","parent":"p-1"}]`, "show", "p-1.1", "--json")

	got, err := readerOver(t, run).Parent(t.Context(), "p-1.1")
	require.NoError(t, err)
	assert.Equal(t, "p-1", got)
}

func TestParent_AnItemWithNoParentGivesNothingAndAFailedReadIsARefusal(t *testing.T) {
	t.Parallel()

	run := &proctest.Scripted{}
	run.Plan(`[{"id":"p-1","title":"epic"}]`, "show", "p-1", "--json")

	got, err := readerOver(t, run).Parent(t.Context(), "p-1")
	require.NoError(t, err)
	assert.Empty(t, got)

	run = &proctest.Scripted{}
	run.PlanFail("boom", "show")

	_, err = readerOver(t, run).Parent(t.Context(), "p-1")
	require.ErrorContains(t, err, "cannot read item p-1")
}

func TestAuthor_BeadsHoldsOnlyTheTextOfTheOwner(t *testing.T) {
	t.Parallel()

	got, err := readerOver(t, &proctest.Scripted{}).Author(t.Context(), "p-1")

	require.NoError(t, err)
	assert.Equal(t, model.AssociationOwner, got)
}
