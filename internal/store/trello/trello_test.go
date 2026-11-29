package trello_test

import (
	"errors"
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

const first = "tr-abc12345"

// board makes a fake with five cards: an open card with a severity and the hold label, a card of another member, an epic, a card in the closed list and a card with no creator.
func board(t *testing.T) *trellotest.Fake {
	t.Helper()

	fake := trellotest.New(t)
	fake.AddCard(trellotest.Card{ShortLink: "abc12345", Name: "Fix the parser", Desc: "It fails.", Labels: []string{"P1", "hold"}, Members: []string{trellotest.Me}, Creator: trellotest.Me})
	fake.AddCard(trellotest.Card{ShortLink: "def67890", Name: "Second card", Labels: []string{"bug"}, Members: []string{trellotest.Other}, Creator: trellotest.Other})
	fake.AddCard(trellotest.Card{ShortLink: "ghi00000", Name: "epic: plan", Creator: trellotest.Me})
	fake.AddCard(trellotest.Card{ShortLink: "jkl11111", Name: "Done card", List: "l-done", Creator: trellotest.Me})
	fake.AddCard(trellotest.Card{ShortLink: "mno22222", Name: "Moved in", Members: []string{"m-unlisted"}})

	return fake
}

func open(t *testing.T, fake *trellotest.Fake) *trello.Store {
	t.Helper()

	got, err := trello.New(trellotest.Block(), trellotest.Load, trello.Options{Doer: fake.Doer(), BaseURL: fake.BaseURL()})
	require.NoError(t, err)

	return got
}

func TestStore_ConformsToTracker(t *testing.T) {
	t.Parallel()

	storetest.TestTrackerOf(t, first, func(t *testing.T, broken bool) store.Tracker {
		t.Helper()

		fake := board(t)
		if broken {
			fake.Fail(http.StatusInternalServerError)
		}

		return open(t, fake)
	})
}

func TestItem_ReadsACardByItsShortLinkAndGivesItsSeverity(t *testing.T) {
	t.Parallel()

	got := open(t, board(t))

	fields, err := got.Item(t.Context(), first)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"id": first, "title": "Fix the parser", "body": "It fails.", "severity": "P1"}, fields)

	fields, err = got.Item(t.Context(), "tr-def67890")
	require.NoError(t, err)
	assert.Equal(t, "P?", fields["severity"], "a card with no severity label has P?")

	assert.Equal(t, model.ItemFields(), got.ItemFields())
	assert.Equal(t, model.KindBeads, model.ItemKind(first), "the id of a card has the form that the engine accepts")
}

func TestItem_RefusesAnIdThatIsNotACardAndACardThatIsNotThere(t *testing.T) {
	t.Parallel()

	fake := board(t)
	fake.AddCard(trellotest.Card{ShortLink: "pqr33333", Untitled: true})
	got := open(t, fake)

	for _, id := range []string{"5", "tr-", "tr-ab/cd", "xx-abc12345", "tr-abc 123"} {
		_, err := got.Item(t.Context(), id)
		require.ErrorContains(t, err, "is not a Trello card", id)
	}

	_, err := got.Item(t.Context(), "tr-zzzzzzzz")
	require.ErrorContains(t, err, "HTTP 404")

	_, err = got.Item(t.Context(), "tr-pqr33333")
	require.ErrorContains(t, err, "no readable title")
}

func TestItemList_SkipsCardsOfTheClosedListAndEpics(t *testing.T) {
	t.Parallel()

	items, err := open(t, board(t)).ItemList(t.Context(), "")
	require.NoError(t, err)

	ids := make([]string, len(items))
	for index, one := range items {
		ids[index] = one.ID
	}

	assert.Equal(t, []string{first, "tr-def67890", "tr-mno22222"}, ids, "the order of the board, with no epic and no card of the closed list")
	assert.Equal(t, model.SeverityP1, items[0].Severity)
	assert.True(t, items[0].Hold)
	assert.Equal(t, "me-user", items[0].Assignee)
	assert.Equal(t, []string{"P1", "hold"}, items[0].Labels)
	assert.Equal(t, "Fix the parser", items[0].Title)
	assert.Equal(t, "m-unlisted", items[2].Assignee, "a member that the board does not list keeps its id")
	assert.False(t, items[1].Hold)

	labeled, err := open(t, board(t)).ItemList(t.Context(), "bug")
	require.NoError(t, err)
	require.Len(t, labeled, 1)
	assert.Equal(t, "tr-def67890", labeled[0].ID)
}

func TestItemList_AFullAnswerIsARefusal(t *testing.T) {
	t.Parallel()

	fake := trellotest.New(t)
	for index := range 1000 {
		fake.AddCard(trellotest.Card{ShortLink: "c" + strconv.Itoa(index), Name: "card", Creator: trellotest.Me})
	}

	_, err := open(t, fake).ItemList(t.Context(), "")

	require.ErrorContains(t, err, "cut off")
}

func TestItemList_AnAnswerOneUnderTheCapIsTheWholeBoard(t *testing.T) {
	t.Parallel()

	fake := trellotest.New(t)
	for index := range 999 {
		fake.AddCard(trellotest.Card{ShortLink: "c" + strconv.Itoa(index), Name: "card", Creator: trellotest.Me})
	}

	items, err := open(t, fake).ItemList(t.Context(), "")

	require.NoError(t, err)
	assert.Len(t, items, 999)
}

func TestItemList_RowsCarryTheAuthorAssociation(t *testing.T) {
	t.Parallel()

	items, err := open(t, board(t)).ItemList(t.Context(), "")
	require.NoError(t, err)
	require.Len(t, items, 3)

	assert.Equal(t, model.AssociationOwner, items[0].Association, "created by the account of the token")
	assert.Equal(t, model.AssociationMember, items[1].Association, "created by another member")
	assert.Equal(t, model.AssociationNone, items[2].Association, "no createCard action names the card")
	assert.True(t, items[1].Association.Foreign())
	assert.True(t, items[2].Association.Foreign())
}

func TestItemList_AFailedLookupIsAnError(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		method string
		prefix string
		want   string
	}{
		{"the lists", http.MethodGet, "/boards/b1/lists", "HTTP 500"},
		{"the members", http.MethodGet, "/boards/b1/members", "HTTP 500"},
		{"the labels", http.MethodGet, "/boards/b1/labels", "HTTP 500"},
		{"the account of the token", http.MethodGet, "/members", "HTTP 500"},
		{"the createCard actions", http.MethodGet, "/boards/b1/actions", "HTTP 500"},
		{"the cards", http.MethodGet, "/boards/b1/cards", "HTTP 500"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			fake := board(t)
			fake.FailRoute(tc.method, tc.prefix, http.StatusInternalServerError)

			_, err := open(t, fake).ItemList(t.Context(), "")
			require.ErrorContains(t, err, tc.want)
		})
	}
}

func TestItemList_ACardWithNoTitleIsARefusal(t *testing.T) {
	t.Parallel()

	fake := board(t)
	fake.AddCard(trellotest.Card{ShortLink: "pqr33333", Untitled: true})

	_, err := open(t, fake).ItemList(t.Context(), "")

	require.ErrorContains(t, err, "no readable title")
}

func TestItemList_APageOfCreateCardActionsThatNeverEndsIsARefusal(t *testing.T) {
	t.Parallel()

	fake := board(t)
	fake.Endless()

	_, err := open(t, fake).ItemList(t.Context(), "")

	require.ErrorContains(t, err, "createCard actions")
}

func TestItemList_AnAccountWithNoIdIsARefusal(t *testing.T) {
	t.Parallel()

	got, err := trello.New(trellotest.Block(), trellotest.Load, trello.Options{Doer: answers{"/members/me": "{}", "/boards/b1/lists": `[{"id":"l","name":"Done"}]`, "/boards/b1/members": "[]", "/boards/b1/labels": "[]"}, BaseURL: "https://stub.invalid/1"})
	require.NoError(t, err)

	_, err = got.ItemList(t.Context(), "")

	require.ErrorContains(t, err, "no id for the account of the token")
}

func TestNew_RefusesABlankBoardOrClosedList(t *testing.T) {
	t.Parallel()

	tests := map[string][]model.BlockEntry{
		"a blank board":       {model.TextEntry("board", "  "), model.TextEntry("closed_list", "Done"), model.TextEntry("key_file", "key"), model.TextEntry("token_file", "token")},
		"a blank closed list": {model.TextEntry("board", "b1"), model.TextEntry("closed_list", ""), model.TextEntry("key_file", "key"), model.TextEntry("token_file", "token")},
		"no board":            {model.TextEntry("closed_list", "Done"), model.TextEntry("key_file", "key"), model.TextEntry("token_file", "token")},
		"no key file":         {model.TextEntry("board", "b1"), model.TextEntry("closed_list", "Done"), model.TextEntry("token_file", "token")},
	}

	for name, entries := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := trello.New(model.NewBlock("p.star:1", entries), trellotest.Load, trello.Options{})

			require.ErrorContains(t, err, "the trello block needs a value for")
		})
	}

	_, err := trello.New(nil, trellotest.Load, trello.Options{})
	require.ErrorContains(t, err, "needs a value for board")
}

func TestNew_RefusesAnUnreadableCredentialFile(t *testing.T) {
	t.Parallel()

	failing := func(file string) (string, error) {
		return "", errors.New("the file " + file + " has mode 644, want 600")
	}
	_, err := trello.New(trellotest.Block(), failing, trello.Options{})
	require.ErrorContains(t, err, "cannot use key_file")
	require.ErrorContains(t, err, "mode 644")

	tokenOnly := func(file string) (string, error) {
		if file == "key" {
			return trellotest.Key, nil
		}

		return "", errors.New("missing")
	}
	_, err = trello.New(trellotest.Block(), tokenOnly, trello.Options{})
	require.ErrorContains(t, err, "cannot use token_file")
	assert.NotContains(t, err.Error(), trellotest.Key)

	empty := func(string) (string, error) { return " \n", nil }
	_, err = trello.New(trellotest.Block(), empty, trello.Options{})
	require.ErrorContains(t, err, "the file of key_file in the trello block is empty")
}

func TestBlock_NamesTheFourKeysOfTheProjectFile(t *testing.T) {
	t.Parallel()

	block := trello.Block()

	assert.Equal(t, "trello", block.Name)
	assert.Equal(t, []string{"board", "closed_list", "key_file", "token_file"}, keysOf(block.Args))
	assert.Equal(t, "trello", string(trello.Tracker))
}

func TestItemList_ABoardWithAFullAnswerOfLabelsIsARefusal(t *testing.T) {
	t.Parallel()

	many := make([]string, 1000)
	for index := range many {
		many[index] = "label" + strconv.Itoa(index)
	}

	fake := trellotest.New(t)
	fake.AddCard(trellotest.Card{ShortLink: "abc12345", Name: "card", Labels: many, Creator: trellotest.Me})

	_, err := open(t, fake).ItemList(t.Context(), "")

	require.ErrorContains(t, err, "labels or more")
}

func TestItemList_ABoardWithOneLabelUnderTheCapIsRead(t *testing.T) {
	t.Parallel()

	many := make([]string, 999)
	for index := range many {
		many[index] = "label" + strconv.Itoa(index)
	}

	fake := trellotest.New(t)
	fake.AddCard(trellotest.Card{ShortLink: "abc12345", Name: "card", Labels: many, Creator: trellotest.Me})

	items, err := open(t, fake).ItemList(t.Context(), "")

	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Len(t, items[0].Labels, 999)
}

func TestItemList_ALabelWithNoNameIsNotACardLabel(t *testing.T) {
	t.Parallel()

	fake := trellotest.New(t)
	fake.AddCard(trellotest.Card{ShortLink: "abc12345", Name: "card", Labels: []string{"", "bug"}, Creator: trellotest.Me})

	items, err := open(t, fake).ItemList(t.Context(), "")
	require.NoError(t, err)
	require.Len(t, items, 1)

	assert.Equal(t, []string{"bug"}, items[0].Labels)
}

func TestItem_AFailedLabelLookupIsAnError(t *testing.T) {
	t.Parallel()

	fake := board(t)
	fake.FailRoute(http.MethodGet, "/boards/b1/labels", http.StatusInternalServerError)

	_, err := open(t, fake).Item(t.Context(), first)

	require.ErrorContains(t, err, "HTTP 500")
}
