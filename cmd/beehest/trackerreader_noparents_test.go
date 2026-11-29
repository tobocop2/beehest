package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tobocop2/beehest/internal/model"
)

// commentsOnly is a tracker that reads comments and has no parent link. It counts the closes.
type commentsOnly struct {
	fakeTracker

	closed int
}

func (*commentsOnly) Comments(context.Context, string) ([]model.ItemComment, error) {
	return []model.ItemComment{{Text: "note", Association: model.AssociationOwner}}, nil
}

func (c *commentsOnly) Close() error {
	c.closed++

	return nil
}

func TestTrackerReader_ATrackerWithNoParentReaderRefusesAParentRead(t *testing.T) {
	t.Parallel()

	rec := &commentsOnly{}
	r := readerOf(rec, nil)
	r.withParents = []string{"alpha", "beta"}

	comments, err := r.Comments(t.Context(), "p", "n-1")
	require.NoError(t, err)
	assert.Len(t, comments, 1, "the comments of the tracker still read")

	parent, err := r.Parent(t.Context(), "p", "n-1")

	require.ErrorIs(t, err, model.ErrNoParentRead)
	require.ErrorContains(t, err, `project p uses the tracker "beads", so item_read cannot read a parent`)
	require.ErrorContains(t, err, `Remove the call, or use the "alpha" or "beta" tracker`)
	assert.Empty(t, parent)
	assert.Equal(t, 2, rec.closed, "the tracker is closed after the comment read and after the refused parent read")
}
