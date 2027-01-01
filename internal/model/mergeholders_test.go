package model_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

func TestParseMergeHolders_ReadsEachNameAndRefusesAnyOther(t *testing.T) {
	t.Parallel()

	for _, want := range []model.MergeHolders{model.HoldersAnyone, model.HoldersRelated} {
		got, err := model.ParseMergeHolders(string(want))

		require.NoError(t, err)
		assert.Equal(t, want, got)
	}

	for _, text := range []string{"", "Related", "owner"} {
		_, err := model.ParseMergeHolders(text)

		require.ErrorIs(t, err, model.ErrUnknownMergeHolders)
		require.ErrorContains(t, err, "use one of anyone, related")
	}
}

func TestMergeHolders_SetsAsideTheReviewOfAStrangerOnAPullRequestOfTheOwnerOnly(t *testing.T) {
	t.Parallel()

	own := model.Authored{Number: 7, Association: model.AssociationOwner}
	stranger := model.ThreadNote{Author: "eve", NoPush: true, Association: model.AssociationNone}

	assert.True(t, model.HoldersRelated.SetsAside(own, stranger))
	assert.False(t, model.HoldersAnyone.SetsAside(own, stranger))
	assert.False(t, model.MergeHolders("").SetsAside(own, stranger))
	assert.False(t, model.HoldersRelated.SetsAside(model.Authored{Number: 7}, stranger), "a pull request whose author cannot be read is not the owner's")
	assert.False(t, model.HoldersRelated.SetsAside(own, model.ThreadNote{Author: "eve", NoPush: true}), "a relation that cannot be read holds")
	assert.False(t, model.HoldersRelated.SetsAside(own, model.ThreadNote{Author: "eve", Association: model.AssociationNone}), "an account that is not known to have no push access holds")
}

func TestMergeHolders_SetsAThreadAsideWhenEveryCommentIsOfAStranger(t *testing.T) {
	t.Parallel()

	own := model.Authored{Number: 7, Association: model.AssociationOwner}
	stranger := model.ThreadNote{Author: "eve", NoPush: true, Association: model.AssociationNone}
	contributor := model.ThreadNote{Author: "cora", NoPush: true, Association: model.AssociationContributor}

	for name, test := range map[string]struct {
		thread model.Thread
		want   bool
	}{
		"strangers only":      {model.Thread{Comments: []model.ThreadNote{stranger, stranger}}, true},
		"a contributor wrote": {model.Thread{Comments: []model.ThreadNote{stranger, contributor}}, false},
		"a cut thread":        {model.Thread{More: true, Comments: []model.ThreadNote{stranger}}, false},
		"no comment":          {model.Thread{}, false},
	} {
		assert.Equal(t, test.want, model.HoldersRelated.SetsThreadAside(own, test.thread), name)
	}
}

func TestThread_HoldsWhenItIsOpenAndNotSetAside(t *testing.T) {
	t.Parallel()

	assert.True(t, model.Thread{}.Holds())
	assert.False(t, model.Thread{Resolved: true}.Holds())
	assert.False(t, model.Thread{Aside: true}.Holds())
}
