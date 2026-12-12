package forge_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/forge"
	"github.com/tobocop2/beehest/internal/model"
)

// searchedReads is a forge whose search finds the pull requests, and records the words it was given.
type searchedReads struct {
	forge.HistoryReads

	found []model.PullRequest
	err   error
	words *[]string
}

func (s searchedReads) SearchPulls(_ context.Context, words string) ([]model.PullRequest, error) {
	*s.words = append(*s.words, words)

	return s.found, s.err
}

func TestForge_AForgeNumberReadsAsAHashAndAnyOtherIdReadsAsItself(t *testing.T) {
	t.Parallel()

	for item, want := range map[string]string{"412": "#412", "0412": "#0412", "bb-7": "bb-7", "PROJ-9": "PROJ-9", "round/main": "round/main", "#412": "#412"} {
		assert.Equal(t, want, forge.Mention(item), item)
	}
}

func TestForge_TheNamingRowsOfAnItemComeFromTheForge(t *testing.T) {
	t.Parallel()

	var words []string

	reads := searchedReads{words: &words, found: []model.PullRequest{
		{Number: 1, Title: "Fix #412"},
		{Number: 2, Title: "Fix #4120"},
		{Number: 3, Title: "Other", Body: "Closes #412."},
		{Number: 4, Title: "Other", Body: "see #41"},
	}}

	rows, err := forge.NamingPulls(t.Context(), reads, "412")

	require.NoError(t, err)
	require.Len(t, rows, 2, "the rows that name a longer number or another one are dropped")
	assert.Equal(t, []int{1, 3}, []int{rows[0].Number, rows[1].Number})
	assert.Equal(t, []string{"#412 in:title,body"}, words)

	_, err = forge.NamingPulls(t.Context(), searchedReads{words: &words, err: errors.New("down")}, "412")
	require.ErrorContains(t, err, "search the pull requests that name item 412: down")
}

func TestForge_AnItemThatIsNoNumberHasNoNamingRows(t *testing.T) {
	t.Parallel()

	var words []string

	reads := searchedReads{words: &words, found: []model.PullRequest{{Number: 1, Title: "Fix bb-7"}}}

	for _, item := range []string{"bb-7", "round/main", "", "#412"} {
		rows, err := forge.NamingPulls(t.Context(), reads, item)

		require.NoError(t, err, item)
		assert.Empty(t, rows, item)
	}

	assert.Empty(t, words, "the forge is not searched for an item that is no number")
}

func TestForge_NamedInTakesAWholeRunAndOneFullStopAfterIt(t *testing.T) {
	t.Parallel()

	assert.True(t, forge.NamedIn("Closes #7.", "#7"))
	assert.True(t, forge.NamedIn("Fix (#7) now", "#7"))
	assert.False(t, forge.NamedIn("Closes #77", "#7"))
	assert.False(t, forge.NamedIn("Closes #7..", "#7"))
	assert.False(t, forge.NamedIn("", "#7"))
}
