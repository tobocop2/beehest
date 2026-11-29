package trello_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/store"
	"github.com/tobocop2/beehest/internal/store/trello"
	"github.com/tobocop2/beehest/internal/store/trello/trellotest"
)

func TestComment_ARepeatedKeyAddsOneComment(t *testing.T) {
	t.Parallel()

	fake := board(t)
	got := open(t, fake)
	probe := trellotest.Probe{Fake: fake}

	require.NoError(t, got.Comment(t.Context(), first, "run-1:note", "a note"))
	require.NoError(t, got.Comment(t.Context(), first, "run-1:note", "a note"))
	assert.Equal(t, 1, probe.Comments(first))

	require.NoError(t, got.Comment(t.Context(), first, "run-1:other", "another note"))
	assert.Equal(t, 2, probe.Comments(first))

	comments, err := got.Comments(t.Context(), first)
	require.NoError(t, err)
	require.Len(t, comments, 2)
	assert.Equal(t, "a note", comments[0].Text, "the marker line is in the comment of Trello and not in what the store returns")

	for _, one := range fake.Requests() {
		if one.Method == http.MethodPost {
			assert.Contains(t, one.Query.Get("text"), store.Marker("run-1:"), "the comment of the write holds the marker line")
		}
	}
}

func TestComment_ABadIdAndAFailedReadOrWriteAreErrors(t *testing.T) {
	t.Parallel()

	require.ErrorContains(t, open(t, board(t)).Comment(t.Context(), "5", "k", "x"), "is not a Trello card")

	fake := board(t)
	fake.FailRoute(http.MethodGet, "/cards/abc12345/actions", http.StatusInternalServerError)
	require.ErrorContains(t, open(t, fake).Comment(t.Context(), first, "k", "x"), "HTTP 500")

	fake = board(t)
	fake.FailRoute(http.MethodPost, "/cards", http.StatusInternalServerError)
	require.ErrorContains(t, open(t, fake).Comment(t.Context(), first, "k", "x"), "HTTP 500")
}

func TestSetStatus_ClosedMovesTheCardToTheClosedList(t *testing.T) {
	t.Parallel()

	fake := board(t)

	require.NoError(t, open(t, fake).SetStatus(t.Context(), first, store.StatusClosed))

	assert.Equal(t, store.StatusClosed, trellotest.Probe{Fake: fake}.Status(first))

	var moves []trellotest.Request

	for _, one := range fake.Requests() {
		if one.Method == http.MethodPut {
			moves = append(moves, one)
		}
	}

	require.Len(t, moves, 1)
	assert.Equal(t, "/cards/abc12345", moves[0].Path)
	assert.Equal(t, "l-done", moves[0].Query.Get("idList"))
}

func TestSetStatus_ClosedTwiceSendsOneMove(t *testing.T) {
	t.Parallel()

	fake := board(t)
	got := open(t, fake)

	require.NoError(t, got.SetStatus(t.Context(), first, store.StatusClosed))
	require.NoError(t, got.SetStatus(t.Context(), first, store.StatusClosed))
	require.NoError(t, got.SetStatus(t.Context(), "tr-jkl11111", store.StatusClosed), "a card that starts in the closed list")

	assert.Equal(t, 1, fake.Moves())
}

func TestSetStatus_AnUnknownOrAmbiguousClosedListIsARefusal(t *testing.T) {
	t.Parallel()

	elsewhere := model.NewBlock("p.star:1", []model.BlockEntry{
		model.TextEntry("board", trellotest.Board), model.TextEntry("closed_list", "Nowhere"), model.TextEntry("key_file", "key"), model.TextEntry("token_file", "token"),
	})
	fake := board(t)

	got, err := trello.New(elsewhere, trellotest.Load, trello.Options{Doer: fake.Doer(), BaseURL: fake.BaseURL()})
	require.NoError(t, err)

	err = got.SetStatus(t.Context(), first, store.StatusClosed)
	require.ErrorContains(t, err, `0 open lists of the board are named "Nowhere"`)
	require.ErrorContains(t, err, "Todo, Done", "the refusal names the open lists")
	assert.Zero(t, fake.Moves())

	fake.AddList("Done")

	err = open(t, fake).SetStatus(t.Context(), first, store.StatusClosed)
	require.ErrorContains(t, err, `2 open lists of the board are named "Done"`)
	assert.Zero(t, fake.Moves())
}

func TestSetStatus_TheNameOfTheClosedListIsExact(t *testing.T) {
	t.Parallel()

	fake := board(t)
	fake.AddList("done")

	require.NoError(t, open(t, fake).SetStatus(t.Context(), first, store.StatusClosed), "a list named done is not the list named Done")
	assert.Equal(t, 1, fake.Moves())

	upper := model.NewBlock("p.star:1", []model.BlockEntry{
		model.TextEntry("board", trellotest.Board), model.TextEntry("closed_list", "DONE"), model.TextEntry("key_file", "key"), model.TextEntry("token_file", "token"),
	})
	got, err := trello.New(upper, trellotest.Load, trello.Options{Doer: fake.Doer(), BaseURL: fake.BaseURL()})
	require.NoError(t, err)

	err = got.SetStatus(t.Context(), first, store.StatusClosed)
	require.ErrorContains(t, err, `0 open lists of the board are named "DONE"`)
	assert.Equal(t, 1, fake.Moves())
}

func TestSetStatus_OpenAndHoldAreRefused(t *testing.T) {
	t.Parallel()

	fake := board(t)
	got := open(t, fake)

	for _, status := range []store.Status{store.StatusOpen, store.StatusHold} {
		err := got.SetStatus(t.Context(), first, status)
		require.ErrorContains(t, err, "a Trello card has no "+string(status)+" state")
	}

	assert.Empty(t, fake.Requests(), "a refusal sends nothing")
}

func TestSetStatus_ABadIdAndAFailedCallAreErrors(t *testing.T) {
	t.Parallel()

	require.ErrorContains(t, open(t, board(t)).SetStatus(t.Context(), "5", store.StatusClosed), "is not a Trello card")

	for _, route := range []struct{ method, prefix string }{{http.MethodGet, "/boards/b1/lists"}, {http.MethodGet, "/cards/abc12345"}, {http.MethodPut, "/cards/abc12345"}} {
		fake := board(t)
		fake.FailRoute(route.method, route.prefix, http.StatusInternalServerError)

		require.ErrorContains(t, open(t, fake).SetStatus(t.Context(), first, store.StatusClosed), "HTTP 500", route.method+route.prefix)
	}
}

func TestCreate_IsRefused(t *testing.T) {
	t.Parallel()

	fake := board(t)

	id, created, err := open(t, fake).Create(t.Context(), "run-1:card", store.NewItem{Title: "A card"})

	require.ErrorContains(t, err, "files no card on a Trello board")
	assert.Empty(t, id)
	assert.False(t, created)
	assert.Empty(t, fake.Requests())
}
