package storetest_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
	"github.com/tobocop2/beehest/internal/store"
	"github.com/tobocop2/beehest/internal/store/storetest"
)

// commentStore is an in-memory reader and writer of the comments of one item. Flaws switch on one wrong behavior each.
type commentStore struct {
	texts   []string
	keys    map[string]bool
	status  store.Status
	flawTwo bool

	down, keepMarkers, newestFirst, dropOne, noEngine bool
}

func newCommentStore() *commentStore { return &commentStore{keys: map[string]bool{}} }

func (c *commentStore) seed(text string) { c.texts = append(c.texts, text) }

func (c *commentStore) Comments(context.Context, string) ([]model.ItemComment, error) {
	if c.down {
		return nil, errDown
	}

	texts := slices.Clone(c.texts)
	if c.newestFirst {
		slices.Reverse(texts)
	}

	if c.dropOne {
		texts = texts[1:]
	}

	comments := make([]model.ItemComment, len(texts))

	for i, text := range texts {
		comments[i] = store.CommentOf(text, model.AssociationOwner, false)
		if c.keepMarkers {
			comments[i].Text = text
		}

		if c.noEngine {
			comments[i].Engine = false
		}
	}

	return comments, nil
}

func (c *commentStore) Create(context.Context, string, store.NewItem) (string, bool, error) {
	return "", false, errDown
}

func (c *commentStore) SetStatus(_ context.Context, _ string, status store.Status) error {
	c.status = status

	return nil
}

func (c *commentStore) Comment(_ context.Context, _, key, text string) error {
	if c.keys[key] && !c.flawTwo {
		return nil
	}

	c.keys[key] = true
	c.texts = append(c.texts, text)

	return nil
}

func (c *commentStore) Status(string) store.Status { return c.status }

func (c *commentStore) CommentCount(string) int { return len(c.texts) }

// commentProbe reads the count of comments of a commentStore under the name that storetest.CommentProbe uses.
type commentProbe struct{ *commentStore }

func (p commentProbe) Comments(id string) int { return p.CommentCount(id) }

func TestCheckComments_AcceptsAReaderThatDropsMarkersAndKeepsTheOrder(t *testing.T) {
	t.Parallel()

	rec := &recorder{}
	reader := newCommentStore()
	storetest.CheckComments(rec, reader, storetest.ItemID, reader.seed)

	assert.Empty(t, rec.failures)
}

func TestCheckComments_FailsOnAReaderThatKeepsMarkers(t *testing.T) {
	t.Parallel()

	rec := &recorder{}
	reader := newCommentStore()
	reader.keepMarkers = true
	storetest.CheckComments(rec, reader, storetest.ItemID, reader.seed)

	require.NotEmpty(t, rec.failures)
	assert.True(t, slices.ContainsFunc(rec.failures, func(line string) bool { return strings.Contains(line, "still holds a marker line") }), "%v", rec.failures)
}

func TestCheckComments_FailsOnAReaderThatListsNewestFirst(t *testing.T) {
	t.Parallel()

	rec := &recorder{}
	reader := newCommentStore()
	reader.newestFirst = true
	storetest.CheckComments(rec, reader, storetest.ItemID, reader.seed)

	require.NotEmpty(t, rec.failures)
	assert.Contains(t, rec.failures[0], "oldest first")
}

func TestCheckComments_FailsOnAReaderThatDoesNotMarkACommentOfTheEngine(t *testing.T) {
	t.Parallel()

	rec := &recorder{}
	reader := newCommentStore()
	reader.noEngine = true
	storetest.CheckComments(rec, reader, storetest.ItemID, reader.seed)

	assert.Equal(t, []string{"Comments: comment 1 has the engine mark false, want true"}, rec.failures)
}

func TestCheckComments_FailsOnAReaderThatLosesAComment(t *testing.T) {
	t.Parallel()

	rec := &recorder{}
	reader := newCommentStore()
	reader.dropOne = true
	storetest.CheckComments(rec, reader, storetest.ItemID, reader.seed)

	assert.Equal(t, []string{"Comments: want 2 comments, got 1"}, rec.failures)
}

func TestCheckComments_FailsOnAReaderThatErrors(t *testing.T) {
	t.Parallel()

	rec := &recorder{}
	reader := newCommentStore()
	reader.down = true
	storetest.CheckComments(rec, reader, storetest.ItemID, reader.seed)

	assert.Equal(t, []string{"Comments: unexpected error: down"}, rec.failures)
}

func TestCheckCommentAndClose_AcceptsAWriterThatKeepsOneCommentForOneKey(t *testing.T) {
	t.Parallel()

	rec := &recorder{}
	writer := newCommentStore()
	storetest.CheckCommentAndClose(rec, writer, storetest.ItemID, commentProbe{writer})

	assert.Empty(t, rec.failures)
	assert.Equal(t, store.StatusClosed, writer.status)
}

func TestCheckCommentAndClose_FailsOnAStoreThatAddsTwoComments(t *testing.T) {
	t.Parallel()

	rec := &recorder{}
	writer := newCommentStore()
	writer.flawTwo = true
	storetest.CheckCommentAndClose(rec, writer, storetest.ItemID, commentProbe{writer})

	require.NotEmpty(t, rec.failures)
	assert.Contains(t, rec.failures[0], "Comment twice with one key: comments")
}
