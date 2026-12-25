package trello_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/store/trello/trellotest"
)

func TestItemList_NamesTheOtherMembersThatHoldACard(t *testing.T) {
	t.Parallel()

	fake := board(t)
	fake.AddCard(trellotest.Card{ShortLink: "pqr33333", Name: "Shared card", Members: []string{trellotest.Me, trellotest.Other}})

	items, err := open(t, fake).ItemList(t.Context(), "")
	require.NoError(t, err)
	require.Len(t, items, 4)

	assert.NotEmpty(t, items[0].Assignee)
	assert.Empty(t, items[0].HeldBy, "the card of the account of the token")
	assert.Equal(t, items[1].Assignee, items[1].HeldBy, "the card of another member")
	assert.Equal(t, "m-unlisted", items[2].HeldBy, "a member that the board does not list is another person")
	assert.Equal(t, items[1].Assignee, items[3].HeldBy, "a shared card names the other member only")
}
