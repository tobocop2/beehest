package store_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/store"
)

func TestParseStatus_TakesThreeNamesAndNamesThemInTheError(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"open", "closed", "hold"} {
		status, err := store.ParseStatus(name)
		require.NoError(t, err)
		assert.Equal(t, store.Status(name), status)
	}

	for _, name := range []string{"", "in_progress", "Open", "done"} {
		_, err := store.ParseStatus(name)
		require.Error(t, err, name)
		assert.Contains(t, err.Error(), `Use "open", "closed" or "hold"`)
	}
}

func TestMarker_MatchesAWholeLineOnly(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "beehest-key: run:1", store.Marker("run:1"))
	assert.Equal(t, "beehest-key: run:1", store.WithMarker("", "run:1"))
	assert.Equal(t, "text\n\nbeehest-key: run:1", store.WithMarker("text", "run:1"))

	assert.True(t, store.HasMarker(store.WithMarker("text", "run:1"), "run:1"))
	assert.True(t, store.HasMarker("a\r\nbeehest-key: run:1 \nb", "run:1"))
	assert.False(t, store.HasMarker(store.WithMarker("text", "run:10"), "run:1"))
	assert.False(t, store.HasMarker("see beehest-key: run:1 in the text", "run:1"))
}

func TestCommentOf_ACommentIsOfTheEngineOnlyWhenTheOwnerWroteItAndItEndsInAMarkerLine(t *testing.T) {
	t.Parallel()

	marked := store.WithMarker("text", "run:1")

	for name, test := range map[string]struct {
		raw    string
		by     model.Association
		text   string
		engine bool
	}{
		"written_by_the_engine":       {marked, model.AssociationOwner, "text", true},
		"only_a_marker":               {store.Marker("run:1"), model.AssociationOwner, "", true},
		"blank_lines_after_the_mark":  {marked + "\r\n\n", model.AssociationOwner, "text", true},
		"no_marker":                   {"text", model.AssociationOwner, "text", false},
		"empty":                       {"", model.AssociationOwner, "", false},
		"words_below_the_marker":      {marked + "\n\nmore\n", model.AssociationOwner, "more", false},
		"words_below_two_markers":     {marked + "\nmiddle\n" + marked + "\r\nmore", model.AssociationOwner, "more", false},
		"another_account_adds_words":  {marked + "\n\nmore", model.AssociationNone, "text\n\n\nmore", false},
		"a_quoted_marker":             {"> text\n>\n> " + store.Marker("run:1"), model.AssociationOwner, "> text\n>\n> " + store.Marker("run:1"), false},
		"a_marker_of_another_account": {marked, model.AssociationNone, "text", false},
		"a_marker_of_a_member":        {marked, model.AssociationMember, "text", false},
		"a_marker_with_no_author":     {marked, "", "text", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, model.ItemComment{Text: test.text, Association: test.by, Engine: test.engine}, store.CommentOf(test.raw, test.by, false))
		})
	}
}

func TestCommentOf_AMarkerLineOfAListedAccountIsOfTheEngine(t *testing.T) {
	t.Parallel()

	marked := store.WithMarker("text", "run:1")

	assert.Equal(t, model.ItemComment{Text: "text", Association: model.AssociationMember, Listed: true, Engine: true}, store.CommentOf(marked, model.AssociationMember, true),
		"the engine writes under an account of the user, and in the repository of an organization that account is no owner")
	assert.Equal(t, model.ItemComment{Text: "more", Association: model.AssociationMember, Listed: true}, store.CommentOf(marked+"\n\nmore", model.AssociationMember, true))
}

func TestVisible_DropsTheMarkerLineAndTheBlankLinesBeforeIt(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "text", store.Visible(store.WithMarker("text", "run:1")))
	assert.Equal(t, "a\n\nb", store.Visible("a\n\nb\n\nbeehest-key: run:1"))
	assert.Empty(t, store.Visible(store.Marker("run:1")))
	assert.Equal(t, "see beehest-key: x in text", store.Visible("see beehest-key: x in text"))
}
