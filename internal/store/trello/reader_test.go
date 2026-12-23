package trello_test

import (
	"net/http"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/store"
	"github.com/tobocop2/beehest/internal/store/storetest"
	"github.com/tobocop2/beehest/internal/store/trello"
	"github.com/tobocop2/beehest/internal/store/trello/trellotest"
)

func TestStore_ConformsToTheCommentRules(t *testing.T) {
	t.Parallel()

	t.Run("comments_come_oldest_first_with_no_marker", func(t *testing.T) {
		t.Parallel()

		fake := board(t)
		storetest.CheckComments(t, open(t, fake), first, func(text string) {
			fake.AddComment("abc12345", trellotest.Comment{Text: text})
		})
	})

	t.Run("a_failed_call_is_an_error", func(t *testing.T) {
		t.Parallel()

		fake := board(t)
		fake.Fail(http.StatusInternalServerError)
		storetest.CheckReaderFails(t, open(t, fake))
	})

	t.Run("a_comment_and_a_close_are_safe_to_repeat", func(t *testing.T) {
		t.Parallel()

		fake := board(t)
		storetest.CheckCommentAndClose(t, open(t, fake), first, trellotest.Probe{Fake: fake})
	})
}

func TestComments_ReadsEveryPageOldestFirstWithoutMarkers(t *testing.T) {
	t.Parallel()

	fake := board(t)
	fake.PageSize(2)
	fake.AddComment("abc12345", trellotest.Comment{ID: "a-3", Date: "2026-03-01T00:00:00.000Z", Text: "third"})
	fake.AddComment("abc12345", trellotest.Comment{ID: "a-1", Date: "2026-01-01T00:00:00.000Z", Creator: trellotest.Other, Text: "first\n\n" + store.Marker("run-1:x")})
	fake.AddComment("abc12345", trellotest.Comment{ID: "a-2b", Date: "2026-02-01T00:00:00.000Z", Text: "second b"})
	fake.AddComment("abc12345", trellotest.Comment{ID: "a-2a", Date: "2026-02-01T00:00:00.000Z", Text: "second a"})
	fake.AddComment("abc12345", trellotest.Comment{ID: "a-4", Date: "2026-04-01T00:00:00.000Z", Text: "fourth\n\n" + store.Marker("run-1:y")})

	got, err := open(t, fake).Comments(t.Context(), first)
	require.NoError(t, err)

	texts, engine := make([]string, len(got)), make([]bool, len(got))
	for index, one := range got {
		texts[index], engine[index] = one.Text, one.Engine
	}

	assert.Equal(t, []string{"first", "second a", "second b", "third", "fourth"}, texts, "oldest first, ties by id, no marker line")
	assert.Equal(t, []bool{false, false, false, false, true}, engine, "the marker of another member makes no comment of the engine")
	assert.Equal(t, model.AssociationMember, got[0].Association, "written by another member")
	assert.Equal(t, model.AssociationOwner, got[1].Association, "written by the account of the token")

	none, err := open(t, board(t)).Comments(t.Context(), "tr-def67890")
	require.NoError(t, err)
	assert.Empty(t, none)
}

func TestComments_ARunOfFiftyPagesIsARefusal(t *testing.T) {
	t.Parallel()

	fake := board(t)
	fake.AddComment("abc12345", trellotest.Comment{Text: "again"})
	fake.Endless()

	_, err := open(t, fake).Comments(t.Context(), first)

	require.ErrorContains(t, err, "more than 50 pages of comments")

	pages := 0

	for _, one := range fake.Requests() {
		if one.Path == "/cards/abc12345/actions" {
			assert.Equal(t, strconv.Itoa(pages), one.Query.Get("page"))

			pages++
		}
	}

	assert.Equal(t, 50, pages, "the store reads fifty pages and then stops")
}

func TestComments_ABadIdAndAFailedReadAreErrors(t *testing.T) {
	t.Parallel()

	_, err := open(t, board(t)).Comments(t.Context(), "5")
	require.ErrorContains(t, err, "is not a Trello card")

	fake := board(t)
	fake.FailRoute(http.MethodGet, "/members", http.StatusInternalServerError)

	_, err = open(t, fake).Comments(t.Context(), first)
	require.ErrorContains(t, err, "HTTP 500", "the read of the account of the token fails")
}

func TestStore_HasNoParentRead(t *testing.T) {
	t.Parallel()

	var tracker store.Tracker = open(t, board(t))

	_, isParentReader := tracker.(store.ParentReader)
	_, isReader := tracker.(store.Reader)

	assert.False(t, isParentReader, "a card has no parent link")
	assert.True(t, isReader)
	assert.Contains(t, trello.Shapes(), "Card")
}

func TestAuthor_SaysHowTheCreatorOfTheCardStandsToTheAccountOfTheToken(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		id   string
		want model.Association
	}{
		"a card that the account of the token created": {first, model.AssociationOwner},
		"a card that another member created":           {"tr-def67890", model.AssociationMember},
		"a card that no createCard action names":       {"tr-mno22222", model.AssociationNone},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := open(t, board(t)).Author(t.Context(), test.id)

			require.NoError(t, err)
			assert.Equal(t, test.want, got)
		})
	}
}

func TestAuthor_ABadIdAndAFailedReadAreErrors(t *testing.T) {
	t.Parallel()

	_, err := open(t, board(t)).Author(t.Context(), "5")
	require.ErrorContains(t, err, "is not a Trello card")

	fake := board(t)
	fake.FailRoute(http.MethodGet, "/boards/b1/actions", http.StatusInternalServerError)

	got, err := open(t, fake).Author(t.Context(), first)
	require.ErrorContains(t, err, "HTTP 500", "the createCard actions fail")
	assert.Empty(t, got, "a read that fails names no author")
}

func TestStore_IsAnAuthorReader(t *testing.T) {
	t.Parallel()

	var tracker store.Tracker = open(t, board(t))

	_, isAuthorReader := tracker.(store.AuthorReader)

	assert.True(t, isAuthorReader)
}
